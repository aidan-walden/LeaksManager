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
	"runtime"
	"strings"
	"syscall"
	"time"
)

const (
	UploadsRoot = "uploads"
	// DataDirEnv overrides the folder holding local.db and uploads/, in any build.
	DataDirEnv = "LEAKS_MANAGER_DATA_DIR"

	// removedDir keeps the files of songs that the iCloud sync removed.
	removedDir = "removed"

	appDirName = "leaks-manager"
	dbFilename = "local.db"
	devDir     = "svelte"
)

// Category is a folder under uploads/.
type Category string

const (
	Songs   Category = "songs"
	Artwork Category = "artwork"
	// Catalog holds artwork from Google Sheets and unfinished downloads. The app can fetch
	// all of it again.
	Catalog Category = "catalog"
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
	for _, c := range []Category{Songs, Artwork, Catalog} {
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
	data, err := base64.StdEncoding.DecodeString(base64Data)
	if err != nil {
		return "", fmt.Errorf("decode upload: %w", err)
	}
	return Save(staticPath, category, filename, data)
}

// Save is SaveBase64 for data that isn't encoded.
func Save(staticPath string, category Category, filename string, data []byte) (string, error) {
	relPath, fullPath, err := newUpload(staticPath, category, filename)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(fullPath, data, 0o644); err != nil {
		os.Remove(fullPath) // a full disk leaves a partial file, and the caller has no path to it
		return "", err
	}
	return relPath, nil
}

// Adopt moves a file that is already in the data folder to uploads/{category}/ and returns
// its stored path.
func Adopt(staticPath string, category Category, filename, oldPath string) (string, error) {
	relPath, fullPath, err := newUpload(staticPath, category, filename)
	if err != nil {
		return "", err
	}
	return relPath, os.Rename(oldPath, fullPath)
}

// MoveToRemoved takes an uploaded file out of the library but keeps it, in removed/ in the
// data folder.
func MoveToRemoved(staticPath, relPath string) error {
	fullPath, err := UploadsFilePath(staticPath, relPath)
	if err != nil {
		return err
	}
	dir := filepath.Join(staticPath, removedDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	target := filepath.Join(dir, filepath.Base(fullPath))
	if _, err := os.Lstat(target); err == nil { // Names have a random part, except in old rows.
		target = filepath.Join(dir, rand.Text()+"-"+filepath.Base(fullPath))
	}
	return os.Rename(fullPath, target)
}

// IsFull reports whether an error means that the disk is full.
func IsFull(err error) bool {
	const windowsDiskFull = syscall.Errno(112)
	return errors.Is(err, syscall.ENOSPC) || runtime.GOOS == "windows" && errors.Is(err, windowsDiskFull)
}

// newUpload picks a free path for an upload.
func newUpload(staticPath string, category Category, filename string) (relPath, fullPath string, err error) {
	safe, err := normalizeFilename(filename)
	if err != nil {
		return "", "", err
	}
	var token [6]byte
	rand.Read(token[:])
	relPath = path.Join(UploadsRoot, string(category),
		fmt.Sprintf("%d-%s-%s", time.Now().UnixMilli(), hex.EncodeToString(token[:]), safe))
	fullPath, err = UploadsFilePath(staticPath, relPath)
	return relPath, fullPath, err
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

// replacedDir keeps the files that upgrades replaced.
const replacedDir = "replaced"

// replacedPath returns where MoveToReplaced puts a file. Names have a random part, and id
// tells apart those of old rows.
func replacedPath(staticPath, relPath string, id int64) string {
	return filepath.Join(staticPath, replacedDir, fmt.Sprintf("%d-%s", id, path.Base(relPath)))
}

// MoveToReplaced takes the file of a song that got a better one out of uploads/, but keeps it.
func MoveToReplaced(staticPath, relPath string, id int64) error {
	fullPath, err := UploadsFilePath(staticPath, relPath)
	if err != nil {
		return err
	}
	target := replacedPath(staticPath, relPath, id)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return os.Rename(fullPath, target)
}

// FindReplaced returns the full path of a replaced file: where MoveToReplaced put it, or
// where the song had it if that was interrupted. It returns "" if the file is gone.
func FindReplaced(staticPath, relPath string, id int64) string {
	original, err := UploadsFilePath(staticPath, relPath)
	if err != nil {
		return ""
	}
	for _, candidate := range []string{replacedPath(staticPath, relPath, id), original} {
		if info, err := os.Lstat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	return ""
}
