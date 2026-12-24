package library

import (
	"sync"
	"testing"

	"leaks-manager/internal/models"
)

func TestUpdateSettingsChangesOnlyGivenFields(t *testing.T) {
	f := newFixture(t)
	_, err := f.UpdateSettings(f.ctx, models.UpdateSettingsInput{
		ClearTrackNumberOnUpload: ptr(true), AutomaticallyMakeSingles: ptr(true)})
	noErr(t, err)
	updated, err := f.UpdateSettings(f.ctx, models.UpdateSettingsInput{AutomaticallyMakeSingles: ptr(false)})
	noErr(t, err)

	settings, err := f.GetSettings(f.ctx)
	noErr(t, err)
	equal(t, "returned settings", updated, settings)
	equal(t, "clear track number", settings.ClearTrackNumberOnUpload, true)
	equal(t, "make singles", settings.AutomaticallyMakeSingles, false)
}

func TestImportToAppleMusicNeedsMac(t *testing.T) {
	for _, isMac := range []bool{true, false} {
		f := newFixture(t)
		f.isMac = isMac
		settings, err := f.GetSettings(f.ctx)
		noErr(t, err)
		equal(t, "default", settings.ImportToAppleMusic, isMac)
		equal(t, "stored default", f.int(`SELECT import_to_apple_music FROM settings`) == 1, isMac)

		settings, err = f.UpdateSettings(f.ctx, models.UpdateSettingsInput{ImportToAppleMusic: ptr(true)})
		noErr(t, err)
		equal(t, "enabled", settings.ImportToAppleMusic, isMac)
		equal(t, "stored", f.int(`SELECT import_to_apple_music FROM settings`) == 1, isMac)

		// A database from a Mac.
		f.exec(`UPDATE settings SET import_to_apple_music = 1`)
		f.song(models.CreateSongInput{Name: "Unsynced"})
		data, err := f.GetInitialData(f.ctx)
		noErr(t, err)
		equal(t, "read", data.Settings.ImportToAppleMusic, isMac)
		equal(t, "isMac", data.IsMac, isMac)
		equal(t, "has unsynced changes", data.HasUnsyncedChanges, isMac)

		settings, err = f.UpdateSettings(f.ctx, models.UpdateSettingsInput{ImportToAppleMusic: ptr(false)})
		noErr(t, err)
		equal(t, "disabled", settings.ImportToAppleMusic, false)
	}
}

func TestSettingsRowIsCreatedOnceUnderConcurrency(t *testing.T) {
	f := newFixture(t)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			var err error
			if i%2 == 0 {
				_, err = f.GetSettings(f.ctx)
			} else {
				_, err = f.UpdateSettings(f.ctx, models.UpdateSettingsInput{ClearTrackNumberOnUpload: ptr(true)})
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	equal(t, "rows", f.int(`SELECT COUNT(*) FROM settings`), 1)
	settings, err := f.GetSettings(f.ctx)
	noErr(t, err)
	equal(t, "update kept", settings.ClearTrackNumberOnUpload, true)
}
