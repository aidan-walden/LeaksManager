package db

import (
	"context"
	"database/sql"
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
