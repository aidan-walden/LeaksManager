package db

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

const (
	latest = 10
	// The last migration of the releases that didn't record a version.
	lastUnversioned = 4
)

func version(t *testing.T, conn *sql.DB) int {
	t.Helper()
	var v, rows int
	if err := conn.QueryRow(`SELECT MAX(version), COUNT(*) FROM schema_migrations`).Scan(&v, &rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("schema_migrations has %d rows, want 1", rows)
	}
	return v
}

func TestOpenMigratesAndReopens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a b#c?.db")
	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if v := version(t, conn); v != latest {
		t.Fatalf("version = %d", v)
	}
	if _, err := conn.Exec(`INSERT INTO artists (name) VALUES ('ÉLAN')`); err != nil {
		t.Fatal(err)
	}
	conn.Close()

	conn, err = Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM artists WHERE LOWER(name) = LOWER('élan')`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("Unicode LOWER lookup: n=%d err=%v", n, err)
	}
}

func TestForeignKeysOnEveryPooledConnection(t *testing.T) {
	conn, err := Open(context.Background(), filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for range 3 {
		c, err := conn.Conn(context.Background()) // held, so each one is new
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		var on int
		if err := c.QueryRowContext(context.Background(), `PRAGMA foreign_keys`).Scan(&on); err != nil || on != 1 {
			t.Fatalf("foreign_keys = %d, err %v", on, err)
		}
	}
}

func TestLegacyDatabases(t *testing.T) {
	all, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	for had := 1; had <= lastUnversioned; had++ {
		path := filepath.Join(t.TempDir(), "legacy.db")
		raw, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range all[:had] {
			if _, err := raw.Exec(m.sql); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := raw.Exec(`INSERT INTO songs (name, filepath) VALUES ('leak', 'uploads/songs/1.mp3')`); err != nil {
			t.Fatal(err)
		}
		raw.Close()

		conn, err := Open(context.Background(), path)
		if err != nil {
			t.Fatalf("legacy at %d: %v", had, err)
		}
		if v := version(t, conn); v != latest {
			t.Fatalf("legacy at %d: version %d", had, v)
		}
		var n int
		if err := conn.QueryRow(`SELECT COUNT(*) FROM songs`).Scan(&n); err != nil || n != 1 {
			t.Fatalf("legacy at %d: songs=%d err=%v", had, n, err)
		}
		conn.Close()
	}
}

func TestDirtyDatabaseIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dirty.db")
	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	conn.Exec(`UPDATE schema_migrations SET dirty = 1`)
	conn.Close()
	if _, err := Open(context.Background(), path); err == nil {
		t.Fatal("opened a dirty database")
	}
}

func TestUpgradesCanBeMigratedDownAndUp(t *testing.T) {
	conn, err := Open(context.Background(), filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	exec := func(query string) {
		t.Helper()
		if _, err := conn.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	read := func(query string) (s string) {
		t.Helper()
		if err := conn.QueryRow(query).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	exec(`INSERT INTO songs (id, name, filepath) VALUES (1, 'leak', 'uploads/songs/1.mp3')`)
	exec(`INSERT INTO icloud_tracks (account, track_id, cloud_id, tags, song_id) VALUES ('a', 'i.1', 1, '{}', 1)`)
	exec(`INSERT INTO icloud_uploads (account, song_id, duration_ms, seen, base, others) VALUES ('a', 1, 1, '{}', '{}', '[]')`)
	exec(`INSERT INTO catalog_downloads (song_id, spreadsheet_id, song_key, url) VALUES (1, 's', 'k', 'u')`)
	exec(`INSERT INTO icloud_new_versions (id, account, started_at, data) VALUES (1, 'a', 1, '{}')`)
	exec(`INSERT INTO icloud_replacements (old_track_id, song_id, had_file, state, version_id) VALUES ('i.1', 1, 'f', 'uploading', 1)`)
	const (
		schema = `SELECT group_concat(name || COALESCE(sql, ''), char(10)) FROM (SELECT * FROM sqlite_master ORDER BY name)`
		rows   = `SELECT (SELECT COUNT(*) FROM songs) || (SELECT COUNT(*) FROM icloud_tracks) || (SELECT COUNT(*) FROM icloud_uploads) || (SELECT COUNT(*) FROM catalog_downloads)`
	)
	before := read(schema)
	for _, direction := range []string{"down", "up", "down", "up"} {
		script, err := os.ReadFile("migrations/000010_upgrades." + direction + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		exec(string(script))
		if got := read(rows); got != "1111" {
			t.Errorf("rows after %s: %s", direction, got)
		}
		if got := read(`SELECT COUNT(*) FROM pragma_foreign_key_check`); got != "0" {
			t.Errorf("%s breaks %s references", direction, got)
		}
	}
	if after := read(schema); after != before {
		t.Errorf("the schema became\n%s\ninstead of\n%s", after, before)
	}
}

// Two development builds had an unfinished ninth migration.
func TestDevelopmentDatabases(t *testing.T) {
	open := func(t *testing.T, script string) (path string, err error) {
		t.Helper()
		path = filepath.Join(t.TempDir(), "x.db")
		conn, err := Open(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		down, err := os.ReadFile("migrations/000010_upgrades.down.sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(string(down) + script + `; UPDATE schema_migrations SET version = 9`); err != nil {
			t.Fatal(err)
		}
		conn.Close()
		conn, err = Open(context.Background(), path)
		if err == nil {
			t.Cleanup(func() { conn.Close() })
			if v := version(t, conn); v != latest {
				t.Errorf("version = %d", v)
			}
			for _, statement := range []string{
				`INSERT INTO songs (id, name, filepath) VALUES (1, 'leak', 'a.mp3')`,
				`INSERT INTO albums (id, name) VALUES (1, 'album')`,
				`INSERT INTO icloud_albums (album_id) VALUES (1)`,
				`INSERT INTO icloud_uploads (account, song_id, duration_ms, seen, base, others, file, started_at) VALUES ('a', 1, 1, '{}', '{}', '[]', 'f', 1)`,
			} {
				if _, err := conn.Exec(statement); err != nil {
					t.Error(err)
				}
			}
		}
		return path, err
	}
	if _, err := open(t, ``); err != nil {
		t.Errorf("a released one: %v", err)
	}
	if _, err := open(t, `DROP TABLE icloud_uploads; DROP TABLE icloud_albums`); err != nil {
		t.Errorf("one without the two tables: %v", err)
	}
	path, err := open(t, `DROP TABLE icloud_uploads; DROP TABLE icloud_albums; ALTER TABLE icloud_tracks DROP COLUMN base`)
	if err == nil {
		t.Fatal("one that lacks columns is opened")
	}
	// It stays as it was.
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if v := version(t, raw); v != 9 {
		t.Errorf("version = %d after a failure", v)
	}
	var tables int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'icloud_uploads'`).Scan(&tables); err != nil || tables != 0 {
		t.Errorf("%d tables, %v", tables, err)
	}
}
