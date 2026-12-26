package library

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

const (
	firstRetryDelay = 5 * time.Minute
	maxRetryDelay   = 24 * time.Hour
)

// A list that lacks more of the songs than this doesn't count as the user deleting them. A
// full list is suspicious sooner, because it says nothing about deletions.
const (
	maxMissingShare = 4  // a quarter of the songs, in a full list
	maxDeletedShare = 2  // half of them, in a list of changes
	maxDeletedAlone = 10 // or fewer than this
)

// sameLength is how many milliseconds two copies of a song can differ by.
const sameLength = 2000

// ManyMissingError means that Apple's list lacks so many songs that nothing was removed.
type ManyMissingError struct{ Missing, Linked int }

func (e *ManyMissingError) Error() string {
	return fmt.Sprintf("Apple Music no longer lists %d of the %d synced songs, so nothing was removed or added here. "+
		"If you deleted them on purpose, delete them here too", e.Missing, e.Linked)
}

// ErrEmptyLibrary means that Apple listed no songs for a library that had some.
var ErrEmptyLibrary = errors.New("Apple Music sent an empty library, so nothing was changed here")

// ICloudAccount is what the sync remembers about an Apple account.
type ICloudAccount struct {
	Enabled  bool
	Revision uint32
	SyncedAt *int64
}

// ICloudAccount returns a zero value for an account that never synced.
func (l *Library) ICloudAccount(ctx context.Context, account string) (ICloudAccount, error) {
	found, err := queryFirst(ctx, l.db,
		func(a *ICloudAccount) []any { return []any{&a.Enabled, &a.Revision, &a.SyncedAt} },
		`SELECT enabled, revision, synced_at FROM icloud_accounts WHERE account = ?`, account)
	return deref(found), err
}

// AnyICloudSync reports whether the sync is on for any account.
func (l *Library) AnyICloudSync(ctx context.Context) (bool, error) {
	var enabled bool
	err := l.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM icloud_accounts WHERE enabled)`).Scan(&enabled)
	return enabled, err
}

// EnableICloudSync turns the sync on or off and forgets nothing. Turning it on makes songs
// that failed due again.
func (l *Library) EnableICloudSync(ctx context.Context, account string, enabled bool) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO icloud_accounts (account, enabled) VALUES (?, ?)
			ON CONFLICT (account) DO UPDATE SET enabled = excluded.enabled`, account, enabled)
		if err != nil || !enabled {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE icloud_tracks SET retry_at = 0 WHERE account = ?`, account); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE icloud_unready SET retry_at = 0 WHERE account = ?`, account)
		return err
	})
}

func (l *Library) MarkICloudSynced(ctx context.Context, account string) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		if err := seeReplacements(ctx, tx, account); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE icloud_accounts SET synced_at = ? WHERE account = ?`, now(), account)
		return err
	})
}

// SaveICloudChanges stores what Apple sent, together with its revision. What there is to do
// about it shows up in the ICloud… lists below until it is dealt with, so nothing is lost if
// that takes many attempts.
func (l *Library) SaveICloudChanges(ctx context.Context, account string, changes models.ICloudChanges) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		if changes.Full && len(changes.Tracks)+len(changes.Unready) == 0 {
			var known bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM icloud_tracks WHERE account = ? AND presence NOT IN ('gone', 'unsure'))`, account).Scan(&known)
			if err == nil && known {
				err = ErrEmptyLibrary
			}
			if err != nil {
				return err // Without the revision, the next answer is a full list again.
			}
		}
		if err := forgetWrongAccounts(ctx, tx, account, changes.Tracks); err != nil {
			return err
		}
		for _, track := range changes.Tracks {
			if err := saveICloudTrack(ctx, tx, account, track); err != nil {
				return err
			}
		}
		if err := missICloudTracks(ctx, tx, account, changes); err != nil {
			return err
		}
		if changes.Full {
			// These songs were pushed before the sync was on. Until a lookup finds their tracks,
			// they may be deleted, or be in another account. In doubt, they aren't uploaded.
			_, err := tx.ExecContext(ctx, `INSERT INTO icloud_tracks (account, track_id, cloud_id, uploaded, tags, seen, base, presence, song_id)
				SELECT ?1, icloud_id, 0, 1, '{}', '{}', '{}', 'unsure', id FROM songs WHERE icloud_id IS NOT NULL
					AND icloud_id NOT IN (SELECT track_id FROM icloud_tracks)
					AND id NOT IN (SELECT song_id FROM icloud_tracks WHERE account = ?1 AND song_id IS NOT NULL)`, account)
			if err != nil {
				return err
			}
		}
		if err := saveUnready(ctx, tx, account, changes); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO icloud_accounts (account, revision) VALUES (?1, ?2)
			ON CONFLICT (account) DO UPDATE SET revision = ?2`, account, changes.Revision)
		return err
	})
}

// forgetWrongAccounts drops the doubts about tracks in the other accounts: an ID is only in one
// account, and this one has them.
func forgetWrongAccounts(ctx context.Context, tx *sql.Tx, account string, tracks []models.ICloudTrack) error {
	ids, err := json.Marshal(trackIDs(tracks))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM icloud_tracks WHERE account != ? AND presence IN ('gone', 'unsure')
		AND track_id IN (SELECT value FROM json_each(?))`, account, string(ids))
	return err
}

func trackIDs(tracks []models.ICloudTrack) []string {
	ids := make([]string, len(tracks))
	for i, track := range tracks {
		ids[i] = track.ID
	}
	return ids
}

// saveICloudTrack stores a track that Apple lists.
func saveICloudTrack(ctx context.Context, tx *sql.Tx, account string, track models.ICloudTrack) error {
	tags, err := json.Marshal(track.Tags)
	if err != nil {
		return err
	}
	// An entry without a title is incomplete, and must not clear anything.
	_, err = tx.ExecContext(ctx, `INSERT INTO icloud_tracks (account, track_id, cloud_id, tags, duration_ms, artwork, artwork_seen) VALUES (?1, ?2, ?3, ?4, ?5, ?7, ?7)
		ON CONFLICT (account, track_id) DO UPDATE SET cloud_id = ?3, presence = 'listed',
			artwork = CASE WHEN ?7 != '' THEN ?7 ELSE artwork END, artwork_seen = CASE WHEN artwork_seen = '' THEN ?7 ELSE artwork_seen END,
			tags = CASE WHEN ?6 THEN ?4 ELSE tags END, duration_ms = CASE WHEN ?6 THEN ?5 ELSE duration_ms END`,
		account, track.ID, track.CloudID, string(tags), track.DurationMS, track.Tags.Title != "", track.Artwork)
	return err
}

// missICloudTracks notes which tracks Apple doesn't list any more. That only says something
// about a song: a track without one is forgotten.
func missICloudTracks(ctx context.Context, tx *sql.Tx, account string, changes models.ICloudChanges) error {
	present, err := json.Marshal(trackIDs(changes.Tracks))
	if err != nil {
		return err
	}
	// Numbers are enough for a track whose ID Apple left out this time.
	numbers, condition, presence := changes.Unready, `cloud_id NOT IN (SELECT value FROM json_each(?3))`, "unlisted"
	if !changes.Full {
		numbers, condition, presence = changes.Deleted, `cloud_id IN (SELECT value FROM json_each(?3))`, "deleted"
	}
	cloudIDs, err := json.Marshal(nonNil(numbers))
	if err != nil {
		return err
	}
	where := ` WHERE account = ?1 AND track_id NOT IN (SELECT value FROM json_each(?2)) AND ` + condition
	if _, err := tx.ExecContext(ctx, `DELETE FROM icloud_tracks`+where+` AND song_id IS NULL
		AND track_id NOT IN (SELECT old_track_id FROM icloud_replacements)`, account, string(present), string(cloudIDs)); err != nil {
		return err
	}
	// Nothing that was found out before is worth less after another list without the track.
	_, err = tx.ExecContext(ctx, `UPDATE icloud_tracks SET presence = ?4, attempts = 0, retry_at = 0`+where+`
		AND (presence = 'listed' OR ?4 = 'deleted' AND presence IN ('unlisted', 'notfound'))`,
		account, string(present), string(cloudIDs), presence)
	return err
}

// saveUnready notes the songs that have no ID yet, to ask for them again.
func saveUnready(ctx context.Context, tx *sql.Tx, account string, changes models.ICloudChanges) error {
	resolved := slices.Clone(nonNil(changes.Deleted))
	for _, track := range changes.Tracks {
		resolved = append(resolved, track.CloudID)
	}
	done, err := json.Marshal(resolved)
	if err != nil {
		return err
	}
	unready, err := json.Marshal(nonNil(changes.Unready))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM icloud_unready WHERE account = ?1 AND (cloud_id IN (SELECT value FROM json_each(?2))
		OR ?3 AND cloud_id NOT IN (SELECT value FROM json_each(?4)))`, account, string(done), changes.Full, string(unready))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO icloud_unready (account, cloud_id, since) SELECT ?, value, ? FROM json_each(?)`,
		account, changes.Since, string(unready))
	if err != nil {
		return err
	}
	// This answer covered the songs from here on, so it was an attempt for all of them.
	_, err = tx.ExecContext(ctx, `UPDATE icloud_unready SET `+waitLonger+` WHERE account = ?4 AND since >= ?5`,
		append(waitLongerArgs(), account, changes.Since)...)
	return err
}

// UnreadyICloudSince returns the revision to ask for changes since, so that they include the
// songs that had no ID and are due. It returns nil if there are none.
func (l *Library) UnreadyICloudSince(ctx context.Context, account string) (since *uint32, err error) {
	err = l.db.QueryRowContext(ctx, `SELECT MIN(since) FROM icloud_unready WHERE account = ? AND retry_at <= ?`, account, now()).Scan(&since)
	return since, err
}

// RemoveICloudDeletions carries out the deletions in Apple Music that are certain. It returns
// how many songs of the library it removed. After a *ManyMissingError it did nothing, and the
// next sync asks for the whole list again.
func (l *Library) RemoveICloudDeletions(ctx context.Context, account string) (removed int, err error) {
	var files, downloads []string
	var suspicious *ManyMissingError
	err = db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		var linked, missing, deleted int
		err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(CASE WHEN presence IN ('unlisted', 'notfound') THEN 1 END),
			COUNT(CASE WHEN presence = 'deleted' THEN 1 END)
			FROM icloud_tracks WHERE account = ? AND song_id IS NOT NULL AND presence NOT IN ('gone', 'unsure')`, account).Scan(&linked, &missing, &deleted)
		if err != nil {
			return err
		}
		if missing > 1 && missing*maxMissingShare > linked || deleted > maxDeletedAlone && deleted*maxDeletedShare > linked {
			suspicious = &ManyMissingError{Missing: missing + deleted, Linked: linked}
			_, err := tx.ExecContext(ctx, `UPDATE icloud_accounts SET revision = 0 WHERE account = ?`, account)
			return err
		}
		gone, err := queryAll(ctx, tx, func(t *goneTrack) []any { return []any{&t.id, &t.songID, &t.imported} },
			`SELECT track_id, song_id, imported FROM icloud_tracks
			 WHERE account = ? AND song_id IS NOT NULL AND presence IN ('deleted', 'notfound')`, account)
		if err != nil {
			return err
		}
		for _, track := range gone {
			if restored, err := restoreOldTrack(ctx, tx, account, track); err != nil {
				return err
			} else if restored {
				continue
			}
			offers, err := queryAll(ctx, tx, func(p *string) []any { return []any{p} },
				`SELECT file FROM song_upgrades WHERE song_id = ? AND file IS NOT NULL`, track.songID)
			if err != nil {
				return err
			}
			file, err := dropICloudTrack(ctx, tx, account, track)
			if err != nil {
				return err
			}
			if file != nil {
				files = append(files, *file)
				downloads = append(downloads, offers...)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	storage.CleanupFiles(l.staticPath, downloads)
	for _, relPath := range files {
		if err := storage.MoveToRemoved(l.staticPath, relPath); err != nil {
			slog.WarnContext(ctx, "keep the file of a removed song", "file", relPath, "err", err)
		}
	}
	if suspicious != nil {
		return 0, suspicious
	}
	return len(files), nil
}

type goneTrack struct {
	id       string
	songID   int64
	imported bool
}

// dropICloudTrack deletes the song of a track that was deleted in Apple Music, and returns its
// file. That is only for a song that the sync created, without edits that Apple doesn't have,
// that isn't in another account's library, and that has no new version, which could be the one
// that the user wanted to keep there. Any other song stays, and the track with it, marked as
// gone: otherwise the next push would upload the song again.
func dropICloudTrack(ctx context.Context, tx *sql.Tx, account string, track goneTrack) (file *string, err error) {
	var removable bool
	err = tx.QueryRowContext(ctx, `SELECT ?1 AND synced = 1 AND COALESCE(icloud_id, ?2) = ?2
		AND NOT EXISTS (SELECT 1 FROM icloud_tracks WHERE song_id = songs.id AND track_id != ?2 AND presence != 'gone')
		AND NOT EXISTS (SELECT 1 FROM icloud_replacements WHERE song_id = songs.id)
		AND NOT EXISTS (SELECT 1 FROM icloud_new_versions WHERE data ->> 'OldID' = ?2)
		FROM songs WHERE id = ?3`, track.imported, track.id, track.songID).Scan(&removable)
	if err != nil {
		return nil, err
	}
	if !removable {
		_, err := tx.ExecContext(ctx, `UPDATE icloud_tracks SET presence = 'gone', attempts = 0, retry_at = 0, error = NULL
			WHERE account = ? AND track_id = ?`, account, track.id)
		return nil, err
	}
	// First, so that the trigger doesn't take this for the user deleting the song here.
	if _, err := tx.ExecContext(ctx, `DELETE FROM icloud_tracks WHERE account = ? AND track_id = ?`, account, track.id); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE songs SET icloud_id = NULL WHERE id = ?`, track.songID); err != nil {
		return nil, err
	}
	return queryFirst(ctx, tx, func(path *string) []any { return []any{path} },
		`DELETE FROM songs WHERE id = ? RETURNING filepath`, track.songID)
}

// LinkICloudSongs links tracks to the songs that this app put there, so they are never
// downloaded.
func (l *Library) LinkICloudSongs(ctx context.Context, account string) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error { return linkICloudSongs(ctx, tx, account) })
}

func linkICloudSongs(ctx context.Context, tx *sql.Tx, account string) error {
	type pair struct {
		trackID string
		songID  int64
	}
	pairs, err := queryAll(ctx, tx, func(p *pair) []any { return []any{&p.trackID, &p.songID} },
		`SELECT t.track_id, s.id FROM icloud_tracks t JOIN songs s ON s.icloud_id = t.track_id
		 WHERE t.account = ? AND t.song_id IS NULL`, account)
	if err != nil {
		return err
	}
	for _, p := range pairs {
		if err := linkKnownSong(ctx, tx, account, p.trackID, p.songID); err != nil {
			return err
		}
	}
	// After a change of the account, a song's track is the one in this account.
	_, err = tx.ExecContext(ctx, `UPDATE songs SET icloud_id = t.track_id FROM icloud_tracks t
		WHERE t.song_id = songs.id AND t.account = ? AND songs.icloud_id IS NOT t.track_id`, account)
	return err
}

// LinkICloudSongsByName links tracks to songs that this app doesn't know the ID of: an upload
// whose ID got lost, a song that the Music app uploaded, one that the user uploaded again, or
// the same song in another account. Only songs that went to Apple Music before count, because
// the same name proves nothing.
func (l *Library) LinkICloudSongsByName(ctx context.Context, account string) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		const unlinked = `uploaded = 1 AND song_id IS NULL AND seen IS NULL`
		tracks, err := icloudWork(ctx, tx, account, unlinked)
		if err != nil || len(tracks) == 0 {
			return err
		}
		if err := linkLostUploads(ctx, tx, account, tracks); err != nil {
			return err
		}
		if tracks, err = icloudWork(ctx, tx, account, unlinked); err != nil {
			return err
		}
		songs, err := songsByCredit(ctx, tx, account)
		if err != nil {
			return err
		}
		used, matches := map[int64]bool{}, map[string]*creditedSong{}
		// Several songs can have the same name. Then the album tells them apart, or else the length
		// and the name that a song has now, rather than earlier ones.
		for _, by := range []struct{ album, earlier bool }{{true, false}, {true, true}, {false, false}, {false, true}} {
			for _, track := range tracks {
				best := matches[track.ID]
				if best != nil {
					continue
				}
				for _, song := range songs[creditKey(track.Tags.Title, track.Tags.Artist)] {
					distance := song.distance(track)
					if song.earlier == by.earlier && (!by.album || song.isOn(track.Tags.Album)) && !used[song.id] && distance < sameLength && (best == nil || distance < best.distance(track)) {
						best = &song
					}
				}
				if best != nil {
					used[best.id], matches[track.ID] = true, best
				}
			}
		}
		for _, track := range tracks {
			best := matches[track.ID]
			if best == nil {
				continue
			}
			if best.unlisted {
				// The song's own track may still be there. Wait until that is known.
				err = delayICloudTrack(ctx, tx, account, track.ID, nil)
			} else {
				err = linkByName(ctx, tx, account, track, best.id)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// linkByName is for a track that can have the audio from before an upgrade.
func linkByName(ctx context.Context, tx *sql.Tx, account string, track models.ICloudTrack, songID int64) error {
	if err := linkKnownSong(ctx, tx, account, track.ID, songID); err != nil {
		return err
	}
	return wantToListen(ctx, tx, account, songID, track, false)
}

// lostUpload is an upload whose answer didn't arrive.
type lostUpload struct {
	songID     int64
	superseded bool // the song got its track from another upload
	durationMS float64
	seen       models.ICloudTags
	base       models.ICloudEdit
	others     []string
}

// looksLike compares only what tells songs apart. A song can lack its length.
func (u lostUpload) looksLike(track models.ICloudTrack) bool {
	return creditKey(u.seen.Title, u.seen.Artist) == creditKey(track.Tags.Title, track.Tags.Artist) &&
		(u.durationMS == 0 || math.Abs(u.durationMS-float64(track.DurationMS)) < sameLength)
}

// linkLostUploads links the tracks that came from an upload whose answer was lost. A track that
// looks like the song, and that wasn't there before the upload, is that upload.
func linkLostUploads(ctx context.Context, tx *sql.Tx, account string, tracks []models.ICloudTrack) error {
	type row struct {
		lostUpload
		id                       int64
		seen, base, others, file string
		doubt                    bool
	}
	uploads, err := queryAll(ctx, tx, func(r *row) []any {
		return []any{&r.id, &r.songID, &r.superseded, &r.durationMS, &r.seen, &r.base, &r.others, &r.file, &r.doubt}
	},
		`SELECT id, COALESCE(song_id, 0), superseded, duration_ms, seen, base, others, file, doubt FROM icloud_uploads WHERE account = ? AND (song_id IS NOT NULL AND NOT superseded OR started_at >= ?) ORDER BY superseded, id`,
		account, forgetUploadsBefore())
	if err != nil || len(uploads) == 0 {
		return err
	}
	taken, err := queryAll(ctx, tx, func(id *string) []any { return []any{id} },
		`SELECT icloud_id FROM songs WHERE icloud_id IS NOT NULL UNION SELECT track_id FROM icloud_deleted
		 UNION SELECT track_id FROM icloud_tracks WHERE song_id IS NOT NULL OR seen IS NOT NULL OR uploaded = 0`)
	if err != nil {
		return err
	}
	isTaken := make(map[string]bool, len(taken))
	for _, id := range taken {
		isTaken[id] = true
	}
	isNewVersion, err := mayBeNewVersion(ctx, tx, account)
	if err != nil {
		return err
	}
	var syncs bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM icloud_accounts WHERE account = ?)`, account).Scan(&syncs)
	if err != nil {
		return err
	}
	for i := range uploads {
		r := &uploads[i]
		err := errors.Join(json.Unmarshal([]byte(r.seen), &r.lostUpload.seen), json.Unmarshal([]byte(r.base), &r.lostUpload.base),
			json.Unmarshal([]byte(r.others), &r.lostUpload.others))
		if err != nil {
			return err
		}
	}
	done := map[int64]bool{}
	for n := range uploads {
		r := &uploads[n]
		upload := r.lostUpload
		i := slices.IndexFunc(tracks, func(track models.ICloudTrack) bool {
			return !isTaken[track.ID] && !isNewVersion(track) && !slices.Contains(upload.others, track.ID) && upload.looksLike(track)
		})
		if i < 0 || done[upload.songID] && !upload.superseded {
			continue
		}
		track := tracks[i]
		isTaken[track.ID] = true
		if upload.superseded || upload.songID == 0 {
			if err := ignoreICloudTrack(ctx, tx, track.ID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM icloud_uploads WHERE id = ?`, r.id); err != nil {
				return err
			}
			continue
		}
		done[upload.songID] = true
		if !syncs {
			err = saveICloudID(ctx, tx, account, track, upload.songID)
		} else if err = saveICloudTrack(ctx, tx, account, track); err == nil {
			err = linkICloudTrack(ctx, tx, account, track.ID, upload.songID, upload.seen, upload.base)
		}
		if err == nil {
			err = settleUploads(ctx, tx, account, upload.songID, track, r.id)
		}
		if err == nil {
			// The uploads of two songs with one name can both be lost.
			for j := range uploads {
				if o := &uploads[j]; err == nil && o.songID != r.songID && o.file != r.file && o.looksLike(track) {
					r.doubt = true
					_, err = tx.ExecContext(ctx, `UPDATE icloud_uploads SET doubt = 1 WHERE id = ?`, o.id)
				}
			}
			if err != nil {
				return err
			}
			if r.doubt {
				err = wantToListen(ctx, tx, account, upload.songID, track, true)
			} else {
				err = wantLatestAudio(ctx, tx, account, upload.songID, r.file, track)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// settleUploads is for a song that got a track, from the given upload if that is known. Otherwise
// it is the last one that looks like the track. The song's other uploads can still turn up, and
// are ignored then.
func settleUploads(ctx context.Context, tx *sql.Tx, account string, songID int64, track models.ICloudTrack, settled int64) error {
	type row struct {
		lostUpload
		id   int64
		seen string
	}
	uploads, err := queryAll(ctx, tx, func(r *row) []any { return []any{&r.id, &r.durationMS, &r.seen} },
		`SELECT id, duration_ms, seen FROM icloud_uploads WHERE account = ? AND song_id = ? AND NOT superseded ORDER BY id DESC`, account, songID)
	if err != nil || len(uploads) == 0 {
		return err
	}
	for _, r := range uploads {
		if settled != 0 {
			break
		}
		if err := json.Unmarshal([]byte(r.seen), &r.lostUpload.seen); err != nil {
			return err
		}
		if r.looksLike(track) {
			settled = r.id
		}
	}
	settled = cmp.Or(settled, uploads[0].id)
	_, err = tx.ExecContext(ctx, `DELETE FROM icloud_uploads WHERE id = ?
		OR (superseded OR song_id IS NULL) AND started_at < ?`, settled, forgetUploadsBefore())
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE icloud_uploads SET superseded = 1 WHERE account = ? AND song_id = ?`, account, songID)
	return err
}

// creditedSong is a song under one of its names.
type creditedSong struct {
	id           int64
	name, artist string
	album        string
	durationMS   float64
	unlisted     bool // it has a track that Apple's list lacks, maybe by mistake
	earlier      bool // the length is from before an upgrade, or the name from another time
}

func (s creditedSong) distance(track models.ICloudTrack) float64 {
	return math.Abs(s.durationMS - float64(track.DurationMS))
}

func (s creditedSong) isOn(album string) bool {
	return s.album == album || s.album == "" && album == singleName(s.name)
}

// creditKey is the same for "A & B" and "A, B".
func creditKey(title, artist string) string {
	return title + "\x00" + strings.Join(parseArtists(artist), "\x00")
}

// songsByCredit returns the songs that went to Apple Music and have no track in its list, by
// their names here and in Apple Music.
func songsByCredit(ctx context.Context, tx *sql.Tx, account string) (map[string][]creditedSong, error) {
	songs, err := queryAll(ctx, tx,
		func(s *creditedSong) []any {
			return []any{&s.id, &s.name, &s.artist, &s.durationMS, &s.unlisted, &s.earlier, &s.album}
		},
		`WITH candidates AS (
			SELECT id, name, duration * 1000 AS ms, COALESCE((SELECT name FROM albums WHERE id = songs.album_id), '') AS album,
				EXISTS (SELECT 1 FROM icloud_tracks WHERE song_id = songs.id AND account = ?1 AND presence IN ('unlisted', 'unsure')) AS unlisted
			FROM songs WHERE duration > 0
				AND (synced = 1 OR COALESCE(apple_music_id, '') != '' OR icloud_id IS NOT NULL
					OR EXISTS (SELECT 1 FROM icloud_tracks WHERE song_id = songs.id))
				AND NOT EXISTS (SELECT 1 FROM icloud_tracks WHERE song_id = songs.id AND account = ?1 AND presence = 'listed'))
		 SELECT id, name, COALESCE((SELECT group_concat(a.name, ', ' ORDER BY sa."order", a.id)
			FROM song_artists sa JOIN artists a ON a.id = sa.artist_id WHERE sa.song_id = candidates.id), ''), ms, unlisted, 0 AS earlier, album
		 FROM candidates
		 UNION
		 SELECT c.id, c.name, COALESCE((SELECT group_concat(a.name, ', ' ORDER BY sa."order", a.id)
			FROM song_artists sa JOIN artists a ON a.id = sa.artist_id WHERE sa.song_id = c.id), ''), r.duration * 1000, unlisted, 1, album
		 FROM candidates c JOIN earlier_audio r ON r.song_id = c.id WHERE r.duration > 0
		 UNION
		 SELECT id, t.seen ->> 'title', t.seen ->> 'artist', ms, unlisted, 1, album
		 FROM candidates JOIN icloud_tracks t ON t.song_id = candidates.id WHERE t.seen ->> 'title' IS NOT NULL
		 ORDER BY id, earlier`, account)
	if err != nil {
		return nil, err
	}
	byCredit := map[string][]creditedSong{}
	for _, song := range songs {
		key := creditKey(song.name, song.artist)
		byCredit[key] = append(byCredit[key], song)
	}
	return byCredit, nil
}

// linkKnownSong links a track to a song that is already here. Apple's values become the
// baseline, so only edits from now on come down. What the song says is the other baseline if
// all of it was pushed. Otherwise that is only known for the fields that are equal, unless an
// earlier track of the song has one.
func linkKnownSong(ctx context.Context, tx *sql.Tx, account, trackID string, songID int64) error {
	link, err := icloudLinkOf(ctx, tx, account, trackID)
	if err != nil {
		return err
	}
	local, err := songValuesOf(ctx, tx, songID)
	if err != nil {
		return err
	}
	var base models.ICloudEdit
	agreed := allFields &^ differences(local.ICloudTags, link.tags)
	if local.synced {
		agreed = allFields
		if local.own.Album == "" && local.own.TrackNumber != link.tags.TrackNumber {
			agreed &^= trackNumberField // The file, and so the upload, lacks the number then.
		}
	} else if earlier, err := queryICloudLink(ctx, tx, `song_id = ? AND base IS NOT NULL ORDER BY account = ? DESC, rowid DESC LIMIT 1`, songID, account); err != nil {
		return err
	} else if earlier != nil {
		base = earlier.base
	}
	agreed.copyTo(&base, local.own)
	if err := linkICloudTrack(ctx, tx, account, trackID, songID, link.tags, base); err != nil {
		return err
	}
	if err := forgetArtwork(ctx, tx, account, trackID); err != nil {
		return err
	}
	return settleUploads(ctx, tx, account, songID, models.ICloudTrack{ID: trackID, Tags: link.tags}, 0)
}

// forgetArtwork is for a track that was there before it was linked to its song. Nobody knows
// whether the two ever had the same artwork.
func forgetArtwork(ctx context.Context, tx *sql.Tx, account, trackID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE icloud_tracks SET artwork_seen = NULL WHERE account = ? AND track_id = ?`, account, trackID)
	return err
}

// linkICloudTrack makes a song and a track one. It is the only place that does. seen and base
// are the values on which the two agree, in Apple's and in this app's words. The track takes
// the place of the song's earlier one in the account, unless Apple still lists that.
func linkICloudTrack(ctx context.Context, tx *sql.Tx, account, trackID string, songID int64, seen models.ICloudTags, base models.ICloudEdit) error {
	_, err := tx.ExecContext(ctx, `UPDATE icloud_tracks SET song_id = ?1, uploaded = 1,
		imported = MAX(imported, COALESCE((SELECT MAX(imported) FROM icloud_tracks WHERE account = ?2 AND song_id = ?1), 0))
		WHERE account = ?2 AND track_id = ?3`, songID, account, trackID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM icloud_tracks WHERE account = ? AND song_id = ? AND track_id != ? AND presence != 'listed'`,
		account, songID, trackID)
	if err != nil {
		return err
	}
	if err := saveBaselines(ctx, tx, account, trackID, seen, base); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE songs SET icloud_id = ? WHERE id = ?`, trackID, songID)
	return err
}

// icloudWork lists the account's tracks for which the condition holds. It leaves out the
// songs that the user deleted here, and new versions that an upload isn't done with.
func icloudWork(ctx context.Context, q db.Querier, account, condition string, args ...any) ([]models.ICloudTrack, error) {
	args = append([]any{account}, args...)
	tracks, err := queryICloudTracks(ctx, q, `account = ? AND track_id NOT IN (SELECT track_id FROM icloud_deleted) AND `+condition, args...)
	if err != nil {
		return nil, err
	}
	isNewVersion, err := mayBeNewVersion(ctx, q, account)
	if err != nil {
		return nil, err
	}
	linked, err := queryAll(ctx, q, func(id *string) []any { return []any{id} }, `SELECT track_id FROM icloud_tracks WHERE account = ? AND song_id IS NOT NULL`, account)
	if err != nil {
		return nil, err
	}
	isLinked := make(map[string]bool, len(linked))
	for _, id := range linked {
		isLinked[id] = true
	}
	return slices.DeleteFunc(tracks, func(t models.ICloudTrack) bool { return !isLinked[t.ID] && isNewVersion(t) }), nil
}

func queryICloudTracks(ctx context.Context, q db.Querier, where string, args ...any) ([]models.ICloudTrack, error) {
	type row struct {
		models.ICloudTrack
		tags string
	}
	rows, err := queryAll(ctx, q, func(r *row) []any { return []any{&r.ID, &r.CloudID, &r.tags, &r.DurationMS} },
		`SELECT track_id, cloud_id, tags, duration_ms FROM icloud_tracks WHERE `+where+` ORDER BY rowid`, args...)
	if err != nil {
		return nil, err
	}
	tracks := make([]models.ICloudTrack, len(rows))
	for i, r := range rows {
		tracks[i] = r.ICloudTrack
		if err := json.Unmarshal([]byte(r.tags), &tracks[i].Tags); err != nil {
			return nil, err
		}
	}
	return tracks, nil
}

// ICloudTracksToLookUp lists the tracks that may or may not be from the catalog, and those
// that a full list lacks.
func (l *Library) ICloudTracksToLookUp(ctx context.Context, account string) (ids []string, err error) {
	tracks, err := icloudWork(ctx, l.db, account, `retry_at <= ? AND
		(uploaded IS NULL AND presence = 'listed' OR song_id IS NOT NULL AND presence IN ('unlisted', 'unsure'))`, now())
	for _, track := range tracks {
		ids = append(ids, track.ID)
	}
	return ids, err
}

// SaveICloudLookups stores what Apple said about single tracks. Those without a clear answer
// are asked about again later.
func (l *Library) SaveICloudLookups(ctx context.Context, account string, found map[string]models.ICloudLookup) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		for trackID, answer := range found {
			if answer.Err != nil {
				if err := delayICloudTrack(ctx, tx, account, trackID, answer.Err); err != nil {
					return err
				}
				continue
			}
			var uploaded *bool
			if answer.Kind == models.ICloudUploaded || answer.Kind == models.ICloudFromCatalog {
				uploaded = new(answer.Kind == models.ICloudUploaded)
			}
			// Only a doubt about a track turns into a deletion. One that is listed and not found
			// was uploaded only just now.
			_, err := tx.ExecContext(ctx, `UPDATE icloud_tracks SET uploaded = COALESCE(uploaded, ?1), error = NULL,
				attempts = 0, retry_at = 0, presence = CASE WHEN presence = 'unsure' AND ?2 = 'notfound' THEN 'gone'
					WHEN presence IN ('unlisted', 'unsure') THEN ?2 ELSE presence END
				WHERE account = ?3 AND track_id = ?4 AND (presence IN ('unlisted', 'unsure') OR ?1 IS NOT NULL)`,
				uploaded, presenceOf(answer), account, trackID)
			if err != nil {
				return err
			}
			if uploaded == nil {
				var unsorted bool
				err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM icloud_tracks WHERE account = ? AND track_id = ? AND uploaded IS NULL)`,
					account, trackID).Scan(&unsorted)
				if err == nil && unsorted {
					err = delayICloudTrack(ctx, tx, account, trackID, nil)
				}
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func presenceOf(answer models.ICloudLookup) string {
	if answer.Kind == models.ICloudNotFound {
		return "notfound"
	}
	return "listed"
}

// EditedICloudTracks lists the linked tracks that Apple has newer values for.
func (l *Library) EditedICloudTracks(ctx context.Context, account string) ([]models.ICloudTrack, error) {
	return icloudWork(ctx, l.db, account, `song_id IS NOT NULL AND presence = 'listed' AND tags != seen AND retry_at <= ?`, now())
}

// NewICloudTracks lists the uploaded songs that aren't here yet and are due.
func (l *Library) NewICloudTracks(ctx context.Context, account string) ([]models.ICloudTrack, error) {
	return icloudWork(ctx, l.db, account, `uploaded = 1 AND song_id IS NULL AND seen IS NULL AND retry_at <= ?`, now())
}

// ICloudFailures counts the songs that failed and will be tried again.
func (l *Library) ICloudFailures(ctx context.Context, account string) (n int, err error) {
	err = l.db.QueryRowContext(ctx, `SELECT COUNT(error) FROM icloud_tracks WHERE account = ?
		AND track_id NOT IN (SELECT track_id FROM icloud_deleted)`, account).Scan(&n)
	return n, err
}

// DelayICloudTrack puts a track off, for longer each time. A nil cause is not a failure:
// Apple just doesn't have what is needed, at least not yet.
func (l *Library) DelayICloudTrack(ctx context.Context, account, trackID string, cause error) error {
	return delayICloudTrack(ctx, l.db, account, trackID, cause)
}

func delayICloudTrack(ctx context.Context, q db.Querier, account, trackID string, cause error) error {
	var message *string
	if cause != nil {
		message = new(cause.Error())
	}
	_, err := q.ExecContext(ctx, `UPDATE icloud_tracks SET `+waitLonger+`, error = ?4 WHERE account = ?5 AND track_id = ?6`,
		append(waitLongerArgs(), message, account, trackID)...)
	return err
}

// waitLonger sets a row's next attempt. It needs waitLongerArgs as the first arguments.
const waitLonger = `retry_at = ?1 + MIN(?2 << MIN(attempts, 16), ?3), attempts = attempts + 1`

func waitLongerArgs() []any {
	return []any{now(), int64(firstRetryDelay.Seconds()), int64(maxRetryDelay.Seconds())}
}

// ImportICloudTrack creates the song for a downloaded track, all of it or nothing. relPath
// must already be in uploads/songs, and is deleted if the import fails. artwork is for a file
// that has none in it. It returns false if the song is no longer wanted.
func (l *Library) ImportICloudTrack(ctx context.Context, account, trackID, filename, relPath string, artwork *models.ArtworkData) (created bool, err error) {
	owned := []string{relPath}
	defer func() {
		if !created {
			storage.CleanupFiles(l.staticPath, owned)
		}
	}()
	draft, err := l.draftSong(ctx, filename, relPath, false)
	if err != nil {
		return false, err
	}
	meta := &draft.Metadata
	meta.Artwork = cmp.Or(meta.Artwork, artwork)

	var songID int64
	err = db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		link, err := icloudLinkOf(ctx, tx, account, trackID)
		if err != nil || link == nil || link.songID != nil {
			return err
		}
		tags := link.tags
		// The file still has the values from before any edit in Apple Music, so it only
		// helps out where a song can't do without.
		meta.Title = cmp.Or(positive(&tags.Title), positive(meta.Title))
		meta.Genre, meta.Year, meta.TrackNumber = &tags.Genre, &tags.Year, &tags.TrackNumber
		artistIDs, err := artistIDsByCredit(ctx, tx, cmp.Or(tags.Artist, deref(meta.Artist)))
		if err != nil {
			return err
		}
		producerIDs, err := knownProducers(ctx, tx, tags.Composer)
		if err != nil {
			return err
		}
		var artworkPath *string
		if meta.Artwork != nil {
			if artworkPath = l.saveEmbeddedArtwork(ctx, draft); artworkPath != nil {
				owned = append(owned, *artworkPath)
			}
		}
		song, err := insertSong(ctx, tx, songInput(draft, artistIDs, producerIDs, artworkPath))
		if err != nil {
			return err
		}
		albumArtistIDs, err := artistIDsByCredit(ctx, tx, tags.AlbumArtist)
		if err != nil {
			return err
		}
		if _, err := moveToICloudAlbum(ctx, tx, account, models.SongReadable{Song: song}, tags.Album, albumArtistIDs, 0); err != nil {
			return err
		}
		values, err := songValuesOf(ctx, tx, song.ID)
		if err != nil {
			return err
		}
		if err := linkICloudTrack(ctx, tx, account, trackID, song.ID, tags, *allFields.edit(values.own)); err != nil {
			return err
		}
		if err := ownICloudTrack(ctx, tx, song.ID, trackID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE icloud_tracks SET imported = 1 WHERE account = ? AND track_id = ?`, account, trackID); err != nil {
			return err
		}
		songID = song.ID
		return markSynced(ctx, tx, song.ID)
	})
	if err != nil || songID == 0 {
		return false, err
	}
	// The song is in the library now, whether or not the user just quit.
	l.WriteSongMetadata(context.WithoutCancel(ctx), songID)
	return true, nil
}
