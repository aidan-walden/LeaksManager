//! Songs: create, read, update and delete. Port of the CRUD and read parts of
//! `electron/domain/songs.ts`. Tag writing (`buildSongTags`, `writeSong*`) is
//! ported in `tags.rs`.

use std::path::Path;

use rusqlite::{Connection, OptionalExtension, params};

use super::albums::{delete_album, get_album_by_id, resolve_or_create_album};
use super::links::{OrderedLinkTable, link_ordered, replace_ordered_links};
use super::models::{
    AlbumResolutionOpts, Artist, CreateSongInput, Producer, Song, SongReadable, UpdateSongInput,
};
use super::rows::{
    ARTIST_COLS, SONG_COLS, now, qualify, row_to_artist, row_to_producer, row_to_song,
};
use super::settings::get_settings;
use crate::error::{Error, Result};
use crate::files::cleanup_files;

/// Songs per page in the song list (`SONGS_PER_PAGE` in `initial-data.ts`).
pub const SONGS_PER_PAGE: i64 = 25;

pub fn create_song(db: &Connection, input: &CreateSongInput) -> Result<Song> {
    let ts = now();
    let tx = db.unchecked_transaction()?;
    tx.execute(
        "INSERT INTO songs (name, filepath, album_id, artwork_path, genre, year, track_number, duration, created_at, updated_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
        params![
            input.name,
            input.filepath,
            input.album_id,
            input.artwork_path,
            input.genre,
            input.year,
            input.track_number,
            input.duration,
            ts,
            ts
        ],
    )?;
    let song_id = tx.last_insert_rowid();

    link_ordered(
        &tx,
        OrderedLinkTable::SongArtists,
        song_id,
        &input.artist_ids,
        ts,
    )?;
    link_ordered(
        &tx,
        OrderedLinkTable::SongProducers,
        song_id,
        &input.producer_ids,
        ts,
    )?;
    tx.commit()?;

    Ok(Song {
        id: song_id,
        name: input.name.clone(),
        album_id: input.album_id,
        artwork_path: input.artwork_path.clone(),
        genre: input.genre.clone(),
        year: input.year,
        track_number: input.track_number,
        duration: input.duration,
        filepath: input.filepath.clone(),
        apple_music_id: None,
        created_at: ts,
        updated_at: ts,
    })
}

pub fn get_song_by_id(db: &Connection, song_id: i64) -> Result<Option<Song>> {
    Ok(db
        .query_row(
            &format!("SELECT {SONG_COLS} FROM songs WHERE id = ?"),
            [song_id],
            row_to_song,
        )
        .optional()?)
}

pub fn get_song_readable(db: &Connection, song_id: i64) -> Result<Option<SongReadable>> {
    match get_song_by_id(db, song_id)? {
        Some(song) => Ok(Some(build_song_readable(db, song)?)),
        None => Ok(None),
    }
}

/// A FULL-STATE replace, not a partial patch: `album_id` and `track_number` are
/// written from the input every time, so an omitted field means "clear it"
/// (NULL), not "leave unchanged". The edit UI relies on this to clear a track
/// number or unassign an album, so callers must send the song's complete
/// intended state. Only `name` falls back to the current value.
///
/// An `album_name` resolves or creates the album (see
/// [`resolve_or_create_album`]) and overrides `album_id`. Artists and producers
/// are always replaced.
///
/// As in TS (`UpdateSong` IPC), this writes no tags; the caller writes them
/// afterwards with [`super::tags::write_song_metadata`] and reports a failure
/// without undoing the save.
pub fn update_song(db: &Connection, input: &UpdateSongInput) -> Result<Option<SongReadable>> {
    let ts = now();

    let mut album_id = input.album_id;
    if let Some(album_name) = &input.album_name {
        let album = resolve_or_create_album(
            db,
            album_name,
            &input.artist_ids,
            AlbumResolutionOpts {
                is_single: input.is_single,
                inherit_artwork_from_song_id: Some(input.id),
            },
        )?;
        album_id = album.map(|a| a.id);
    }

    let tx = db.unchecked_transaction()?;
    tx.execute(
        "UPDATE songs SET name = COALESCE(?, name), album_id = ?, track_number = ?, updated_at = ? WHERE id = ?",
        params![input.name, album_id, input.track_number, ts, input.id],
    )?;
    replace_ordered_links(
        &tx,
        OrderedLinkTable::SongArtists,
        input.id,
        &input.artist_ids,
        ts,
    )?;
    replace_ordered_links(
        &tx,
        OrderedLinkTable::SongProducers,
        input.id,
        &input.producer_ids,
        ts,
    )?;
    tx.commit()?;

    get_song_readable(db, input.id)
}

/// Deletes the song (its credits cascade) and then, best-effort, its audio
/// file. A file that cannot be removed does not fail the delete.
pub fn delete_song(db: &Connection, static_path: &Path, song_id: i64) -> Result<()> {
    let tx = db.unchecked_transaction()?;
    let song_filepath: String = tx
        .query_row("SELECT filepath FROM songs WHERE id = ?", [song_id], |r| {
            r.get(0)
        })
        .optional()?
        .ok_or_else(|| Error::msg(format!("song {song_id} not found")))?;
    tx.execute("DELETE FROM songs WHERE id = ?", [song_id])?;
    tx.commit()?;

    if !song_filepath.is_empty() {
        cleanup_files(static_path, &[song_filepath]);
    }
    Ok(())
}

/// One page of songs, newest first.
pub fn get_songs_readable(db: &Connection, limit: i64, offset: i64) -> Result<Vec<SongReadable>> {
    let mut stmt = db.prepare(&format!(
        "SELECT {SONG_COLS} FROM songs ORDER BY created_at DESC LIMIT ? OFFSET ?"
    ))?;
    let songs = stmt
        .query_map([limit, offset], row_to_song)?
        .collect::<rusqlite::Result<Vec<_>>>()?;
    songs
        .into_iter()
        .map(|song| build_song_readable(db, song))
        .collect()
}

pub fn get_songs_count(db: &Connection) -> Result<i64> {
    Ok(db.query_row("SELECT COUNT(*) AS c FROM songs", [], |r| r.get(0))?)
}

pub fn build_song_readable(db: &Connection, song: Song) -> Result<SongReadable> {
    let artists = get_artists_for_song(db, song.id)?;
    let producers = get_producers_for_song(db, song.id)?;
    let album = match song.album_id {
        Some(album_id) => get_album_by_id(db, album_id)?,
        None => None,
    };
    Ok(SongReadable {
        artist: artists
            .iter()
            .map(|a| a.name.as_str())
            .collect::<Vec<_>>()
            .join(", "),
        song,
        artists,
        producers,
        album,
    })
}

/// The song's artists in credit order.
pub fn get_artists_for_song(db: &Connection, song_id: i64) -> Result<Vec<Artist>> {
    let mut stmt = db.prepare(&format!(
        "SELECT {}
			 FROM artists ar
			 JOIN song_artists sa ON ar.id = sa.artist_id
			 WHERE sa.song_id = ?
			 ORDER BY sa.\"order\"",
        qualify(ARTIST_COLS, "ar")
    ))?;
    let artists = stmt
        .query_map([song_id], row_to_artist)?
        .collect::<rusqlite::Result<Vec<_>>>()?;
    Ok(artists)
}

/// The song's producers in credit order.
pub fn get_producers_for_song(db: &Connection, song_id: i64) -> Result<Vec<Producer>> {
    let mut stmt = db.prepare(
        "SELECT p.id, p.name, p.created_at, p.updated_at
			 FROM producers p
			 JOIN song_producers sp ON p.id = sp.producer_id
			 WHERE sp.song_id = ?
			 ORDER BY sp.\"order\"",
    )?;
    let producers = stmt
        .query_map([song_id], row_to_producer)?
        .collect::<rusqlite::Result<Vec<_>>>()?;
    Ok(producers)
}

/// The album name that a song's tags and its Apple Music track carry. A song
/// with no album becomes its own single when that setting is on.
pub fn effective_album_name(db: &Connection, song: &SongReadable) -> Result<String> {
    if let Some(album) = song.album.as_ref().filter(|a| !a.name.is_empty()) {
        return Ok(album.name.clone());
    }
    Ok(if get_settings(db)?.automatically_make_singles {
        format!("{} - Single", song.song.name)
    } else {
        String::new()
    })
}

/// Ids of the songs on an album: the set `writeAlbumMetadata`
/// ([`super::tags::write_album_metadata`]) rewrites.
pub fn album_song_ids(db: &Connection, album_id: i64) -> Result<Vec<i64>> {
    let mut stmt = db.prepare("SELECT id FROM songs WHERE album_id = ?")?;
    let ids = stmt
        .query_map([album_id], |r| r.get::<_, i64>(0))?
        .collect::<rusqlite::Result<Vec<_>>>()?;
    Ok(ids)
}

/// Database part of `deleteAlbumAndClearTags`: deletes the album and returns
/// the ids of its former songs, whose files must then stop carrying its tags.
/// The whole workflow, including that tag rewrite, is
/// [`super::tags::delete_album_and_clear_tags`].
pub fn delete_album_and_clear_tags(db: &Connection, album_id: i64) -> Result<Vec<i64>> {
    let song_ids = album_song_ids(db, album_id)?;
    delete_album(db, album_id)?;
    Ok(song_ids)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::db;
    use crate::domain::albums::create_album;
    use crate::domain::artists::create_artist;
    use crate::domain::models::{CreateAlbumInput, CreateArtistInput, UpdateSettingsInput};
    use crate::domain::settings::update_settings;
    use crate::paths::ensure_data_dirs;

    fn setup() -> Connection {
        let conn = db::open_in_memory().unwrap();
        db::migrate(&conn).unwrap();
        conn
    }

    fn artist(db: &Connection, name: &str) -> i64 {
        create_artist(
            db,
            &CreateArtistInput {
                name: name.into(),
                ..Default::default()
            },
        )
        .unwrap()
        .id
    }

    // producers.rs is ported separately; insert the row directly.
    fn producer(db: &Connection, name: &str) -> i64 {
        db.execute(
            "INSERT INTO producers (name, created_at, updated_at) VALUES (?, 0, 0)",
            [name],
        )
        .unwrap();
        db.last_insert_rowid()
    }

    fn album(db: &Connection, name: &str, artist_ids: &[i64]) -> i64 {
        create_album(
            db,
            &CreateAlbumInput {
                name: name.into(),
                artist_ids: artist_ids.to_vec(),
                ..Default::default()
            },
        )
        .unwrap()
        .id
    }

    fn song(db: &Connection, name: &str, artist_ids: &[i64], album_id: Option<i64>) -> i64 {
        create_song(
            db,
            &CreateSongInput {
                name: name.into(),
                filepath: format!("uploads/songs/{name}.mp3"),
                artist_ids: artist_ids.to_vec(),
                album_id,
                ..Default::default()
            },
        )
        .unwrap()
        .id
    }

    fn count(db: &Connection, sql: &str, id: i64) -> i64 {
        db.query_row(sql, [id], |r| r.get(0)).unwrap()
    }

    // --- songs.test.ts: "deleteSong cascades to junction rows" ---

    #[test]
    fn removes_song_artists_and_song_producers_when_the_song_is_deleted() {
        let tmp = tempfile::tempdir().unwrap();
        ensure_data_dirs(tmp.path()).unwrap();
        let db = setup();
        let artist = artist(&db, "Artist");
        let producer = producer(&db, "Prod");
        let song_id = create_song(
            &db,
            &CreateSongInput {
                name: "Track".into(),
                filepath: "uploads/songs/track.mp3".into(),
                artist_ids: vec![artist],
                producer_ids: vec![producer],
                album_id: None,
                ..Default::default()
            },
        )
        .unwrap()
        .id;

        let count_artists = |db: &Connection| {
            count(
                db,
                "SELECT COUNT(*) AS c FROM song_artists WHERE song_id = ?",
                song_id,
            )
        };
        let count_producers = |db: &Connection| {
            count(
                db,
                "SELECT COUNT(*) AS c FROM song_producers WHERE song_id = ?",
                song_id,
            )
        };

        assert_eq!(count_artists(&db), 1);
        assert_eq!(count_producers(&db), 1);

        delete_song(&db, tmp.path(), song_id).unwrap();

        assert_eq!(count_artists(&db), 0);
        assert_eq!(count_producers(&db), 0);
    }

    // --- create / read ---

    #[test]
    fn create_song_returns_the_stored_song() {
        let db = setup();
        let a = artist(&db, "A");
        let created = create_song(
            &db,
            &CreateSongInput {
                name: "Track".into(),
                filepath: "uploads/songs/t.mp3".into(),
                artist_ids: vec![a],
                producer_ids: vec![],
                album_id: None,
                artwork_path: Some("uploads/artwork/a.jpg".into()),
                genre: Some("Rap".into()),
                year: Some(2021),
                track_number: Some(3),
                duration: Some(187.42),
            },
        )
        .unwrap();

        assert_eq!(get_song_by_id(&db, created.id).unwrap(), Some(created));
        assert_eq!(get_song_by_id(&db, 999).unwrap(), None);
        assert_eq!(get_song_readable(&db, 999).unwrap(), None);
    }

    #[test]
    fn readable_song_keeps_credit_order_not_id_order() {
        let db = setup();
        let a = artist(&db, "A");
        let b = artist(&db, "B");
        let p1 = producer(&db, "Prod A");
        let p2 = producer(&db, "Prod B");
        let album_id = album(&db, "Blue", &[a]);
        let song_id = create_song(
            &db,
            &CreateSongInput {
                name: "Track".into(),
                filepath: "uploads/songs/t.mp3".into(),
                artist_ids: vec![b, a],
                producer_ids: vec![p2, p1],
                album_id: Some(album_id),
                ..Default::default()
            },
        )
        .unwrap()
        .id;

        let readable = get_song_readable(&db, song_id).unwrap().unwrap();

        assert_eq!(readable.artist, "B, A");
        let artist_ids: Vec<_> = readable.artists.iter().map(|x| x.id).collect();
        assert_eq!(artist_ids, [b, a]);
        let producers: Vec<_> = readable.producers.iter().map(|p| p.name.as_str()).collect();
        assert_eq!(producers, ["Prod B", "Prod A"]);
        assert_eq!(readable.album.map(|x| x.name), Some("Blue".into()));
    }

    #[test]
    fn songs_are_listed_newest_first_in_pages_and_counted() {
        let db = setup();
        let a = artist(&db, "A");
        for i in 0..30 {
            let id = song(&db, &format!("s{i}"), &[a], None);
            db.execute(
                "UPDATE songs SET created_at = ? WHERE id = ?",
                params![1000 + i, id],
            )
            .unwrap();
        }

        let first = get_songs_readable(&db, SONGS_PER_PAGE, 0).unwrap();
        let second = get_songs_readable(&db, SONGS_PER_PAGE, SONGS_PER_PAGE).unwrap();

        assert_eq!(first.len(), 25);
        assert_eq!(first[0].song.name, "s29");
        assert_eq!(first[24].song.name, "s5");
        let rest: Vec<_> = second.iter().map(|s| s.song.name.as_str()).collect();
        assert_eq!(rest, ["s4", "s3", "s2", "s1", "s0"]);
        assert_eq!(get_songs_count(&db).unwrap(), 30);
    }

    // --- update ---

    #[test]
    fn update_is_full_state_clearing_album_and_track_number() {
        let db = setup();
        let a = artist(&db, "A");
        let album_id = album(&db, "Blue", &[a]);
        let song_id = create_song(
            &db,
            &CreateSongInput {
                name: "Track".into(),
                filepath: "uploads/songs/t.mp3".into(),
                artist_ids: vec![a],
                album_id: Some(album_id),
                track_number: Some(4),
                ..Default::default()
            },
        )
        .unwrap()
        .id;

        let updated = update_song(
            &db,
            &UpdateSongInput {
                id: song_id,
                artist_ids: vec![a],
                ..Default::default()
            },
        )
        .unwrap()
        .unwrap();

        assert_eq!(updated.song.name, "Track");
        assert_eq!(updated.song.album_id, None);
        assert_eq!(updated.song.track_number, None);
        assert_eq!(updated.album, None);
    }

    #[test]
    fn update_replaces_name_track_artists_and_producers() {
        let db = setup();
        let a = artist(&db, "A");
        let b = artist(&db, "B");
        let p = producer(&db, "P");
        let album_id = album(&db, "Blue", &[a]);
        let song_id = song(&db, "Old", &[a], None);

        let updated = update_song(
            &db,
            &UpdateSongInput {
                id: song_id,
                name: Some("New".into()),
                album_id: Some(album_id),
                artist_ids: vec![b, a],
                producer_ids: vec![p],
                track_number: Some(2),
                ..Default::default()
            },
        )
        .unwrap()
        .unwrap();

        assert_eq!(updated.song.name, "New");
        assert_eq!(updated.song.album_id, Some(album_id));
        assert_eq!(updated.song.track_number, Some(2));
        assert_eq!(updated.artist, "B, A");
        assert_eq!(updated.producers.len(), 1);
    }

    #[test]
    fn update_with_album_name_joins_the_matching_album() {
        let db = setup();
        let a = artist(&db, "A");
        let album_id = album(&db, "Blue", &[a]);
        let song_id = song(&db, "Track", &[a], None);

        let updated = update_song(
            &db,
            &UpdateSongInput {
                id: song_id,
                album_name: Some("blue".into()),
                artist_ids: vec![a],
                ..Default::default()
            },
        )
        .unwrap()
        .unwrap();

        assert_eq!(updated.song.album_id, Some(album_id));
        assert_eq!(
            count(&db, "SELECT COUNT(*) FROM albums WHERE id >= ?", 0),
            1
        );
    }

    #[test]
    fn update_marking_a_single_creates_a_single_album_with_the_songs_artwork() {
        let db = setup();
        let a = artist(&db, "A");
        let song_id = create_song(
            &db,
            &CreateSongInput {
                name: "Night".into(),
                filepath: "uploads/songs/night.mp3".into(),
                artist_ids: vec![a],
                artwork_path: Some("uploads/artwork/night.jpg".into()),
                ..Default::default()
            },
        )
        .unwrap()
        .id;

        let updated = update_song(
            &db,
            &UpdateSongInput {
                id: song_id,
                album_name: Some("Night - Single".into()),
                artist_ids: vec![a],
                track_number: Some(1),
                is_single: Some(true),
                ..Default::default()
            },
        )
        .unwrap()
        .unwrap();

        let album = updated.album.unwrap();
        assert_eq!(album.name, "Night - Single");
        assert!(album.is_single);
        assert_eq!(
            album.artwork_path.as_deref(),
            Some("uploads/artwork/night.jpg")
        );
        assert_eq!(updated.song.track_number, Some(1));
    }

    #[test]
    fn update_with_blank_album_name_leaves_no_album() {
        let db = setup();
        let a = artist(&db, "A");
        let album_id = album(&db, "Blue", &[a]);
        let song_id = song(&db, "Track", &[a], Some(album_id));

        let updated = update_song(
            &db,
            &UpdateSongInput {
                id: song_id,
                album_id: Some(album_id),
                album_name: Some("  ".into()),
                artist_ids: vec![a],
                ..Default::default()
            },
        )
        .unwrap()
        .unwrap();

        assert_eq!(updated.song.album_id, None);
    }

    #[test]
    fn update_of_a_missing_song_returns_none() {
        let db = setup();
        let updated = update_song(
            &db,
            &UpdateSongInput {
                id: 999,
                ..Default::default()
            },
        )
        .unwrap();
        assert_eq!(updated, None);
    }

    // --- delete ---

    #[test]
    fn delete_removes_the_audio_file() {
        let tmp = tempfile::tempdir().unwrap();
        ensure_data_dirs(tmp.path()).unwrap();
        let db = setup();
        let a = artist(&db, "A");
        let song_id = song(&db, "Track", &[a], None);
        let file = tmp.path().join("uploads/songs/Track.mp3");
        std::fs::write(&file, b"audio").unwrap();

        delete_song(&db, tmp.path(), song_id).unwrap();

        assert!(!file.exists());
        assert_eq!(get_song_by_id(&db, song_id).unwrap(), None);
    }

    #[test]
    fn delete_with_the_file_already_missing_still_deletes_the_song() {
        let tmp = tempfile::tempdir().unwrap();
        ensure_data_dirs(tmp.path()).unwrap();
        let db = setup();
        let a = artist(&db, "A");
        let song_id = song(&db, "Track", &[a], None);

        delete_song(&db, tmp.path(), song_id).unwrap();

        assert_eq!(get_songs_count(&db).unwrap(), 0);
    }

    #[test]
    fn delete_of_a_missing_song_fails() {
        let tmp = tempfile::tempdir().unwrap();
        let db = setup();
        let err = delete_song(&db, tmp.path(), 7).unwrap_err();
        assert_eq!(err.to_string(), "song 7 not found");
    }

    // --- effective album name / album deletion ---

    #[test]
    fn effective_album_name_prefers_album_then_single_setting() {
        let db = setup();
        let a = artist(&db, "A");
        let album_id = album(&db, "Blue", &[a]);
        let on_album = get_song_readable(&db, song(&db, "In", &[a], Some(album_id)))
            .unwrap()
            .unwrap();
        let loose = get_song_readable(&db, song(&db, "Solo Track", &[a], None))
            .unwrap()
            .unwrap();

        let singles = |on: bool| {
            update_settings(
                &db,
                &UpdateSettingsInput {
                    automatically_make_singles: Some(on),
                    ..Default::default()
                },
            )
            .unwrap();
        };

        singles(true);
        assert_eq!(effective_album_name(&db, &on_album).unwrap(), "Blue");
        assert_eq!(
            effective_album_name(&db, &loose).unwrap(),
            "Solo Track - Single"
        );
        singles(false);
        assert_eq!(effective_album_name(&db, &on_album).unwrap(), "Blue");
        assert_eq!(effective_album_name(&db, &loose).unwrap(), "");
    }

    #[test]
    fn delete_album_and_clear_tags_returns_its_former_songs() {
        let db = setup();
        let a = artist(&db, "A");
        let album_id = album(&db, "Gone", &[a]);
        let one = song(&db, "one", &[a], Some(album_id));
        let two = song(&db, "two", &[a], Some(album_id));
        song(&db, "other", &[a], None);
        db.execute_batch("UPDATE songs SET synced = 1").unwrap();

        let mut ids = delete_album_and_clear_tags(&db, album_id).unwrap();
        ids.sort();

        assert_eq!(ids, [one, two]);
        assert_eq!(
            count(&db, "SELECT COUNT(*) FROM albums WHERE id = ?", album_id),
            0
        );
        assert_eq!(count(&db, "SELECT synced FROM songs WHERE id = ?", one), 0);
        assert_eq!(album_song_ids(&db, album_id).unwrap(), Vec::<i64>::new());
    }
}
