package library

import (
	"context"
	"database/sql"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
)

func (l *Library) GetSettings(ctx context.Context) (models.Settings, error) {
	return l.getSettings(ctx, l.db)
}

func (l *Library) getSettings(ctx context.Context, q db.Querier) (models.Settings, error) {
	settings, err := readSettings(ctx, q)
	if err != nil {
		return models.Settings{}, err
	}
	if settings == nil {
		// Another call can create the row first, so ignore the conflict and read whichever won.
		_, err := q.ExecContext(ctx,
			`INSERT INTO settings (id, import_to_apple_music, updated_at) VALUES (1, ?, ?) ON CONFLICT (id) DO NOTHING`,
			l.isMac, now())
		if err != nil {
			return models.Settings{}, err
		}
		if settings, err = readSettings(ctx, q); err != nil {
			return models.Settings{}, err
		}
		if settings == nil {
			return models.Settings{}, sql.ErrNoRows
		}
	}
	settings.ImportToAppleMusic = settings.ImportToAppleMusic && l.isMac
	return *settings, nil
}

func readSettings(ctx context.Context, q db.Querier) (*models.Settings, error) {
	return queryFirst(ctx, q,
		func(s *models.Settings) []any {
			return []any{&s.ID, &s.ClearTrackNumberOnUpload, &s.ImportToAppleMusic, &s.AutomaticallyMakeSingles, &s.UpdatedAt}
		},
		`SELECT id, clear_track_number_on_upload, import_to_apple_music, automatically_make_singles, COALESCE(updated_at, 0)
		 FROM settings WHERE id = 1`)
}

// UpdateSettings changes only the fields that are set.
func (l *Library) UpdateSettings(ctx context.Context, in models.UpdateSettingsInput) (models.Settings, error) {
	importToAppleMusic := in.ImportToAppleMusic
	if importToAppleMusic != nil && !l.isMac {
		importToAppleMusic = new(bool)
	}
	var settings models.Settings
	err := db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		// Creates the row on a new database. Without it the UPDATE would match nothing.
		if _, err := l.getSettings(ctx, tx); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`UPDATE settings SET
				clear_track_number_on_upload = COALESCE(?, clear_track_number_on_upload),
				import_to_apple_music = COALESCE(?, import_to_apple_music),
				automatically_make_singles = COALESCE(?, automatically_make_singles),
				updated_at = ?
			 WHERE id = 1`,
			in.ClearTrackNumberOnUpload, importToAppleMusic, in.AutomaticallyMakeSingles, now())
		if err != nil {
			return err
		}
		settings, err = l.getSettings(ctx, tx)
		return err
	})
	if err != nil {
		return models.Settings{}, err
	}
	return settings, nil
}
