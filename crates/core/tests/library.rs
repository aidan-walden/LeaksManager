//! The `Library` facade (task 3.7): open on a fresh directory, then drive
//! create-artist, create-album and the snapshot through it.

use std::sync::Arc;

use leaks_core::domain::models::{CreateAlbumInput, CreateArtistInput, UpdateSettingsInput};
use leaks_core::library::Library;

fn assert_send_sync<T: Send + Sync>() {}

#[test]
fn library_is_send_and_sync() {
    assert_send_sync::<Library>();
    assert_send_sync::<Arc<Library>>();
}

#[test]
fn open_creates_the_data_directory_and_an_empty_library() {
    let tmp = tempfile::tempdir().unwrap();
    let data_dir = tmp.path().join("library");
    let library = Library::open(&data_dir).unwrap();

    assert!(data_dir.join("local.db").is_file());
    assert!(data_dir.join("uploads/songs").is_dir());
    assert!(data_dir.join("uploads/artwork").is_dir());
    assert_eq!(library.data_dir(), data_dir);

    let snapshot = library.initial_data().unwrap();
    assert!(snapshot.songs.is_empty());
    assert_eq!(snapshot.songs_count, 0);
    assert!(snapshot.albums.is_empty());
    assert!(snapshot.artists.is_empty());
    assert!(snapshot.producers.is_empty());
    assert_eq!(snapshot.songs_per_page, 25);
}

#[test]
fn create_artist_and_album_show_up_in_the_snapshot() {
    let tmp = tempfile::tempdir().unwrap();
    let library = Arc::new(Library::open(tmp.path()).unwrap());

    // Calls arrive from background threads in the app.
    let lib = library.clone();
    let artist = std::thread::spawn(move || {
        lib.create_artist(&CreateArtistInput {
            name: "Émile".into(),
            ..Default::default()
        })
    })
    .join()
    .unwrap()
    .unwrap();

    let album = library
        .create_album(&CreateAlbumInput {
            name: "Blue Tape".into(),
            artist_ids: vec![artist.id],
            year: Some(2020),
            ..Default::default()
        })
        .unwrap();

    let snapshot = library.initial_data().unwrap();
    assert_eq!(snapshot.artists.len(), 1);
    assert_eq!(snapshot.artists[0].name, "Émile");
    assert_eq!(snapshot.albums.len(), 1);
    let summary = &snapshot.albums[0];
    assert_eq!(summary.album.id, album.id);
    assert_eq!(summary.album.name, "Blue Tape");
    assert_eq!(summary.song_count, 0);
    assert_eq!(
        summary.artists.iter().map(|a| a.id).collect::<Vec<_>>(),
        [artist.id]
    );
}

#[test]
fn album_without_artists_is_rejected_and_reopening_keeps_data() {
    let tmp = tempfile::tempdir().unwrap();
    {
        let library = Library::open(tmp.path()).unwrap();
        assert!(
            library
                .create_album(&CreateAlbumInput {
                    name: "Nobody".into(),
                    ..Default::default()
                })
                .is_err()
        );
        library
            .create_artist(&CreateArtistInput {
                name: "Ada".into(),
                ..Default::default()
            })
            .unwrap();
        library
            .update_settings(&UpdateSettingsInput {
                automatically_make_singles: Some(true),
                ..Default::default()
            })
            .unwrap();
    }
    let library = Library::open(tmp.path()).unwrap();
    let snapshot = library.initial_data().unwrap();
    assert!(snapshot.albums.is_empty());
    assert_eq!(snapshot.artists.len(), 1);
    assert!(snapshot.settings.automatically_make_singles);
}

#[test]
fn dirty_migration_state_fails_to_open() {
    let tmp = tempfile::tempdir().unwrap();
    drop(Library::open(tmp.path()).unwrap());
    let conn = rusqlite::Connection::open(tmp.path().join("local.db")).unwrap();
    conn.execute("UPDATE schema_migrations SET dirty = 1", [])
        .unwrap();
    drop(conn);

    let err = Library::open(tmp.path()).unwrap_err().to_string();
    assert!(err.contains("dirty migration state at version"), "{err}");
}

#[test]
fn upload_file_path_goes_through_the_uploads_guard() {
    let tmp = tempfile::tempdir().unwrap();
    let library = Library::open(tmp.path()).unwrap();
    let path = library.upload_file_path("/uploads/artwork/a.png").unwrap();
    assert!(path.ends_with("uploads/artwork/a.png"));
    assert!(library.upload_file_path("uploads/../local.db").is_err());
    assert!(library.upload_file_path("local.db").is_err());
}

#[test]
fn apple_music_is_unavailable_away_from_macos() {
    if cfg!(target_os = "macos") {
        return;
    }
    let tmp = tempfile::tempdir().unwrap();
    let library = Library::open(tmp.path()).unwrap();
    assert!(!library.apple_music_is_running());
    assert!(library.sync_to_apple_music().is_err());
}
