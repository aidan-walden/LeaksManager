package library

import (
	"context"

	"leaks-manager/internal/models"
)

const songsPerPage = 25

func (l *Library) GetInitialData(ctx context.Context) (models.InitialData, error) {
	data := models.InitialData{IsMac: l.isMac, SongsPerPage: songsPerPage}
	var err error
	if data.Settings, err = l.GetSettings(ctx); err != nil {
		return models.InitialData{}, err
	}
	if data.Songs, err = l.GetSongsReadable(ctx, songsPerPage, 0); err != nil {
		return models.InitialData{}, err
	}
	if data.SongsCount, err = l.GetSongsCount(ctx); err != nil {
		return models.InitialData{}, err
	}
	if data.Albums, err = getAlbumSummaries(ctx, l.db); err != nil {
		return models.InitialData{}, err
	}
	if data.Artists, err = getArtists(ctx, l.db); err != nil {
		return models.InitialData{}, err
	}
	if data.Producers, err = getProducersWithAliases(ctx, l.db); err != nil {
		return models.InitialData{}, err
	}
	if data.HasUnsyncedChanges, err = l.hasUnsyncedChanges(ctx, data.Settings.ImportToAppleMusic); err != nil {
		return models.InitialData{}, err
	}
	return data, nil
}
