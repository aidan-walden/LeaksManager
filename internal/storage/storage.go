// Package storage resolves where the library lives and guards access to uploaded files.
//
// The renderer is untrusted: every path it sends goes through UploadsFilePath, which
// confines it to the uploads folder. Stored paths use forward slashes and are relative to
// the static path, such as "uploads/songs/123-foo.mp3".
package storage

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	UploadsRoot = "uploads"
	// DataDirEnv overrides the folder holding local.db and uploads/, in any build.
	DataDirEnv = "LEAKS_MANAGER_DATA_DIR"

	appDirName = "leaks-manager"
	dbFilename = "local.db"
	devDir     = "svelte"
)

// Category is a folder under uploads/.
type Category string

const (
	Songs   Category = "songs"
	Artwork Category = "artwork"
)

// Paths locates the library. StaticPath is the folder that contains uploads/.
type Paths struct {
	DBPath     string
	StaticPath string
}

// ResolvePaths picks the data directory: DataDirEnv if set, else svelte/ in development,
// else the per-user config folder, which is where the Electron release kept it.
func ResolvePaths(packaged bool) (Paths, error) {
	dir := os.Getenv(DataDirEnv)
	switch {
	case dir != "":
	case !packaged:
		dir = devDir
	default:
		base, err := os.UserConfigDir()
		if err != nil {
			return Paths{}, fmt.Errorf("find data directory: %w", err)
		}
		dir = filepath.Join(base, appDirName)
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return Paths{}, err
	}
	return Paths{DBPath: filepath.Join(dir, dbFilename), StaticPath: dir}, nil
}

// EnsureDirs creates the data and upload folders.
func (p Paths) EnsureDirs() error {
	if err := os.MkdirAll(filepath.Dir(p.DBPath), 0o755); err != nil {
		return err
	}
	for _, c := range []Category{Songs, Artwork} {
		if err := os.MkdirAll(filepath.Join(p.StaticPath, UploadsRoot, string(c)), 0o755); err != nil {
			return err
		}
	}
	return nil
}

// normalizeRelPath accepts a leading slash, which old rows can have.
func normalizeRelPath(relPath string) (string, error) {
	cleaned := path.Clean(strings.ReplaceAll(strings.TrimSpace(relPath), `\`, "/"))
	cleaned = strings.TrimLeft(cleaned, "/")
	if cleaned == "" || cleaned == "." {
		return "", errors.New("empty upload path")
	}
	if !filepath.IsLocal(filepath.FromSlash(cleaned)) {
		return "", fmt.Errorf("path traversal not allowed: %s", relPath)
	}
	return cleaned, nil
}

// StaticFilePath resolves a stored path. Use it only for paths read from the database.
func StaticFilePath(staticPath, relPath string) (string, error) {
	cleaned, err := normalizeRelPath(relPath)
	if err != nil {
		return "", err
	}
	return filepath.Join(staticPath, filepath.FromSlash(cleaned)), nil
}

// UploadsFilePath resolves a path from the renderer, which must be inside uploads/.
func UploadsFilePath(staticPath, relPath string) (string, error) {
	cleaned, err := normalizeRelPath(relPath)
	if err != nil {
		return "", err
	}
	if cleaned != UploadsRoot && !strings.HasPrefix(cleaned, UploadsRoot+"/") {
		return "", fmt.Errorf("path outside uploads root not allowed: %s", relPath)
	}
	return StaticFilePath(staticPath, cleaned)
}

func normalizeFilename(filename string) (string, error) {
	trimmed := strings.TrimSpace(filename)
	switch {
	case trimmed == "":
		return "", errors.New("empty upload filename")
	case strings.ContainsRune(trimmed, 0), trimmed == ".", trimmed == "..":
		return "", fmt.Errorf("invalid upload filename: %q", filename)
	case strings.ContainsAny(trimmed, `/\`):
		return "", fmt.Errorf("upload filename must not contain path separators: %s", filename)
	}
	return trimmed, nil
}

// SaveBase64 writes an uploaded file under uploads/{category}/ and returns its stored path.
// A random token keeps names unique when a bulk import saves two files in one millisecond.
func SaveBase64(staticPath string, category Category, filename, base64Data string) (string, error) {
	safe, err := normalizeFilename(filename)
	if err != nil {
		return "", err
	}
	data, err := base64.StdEncoding.DecodeString(base64Data)
	if err != nil {
		return "", fmt.Errorf("decode upload: %w", err)
	}
	var token [6]byte
	rand.Read(token[:])
	relPath := path.Join(UploadsRoot, string(category),
		fmt.Sprintf("%d-%s-%s", time.Now().UnixMilli(), hex.EncodeToString(token[:]), safe))
	fullPath, err := UploadsFilePath(staticPath, relPath)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(fullPath, data, 0o644); err != nil {
		os.Remove(fullPath) // a full disk leaves a partial file, and the caller has no path to it
		return "", err
	}
	return relPath, nil
}

// CleanupFiles deletes uploaded files, skipping any it can't, and returns how many it deleted.
func CleanupFiles(staticPath string, relPaths []string) int {
	deleted := 0
	for _, relPath := range relPaths {
		fullPath, err := UploadsFilePath(staticPath, relPath)
		if err != nil {
			continue
		}
		if info, err := os.Lstat(fullPath); err != nil || info.IsDir() {
			continue
		}
		if os.Remove(fullPath) == nil {
			deleted++
		}
	}
	return deleted
}
