package library

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

// SourceMetadata is what a catalog says about a song. The import uses an empty field's
// usual source instead: the file's tags, or the producer aliases.
type SourceMetadata struct {
	Title     string
	Artists   []string
	Producers []string
	Year      int
	// AlbumID is the local album that the user chose for the song's catalog album.
	AlbumID *int64
}

// CatalogOrigin identifies the catalog song that a download came from.
type CatalogOrigin struct {
	SpreadsheetID, SongKey, URL string
}

// ErrAlbumGone means that the album chosen for a download no longer exists.
var ErrAlbumGone = errors.New("the album for this song was deleted; download it again to choose another")

// DraftDownload is step one of importing a downloaded file, which must already be in
// uploads/songs. What the catalog knows wins over the file's tags. It also returns the
// artists that the user has to map, which only happens if the catalog names none.
func (l *Library) DraftDownload(ctx context.Context, filename, relPath string, source SourceMetadata) (models.SongImportDraft, []string, error) {
	draft, err := l.draftSong(ctx, filename, relPath, source.AlbumID == nil)
	if err != nil {
		return draft, nil, err
	}
	meta := &draft.Metadata
	if source.Title != "" {
		meta.Title = &source.Title
	}
	if source.Year > 0 {
		meta.Year = &source.Year
	}
	if source.AlbumID != nil {
		album, err := getAlbumWithArtists(ctx, l.db, *source.AlbumID)
		if err != nil {
			return draft, nil, err
		}
		if album == nil {
			return draft, nil, ErrAlbumGone
		}
		// The song takes over everything its album has.
		draft.AlbumID = source.AlbumID
		meta.Year = cmp.Or(positive(album.Year), meta.Year)
		meta.Genre = cmp.Or(positive(album.Genre), meta.Genre)
		if positive(album.ArtworkPath) != nil {
			meta.Artwork = nil
		}
	}
	if len(source.Artists) > 0 {
		draft.ParsedArtists = source.Artists
		return draft, nil, nil
	}
	unmapped, err := l.unmappedArtists(ctx, draft.ParsedArtists)
	draft.HasUnmappedArtists = len(unmapped) > 0
	return draft, unmapped, err
}

// ImportDownload is step two. artistMapping is the user's answer for the artists that step
// one returned. A failure to write the song's tags is not an error, because the song stays:
// it comes back as tagError. Any error means that the file was deleted.
func (l *Library) ImportDownload(ctx context.Context, draft models.SongImportDraft, source SourceMetadata,
	artistMapping map[string]*int64, origin CatalogOrigin) (song models.Song, tagError string, err error) {
	imported := false
	defer func() {
		if !imported {
			storage.CleanupFiles(l.staticPath, []string{draft.Filepath})
		}
	}()
	settings, err := l.GetSettings(ctx)
	if err != nil {
		return song, "", err
	}
	if settings.ClearTrackNumberOnUpload {
		draft.Metadata.TrackNumber = nil
	}
	if len(source.Artists) > 0 {
		artistMapping = make(map[string]*int64, len(source.Artists))
		for _, name := range source.Artists {
			artistMapping[name] = nil // find or create
		}
	}
	artistIDs, err := l.resolveArtistMapping(ctx, models.CreateSongsWithMetadataInput{
		FilesData: []models.SongImportDraft{draft}, ArtistMapping: artistMapping,
	})
	if err != nil {
		return song, "", err
	}
	if song, err = l.importSong(ctx, draft, artistIDs, source.Producers); err != nil {
		return models.Song{}, "", err
	}
	imported = true
	_, err = l.db.ExecContext(ctx,
		`INSERT INTO catalog_downloads (song_id, spreadsheet_id, song_key, url) VALUES (?, ?, ?, ?)`,
		song.ID, origin.SpreadsheetID, origin.SongKey, origin.URL)
	if err != nil {
		// The song is fine. The catalog just won't know that it is in the library.
		slog.ErrorContext(ctx, "record catalog download", "song", song.ID, "err", err)
	}
	return song, l.WriteSongMetadata(ctx, song.ID).Error, nil
}

// CatalogDownload links a catalog song to the library song it was downloaded as.
type CatalogDownload struct {
	SongID       int64
	SongKey, URL string
}

func (l *Library) CatalogDownloads(ctx context.Context, spreadsheetID string) ([]CatalogDownload, error) {
	return queryAll(ctx, l.db,
		func(d *CatalogDownload) []any { return []any{&d.SongID, &d.SongKey, &d.URL} },
		`SELECT song_id, song_key, url FROM catalog_downloads WHERE spreadsheet_id = ? ORDER BY song_id`, spreadsheetID)
}

// CatalogAlbumMappings returns the local album chosen for each catalog album, by key.
func (l *Library) CatalogAlbumMappings(ctx context.Context, spreadsheetID string) (map[string]int64, error) {
	type mapping struct {
		key     string
		albumID int64
	}
	rows, err := queryAll(ctx, l.db, func(m *mapping) []any { return []any{&m.key, &m.albumID} },
		`SELECT album_key, album_id FROM catalog_album_mappings WHERE spreadsheet_id = ?`, spreadsheetID)
	if err != nil {
		return nil, err
	}
	mappings := make(map[string]int64, len(rows))
	for _, m := range rows {
		mappings[m.key] = m.albumID
	}
	return mappings, nil
}

// MapCatalogAlbum remembers which local album a catalog album's songs go to. Songs that
// were downloaded before stay where they are.
func (l *Library) MapCatalogAlbum(ctx context.Context, spreadsheetID, albumKey string, albumID int64) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		return mapCatalogAlbum(ctx, tx, spreadsheetID, albumKey, albumID)
	})
}

func mapCatalogAlbum(ctx context.Context, tx *sql.Tx, spreadsheetID, albumKey string, albumID int64) error {
	album, err := queryFirst(ctx, tx, idDest, `SELECT id FROM albums WHERE id = ?`, albumID)
	if err != nil {
		return err
	}
	if album == nil {
		return fmt.Errorf("album %d not found", albumID)
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO catalog_album_mappings (spreadsheet_id, album_key, album_id) VALUES (?, ?, ?)
		 ON CONFLICT (spreadsheet_id, album_key) DO UPDATE SET album_id = excluded.album_id`,
		spreadsheetID, albumKey, albumID)
	return err
}

// NewCatalogAlbum describes a local album to create from a catalog album.
type NewCatalogAlbum struct {
	Name        string
	Artists     []string
	Year        *int
	ArtworkPath *string // copied, because the catalog's own file can go away
}

// CreateCatalogAlbum creates a local album from a catalog album and maps one to the other.
func (l *Library) CreateCatalogAlbum(ctx context.Context, spreadsheetID, albumKey string, in NewCatalogAlbum) (models.Album, error) {
	if len(in.Artists) == 0 {
		return models.Album{}, errors.New("the album needs an artist: set the sheet's main artist first")
	}
	var artworkPath *string
	if in.ArtworkPath != nil {
		relPath, err := l.copyArtwork(*in.ArtworkPath)
		if err != nil {
			slog.WarnContext(ctx, "copy catalog artwork", "album", in.Name, "err", err)
		} else {
			artworkPath = &relPath
		}
	}
	var album models.Album
	err := db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		var artistIDs []int64
		for _, name := range in.Artists {
			artist, err := findArtistByName(ctx, tx, name)
			if err != nil {
				return err
			}
			if artist == nil {
				created, err := createArtist(ctx, tx, models.CreateArtistInput{Name: name})
				if err != nil {
					return err
				}
				artist = &created
			}
			artistIDs = append(artistIDs, artist.ID)
		}
		var err error
		album, err = insertAlbum(ctx, tx,
			models.Album{Name: in.Name, Year: positive(in.Year), ArtworkPath: artworkPath}, artistIDs)
		if err != nil {
			return err
		}
		return mapCatalogAlbum(ctx, tx, spreadsheetID, albumKey, album.ID)
	})
	if err != nil {
		if artworkPath != nil {
			storage.CleanupFiles(l.staticPath, []string{*artworkPath})
		}
		return models.Album{}, err
	}
	return album, nil
}

func (l *Library) copyArtwork(relPath string) (string, error) {
	fullPath, err := storage.UploadsFilePath(l.staticPath, relPath)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(fullPath)
	if err != nil {
		return "", err
	}
	return storage.Save(l.staticPath, storage.Artwork, "artwork"+path.Ext(relPath), data)
}

// Albums lists every album, the newest first.
func (l *Library) Albums(ctx context.Context) ([]models.AlbumSummary, error) {
	return getAlbumSummaries(ctx, l.db)
}
