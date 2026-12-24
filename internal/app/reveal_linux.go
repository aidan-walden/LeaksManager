package app

import (
	"context"
	"net/url"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/godbus/dbus/v5"
)

// revealFile asks the file manager over D-Bus to select the file. Wails' OpenFileManager
// can't be used: it expands environment variables, which breaks names like "A$AP Rocky",
// and it can block the UI thread for seconds.
func revealFile(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if showItem(ctx, path) == nil {
		return nil
	}
	// No file manager answered, so settle for opening the folder.
	cmd := exec.Command("xdg-open", filepath.Dir(path))
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

func showItem(ctx context.Context, path string) error {
	bus, err := dbus.SessionBus()
	if err != nil {
		return err
	}
	uri := url.URL{Scheme: "file", Path: path}
	return bus.Object("org.freedesktop.FileManager1", "/org/freedesktop/FileManager1").
		CallWithContext(ctx, "org.freedesktop.FileManager1.ShowItems", 0, []string{uri.String()}, "").Err
}
