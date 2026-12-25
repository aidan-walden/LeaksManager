package library

import (
	"context"
	"database/sql"
	"errors"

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
		method := models.UnofficialSDK
		if l.isMac {
			method = models.AppleScript
		}
		_, err := q.ExecContext(ctx,
			`INSERT INTO settings (id, import_to_apple_music, apple_music_method, updated_at)
			 VALUES (1, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
			l.isMac, method, now())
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
	if settings.AppleMusicMethod == models.AppleScript && !l.isMac {
		// A database from a Mac, or from before there was a choice. Don't start uploading to
		// iCloud because of it: the user must turn that on.
		settings.AppleMusicMethod = models.UnofficialSDK
		settings.ImportToAppleMusic = false
	}
	return *settings, nil
}

func readSettings(ctx context.Context, q db.Querier) (*models.Settings, error) {
	return queryFirst(ctx, q,
		func(s *models.Settings) []any {
			return []any{&s.ID, &s.ClearTrackNumberOnUpload, &s.ImportToAppleMusic, &s.AppleMusicMethod, &s.AutomaticallyMakeSingles, &s.UpdatedAt}
		},
		`SELECT id, clear_track_number_on_upload, import_to_apple_music, apple_music_method, automatically_make_singles, COALESCE(updated_at, 0)
		 FROM settings WHERE id = 1`)
}

// UpdateSettings changes only the fields that are set.
func (l *Library) UpdateSettings(ctx context.Context, in models.UpdateSettingsInput) (models.Settings, error) {
	if in.AppleMusicMethod != nil && *in.AppleMusicMethod == models.AppleScript && !l.isMac {
		return models.Settings{}, errors.New("AppleScript is only available on macOS")
	}
	var settings models.Settings
	err := db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		// Creates the row on a new database.
		current, err := l.getSettings(ctx, tx)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE settings SET
				clear_track_number_on_upload = ?,
				import_to_apple_music = ?,
				apple_music_method = ?,
				automatically_make_singles = ?,
				updated_at = ?
			 WHERE id = 1`,
			orCurrent(in.ClearTrackNumberOnUpload, current.ClearTrackNumberOnUpload),
			orCurrent(in.ImportToAppleMusic, current.ImportToAppleMusic),
			orCurrent(in.AppleMusicMethod, current.AppleMusicMethod),
			orCurrent(in.AutomaticallyMakeSingles, current.AutomaticallyMakeSingles),
			now())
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

func orCurrent[T any](input *T, current T) T {
	if input != nil {
		return *input
	}
	return current
}
