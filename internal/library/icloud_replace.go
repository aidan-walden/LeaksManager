package library

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

// ErrReplacementDropped means that the user undid an upgrade or deleted the song while its new
// version was on its way.
var ErrReplacementDropped = errors.New("this song got its earlier file back while the new version was uploaded, so Apple Music has both now. Delete the one there that you don't want")

// forgetUploadAfter is how long an upload that didn't turn up can still do so.
const forgetUploadAfter = 30 * 24 * time.Hour

// wantICloudReplacement notes that a song's tracks in iCloud have the audio of oldPath, while
// the song now has newPath.
func wantICloudReplacement(ctx context.Context, tx *sql.Tx, songID int64, oldPath, newPath string, durationMS int) error {
	// Back to what iCloud has, so there is nothing to do. If a new version is there already, both
	// tracks stay, and the new one never becomes a song.
	settled, err := queryAll(ctx, tx, func(id *string) []any { return []any{id} }, `DELETE FROM icloud_replacements
		WHERE song_id = ? AND had_file = ? AND state != 'linked' RETURNING old_track_id`, songID, newPath)
	if err != nil {
		return err
	}
	skip, err := json.Marshal(settled)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE icloud_replacements SET state = 'wanted' WHERE song_id = ? AND state = 'kept'`, songID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO icloud_replacements (old_track_id, account, song_id, had_file, old_duration_ms)
		SELECT track_id, account, ?1, ?2, CASE WHEN duration_ms > 0 THEN duration_ms ELSE ?3 END FROM icloud_tracks
			WHERE song_id = ?1 AND presence != 'gone' AND track_id NOT IN (SELECT value FROM json_each(?4))
		UNION ALL
		SELECT icloud_id, NULL, ?1, ?2, ?3 FROM songs WHERE id = ?1 AND COALESCE(icloud_id, '') != ''
			AND icloud_id NOT IN (SELECT track_id FROM icloud_tracks WHERE song_id IS NULL OR song_id = ?1) AND icloud_id NOT IN (SELECT value FROM json_each(?4))`,
		songID, oldPath, durationMS, string(skip))
	return err
}

// wantLatestAudio is for a track that the song just got, with the audio of sent. The user can
// have upgraded the song, or undone that, since the upload began.
func wantLatestAudio(ctx context.Context, tx *sql.Tx, account string, songID int64, sent string, track models.ICloudTrack) error {
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO icloud_replacements (old_track_id, account, song_id, had_file, old_duration_ms)
		SELECT ?1, ?2, id, ?3, ?4 FROM songs WHERE id = ?5 AND filepath != ?3 AND ?3 != ''`, track.ID, account, sent, track.DurationMS, songID)
	return err
}

// audioOfTrack returns the file that a track most likely has, if it was found by its name. Call
// it before the song is linked to it. The song had it when an earlier
// track of it in the account was up to date. Otherwise it is the oldest file that is as long: an
// upgrade often doesn't change the length, and only what comes from the app has the new audio.
func audioOfTrack(ctx context.Context, tx *sql.Tx, account string, songID int64, track models.ICloudTrack) (string, error) {
	path, err := queryFirst(ctx, tx, func(p *string) []any { return []any{p} }, `SELECT path FROM (
			SELECT 0 AS place, -t.rowid AS age, COALESCE(r.had_file, s.filepath) AS path FROM icloud_tracks t JOIN songs s ON s.id = t.song_id
				LEFT JOIN icloud_replacements r ON r.old_track_id = t.track_id WHERE t.song_id = ?1 AND t.account = ?2 AND t.track_id != ?3
			UNION ALL SELECT 1, id, path FROM replaced_files WHERE song_id = ?1 AND ABS(duration * 1000 - ?4) < ?5
			UNION ALL SELECT 2, 0, filepath FROM songs WHERE id = ?1) ORDER BY place, age LIMIT 1`,
		songID, account, track.ID, track.DurationMS, sameLength)
	return deref(path), err
}

func queryICloudVersions(ctx context.Context, q db.Querier, where string, args ...any) ([]models.ICloudNewVersion, error) {
	type row struct {
		id   int64
		data string
	}
	rows, err := queryAll(ctx, q, func(r *row) []any { return []any{&r.id, &r.data} },
		`SELECT id, data FROM icloud_new_versions WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	all := make([]models.ICloudNewVersion, len(rows))
	for i, r := range rows {
		if err := json.Unmarshal([]byte(r.data), &all[i]); err != nil {
			return nil, err
		}
		all[i].ID = r.id
	}
	return all, nil
}

// mayBeNewVersion returns whether a track without a song may be a new version of one, whose
// upload isn't confirmed. Until a push finds that out, it must not become a song.
func mayBeNewVersion(ctx context.Context, q db.Querier, account string) (func(models.ICloudTrack) bool, error) {
	versions, err := queryICloudVersions(ctx, q, `account = ?`, account)
	return func(track models.ICloudTrack) bool {
		return slices.ContainsFunc(versions, func(v models.ICloudNewVersion) bool { return v.MayBe(track) })
	}, err
}

// ICloudReplacements lists what is left to do for a song in an account: first what has begun.
// It leaves out what can't be done, because Apple doesn't take the format.
func (l *Library) ICloudReplacements(ctx context.Context, account string, songID int64) ([]models.ICloudReplacement, error) {
	type row struct {
		models.ICloudReplacement
		version *int64
	}
	rows, err := queryAll(ctx, l.db, func(r *row) []any { return []any{&r.OldID, &r.HadFile, &r.State, &r.OldDurationMS, &r.version} },
		`SELECT old_track_id, had_file, state, old_duration_ms, version_id FROM icloud_replacements
		 WHERE song_id = ?1 AND COALESCE(account, ?2) = ?2 AND state NOT IN ('elsewhere', 'kept')
			AND NOT (state = 'wanted' AND EXISTS (SELECT 1 FROM songs WHERE id = ?1 AND (`+notUploadable+`)))
		 ORDER BY state = 'wanted', rowid`, songID, account)
	if err != nil {
		return nil, err
	}
	all := make([]models.ICloudReplacement, len(rows))
	for i, r := range rows {
		all[i] = r.ICloudReplacement
		if r.version == nil {
			continue
		}
		versions, err := queryICloudVersions(ctx, l.db, `id = ?`, *r.version)
		if err != nil {
			return nil, err
		}
		if len(versions) > 0 {
			all[i].Version = &versions[0]
		}
	}
	return all, nil
}

// RefreshICloudReplacements goes by the list that a push starts with: a track that was not
// in an earlier one can be replaced after all.
func (l *Library) RefreshICloudReplacements(ctx context.Context, account string, tracks []models.ICloudTrack) error {
	listed, err := json.Marshal(trackIDs(tracks))
	if err != nil {
		return err
	}
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		_, err = tx.ExecContext(ctx, `UPDATE icloud_replacements SET account = ?, state = CASE WHEN state = 'elsewhere' THEN 'wanted' ELSE state END
			WHERE old_track_id IN (SELECT value FROM json_each(?))`, account, string(listed))
		if err != nil {
			return err
		}
		// The user deleted these songs here, which leaves iCloud as it is.
		if _, err := tx.ExecContext(ctx, `DELETE FROM icloud_replacements WHERE song_id IS NULL`); err != nil {
			return err
		}
		return seeReplacements(ctx, tx, account)
	})
}

// seeReplacements notes which account the user is signed in to. The tracks in the others have
// to wait, and until then their songs don't count as changed.
func seeReplacements(ctx context.Context, tx *sql.Tx, account string) error {
	_, err := tx.ExecContext(ctx, `UPDATE icloud_replacements SET away = COALESCE(account, ?1) != ?1`, account)
	return err
}

// StartICloudVersion has to be called before an upload, so that a crash loses nothing. It sets
// the version's ID.
func (l *Library) StartICloudVersion(ctx context.Context, account string, r *models.ICloudReplacement) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		data, err := json.Marshal(r.Version)
		if err != nil {
			return err
		}
		r.Version.ID, err = insert(ctx, tx, `INSERT INTO icloud_new_versions (account, started_at, data) VALUES (?, ?, ?)`, account, r.Version.StartedAt, string(data))
		if err != nil {
			return err
		}
		r.State = models.ReplacementUploading
		return checkReplaced(tx.ExecContext(ctx, `UPDATE icloud_replacements SET state = ?, version_id = ?, old_duration_ms = ?
			WHERE old_track_id = ? AND state = 'wanted' AND song_id IS NOT NULL`, r.State, r.Version.ID, r.OldDurationMS, r.OldID))
	})
}

func checkReplaced(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return cmp.Or(err, ErrReplacementDropped)
	}
	return nil
}

// SaveICloudVersion stores what was found out about an upload.
func (l *Library) SaveICloudVersion(ctx context.Context, v models.ICloudNewVersion) error {
	return saveICloudVersion(ctx, l.db, v)
}

func saveICloudVersion(ctx context.Context, q db.Querier, v models.ICloudNewVersion) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `UPDATE icloud_new_versions SET data = ? WHERE id = ?`, string(data), v.ID)
	return err
}

// SaveICloudReplacement stores how far a replacement is, together with its version. Back in an
// earlier state, it loses that, which then counts as given up.
func (l *Library) SaveICloudReplacement(ctx context.Context, r models.ICloudReplacement) error {
	err := db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		if r.Version == nil {
			return checkReplaced(tx.ExecContext(ctx, `UPDATE icloud_replacements SET state = ?, version_id = NULL WHERE old_track_id = ?`, r.State, r.OldID))
		}
		if err := saveICloudVersion(ctx, tx, *r.Version); err != nil {
			return err
		}
		keep := r.State == models.ReplacementUploading || r.State == models.ReplacementUploaded || r.State == models.ReplacementLinked
		return checkReplaced(tx.ExecContext(ctx, `UPDATE icloud_replacements SET state = ?1, version_id = CASE WHEN ?2 THEN ?3 END
			WHERE old_track_id = ?4 AND version_id = ?3 AND song_id IS NOT NULL`, r.State, keep, r.Version.ID, r.OldID))
	})
	if errors.Is(err, ErrReplacementDropped) && r.Version != nil { // Its track is still there.
		return cmp.Or(saveICloudVersion(ctx, l.db, *r.Version), err)
	}
	return err
}

// ICloudVersions lists the uploads that a replacement counts on, and those that none does any
// more, but that can still turn up.
func (l *Library) ICloudVersions(ctx context.Context, account string) (active, givenUp []models.ICloudNewVersion, err error) {
	const isGivenUp = `id NOT IN (SELECT version_id FROM icloud_replacements WHERE version_id IS NOT NULL)`
	old, err := queryICloudVersions(ctx, l.db, `started_at < ? AND `+isGivenUp, time.Now().Add(-forgetUploadAfter).Unix())
	if err != nil {
		return nil, nil, err
	}
	for _, v := range old {
		if err := l.ForgetICloudVersion(ctx, v); err != nil {
			return nil, nil, err
		}
	}
	if active, err = queryICloudVersions(ctx, l.db, `account = ? AND NOT `+isGivenUp, account); err != nil {
		return nil, nil, err
	}
	givenUp, err = queryICloudVersions(ctx, l.db, `account = ? AND `+isGivenUp, account)
	return active, givenUp, err
}

// ForgetICloudVersion is for an upload that left nothing in iCloud, or nothing that is unknown.
func (l *Library) ForgetICloudVersion(ctx context.Context, v models.ICloudNewVersion) error {
	if _, err := l.db.ExecContext(ctx, `DELETE FROM icloud_new_versions WHERE id = ?`, v.ID); err != nil {
		return err
	}
	l.dropUnusedFile(ctx, v.File)
	return nil
}

// AdoptICloudVersion is for an upload that turned up after the app gave up on it. It returns
// whether the song still needs it.
func (l *Library) AdoptICloudVersion(ctx context.Context, v models.ICloudNewVersion) (adopted bool, err error) {
	err = db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		if err := saveICloudVersion(ctx, tx, v); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `UPDATE icloud_replacements SET state = 'uploaded', version_id = ? WHERE old_track_id = ?
			AND state IN ('wanted', 'uploading') AND EXISTS (SELECT 1 FROM songs WHERE id = song_id AND filepath = ?)`, v.ID, v.OldID, v.File)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		adopted = n > 0
		return err
	})
	return adopted, err
}

// ICloudTrackInUse reports whether a song other than the given one has a track.
func (l *Library) ICloudTrackInUse(ctx context.Context, trackID string, exceptSongID int64) (used bool, err error) {
	err = l.db.QueryRowContext(ctx, `SELECT EXISTS (`+usersOfTrack+`)`, trackID, exceptSongID).Scan(&used)
	return used, err
}

const usersOfTrack = `SELECT 1 FROM songs WHERE icloud_id = ?1 AND id != ?2
	UNION ALL SELECT 1 FROM icloud_tracks WHERE track_id = ?1 AND song_id != ?2`

// ICloudArtworkChanged reports whether the user changed the artwork of a track in Apple Music
// since the app first saw it.
func (l *Library) ICloudArtworkChanged(ctx context.Context, account, trackID string) (bool, error) {
	changed, err := queryFirst(ctx, l.db, func(c *bool) []any { return []any{c} },
		`SELECT artwork_seen != '' AND artwork != artwork_seen FROM icloud_tracks WHERE account = ? AND track_id = ?`, account, trackID)
	return deref(changed), err
}

// LinkICloudReplacement moves the song to its new track, after that was confirmed. From here
// on the old track is only something to delete. oldGone means that it isn't there any more, so
// that its last values couldn't be carried over.
func (l *Library) LinkICloudReplacement(ctx context.Context, account string, songID int64, r models.ICloudReplacement, track models.ICloudTrack, oldGone bool) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		err := checkReplaced(tx.ExecContext(ctx, `UPDATE icloud_replacements SET state = 'linked'
			WHERE old_track_id = ? AND version_id = ? AND song_id = ?`, r.OldID, r.Version.ID, songID))
		if err != nil {
			return err
		}
		if err := ignoreICloudTrack(ctx, tx, r.OldID); err != nil {
			return err
		}
		// The old track can have got later values since the upload, from either side. Both sides
		// agreed on those, so they must not look like the user's edits here. But one that the new
		// track lacks has to be sent again, if the old track was gone before it was carried over.
		push := r.Version.Push
		old, err := icloudLinkOf(ctx, tx, account, r.OldID)
		if err != nil {
			return err
		}
		if old != nil && old.seen != nil && push.Edit != nil {
			var agreed, uploaded models.ICloudTags
			old.base.Apply(&agreed)
			push.Base.Apply(&uploaded)
			var missing fields
			if oldGone {
				missing = differences(agreed, uploaded) & differences(track.Tags, *old.seen) &^ differences(track.Tags, r.Version.Tags)
			}
			(fieldsOf(old.base) &^ fieldsOf(*push.Edit) &^ missing).copyTo(&push.Base, agreed)
			// The new track's baseline is made from this one.
			seen := *old.seen
			missing.edit(r.Version.Tags).Apply(&seen)
			if err := saveBaselines(ctx, tx, account, r.OldID, seen, old.base); err != nil {
				return err
			}
		}
		if err := l.markUploaded(ctx, tx, account, songID, track, push); err != nil {
			return err
		}
		if old != nil && old.seen != nil { // for the case that the song gets the old track back
			if err := saveBaselines(ctx, tx, account, r.OldID, *old.seen, old.base); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE icloud_tracks SET song_id = NULL WHERE account = ? AND track_id = ?`, account, r.OldID); err != nil {
			return err
		}
		// What changed here since the upload only went to the old track.
		_, err = tx.ExecContext(ctx, `UPDATE songs SET synced = 0 WHERE id = ? AND synced = 1 AND change_count != ?`, songID, push.ChangeCount)
		return err
	})
}

// UnlinkICloudReplacement gives a song its old track back, because the user deleted the new one
// before the old one was gone.
func (l *Library) UnlinkICloudReplacement(ctx context.Context, account string, songID int64, r models.ICloudReplacement, old models.ICloudTrack) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error { return unlinkICloudReplacement(ctx, tx, account, songID, r, old) })
}

// restoreOldTrack does the same when the sync to the app notices first that the new track is gone.
func restoreOldTrack(ctx context.Context, tx *sql.Tx, account string, gone goneTrack) (restored bool, err error) {
	type row struct {
		models.ICloudReplacement
		models.ICloudTrack
		tags    string
		version int64
	}
	found, err := queryAll(ctx, tx, func(r *row) []any {
		return []any{&r.version, &r.ICloudTrack.ID, &r.CloudID, &r.tags, &r.DurationMS, &r.Artwork}
	}, `SELECT r.version_id, t.track_id, t.cloud_id, t.tags, t.duration_ms, t.artwork
		FROM icloud_replacements r JOIN icloud_new_versions v ON v.id = r.version_id JOIN icloud_tracks t ON t.track_id = r.old_track_id AND t.account = ?1
		WHERE r.song_id = ?2 AND r.state = 'linked' AND v.data ->> 'TrackID' = ?3 AND t.presence = 'listed' AND t.song_id IS NULL`, account, gone.songID, gone.id)
	if err != nil || len(found) == 0 {
		return false, err
	}
	old := found[0].ICloudTrack
	if err := json.Unmarshal([]byte(found[0].tags), &old.Tags); err != nil {
		return false, err
	}
	r := models.ICloudReplacement{OldID: old.ID, Version: &models.ICloudNewVersion{ID: found[0].version, TrackID: gone.id}}
	return true, unlinkICloudReplacement(ctx, tx, account, gone.songID, r, old)
}

func unlinkICloudReplacement(ctx context.Context, tx *sql.Tx, account string, songID int64, r models.ICloudReplacement, old models.ICloudTrack) error {
	err := checkReplaced(tx.ExecContext(ctx, `UPDATE icloud_replacements SET state = 'wanted', version_id = NULL
			WHERE old_track_id = ? AND version_id = ? AND song_id = ?`, r.OldID, r.Version.ID, songID))
	if err != nil {
		return err
	}
	for _, statement := range []string{
		`DELETE FROM icloud_replacements WHERE old_track_id = ?2`,
		`DELETE FROM icloud_replacements WHERE old_track_id = ?1 AND had_file = (SELECT filepath FROM songs WHERE id = song_id)`,
		`DELETE FROM icloud_tracks WHERE track_id = ?2`,
		`DELETE FROM icloud_deleted WHERE track_id = ?1`,
		`DELETE FROM icloud_new_versions WHERE id = ?3`,
	} {
		if _, err := tx.ExecContext(ctx, statement, r.OldID, r.Version.TrackID, r.Version.ID); err != nil {
			return err
		}
	}
	var known bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM icloud_accounts WHERE account = ?)`, account).Scan(&known); err != nil {
		return err
	}
	if !known {
		_, err = tx.ExecContext(ctx, `UPDATE songs SET icloud_id = ? WHERE id = ?`, old.ID, songID)
	} else if err = saveICloudTrack(ctx, tx, account, old); err == nil {
		// What the two agreed on last is still in its row.
		var link *icloudLink
		if link, err = icloudLinkOf(ctx, tx, account, old.ID); err == nil && link.seen != nil {
			err = linkICloudTrack(ctx, tx, account, old.ID, songID, *link.seen, link.base)
		} else if err == nil {
			err = linkKnownSong(ctx, tx, account, old.ID, songID)
		}
	}
	if err != nil {
		return err
	}
	// Edits since then only went to the new track.
	_, err = tx.ExecContext(ctx, `UPDATE songs SET synced = 0 WHERE id = ?`, songID)
	return err
}

// FinishICloudReplacement forgets a replacement: the old track is deleted, or there is
// nothing left that can be done about it.
func (l *Library) FinishICloudReplacement(ctx context.Context, r models.ICloudReplacement) error {
	err := db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM icloud_replacements WHERE old_track_id = ?`, r.OldID); err != nil {
			return err
		}
		// If another song has the old track, that goes on as usual.
		_, err := tx.ExecContext(ctx, `DELETE FROM icloud_deleted WHERE track_id = ?1 AND EXISTS (`+usersOfTrack+`)`, r.OldID, 0)
		return err
	})
	if err != nil {
		return err
	}
	return l.ForgetICloudVersion(ctx, *r.Version)
}

// IgnoreICloudTrack keeps a track that an upload left behind from becoming a song.
func (l *Library) IgnoreICloudTrack(ctx context.Context, trackID string) error {
	return ignoreICloudTrack(ctx, l.db, trackID)
}

func ignoreICloudTrack(ctx context.Context, q db.Querier, trackID string) error {
	_, err := q.ExecContext(ctx, `INSERT OR IGNORE INTO icloud_deleted (track_id) VALUES (?)`, trackID)
	return err
}

// SongFile returns the full path of a file that a song has or had, or "" if it is gone.
func (l *Library) SongFile(ctx context.Context, relPath string) (string, error) {
	replaced, err := queryFirst(ctx, l.db, idDest, `SELECT id FROM replaced_files WHERE path = ? ORDER BY id DESC`, relPath)
	if err != nil {
		return "", err
	}
	return storage.FindReplaced(l.staticPath, relPath, deref(replaced)), nil
}

// UploadableToICloud reports whether Apple takes the format of a file, going by its name.
func UploadableToICloud(relPath string) bool {
	switch strings.ToLower(filepath.Ext(relPath)) {
	case ".ogg", ".oga", ".opus", ".wav", ".aif", ".aiff", ".aifc":
		return false
	}
	return true
}
