//! Song import entry point (task 7.9): runs [`ImportFlow`] against the core
//! and opens the artwork-choice and artist-mapping dialogs. Replaces the
//! `SongImportController` wiring in `inner-view.svelte`.
//!
//! Every [`ImportCommand`] goes through `actions::run_action`, so a failing
//! command shows the toast `"<ActionName>: <message>"` (as the Svelte
//! `ipcActions` did) and every command reloads the snapshot; the reload after
//! the last command is the controller's `onComplete`. A successful import
//! shows no toast, as in Svelte.
//!
//! Only one import runs at a time: a drop while an import is in progress
//! (including while its dialogs wait for the user) is ignored.

use std::path::PathBuf;

use gpui_kit::component::WindowExt as _;
use gpui_kit::{AnyWindowHandle, App, AppContext as _, Entity, Global, Task, Window};

use crate::actions::{names, run_action};
use crate::dialogs::{artist_mapping, artwork_choice};
use crate::import_flow::{CommandOutput, ImportCommand, ImportFlow, ImportStep};
use crate::state::LibraryState;

/// Set while an import is in progress.
#[derive(Default)]
struct ImportInProgress(bool);

impl Global for ImportInProgress {}

/// One import: the flow plus what its steps need.
struct ImportSession {
    flow: ImportFlow<String>,
    state: Entity<LibraryState>,
    /// An import dialog of this session is open.
    dialog_open: bool,
}

/// Whether an import is in progress (a new drop would be ignored).
pub fn import_in_progress(cx: &App) -> bool {
    cx.try_global::<ImportInProgress>()
        .is_some_and(|in_progress| in_progress.0)
}

/// Starts importing `files` (absolute paths), into `album_id` when the files
/// were dropped on an album card.
pub fn start_import(
    state: &Entity<LibraryState>,
    files: Vec<PathBuf>,
    album_id: Option<i64>,
    window: &mut Window,
    cx: &mut App,
) {
    if files.is_empty() {
        return;
    }
    if import_in_progress(cx) {
        eprintln!("[import] an import is already in progress; ignoring the drop");
        return;
    }
    cx.set_global(ImportInProgress(true));
    let session = cx.new(|_| ImportSession {
        flow: ImportFlow::new(),
        state: state.clone(),
        dialog_open: false,
    });
    let step = session.update(cx, |session, _| session.flow.start(files, album_id));
    advance(session, step, window, cx);
}

/// Handles the flow's next step.
fn advance(
    session: Entity<ImportSession>,
    step: ImportStep<String>,
    window: &mut Window,
    cx: &mut App,
) {
    match step {
        ImportStep::Run(command) => run_command(session, command, window, cx),
        ImportStep::AwaitArtworkChoice => {
            let count = session.update(cx, |session, _| {
                session.dialog_open = true;
                session.flow.files_with_artwork_count()
            });
            artwork_choice::open_artwork_choice_dialog(
                count,
                window,
                cx,
                move |use_embedded, window, cx| {
                    let step = session.update(cx, |session, _| {
                        session.dialog_open = false;
                        session.flow.choose_artwork(use_embedded)
                    });
                    advance(session.clone(), step, window, cx);
                },
            );
        }
        ImportStep::AwaitArtistMapping => {
            let (unmapped, artists) = session.update(cx, |session, cx| {
                session.dialog_open = true;
                (
                    session.flow.unmapped_artists().to_vec(),
                    session.state.read(cx).data().artists.clone(),
                )
            });
            let resolve_session = session.clone();
            artist_mapping::open_artist_mapping_dialog(
                &unmapped,
                &artists,
                window,
                cx,
                move |mapping, window, cx| {
                    let step = resolve_session.update(cx, |session, _| {
                        session.dialog_open = false;
                        session.flow.map_artists(mapping)
                    });
                    advance(resolve_session.clone(), step, window, cx);
                },
                move |window, cx| {
                    let step = session.update(cx, |session, _| {
                        session.dialog_open = false;
                        session.flow.cancel_artist_mapping()
                    });
                    advance(session.clone(), step, window, cx);
                },
            );
        }
        ImportStep::Finished(result) => {
            // The flow keeps its dialog flags after a failure; make sure no
            // import dialog stays open to resubmit files already removed.
            let dialog_open = session.update(cx, |session, _| {
                std::mem::replace(&mut session.dialog_open, false)
            });
            if dialog_open {
                window.close_dialog(cx);
            }
            cx.set_global(ImportInProgress(false));
            match result {
                // The last command's `run_action` already reloaded.
                Ok(created) => eprintln!("[import] created {created} songs"),
                // The failing command's `run_action` already showed the toast.
                Err(err) => eprintln!("[import] failed: {err}"),
            }
        }
        ImportStep::Ignored => {}
    }
}

/// Runs `command` on the background executor, then feeds its outcome back.
fn run_command(
    session: Entity<ImportSession>,
    command: ImportCommand,
    window: &mut Window,
    cx: &mut App,
) {
    let state = session.read(cx).state.clone();
    match command {
        ImportCommand::UploadAndExtract { files, album_id } => {
            let task = run_action(
                &state,
                names::UPLOAD_AND_EXTRACT_METADATA,
                window,
                cx,
                move |lib| lib.upload_and_extract_metadata(&files, album_id),
            );
            feed_back(session, task, CommandOutput::Uploaded, window, cx);
        }
        ImportCommand::CreateSongs(input) => {
            let task = run_action(
                &state,
                names::CREATE_SONGS_WITH_METADATA,
                window,
                cx,
                move |lib| {
                    lib.create_songs_with_metadata(&input)
                        .map(|songs| songs.len())
                },
            );
            feed_back(session, task, CommandOutput::Created, window, cx);
        }
        ImportCommand::CleanupFiles(paths) => {
            let task = run_action(&state, names::CLEANUP_FILES, window, cx, move |lib| {
                lib.cleanup_files(&paths);
                Ok(())
            });
            feed_back(session, task, CommandOutput::CleanedUp, window, cx);
        }
    }
}

/// Awaits `task`, then hands its outcome to the flow and handles the next step.
fn feed_back<T: 'static>(
    session: Entity<ImportSession>,
    task: Task<leaks_core::Result<T>>,
    wrap: fn(Result<T, String>) -> CommandOutput<String>,
    window: &mut Window,
    cx: &mut App,
) {
    let window_handle: AnyWindowHandle = window.window_handle();
    cx.spawn(async move |cx| {
        let output = wrap(task.await.map_err(|err| err.to_string()));
        let delivered = window_handle.update(cx, |_, window, cx| {
            let step = session.update(cx, |session, _| session.flow.command_finished(output));
            advance(session, step, window, cx);
        });
        if delivered.is_err() {
            // The window is gone; nothing can show the next step.
            cx.update(|cx| cx.set_global(ImportInProgress(false)));
        }
    })
    .detach();
}

#[cfg(test)]
mod tests {
    use std::path::{Path, PathBuf};
    use std::time::Duration;

    use gpui_kit::component::WindowExt as _;
    use gpui_kit::test::{TestAppContextExt as _, TestWindowExt as _};
    use gpui_kit::{AppContext as _, TestAppContext};
    use leaks_core::domain::models::{CreateAlbumInput, CreateArtistInput, SongReadable};
    use leaks_core::library::Library;

    use super::{import_in_progress, start_import};
    use crate::test_support::TestApp;

    fn fixture(name: &str) -> PathBuf {
        Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../core/tests/fixtures")
            .join(name)
    }

    fn artist(lib: &Library, name: &str) -> i64 {
        lib.create_artist(&CreateArtistInput {
            name: name.into(),
            ..Default::default()
        })
        .unwrap()
        .id
    }

    /// An album "Red" by `artist_ids`, with `cover.png` as its artwork.
    fn album_with_artwork(lib: &Library, artist_ids: Vec<i64>) -> (i64, String) {
        let album = lib
            .create_album(&CreateAlbumInput {
                name: "Red".into(),
                artist_ids,
                ..Default::default()
            })
            .unwrap();
        let artwork = lib
            .set_album_artwork(album.id, &fixture("cover.png"))
            .unwrap();
        (album.id, artwork)
    }

    fn songs(app: &TestApp) -> Vec<SongReadable> {
        let mut songs = app.library.songs_page(100, 0).unwrap();
        songs.sort_by_key(|s| s.song.id);
        songs
    }

    fn artist_names(song: &SongReadable) -> Vec<&str> {
        song.artists.iter().map(|a| a.name.as_str()).collect()
    }

    /// Files stored in `uploads/songs`.
    fn uploaded(app: &TestApp) -> Vec<String> {
        let mut names: Vec<String> = std::fs::read_dir(app.data_dir.path().join("uploads/songs"))
            .unwrap()
            .map(|e| e.unwrap().file_name().to_string_lossy().into_owned())
            .collect();
        names.sort();
        names
    }

    fn start(cx: &mut TestAppContext, app: &TestApp, files: Vec<PathBuf>, album_id: Option<i64>) {
        cx.update_window(app.window.into(), |_, window, cx| {
            start_import(&app.state, files, album_id, window, cx);
        })
        .unwrap();
    }

    /// Waits until the import is over and no dialog is open.
    async fn finished(cx: &mut TestAppContext, app: &TestApp) {
        cx.wait_for(app.window.into(), Duration::from_secs(10), |window, cx| {
            !import_in_progress(cx) && !window.has_active_dialog(cx)
        })
        .await;
        cx.run_until_parked();
    }

    /// Waits for the dialog with the button `button` to be shown.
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

    fn click(cx: &mut TestAppContext, app: &TestApp, id: &'static str) {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("dialog").click(id, cx);
        })
        .unwrap();
        cx.run_until_parked();
    }

    fn no_notification(cx: &mut TestAppContext, app: &TestApp) {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(window.try_find("notification").is_none(), "no toast");
        })
        .unwrap();
    }

    async fn notification(cx: &mut TestAppContext, app: &TestApp) {
        cx.wait_for(app.window.into(), Duration::from_secs(5), |window, cx| {
            window.render_frame(cx);
            window.try_find("notification").is_some()
        })
        .await;
        cx.update_window(app.window.into(), |_, window, _| {
            // One toast: the failing action's (`"<ActionName>: <message>"`).
            assert_eq!(window.find_all("notification").len(), 1);
        })
        .unwrap();
    }

    /// Known artists, no album: no question, embedded artwork, a reload, no
    /// toast, and the original file untouched.
    #[gpui_kit::test]
    async fn imports_without_dialogs_when_nothing_to_ask(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, |lib| {
            artist(lib, "Artist A");
            artist(lib, "Artist B");
        });
        let original = std::fs::read(fixture("app-tagged.mp3")).unwrap();

        start(cx, &app, vec![fixture("app-tagged.mp3")], None);
        finished(cx, &app).await;

        let songs = songs(&app);
        assert_eq!(songs.len(), 1);
        assert_eq!(songs[0].song.name, "App Title");
        assert_eq!(artist_names(&songs[0]), ["Artist A", "Artist B"]);
        assert!(
            songs[0].song.artwork_path.is_some(),
            "embedded artwork used"
        );
        assert_eq!(uploaded(&app).len(), 1);
        assert!(uploaded(&app)[0].ends_with("app-tagged.mp3"));
        assert_eq!(std::fs::read(fixture("app-tagged.mp3")).unwrap(), original);
        assert_eq!(app.state.read_with(cx, |s, _| s.data().songs_count), 1);
        no_notification(cx, &app);
    }

    #[gpui_kit::test]
    async fn artwork_choice_inherit_uses_album_artwork(cx: &mut TestAppContext) {
        let mut album = (0, String::new());
        let app = TestApp::open_with(cx, |lib| {
            let ids = vec![artist(lib, "Artist A"), artist(lib, "Artist B")];
            album = album_with_artwork(lib, ids);
        });
        let (album_id, album_artwork) = album;

        start(cx, &app, vec![fixture("app-tagged.mp3")], Some(album_id));
        dialog_with(cx, &app, "inherit").await;
        assert!(
            songs(&app).is_empty(),
            "nothing is created before the choice"
        );
        click(cx, &app, "inherit");
        finished(cx, &app).await;

        let songs = songs(&app);
        assert_eq!(songs.len(), 1);
        assert_eq!(songs[0].song.album_id, Some(album_id));
        assert_eq!(songs[0].song.artwork_path.as_deref(), Some(&*album_artwork));
        no_notification(cx, &app);
    }

    #[gpui_kit::test]
    async fn artwork_choice_use_embedded(cx: &mut TestAppContext) {
        let mut album = (0, String::new());
        let app = TestApp::open_with(cx, |lib| {
            let ids = vec![artist(lib, "Artist A"), artist(lib, "Artist B")];
            album = album_with_artwork(lib, ids);
        });
        let (album_id, album_artwork) = album;

        start(cx, &app, vec![fixture("app-tagged.mp3")], Some(album_id));
        dialog_with(cx, &app, "use-embedded").await;
        click(cx, &app, "use-embedded");
        finished(cx, &app).await;

        let songs = songs(&app);
        assert_eq!(songs.len(), 1);
        let artwork = songs[0]
            .song
            .artwork_path
            .clone()
            .expect("embedded artwork");
        assert_ne!(artwork, album_artwork);
    }

    /// Unknown artists confirmed unchanged are created; the artwork question
    /// came first.
    #[gpui_kit::test]
    async fn artwork_choice_then_mapping_create_new_by_default(cx: &mut TestAppContext) {
        let mut album = (0, String::new());
        let app = TestApp::open_with(cx, |lib| {
            let zed = artist(lib, "Zed");
            album = album_with_artwork(lib, vec![zed]);
        });

        start(cx, &app, vec![fixture("app-tagged.mp3")], Some(album.0));
        dialog_with(cx, &app, "use-embedded").await;
        cx.update_window(app.window.into(), |_, window, _| {
            assert!(
                window.try_find("ok").is_none(),
                "mapping waits for the choice"
            );
        })
        .unwrap();
        click(cx, &app, "use-embedded");

        dialog_with(cx, &app, "ok").await;
        cx.update_window(app.window.into(), |_, window, _| {
            assert!(window.try_find(("artist", 0usize)).is_some());
            assert!(window.try_find(("artist", 1usize)).is_some());
            assert!(window.try_find(("artist", 2usize)).is_none());
        })
        .unwrap();
        assert!(
            songs(&app).is_empty(),
            "nothing is created before the mapping"
        );
        click(cx, &app, "ok");
        finished(cx, &app).await;

        let songs = songs(&app);
        assert_eq!(songs.len(), 1);
        assert_eq!(artist_names(&songs[0]), ["Artist A", "Artist B"]);
        let mut artists: Vec<String> = app
            .library
            .initial_data()
            .unwrap()
            .artists
            .into_iter()
            .map(|a| a.name)
            .collect();
        artists.sort();
        assert_eq!(artists, ["Artist A", "Artist B", "Zed"]);
    }

    /// Mapping "Artist A" to the existing "Zed" credits Zed and creates no
    /// "Artist A". No album: no artwork question.
    #[gpui_kit::test]
    async fn mapping_to_an_existing_artist(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, |lib| {
            artist(lib, "Zed");
        });

        start(cx, &app, vec![fixture("app-tagged.mp3")], None);
        dialog_with(cx, &app, "ok").await;
        // Row 0 is "Artist A": open its select, move from "Create new artist"
        // to the first existing artist, confirm.
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("dialog").click(("artist", 0usize), cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.press("down", cx);
            window.press("enter", cx);
        })
        .unwrap();
        cx.run_until_parked();
        click(cx, &app, "ok");
        finished(cx, &app).await;

        let songs = songs(&app);
        assert_eq!(songs.len(), 1);
        assert_eq!(artist_names(&songs[0]), ["Zed", "Artist B"]);
        let mut artists: Vec<String> = app
            .library
            .initial_data()
            .unwrap()
            .artists
            .into_iter()
            .map(|a| a.name)
            .collect();
        artists.sort();
        assert_eq!(artists, ["Artist B", "Zed"]);
    }

    /// Cancel deletes the copy of the file with unknown artists and imports
    /// the other one.
    #[gpui_kit::test]
    async fn cancel_mapping_removes_affected_files_and_imports_the_rest(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);

        start(
            cx,
            &app,
            vec![fixture("app-tagged.mp3"), fixture("clip.mp3")],
            None,
        );
        dialog_with(cx, &app, "cancel").await;
        assert_eq!(uploaded(&app).len(), 2);
        click(cx, &app, "cancel");
        finished(cx, &app).await;

        let uploaded = uploaded(&app);
        assert_eq!(uploaded.len(), 1);
        assert!(uploaded[0].ends_with("clip.mp3"));
        let songs = songs(&app);
        assert_eq!(songs.len(), 1);
        assert_eq!(songs[0].song.name, "clip.mp3");
        assert!(app.library.initial_data().unwrap().artists.is_empty());
    }

    #[gpui_kit::test]
    async fn cancel_mapping_when_every_file_is_affected(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);

        start(cx, &app, vec![fixture("app-tagged.mp3")], None);
        dialog_with(cx, &app, "cancel").await;
        click(cx, &app, "cancel");
        finished(cx, &app).await;

        assert!(uploaded(&app).is_empty());
        assert!(songs(&app).is_empty());
        no_notification(cx, &app);
    }

    /// Phase 1 fails: a toast names the action, no dialog opens, and a new
    /// import can start.
    #[gpui_kit::test]
    async fn upload_failure_shows_the_error(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);

        start(
            cx,
            &app,
            vec![PathBuf::from("/nonexistent/track.mp3")],
            None,
        );
        notification(cx, &app).await;
        finished(cx, &app).await;
        assert!(songs(&app).is_empty());

        start(cx, &app, vec![fixture("clip.mp3")], None);
        finished(cx, &app).await;
        assert_eq!(songs(&app).len(), 1, "a later import still runs");
    }

    /// Song creation fails outright after the artwork choice: every stored
    /// copy is removed, the error is shown, and no dialog stays open.
    #[gpui_kit::test]
    async fn create_failure_removes_stored_copies(cx: &mut TestAppContext) {
        let mut album = (0, String::new());
        let app = TestApp::open_with(cx, |lib| {
            let ids = vec![artist(lib, "Artist A"), artist(lib, "Artist B")];
            album = album_with_artwork(lib, ids);
        });

        start(
            cx,
            &app,
            vec![fixture("app-tagged.mp3"), fixture("app-tagged.flac")],
            Some(album.0),
        );
        dialog_with(cx, &app, "inherit").await;
        assert_eq!(uploaded(&app).len(), 2);
        // `create_songs_with_metadata` reads the settings first.
        app.library
            .with_connection(|db| db.execute("DROP TABLE settings", []))
            .unwrap();
        click(cx, &app, "inherit");
        notification(cx, &app).await;
        finished(cx, &app).await;

        assert!(uploaded(&app).is_empty());
        let songs: i64 = app
            .library
            .with_connection(|db| db.query_row("SELECT COUNT(*) FROM songs", [], |r| r.get(0)))
            .unwrap();
        assert_eq!(songs, 0);
    }

    /// A second drop while the first import waits on its dialog is ignored.
    #[gpui_kit::test]
    async fn one_import_at_a_time(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);

        start(cx, &app, vec![fixture("app-tagged.mp3")], None);
        dialog_with(cx, &app, "ok").await;
        start(cx, &app, vec![fixture("clip.mp3")], None);
        cx.run_until_parked();
        assert_eq!(uploaded(&app).len(), 1, "the second drop was ignored");

        click(cx, &app, "ok");
        finished(cx, &app).await;
        assert_eq!(songs(&app).len(), 1);

        start(cx, &app, vec![fixture("clip.mp3")], None);
        finished(cx, &app).await;
        assert_eq!(songs(&app).len(), 2, "the next drop runs");
    }
}
