package library

import (
	"context"
	"database/sql"
	"errors"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
)

// toPush selects the songs that changed since the last Apple Music sync. A song that the user
// deleted in Apple Music isn't one, whatever changes.
const toPush = ` FROM songs WHERE synced = 0 AND NOT (` + deletedInAppleMusic + `)`

// UnsyncedSongIDs lists the songs to push. Edits come before uploads, which can take so long
// that what is known about the other tracks gets old.
func (l *Library) UnsyncedSongIDs(ctx context.Context) ([]int64, error) {
	return queryAll(ctx, l.db, idDest, `SELECT id`+toPush+` ORDER BY icloud_id IS NULL, id`)
}

// MarkSongSynced saves the song's ID in the Music app. The song stays unsynced if it changed
// after changeCount was read, because Apple Music lacks that change.
//
// It must not write a column that the sync triggers watch, such as name or album_id, because
// they would reset `synced` straight away.
func (l *Library) MarkSongSynced(ctx context.Context, songID int64, appleMusicID string, changeCount int64) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE songs SET apple_music_id = ?, updated_at = ? WHERE id = ?`, appleMusicID, now(), songID)
		if err != nil {
			return err
		}
		return markPushed(ctx, tx, songID, changeCount)
	})
}

func markPushed(ctx context.Context, tx *sql.Tx, songID, changeCount int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE songs SET synced = 1 WHERE id = ? AND change_count = ?`, songID, changeCount)
	return err
}

// PrepareICloudPush says what to push for a song. If the sync to the app is on, it first
// applies what changed in Apple Music, so that the push can't undo it: call
// RefreshICloudTracks before.
func (l *Library) PrepareICloudPush(ctx context.Context, account string, songID int64) (push models.ICloudPush, err error) {
	state, err := l.ICloudAccount(ctx, account)
	if err != nil {
		return push, err
	}
	if state.Enabled {
		track, err := queryFirst(ctx, l.db, func(id *string) []any { return []any{id} },
			`SELECT track_id FROM icloud_tracks WHERE account = ? AND song_id = ? AND tags != seen AND presence = 'listed'`, account, songID)
		if err != nil {
			return push, err
		}
		if track != nil {
			if _, err := l.UpdateFromICloud(ctx, account, *track); err != nil {
				return push, err
			}
		}
	}
	err = db.InTx(ctx, l.db, func(tx *sql.Tx) error { // so that the values and the count match
		song, err := songValuesOf(ctx, tx, songID)
		if err != nil {
			return err
		}
		push = models.ICloudPush{ID: song.iCloudID, Values: song.ICloudTags, ChangeCount: song.changeCount}
		// The song's own ID can be from another account.
		link, err := findICloudLink(ctx, tx, account, songID)
		if err != nil || link == nil {
			return err
		}
		push.ID, push.Known = link.trackID, true
		if link.seen != nil && link.base != nil {
			push.Edit = song.changed(*link.seen, *link.base).edit(song.ICloudTags)
		}
		return nil
	})
	return push, err
}

// RefreshICloudTracks stores the list that a push starts with. Only the sync to the app adds
// tracks and stores the revision, so it still gets all of this again.
func (l *Library) RefreshICloudTracks(ctx context.Context, account string, tracks []models.ICloudTrack) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		known, err := queryAll(ctx, tx, func(id *string) []any { return []any{id} },
			`SELECT track_id FROM icloud_tracks WHERE account = ?`, account)
		if err != nil || len(known) == 0 {
			return err
		}
		isKnown := make(map[string]bool, len(known))
		for _, id := range known {
			isKnown[id] = true
		}
		for _, track := range tracks {
			if isKnown[track.ID] {
				if err := saveICloudTrack(ctx, tx, account, track); err != nil {
					return err
				}
			}
		}
		return linkICloudSongs(ctx, tx, account)
	})
}

// MissICloudSong notes that Apple's list lacks a song's track. The sync to the app finds out
// whether that is a mistake. If it is off, the track counts as deleted until it is listed
// again: nothing is lost by that, and the song isn't uploaded twice.
func (l *Library) MissICloudSong(ctx context.Context, account, trackID string) error {
	_, err := l.db.ExecContext(ctx, `UPDATE icloud_tracks SET attempts = 0, retry_at = 0,
		presence = CASE WHEN (SELECT enabled FROM icloud_accounts a WHERE a.account = ?1) THEN 'unlisted' ELSE 'gone' END
		WHERE account = ?1 AND track_id = ?2 AND presence = 'listed'`, account, trackID)
	return err
}

// MarkSongUploaded stores a push that Apple accepted. track is what Apple has now. The values
// that were sent become the ones that both sides agree on, not what the song says by now.
func (l *Library) MarkSongUploaded(ctx context.Context, account string, songID int64, track models.ICloudTrack, push models.ICloudPush) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		var exists, known bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM songs WHERE id = ?), EXISTS (SELECT 1 FROM icloud_accounts WHERE account = ?)`,
			songID, account).Scan(&exists, &known)
		if err != nil {
			return err
		}
		switch {
		case track.ID == "": // The upload couldn't be read back. The sync finds it by name.
			_, err = tx.ExecContext(ctx, `UPDATE songs SET icloud_id = NULL WHERE id = ?`, songID)
		case !exists: // The user deleted it in the meantime, so it must not come back.
			_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO icloud_deleted (track_id) VALUES (?)`, track.ID)
			return err
		case !known:
			_, err = tx.ExecContext(ctx, `UPDATE songs SET icloud_id = ? WHERE id = ?`, track.ID, songID)
		default:
			err = l.linkPushedTrack(ctx, tx, account, songID, track, push)
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE songs SET updated_at = ? WHERE id = ?`, now(), songID); err != nil {
			return err
		}
		return markPushed(ctx, tx, songID, push.ChangeCount)
	})
}

func (l *Library) linkPushedTrack(ctx context.Context, tx *sql.Tx, account string, songID int64, track models.ICloudTrack, push models.ICloudPush) error {
	if err := saveICloudTrack(ctx, tx, account, track); err != nil {
		return err
	}
	seen := track.Tags
	if push.Edit != nil {
		// A field that wasn't sent can have an edit from Apple Music that isn't here yet.
		link, err := findICloudLink(ctx, tx, account, songID)
		if err != nil {
			return err
		}
		if link != nil && link.seen != nil {
			seen = *link.seen
			push.Edit.Apply(&seen)
		}
	}
	return linkICloudTrack(ctx, tx, account, track.ID, songID, &seen, &push.Values)
}

// UploadSongAgain makes a song that was deleted in Apple Music one that never was there. The
// next push uploads it.
func (l *Library) UploadSongAgain(ctx context.Context, songID int64) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `UPDATE songs SET icloud_id = NULL, synced = 0
			WHERE id = ? AND `+deletedInAppleMusic+` RETURNING id`, songID).Scan(&songID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil // It isn't deleted any more.
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM icloud_tracks WHERE song_id = ? AND presence = 'gone'`, songID)
		return err
	})
}

// hasUnsyncedChanges is always false while Apple Music import is off.
func (l *Library) hasUnsyncedChanges(ctx context.Context, importToAppleMusic bool) (bool, error) {
	if !importToAppleMusic {
		return false, nil
	}
	var unsynced bool
	err := l.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1`+toPush+`)`).Scan(&unsynced)
	return unsynced, err
}
