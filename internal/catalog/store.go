package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
)

// source is a row of catalog_sources.
type source struct {
	id            int64
	spreadsheetID string
	title         string
	mainArtist    string
}

func (c *Catalog) source(ctx context.Context, id int64) (source, error) {
	s := source{id: id}
	err := c.db.QueryRowContext(ctx, `SELECT spreadsheet_id, title, main_artist FROM catalog_sources WHERE id = ?`, id).
		Scan(&s.spreadsheetID, &s.title, &s.mainArtist)
	if errors.Is(err, sql.ErrNoRows) {
		return s, fmt.Errorf("sheet %d was removed", id)
	}
	return s, err
}

func (c *Catalog) sources(ctx context.Context) ([]source, error) {
	rows, err := c.db.QueryContext(ctx, `SELECT id, spreadsheet_id, title, main_artist FROM catalog_sources ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []source
	for rows.Next() {
		var s source
		if err := rows.Scan(&s.id, &s.spreadsheetID, &s.title, &s.mainArtist); err != nil {
			return nil, err
		}
		all = append(all, s)
	}
	return all, rows.Err()
}

func (c *Catalog) tabs(ctx context.Context, sourceID int64) ([]models.CatalogTab, error) {
	rows, err := c.db.QueryContext(ctx,
		`SELECT gid, name, has_songs, fetched_at FROM catalog_tabs WHERE source_id = ? ORDER BY position`, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tabs := []models.CatalogTab{}
	for rows.Next() {
		var t models.CatalogTab
		if err := rows.Scan(&t.GID, &t.Name, &t.HasSongs, &t.FetchedAt); err != nil {
			return nil, err
		}
		tabs = append(tabs, t)
	}
	return tabs, rows.Err()
}

func (c *Catalog) view(ctx context.Context, s source) (models.CatalogSource, error) {
	tabs, err := c.tabs(ctx, s.id)
	return models.CatalogSource{ID: s.id, Title: s.title, MainArtist: s.mainArtist,
		URL: sheetsRoot + s.spreadsheetID + "/edit", Tabs: tabs}, err
}

// saveWorkbook updates a sheet's title and its list of tabs. Tabs that still exist keep
// their songs.
func saveWorkbook(ctx context.Context, tx *sql.Tx, sourceID int64, book workbook) error {
	if book.title != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE catalog_sources SET title = ? WHERE id = ?`, book.title, sourceID); err != nil {
			return err
		}
	}
	gids := make([]string, len(book.tabs))
	for i, t := range book.tabs {
		gids[i] = t.gid
		_, err := tx.ExecContext(ctx,
			`INSERT INTO catalog_tabs (source_id, gid, name, position) VALUES (?, ?, ?, ?)
			 ON CONFLICT (source_id, gid) DO UPDATE SET name = excluded.name, position = excluded.position`,
			sourceID, t.gid, t.name, i)
		if err != nil {
			return err
		}
	}
	list, err := json.Marshal(gids)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`DELETE FROM catalog_tabs WHERE source_id = ? AND gid NOT IN (SELECT value FROM json_each(?))`, sourceID, string(list))
	return err
}

func saveTab(ctx context.Context, tx *sql.Tx, sourceID int64, gid string, t tab) error {
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE catalog_tabs SET has_songs = ?, fetched_at = ?, parser_version = ?, data = ? WHERE source_id = ? AND gid = ?`,
		t.HasSongs, time.Now().Unix(), parserVersion, string(data), sourceID, gid)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, &problemError{kind: models.CatalogMissing, message: "This tab is no longer in the sheet."})
	}
	return nil
}

// loadTab returns a stored tab, or nil if it was never fetched. Callers share the result
// and must not change it.
func (c *Catalog) loadTab(ctx context.Context, sourceID int64, gid string) (*tab, error) {
	var data sql.NullString
	err := c.db.QueryRowContext(ctx, `SELECT data FROM catalog_tabs WHERE source_id = ? AND gid = ?`, sourceID, gid).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !data.Valid {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return c.parsed.get(sourceID, gid, data.String)
}

func (c *Catalog) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	return db.InTx(ctx, c.db, fn)
}
