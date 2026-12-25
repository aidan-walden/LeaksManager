package library

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

func (l *Library) CreateAlbum(ctx context.Context, in models.CreateAlbumInput) (models.Album, error) {
	var album models.Album
	err := db.InTx(ctx, l.db, func(tx *sql.Tx) (err error) {
		album, err = insertAlbum(ctx, tx,
			models.Album{Name: in.Name, Genre: in.Genre, Year: in.Year, IsSingle: in.IsSingle}, in.ArtistIDs)
		return err
	})
	if err != nil {
		return models.Album{}, err
	}
	return album, nil
}

// insertAlbum stores a new album and returns it with its ID and timestamps set.
func insertAlbum(ctx context.Context, tx *sql.Tx, album models.Album, artistIDs []int64) (models.Album, error) {
	if len(artistIDs) == 0 {
		return models.Album{}, errors.New("album must have at least one artist")
	}
	ts := now()
	id, err := insert(ctx, tx,
		`INSERT INTO albums (name, artwork_path, genre, year, is_single, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		album.Name, album.ArtworkPath, album.Genre, album.Year, album.IsSingle, ts, ts)
	if err != nil {
		return models.Album{}, err
	}
	album.ID, album.CreatedAt, album.UpdatedAt = id, ts, ts
	return album, linkOrdered(ctx, tx, albumArtists, id, artistIDs, ts)
}

// UpdateAlbum changes only the fields that are set. An empty list of artists changes nothing,
// because an album must have an artist.
func (l *Library) UpdateAlbum(ctx context.Context, in models.UpdateAlbumInput) error {
	ts := now()
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`UPDATE albums SET name = COALESCE(?, name), genre = NULLIF(COALESCE(?, genre), ''), year = NULLIF(COALESCE(?, year), 0),
				updated_at = ? WHERE id = ?`,
			in.Name, in.Genre, in.Year, ts, in.ID)
		if err != nil || len(in.ArtistIDs) == 0 {
			return err
		}
		return replaceLinks(ctx, tx, albumArtists, in.ID, in.ArtistIDs, ts)
	})
}

func (l *Library) UploadAlbumArt(ctx context.Context, albumID int64, filename, base64Data string) error {
	relPath, err := storage.SaveBase64(l.staticPath, storage.Artwork, filename, base64Data)
	if err != nil {
		return err
	}
	if _, err := l.db.ExecContext(ctx, `UPDATE albums SET artwork_path = ? WHERE id = ?`, relPath, albumID); err != nil {
		storage.CleanupFiles(l.staticPath, []string{relPath})
		return err
	}
	return nil
}

// deleteAlbum relies on foreign keys to unlink the album's songs and artists.
func deleteAlbum(ctx context.Context, q db.Querier, id int64) error {
	_, err := q.ExecContext(ctx, `DELETE FROM albums WHERE id = ?`, id)
	return err
}

func getAlbumSummaries(ctx context.Context, q db.Querier) ([]models.AlbumSummary, error) {
	albums, err := queryAll(ctx, q,
		func(a *models.AlbumSummary) []any { return append(albumDest(&a.Album), &a.SongCount) },
		`SELECT `+albumCols+`, COALESCE(counts.n, 0)
		 FROM albums
		 LEFT JOIN (SELECT album_id, COUNT(*) AS n FROM songs GROUP BY album_id) counts ON counts.album_id = albums.id
		 ORDER BY albums.created_at DESC, albums.id`)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(albums))
	for i, a := range albums {
		ids[i] = a.ID
	}
	artists, err := artistsByOwner(ctx, q, albumArtists, ids)
	if err != nil {
		return nil, err
	}
	for i := range albums {
		albums[i].Artists = nonNil(artists[albums[i].ID])
	}
	return albums, nil
}

// getAlbumWithArtists returns nil and no error when the album doesn't exist.
func getAlbumWithArtists(ctx context.Context, q db.Querier, id int64) (*models.AlbumWithArtists, error) {
	album, err := queryFirst(ctx, q, albumDest, `SELECT `+albumCols+` FROM albums WHERE id = ?`, id)
	if err != nil || album == nil {
		return nil, err
	}
	artists, err := getArtistsForAlbum(ctx, q, id)
	if err != nil {
		return nil, err
	}
	return &models.AlbumWithArtists{Album: *album, Artists: artists}, nil
}

func getArtistsForAlbum(ctx context.Context, q db.Querier, id int64) ([]models.Artist, error) {
	artists, err := artistsByOwner(ctx, q, albumArtists, []int64{id})
	if err != nil {
		return nil, err
	}
	return nonNil(artists[id]), nil
}

func findAlbumsByName(ctx context.Context, q db.Querier, name string) ([]models.Album, error) {
	return queryAll(ctx, q, albumDest,
		`SELECT `+albumCols+` FROM albums WHERE LOWER(name) = LOWER(?) ORDER BY id`, name)
}

// findAlbumByName ignores case. It returns nil and no error when there is no such album.
func findAlbumByName(ctx context.Context, q db.Querier, name string) (*models.Album, error) {
	albums, err := findAlbumsByName(ctx, q, name)
	if err != nil || len(albums) == 0 {
		return nil, err
	}
	return &albums[0], nil
}

// findAlbum finds the album with this name, ignoring case, and exactly these artists in this
// order. It returns nil and no error when there is no such album.
func findAlbum(ctx context.Context, q db.Querier, name string, artistIDs []int64) (*models.Album, error) {
	candidates, err := findAlbumsByName(ctx, q, name)
	if err != nil {
		return nil, err
	}
	for _, album := range candidates {
		artists, err := getArtistsForAlbum(ctx, q, album.ID)
		if err != nil {
			return nil, err
		}
		if slices.Equal(artistIDsOf(artists), artistIDs) {
			return &album, nil
		}
	}
	return nil, nil
}

// resolveOrCreateAlbum is findAlbum, but creates the album if there is none. A blank name
// means no album, so it returns nil.
func resolveOrCreateAlbum(ctx context.Context, tx *sql.Tx, name string, artistIDs []int64, opts models.AlbumResolutionOpts) (*models.Album, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil
	}
	found, err := findAlbum(ctx, tx, name, artistIDs)
	if err != nil {
		return nil, err
	}
	if found != nil {
		if opts.IsSingle && !found.IsSingle {
			found.IsSingle, found.UpdatedAt = true, now()
			_, err = tx.ExecContext(ctx, `UPDATE albums SET is_single = 1, updated_at = ? WHERE id = ?`,
				found.UpdatedAt, found.ID)
		}
		return found, err
	}

	album := models.Album{Name: name, IsSingle: opts.IsSingle}
	if opts.InheritArtworkFromSongID != nil {
		err := tx.QueryRowContext(ctx, `SELECT artwork_path FROM songs WHERE id = ?`, *opts.InheritArtworkFromSongID).
			Scan(&album.ArtworkPath)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	album, err = insertAlbum(ctx, tx, album, artistIDs)
	return &album, err
}

func artistIDsOf(artists []models.Artist) []int64 {
	ids := make([]int64, len(artists))
	for i, a := range artists {
		ids[i] = a.ID
	}
	return ids
}
