//! Row mappers: snake_case SQLite rows to domain models. Port of
//! `electron/domain/rows.ts`. A null timestamp becomes 0; a fractional
//! duration is kept.

use rusqlite::Row;

use super::models::{Album, Artist, Producer, Song};

pub const SONG_COLS: &str = "id, name, album_id, artwork_path, genre, year, track_number, duration, filepath, created_at, updated_at, apple_music_id";
pub const ALBUM_COLS: &str =
    "id, name, artwork_path, genre, year, is_single, created_at, updated_at";
pub const ARTIST_COLS: &str =
    "id, name, image, career_start_year, career_end_year, created_at, updated_at";
pub const PRODUCER_COLS: &str = "id, name, created_at, updated_at";

/// Prefixes each column with a table alias, for SELECTs that join a junction table.
pub fn qualify(cols: &str, alias: &str) -> String {
    cols.split(", ")
        .map(|col| format!("{alias}.{col}"))
        .collect::<Vec<_>>()
        .join(", ")
}

/// Current time in whole seconds since the Unix epoch.
pub fn now() -> i64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0)
}

fn timestamp(r: &Row, col: &str) -> rusqlite::Result<i64> {
    Ok(r.get::<_, Option<i64>>(col)?.unwrap_or(0))
}

pub fn row_to_artist(r: &Row) -> rusqlite::Result<Artist> {
    Ok(Artist {
        id: r.get("id")?,
        name: r.get("name")?,
        image: r.get("image")?,
        career_start_year: r.get("career_start_year")?,
        career_end_year: r.get("career_end_year")?,
        created_at: timestamp(r, "created_at")?,
        updated_at: timestamp(r, "updated_at")?,
    })
}

pub fn row_to_album(r: &Row) -> rusqlite::Result<Album> {
    Ok(Album {
        id: r.get("id")?,
        name: r.get("name")?,
        artwork_path: r.get("artwork_path")?,
        genre: r.get("genre")?,
        year: r.get("year")?,
        is_single: r.get::<_, Option<i64>>("is_single")?.unwrap_or(0) != 0,
        created_at: timestamp(r, "created_at")?,
        updated_at: timestamp(r, "updated_at")?,
    })
}

pub fn row_to_song(r: &Row) -> rusqlite::Result<Song> {
    Ok(Song {
        id: r.get("id")?,
        name: r.get("name")?,
        album_id: r.get("album_id")?,
        artwork_path: r.get("artwork_path")?,
        genre: r.get("genre")?,
        year: r.get("year")?,
        track_number: r.get("track_number")?,
        duration: r.get("duration")?,
        filepath: r.get("filepath")?,
        apple_music_id: r.get("apple_music_id")?,
        created_at: timestamp(r, "created_at")?,
        updated_at: timestamp(r, "updated_at")?,
    })
}

pub fn row_to_producer(r: &Row) -> rusqlite::Result<Producer> {
    Ok(Producer {
        id: r.get("id")?,
        name: r.get("name")?,
        created_at: timestamp(r, "created_at")?,
        updated_at: timestamp(r, "updated_at")?,
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use rusqlite::Connection;

    fn conn() -> Connection {
        let c = Connection::open_in_memory().unwrap();
        c.execute_batch(
            "CREATE TABLE artists (id INTEGER PRIMARY KEY, name TEXT, image TEXT, career_start_year INTEGER, career_end_year INTEGER, created_at INTEGER, updated_at INTEGER);
             CREATE TABLE albums (id INTEGER PRIMARY KEY, name TEXT, artwork_path TEXT, genre TEXT, year INTEGER, is_single INTEGER, created_at INTEGER, updated_at INTEGER);
             CREATE TABLE songs (id INTEGER PRIMARY KEY, name TEXT, album_id INTEGER, artwork_path TEXT, genre TEXT, year INTEGER, track_number INTEGER, duration REAL, filepath TEXT, created_at INTEGER, updated_at INTEGER, apple_music_id TEXT);
             CREATE TABLE producers (id INTEGER PRIMARY KEY, name TEXT, created_at INTEGER, updated_at INTEGER);",
        )
        .unwrap();
        c
    }

    #[test]
    fn qualify_prefixes_each_column() {
        assert_eq!(qualify("id, name", "a"), "a.id, a.name");
    }

    #[test]
    fn maps_artist_with_null_timestamps_as_zero() {
        let c = conn();
        c.execute(
            "INSERT INTO artists (id, name, career_start_year) VALUES (1, 'A', 2010)",
            [],
        )
        .unwrap();
        let a = c
            .query_row(
                &format!("SELECT {ARTIST_COLS} FROM artists"),
                [],
                row_to_artist,
            )
            .unwrap();
        assert_eq!(
            a,
            Artist {
                id: 1,
                name: "A".into(),
                image: None,
                career_start_year: Some(2010),
                career_end_year: None,
                created_at: 0,
                updated_at: 0,
            }
        );
    }

    #[test]
    fn maps_album_single_flag() {
        let c = conn();
        c.execute(
            "INSERT INTO albums (id, name, artwork_path, is_single, created_at, updated_at) VALUES (2, 'B', 'uploads/artwork/b.jpg', 1, 5, 6)",
            [],
        )
        .unwrap();
        let a = c
            .query_row(
                &format!("SELECT {ALBUM_COLS} FROM albums"),
                [],
                row_to_album,
            )
            .unwrap();
        assert!(a.is_single);
        assert_eq!(a.artwork_path.as_deref(), Some("uploads/artwork/b.jpg"));
        assert_eq!((a.created_at, a.updated_at), (5, 6));
    }

    #[test]
    fn maps_song_keeping_fractional_duration() {
        let c = conn();
        c.execute(
            "INSERT INTO songs (id, name, album_id, duration, filepath, track_number, apple_music_id) VALUES (3, 'S', 2, 187.42, 'uploads/songs/s.mp3', 4, 'ABC')",
            [],
        )
        .unwrap();
        let s = c
            .query_row(&format!("SELECT {SONG_COLS} FROM songs"), [], row_to_song)
            .unwrap();
        assert_eq!(s.duration, Some(187.42));
        assert_eq!(s.album_id, Some(2));
        assert_eq!(s.track_number, Some(4));
        assert_eq!(s.apple_music_id.as_deref(), Some("ABC"));
        assert_eq!(s.created_at, 0);
    }

    #[test]
    fn maps_song_integer_duration() {
        let c = conn();
        c.execute(
            "INSERT INTO songs (id, name, duration, filepath) VALUES (4, 'S', 200, 'f.mp3')",
            [],
        )
        .unwrap();
        let s = c
            .query_row(&format!("SELECT {SONG_COLS} FROM songs"), [], row_to_song)
            .unwrap();
        assert_eq!(s.duration, Some(200.0));
        assert_eq!(s.apple_music_id, None);
    }

    #[test]
    fn maps_producer() {
        let c = conn();
        c.execute(
            "INSERT INTO producers (id, name, created_at) VALUES (7, 'P', 9)",
            [],
        )
        .unwrap();
        let p = c
            .query_row(
                &format!("SELECT {PRODUCER_COLS} FROM producers"),
                [],
                row_to_producer,
            )
            .unwrap();
        assert_eq!(
            p,
            Producer {
                id: 7,
                name: "P".into(),
                created_at: 9,
                updated_at: 0
            }
        );
    }
}
