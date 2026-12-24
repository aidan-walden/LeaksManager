package library

import (
	"context"

	"leaks-manager/internal/models"
)

func (l *Library) GetSettings(ctx context.Context) (models.Settings, error) {
	return models.Settings{}, errNotImplemented
}

func (l *Library) UpdateSettings(ctx context.Context, in models.UpdateSettingsInput) (models.Settings, error) {
	return models.Settings{}, errNotImplemented
}
