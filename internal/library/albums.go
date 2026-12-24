package library

import (
	"context"

	"leaks-manager/internal/models"
)

func (l *Library) CreateAlbum(ctx context.Context, in models.CreateAlbumInput) (models.Album, error) {
	return models.Album{}, errNotImplemented
}

func (l *Library) UpdateAlbum(ctx context.Context, in models.UpdateAlbumInput) error {
	return errNotImplemented
}

func (l *Library) UploadAlbumArt(ctx context.Context, albumID int64, filename, base64Data string) error {
	return errNotImplemented
}
