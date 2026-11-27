//! The singleton settings row. Port of `electron/domain/settings.ts`.
//!
//! `import_to_apple_music` is forced false off macOS. Booleans are stored as 0/1.
//! The `*_for` variants take the platform explicitly so tests can exercise
//! both without touching globals; the plain functions use the build target.

use rusqlite::{Connection, OptionalExtension, params};

use super::models::{Settings, UpdateSettingsInput};
use super::rows::now;
use crate::error::Result;

pub const fn is_mac() -> bool {
    cfg!(target_os = "macos")
}

pub fn get_settings(db: &Connection) -> Result<Settings> {
    get_settings_for(db, is_mac())
}

pub fn update_settings(db: &Connection, input: &UpdateSettingsInput) -> Result<Settings> {
    update_settings_for(db, input, is_mac())
}

pub fn get_settings_for(db: &Connection, is_mac: bool) -> Result<Settings> {
    let row = db
        .query_row(
            "SELECT id, clear_track_number_on_upload, import_to_apple_music, automatically_make_singles, updated_at FROM settings WHERE id = 1",
            [],
            |r| {
                Ok((
                    r.get::<_, Option<i64>>("clear_track_number_on_upload")?,
                    r.get::<_, Option<i64>>("import_to_apple_music")?,
                    r.get::<_, Option<i64>>("automatically_make_singles")?,
                    r.get::<_, Option<i64>>("updated_at")?,
                ))
            },
        )
        .optional()?;

    let Some((clear_track_number, import_to_apple_music, make_singles, updated_at)) = row else {
        let ts = now();
        let import_to_apple_music = is_mac;
        db.execute(
            "INSERT INTO settings (id, clear_track_number_on_upload, import_to_apple_music, automatically_make_singles, updated_at) VALUES (1, 0, ?, 0, ?)",
            params![i64::from(import_to_apple_music), ts],
        )?;
        return Ok(Settings {
            id: 1,
            clear_track_number_on_upload: false,
            import_to_apple_music,
            automatically_make_singles: false,
            updated_at: ts,
        });
    };

    let truthy = |v: Option<i64>| v.is_some_and(|v| v != 0);
    Ok(Settings {
        id: 1,
        clear_track_number_on_upload: truthy(clear_track_number),
        import_to_apple_music: is_mac && truthy(import_to_apple_music),
        automatically_make_singles: truthy(make_singles),
        updated_at: updated_at.unwrap_or(0),
    })
}

pub fn update_settings_for(
    db: &Connection,
    input: &UpdateSettingsInput,
    is_mac: bool,
) -> Result<Settings> {
    let flag = |value: Option<bool>| value.map(i64::from);
    // Ensure the singleton row exists, or the UPDATE silently does nothing on a fresh DB.
    get_settings_for(db, is_mac)?;
    db.execute(
        "UPDATE settings SET
			clear_track_number_on_upload = COALESCE(?, clear_track_number_on_upload),
			import_to_apple_music = COALESCE(?, import_to_apple_music),
			automatically_make_singles = COALESCE(?, automatically_make_singles),
			updated_at = ?
		 WHERE id = 1",
        params![
            flag(input.clear_track_number_on_upload),
            // JS `input.importToAppleMusic && isMac()`: undefined stays NULL,
            // true off macOS stores 0.
            flag(input.import_to_apple_music.map(|v| v && is_mac)),
            flag(input.automatically_make_singles),
            now(),
        ],
    )?;
    get_settings_for(db, is_mac)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::db;

    fn fresh_db() -> Connection {
        let c = db::open_in_memory().unwrap();
        db::migrate(&c).unwrap();
        c
    }

    #[test]
    fn update_settings_changes_only_the_fields_it_receives_including_on_a_fresh_database() {
        let c = fresh_db();

        update_settings(
            &c,
            &UpdateSettingsInput {
                clear_track_number_on_upload: Some(true),
                automatically_make_singles: Some(true),
                ..Default::default()
            },
        )
        .unwrap();
        update_settings(
            &c,
            &UpdateSettingsInput {
                automatically_make_singles: Some(false),
                ..Default::default()
            },
        )
        .unwrap();

        let settings = get_settings(&c).unwrap();
        assert!(settings.clear_track_number_on_upload);
        assert!(!settings.automatically_make_singles);
    }

    #[test]
    fn apple_music_import_defaults_on_and_is_settable_on_mac() {
        let c = fresh_db();
        let s = get_settings_for(&c, true).unwrap();
        assert!(s.import_to_apple_music);
        let s = update_settings_for(
            &c,
            &UpdateSettingsInput {
                import_to_apple_music: Some(false),
                ..Default::default()
            },
            true,
        )
        .unwrap();
        assert!(!s.import_to_apple_music);
    }

    #[test]
    fn apple_music_import_is_forced_off_away_from_mac() {
        let c = fresh_db();
        let s = get_settings_for(&c, false).unwrap();
        assert!(!s.import_to_apple_music);
        let s = update_settings_for(
            &c,
            &UpdateSettingsInput {
                import_to_apple_music: Some(true),
                ..Default::default()
            },
            false,
        )
        .unwrap();
        assert!(!s.import_to_apple_music);
        let stored: i64 = c
            .query_row("SELECT import_to_apple_music FROM settings", [], |r| {
                r.get(0)
            })
            .unwrap();
        assert_eq!(stored, 0);

        // A row stored as 1 (e.g. a DB moved from a Mac) still reads as off.
        c.execute("UPDATE settings SET import_to_apple_music = 1", [])
            .unwrap();
        assert!(!get_settings_for(&c, false).unwrap().import_to_apple_music);
        assert!(get_settings_for(&c, true).unwrap().import_to_apple_music);
    }
}
