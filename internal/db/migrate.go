package db

import (
	"cmp"
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
)

//go:embed migrations/*.up.sql
var migrationFiles embed.FS

type migration struct {
	version int
	sql     string
}

func loadMigrations() ([]migration, error) {
	names, err := fs.Glob(migrationFiles, "migrations/*.up.sql")
	if err != nil {
		return nil, err
	}
	var out []migration
	for _, name := range names {
		prefix, _, _ := strings.Cut(strings.TrimPrefix(name, "migrations/"), "_")
		version, err := strconv.Atoi(prefix)
		if err != nil {
			return nil, fmt.Errorf("migration filename missing numeric prefix: %s", name)
		}
		body, err := migrationFiles.ReadFile(name)
		if err != nil {
			return nil, err
		}
		out = append(out, migration{version, string(body)})
	}
	slices.SortFunc(out, func(a, b migration) int { return cmp.Compare(a.version, b.version) })
	return out, nil
}

// migrate applies the migrations the database is missing. schema_migrations is shared with
// earlier releases (golang-migrate, then Electron): one row holding the latest version.
func migrate(ctx context.Context, conn *sql.DB) error {
	migrations, err := loadMigrations()
	if err != nil {
		return err
	}
	current, err := currentVersion(ctx, conn)
	if err != nil {
		return err
	}
	for _, m := range migrations {
		if m.version <= current {
			continue
		}
		err := InTx(ctx, conn, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, m.sql); err != nil {
				return err
			}
			return setVersion(ctx, tx, m.version)
		})
		if err != nil {
			return fmt.Errorf("migration %d: %w", m.version, err)
		}
	}
	return nil
}

func currentVersion(ctx context.Context, conn *sql.DB) (int, error) {
	tracked, err := exists(ctx, conn, `SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'`)
	if err != nil {
		return 0, err
	}
	if tracked {
		var version int
		var dirty bool
		err := conn.QueryRowContext(ctx, `SELECT version, dirty FROM schema_migrations LIMIT 1`).Scan(&version, &dirty)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		if dirty {
			return 0, fmt.Errorf("database is in a dirty migration state at version %d", version)
		}
		return version, nil
	}

	version, err := detectLegacyVersion(ctx, conn)
	if err != nil {
		return 0, err
	}
	return version, InTx(ctx, conn, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE schema_migrations (version BIGINT NOT NULL, dirty BOOLEAN NOT NULL)`); err != nil {
			return err
		}
		return setVersion(ctx, tx, version)
	})
}

// detectLegacyVersion infers how far an untracked database's schema got. Re-running a
// migration it already has would fail, because ALTER TABLE ADD COLUMN isn't repeatable. Migration 4 is
// repeatable, so it needs no detection.
func detectLegacyVersion(ctx context.Context, conn *sql.DB) (int, error) {
	features := []struct {
		version int
		query   string
	}{ // newest first
		{3, `SELECT 1 FROM pragma_table_info('albums') WHERE name = 'is_single'`},
		{2, `SELECT 1 FROM sqlite_master WHERE type = 'trigger' AND name = 'album_metadata_update_cascade'`},
		{1, `SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'songs'`},
	}
	for _, f := range features {
		found, err := exists(ctx, conn, f.query)
		if err != nil {
			return 0, err
		}
		if found {
			return f.version, nil
		}
	}
	return 0, nil
}

func exists(ctx context.Context, q Querier, query string) (bool, error) {
	var one int
	err := q.QueryRowContext(ctx, query).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func setVersion(ctx context.Context, q Querier, version int) error {
	if _, err := q.ExecContext(ctx, `DELETE FROM schema_migrations`); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `INSERT INTO schema_migrations (version, dirty) VALUES (?, 0)`, version)
	return err
}
