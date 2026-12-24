// Package applemusic syncs songs to the Music app on macOS through osascript.
package applemusic

import (
	"context"
	"errors"

	"leaks-manager/internal/models"
)

// Library is what a sync needs from *library.Library.
type Library interface {
	GetSettings(ctx context.Context) (models.Settings, error)
	UnsyncedSongIDs(ctx context.Context) ([]int64, error)
	GetSongReadable(ctx context.Context, songID int64) (*models.SongReadable, error)
	EffectiveAlbumName(ctx context.Context, song models.SongReadable) (string, error)
	WriteSongTags(ctx context.Context, songID int64) error
	MarkSongSynced(ctx context.Context, songID int64, appleMusicID string) error
}

// Runner runs a command and returns its stdout. Tests replace it.
type Runner func(ctx context.Context, name string, args ...string) (stdout string, err error)

type Syncer struct {
	Library    Library
	StaticPath string
	// ConfirmOpen asks the user whether to open the Music app.
	ConfirmOpen func(ctx context.Context) (bool, error)
	// Run defaults to running the real command.
	Run Runner
	// GOOS defaults to runtime.GOOS.
	GOOS string
}

// Sync pushes every unsynced song to Apple Music. One song's failure is recorded in its
// result and leaves that song unsynced; the rest still sync.
func (s *Syncer) Sync(ctx context.Context) (models.SyncResult, error) {
	return models.SyncResult{}, errors.New("applemusic: not implemented")
}
