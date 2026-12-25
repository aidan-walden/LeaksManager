package library

import (
	"context"
	"database/sql"
	"encoding/json"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
)

// deletedInAppleMusic holds for a song whose track the user deleted there. A song's icloud_id
// is its track in the account that was last in use.
const deletedInAppleMusic = `COALESCE(songs.icloud_id, '') IN (SELECT track_id FROM icloud_tracks WHERE presence = 'gone')`

// Columns are qualified so they work in joins. Old rows can have NULL timestamps. The casts
// are there because SQLite lets an INTEGER column hold 3.5 or text, and one such value would
// otherwise fail the scan and stop the whole library from loading.
const (
	artistCols = `artists.id, artists.name, artists.image, CAST(artists.career_start_year AS INTEGER), CAST(artists.career_end_year AS INTEGER),
		CAST(COALESCE(artists.created_at, 0) AS INTEGER), CAST(COALESCE(artists.updated_at, 0) AS INTEGER)`
	albumCols = `albums.id, albums.name, albums.artwork_path, albums.genre, CAST(albums.year AS INTEGER), albums.is_single,
		CAST(COALESCE(albums.created_at, 0) AS INTEGER), CAST(COALESCE(albums.updated_at, 0) AS INTEGER)`
	songCols = `songs.id, songs.name, CAST(songs.album_id AS INTEGER), songs.artwork_path, songs.genre, CAST(songs.year AS INTEGER),
		CAST(songs.track_number AS INTEGER), CAST(songs.duration AS REAL), songs.filepath, songs.apple_music_id, songs.icloud_id,
		` + deletedInAppleMusic + `, songs.change_count, CAST(COALESCE(songs.created_at, 0) AS INTEGER), CAST(COALESCE(songs.updated_at, 0) AS INTEGER)`
	producerCols = `producers.id, producers.name,
		CAST(COALESCE(producers.created_at, 0) AS INTEGER), CAST(COALESCE(producers.updated_at, 0) AS INTEGER)`
)

// These return Scan destinations, in the order of the column lists above.

func artistDest(a *models.Artist) []any {
	return []any{&a.ID, &a.Name, &a.Image, &a.CareerStartYear, &a.CareerEndYear, &a.CreatedAt, &a.UpdatedAt}
}

func albumDest(a *models.Album) []any {
	return []any{&a.ID, &a.Name, &a.ArtworkPath, &a.Genre, &a.Year, &a.IsSingle, &a.CreatedAt, &a.UpdatedAt}
}

func songDest(s *models.Song) []any {
	return []any{&s.ID, &s.Name, &s.AlbumID, &s.ArtworkPath, &s.Genre, &s.Year,
		&s.TrackNumber, &s.Duration, &s.Filepath, &s.AppleMusicID, &s.ICloudID, &s.DeletedInAppleMusic, &s.ChangeCount, &s.CreatedAt, &s.UpdatedAt}
}

func producerDest(p *models.Producer) []any {
	return []any{&p.ID, &p.Name, &p.CreatedAt, &p.UpdatedAt}
}

func idDest(id *int64) []any { return []any{id} }

// queryAll reads every row before it returns, so the caller's next query never needs a
// second pooled connection. The result is never nil.
func queryAll[T any](ctx context.Context, q db.Querier, dest func(*T) []any, query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []T{}
	for rows.Next() {
		var v T
		if err := rows.Scan(dest(&v)...); err != nil {
			return nil, err
		}
		all = append(all, v)
	}
	return all, rows.Err()
}

// queryFirst returns nil and no error when nothing matches.
func queryFirst[T any](ctx context.Context, q db.Querier, dest func(*T) []any, query string, args ...any) (*T, error) {
	all, err := queryAll(ctx, q, dest, query, args...)
	if err != nil || len(all) == 0 {
		return nil, err
	}
	return &all[0], nil
}

// idList encodes IDs for `IN (SELECT value FROM json_each(?))`, which has no limit on the
// number of IDs.
func idList(ids []int64) (string, error) {
	b, err := json.Marshal(ids)
	return string(b), err // a string, because SQLite reads a BLOB as JSONB
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func insert(ctx context.Context, q db.Querier, query string, args ...any) (int64, error) {
	res, err := q.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// linkTable is an ordered many-to-many junction. Its names go into SQL text, so they must
// only come from the variables below.
type linkTable struct{ name, ownerCol, targetCol string }

var (
	songArtists   = linkTable{"song_artists", "song_id", "artist_id"}
	songProducers = linkTable{"song_producers", "song_id", "producer_id"}
	albumArtists  = linkTable{"album_artists", "album_id", "artist_id"}
)

func linkOrdered(ctx context.Context, tx *sql.Tx, t linkTable, ownerID int64, targetIDs []int64, ts int64) error {
	for i, targetID := range targetIDs {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO `+t.name+` (`+t.ownerCol+`, `+t.targetCol+`, "order", created_at) VALUES (?, ?, ?, ?)`,
			ownerID, targetID, i, ts)
		if err != nil {
			return err
		}
	}
	return nil
}

// replaceLinks always deletes and reinserts, even when nothing changed: the sync triggers
// fire on these writes and reset `synced`.
func replaceLinks(ctx context.Context, tx *sql.Tx, t linkTable, ownerID int64, targetIDs []int64, ts int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM `+t.name+` WHERE `+t.ownerCol+` = ?`, ownerID); err != nil {
		return err
	}
	return linkOrdered(ctx, tx, t, ownerID, targetIDs, ts)
}

type linked[T any] struct {
	ownerID int64
	target  T
}

// linkedByOwner loads the linked artists or producers of many owners in one query, in
// credit order. targetTable is the table that cols and dest describe.
func linkedByOwner[T any](ctx context.Context, q db.Querier, t linkTable, targetTable, cols string,
	dest func(*T) []any, ownerIDs []int64) (map[int64][]T, error) {
	ids, err := idList(ownerIDs)
	if err != nil {
		return nil, err
	}
	rows, err := queryAll(ctx, q,
		func(l *linked[T]) []any { return append([]any{&l.ownerID}, dest(&l.target)...) },
		`SELECT l.`+t.ownerCol+`, `+cols+`
		 FROM `+t.name+` l JOIN `+targetTable+` ON `+targetTable+`.id = l.`+t.targetCol+`
		 WHERE l.`+t.ownerCol+` IN (SELECT value FROM json_each(?))
		 ORDER BY l.`+t.ownerCol+`, l."order", l.`+t.targetCol, ids)
	if err != nil {
		return nil, err
	}
	byOwner := make(map[int64][]T, len(ownerIDs))
	for _, r := range rows {
		byOwner[r.ownerID] = append(byOwner[r.ownerID], r.target)
	}
	return byOwner, nil
}

func artistsByOwner(ctx context.Context, q db.Querier, t linkTable, ownerIDs []int64) (map[int64][]models.Artist, error) {
	return linkedByOwner(ctx, q, t, "artists", artistCols, artistDest, ownerIDs)
}
