//! The library snapshot the UI loads (design decision 4). Port of
//! `electron/domain/initial-data.ts`.
//!
//! The `*_for` variant takes the platform explicitly so tests can exercise both
//! without touching globals; [`get_initial_data`] uses the build target.

use rusqlite::Connection;

use super::albums::get_album_summaries;
use super::artists::get_artists;
use super::models::InitialData;
use super::producers::get_producers_with_aliases;
use super::settings::{get_settings_for, is_mac};
use super::songs::{SONGS_PER_PAGE, get_songs_count, get_songs_readable};
use crate::error::Result;

/// The snapshot: the first page of songs, the song count, every album, artist and
/// producer, the settings, and whether there are unsynced changes.
pub fn get_initial_data(db: &Connection) -> Result<InitialData> {
    get_initial_data_for(db, is_mac())
}

/// [`get_initial_data`] on the given platform.
pub fn get_initial_data_for(db: &Connection, is_mac: bool) -> Result<InitialData> {
    let settings = get_settings_for(db, is_mac)?;
    let has_unsynced_changes = check_unsynced_changes(db, settings.import_to_apple_music)?;
    Ok(InitialData {
        songs: get_songs_readable(db, SONGS_PER_PAGE, 0)?,
        songs_count: get_songs_count(db)?,
        albums: get_album_summaries(db)?,
        artists: get_artists(db)?,
        producers: get_producers_with_aliases(db)?,
        settings,
        is_mac,
        songs_per_page: SONGS_PER_PAGE,
        has_unsynced_changes,
    })
}

/// True when Apple Music import is on and at least one song is dirty (synced = 0).
pub fn check_unsynced_changes(db: &Connection, import_to_apple_music: bool) -> Result<bool> {
    if !import_to_apple_music {
        return Ok(false);
    }
    let c: i64 = db.query_row(
        "SELECT COUNT(*) AS c FROM songs WHERE synced = 0",
        [],
        |r| r.get("c"),
    )?;
    Ok(c > 0)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::db;
    use crate::domain::albums::create_album;
    use crate::domain::artists::create_artist;
    use crate::domain::models::{
        AliasInput, CreateAlbumInput, CreateArtistInput, CreateProducerInput, CreateSongInput,
    };
    use crate::domain::producers::create_producer_with_aliases;
    use crate::domain::songs::create_song;

    fn setup() -> (Connection, i64) {
        let db = db::open_in_memory().unwrap();
        db::migrate(&db).unwrap();
        let artist_id = create_artist(
            &db,
            &CreateArtistInput {
                name: "Band".into(),
                ..Default::default()
            },
        )
        .unwrap()
        .id;
        (db, artist_id)
    }

    fn album(db: &Connection, name: &str, artist_id: i64) -> i64 {
        create_album(
            db,
            &CreateAlbumInput {
                name: name.into(),
                artist_ids: vec![artist_id],
                ..Default::default()
            },
        )
        .unwrap()
        .id
    }

    fn seed_song(db: &Connection, artist_id: i64, name: &str, album_id: Option<i64>) -> i64 {
        create_song(
            db,
            &CreateSongInput {
                name: name.into(),
                filepath: format!("uploads/songs/{name}.mp3"),
                artist_ids: vec![artist_id],
                album_id,
                ..Default::default()
            },
        )
        .unwrap()
        .id
    }

    // --- Ported from electron/domain/albums.test.ts ---

    #[test]
    fn initial_data_includes_every_album() {
        let (db, artist_id) = setup();
        for i in 0..26 {
            album(&db, &format!("Album {i}"), artist_id);
        }

        let albums = get_initial_data(&db).unwrap().albums;

        assert_eq!(albums.len(), 26);
        assert!(albums.iter().all(|a| a.artists.len() == 1));
    }

    #[test]
    fn counts_each_albums_songs() {
        let (db, artist_id) = setup();
        let with_song = album(&db, "With song", artist_id);
        album(&db, "Empty", artist_id);
        seed_song(&db, artist_id, "Track", Some(with_song));

        let mut counts: Vec<(String, i64)> = get_initial_data(&db)
            .unwrap()
            .albums
            .into_iter()
            .map(|a| (a.album.name, a.song_count))
            .collect();
        counts.sort();

        assert_eq!(
            counts,
            vec![("Empty".to_string(), 0), ("With song".to_string(), 1)]
        );
    }

    // --- Added: the snapshot and the unsynced check ---

    #[test]
    fn snapshot_holds_the_first_page_and_every_entity() {
        let (db, artist_id) = setup();
        let album_id = album(&db, "Album", artist_id);
        for i in 0..(SONGS_PER_PAGE + 1) {
            seed_song(&db, artist_id, &format!("Song {i:02}"), Some(album_id));
        }
        create_producer_with_aliases(
            &db,
            &CreateProducerInput {
                name: "Prod".into(),
                aliases: vec![AliasInput {
                    name: "prod".into(),
                    ..Default::default()
                }],
            },
        )
        .unwrap();

        let data = get_initial_data_for(&db, true).unwrap();

        assert_eq!(data.songs.len() as i64, SONGS_PER_PAGE);
        assert_eq!(data.songs_count, SONGS_PER_PAGE + 1);
        assert_eq!(
            data.songs,
            get_songs_readable(&db, SONGS_PER_PAGE, 0).unwrap()
        );
        assert_eq!(data.albums.len(), 1);
        assert_eq!(data.albums[0].song_count, SONGS_PER_PAGE + 1);
        assert_eq!(data.artists.len(), 1);
        assert_eq!(data.artists[0].name, "Band");
        assert_eq!(data.producers.len(), 1);
        assert_eq!(data.producers[0].producer.name, "Prod");
        assert_eq!(data.producers[0].aliases.len(), 1);
        assert_eq!(data.settings, get_settings_for(&db, true).unwrap());
        assert!(data.is_mac);
        assert_eq!(data.songs_per_page, 25);
        // New songs are dirty and import defaults on on macOS.
        assert!(data.settings.import_to_apple_music);
        assert!(data.has_unsynced_changes);
    }

    #[test]
    fn snapshot_off_macos_reports_no_unsynced_changes() {
        let (db, artist_id) = setup();
        seed_song(&db, artist_id, "Song", None);
        db.execute(
            "INSERT INTO settings (id, clear_track_number_on_upload, import_to_apple_music, automatically_make_singles, updated_at) VALUES (1, 0, 1, 0, 0)",
            [],
        )
        .unwrap();

        let data = get_initial_data_for(&db, false).unwrap();

        assert!(!data.is_mac);
        assert!(!data.settings.import_to_apple_music);
        assert!(!data.has_unsynced_changes);
    }

    #[test]
    fn empty_library_snapshot() {
        let db = db::open_in_memory().unwrap();
        db::migrate(&db).unwrap();
        let data = get_initial_data_for(&db, true).unwrap();
        assert!(data.songs.is_empty());
        assert_eq!(data.songs_count, 0);
        assert!(data.albums.is_empty());
        assert!(data.artists.is_empty());
        assert!(data.producers.is_empty());
        assert!(!data.has_unsynced_changes);
    }

    #[test]
    fn unsynced_check_needs_import_on_and_a_dirty_song() {
        let (db, artist_id) = setup();
        assert!(!check_unsynced_changes(&db, true).unwrap());

        let song_id = seed_song(&db, artist_id, "Song", None);
        assert!(check_unsynced_changes(&db, true).unwrap());
        assert!(!check_unsynced_changes(&db, false).unwrap());

        db.execute("UPDATE songs SET synced = 1 WHERE id = ?", [song_id])
            .unwrap();
        assert!(!check_unsynced_changes(&db, true).unwrap());
    }
}
