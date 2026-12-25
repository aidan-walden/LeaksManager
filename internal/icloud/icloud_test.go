package icloud

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testdata = "../metadata/testdata/"

func TestNewUploadUsesTheFilesTags(t *testing.T) {
	for _, ext := range []string{".mp3", ".m4a", ".flac"} {
		path := testdata + "app-tagged" + ext
		req, err := NewUpload(path)
		if err != nil {
			t.Fatal(err)
		}
		audio, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(req.Audio, audio) {
			t.Errorf("%s: the audio was changed", ext)
		}
		if m := req.Metadata; m.Title == "" || m.Title == "app-tagged" || m.Artist == "" || m.DurationMS < 100 || m.Filename != "app-tagged"+ext {
			t.Errorf("%s: metadata = %+v", ext, m)
		}
		if len(req.Artwork) == 0 {
			t.Errorf("%s: no artwork", ext)
		}
	}
}

func TestNewUploadNamesUntaggedSongsAfterTheFile(t *testing.T) {
	clip, err := os.ReadFile(testdata + "clip.mp3")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "My Song.mp3")
	if err := os.WriteFile(path, clip, 0o600); err != nil {
		t.Fatal(err)
	}
	req, err := NewUpload(path)
	if err != nil || req.Metadata.Title != "My Song" {
		t.Errorf("title = %q, err = %v", req.Metadata.Title, err)
	}
}

func TestNewUploadRefusesOGG(t *testing.T) {
	if _, err := NewUpload(testdata + "clip.ogg"); err == nil || !strings.Contains(err.Error(), "OGG") {
		t.Errorf("err = %v", err)
	}
}
