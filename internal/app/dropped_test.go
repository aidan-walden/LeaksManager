package app

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestDroppedFilesAreServedOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "A$AP 50%?.mp3")
	if err := os.WriteFile(path, []byte("song"), 0o644); err != nil {
		t.Fatal(err)
	}
	var dropped droppedFiles
	files := dropped.add([]string{path})
	if len(files) != 1 || files[0].Name != "A$AP 50%?.mp3" {
		t.Fatalf("files = %+v", files)
	}

	res := do(&dropped, http.MethodGet, droppedFilesPrefix+files[0].ID, nil)
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || string(body) != "song" {
		t.Errorf("got %d %q", res.StatusCode, body)
	}
	if got := res.Header.Get("Content-Type"); got != "audio/mpeg" {
		t.Errorf("Content-Type = %q", got)
	}
	if res := do(&dropped, http.MethodGet, droppedFilesPrefix+files[0].ID, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("second read got %d, want 404", res.StatusCode)
	}
}

func TestDroppedFilesRefusals(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(secret, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	album := filepath.Join(dir, "album.mp3")
	if err := os.Mkdir(album, 0o755); err != nil {
		t.Fatal(err)
	}
	var dropped droppedFiles
	files := dropped.add([]string{secret, album, filepath.Join(dir, "gone.mp3")})

	for _, tc := range []struct {
		name, method, id string
		want             int
	}{
		{"wrong method", http.MethodPost, files[0].ID, http.StatusMethodNotAllowed},
		{"not media", http.MethodGet, files[0].ID, http.StatusUnsupportedMediaType},
		{"directory", http.MethodGet, files[1].ID, http.StatusNotFound},
		{"missing file", http.MethodGet, files[2].ID, http.StatusNotFound},
		{"unknown ID", http.MethodGet, "nope", http.StatusNotFound},
		{"path instead of ID", http.MethodGet, album, http.StatusNotFound},
	} {
		if res := do(&dropped, tc.method, droppedFilesPrefix+tc.id, nil); res.StatusCode != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, res.StatusCode, tc.want)
		}
	}
}
