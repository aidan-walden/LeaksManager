package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
)

// toPush selects the songs that changed since the last Apple Music sync. A song that the user
// deleted in iCloud isn't uploaded there again, whatever changes. The Music app is another
// matter: AppleScript looks for the song there by itself.
//
// Known limit: synced is one flag for all accounts, so an edit that was pushed to one account
// doesn't reach another one until the song is edited again.
func toPush(method models.AppleMusicMethod) string {
	if method != models.UnofficialSDK {
		return ` FROM songs WHERE synced = 0`
	}
	return ` FROM songs WHERE synced = 0 AND NOT (` + deletedInAppleMusic + `) OR ` + toReplace
}

// toReplace holds for a song whose track in iCloud has to get other audio, unless Apple
// doesn't take the format. What has begun is finished in any case.
const toReplace = `EXISTS (SELECT 1 FROM icloud_replacements r
	WHERE r.song_id = songs.id AND r.away = 0 AND (r.state IN ('uploading', 'uploaded', 'linked')
		OR r.state = 'wanted' AND NOT (` + deletedInAppleMusic + `) AND NOT (` + notUploadable + `)))`

const notUploadable = `filepath LIKE '%.ogg' OR filepath LIKE '%.oga' OR filepath LIKE '%.opus' OR filepath LIKE '%.wav' OR filepath LIKE '%.aif%'`

// UnsyncedSongIDs lists the songs to push. Edits come before uploads, which can take so long
// that what is known about the other tracks gets old.
func (l *Library) UnsyncedSongIDs(ctx context.Context) ([]int64, error) {
	settings, err := l.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	return queryAll(ctx, l.db, idDest, `SELECT id`+toPush(settings.AppleMusicMethod)+` ORDER BY icloud_id IS NULL, `+toReplace+`, id`)
}

// MarkSongSynced saves the song's ID in the Music app. The song stays unsynced if it changed
// after changeCount was read, because Apple Music lacks that change.
//
// It must not write a column that the sync triggers watch, such as name or album_id, because
// they would reset `synced` straight away.
func (l *Library) MarkSongSynced(ctx context.Context, songID int64, appleMusicID string, changeCount int64) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		// The Music app got the song's file just now, and uploads it by itself.
		_, err := tx.ExecContext(ctx, `UPDATE replaced_files SET in_icloud = 1 WHERE song_id = ?1
			AND new_path = (SELECT filepath FROM songs WHERE id = ?1 AND COALESCE(apple_music_id, '') != ?2)`, songID, appleMusicID)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE songs SET apple_music_id = ?, updated_at = ? WHERE id = ?`, appleMusicID, now(), songID)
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
		push = models.ICloudPush{ID: song.iCloudID, Values: song.ICloudTags, ChangeCount: song.changeCount, Synced: song.synced, File: song.song.Filepath}
		push.Base = *allFields.edit(song.own)
		// The song's own ID can be from another account.
		link, err := findICloudLink(ctx, tx, account, songID)
		if err != nil {
			return err
		}
		if link == nil {
			if push.ID == "" {
				err = findableByName(ctx, tx, songID, &push)
			}
			return err
		}
		push.ID, push.Known = link.trackID, true
		if link.seen != nil {
			edited := song.changed(*link.seen, link.base)
			// A value that Apple has changed since is the user's now, even if the sync is off.
			followers := song.followers(edited, *link.seen) &^ differences(link.tags, *link.seen)
			push.Edit, push.MadeUp = (edited | followers).edit(song.ICloudTags), followers != 0
		}
		return nil
	})
	return push, err
}

func findableByName(ctx context.Context, tx *sql.Tx, songID int64, push *models.ICloudPush) (err error) {
	push.EarlierMS, err = queryAll(ctx, tx, func(ms *int) []any { return []any{ms} },
		`SELECT CAST(ROUND(duration * 1000) AS INTEGER) FROM earlier_audio WHERE song_id = ? AND duration > 0`, songID)
	return err
}

// RefreshICloudTracks stores the list that a push starts with, and finds the uploads in it
// whose answer was lost. Apart from those, only the sync to the app adds tracks and stores the
// revision, so it still gets all of this again.
func (l *Library) RefreshICloudTracks(ctx context.Context, account string, tracks []models.ICloudTrack) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		if err := forgetWrongAccounts(ctx, tx, account, tracks); err != nil {
			return err
		}
		if err := linkLostUploads(ctx, tx, account, tracks); err != nil {
			return err
		}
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

// StartICloudUpload notes what is about to be uploaded. If the answer gets lost, or the app is
// closed before MarkSongUploaded, linkLostUploads finds the track by that. tracks is Apple's
// list from before.
func (l *Library) StartICloudUpload(ctx context.Context, account string, songID int64, push models.ICloudPush, tracks []models.ICloudTrack, startedAt time.Time) error {
	song, err := l.GetSongReadable(ctx, songID)
	if err != nil || song == nil {
		return err
	}
	upload := lostUpload{seen: push.Values, durationMS: deref(song.Duration) * 1000}
	others := []string{}
	for _, track := range tracks {
		if upload.looksLike(track) {
			others = append(others, track.ID)
		}
	}
	var snapshots [3]string
	for i, value := range []any{push.Values, push.Base, others} {
		b, err := json.Marshal(value)
		if err != nil {
			return err
		}
		snapshots[i] = string(b)
	}
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO icloud_uploads (account, song_id, duration_ms, seen, base, others, file, started_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			account, songID, int64(upload.durationMS), snapshots[0], snapshots[1], snapshots[2], push.File, startedAt.Unix())
		if err != nil {
			return err
		}
		return audioInICloud(ctx, tx, songID, push.File)
	})
}

// LastICloudUpload returns when the song's last upload began, if Apple may have it although the
// app doesn't know its track. Otherwise it returns nil.
func (l *Library) LastICloudUpload(ctx context.Context, account string, songID int64) (*time.Time, error) {
	started, err := queryFirst(ctx, l.db, idDest, `SELECT started_at FROM icloud_uploads
		WHERE account = ? AND song_id = ? AND NOT superseded ORDER BY id DESC`, account, songID)
	if err != nil || started == nil {
		return nil, err
	}
	return new(time.Unix(*started, 0)), nil
}

// FailICloudUpload notes that Apple certainly doesn't have what was uploaded last.
func (l *Library) FailICloudUpload(ctx context.Context, account string, songID int64) error {
	_, err := l.db.ExecContext(ctx, `DELETE FROM icloud_uploads WHERE id = (SELECT MAX(id) FROM icloud_uploads WHERE account = ? AND song_id = ?)`, account, songID)
	return err
}

// MarkSongUploaded stores a push that Apple accepted. track is what Apple has now. The values
// that were sent become the ones that both sides agree on, not what the song says by now.
func (l *Library) MarkSongUploaded(ctx context.Context, account string, songID int64, track models.ICloudTrack, push models.ICloudPush) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error { return l.markUploaded(ctx, tx, account, songID, track, push) })
}

func (l *Library) markUploaded(ctx context.Context, tx *sql.Tx, account string, songID int64, track models.ICloudTrack, push models.ICloudPush) error {
	var exists, known, isNew bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM songs WHERE id = ?1), EXISTS (SELECT 1 FROM icloud_accounts WHERE account = ?2),
		NOT EXISTS (SELECT 1 FROM songs WHERE id = ?1 AND icloud_id = ?3 UNION SELECT 1 FROM icloud_tracks WHERE song_id = ?1 AND track_id = ?3)`,
		songID, account, track.ID).Scan(&exists, &known, &isNew)
	if err != nil {
		return err
	}
	wasThere := push.File == "" || push.ID == track.ID
	switch {
	case track.ID == "": // The upload couldn't be read back. linkLostUploads finds it.
		_, err = tx.ExecContext(ctx, `UPDATE songs SET icloud_id = NULL WHERE id = ?`, songID)
	case !exists: // The user deleted it in the meantime, so it must not come back.
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO icloud_deleted (track_id) VALUES (?)`, track.ID)
		return err
	case !known:
		err = saveICloudID(ctx, tx, account, track, songID)
	default:
		err = l.linkPushedTrack(ctx, tx, account, songID, track, push)
	}
	if err == nil && track.ID != "" && !wasThere && !push.Found {
		err = ownICloudTrack(ctx, tx, songID, track.ID)
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE songs SET updated_at = ? WHERE id = ?`, now(), songID); err != nil {
		return err
	}
	if isNew && track.ID != "" {
		if wasThere {
			if err := forgetArtwork(ctx, tx, account, track.ID); err != nil {
				return err
			}
		}
		if err := wantLatestAudio(ctx, tx, account, songID, push.File, track); err != nil {
			return err
		}
		// The song has another track now, so nothing is left to replace even if the old one shows up.
		_, err := tx.ExecContext(ctx, `DELETE FROM icloud_replacements WHERE song_id = ? AND state = 'elsewhere'
			AND COALESCE(account, ?2) = ?2 AND old_track_id != ?3`, songID, account, track.ID)
		if err != nil {
			return err
		}
	}
	return markPushed(ctx, tx, songID, push.ChangeCount)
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
	if err := linkICloudTrack(ctx, tx, account, track.ID, songID, seen, push.Base); err != nil {
		return err
	}
	return settleUploads(ctx, tx, account, songID, track, 0)
}

// saveICloudID is for an account that the sync to the app never had anything to do with.
func saveICloudID(ctx context.Context, tx *sql.Tx, account string, track models.ICloudTrack, songID int64) error {
	if err := settleUploads(ctx, tx, account, songID, track, 0); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE songs SET icloud_id = ? WHERE id = ?`, track.ID, songID)
	return err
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
		if _, err := tx.ExecContext(ctx, `DELETE FROM icloud_replacements WHERE song_id = ? AND state IN ('wanted', 'elsewhere', 'kept')`, songID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM icloud_tracks WHERE song_id = ? AND presence = 'gone'`, songID)
		return err
	})
}

// hasUnsyncedChanges is always false while Apple Music import is off.
func (l *Library) hasUnsyncedChanges(ctx context.Context, settings models.Settings) (bool, error) {
	if !settings.ImportToAppleMusic {
		return false, nil
	}
	var unsynced bool
	err := l.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1`+toPush(settings.AppleMusicMethod)+`)`).Scan(&unsynced)
	return unsynced, err
}
