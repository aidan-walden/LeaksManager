package app

import (
	"crypto/rand"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	droppedFilesPrefix = "/dropped-files/"
	filesDroppedEvent  = "files-dropped"
)

// droppedFiles lets the page read files the user dropped on it, for Linux only.
//
// WebKitGTK tells a page that files were dropped but not which ones
// (https://bugs.webkit.org/show_bug.cgi?id=323277). GTK tells Go, so Go hands the page an
// ID for each file and the page downloads it from droppedFilesPrefix + ID, once.
type droppedFiles struct {
	mu    sync.Mutex
	paths map[string]string
}

type droppedFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// filesDropped is the data of a filesDroppedEvent. Zone is the value of the drop zone's
// data-file-drop-target attribute.
type filesDropped struct {
	Zone  string        `json:"zone"`
	Files []droppedFile `json:"files"`
}

func (d *droppedFiles) add(paths []string) []droppedFile {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.paths == nil {
		d.paths = make(map[string]string)
	}
	files := make([]droppedFile, len(paths))
	for i, path := range paths {
		files[i] = droppedFile{ID: rand.Text(), Name: filepath.Base(path)}
		d.paths[files[i].ID] = path
	}
	return files
}

func (d *droppedFiles) take(id string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	path := d.paths[id]
	delete(d.paths, id)
	return path
}

func (d *droppedFiles) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	path := d.take(strings.TrimPrefix(r.URL.Path, droppedFilesPrefix))
	if path == "" {
		http.NotFound(w, r)
		return
	}
	// The paths reach Go by way of the page, so don't let it read just any file.
	contentType := mediaType(path)
	if contentType == "" {
		http.Error(w, "not an audio or image file", http.StatusUnsupportedMediaType)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		http.Error(w, "the file can't be opened", http.StatusNotFound)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.Error(w, "not a file", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", info.ModTime(), file)
}

func mediaType(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	if known := contentTypes[ext]; known != "" {
		return known
	}
	guess := mime.TypeByExtension(ext)
	if strings.HasPrefix(guess, "audio/") || strings.HasPrefix(guess, "image/") {
		return guess
	}
	return ""
}
