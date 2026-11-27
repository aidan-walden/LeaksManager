//! End-to-end drop → import tests: a simulated external file drop on the
//! real Songs view and album cards goes through their `DropZone` handlers
//! into `importer`, and the library ends up with the songs.

use std::path::{Path, PathBuf};
use std::time::Duration;

use gpui_kit::component::WindowExt as _;
use gpui_kit::test::{TestAppContextExt as _, TestWindowExt as _};
use gpui_kit::{
    AppContext as _, ElementId, ExternalPaths, FileDropEvent, PlatformInput, TestAppContext,
};
use leaks_core::domain::models::{CreateAlbumInput, CreateArtistInput, SongReadable};
use leaks_core::library::Library;
use tempfile::TempDir;

use crate::importer::import_in_progress;
use crate::test_support::TestApp;
use crate::views::shell::Section;

fn fixture(name: &str) -> PathBuf {
    Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../core/tests/fixtures")
        .join(name)
}

/// Copies fixtures into a fresh temp directory (the "user's" files).
fn copies(names: &[&str]) -> (TempDir, Vec<PathBuf>) {
    let dir = tempfile::tempdir().unwrap();
    let paths = names
        .iter()
        .map(|name| {
            let to = dir.path().join(name);
            std::fs::copy(fixture(name), &to).unwrap();
            to
        })
        .collect();
    (dir, paths)
}

fn songs(app: &TestApp) -> Vec<SongReadable> {
    let mut songs = app.library.songs_page(100, 0).unwrap();
    songs.sort_by_key(|s| s.song.id);
    songs
}

/// Files under `uploads/<sub>`.
fn uploaded(app: &TestApp, sub: &str) -> Vec<String> {
    let dir = app.data_dir.path().join("uploads").join(sub);
    let Ok(entries) = std::fs::read_dir(dir) else {
        return vec![];
    };
    let mut names: Vec<String> = entries
        .map(|e| e.unwrap().file_name().to_string_lossy().into_owned())
        .collect();
    names.sort();
    names
}

/// Creates the artist "Zed" and one album by Zed per name; returns their ids.
fn albums(lib: &Library, names: &[&str]) -> Vec<i64> {
    let artist = lib
        .create_artist(&CreateArtistInput {
            name: "Zed".into(),
            ..Default::default()
        })
        .unwrap()
        .id;
    names.iter().map(|name| album(lib, name, artist)).collect()
}

fn album(lib: &Library, name: &str, artist: i64) -> i64 {
    lib.create_album(&CreateAlbumInput {
        name: name.into(),
        artist_ids: vec![artist],
        ..Default::default()
    })
    .unwrap()
    .id
}

fn show(cx: &mut TestAppContext, app: &TestApp, section: Section) {
    app.shell
        .update(cx, |shell, cx| shell.set_section(section, cx));
    cx.run_until_parked();
}

/// Simulates the platform drop sequence at the centre of element `id`.
fn drop_on(cx: &mut TestAppContext, app: &TestApp, id: impl Into<ElementId>, paths: Vec<PathBuf>) {
    let id = id.into();
    cx.update_window(app.window.into(), |_, window, cx| {
        window.render_frame(cx);
        let position = window.find(id).bounds().center();
        let paths = ExternalPaths(paths.into());
        for event in [
            FileDropEvent::Entered { position, paths },
            FileDropEvent::Pending { position },
            FileDropEvent::Submit { position },
        ] {
            window.dispatch_event(PlatformInput::FileDrop(event), cx);
        }
    })
    .unwrap();
    cx.run_until_parked();
}

/// Waits until the import is over and no dialog is open.
async fn finished(cx: &mut TestAppContext, app: &TestApp) {
    cx.wait_for(app.window.into(), Duration::from_secs(10), |window, cx| {
        !import_in_progress(cx) && !window.has_active_dialog(cx)
    })
    .await;
    cx.run_until_parked();
}

async fn dialog_with(cx: &mut TestAppContext, app: &TestApp, button: &'static str) {
    cx.wait_for(
        app.window.into(),
        Duration::from_secs(10),
        move |window, cx| {
            window.render_frame(cx);
            window.has_active_dialog(cx) && window.try_find(button).is_some()
        },
    )
    .await;
}

fn assert_nothing_imported(cx: &mut TestAppContext, app: &TestApp) {
    assert!(!cx.update(|cx| import_in_progress(cx)), "no import started");
    cx.update_window(app.window.into(), |_, window, cx| {
        assert!(!window.has_active_dialog(cx), "no import dialog");
    })
    .unwrap();
    assert!(songs(app).is_empty(), "no songs");
    assert!(uploaded(app, "songs").is_empty(), "no stored songs");
    assert!(uploaded(app, "artwork").is_empty(), "no stored artwork");
}

/// An untagged MP3 dropped on the Songs view is imported without questions;
/// the stored copy is in uploads and the dropped file is untouched.
#[gpui_kit::test]
async fn drop_untagged_on_songs_view_creates_song(cx: &mut TestAppContext) {
    let app = TestApp::open(cx);
    let (_dir, files) = copies(&["clip.mp3"]);
    let original = std::fs::read(&files[0]).unwrap();

    drop_on(cx, &app, "songs-drop", files.clone());
    finished(cx, &app).await;

    let songs = songs(&app);
    assert_eq!(songs.len(), 1);
    assert_eq!(songs[0].song.album_id, None);
    let stored = uploaded(&app, "songs");
    assert_eq!(stored.len(), 1);
    assert!(stored[0].ends_with("clip.mp3"));
    assert_eq!(std::fs::read(&files[0]).unwrap(), original);
    assert_eq!(app.state.read_with(cx, |s, _| s.data().songs_count), 1);
    let shown: Vec<i64> = app.state.read_with(cx, |s, _| {
        s.page_songs().iter().map(|s| s.song.id).collect()
    });
    assert_eq!(shown, [songs[0].song.id], "the snapshot lists the new song");
}

/// A tagged MP3 with unknown artists opens the mapping dialog; confirming
/// the defaults creates the artists and the song.
#[gpui_kit::test]
async fn drop_tagged_on_songs_view_maps_new_artists(cx: &mut TestAppContext) {
    let app = TestApp::open(cx);
    let (_dir, files) = copies(&["app-tagged.mp3"]);

    drop_on(cx, &app, "songs-drop", files);
    dialog_with(cx, &app, "ok").await;
    assert!(songs(&app).is_empty(), "nothing created before the mapping");
    cx.update_window(app.window.into(), |_, window, cx| {
        window.render_frame(cx);
        window.within("dialog").click("ok", cx);
    })
    .unwrap();
    cx.run_until_parked();
    finished(cx, &app).await;

    let songs = songs(&app);
    assert_eq!(songs.len(), 1);
    let names: Vec<&str> = songs[0].artists.iter().map(|a| a.name.as_str()).collect();
    assert_eq!(names, ["Artist A", "Artist B"]);
    let mut artists: Vec<String> = app
        .library
        .initial_data()
        .unwrap()
        .artists
        .into_iter()
        .map(|a| a.name)
        .collect();
    artists.sort();
    assert_eq!(artists, ["Artist A", "Artist B"]);
}

/// A drop on one album card imports into that album (not another one).
#[gpui_kit::test]
async fn drop_on_album_card_sets_album(cx: &mut TestAppContext) {
    let mut ids = vec![];
    let app = TestApp::open_with(cx, |lib| ids = albums(lib, &["Blue", "Red"]));
    let (blue, red) = (ids[0], ids[1]);
    show(cx, &app, Section::Albums);
    let (_dir, files) = copies(&["clip.mp3"]);

    drop_on(cx, &app, ("album-drop", red as usize), files);
    finished(cx, &app).await;

    let songs = songs(&app);
    assert_eq!(songs.len(), 1);
    assert_eq!(songs[0].song.album_id, Some(red));
    assert_ne!(red, blue);
    assert_eq!(uploaded(&app, "songs").len(), 1);
}

/// Non-audio files dropped on the Songs view or an album card are ignored.
/// An audio drop at the same spots afterwards imports, so the ignored drops
/// did reach the drop targets.
#[gpui_kit::test]
async fn drop_non_audio_is_ignored(cx: &mut TestAppContext) {
    let mut ids = vec![];
    let app = TestApp::open_with(cx, |lib| ids = albums(lib, &["Blue"]));
    let album_id = ids[0];
    let dir = tempfile::tempdir().unwrap();
    let notes = dir.path().join("notes.txt");
    std::fs::write(&notes, "not audio").unwrap();
    let cover = dir.path().join("cover.png");
    std::fs::copy(fixture("cover.png"), &cover).unwrap();
    let files = vec![notes, cover];

    drop_on(cx, &app, "songs-drop", files.clone());
    assert_nothing_imported(cx, &app);

    show(cx, &app, Section::Albums);
    drop_on(cx, &app, ("album-drop", album_id as usize), files);
    assert_nothing_imported(cx, &app);

    let (_audio_dir, audio) = copies(&["clip.mp3"]);
    drop_on(cx, &app, ("album-drop", album_id as usize), audio.clone());
    finished(cx, &app).await;
    show(cx, &app, Section::Songs);
    drop_on(cx, &app, "songs-drop", audio);
    finished(cx, &app).await;
    let album_ids: Vec<Option<i64>> = songs(&app).iter().map(|s| s.song.album_id).collect();
    assert_eq!(album_ids, [Some(album_id), None]);
}
