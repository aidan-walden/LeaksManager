// Package app is the desktop shell: the window, the methods the renderer can call and the
// uploaded files it can load.
package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"log/slog"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"leaks-manager/internal/db"
	"leaks-manager/internal/library"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

const appName = "Leaks Manager"

// icloudSyncEvent carries each new ICloudSyncStatus.
const icloudSyncEvent = "icloud-sync"

// Run opens the library and shows the app until the user quits. build is the built renderer.
func Run(build fs.FS) error {
	conn, paths, err := openLibrary()
	if err != nil {
		return showStartupError(err)
	}

	lib := library.New(conn, paths.StaticPath)
	if err := lib.FinishUpgrades(context.Background()); err != nil {
		log.Printf("finish upgrades: %v", err)
	}
	service := newService(lib, paths.StaticPath)
	service.catalog = newCatalog(conn, lib, paths.StaticPath)
	service.icloudSync.Report = func(status models.ICloudSyncStatus) {
		application.Get().Event.Emit(icloudSyncEvent, status)
	}
	service.syncer.ConfirmOpen = confirmOpenMusic
	service.reveal = revealFile

	var dropped droppedFiles
	app := application.New(application.Options{
		Name: appName,
		// Wails logs the arguments of every call at debug level, which would include the
		// password of an Apple sign-in.
		LogLevel: slog.LevelInfo,
		Services: []application.Service{application.NewService(service)},
		Assets: application.AssetOptions{
			Handler:    rendererHandler(build),
			Middleware: assetMiddleware(paths.StaticPath, &service.staged, &dropped),
		},
		// Not a defer: on macOS the process can exit without Run returning.
		OnShutdown: func() {
			service.icloudSync.Close()
			service.catalog.Close()
			if err := service.account.Close(); err != nil {
				log.Printf("close Apple account: %v", err)
			}
			if err := conn.Close(); err != nil {
				log.Printf("close database: %v", err)
			}
		},
	})

	// macOS apps outlive their windows. Wails re-shows a hidden window on a Dock click, but
	// a closed one is gone and has to be created again.
	app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) {
		if len(app.Window.GetAll()) == 0 {
			openWindow(app, &dropped, service.icloudSync.Focus)
		}
	})
	openWindow(app, &dropped, service.icloudSync.Focus)

	service.icloudSync.Start()

	return app.Run()
}

func openLibrary() (*sql.DB, storage.Paths, error) {
	paths, err := storage.ResolvePaths(packaged)
	if err != nil {
		return nil, paths, err
	}
	if err := paths.EnsureDirs(); err != nil {
		return nil, paths, fmt.Errorf("create data folders: %w", err)
	}
	conn, err := db.Open(context.Background(), paths.DBPath)
	if err != nil {
		return nil, paths, fmt.Errorf("open %s: %w", paths.DBPath, err)
	}
	return conn, paths, nil
}

func openWindow(app *application.App, dropped *droppedFiles, onFocus func()) {
	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:  appName,
		Width:  1280,
		Height: 800,
		URL:    "/",
		// With this on, Wails takes file drops for itself and the page's drop zones get no
		// File objects. On Linux they get none either way: see droppedFiles.
		EnableFileDrop: runtime.GOOS == "linux",
	})
	window.OnWindowEvent(events.Common.WindowFocus, func(*application.WindowEvent) { onFocus() })
	window.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		drop := event.Context()
		if target := drop.DropTargetDetails(); target != nil {
			app.Event.Emit(filesDroppedEvent, filesDropped{
				Zone:  target.Attributes["data-file-drop-target"],
				Files: dropped.add(drop.DroppedFiles()),
			})
		}
	})
	keepOnApp(window)
}

// keepOnApp sends the window back to the app if it ever loads a remote page. Wails has no
// hook to refuse a navigation, so this backs up the renderer's own link handling.
func keepOnApp(window application.Window) {
	home := "wails://localhost/"
	if runtime.GOOS == "windows" {
		home = "http://wails.localhost/"
	}
	script := fmt.Sprintf(
		`if (/^https?:$/.test(location.protocol) && location.hostname !== "wails.localhost") location.replace(%q)`,
		home)
	for _, loaded := range []events.WindowEventType{
		events.Linux.WindowLoadCommitted,
		events.Mac.WebViewDidCommitNavigation,
		events.Windows.WebViewNavigationCompleted,
	} {
		window.OnWindowEvent(loaded, func(*application.WindowEvent) { window.ExecJS(script) })
	}
}

// showStartupError reports a failure that happened before there was a window to show it in.
func showStartupError(cause error) error {
	app := application.New(application.Options{Name: appName})
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		dialog := app.Dialog.Error().
			SetTitle(appName + " could not start").
			SetMessage(cause.Error())
		// Windows only runs the callback of a button with its own label, "OK".
		dialog.AddButton("OK").SetAsDefault().SetAsCancel().OnClick(app.Quit)
		dialog.Show()
	})
	return errors.Join(cause, app.Run())
}

func confirmOpenMusic(ctx context.Context) (bool, error) {
	app := application.Get()
	answer := make(chan bool, 1)
	dialog := app.Dialog.Question().
		SetTitle("Apple Music Closed").
		SetMessage("Apple Music needs to be open before continuing. Open Apple Music now?")
	dialog.AddButton("Open Apple Music").SetAsDefault().OnClick(func() { answer <- true })
	dialog.AddButton("Cancel").SetAsCancel().OnClick(func() { answer <- false })
	if window := app.Window.Current(); window != nil {
		dialog.AttachToWindow(window)
	}
	dialog.Show()

	select {
	case open := <-answer:
		return open, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}
