package app

import (
	"context"
	"database/sql"

	"github.com/wailsapp/wails/v3/pkg/application"

	"leaks-manager/internal/catalog"
	"leaks-manager/internal/library"
	"leaks-manager/internal/models"
)

// catalogDownloadsEvent carries the downloads that changed, as a list of CatalogDownload.
const catalogDownloadsEvent = "catalog-downloads"

// catalogUpgradesEvent carries each new UpgradeCheck.
const catalogUpgradesEvent = "catalog-upgrades"

func newCatalog(conn *sql.DB, lib *library.Library, staticPath string) *catalog.Catalog {
	return catalog.New(conn, lib, staticPath, func(changed []models.CatalogDownload) {
		application.Get().Event.Emit(catalogDownloadsEvent, changed)
	}, func(check models.UpgradeCheck) {
		application.Get().Event.Emit(catalogUpgradesEvent, check)
	})
}

func (s *Service) GetCatalogSources(ctx context.Context) ([]models.CatalogSource, error) {
	return s.catalog.Sources(ctx)
}

// PreviewCatalogSource says what a sheet's link leads to, without adding it.
func (s *Service) PreviewCatalogSource(ctx context.Context, sheetURL string) (models.CatalogPreview, error) {
	return s.catalog.Preview(ctx, sheetURL)
}

func (s *Service) AddCatalogSource(ctx context.Context, sheetURL, mainArtist string) (models.CatalogSourceResult, error) {
	return s.catalog.Add(ctx, sheetURL, mainArtist)
}

func (s *Service) SetCatalogMainArtist(ctx context.Context, sourceID int64, mainArtist string) error {
	return s.catalog.SetMainArtist(ctx, sourceID, mainArtist)
}

func (s *Service) RemoveCatalogSource(ctx context.Context, sourceID int64) error {
	return s.catalog.Remove(ctx, sourceID)
}

// RefreshCatalogTab fetches a tab again, or for the first time.
func (s *Service) RefreshCatalogTab(ctx context.Context, sourceID int64, gid string) (models.CatalogSourceResult, error) {
	return s.catalog.Refresh(ctx, sourceID, gid)
}

func (s *Service) GetCatalogTab(ctx context.Context, sourceID int64, gid string) (models.CatalogTabView, error) {
	return s.catalog.Tab(ctx, sourceID, gid)
}

func (s *Service) GetCatalogSongs(ctx context.Context, query models.CatalogQuery, limit, offset int) (models.CatalogSongPage, error) {
	return s.catalog.Songs(ctx, query, limit, offset)
}

// ChooseCatalogAlbum sets the local album for a catalog album's songs. Without one it is a
// new album, which the first successful download creates.
func (s *Service) ChooseCatalogAlbum(ctx context.Context, sourceID int64, gid, albumKey string, localAlbumID *int64) error {
	return s.catalog.ChooseAlbum(ctx, sourceID, gid, albumKey, localAlbumID)
}

func (s *Service) StartCatalogDownloads(ctx context.Context, input models.CatalogDownloadInput) (models.CatalogDownloadStart, error) {
	return s.catalog.Start(ctx, input)
}

func (s *Service) GetCatalogDownloads() models.CatalogDownloadList {
	return s.catalog.Downloads()
}

// ResolveCatalogArtists answers the downloads that wait for unknown artists.
func (s *Service) ResolveCatalogArtists(artistMapping map[string]*int64) {
	s.catalog.ResolveArtists(artistMapping)
}

// CancelCatalogDownloads cancels the given downloads, or all of them if there are none.
func (s *Service) CancelCatalogDownloads(ids []int64) {
	s.catalog.Cancel(ids)
}

func (s *Service) ClearFinishedCatalogDownloads() {
	s.catalog.ClearFinished()
}

// GetUpgrades lists the better versions that the last checks found, and says what the
// current one does.
func (s *Service) GetUpgrades(ctx context.Context) (models.UpgradeList, error) {
	return s.catalog.Upgrades(ctx)
}

// GetUpgradeCandidates lists the songs that may have a better file in the sheets, going by the
// stored copies of the sheets. It downloads nothing.
func (s *Service) GetUpgradeCandidates(ctx context.Context) (models.UpgradeCandidates, error) {
	return s.catalog.UpgradeCandidates(ctx)
}

func (s *Service) StartUpgradeCheck() error { return s.catalog.CheckUpgrades() }

// StartUpgradeCheckOf compares only the songs that the user chose.
func (s *Service) StartUpgradeCheckOf(selection models.UpgradeSelection) error {
	return s.catalog.CheckChosen(selection)
}

// ContinueUpgradeCheck agrees to the downloads that a check waits for.
func (s *Service) ContinueUpgradeCheck() { s.catalog.ContinueUpgradeCheck() }

func (s *Service) CancelUpgradeCheck() { s.catalog.CancelUpgradeCheck() }

// ApplyUpgrades replaces the audio of the songs. Nothing else about them changes.
func (s *Service) ApplyUpgrades(ctx context.Context, choices []models.UpgradeChoice) (models.UpgradeResult, error) {
	return s.catalog.TakeUpgrades(ctx, choices)
}

func (s *Service) DismissUpgrades(ctx context.Context, choices []models.UpgradeChoice) error {
	return s.catalog.DismissUpgrades(ctx, choices)
}

// DecideUpgradesLater keeps offers in the list that the user was asked about.
func (s *Service) DecideUpgradesLater(ctx context.Context, choices []models.UpgradeChoice) error {
	return s.catalog.DecideUpgradesLater(ctx, choices)
}

// UseFileForUpgrade takes a file that the user downloaded in the browser for an upgrade.
func (s *Service) UseFileForUpgrade(ctx context.Context, id int64, file StagedUpload) error {
	data, err := s.staged.take(file.UploadID)
	if err != nil {
		return err
	}
	return s.catalog.UseDownloadedFile(ctx, id, data)
}

// UndoUpgrade returns whether Apple Music may have both versions of the song now.
func (s *Service) UndoUpgrade(ctx context.Context, songID int64) (twoTracks bool, err error) {
	return s.catalog.UndoUpgrade(ctx, songID)
}

// DeleteReplacedFiles deletes the files from before the upgrades.
func (s *Service) DeleteReplacedFiles(ctx context.Context) error {
	return s.catalog.DeleteReplacedFiles(ctx)
}
