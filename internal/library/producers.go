package library

import (
	"context"

	"leaks-manager/internal/models"
)

func (l *Library) CreateProducerWithAliases(ctx context.Context, in models.CreateProducerInput) (models.Producer, error) {
	return models.Producer{}, errNotImplemented
}

func (l *Library) UpdateProducerWithAliases(ctx context.Context, in models.UpdateProducerInput) (models.Producer, error) {
	return models.Producer{}, errNotImplemented
}

func (l *Library) DeleteProducer(ctx context.Context, producerID int64) error {
	return errNotImplemented
}
