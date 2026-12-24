package library

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
)

// Go's \s is ASCII only. Tags can hold other spaces, such as U+00A0, so match those too.
const space = `[\s\v\p{Z}\x{FEFF}]+`

var artistDelimiters = regexp.MustCompile(
	`(?i)[,&;]|` + space + `(?:feat\.?|ft\.?|featuring)` + space)

// parseArtists splits an artist tag into names, without duplicates and in order.
func parseArtists(s string) []string {
	names := []string{}
	for _, part := range artistDelimiters.Split(s, -1) {
		name := strings.TrimSpace(part)
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

func (l *Library) CreateArtist(ctx context.Context, in models.CreateArtistInput) (models.Artist, error) {
	return createArtist(ctx, l.db, in)
}

func createArtist(ctx context.Context, q db.Querier, in models.CreateArtistInput) (models.Artist, error) {
	ts := now()
	id, err := insert(ctx, q,
		`INSERT INTO artists (name, career_start_year, career_end_year, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		in.Name, in.CareerStartYear, in.CareerEndYear, ts, ts)
	if err != nil {
		return models.Artist{}, err
	}
	return models.Artist{
		ID:              id,
		Name:            in.Name,
		CareerStartYear: in.CareerStartYear,
		CareerEndYear:   in.CareerEndYear,
		CreatedAt:       ts,
		UpdatedAt:       ts,
	}, nil
}

func getArtists(ctx context.Context, q db.Querier) ([]models.Artist, error) {
	return queryAll(ctx, q, artistDest, `SELECT `+artistCols+` FROM artists ORDER BY id`)
}

// findArtistByName ignores case. It returns nil and no error when there is no such artist.
func findArtistByName(ctx context.Context, q db.Querier, name string) (*models.Artist, error) {
	return queryFirst(ctx, q, artistDest,
		`SELECT `+artistCols+` FROM artists WHERE LOWER(name) = LOWER(?) ORDER BY id LIMIT 1`, name)
}
