package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUploadsFilePathConfinesPaths(t *testing.T) {
	root := t.TempDir()
	for _, ok := range []string{"uploads/songs/a.mp3", "/uploads/songs/a.mp3", `uploads\songs\a.mp3`, "uploads/x/../songs/a.mp3"} {
		got, err := UploadsFilePath(root, ok)
		if err != nil || got != filepath.Join(root, "uploads", "songs", "a.mp3") {
			t.Errorf("%q = %q, %v", ok, got, err)
		}
	}
	for _, bad := range []string{"", " ", ".", "/", "..", "../x", "uploads/../local.db", "uploads/../../x", "local.db", "uploadsx/a", `uploads\..\..\x`} {
		if got, err := UploadsFilePath(root, bad); err == nil {
			t.Errorf("%q was allowed: %q", bad, got)
		}
	}
}

func TestSaveAndCleanup(t *testing.T) {
	p := Paths{DBPath: filepath.Join(t.TempDir(), "d", "local.db")}
	p.StaticPath = filepath.Dir(p.DBPath)
	if err := p.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	a, err := SaveBase64(p.StaticPath, Songs, "a.mp3", "aGk=")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := SaveBase64(p.StaticPath, Songs, "a.mp3", "aGk=")
	if a == b || !strings.HasPrefix(a, "uploads/songs/") || !strings.HasSuffix(a, "-a.mp3") {
		t.Fatalf("paths %q %q", a, b)
	}
	for _, name := range []string{"", "..", "a/b.mp3", `a\b.mp3`, "a\x00.mp3"} {
		if _, err := SaveBase64(p.StaticPath, Songs, name, "aGk="); err == nil {
			t.Errorf("saved %q", name)
		}
	}
	os.WriteFile(p.DBPath, nil, 0o644)
	if n := CleanupFiles(p.StaticPath, []string{a, "uploads/songs/missing", "local.db", "uploads/../local.db", "uploads/artwork"}); n != 1 {
		t.Fatalf("deleted %d", n)
	}
	if _, err := os.Stat(p.DBPath); err != nil {
		t.Fatal("cleanup escaped uploads/")
	}
}

func TestResolvePaths(t *testing.T) {
	t.Setenv(DataDirEnv, "")
	dev, err := ResolvePaths(false)
	if err != nil || filepath.Base(dev.StaticPath) != "svelte" {
		t.Fatalf("dev = %+v, %v", dev, err)
	}
	packaged, err := ResolvePaths(true)
	if err != nil || filepath.Base(packaged.StaticPath) != "leaks-manager" {
		t.Fatalf("packaged = %+v, %v", packaged, err)
	}
	t.Setenv(DataDirEnv, "/tmp/lm")
	env, _ := ResolvePaths(true)
	if env.DBPath != filepath.FromSlash("/tmp/lm/local.db") {
		t.Fatalf("env = %+v", env)
	}
}

func TestMoveToRemoved(t *testing.T) {
	dir := t.TempDir()
	if err := (Paths{StaticPath: dir}).EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"first", "second"} { // the same name twice
		relPath := "uploads/songs/a.mp3"
		if err := os.WriteFile(filepath.Join(dir, relPath), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := MoveToRemoved(dir, relPath); err != nil {
			t.Fatal(err)
		}
	}
	kept, err := os.ReadDir(filepath.Join(dir, removedDir))
	if err != nil || len(kept) != 2 {
		t.Errorf("kept %v, %v", kept, err)
	}
	if err := MoveToRemoved(dir, "../local.db"); err == nil {
		t.Error("moved a file from outside uploads")
	}
}
