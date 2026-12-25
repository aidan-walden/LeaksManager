package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

func (l *Library) createSong(ctx context.Context, in models.CreateSongInput) (song models.Song, err error) {
	err = db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		song, err = insertSong(ctx, tx, in)
		return err
	})
	if err != nil {
		return models.Song{}, err
	}
	return song, nil
}

func insertSong(ctx context.Context, tx *sql.Tx, in models.CreateSongInput) (models.Song, error) {
	ts := now()
	id, err := insert(ctx, tx,
		`INSERT INTO songs (name, filepath, album_id, artwork_path, genre, year, track_number, duration, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.Name, in.Filepath, in.AlbumID, in.ArtworkPath, in.Genre, in.Year, in.TrackNumber, in.Duration, ts, ts)
	if err != nil {
		return models.Song{}, err
	}
	if err := linkOrdered(ctx, tx, songArtists, id, in.ArtistIDs, ts); err != nil {
		return models.Song{}, err
	}
	if err := linkOrdered(ctx, tx, songProducers, id, in.ProducerIDs, ts); err != nil {
		return models.Song{}, err
	}
	return models.Song{
		ID:          id,
		Name:        in.Name,
		AlbumID:     in.AlbumID,
		ArtworkPath: in.ArtworkPath,
		Genre:       in.Genre,
		Year:        in.Year,
		TrackNumber: in.TrackNumber,
		Duration:    in.Duration,
		Filepath:    in.Filepath,
		CreatedAt:   ts,
		UpdatedAt:   ts,
	}, nil
}

// GetSongReadable returns nil and no error when the song doesn't exist.
func (l *Library) GetSongReadable(ctx context.Context, songID int64) (*models.SongReadable, error) {
	return getSongReadable(ctx, l.db, songID)
}

func getSongReadable(ctx context.Context, q db.Querier, songID int64) (*models.SongReadable, error) {
	songs, err := querySongsReadable(ctx, q, `WHERE id = ?`, songID)
	if err != nil || len(songs) == 0 {
		return nil, err
	}
	return &songs[0], nil
}

// GetSongsReadable lists the newest songs first. A bulk import gives many songs the same
// timestamp, so the ID keeps pages from repeating or skipping songs.
func (l *Library) GetSongsReadable(ctx context.Context, limit, offset int) ([]models.SongReadable, error) {
	return querySongsReadable(ctx, l.db, `ORDER BY songs.created_at DESC, songs.id LIMIT ? OFFSET ?`, limit, offset)
}

// querySongsReadable selects songs with the given SQL clauses, then loads all their
// artists, producers and albums with one query each.
func querySongsReadable(ctx context.Context, q db.Querier, clauses string, args ...any) ([]models.SongReadable, error) {
	songs, err := queryAll(ctx, q,
		func(s *models.SongReadable) []any { return songDest(&s.Song) },
		`SELECT `+songCols+` FROM songs `+clauses, args...)
	if err != nil {
		return nil, err
	}
	var songIDs, albumIDs []int64
	for _, s := range songs {
		songIDs = append(songIDs, s.ID)
		if s.AlbumID != nil {
			albumIDs = append(albumIDs, *s.AlbumID)
		}
	}
	artists, err := artistsByOwner(ctx, q, songArtists, songIDs)
	if err != nil {
		return nil, err
	}
	producers, err := linkedByOwner(ctx, q, songProducers, "producers", producerCols, producerDest, songIDs)
	if err != nil {
		return nil, err
	}
	albums, err := albumsByID(ctx, q, albumIDs)
	if err != nil {
		return nil, err
	}
	for i := range songs {
		s := &songs[i]
		s.Artists = nonNil(artists[s.ID])
		s.Producers = nonNil(producers[s.ID])
		names := make([]string, len(s.Artists))
		for j, a := range s.Artists {
			names[j] = a.Name
		}
		s.Artist = strings.Join(names, ", ")
		if s.AlbumID != nil {
			if album, ok := albums[*s.AlbumID]; ok {
				s.Album = &album
			}
		}
	}
	return songs, nil
}

func albumsByID(ctx context.Context, q db.Querier, albumIDs []int64) (map[int64]models.Album, error) {
	ids, err := idList(albumIDs)
	if err != nil {
		return nil, err
	}
	albums, err := queryAll(ctx, q, albumDest,
		`SELECT `+albumCols+` FROM albums WHERE id IN (SELECT value FROM json_each(?))`, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]models.Album, len(albums))
	for _, a := range albums {
		byID[a.ID] = a
	}
	return byID, nil
}

func (l *Library) GetSongsCount(ctx context.Context) (int, error) {
	var n int
	err := l.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM songs`).Scan(&n)
	return n, err
}

// UpdateSong changes only the fields that are set. Other artists can also move the song to
// another album of the same name. It returns nil and no error when the song doesn't exist.
func (l *Library) UpdateSong(ctx context.Context, in models.UpdateSongInput) (*models.SongReadable, error) {
	var updated *models.SongReadable
	err := db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		// Checked first, so that a missing song doesn't leave a new album behind.
		current, err := getSongReadable(ctx, tx, in.ID)
		if err != nil || current == nil {
			return err
		}

		albumID, albumName, isSingle := current.AlbumID, in.AlbumName, deref(in.IsSingle)
		if in.AlbumID != nil {
			albumID = in.AlbumID
		} else if album := current.Album; album != nil {
			if albumName == nil && (in.ArtistIDs != nil || in.IsSingle != nil) {
				albumName = &album.Name
			}
			if in.IsSingle == nil {
				isSingle = album.IsSingle
			}
		}
		if albumName != nil {
			artistIDs := in.ArtistIDs
			if artistIDs == nil {
				artistIDs = artistIDsOf(current.Artists)
			}
			album, err := sameAlbum(ctx, tx, *current, *albumName, artistIDs, isSingle)
			if err == nil && album == nil {
				album, err = resolveOrCreateAlbum(ctx, tx, *albumName, artistIDs,
					models.AlbumResolutionOpts{IsSingle: isSingle, InheritArtworkFromSongID: &in.ID})
			}
			if err != nil {
				return err
			}
			albumID = nil
			if album != nil {
				albumID = &album.ID
			}
		}

		ts := now()
		_, err = tx.ExecContext(ctx,
			`UPDATE songs SET name = COALESCE(?, name), album_id = ?, track_number = NULLIF(COALESCE(?, track_number), 0),
				updated_at = ? WHERE id = ?`,
			in.Name, albumID, in.TrackNumber, ts, in.ID)
		if err != nil {
			return err
		}
		if in.ArtistIDs != nil {
			if err := replaceLinks(ctx, tx, songArtists, in.ID, in.ArtistIDs, ts); err != nil {
				return err
			}
		}
		if in.ProducerIDs != nil {
			if err := replaceLinks(ctx, tx, songProducers, in.ID, in.ProducerIDs, ts); err != nil {
				return err
			}
		}
		updated, err = getSongReadable(ctx, tx, in.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// sameAlbum returns the song's album if an edit names it again and leaves the artists alone or
// still includes the album's. Without this, any edit of a song with a guest would move it to a
// new album by all of its artists.
func sameAlbum(ctx context.Context, tx *sql.Tx, song models.SongReadable, name string, artistIDs []int64, isSingle bool) (*models.Album, error) {
	if song.Album == nil || strings.TrimSpace(name) != song.Album.Name || isSingle != song.Album.IsSingle {
		return nil, nil
	}
	artists, err := getArtistsForAlbum(ctx, tx, song.Album.ID)
	if err != nil {
		return nil, err
	}
	included := len(artists) > 0 && !slices.ContainsFunc(artists, func(a models.Artist) bool { return !slices.Contains(artistIDs, a.ID) })
	if !included && !slices.Equal(artistIDs, artistIDsOf(song.Artists)) {
		return nil, nil
	}
	return song.Album, nil
}

// DeleteSong deletes the song, then its audio file. A file that can't be deleted is not an
// error, because the song is already gone.
func (l *Library) DeleteSong(ctx context.Context, songID int64) error {
	var relPath string
	err := db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `DELETE FROM songs WHERE id = ? RETURNING filepath`, songID).Scan(&relPath)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("song %d not found", songID)
		}
		return err
	})
	if err != nil {
		return err
	}
	// A tag write in progress ends by renaming its copy into place, which would bring the
	// file back.
	lock := l.songFileLock(songID)
	lock.Lock()
	defer lock.Unlock()
	storage.CleanupFiles(l.staticPath, []string{relPath})
	return nil
}
