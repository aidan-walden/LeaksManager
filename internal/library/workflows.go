package library

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"leaks-manager/internal/db"
	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

// UploadAndExtractMetadata is step one of an import: it saves the files, reads their tags
// and reports which artists the library doesn't know. albumID is nil for a general import.
func (l *Library) UploadAndExtractMetadata(ctx context.Context, files []models.FileUpload, albumID *int64) (_ models.UploadAndExtractResult, err error) {
	result := models.UploadAndExtractResult{
		FilesData:       make([]models.SongImportDraft, 0, len(files)),
		UnmappedArtists: []string{},
	}
	var saved []string
	defer func() {
		// The caller never learns these paths, so nothing else could delete them.
		if err != nil {
			storage.CleanupFiles(l.staticPath, saved)
		}
	}()

	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return models.UploadAndExtractResult{}, err
		}
		relPath, err := storage.SaveBase64(l.staticPath, storage.Songs, file.Filename, file.Base64Data)
		if err != nil {
			return models.UploadAndExtractResult{}, fmt.Errorf("save %s: %w", file.Filename, err)
		}
		saved = append(saved, relPath)
		draft, err := l.draftSong(ctx, file.Filename, relPath, albumID == nil)
		if err != nil {
			return models.UploadAndExtractResult{}, err
		}
		unmapped, err := l.unmappedArtists(ctx, draft.ParsedArtists)
		if err != nil {
			return models.UploadAndExtractResult{}, err
		}
		draft.HasUnmappedArtists = len(unmapped) > 0
		for _, name := range unmapped {
			// Names that differ only in case stay separate, because each needs its own
			// entry in the artist mapping.
			if !slices.Contains(result.UnmappedArtists, name) {
				result.UnmappedArtists = append(result.UnmappedArtists, name)
			}
		}
		if draft.Metadata.Artwork != nil {
			result.FilesWithArtwork++
		}
		result.FilesData = append(result.FilesData, draft)
	}
	return result, nil
}

// unmappedArtists returns the names that the library doesn't know.
func (l *Library) unmappedArtists(ctx context.Context, names []string) ([]string, error) {
	unmapped := []string{}
	for _, name := range names {
		artist, err := findArtistByName(ctx, l.db, name)
		if err != nil {
			return nil, err
		}
		if artist == nil {
			unmapped = append(unmapped, name)
		}
	}
	return unmapped, nil
}

// draftSong reads a saved file's tags. matchAlbum links it to the album named in them.
func (l *Library) draftSong(ctx context.Context, filename, relPath string, matchAlbum bool) (models.SongImportDraft, error) {
	draft := models.SongImportDraft{OriginalFilename: filename, Filepath: relPath}
	fullPath, err := storage.UploadsFilePath(l.staticPath, relPath)
	if err != nil {
		return draft, err
	}
	if meta, err := metadata.Read(fullPath); err != nil {
		slog.WarnContext(ctx, "read tags of upload", "file", filename, "err", err)
	} else {
		draft.Metadata = meta
	}
	draft.ParsedArtists = parseArtists(deref(draft.Metadata.Artist))

	if name := deref(draft.Metadata.Album); matchAlbum && name != "" {
		album, err := findAlbumByName(ctx, l.db, name)
		if err != nil {
			return draft, err
		}
		if album != nil {
			draft.AlbumID = &album.ID
		}
	}
	return draft, nil
}

// CreateSongsWithMetadata is step two: it applies the user's artist mapping and creates
// the songs. It skips a file it can't import. It only returns an error when it created no
// songs, because the renderer deletes every upload after an error.
func (l *Library) CreateSongsWithMetadata(ctx context.Context, in models.CreateSongsWithMetadataInput) ([]models.Song, error) {
	settings, err := l.GetSettings(ctx)
	if err != nil {
		return []models.Song{}, err
	}
	artistIDs, err := l.resolveArtistMapping(ctx, in)
	if err != nil {
		return []models.Song{}, err
	}

	created := make([]models.Song, 0, len(in.FilesData))
	for _, draft := range in.FilesData {
		draft.AlbumID = cmp.Or(in.AlbumID, draft.AlbumID)
		if settings.ClearTrackNumberOnUpload {
			draft.Metadata.TrackNumber = nil
		}
		if !in.UseEmbeddedArtwork {
			draft.Metadata.Artwork = nil
		}
		song, err := l.importSong(ctx, draft, artistIDs)
		if err != nil {
			slog.ErrorContext(ctx, "import song", "file", draft.OriginalFilename, "err", err)
			continue
		}
		created = append(created, song)
		// The song stays even if its tags can't be written, such as in an unsupported format.
		l.WriteSongMetadata(ctx, song.ID)
	}
	return created, nil
}

// resolveArtistMapping returns the artist ID for each mapped name, creating the artists the
// user asked for. All of them are created or none, so a failed import can be retried.
func (l *Library) resolveArtistMapping(ctx context.Context, in models.CreateSongsWithMetadataInput) (map[string]int64, error) {
	// A Go map has lost the order of the renderer's object, so rebuild it.
	var names []string
	for _, draft := range in.FilesData {
		names = append(names, draft.ParsedArtists...)
	}
	names = append(names, slices.Sorted(maps.Keys(in.ArtistMapping))...)

	ids := make(map[string]int64, len(in.ArtistMapping))
	err := db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		for _, name := range names {
			id, mapped := in.ArtistMapping[name]
			if _, done := ids[name]; done || !mapped {
				continue
			}
			if id != nil {
				ids[name] = *id
				continue
			}
			var err error
			// Also finds an artist created earlier in this loop under another case.
			if ids[name], err = findOrCreateArtist(ctx, tx, name); err != nil {
				return err
			}
		}
		return nil
	})
	return ids, err
}

func findOrCreateArtist(ctx context.Context, tx *sql.Tx, name string) (int64, error) {
	artist, err := findArtistByName(ctx, tx, name)
	if err != nil {
		return 0, err
	}
	if artist != nil {
		return artist.ID, nil
	}
	created, err := createArtist(ctx, tx, models.CreateArtistInput{Name: name})
	return created.ID, err
}

// importSong creates one song. If it fails, it deletes the song's upload and any artwork
// saved for it.
func (l *Library) importSong(ctx context.Context, draft models.SongImportDraft, mapping map[string]int64) (_ models.Song, err error) {
	relPath, err := l.unclaimedUpload(ctx, draft.Filepath)
	if err != nil {
		return models.Song{}, err
	}
	owned := []string{relPath}
	defer func() {
		if err != nil {
			storage.CleanupFiles(l.staticPath, owned)
		}
	}()

	var album *models.AlbumWithArtists
	if draft.AlbumID != nil {
		if album, err = getAlbumWithArtists(ctx, l.db, *draft.AlbumID); err != nil {
			return models.Song{}, err
		}
	}
	artistIDs, err := draftArtistIDs(ctx, l.db, draft.ParsedArtists, mapping)
	if err != nil {
		return models.Song{}, err
	}
	if len(artistIDs) == 0 && album != nil {
		artistIDs = artistIDsOf(album.Artists)
	}
	producerIDs, err := matchProducersFromFilename(ctx, l.db, draft.OriginalFilename, artistIDs)
	if err != nil {
		return models.Song{}, err
	}

	meta := draft.Metadata
	var artworkPath *string
	if meta.Artwork != nil {
		if artworkPath = l.saveEmbeddedArtwork(ctx, draft); artworkPath != nil {
			owned = append(owned, *artworkPath)
		}
	} else if album != nil {
		artworkPath = positive(album.ArtworkPath)
	}

	draft.Filepath = relPath
	return l.createSong(ctx, songInput(draft, artistIDs, producerIDs, artworkPath))
}

func songInput(draft models.SongImportDraft, artistIDs, producerIDs []int64, artworkPath *string) models.CreateSongInput {
	meta := draft.Metadata
	return models.CreateSongInput{
		Name:        cmp.Or(deref(meta.Title), draft.OriginalFilename),
		Filepath:    draft.Filepath,
		ArtistIDs:   artistIDs,
		ProducerIDs: producerIDs,
		AlbumID:     draft.AlbumID,
		ArtworkPath: artworkPath,
		Genre:       positive(meta.Genre),
		Year:        positive(meta.Year),
		TrackNumber: positive(meta.TrackNumber),
		Duration:    positive(meta.Duration),
	}
}

// saveEmbeddedArtwork saves the art from a file's tags. It returns nil if that fails,
// because the song can do without.
func (l *Library) saveEmbeddedArtwork(ctx context.Context, draft models.SongImportDraft) *string {
	art := draft.Metadata.Artwork
	ext := "jpg"
	if art.MimeType == "image/png" {
		ext = "png"
	}
	saved, err := storage.SaveBase64(l.staticPath, storage.Artwork, "artwork."+ext, art.Data)
	if err != nil {
		slog.WarnContext(ctx, "save embedded artwork", "file", draft.OriginalFilename, "err", err)
		return nil
	}
	return &saved
}

// unclaimedUpload checks a path from the renderer and returns its stored form. It rejects a
// file that already belongs to a song, because a failed import deletes its file.
func (l *Library) unclaimedUpload(ctx context.Context, relPath string) (string, error) {
	fullPath, err := storage.UploadsFilePath(l.staticPath, relPath)
	if err != nil {
		return "", err
	}
	cleaned, err := filepath.Rel(l.staticPath, fullPath)
	if err != nil {
		return "", err
	}
	cleaned = filepath.ToSlash(cleaned)
	if !strings.HasPrefix(cleaned, path.Join(storage.UploadsRoot, string(storage.Songs))+"/") {
		return "", fmt.Errorf("path outside the songs folder not allowed: %s", relPath)
	}
	// Ignores cancellation: the import must get far enough to delete the upload.
	var claimed bool
	err = l.db.QueryRowContext(context.WithoutCancel(ctx),
		`SELECT EXISTS (SELECT 1 FROM songs WHERE LTRIM(filepath, '/') = ?)`, cleaned).Scan(&claimed)
	if err != nil {
		return "", err
	}
	if claimed {
		return "", fmt.Errorf("file already belongs to a song: %s", relPath)
	}
	return cleaned, nil
}

// draftArtistIDs drops repeats, since a tag like "Drake, drake" names one artist twice. It
// also drops names that are neither mapped nor in the library.
func draftArtistIDs(ctx context.Context, q db.Querier, names []string, mapping map[string]int64) ([]int64, error) {
	var ids []int64
	for _, name := range names {
		id, ok := mapping[name]
		if !ok {
			artist, err := findArtistByName(ctx, q, name)
			if err != nil {
				return nil, err
			}
			if artist == nil {
				continue
			}
			id = artist.ID
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// positive returns nil for an empty string or a number that isn't above zero.
func positive[T cmp.Ordered](p *T) *T {
	var zero T
	if p == nil || *p <= zero {
		return nil
	}
	return p
}
