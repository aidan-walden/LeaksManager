package library

import (
	"context"

	"leaks-manager/internal/models"
)

// UploadAndExtractMetadata is step one of an import: it saves the files, reads their tags
// and reports which artists the library doesn't know. albumID is nil for a general import.
func (l *Library) UploadAndExtractMetadata(ctx context.Context, files []models.FileUpload, albumID *int64) (models.UploadAndExtractResult, error) {
	return models.UploadAndExtractResult{}, errNotImplemented
}

// CreateSongsWithMetadata is step two: it applies the user's artist mapping and creates
// the songs.
func (l *Library) CreateSongsWithMetadata(ctx context.Context, in models.CreateSongsWithMetadataInput) ([]models.Song, error) {
	return nil, errNotImplemented
}
