package app

import (
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
)

const (
	stagedUploadsPrefix = "/staged-uploads/"
	maxChunkBytes       = 1 << 20
)

// stagedUploads receives file content from the renderer ahead of the call that imports it.
//
// A song can't travel inside a method call: Wails rejects calls over 64 MiB, and base64
// grows a file by a third. Each file arrives instead as a series of POSTs to
// stagedUploadsPrefix + its upload ID. It takes several because WebView2 drops request
// bodies over about 2 MB. A DELETE drops an upload that will not be imported.
type stagedUploads struct {
	mu    sync.Mutex
	files map[string]*stagedFile
}

// stagedFile encodes as it goes, because base64 is what the library takes.
type stagedFile struct {
	data    strings.Builder
	encoder io.WriteCloser
}

func (s *stagedUploads) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, stagedUploadsPrefix)
	if id == "" {
		http.Error(w, "missing upload ID", http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodPost:
		chunk, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxChunkBytes))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.add(id, chunk)
	case http.MethodDelete:
		s.discard(id)
	default:
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *stagedUploads) add(id string, chunk []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	file := s.files[id]
	if file == nil {
		file = &stagedFile{}
		file.encoder = base64.NewEncoder(base64.StdEncoding, &file.data)
		if s.files == nil {
			s.files = make(map[string]*stagedFile)
		}
		s.files[id] = file
	}
	file.encoder.Write(chunk) // a strings.Builder never fails
}

// take returns an upload's content as base64 and forgets it.
func (s *stagedUploads) take(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	file := s.files[id]
	if file == nil {
		return "", errors.New("file content was not received")
	}
	delete(s.files, id)
	file.encoder.Close()
	return file.data.String(), nil
}

// discard forgets an upload, if it is still held.
func (s *stagedUploads) discard(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.files, id)
}
