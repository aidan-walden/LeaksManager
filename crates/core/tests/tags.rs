//! Tests for `leaks_core::domain::tags`: one-for-one ports of the
//! `buildSongTags`, `writeAlbumMetadata` and `deleteAlbumAndClearTags` tests in
//! `electron/domain/songs.test.ts`.
//!
//! The TS emits producers under three raw keys (`TCOM`, `©wrt`, `PRODUCER`); the
//! Rust writer puts them in the one format-native field, so these tests assert on
//! `MetadataTags::producers`.

use std::fs;
use std::path::Path;
use std::sync::Mutex;

use rusqlite::Connection;
use tempfile::TempDir;

use leaks_core::db;
use leaks_core::domain::albums::create_album;
use leaks_core::domain::artists::create_artist;
use leaks_core::domain::models::{
    BatchResult, CreateAlbumInput, CreateArtistInput, CreateProducerInput, CreateSongInput,
    UpdateSettingsInput,
};
use leaks_core::domain::producers::create_producer_with_aliases;
use leaks_core::domain::settings::update_settings;
use leaks_core::domain::songs::create_song;
use leaks_core::domain::tags::{
    TagWriteOptions, build_song_tags, delete_album_and_clear_tags, write_album_metadata,
};
use leaks_core::metadata::read_metadata;

const FIXTURES: &str = concat!(env!("CARGO_MANIFEST_DIR"), "/tests/fixtures");

fn fresh_db() -> Connection {
    let conn = db::open_in_memory().unwrap();
    db::migrate(&conn).unwrap();
    conn
}

/// A temp static dir with `uploads/songs` in it.
fn static_dir() -> TempDir {
    let dir = tempfile::tempdir().unwrap();
    fs::create_dir_all(dir.path().join("uploads").join("songs")).unwrap();
    dir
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

fn producer(db: &Connection, name: &str) -> i64 {
    create_producer_with_aliases(
        db,
        &CreateProducerInput {
            name: name.into(),
            aliases: vec![],
        },
    )
    .unwrap()
    .id
}

fn album(db: &Connection, name: &str, artist_ids: &[i64], genre: Option<&str>) -> i64 {
    create_album(
        db,
        &CreateAlbumInput {
            name: name.into(),
            artist_ids: artist_ids.to_vec(),
            genre: genre.map(Into::into),
            ..Default::default()
        },
    )
    .unwrap()
    .id
}

fn singles(db: &Connection, on: bool) {
    update_settings(
        db,
        &UpdateSettingsInput {
            automatically_make_singles: Some(on),
            ..Default::default()
        },
    )
    .unwrap();
}

fn build(db: &Connection, static_path: &Path, song_id: i64) -> leaks_core::metadata::MetadataTags {
    build_song_tags(db, static_path, song_id, TagWriteOptions::default())
        .unwrap()
        .0
}

// --- buildSongTags single-vs-album track-number rule (FR-009) ---

fn seed_song(db: &Connection, album_id: Option<i64>) -> i64 {
    let artist = artist(db, "Solo Artist");
    create_song(
        db,
        &CreateSongInput {
            name: "Solo Track".into(),
            filepath: "uploads/songs/solo.mp3".into(),
            artist_ids: vec![artist],
            producer_ids: vec![],
            album_id,
            ..Default::default()
        },
    )
    .unwrap()
    .id
}

#[test]
fn no_album_and_automatically_make_singles_gives_name_single_track_1_of_1() {
    let db = fresh_db();
    let dir = static_dir();
    singles(&db, true);
    let song_id = seed_song(&db, None);

    let tags = build(&db, dir.path(), song_id);

    assert_eq!(tags.album.as_deref(), Some("Solo Track - Single"));
    assert_eq!(tags.track_number, Some(1));
    assert_eq!(tags.track_total, Some(1));
}

#[test]
fn no_album_and_singles_off_gives_no_track_number() {
    let db = fresh_db();
    let dir = static_dir();
    singles(&db, false);
    let song_id = seed_song(&db, None);

    let tags = build(&db, dir.path(), song_id);

    // Go sets trackNumber=0 and leaves TrackNumberStr empty: no track tag written.
    assert_eq!(tags.track_number.unwrap_or(0), 0);
    assert_eq!(tags.album.as_deref().unwrap_or(""), "");
}

#[test]
fn emits_producers_for_the_format_native_field() {
    let db = fresh_db();
    let dir = static_dir();
    let artist = artist(&db, "Solo Artist");
    let p1 = producer(&db, "Alpha");
    let p2 = producer(&db, "Beta");
    let song_id = create_song(
        &db,
        &CreateSongInput {
            name: "Produced Track".into(),
            filepath: "uploads/songs/produced.mp3".into(),
            artist_ids: vec![artist],
            producer_ids: vec![p1, p2],
            album_id: None,
            ..Default::default()
        },
    )
    .unwrap()
    .id;

    let tags = build(&db, dir.path(), song_id);

    // `, `-joined in song_producers order; the writer picks TCOM/©wrt/PRODUCER.
    assert_eq!(tags.producers.as_deref(), Some("Alpha, Beta"));
}

#[test]
fn joins_artists_album_artists_and_producers_in_linked_order_not_by_id() {
    let db = fresh_db();
    let dir = static_dir();
    let first = artist(&db, "First");
    let second = artist(&db, "Second");
    let prod_first = producer(&db, "Prod A");
    let prod_second = producer(&db, "Prod B");
    let album_id = album(&db, "Album", &[second, first], None);
    let song_id = create_song(
        &db,
        &CreateSongInput {
            name: "Ordered".into(),
            filepath: "uploads/songs/ordered.mp3".into(),
            artist_ids: vec![second, first],
            producer_ids: vec![prod_second, prod_first],
            album_id: Some(album_id),
            ..Default::default()
        },
    )
    .unwrap()
    .id;

    let tags = build(&db, dir.path(), song_id);

    assert_eq!(tags.artist.as_deref(), Some("Second, First"));
    assert_eq!(tags.album_artist.as_deref(), Some("Second, First"));
    assert_eq!(tags.producers.as_deref(), Some("Prod B, Prod A"));
}

#[test]
fn omits_producers_when_a_song_has_none() {
    let db = fresh_db();
    let dir = static_dir();
    let song_id = seed_song(&db, None);
    let tags = build(&db, dir.path(), song_id);
    assert_eq!(tags.producers, None);
}

#[test]
fn has_album_gives_track_number_of_album_song_count_regardless_of_singles_setting() {
    let db = fresh_db();
    let dir = static_dir();
    singles(&db, true);
    let artist = artist(&db, "Band");
    let album_id = album(&db, "Real Album", &[artist], None);

    let mk = |n: i64| {
        create_song(
            &db,
            &CreateSongInput {
                name: format!("Track {n}"),
                filepath: format!("uploads/songs/t{n}.mp3"),
                artist_ids: vec![artist],
                producer_ids: vec![],
                album_id: Some(album_id),
                track_number: Some(n),
                ..Default::default()
            },
        )
        .unwrap()
        .id
    };

    mk(1);
    let song_id = mk(2);
    mk(3);

    let tags = build(&db, dir.path(), song_id);

    assert_eq!(tags.album.as_deref(), Some("Real Album"));
    assert_eq!(tags.track_number, Some(2));
    assert_eq!(tags.track_total, Some(3));
}

// --- writeAlbumMetadata ---

#[test]
fn write_album_metadata_counts_songs_whose_files_cannot_be_written() {
    let conn = fresh_db();
    let dir = tempfile::tempdir().unwrap();
    let artist = artist(&conn, "Artist");
    let album_id = album(&conn, "Album", &[artist], None);
    let empty = album(&conn, "Empty", &[artist], None);
    for name in ["one", "two"] {
        create_song(
            &conn,
            &CreateSongInput {
                name: name.into(),
                filepath: format!("uploads/songs/{name}.mp3"),
                artist_ids: vec![artist],
                producer_ids: vec![],
                album_id: Some(album_id),
                ..Default::default()
            },
        )
        .unwrap();
    }
    let db = Mutex::new(conn);

    assert_eq!(
        write_album_metadata(&db, dir.path(), album_id).unwrap(),
        BatchResult { songs_failed: 2 }
    );
    assert_eq!(
        write_album_metadata(&db, dir.path(), empty).unwrap(),
        BatchResult { songs_failed: 0 }
    );
}

// --- deleteAlbumAndClearTags ---

fn seed_track(db: &Connection, artist_id: i64, album_id: Option<i64>, file: &str) -> i64 {
    create_song(
        db,
        &CreateSongInput {
            name: "Track".into(),
            filepath: format!("uploads/songs/{file}"),
            artist_ids: vec![artist_id],
            producer_ids: vec![],
            album_id,
            track_number: album_id.map(|_| 2),
            ..Default::default()
        },
    )
    .unwrap()
    .id
}

#[test]
fn delete_album_removes_the_albums_tags_from_the_file_and_keeps_the_songs_own() {
    let conn = fresh_db();
    let dir = static_dir();
    let artist_id = artist(&conn, "Band");
    let album_id = album(&conn, "Gone", &[artist_id], Some("Jazz"));
    let song_id = seed_track(&conn, artist_id, Some(album_id), "real.flac");
    let path = dir.path().join("uploads").join("songs").join("real.flac");
    // The TS embeds a tiny base64 FLAC; this uses the crate's untagged FLAC clip.
    fs::copy(format!("{FIXTURES}/clip.flac"), &path).unwrap();
    let db = Mutex::new(conn);

    write_album_metadata(&db, dir.path(), album_id).unwrap();
    let before = read_metadata(&path).unwrap();
    assert_eq!(before.album.as_deref(), Some("Gone"));
    assert_eq!(before.genre.as_deref(), Some("Jazz"));
    assert_eq!(before.track_number, Some(2));

    let result = delete_album_and_clear_tags(&db, dir.path(), album_id).unwrap();

    assert_eq!(result, BatchResult { songs_failed: 0 });
    let after = read_metadata(&path).unwrap();
    assert_eq!(after.title.as_deref(), Some("Track"));
    assert_eq!(after.album, None);
    assert_eq!(after.genre, None);
    assert_eq!(after.track_number, None);
    let row: (Option<i64>, i64) = db
        .lock()
        .unwrap()
        .query_row(
            "SELECT album_id, synced FROM songs WHERE id = ?",
            [song_id],
            |r| Ok((r.get(0)?, r.get(1)?)),
        )
        .unwrap();
    assert_eq!(row, (None, 0));
}

#[test]
fn delete_album_reports_a_song_whose_file_cant_be_written_and_still_deletes_the_album() {
    let conn = fresh_db();
    let dir = static_dir();
    let artist_id = artist(&conn, "Band");
    let album_id = album(&conn, "Gone", &[artist_id], None);
    seed_track(&conn, artist_id, Some(album_id), "missing.flac");
    let db = Mutex::new(conn);

    let result = delete_album_and_clear_tags(&db, dir.path(), album_id).unwrap();

    assert_eq!(result, BatchResult { songs_failed: 1 });
    let albums: i64 = db
        .lock()
        .unwrap()
        .query_row("SELECT COUNT(*) AS c FROM albums", [], |r| r.get(0))
        .unwrap();
    assert_eq!(albums, 0);
}

#[test]
fn delete_album_doesnt_clear_the_files_tags_on_a_normal_write() {
    let db = fresh_db();
    let dir = static_dir();
    let artist_id = artist(&db, "Band");
    let song_id = seed_track(&db, artist_id, None, "normal.flac");

    let tags = build(&db, dir.path(), song_id);

    assert_eq!(tags.album, None);
    assert_eq!(tags.genre, None);
    assert_eq!(tags.cover, None);
    assert!(!tags.clear_album_tags);
}
