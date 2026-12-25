package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

// beingUploaded holds for a row of icloud_tracks that is, or may be, the new version of a
// song that has another track until the upload is confirmed.
const beingUploaded = `EXISTS (SELECT 1 FROM icloud_replacements r WHERE r.state IN ('uploading', 'uploaded')
	AND COALESCE(r.account, icloud_tracks.account) = icloud_tracks.account AND r.old_track_id != icloud_tracks.track_id
	AND (r.new_track_id = icloud_tracks.track_id OR r.new_cloud_id = icloud_tracks.cloud_id
		OR r.new_cloud_id IS NULL AND icloud_tracks.tags ->> 'title' = r.title AND ABS(icloud_tracks.duration_ms - r.duration_ms) < 2000
			AND icloud_tracks.cloud_id NOT IN (SELECT value FROM json_each(r.before))))`

// wantICloudReplacement notes that a song's tracks in iCloud have the audio of oldPath, while
// the song now has newPath.
func wantICloudReplacement(ctx context.Context, tx *sql.Tx, songID int64, oldPath, newPath string, durationMS int) error {
	// Back to what iCloud has, so there is nothing to do.
	settled, err := queryAll(ctx, tx, func(id *string) []any { return []any{id} }, `DELETE FROM icloud_replacements
		WHERE song_id = ? AND had_file = ? AND state IN ('wanted', 'elsewhere') RETURNING old_track_id`, songID, newPath)
	if err != nil {
		return err
	}
	skip, err := json.Marshal(settled)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO icloud_replacements (old_track_id, account, song_id, had_file, old_duration_ms)
		SELECT track_id, account, ?1, ?2, CASE WHEN duration_ms > 0 THEN duration_ms ELSE ?3 END FROM icloud_tracks
			WHERE song_id = ?1 AND presence != 'gone' AND track_id NOT IN (SELECT value FROM json_each(?4))
		UNION ALL
		SELECT icloud_id, NULL, ?1, ?2, ?3 FROM songs WHERE id = ?1 AND COALESCE(icloud_id, '') != ''
			AND icloud_id NOT IN (SELECT track_id FROM icloud_tracks) AND icloud_id NOT IN (SELECT value FROM json_each(?4))`,
		songID, oldPath, durationMS, string(skip))
	return err
}

// wantLatestAudio is for a track that the song just got, with the audio of sent. The user can
// have upgraded the song, or undone that, since the upload began.
func wantLatestAudio(ctx context.Context, tx *sql.Tx, songID int64, sent string, durationMS int) error {
	path, err := queryFirst(ctx, tx, func(p *string) []any { return []any{p} }, `SELECT filepath FROM songs WHERE id = ?`, songID)
	if err != nil || path == nil || sent == "" || *path == sent {
		return err
	}
	return wantICloudReplacement(ctx, tx, songID, sent, *path, durationMS)
}

func queryReplacements(ctx context.Context, q db.Querier, where string, args ...any) ([]models.ICloudReplacement, error) {
	type row struct {
		models.ICloudReplacement
		before, push, oldTags string
	}
	rows, err := queryAll(ctx, q, func(r *row) []any {
		return []any{&r.OldID, &r.SongID, &r.HadFile, &r.State, &r.OldDurationMS, &r.Title, &r.DurationMS, &r.SentFile, &r.SentHash, &r.before,
			&r.NewCloudID, &r.NewTrackID, &r.push, &r.AdoptedAt, &r.oldTags}
	}, `SELECT old_track_id, song_id, had_file, state, old_duration_ms, title, duration_ms, sent_file, sent_hash, before,
		COALESCE(new_cloud_id, 0), COALESCE(new_track_id, ''), COALESCE(push, '{}'), adopted_at, old_tags
		FROM icloud_replacements WHERE `+where+` ORDER BY state = 'wanted', rowid`, args...)
	if err != nil {
		return nil, err
	}
	all := make([]models.ICloudReplacement, len(rows))
	for i, r := range rows {
		if err := json.Unmarshal([]byte(r.before), &r.Before); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(r.push), &r.Push); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(r.oldTags), &r.OldTags); err != nil {
			return nil, err
		}
		all[i] = r.ICloudReplacement
	}
	return all, nil
}

// ICloudReplacements lists what is left to do for a song in an account: first what has
// begun. Tracks that Apple lists again count again.
func (l *Library) ICloudReplacements(ctx context.Context, account string, songID int64) ([]models.ICloudReplacement, error) {
	return queryReplacements(ctx, l.db, `song_id = ? AND COALESCE(account, ?2) = ?2 AND state != 'elsewhere'`, songID, account)
}

// OrphanedICloudReplacements lists the uploads that had begun when their song was deleted.
func (l *Library) OrphanedICloudReplacements(ctx context.Context, account string) ([]models.ICloudReplacement, error) {
	return queryReplacements(ctx, l.db, `song_id IS NULL AND COALESCE(account, ?1) = ?1`, account)
}

// RefreshICloudReplacements goes by the list that a push starts with: a track that was not
// in an earlier one can be replaced after all.
func (l *Library) RefreshICloudReplacements(ctx context.Context, account string, tracks []models.ICloudTrack) error {
	ids := make([]string, len(tracks))
	for i, track := range tracks {
		ids[i] = track.ID
	}
	listed, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		_, err = tx.ExecContext(ctx, `UPDATE icloud_replacements SET account = ?, state = CASE WHEN state = 'elsewhere' THEN 'wanted' ELSE state END
			WHERE old_track_id IN (SELECT value FROM json_each(?))`, account, string(listed))
		if err != nil {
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

// SkipICloudReplacement leaves iCloud alone, because Apple doesn't list the old track.
func (l *Library) SkipICloudReplacement(ctx context.Context, oldID string) error {
	_, err := l.db.ExecContext(ctx, `UPDATE icloud_replacements SET state = 'elsewhere' WHERE old_track_id = ? AND state = 'wanted'`, oldID)
	return err
}

// SaveICloudReplacement stores how far a replacement is. It has to be called before each
// step that Apple sees, so that a crash loses nothing.
func (l *Library) SaveICloudReplacement(ctx context.Context, r models.ICloudReplacement) error {
	before, err := json.Marshal(nonNil(r.Before))
	if err != nil {
		return err
	}
	push, err := json.Marshal(r.Push)
	if err != nil {
		return err
	}
	oldTags, err := json.Marshal(r.OldTags)
	if err != nil {
		return err
	}
	_, err = l.db.ExecContext(ctx, `UPDATE icloud_replacements SET state = ?, old_duration_ms = ?, title = ?, duration_ms = ?, sent_file = ?, sent_hash = ?, before = ?,
		new_cloud_id = ?, new_track_id = ?, push = ?, adopted_at = ?, old_tags = ? WHERE old_track_id = ?`,
		r.State, r.OldDurationMS, r.Title, r.DurationMS, r.SentFile, r.SentHash, string(before), positive(&r.NewCloudID), positive(&r.NewTrackID), string(push), r.AdoptedAt, string(oldTags), r.OldID)
	return err
}

// LinkICloudReplacement moves the song to its new track, after that was confirmed. From here
// on the old track is only something to delete. If the user deleted the song in the
// meantime, neither track comes back, and both stay in iCloud.
func (l *Library) LinkICloudReplacement(ctx context.Context, account string, r models.ICloudReplacement, track models.ICloudTrack) (linked bool, err error) {
	err = db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		var path *string
		if r.SongID != nil {
			if path, err = queryFirst(ctx, tx, func(p *string) []any { return []any{p} }, `SELECT filepath FROM songs WHERE id = ?`, *r.SongID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO icloud_deleted (track_id) VALUES (?)`, r.OldID); err != nil {
			return err
		}
		if path == nil {
			linked = false
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO icloud_deleted (track_id) VALUES (?)`, track.ID); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `DELETE FROM icloud_replacements WHERE old_track_id = ?`, r.OldID)
			return err
		}
		linked = true
		// A sync since the upload can have brought down edits of the old track. Both sides agreed
		// on those, so they must not look like the user's edits here.
		old, err := icloudLinkOf(ctx, tx, account, r.OldID)
		if err != nil {
			return err
		}
		if old != nil && old.listed && old.seen != nil && r.Push.Edit != nil {
			moved := differences(*old.seen, r.OldTags) &^ fieldsOf(*r.Push.Edit) & fieldsOf(old.base)
			var agreed models.ICloudTags
			old.base.Apply(&agreed)
			moved.copyTo(&r.Push.Base, agreed)
		}
		if err := l.markUploaded(ctx, tx, account, *r.SongID, track, r.Push); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE icloud_tracks SET song_id = NULL WHERE account = ? AND track_id = ?`, account, r.OldID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE icloud_replacements SET state = 'linked' WHERE old_track_id = ?`, r.OldID)
		return err
	})
	return linked && err == nil, err
}

// FinishICloudReplacement forgets a replacement: the old track is deleted, or there is
// nothing left that can be done about it.
func (l *Library) FinishICloudReplacement(ctx context.Context, r models.ICloudReplacement) error {
	if _, err := l.db.ExecContext(ctx, `DELETE FROM icloud_replacements WHERE old_track_id = ?`, r.OldID); err != nil {
		return err
	}
	l.dropUnusedFile(ctx, r.SentFile)
	return nil
}

// IgnoreICloudTrack keeps a track that an upload left behind from becoming a song.
func (l *Library) IgnoreICloudTrack(ctx context.Context, trackID string) error {
	_, err := l.db.ExecContext(ctx, `INSERT OR IGNORE INTO icloud_deleted (track_id) VALUES (?)`, trackID)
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
