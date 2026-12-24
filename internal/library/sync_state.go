package library

import (
	"context"
)

// UnsyncedSongIDs lists the songs that changed since the last Apple Music sync, by ID.
func (l *Library) UnsyncedSongIDs(ctx context.Context) ([]int64, error) {
	return queryAll(ctx, l.db, idDest, `SELECT id FROM songs WHERE synced = 0 ORDER BY id`)
}

// MarkSongSynced must not write a column that the sync triggers watch, such as name or
// album_id, because they would reset `synced` straight away.
func (l *Library) MarkSongSynced(ctx context.Context, songID int64, appleMusicID string) error {
	_, err := l.db.ExecContext(ctx, `UPDATE songs SET synced = 1, apple_music_id = ?, updated_at = ? WHERE id = ?`,
		appleMusicID, now(), songID)
	return err
}

// hasUnsyncedChanges is always false while Apple Music import is off.
func (l *Library) hasUnsyncedChanges(ctx context.Context, importToAppleMusic bool) (bool, error) {
	if !importToAppleMusic {
		return false, nil
	}
	var unsynced bool
	err := l.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM songs WHERE synced = 0)`).Scan(&unsynced)
	return unsynced, err
}
