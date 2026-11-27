//! The action helper: the one way the UI calls the core (design decision 4).
//! It replaces `ipc-actions.svelte.ts` and `RuntimeErrorNotifier`.
//!
//! [`run_action`] runs a core call on the background executor, then on the
//! main thread: on error pushes the toast `"<ActionName>: <message>"` (the
//! text the Svelte app showed), always reloads the [`LibraryState`] snapshot,
//! and finally resolves the returned task with the core result, so a dialog
//! can stay open on failure.
//!
//! ```ignore
//! let task = run_action(&state, names::CREATE_ARTIST, window, cx, move |lib| {
//!     lib.create_artist(&input)
//! });
//! // optional: cx.spawn(async move |_, _| { let result = task.await; .. })
//! ```
//!
//! The work, toast and reload happen even if the returned task is dropped.

use futures_channel::oneshot;
use gpui_kit::component::{WindowExt as _, notification::Notification};
use gpui_kit::{App, Entity, SharedString, Task, Window};
use leaks_core::library::Library;

use crate::state::LibraryState;

/// Action names, as the Svelte app's `ipcActions` named them in error toasts
/// (`"<name>: <message>"`). Use these instead of inventing new strings.
pub mod names {
    pub const CREATE_ARTIST: &str = "CreateArtist";
    pub const CREATE_ALBUM: &str = "CreateAlbum";
    pub const UPDATE_ALBUM: &str = "UpdateAlbum";
    pub const DELETE_ALBUM: &str = "DeleteAlbum";
    pub const UPLOAD_ALBUM_ART: &str = "UploadAlbumArt";
    pub const UPDATE_SONG: &str = "UpdateSong";
    pub const DELETE_SONG: &str = "DeleteSong";
    pub const GET_SONGS_READABLE: &str = "GetSongsReadable";
    pub const GET_SONGS_COUNT: &str = "GetSongsCount";
    pub const CREATE_PRODUCER_WITH_ALIASES: &str = "CreateProducerWithAliases";
    pub const UPDATE_PRODUCER_WITH_ALIASES: &str = "UpdateProducerWithAliases";
    pub const DELETE_PRODUCER: &str = "DeleteProducer";
    pub const UPDATE_SETTINGS: &str = "UpdateSettings";
    pub const CLEANUP_FILES: &str = "CleanupFiles";
    pub const SHOW_IN_FILE_EXPLORER: &str = "ShowInFileExplorer";
    pub const WRITE_SONG_METADATA: &str = "WriteSongMetadata";
    pub const WRITE_ALBUM_METADATA: &str = "WriteAlbumMetadata";
    pub const WRITE_PRODUCER_METADATA: &str = "WriteProducerMetadata";
    pub const UPLOAD_AND_EXTRACT_METADATA: &str = "UploadAndExtractMetadata";
    pub const CREATE_SONGS_WITH_METADATA: &str = "CreateSongsWithMetadata";
    pub const SYNC_SONGS_TO_APPLE_MUSIC: &str = "SyncSongsToAppleMusic";
}

/// The toast text for a failed action: `"<name>: <message>"`.
pub fn error_message(name: &str, err: &leaks_core::Error) -> String {
    let message = err.to_string();
    let message = if message.trim().is_empty() {
        "Unknown runtime error".to_string()
    } else {
        message
    };
    format!("{name}: {message}")
}

/// Runs `work` against the library on the background executor. Afterwards,
/// on the main thread: on error pushes an error toast naming the action into
/// `window`; always reloads `state`; then resolves the returned task with the
/// result. See the module docs.
pub fn run_action<T, F>(
    state: &Entity<LibraryState>,
    name: &'static str,
    window: &mut Window,
    cx: &mut App,
    work: F,
) -> Task<leaks_core::Result<T>>
where
    T: Send + 'static,
    F: FnOnce(&Library) -> leaks_core::Result<T> + Send + 'static,
{
    let library = state.read(cx).library().clone();
    let state = state.clone();
    let window_handle = window.window_handle();
    let (result_tx, result_rx) = oneshot::channel();

    cx.spawn(async move |cx| {
        let result = cx
            .background_executor()
            .spawn(async move { work(&library) })
            .await;
        if let Err(err) = &result {
            let message = error_message(name, err);
            eprintln!("[action] {message}");
            window_handle
                .update(cx, |_, window, cx| toast_error(window, cx, message))
                .ok();
        }
        let reload = state.update(cx, |state, cx| state.reload(cx));
        reload.await;
        result_tx.send(result).ok();
    })
    .detach();

    cx.background_executor().spawn(async move {
        result_rx
            .await
            .unwrap_or_else(|_| Err(leaks_core::Error::msg(format!("{name} was cancelled"))))
    })
}

/// Runs a read-only core call on the background executor: no toast, no
/// reload. For queries such as `apple_music_is_running`. Await or detach the
/// task; dropping it cancels the delivery (the call itself still runs).
pub fn run_query<T, F>(state: &Entity<LibraryState>, cx: &mut App, work: F) -> Task<T>
where
    T: Send + 'static,
    F: FnOnce(&Library) -> T + Send + 'static,
{
    let library = state.read(cx).library().clone();
    cx.background_executor()
        .spawn(async move { work(&library) })
}

/// Pushes a success toast (Svelte's `toast.success`).
pub fn toast_success(window: &mut Window, cx: &mut App, message: impl Into<SharedString>) {
    window.push_notification(Notification::success(message), cx);
}

/// Pushes an error toast (Svelte's `toast.error`).
pub fn toast_error(window: &mut Window, cx: &mut App, message: impl Into<SharedString>) {
    window.push_notification(Notification::error(message), cx);
}

#[cfg(test)]
mod tests {
    use std::time::Duration;

    use gpui_kit::test::{TestAppContextExt as _, TestWindowExt as _};
    use gpui_kit::{AppContext as _, TestAppContext};
    use leaks_core::domain::models::CreateArtistInput;

    use super::{names, run_action};
    use crate::test_support::TestApp;

    /// A failing action shows a toast naming the action, still reloads the
    /// snapshot (the closure changed the database before failing), and hands
    /// the error back to the caller.
    #[gpui_kit::test]
    async fn failing_action_notifies_and_still_reloads(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);
        assert!(app.state.read_with(cx, |s, _| s.data().artists.is_empty()));

        let task = cx
            .update_window(app.window.into(), |_, window, cx| {
                run_action(&app.state, names::CREATE_ARTIST, window, cx, |lib| {
                    lib.create_artist(&CreateArtistInput {
                        name: "Ada".into(),
                        ..Default::default()
                    })?;
                    Err::<(), _>(leaks_core::Error::msg("duplicate alias \"Ada\""))
                })
            })
            .unwrap();
        let result = task.await;
        assert_eq!(
            result.unwrap_err().to_string(),
            "duplicate alias \"Ada\"",
            "the caller gets the core error"
        );

        cx.wait_for(app.window.into(), Duration::from_secs(5), |window, _| {
            window.try_find("notification").is_some()
        })
        .await;
        let artists: Vec<String> = app.state.read_with(cx, |s, _| {
            s.data().artists.iter().map(|a| a.name.clone()).collect()
        });
        assert_eq!(artists, ["Ada"], "the snapshot reloaded after the failure");
    }

    #[gpui_kit::test]
    async fn successful_action_reloads_without_a_toast(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);
        let task = cx
            .update_window(app.window.into(), |_, window, cx| {
                run_action(&app.state, names::CREATE_ARTIST, window, cx, |lib| {
                    lib.create_artist(&CreateArtistInput {
                        name: "Bea".into(),
                        ..Default::default()
                    })
                })
            })
            .unwrap();
        let artist = task.await.unwrap();
        assert_eq!(artist.name, "Bea");
        cx.run_until_parked();
        assert_eq!(app.state.read_with(cx, |s, _| s.data().artists.len()), 1);
        cx.update_window(app.window.into(), |_, window, _| {
            assert!(window.try_find("notification").is_none());
        })
        .unwrap();
    }

    #[test]
    fn error_message_names_the_action() {
        let err = leaks_core::Error::msg("song 9 not found");
        assert_eq!(
            super::error_message(names::DELETE_SONG, &err),
            "DeleteSong: song 9 not found"
        );
        assert_eq!(
            super::error_message(names::DELETE_SONG, &leaks_core::Error::msg(" ")),
            "DeleteSong: Unknown runtime error"
        );
    }
}
