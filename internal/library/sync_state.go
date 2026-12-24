package library

import (
	"context"
)

// UnsyncedSongIDs lists the songs that changed since the last Apple Music sync, by ID.
func (l *Library) UnsyncedSongIDs(ctx context.Context) ([]int64, error) {
	return nil, errNotImplemented
}

func (l *Library) MarkSongSynced(ctx context.Context, songID int64, appleMusicID string) error {
	return errNotImplemented
}
