package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"leaks-manager/internal/applemusic"
	"leaks-manager/internal/catalog"
	"leaks-manager/internal/icloud"
	"leaks-manager/internal/icloudsync"
	"leaks-manager/internal/library"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

// Service is the API the renderer calls. Every exported method gets a TypeScript binding,
// so after changing one, run `wails3 task generate:bindings`.
type Service struct {
	lib        *library.Library
	syncer     *applemusic.Syncer
	account    *icloud.Account
	catalog    *catalog.Catalog
	icloudSync *icloudsync.Syncer
	staticPath string
	reveal     func(path string) error

	syncing sync.Mutex
	staged  stagedUploads
	// artwork holds the embedded art of files between the two import steps, by file path.
	artwork sync.Map
}

func newService(lib *library.Library, staticPath string) *Service {
	account := icloud.NewAccount(filepath.Join(staticPath, "apple-account"))
	syncer := &applemusic.Syncer{
		Library:    lib,
		StaticPath: staticPath,
		OpenCloud: func(ctx context.Context) (applemusic.CloudLibrary, error) {
			return account.OpenLibrary(ctx)
		},
	}
	return &Service{
		lib:     lib,
		syncer:  syncer,
		account: account,
		icloudSync: icloudsync.New(icloudsync.Options{
			Library:    lib,
			StaticPath: staticPath,
			Account:    account.Key,
			Open:       func() (icloudsync.Remote, error) { return account.OpenRemote() },
			Settle:     func(ctx context.Context, remote icloudsync.Remote) error { return syncer.SettleVersions(ctx, remote) },
		}),
		staticPath: staticPath,
	}
}

// StagedUpload names a file whose content was already sent to stagedUploadsPrefix.
type StagedUpload struct {
	Filename string `json:"filename"`
	UploadID string `json:"uploadId"`
}

func (s *Service) GetInitialData(ctx context.Context) (models.InitialData, error) {
	return s.lib.GetInitialData(ctx)
}

func (s *Service) CreateArtist(ctx context.Context, input models.CreateArtistInput) (models.Artist, error) {
	return s.lib.CreateArtist(ctx, input)
}

func (s *Service) CreateAlbum(ctx context.Context, input models.CreateAlbumInput) (models.Album, error) {
	return s.lib.CreateAlbum(ctx, input)
}

func (s *Service) UpdateAlbum(ctx context.Context, input models.UpdateAlbumInput) error {
	return s.lib.UpdateAlbum(ctx, input)
}

func (s *Service) DeleteAlbum(ctx context.Context, albumID int64) (models.BatchResult, error) {
	return s.lib.DeleteAlbum(ctx, albumID)
}

func (s *Service) UploadAlbumArt(ctx context.Context, albumID int64, filename, base64Data string) error {
	return s.lib.UploadAlbumArt(ctx, albumID, filename, base64Data)
}

func (s *Service) CreateProducerWithAliases(ctx context.Context, input models.CreateProducerInput) (models.Producer, error) {
	return s.lib.CreateProducerWithAliases(ctx, input)
}

func (s *Service) UpdateProducerWithAliases(ctx context.Context, input models.UpdateProducerInput) (models.Producer, error) {
	return s.lib.UpdateProducerWithAliases(ctx, input)
}

func (s *Service) DeleteProducer(ctx context.Context, producerID int64) error {
	return s.lib.DeleteProducer(ctx, producerID)
}

func (s *Service) WriteProducerMetadata(ctx context.Context, producerID int64) (models.BatchResult, error) {
	return s.lib.WriteProducerMetadata(ctx, producerID)
}

func (s *Service) UpdateSong(ctx context.Context, input models.UpdateSongInput) (*models.SongReadable, error) {
	return s.lib.UpdateSong(ctx, input)
}

func (s *Service) DeleteSong(ctx context.Context, songID int64) error {
	err := s.lib.DeleteSong(ctx, songID)
	s.catalog.CleanUpgrades(context.WithoutCancel(ctx))
	return err
}

// UploadSongAgain lets the next sync upload a song that the user deleted in Apple Music.
func (s *Service) UploadSongAgain(ctx context.Context, songID int64) error {
	return s.lib.UploadSongAgain(ctx, songID)
}

func (s *Service) GetSongsReadable(ctx context.Context, limit, offset int) ([]models.SongReadable, error) {
	return s.lib.GetSongsReadable(ctx, limit, offset)
}

func (s *Service) GetSongsCount(ctx context.Context) (int, error) {
	return s.lib.GetSongsCount(ctx)
}

func (s *Service) WriteSongMetadata(ctx context.Context, songID int64) models.SongProcessingResult {
	return s.lib.WriteSongMetadata(ctx, songID)
}

func (s *Service) WriteAlbumMetadata(ctx context.Context, albumID int64) (models.BatchResult, error) {
	return s.lib.WriteAlbumMetadata(ctx, albumID)
}

func (s *Service) UpdateSettings(ctx context.Context, input models.UpdateSettingsInput) (models.Settings, error) {
	before, err := s.lib.GetSettings(ctx)
	if err != nil {
		return models.Settings{}, err
	}
	settings, err := s.lib.UpdateSettings(ctx, input)
	if err == nil && settings.AppleMusicMethod != before.AppleMusicMethod {
		s.icloudSync.Reset(ctx) // It only runs with the SDK.
	}
	return settings, err
}

// CleanupFiles deletes uploads the user decided not to import and returns how many it deleted.
func (s *Service) CleanupFiles(relPaths []string) int {
	for _, relPath := range relPaths {
		s.artwork.Delete(relPath)
	}
	return storage.CleanupFiles(s.staticPath, relPaths)
}

// ShowInFileExplorer selects an uploaded file in the system's file manager.
func (s *Service) ShowInFileExplorer(relPath string) error {
	fullPath, err := storage.UploadsFilePath(s.staticPath, relPath)
	if err != nil {
		return err
	}
	if _, err := os.Stat(fullPath); err != nil {
		return fmt.Errorf("show file: %w", err)
	}
	return s.reveal(fullPath)
}

// UploadAndExtractMetadata is step one of an import. The drafts say whether a file has
// embedded artwork but leave out its data: the renderer never shows it, and sending the art
// of a large import back in step two would exceed the 64 MiB that Wails allows per call.
func (s *Service) UploadAndExtractMetadata(ctx context.Context, files []StagedUpload, albumID *int64) (models.UploadAndExtractResult, error) {
	// If one file is missing, the import stops and nothing else would claim the others.
	defer func() {
		for _, file := range files {
			s.staged.discard(file.UploadID)
		}
	}()
	uploads := make([]models.FileUpload, len(files))
	for i, file := range files {
		data, err := s.staged.take(file.UploadID)
		if err != nil {
			return models.UploadAndExtractResult{}, fmt.Errorf("upload %s: %w", file.Filename, err)
		}
		uploads[i] = models.FileUpload{Filename: file.Filename, Base64Data: data}
	}
	result, err := s.lib.UploadAndExtractMetadata(ctx, uploads, albumID)
	if err != nil {
		return result, err
	}
	s.stashArtwork(result.FilesData)
	return result, nil
}

// CreateSongsWithMetadata is step two of an import.
func (s *Service) CreateSongsWithMetadata(ctx context.Context, input models.CreateSongsWithMetadataInput) ([]models.Song, error) {
	s.restoreArtwork(input.FilesData)
	songs, err := s.lib.CreateSongsWithMetadata(ctx, input)
	if err != nil {
		return nil, err
	}
	for _, draft := range input.FilesData {
		s.artwork.Delete(draft.Filepath)
	}
	return songs, nil
}

func (s *Service) SyncSongsToAppleMusic(ctx context.Context) (models.SyncResult, error) {
	// Two syncs at once could add the same song to Apple Music twice.
	if !s.syncing.TryLock() {
		return models.SyncResult{}, errors.New("a sync is already running")
	}
	defer s.syncing.Unlock()
	// The songs from iCloud can wait, the user can't. Both at once would mix up what is new.
	resume, err := s.icloudSync.Pause(ctx)
	if err != nil {
		return models.SyncResult{}, err
	}
	defer resume()
	return s.syncer.Sync(ctx)
}

// GetICloudSync reports on the sync from the iCloud Music Library to the app.
func (s *Service) GetICloudSync(ctx context.Context) (models.ICloudSyncStatus, error) {
	return s.icloudSync.Status(ctx)
}

// SetICloudSync turns that sync on or off for the account that is signed in. It takes effect
// at once, and keeps all songs.
func (s *Service) SetICloudSync(ctx context.Context, enabled bool) (models.ICloudSyncStatus, error) {
	return s.icloudSync.SetEnabled(ctx, enabled)
}

// GetAppleAccount reports who is signed in for uploads through the unofficial SDK.
func (s *Service) GetAppleAccount() (models.AppleAccount, error) {
	username, err := s.account.Username()
	if err != nil || username == "" {
		return models.AppleAccount{}, err
	}
	return models.AppleAccount{Username: &username}, nil
}

// SignInToApple sends the password to Apple. It is never stored.
func (s *Service) SignInToApple(ctx context.Context, username, password string) (models.AppleSignIn, error) {
	result, err := s.account.SignIn(ctx, username, password)
	if err == nil && result.LoginID == nil {
		s.icloudSync.Reset(ctx)
	}
	return result, err
}

// UseAppleSecurityKey waits until the user inserts and touches the security key. Pass a PIN
// only after a result that asks for it. CancelAppleSignIn stops the wait.
func (s *Service) UseAppleSecurityKey(ctx context.Context, loginID, pin string) (models.AppleKeyResult, error) {
	result, err := s.account.UseSecurityKey(ctx, loginID, pin)
	if result.Done {
		s.icloudSync.Reset(ctx)
	}
	return result, err
}

func (s *Service) SubmitAppleCode(ctx context.Context, loginID, code string) error {
	if err := s.account.SubmitCode(ctx, loginID, code); err != nil {
		return err
	}
	s.icloudSync.Reset(ctx)
	return nil
}

func (s *Service) CancelAppleSignIn(loginID string) error {
	return s.account.CancelSignIn(loginID)
}

func (s *Service) SignOutOfApple(ctx context.Context) error {
	err := s.account.SignOut()
	s.icloudSync.Reset(ctx)
	return err
}

func (s *Service) stashArtwork(drafts []models.SongImportDraft) {
	for _, draft := range drafts {
		if art := draft.Metadata.Artwork; art != nil {
			s.artwork.Store(draft.Filepath, art.Data)
			art.Data = ""
		}
	}
}

func (s *Service) restoreArtwork(drafts []models.SongImportDraft) {
	for _, draft := range drafts {
		if data, ok := s.artwork.Load(draft.Filepath); ok && draft.Metadata.Artwork != nil {
			draft.Metadata.Artwork.Data = data.(string)
		}
	}
}
