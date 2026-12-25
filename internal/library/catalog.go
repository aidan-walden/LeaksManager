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
	"slices"
	"strings"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

// SourceMetadata is what a catalog says about a song. The import uses an empty field's
// usual source instead: the file's tags, or the producer aliases.
type SourceMetadata struct {
	Title string
	// Artists is empty unless the catalog knows all of them.
	Artists []string
	// Features are the guests it knows when it doesn't know the lead artist.
	Features  []string
	Producers []string
	Year      int
	// AlbumKey names the catalog album, or is empty for a song without one.
	AlbumKey string
	// NewAlbum is what to create if the user chose a new album and this is its first song.
	NewAlbum NewCatalogAlbum
}

// CatalogOrigin identifies the catalog song that a download came from.
type CatalogOrigin struct {
	SpreadsheetID, SongKey, URL string
	Claims
}

// Claims is what a sheet says about a file, in its own words.
type Claims struct{ Quality, Availability, Length string }

var (
	// ErrAlbumGone means that the album chosen for a download no longer exists.
	ErrAlbumGone = errors.New("the album for this song was deleted; download it again to choose another")
	// ErrNoAlbumArtist means that a new album would have no artist.
	ErrNoAlbumArtist = errors.New("the album needs an artist: set the sheet's main artist first")
)

// DraftDownload is step one of importing a downloaded file, which must already be in
// uploads/songs. What the catalog knows wins over the file's tags. It also returns the
// artists that the user has to map. Those come from the tags, so there are none if the
// catalog knows the artists.
func (l *Library) DraftDownload(ctx context.Context, filename, relPath string, source SourceMetadata) (models.SongImportDraft, []string, error) {
	draft, err := l.draftSong(ctx, filename, relPath, source.AlbumKey == "")
	if err != nil {
		return draft, nil, err
	}
	if source.Title != "" {
		draft.Metadata.Title = &source.Title
	}
	if source.Year > 0 {
		draft.Metadata.Year = &source.Year
	}
	if len(source.Artists) > 0 {
		draft.ParsedArtists = nil
		return draft, nil, nil
	}
	// The catalog's guests need no mapping. What is left is whoever it doesn't know.
	draft.ParsedArtists = slices.DeleteFunc(draft.ParsedArtists, func(name string) bool {
		return slices.ContainsFunc(source.Features, func(f string) bool { return strings.EqualFold(f, name) })
	})
	unmapped, err := l.unmappedArtists(ctx, draft.ParsedArtists)
	draft.HasUnmappedArtists = len(unmapped) > 0
	return draft, unmapped, err
}

// ImportDownload is step two. artistMapping is the user's answer for the artists that step
// one returned. The local album is looked up here, because the user can choose another one
// or delete it in the meantime.
//
// Everything happens in one transaction, so a failed import leaves nothing behind: not a
// new album, not an artist, and not the file. A failure to write the song's tags is not an
// error, because the song stays: it comes back as tagError.
func (l *Library) ImportDownload(ctx context.Context, draft models.SongImportDraft, source SourceMetadata,
	artistMapping map[string]*int64, origin CatalogOrigin) (song models.Song, tagError string, err error) {
	owned := []string{draft.Filepath}
	defer func() {
		if err != nil {
			storage.CleanupFiles(l.staticPath, owned)
		}
	}()
	settings, err := l.GetSettings(ctx)
	if err != nil {
		return models.Song{}, "", err
	}
	if settings.ClearTrackNumberOnUpload {
		draft.Metadata.TrackNumber = nil
	}
	err = db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		var album *models.AlbumWithArtists
		if source.AlbumKey != "" {
			if album, err = l.catalogAlbum(ctx, tx, source, origin.SpreadsheetID, &owned); err != nil {
				return err
			}
			// The song takes over everything its album has.
			draft.AlbumID = &album.ID
			draft.Metadata.Year = cmp.Or(positive(album.Year), draft.Metadata.Year)
			draft.Metadata.Genre = cmp.Or(positive(album.Genre), draft.Metadata.Genre)
			if positive(album.ArtworkPath) != nil {
				draft.Metadata.Artwork = nil
			}
		} else if draft.AlbumID != nil { // the album that the file's tags name
			if album, err = getAlbumWithArtists(ctx, tx, *draft.AlbumID); err != nil {
				return err
			}
			if album == nil {
				draft.AlbumID = nil
			}
		}

		artistIDs, err := downloadArtistIDs(ctx, tx, draft, source, album, artistMapping)
		if err != nil {
			return err
		}
		var producerIDs []int64
		if len(source.Producers) > 0 {
			producerIDs, err = findOrCreateProducers(ctx, tx, source.Producers)
		} else {
			producerIDs, err = matchProducersFromFilename(ctx, tx, draft.OriginalFilename, artistIDs)
		}
		if err != nil {
			return err
		}

		var artworkPath *string
		if draft.Metadata.Artwork != nil {
			if artworkPath = l.saveEmbeddedArtwork(ctx, draft); artworkPath != nil {
				owned = append(owned, *artworkPath)
			}
		} else if album != nil {
			artworkPath = positive(album.ArtworkPath)
		}
		if song, err = insertSong(ctx, tx, songInput(draft, artistIDs, producerIDs, artworkPath)); err != nil {
			return err
		}
		return saveOrigin(ctx, tx, song.ID, &origin)
	})
	if err != nil {
		return models.Song{}, "", err
	}
	return song, l.WriteSongMetadata(ctx, song.ID).Error, nil
}

// catalogAlbum returns the local album for a download. If the user chose a new one, the
// first download creates it here, and the ones after it find it. Files that must go away if
// the transaction fails are added to owned.
func (l *Library) catalogAlbum(ctx context.Context, tx *sql.Tx, source SourceMetadata, spreadsheetID string, owned *[]string) (*models.AlbumWithArtists, error) {
	choices, err := catalogAlbumChoices(ctx, tx, spreadsheetID)
	if err != nil {
		return nil, err
	}
	albumID, chosen := choices[source.AlbumKey]
	if !chosen {
		return nil, ErrAlbumGone
	}
	if albumID == nil {
		created, err := l.createCatalogAlbum(ctx, tx, source.NewAlbum, owned)
		if err != nil {
			return nil, err
		}
		albumID = &created
		if err := chooseCatalogAlbum(ctx, tx, spreadsheetID, source.AlbumKey, albumID); err != nil {
			return nil, err
		}
	}
	return getAlbumWithArtists(ctx, tx, *albumID)
}

// downloadArtistIDs returns a download's artists: those that the catalog lists, or else
// those from the file's tags. If neither names a lead artist it is the album's, as in any
// import. Guests that the catalog knows come last.
func downloadArtistIDs(ctx context.Context, tx *sql.Tx, draft models.SongImportDraft, source SourceMetadata,
	album *models.AlbumWithArtists, artistMapping map[string]*int64) ([]int64, error) {
	var ids []int64
	add := func(id int64) {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	listed := source.Artists
	if len(listed) == 0 {
		listed = source.Features
		for _, name := range draft.ParsedArtists {
			if id := artistMapping[name]; id != nil {
				add(*id)
				continue
			}
			id, err := findOrCreateArtist(ctx, tx, name)
			if err != nil {
				return nil, err
			}
			add(id)
		}
		if len(ids) == 0 && album != nil {
			ids = artistIDsOf(album.Artists)
		}
	}
	for _, name := range listed {
		id, err := findOrCreateArtist(ctx, tx, name)
		if err != nil {
			return nil, err
		}
		add(id)
	}
	return ids, nil
}

// saveOrigin notes which catalog song the song's file is from. nil forgets it.
func saveOrigin(ctx context.Context, tx *sql.Tx, songID int64, origin *CatalogOrigin) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM catalog_downloads WHERE song_id = ?`, songID)
	if err != nil || origin == nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO catalog_downloads (song_id, spreadsheet_id, song_key, url, quality, availability, length)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, songID, origin.SpreadsheetID, origin.SongKey, origin.URL, origin.Quality, origin.Availability, origin.Length)
	return err
}

// originOf returns nil for a song that isn't from the catalog.
func originOf(ctx context.Context, q db.Querier, songID int64) (*CatalogOrigin, error) {
	return queryFirst(ctx, q, func(o *CatalogOrigin) []any {
		return []any{&o.SpreadsheetID, &o.SongKey, &o.URL, &o.Quality, &o.Availability, &o.Length}
	}, `SELECT spreadsheet_id, song_key, url, COALESCE(quality, ''), COALESCE(availability, ''), COALESCE(length, '')
		FROM catalog_downloads WHERE song_id = ?`, songID)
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

// CatalogAlbumChoices returns the local album that the user chose for each catalog album,
// by key. It is nil for a new album that the first download will create.
func (l *Library) CatalogAlbumChoices(ctx context.Context, spreadsheetID string) (map[string]*int64, error) {
	return catalogAlbumChoices(ctx, l.db, spreadsheetID)
}

func catalogAlbumChoices(ctx context.Context, q db.Querier, spreadsheetID string) (map[string]*int64, error) {
	type choice struct {
		key     string
		albumID *int64
	}
	rows, err := queryAll(ctx, q, func(c *choice) []any { return []any{&c.key, &c.albumID} },
		`SELECT album_key, album_id FROM catalog_album_mappings WHERE spreadsheet_id = ?1
		 UNION ALL SELECT album_key, NULL FROM catalog_new_albums WHERE spreadsheet_id = ?1`, spreadsheetID)
	if err != nil {
		return nil, err
	}
	choices := make(map[string]*int64, len(rows))
	for _, c := range rows {
		choices[c.key] = c.albumID
	}
	return choices, nil
}

// ChooseCatalogAlbum remembers which local album a catalog album's songs go to. Without an
// album ID it is a new one, which the first successful download creates. Songs that were
// downloaded before stay where they are.
func (l *Library) ChooseCatalogAlbum(ctx context.Context, spreadsheetID, albumKey string, albumID *int64) error {
	return db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		return chooseCatalogAlbum(ctx, tx, spreadsheetID, albumKey, albumID)
	})
}

func chooseCatalogAlbum(ctx context.Context, tx *sql.Tx, spreadsheetID, albumKey string, albumID *int64) error {
	for _, table := range []string{"catalog_album_mappings", "catalog_new_albums"} {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM `+table+` WHERE spreadsheet_id = ? AND album_key = ?`, spreadsheetID, albumKey); err != nil {
			return err
		}
	}
	if albumID == nil {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO catalog_new_albums (spreadsheet_id, album_key) VALUES (?, ?)`, spreadsheetID, albumKey)
		return err
	}
	album, err := queryFirst(ctx, tx, idDest, `SELECT id FROM albums WHERE id = ?`, *albumID)
	if err != nil {
		return err
	}
	if album == nil {
		return fmt.Errorf("album %d not found", *albumID)
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO catalog_album_mappings (spreadsheet_id, album_key, album_id) VALUES (?, ?, ?)`,
		spreadsheetID, albumKey, *albumID)
	return err
}

// NewCatalogAlbum describes a local album to create from a catalog album.
type NewCatalogAlbum struct {
	Name        string
	Artists     []string
	Year        *int
	ArtworkPath *string // copied, because the catalog's own file can go away
}

func (l *Library) createCatalogAlbum(ctx context.Context, tx *sql.Tx, in NewCatalogAlbum, owned *[]string) (int64, error) {
	if len(in.Artists) == 0 {
		return 0, ErrNoAlbumArtist
	}
	var artistIDs []int64
	for _, name := range in.Artists {
		id, err := findOrCreateArtist(ctx, tx, name)
		if err != nil {
			return 0, err
		}
		artistIDs = append(artistIDs, id)
	}
	var artworkPath *string
	if in.ArtworkPath != nil {
		relPath, err := l.copyArtwork(*in.ArtworkPath)
		if err != nil {
			slog.WarnContext(ctx, "copy catalog artwork", "album", in.Name, "err", err)
		} else {
			artworkPath = &relPath
			*owned = append(*owned, relPath)
		}
	}
	album, err := insertAlbum(ctx, tx, models.Album{Name: in.Name, Year: positive(in.Year), ArtworkPath: artworkPath}, artistIDs)
	return album.ID, err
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
