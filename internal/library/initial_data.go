package library

import (
	"context"

	"leaks-manager/internal/models"
)

func (l *Library) GetInitialData(ctx context.Context) (models.InitialData, error) {
	return models.InitialData{}, errNotImplemented
}
