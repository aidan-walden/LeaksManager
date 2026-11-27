//! Port of `electron/domain/sync.test.ts`.
//!
//! SC-003 / data-model sync invariant: editing a metadata-affecting column must
//! flip synced=0 for exactly the affected row(s), driven by the triggers in
//! electron/migrations/000002_sync_triggers.up.sql.
//!
//! We seed two songs (and, where relevant, an album/artist), set everyone
//! synced=1, then perform a single trigger-watched edit and assert exactly the
//! right rows dirty.
//!
//! `create_song`, `create_album` and `delete_album` below are test-local copies
//! of the SQL in `electron/domain/songs.ts` and `albums.ts` (ported elsewhere),
//! built on the real `link_ordered`.

use leaks_core::db;
use leaks_core::domain::artists::create_artist;
use leaks_core::domain::links::{OrderedLinkTable, link_ordered};
use leaks_core::domain::models::CreateArtistInput;
use leaks_core::domain::rows::now;
use rusqlite::{Connection, params};

fn setup() -> Connection {
    let conn = db::open_in_memory().unwrap();
    db::migrate(&conn).unwrap();
    conn
}

fn synced(db: &Connection, table: &str, id: i64) -> i64 {
    db.query_row(
        &format!("SELECT synced FROM {table} WHERE id = ?"),
        [id],
        |r| r.get(0),
    )
    .unwrap()
}

fn artist(db: &Connection, name: &str) -> i64 {
    create_artist(
        db,
        &CreateArtistInput {
            name: name.to_string(),
            ..Default::default()
        },
    )
    .unwrap()
    .id
}

fn create_song(
    db: &mut Connection,
    name: &str,
    filepath: &str,
    artist_ids: &[i64],
    album_id: Option<i64>,
) -> i64 {
    let ts = now();
    let tx = db.transaction().unwrap();
    tx.execute(
        "INSERT INTO songs (name, filepath, album_id, artwork_path, genre, year, track_number, duration, created_at, updated_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
        params![
            name,
            filepath,
            album_id,
            None::<String>,
            None::<String>,
            None::<i64>,
            None::<i64>,
            None::<f64>,
            ts,
            ts
        ],
    )
    .unwrap();
    let song_id = tx.last_insert_rowid();
    link_ordered(&tx, OrderedLinkTable::SongArtists, song_id, artist_ids, ts).unwrap();
    link_ordered(&tx, OrderedLinkTable::SongProducers, song_id, &[], ts).unwrap();
    tx.commit().unwrap();
    song_id
}

fn create_album(db: &mut Connection, name: &str, artist_ids: &[i64]) -> i64 {
    let ts = now();
    let tx = db.transaction().unwrap();
    tx.execute(
        "INSERT INTO albums (name, artwork_path, genre, year, is_single, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
        params![name, None::<String>, None::<String>, None::<i64>, 0, ts, ts],
    )
    .unwrap();
    let album_id = tx.last_insert_rowid();
    link_ordered(
        &tx,
        OrderedLinkTable::AlbumArtists,
        album_id,
        artist_ids,
        ts,
    )
    .unwrap();
    tx.commit().unwrap();
    album_id
}

fn delete_album(db: &Connection, album_id: i64) {
    db.execute("DELETE FROM albums WHERE id = ?", [album_id])
        .unwrap();
}

fn seed_song(db: &mut Connection, album_id: Option<i64>, name: &str) -> i64 {
    let artist = artist(db, &format!("Artist {name}"));
    create_song(
        db,
        name,
        &format!("uploads/songs/{name}.mp3"),
        &[artist],
        album_id,
    )
}

fn mark_all_synced(db: &Connection) {
    db.execute_batch(
        "UPDATE songs SET synced = 1; UPDATE albums SET synced = 1; UPDATE artists SET synced = 1",
    )
    .unwrap();
}

// song_metadata_update_cascade: AFTER UPDATE OF name, genre, year, track_number,
// artwork_path ON songs -> UPDATE songs SET synced = 0 WHERE id = NEW.id;
#[test]
fn direct_song_metadata_edit_dirties_only_that_song_song_metadata_update_cascade() {
    let mut db = setup();
    let a = seed_song(&mut db, None, "A");
    let b = seed_song(&mut db, None, "B");
    mark_all_synced(&db);

    db.execute("UPDATE songs SET genre = 'Rap' WHERE id = ?", [a])
        .unwrap();

    assert_eq!(synced(&db, "songs", a), 0);
    assert_eq!(synced(&db, "songs", b), 1);
}

// The trigger has a WHEN guard (OLD col IS NOT NEW col): a no-op write must not dirty.
#[test]
fn no_op_write_to_a_watched_column_does_not_dirty_the_song() {
    let mut db = setup();
    let a = seed_song(&mut db, None, "A");
    db.execute("UPDATE songs SET genre = 'Rap' WHERE id = ?", [a])
        .unwrap();
    db.execute("UPDATE songs SET synced = 1 WHERE id = ?", [a])
        .unwrap();

    db.execute("UPDATE songs SET genre = 'Rap' WHERE id = ?", [a])
        .unwrap(); // same value

    assert_eq!(synced(&db, "songs", a), 1);
}

// album_metadata_update_cascade: AFTER UPDATE OF name, year, genre, artwork_path ON
// albums -> dirties the album AND every song with album_id = NEW.id.
#[test]
fn album_metadata_edit_cascades_to_album_its_songs_only_album_metadata_update_cascade() {
    let mut db = setup();
    let band = artist(&db, "Band");
    let album = create_album(&mut db, "Album", &[band]);
    let in_album = create_song(&mut db, "In", "uploads/songs/in.mp3", &[band], Some(album));
    let standalone = seed_song(&mut db, None, "Out");
    mark_all_synced(&db);

    db.execute("UPDATE albums SET genre = 'Jazz' WHERE id = ?", [album])
        .unwrap();

    assert_eq!(synced(&db, "albums", album), 0);
    assert_eq!(synced(&db, "songs", in_album), 0);
    assert_eq!(synced(&db, "songs", standalone), 1);
}

// Foreign key ON DELETE SET NULL must dirty songs even when the album has no artist links
// whose delete trigger could do it.
#[test]
fn deleting_an_album_with_no_artists_dirties_its_songs_song_metadata_update_cascade() {
    let mut db = setup();
    let band = artist(&db, "Band");
    let album = create_album(&mut db, "Album", &[band]);
    let in_album = seed_song(&mut db, Some(album), "In");
    let standalone = seed_song(&mut db, None, "Out");
    db.execute("DELETE FROM album_artists WHERE album_id = ?", [album])
        .unwrap();
    mark_all_synced(&db);

    delete_album(&db, album);

    assert_eq!(synced(&db, "songs", in_album), 0);
    assert_eq!(synced(&db, "songs", standalone), 1);
}

#[test]
fn moving_a_song_to_another_album_dirties_only_that_song_song_metadata_update_cascade() {
    let mut db = setup();
    let band = artist(&db, "Band");
    let album = create_album(&mut db, "Album", &[band]);
    let moved = seed_song(&mut db, None, "Moved");
    let other = seed_song(&mut db, None, "Other");
    mark_all_synced(&db);

    db.execute(
        "UPDATE songs SET album_id = ? WHERE id = ?",
        params![album, moved],
    )
    .unwrap();

    assert_eq!(synced(&db, "songs", moved), 0);
    assert_eq!(synced(&db, "songs", other), 1);
}

// song_artists_insert_cascade: AFTER INSERT ON song_artists -> dirties NEW.song_id.
#[test]
fn adding_a_song_artist_link_dirties_only_that_song_song_artists_insert_cascade() {
    let mut db = setup();
    let a = seed_song(&mut db, None, "A");
    let b = seed_song(&mut db, None, "B");
    let extra = artist(&db, "Feature");
    mark_all_synced(&db);

    db.execute(
        "INSERT INTO song_artists (song_id, artist_id, \"order\", created_at) VALUES (?, ?, ?, ?)",
        params![a, extra, 1, now()],
    )
    .unwrap();

    assert_eq!(synced(&db, "songs", a), 0);
    assert_eq!(synced(&db, "songs", b), 1);
}

// artist_name_update_cascade: AFTER UPDATE OF name ON artists -> dirties the artist,
// its songs (via song_artists), and its albums (via album_artists). Renaming an
// artist tied to one song must leave an unrelated song clean.
#[test]
fn artist_rename_cascades_to_its_song_only_artist_name_update_cascade() {
    let mut db = setup();
    let artist_a = artist(&db, "Old Name");
    let a = create_song(&mut db, "A", "uploads/songs/a.mp3", &[artist_a], None);
    let b = seed_song(&mut db, None, "B");
    mark_all_synced(&db);

    db.execute(
        "UPDATE artists SET name = 'New Name' WHERE id = ?",
        [artist_a],
    )
    .unwrap();

    assert_eq!(synced(&db, "artists", artist_a), 0);
    assert_eq!(synced(&db, "songs", a), 0);
    assert_eq!(synced(&db, "songs", b), 1);
}
