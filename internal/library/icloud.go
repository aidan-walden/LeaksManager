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

// ManyMissingError means that Apple's list lacks so many songs that nothing was removed.
type ManyMissingError struct{ Missing, Linked int }

func (e *ManyMissingError) Error() string {
	return fmt.Sprintf("Apple Music no longer lists %d of the %d synced songs, so none were removed here. "+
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
		_, err = tx.ExecContext(ctx, `UPDATE icloud_tracks SET retry_at = 0 WHERE account = ?`, account)
		return err
	})
}

func (l *Library) MarkICloudSynced(ctx context.Context, account string) error {
	_, err := l.db.ExecContext(ctx, `UPDATE icloud_accounts SET synced_at = ? WHERE account = ?`, now(), account)
	return err
}

// SaveICloudChanges stores what Apple sent, together with its revision, and carries out the
// deletions. What is new or edited shows up in the ICloud… lists below until it is dealt
// with, so nothing is lost if that takes many attempts. It returns how many songs of the
// library it removed.
//
// After a *ManyMissingError everything but the deletions is stored, and the revision isn't,
// so the next call asks Apple again.
func (l *Library) SaveICloudChanges(ctx context.Context, account string, changes models.ICloudChanges) (removed int, err error) {
	var files []string
	var suspicious *ManyMissingError
	err = db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		if changes.Full && len(changes.Tracks) == 0 {
			var known bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM icloud_tracks WHERE account = ?)`, account).Scan(&known)
			if err == nil && known {
				err = ErrEmptyLibrary
			}
			return err // Without the revision, the next answer is a full list again.
		}
		for _, track := range changes.Tracks {
			if err := saveICloudTrack(ctx, tx, account, track); err != nil {
				return err
			}
		}
		gone, err := goneICloudTracks(ctx, tx, account, changes)
		if err != nil {
			return err
		}
		if suspicious, err = tooManyGone(ctx, tx, account, gone, changes.Full); err != nil || suspicious != nil {
			return err
		}
		for _, track := range gone {
			file, err := dropICloudTrack(ctx, tx, account, track)
			if err != nil {
				return err
			}
			if file != nil {
				files = append(files, *file)
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO icloud_accounts (account, revision) VALUES (?1, ?2)
			ON CONFLICT (account) DO UPDATE SET revision = ?2`, account, changes.Revision)
		return err
	})
	if err != nil {
		return 0, err
	}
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

func saveICloudTrack(ctx context.Context, tx *sql.Tx, account string, track models.ICloudTrack) error {
	tags, err := json.Marshal(track.Tags)
	if err != nil {
		return err
	}
	// An entry without a title is incomplete, and must not clear anything.
	_, err = tx.ExecContext(ctx, `INSERT INTO icloud_tracks (account, track_id, cloud_id, tags, duration_ms) VALUES (?1, ?2, ?3, ?4, ?5)
		ON CONFLICT (account, track_id) DO UPDATE SET cloud_id = ?3,
			tags = CASE WHEN ?6 THEN ?4 ELSE tags END, duration_ms = CASE WHEN ?6 THEN ?5 ELSE duration_ms END`,
		account, track.ID, track.CloudID, string(tags), track.DurationMS, track.Tags.Title != "")
	return err
}

type goneTrack struct {
	id       string
	songID   *int64
	imported bool
}

// goneICloudTracks returns the tracks that aren't in the iCloud library any more.
func goneICloudTracks(ctx context.Context, tx *sql.Tx, account string, changes models.ICloudChanges) ([]goneTrack, error) {
	const find = `SELECT track_id, song_id, imported FROM icloud_tracks WHERE account = ?1 AND `
	dest := func(t *goneTrack) []any { return []any{&t.id, &t.songID, &t.imported} }
	listed := make([]string, len(changes.Tracks))
	for i, track := range changes.Tracks {
		listed[i] = track.ID
	}
	present, err := json.Marshal(listed)
	if err != nil {
		return nil, err
	}
	if changes.Full {
		return queryAll(ctx, tx, dest, find+`track_id NOT IN (SELECT value FROM json_each(?2))`, account, string(present))
	}
	deleted, err := json.Marshal(nonNil(changes.Deleted))
	if err != nil {
		return nil, err
	}
	return queryAll(ctx, tx, dest, find+`cloud_id IN (SELECT value FROM json_each(?2))
		AND track_id NOT IN (SELECT value FROM json_each(?3))`, account, string(deleted), string(present))
}

func tooManyGone(ctx context.Context, tx *sql.Tx, account string, gone []goneTrack, full bool) (*ManyMissingError, error) {
	missing := 0
	for _, track := range gone {
		if track.songID != nil {
			missing++
		}
	}
	var linked int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(song_id) FROM icloud_tracks WHERE account = ?`, account).Scan(&linked)
	if err != nil {
		return nil, err
	}
	if full && missing > 1 && missing*maxMissingShare > linked ||
		!full && missing > maxDeletedAlone && missing*maxDeletedShare > linked {
		return &ManyMissingError{Missing: missing, Linked: linked}, nil
	}
	return nil, nil
}

// dropICloudTrack forgets a track that was deleted in Apple Music, and deletes its song if
// the sync created it and the user has no edits in it that Apple doesn't have. It returns the
// file of the deleted song. Any other song stays without its link, as does one that is also in
// another account's library.
func dropICloudTrack(ctx context.Context, tx *sql.Tx, account string, track goneTrack) (file *string, err error) {
	// First, so that the trigger doesn't take this for the user deleting the song here.
	if _, err := tx.ExecContext(ctx, `DELETE FROM icloud_tracks WHERE account = ? AND track_id = ?`, account, track.id); err != nil {
		return nil, err
	}
	if track.songID == nil {
		return nil, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE songs SET icloud_id = NULL WHERE id = ? AND icloud_id = ?`, *track.songID, track.id); err != nil {
		return nil, err
	}
	if !track.imported {
		return nil, nil
	}
	return queryFirst(ctx, tx, func(path *string) []any { return []any{path} },
		`DELETE FROM songs WHERE id = ?1 AND synced = 1 AND icloud_id IS NULL
			AND NOT EXISTS (SELECT 1 FROM icloud_tracks WHERE song_id = ?1) RETURNING filepath`, *track.songID)
}

// LinkICloudSongs links tracks to the songs that they are already here as, so they are never
// downloaded. Apple's values become the baseline: only edits from now on come down.
func (l *Library) LinkICloudSongs(ctx context.Context, account string) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE icloud_tracks AS t SET song_id = s.id, seen = tags, uploaded = 1, error = NULL
			FROM songs s WHERE s.icloud_id = t.track_id AND t.account = ? AND t.song_id IS NULL`, account)
		if err != nil {
			return err
		}
		// An upload whose ID got lost, or a song that the Music app uploaded, has no icloud_id.
		// Only songs that went to Apple Music before count: the same name proves nothing.
		type candidate struct {
			id           int64
			name, artist string
			durationMS   float64
		}
		songs, err := queryAll(ctx, tx,
			func(c *candidate) []any { return []any{&c.id, &c.name, &c.artist, &c.durationMS} },
			`SELECT id, name, COALESCE((SELECT group_concat(a.name, ', ' ORDER BY sa."order", a.id)
				FROM song_artists sa JOIN artists a ON a.id = sa.artist_id WHERE sa.song_id = songs.id), ''), duration * 1000
			 FROM songs WHERE icloud_id IS NULL AND duration > 0 AND (synced = 1 OR COALESCE(apple_music_id, '') != '')
				AND NOT EXISTS (SELECT 1 FROM icloud_tracks WHERE song_id = songs.id AND account = ?)`, account)
		if err != nil || len(songs) == 0 {
			return err
		}
		tracks, err := icloudWork(ctx, tx, account, `uploaded = 1 AND song_id IS NULL AND seen IS NULL`)
		if err != nil {
			return err
		}
		for _, track := range tracks {
			i := slices.IndexFunc(songs, func(c candidate) bool {
				return c.name == track.Tags.Title && c.artist == track.Tags.Artist &&
					math.Abs(c.durationMS-float64(track.DurationMS)) < 2000
			})
			if i < 0 {
				continue
			}
			if err := linkICloudTrack(ctx, tx, account, track.ID, songs[i].id, false); err != nil {
				return err
			}
			songs = slices.Delete(songs, i, i+1)
		}
		return nil
	})
}

// linkICloudTrack makes the track and the song one, as they are now.
func linkICloudTrack(ctx context.Context, tx *sql.Tx, account, trackID string, songID int64, imported bool) error {
	_, err := tx.ExecContext(ctx, `UPDATE icloud_tracks SET song_id = ?, imported = ?, seen = tags, attempts = 0, retry_at = 0, error = NULL
		WHERE account = ? AND track_id = ?`, songID, imported, account, trackID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE songs SET icloud_id = ? WHERE id = ?`, trackID, songID)
	return err
}

// icloudWork lists the account's tracks for which the condition holds. It leaves out the
// songs that the user deleted here.
func icloudWork(ctx context.Context, q db.Querier, account, condition string, args ...any) ([]models.ICloudTrack, error) {
	type row struct {
		models.ICloudTrack
		tags string
	}
	rows, err := queryAll(ctx, q, func(r *row) []any { return []any{&r.ID, &r.CloudID, &r.tags, &r.DurationMS} },
		`SELECT track_id, cloud_id, tags, duration_ms FROM icloud_tracks WHERE account = ?
			AND track_id NOT IN (SELECT track_id FROM icloud_deleted) AND `+condition+` ORDER BY rowid`,
		append([]any{account}, args...)...)
	if err != nil {
		return nil, err
	}
	tracks := make([]models.ICloudTrack, len(rows))
	for i, r := range rows {
		if err := json.Unmarshal([]byte(r.tags), &r.Tags); err != nil {
			return nil, err
		}
		tracks[i] = r.ICloudTrack
	}
	return tracks, nil
}

// UnsortedICloudTracks lists the tracks that may or may not be from the catalog.
func (l *Library) UnsortedICloudTracks(ctx context.Context, account string) ([]models.ICloudTrack, error) {
	return icloudWork(ctx, l.db, account, `uploaded IS NULL AND retry_at <= ?`, now())
}

// SortICloudTracks stores which tracks the user uploaded. Those that Apple said nothing about
// are asked about again later.
func (l *Library) SortICloudTracks(ctx context.Context, account string, tracks []models.ICloudTrack, uploaded map[string]bool) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		for _, track := range tracks {
			isUpload, known := uploaded[track.ID]
			if !known {
				if err := delayICloudTrack(ctx, tx, account, track.ID, nil); err != nil {
					return err
				}
				continue
			}
			_, err := tx.ExecContext(ctx, `UPDATE icloud_tracks SET uploaded = ?, attempts = 0, retry_at = 0
				WHERE account = ? AND track_id = ?`, isUpload, account, track.ID)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// EditedICloudTracks lists the linked tracks that Apple has newer values for.
func (l *Library) EditedICloudTracks(ctx context.Context, account string) ([]models.ICloudTrack, error) {
	return icloudWork(ctx, l.db, account, `song_id IS NOT NULL AND tags != seen AND retry_at <= ?`, now())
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
	_, err := q.ExecContext(ctx, `UPDATE icloud_tracks SET attempts = attempts + 1, error = ?,
		retry_at = ? + MIN(? << MIN(attempts, 16), ?) WHERE account = ? AND track_id = ?`,
		message, now(), int64(firstRetryDelay.Seconds()), int64(maxRetryDelay.Seconds()), account, trackID)
	return err
}

// icloudTags reads a track's values in Apple Music, now and when the song was last updated.
func icloudTags(ctx context.Context, tx *sql.Tx, account, trackID string) (tags models.ICloudTags, seen *models.ICloudTags, songID *int64, err error) {
	var tagsJSON string
	var seenJSON *string
	err = tx.QueryRowContext(ctx, `SELECT tags, seen, song_id FROM icloud_tracks WHERE account = ? AND track_id = ?`,
		account, trackID).Scan(&tagsJSON, &seenJSON, &songID)
	if err == nil {
		err = json.Unmarshal([]byte(tagsJSON), &tags)
	}
	if err == nil && seenJSON != nil {
		err = json.Unmarshal([]byte(*seenJSON), &seen)
	}
	return tags, seen, songID, err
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
		tags, _, linked, err := icloudTags(ctx, tx, account, trackID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && linked != nil {
			return nil
		}
		if err != nil {
			return err
		}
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
		if err := moveToICloudAlbum(ctx, tx, song.ID, artistIDs, tags); err != nil {
			return err
		}
		if err := linkICloudTrack(ctx, tx, account, trackID, song.ID, true); err != nil {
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

// markSynced comes last in a transaction, because the sync triggers undo it.
func markSynced(ctx context.Context, tx *sql.Tx, songID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE songs SET synced = 1, updated_at = ? WHERE id = ?`, now(), songID)
	return err
}

// artistIDsByCredit finds or creates the artists that a credit names. A credit that is the
// name of a known artist is one artist, such as "Tyler, The Creator".
func artistIDsByCredit(ctx context.Context, tx *sql.Tx, credit string) ([]int64, error) {
	names := parseArtists(credit)
	if whole := strings.TrimSpace(credit); len(names) > 1 {
		artist, err := findArtistByName(ctx, tx, whole)
		if err != nil {
			return nil, err
		}
		if artist != nil {
			return []int64{artist.ID}, nil
		}
	}
	ids := []int64{}
	for _, name := range names {
		id, err := findOrCreateArtist(ctx, tx, name)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func splitCredit(credit string) []string {
	var names []string
	for name := range strings.SplitSeq(credit, ",") {
		if name = strings.TrimSpace(name); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// knownProducers returns the producers that a composer tag names, or none if the library
// doesn't know all of them: an incomplete list would later replace the tag in Apple Music.
func knownProducers(ctx context.Context, tx *sql.Tx, composer string) ([]int64, error) {
	names := splitCredit(composer)
	for _, name := range names {
		found, err := queryFirst(ctx, tx, idDest, `SELECT id FROM producers WHERE LOWER(name) = LOWER(?)`, name)
		if err != nil || found == nil {
			return nil, err
		}
	}
	return findOrCreateProducers(ctx, tx, names)
}

// moveToICloudAlbum puts a song in the album that Apple Music names, found or created by its
// name and artist. It never changes an existing album, because other songs are in it.
func moveToICloudAlbum(ctx context.Context, tx *sql.Tx, songID int64, songArtistIDs []int64, tags models.ICloudTags) error {
	var albumID *int64
	if strings.TrimSpace(tags.Album) != "" {
		artistIDs, err := artistIDsByCredit(ctx, tx, tags.AlbumArtist)
		if err != nil {
			return err
		}
		if len(artistIDs) == 0 {
			// Only the lead artist, or each song with a guest would get an album of its own.
			artistIDs = songArtistIDs[:min(1, len(songArtistIDs))]
		}
		if len(artistIDs) == 0 {
			unknown, err := findOrCreateArtist(ctx, tx, "Unknown Artist")
			if err != nil {
				return err
			}
			artistIDs = []int64{unknown}
		}
		album, err := resolveOrCreateAlbum(ctx, tx, tags.Album, artistIDs, models.AlbumResolutionOpts{InheritArtworkFromSongID: &songID})
		if err != nil {
			return err
		}
		albumID = &album.ID
	}
	_, err := tx.ExecContext(ctx, `UPDATE songs SET album_id = ? WHERE id = ?`, albumID, songID)
	return err
}

// UpdateFromICloud applies the edits that the user made in Apple Music to the song, field by
// field. It returns whether it changed the song.
//
// Only a difference to the last values from Apple is an edit. The app writes some values
// differently than Apple, so a difference to the song proves nothing. An edit that says what
// the song already says is the app's own push coming back.
func (l *Library) UpdateFromICloud(ctx context.Context, account, trackID string) (changed bool, err error) {
	linked, err := queryFirst(ctx, l.db, idDest, `SELECT s.id FROM icloud_tracks t JOIN songs s ON s.id = t.song_id
		WHERE t.account = ? AND t.track_id = ? AND s.synced = 1`, account, trackID)
	if err != nil {
		return false, err
	}
	var local models.ICloudTags
	if linked != nil {
		// Read before the transaction, which is safe: a change after this resets synced.
		if local, err = l.pushedTags(ctx, *linked); err != nil {
			return false, err
		}
	}

	err = db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		changed = false
		tags, seen, songID, err := icloudTags(ctx, tx, account, trackID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (songID == nil || seen == nil) {
			return nil
		}
		if err != nil {
			return err
		}
		var synced bool
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(synced, 0) = 1 FROM songs WHERE id = ?`, *songID).Scan(&synced); err != nil {
			return err
		}
		// Edits that Apple doesn't have yet win over Apple's.
		if linked != nil && synced {
			if changed, err = applyICloudEdits(ctx, tx, *songID, tags, *seen, local); err != nil {
				return err
			}
		}
		if changed {
			if err := markSynced(ctx, tx, *songID); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE icloud_tracks SET seen = tags, attempts = 0, retry_at = 0, error = NULL
			WHERE account = ? AND track_id = ?`, account, trackID)
		return err
	})
	if err != nil {
		return false, err
	}
	if changed {
		l.WriteSongMetadata(context.WithoutCancel(ctx), *linked)
	}
	return changed, nil
}

// pushedTags returns what a push sends for the song.
func (l *Library) pushedTags(ctx context.Context, songID int64) (models.ICloudTags, error) {
	tags, _, err := l.SongTags(ctx, songID)
	return models.ICloudTags{Title: tags.Title, Artist: tags.Artist, Album: tags.Album, AlbumArtist: tags.AlbumArtist,
		Genre: tags.Genre, Composer: tags.Producers, Year: tags.Year, TrackNumber: tags.TrackNumber}, err
}

func applyICloudEdits(ctx context.Context, tx *sql.Tx, songID int64, tags, seen, local models.ICloudTags) (changed bool, err error) {
	set := func(column string, value any) error {
		changed = true
		_, err := tx.ExecContext(ctx, `UPDATE songs SET `+column+` = ? WHERE id = ?`, value, songID)
		return err
	}
	if edited(tags.Title, seen.Title, local.Title) && tags.Title != "" {
		if err := set("name", tags.Title); err != nil {
			return false, err
		}
	}
	if edited(tags.Genre, seen.Genre, local.Genre) {
		if err := set("genre", positive(&tags.Genre)); err != nil {
			return false, err
		}
	}
	if edited(tags.Year, seen.Year, local.Year) {
		if err := set("year", positive(&tags.Year)); err != nil {
			return false, err
		}
	}
	if edited(tags.TrackNumber, seen.TrackNumber, local.TrackNumber) {
		if err := set("track_number", positive(&tags.TrackNumber)); err != nil {
			return false, err
		}
	}
	if edited(tags.Artist, seen.Artist, local.Artist) {
		artistIDs, err := artistIDsByCredit(ctx, tx, tags.Artist)
		if err != nil {
			return false, err
		}
		if err := replaceLinks(ctx, tx, songArtists, songID, artistIDs, now()); err != nil {
			return false, err
		}
		changed = true
	}
	if edited(tags.Composer, seen.Composer, local.Composer) {
		// Without producers here, the tag may just name composers.
		producerIDs, err := knownProducers(ctx, tx, tags.Composer)
		if err == nil && local.Composer != "" {
			producerIDs, err = findOrCreateProducers(ctx, tx, splitCredit(tags.Composer))
		}
		if err != nil {
			return false, err
		}
		if len(producerIDs) > 0 || local.Composer != "" {
			if err := replaceLinks(ctx, tx, songProducers, songID, producerIDs, now()); err != nil {
				return false, err
			}
			changed = true
		}
	}
	if edited(tags.Album, seen.Album, local.Album) ||
		tags.Album != "" && edited(tags.AlbumArtist, seen.AlbumArtist, local.AlbumArtist) {
		artists, err := artistsByOwner(ctx, tx, songArtists, []int64{songID})
		if err != nil {
			return false, err
		}
		if err := moveToICloudAlbum(ctx, tx, songID, artistIDsOf(artists[songID]), tags); err != nil {
			return false, err
		}
		changed = true
	}
	return changed, nil
}

func edited[T comparable](tag, seen, local T) bool { return tag != seen && tag != local }
