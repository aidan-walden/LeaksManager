package library

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"

	"leaks-manager/internal/db"
	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

// maxTagWrites limits a batch because each write holds cover art and a whole audio file.
const maxTagWrites = 4

// EffectiveAlbumName is the album name that a song's tags and its Apple Music track carry.
// A song with no album becomes its own single when that setting is on.
func (l *Library) EffectiveAlbumName(ctx context.Context, song models.SongReadable) (string, error) {
	return effectiveAlbumName(ctx, l.db, song)
}

func effectiveAlbumName(ctx context.Context, q db.Querier, song models.SongReadable) (string, error) {
	if song.Album != nil && song.Album.Name != "" {
		return song.Album.Name, nil
	}
	settings, err := readSettings(ctx, q)
	if err != nil || settings == nil || !settings.AutomaticallyMakeSingles {
		return "", err
	}
	return singleName(song.Name), nil
}

func singleName(title string) string { return title + " - Single" }

// SongTags returns the tags a song should carry and the full path of its audio file.
func (l *Library) SongTags(ctx context.Context, songID int64) (tags metadata.Tags, fullPath string, err error) {
	values, err := songValuesOf(ctx, l.db, songID)
	if err != nil {
		return tags, "", err
	}
	return l.songTags(ctx, values)
}

func (l *Library) songTags(ctx context.Context, values songValues) (tags metadata.Tags, fullPath string, err error) {
	song, album := values.song, deref(values.song.Album)
	if fullPath, err = storage.StaticFilePath(l.staticPath, song.Filepath); err != nil {
		return tags, "", err
	}
	tags = metadata.Tags{
		Title:       values.Title,
		Artist:      values.Artist,
		AlbumArtist: values.AlbumArtist,
		Album:       values.Album,
		Genre:       values.Genre,
		Producers:   values.Composer,
		Year:        values.Year,
	}

	switch {
	case album.Name != "":
		// A total without a number would say nothing useful.
		if tags.TrackNumber = values.TrackNumber; tags.TrackNumber > 0 {
			err := l.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM songs WHERE album_id = ?`, album.ID).
				Scan(&tags.TrackTotal)
			if err != nil {
				return tags, "", err
			}
		}
	case values.Album != "":
		tags.TrackNumber, tags.TrackTotal = 1, 1
	}

	if artwork := cmp.Or(deref(song.ArtworkPath), deref(album.ArtworkPath)); artwork != "" {
		artworkPath, err := storage.StaticFilePath(l.staticPath, artwork)
		if err != nil {
			return tags, "", err
		}
		data, err := os.ReadFile(artworkPath)
		if err != nil {
			return tags, "", fmt.Errorf("read artwork: %w", err)
		}
		mimeType := "image/jpeg"
		if strings.EqualFold(path.Ext(artwork), ".png") {
			mimeType = "image/png"
		}
		tags.Cover = &metadata.Image{Data: data, MimeType: mimeType}
	}
	return tags, fullPath, nil
}

// songFileLock guards a song's audio file. Songs can share a lock, so never hold two.
func (l *Library) songFileLock(songID int64) *sync.Mutex {
	return &l.fileLocks[uint64(songID)%uint64(len(l.fileLocks))]
}

func (l *Library) writeSongTags(ctx context.Context, songID int64, clearAlbumTags bool) error {
	// The lock covers the database read too. Otherwise a write that read old values could
	// finish after one that read newer values, and undo it.
	lock := l.songFileLock(songID)
	lock.Lock()
	defer lock.Unlock()

	tags, fullPath, err := l.fileTags(ctx, songID)
	if err != nil {
		return err
	}
	tags.ClearAlbumTags = clearAlbumTags
	return metadata.Write(fullPath, tags)
}

// fileTags is SongTags as they are written to the song's file.
func (l *Library) fileTags(ctx context.Context, songID int64) (metadata.Tags, string, error) {
	values, err := songValuesOf(ctx, l.db, songID)
	if err != nil {
		return metadata.Tags{}, "", err
	}
	tags, fullPath, err := l.songTags(ctx, values)
	if err != nil {
		return tags, "", err
	}
	return tags, fullPath, keepCredits(ctx, l.db, values, &tags)
}

// WriteSongTags writes the song's tags to its file and returns any failure as an error.
func (l *Library) WriteSongTags(ctx context.Context, songID int64) error {
	return l.writeSongTags(ctx, songID, false)
}

// WriteSongMetadata is WriteSongTags for the renderer: a failure is in the result.
func (l *Library) WriteSongMetadata(ctx context.Context, songID int64) models.SongProcessingResult {
	if err := l.WriteSongTags(ctx, songID); err != nil {
		logTagFailure(ctx, songID, err)
		return models.SongProcessingResult{SongID: songID, Error: err.Error()}
	}
	return models.SongProcessingResult{SongID: songID, Success: true}
}

func logTagFailure(ctx context.Context, songID int64, err error) {
	slog.ErrorContext(ctx, "write song tags", "song", songID, "err", err)
}

// writeSongsTags writes tags to each song and counts the failures.
func (l *Library) writeSongsTags(ctx context.Context, songIDs []int64, clearAlbumTags bool) (models.BatchResult, error) {
	var failed atomic.Int64
	var wg sync.WaitGroup
	slots := make(chan struct{}, maxTagWrites)
	for _, id := range songIDs {
		slots <- struct{}{}
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := l.writeSongTags(ctx, id, clearAlbumTags); err != nil {
				failed.Add(1)
				logTagFailure(ctx, id, err)
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return models.BatchResult{}, err
	}
	return models.BatchResult{SongsFailed: int(failed.Load())}, nil
}

func albumSongIDs(ctx context.Context, q db.Querier, albumID int64) ([]int64, error) {
	return queryAll(ctx, q, idDest, `SELECT id FROM songs WHERE album_id = ? ORDER BY id`, albumID)
}

func (l *Library) WriteAlbumMetadata(ctx context.Context, albumID int64) (models.BatchResult, error) {
	songIDs, err := albumSongIDs(ctx, l.db, albumID)
	if err != nil {
		return models.BatchResult{}, err
	}
	return l.writeSongsTags(ctx, songIDs, false)
}

func (l *Library) WriteProducerMetadata(ctx context.Context, producerID int64) (models.BatchResult, error) {
	songIDs, err := queryAll(ctx, l.db, idDest,
		`SELECT song_id FROM song_producers WHERE producer_id = ? ORDER BY song_id`, producerID)
	if err != nil {
		return models.BatchResult{}, err
	}
	return l.writeSongsTags(ctx, songIDs, false)
}

// DeleteAlbum deletes an album, then clears its tags from its former songs' files.
func (l *Library) DeleteAlbum(ctx context.Context, albumID int64) (models.BatchResult, error) {
	var songIDs []int64
	err := db.InTx(ctx, l.db, func(tx *sql.Tx) (err error) {
		if songIDs, err = albumSongIDs(ctx, tx, albumID); err != nil {
			return err
		}
		return deleteAlbum(ctx, tx, albumID)
	})
	if err != nil {
		return models.BatchResult{}, err
	}
	return l.writeSongsTags(ctx, songIDs, true)
}

func deref[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}
