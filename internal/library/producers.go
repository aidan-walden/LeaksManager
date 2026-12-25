package library

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
)

func (l *Library) CreateProducerWithAliases(ctx context.Context, in models.CreateProducerInput) (models.Producer, error) {
	ts := now()
	producer := models.Producer{Name: in.Name, CreatedAt: ts, UpdatedAt: ts}
	err := db.InTx(ctx, l.db, func(tx *sql.Tx) (err error) {
		producer.ID, err = insert(ctx, tx,
			`INSERT INTO producers (name, created_at, updated_at) VALUES (?, ?, ?)`, in.Name, ts, ts)
		if err != nil {
			return err
		}
		return replaceAliases(ctx, tx, producer.ID, in.Aliases, ts)
	})
	if err != nil {
		return models.Producer{}, err
	}
	return producer, nil
}

func (l *Library) UpdateProducerWithAliases(ctx context.Context, in models.UpdateProducerInput) (models.Producer, error) {
	producer := models.Producer{ID: in.ID, Name: in.Name, UpdatedAt: now()}
	err := db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx,
			`UPDATE producers SET name = ?, updated_at = ? WHERE id = ? RETURNING COALESCE(created_at, 0)`,
			in.Name, producer.UpdatedAt, in.ID).Scan(&producer.CreatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("producer %d not found", in.ID)
		}
		if err != nil {
			return err
		}
		return replaceAliases(ctx, tx, in.ID, in.Aliases, producer.UpdatedAt)
	})
	if err != nil {
		return models.Producer{}, err
	}
	return producer, nil
}

// replaceAliases sets a producer's aliases. Foreign keys delete the old aliases' artist
// restrictions. The check against other producers ignores case, unlike the UNIQUE column.
func replaceAliases(ctx context.Context, tx *sql.Tx, producerID int64, aliases []models.AliasInput, ts int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM producer_aliases WHERE producer_id = ?`, producerID); err != nil {
		return err
	}
	for _, alias := range aliases {
		var taken bool
		err := tx.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM producer_aliases WHERE LOWER(alias) = LOWER(?) AND producer_id != ?)`,
			alias.Name, producerID).Scan(&taken)
		if err != nil {
			return err
		}
		if taken {
			return fmt.Errorf("alias %q already exists for another producer", alias.Name)
		}
		aliasID, err := insert(ctx, tx,
			`INSERT INTO producer_aliases (producer_id, alias, created_at) VALUES (?, ?, ?)`, producerID, alias.Name, ts)
		if err != nil {
			return err
		}
		for _, artistID := range alias.ArtistIDs {
			_, err := tx.ExecContext(ctx,
				`INSERT INTO producer_alias_artists (alias_id, artist_id, created_at) VALUES (?, ?, ?)`, aliasID, artistID, ts)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// DeleteProducer relies on foreign keys to delete the producer's aliases and song links.
func (l *Library) DeleteProducer(ctx context.Context, producerID int64) error {
	_, err := l.db.ExecContext(ctx, `DELETE FROM producers WHERE id = ?`, producerID)
	return err
}

func getProducersWithAliases(ctx context.Context, q db.Querier) ([]models.ProducerWithAliases, error) {
	producers, err := queryAll(ctx, q,
		func(p *models.ProducerWithAliases) []any { return producerDest(&p.Producer) },
		`SELECT `+producerCols+` FROM producers ORDER BY id`)
	if err != nil {
		return nil, err
	}
	aliases, err := queryAll(ctx, q,
		func(a *models.ProducerAlias) []any { return []any{&a.ID, &a.ProducerID, &a.Alias, &a.CreatedAt} },
		`SELECT id, producer_id, alias, COALESCE(created_at, 0) FROM producer_aliases ORDER BY id`)
	if err != nil {
		return nil, err
	}
	type restriction struct{ aliasID, artistID int64 }
	restrictions, err := queryAll(ctx, q,
		func(r *restriction) []any { return []any{&r.aliasID, &r.artistID} },
		`SELECT alias_id, artist_id FROM producer_alias_artists ORDER BY alias_id, artist_id`)
	if err != nil {
		return nil, err
	}

	artistIDs := map[int64][]int64{}
	for _, r := range restrictions {
		artistIDs[r.aliasID] = append(artistIDs[r.aliasID], r.artistID)
	}
	byProducer := map[int64][]models.ProducerAlias{}
	for _, a := range aliases {
		a.ArtistIDs = nonNil(artistIDs[a.ID])
		byProducer[a.ProducerID] = append(byProducer[a.ProducerID], a)
	}
	for i := range producers {
		producers[i].Aliases = nonNil(byProducer[producers[i].ID])
	}
	return producers, nil
}

// findOrCreateProducers returns the producers with exactly these names, ignoring case, in
// order. It doesn't look at aliases.
func (l *Library) findOrCreateProducers(ctx context.Context, names []string) ([]int64, error) {
	var ids []int64
	err := db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		ts := now()
		for _, name := range names {
			producer, err := queryFirst(ctx, tx, producerDest,
				`SELECT `+producerCols+` FROM producers WHERE LOWER(name) = LOWER(?) ORDER BY id LIMIT 1`, name)
			if err != nil {
				return err
			}
			var id int64
			if producer != nil {
				id = producer.ID
			} else if id, err = insert(ctx, tx,
				`INSERT INTO producers (name, created_at, updated_at) VALUES (?, ?, ?)`, name, ts, ts); err != nil {
				return err
			}
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		return nil
	})
	return ids, err
}

// pattern is a lowercase producer name or alias to look for in a filename. With artistIDs,
// it only applies to songs by one of those artists.
type pattern struct {
	term       string
	producerID int64
	artistIDs  []int64
}

func (l *Library) matchProducersFromFilename(ctx context.Context, filename string, songArtistIDs []int64) ([]int64, error) {
	producers, err := getProducersWithAliases(ctx, l.db)
	if err != nil {
		return nil, err
	}
	var patterns []pattern
	for _, p := range producers {
		patterns = append(patterns, pattern{term: strings.ToLower(p.Name), producerID: p.ID})
		for _, a := range p.Aliases {
			patterns = append(patterns, pattern{strings.ToLower(a.Alias), p.ID, a.ArtistIDs})
		}
	}
	return matchPatterns(filename, patterns, songArtistIDs), nil
}

var fileExtension = regexp.MustCompile(`\.[^/.]+$`)

// matchPatterns returns the IDs of the producers named in a filename. Longer terms claim
// their text first, and whole words claim theirs before any substring does, so "Metro" can't
// match inside "Metro Boomin". Equal lengths keep the order of patterns.
func matchPatterns(filename string, patterns []pattern, songArtistIDs []int64) []int64 {
	name := fileExtension.ReplaceAllString(strings.ToLower(filename), "")

	var eligible []pattern
	for _, p := range patterns {
		allowed := len(p.artistIDs) == 0 ||
			slices.ContainsFunc(p.artistIDs, func(id int64) bool { return slices.Contains(songArtistIDs, id) })
		if p.term != "" && allowed {
			eligible = append(eligible, p)
		}
	}
	slices.SortStableFunc(eligible, func(a, b pattern) int { return cmp.Compare(termLen(b.term), termLen(a.term)) })

	type span struct{ start, end int }
	var claimed []span
	matched := []int64{}
	claim := func(producerID int64, start, end int) {
		if slices.ContainsFunc(claimed, func(s span) bool { return start < s.end && end > s.start }) {
			return
		}
		claimed = append(claimed, span{start, end})
		matched = append(matched, producerID)
	}

	for _, p := range eligible {
		word := regexp.MustCompile(`\b` + regexp.QuoteMeta(p.term) + `\b`)
		for _, m := range word.FindAllStringIndex(name, -1) {
			claim(p.producerID, m[0], m[1])
		}
	}
	for _, p := range eligible {
		if i := strings.Index(name, p.term); i >= 0 {
			claim(p.producerID, i, i+len(p.term))
		}
	}

	slices.Sort(matched)
	return slices.Compact(matched)
}

// termLen counts UTF-16 units, as the Electron app did, so byte-heavy scripts don't
// outrank longer Latin terms.
func termLen(s string) int { return len(utf16.Encode([]rune(s))) }
