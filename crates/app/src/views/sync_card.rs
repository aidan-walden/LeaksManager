//! Apple Music sync prompt card (task 7.10), shown at the bottom of the
//! sidebar as in `app-sidebar.svelte`. Port of `sync-changes-card.svelte`;
//! state machine: `crate::sync_state`.
//!
//! Sync flow: the card enters "syncing", asks the core whether Apple Music is
//! running, and if not asks "Apple Music Closed" (the kit alert dialog with
//! Electron's text). Declining fails the sync with "Apple Music must be open
//! to continue", as Electron's handler did. Accepting opens Apple Music and
//! waits, then syncs, in one background action, so an open failure reads
//! like Electron's `SyncSongsToAppleMusic` error. The core reports nothing
//! until the sync ends, so progress is an indeterminate bar.

use std::cell::RefCell;
use std::rc::Rc;

use futures_channel::oneshot;
use gpui_kit::component::{
    ActiveTheme as _, Disableable as _, StyledExt as _, WindowExt as _,
    button::{Button, ButtonVariants as _},
    progress::Progress,
    v_flex,
};
use gpui_kit::*;
use leaks_core::apple_music::{
    MUST_BE_OPEN_MESSAGE, OPEN_PROMPT_BUTTONS, OPEN_PROMPT_MESSAGE, OPEN_PROMPT_TITLE,
};
use leaks_core::domain::models::SyncResult;

use crate::actions::{error_message, names, run_action, run_query, toast_error, toast_success};
use crate::state::LibraryState;
use crate::sync_state::{SyncErrorState, SyncState};

pub struct SyncCard {
    state: Entity<LibraryState>,
    sync: SyncState,
    /// Tests only: `(enabled, has_changes)` in place of the snapshot's, so
    /// the card can be driven off macOS.
    #[cfg(test)]
    forced: Option<(bool, bool)>,
    _observe: Subscription,
}

impl SyncCard {
    pub fn new(state: Entity<LibraryState>, _window: &mut Window, cx: &mut Context<Self>) -> Self {
        // Svelte's layout `$effect`: reconfigure on every snapshot.
        let _observe = cx.observe(&state, |this, _, cx| {
            this.configure(cx);
            cx.notify();
        });
        let mut this = Self {
            state,
            sync: SyncState::new(),
            #[cfg(test)]
            forced: None,
            _observe,
        };
        this.configure(cx);
        this
    }

    pub fn sync_state(&self) -> &SyncState {
        &self.sync
    }

    fn configure(&mut self, cx: &App) {
        let data = self.state.read(cx).data();
        // The core already reads the setting as off away from macOS; check
        // the platform too so the card can never appear there.
        let enabled = data.is_mac && data.settings.import_to_apple_music;
        let has_changes = data.has_unsynced_changes;
        #[cfg(test)]
        let (enabled, has_changes) = self.forced.unwrap_or((enabled, has_changes));
        self.sync.configure(enabled, Some(has_changes));
    }

    fn dismiss(&mut self, cx: &mut Context<Self>) {
        self.sync.dismiss();
        cx.notify();
    }

    fn start_sync(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if self.sync.is_syncing {
            return;
        }
        self.sync.start_sync();
        if !self.sync.is_syncing {
            return; // sync is disabled
        }
        cx.notify();

        let running = run_query(&self.state, cx, |lib| lib.apple_music_is_running());
        cx.spawn_in(window, async move |this, cx| -> Result<()> {
            let needs_open = !running.await;
            if needs_open {
                let answer = cx.update(ask_to_open_apple_music)?;
                // A dialog closed any other way counts as Cancel.
                if !answer.await.unwrap_or(false) {
                    this.update_in(cx, |this, window, cx| {
                        let err = leaks_core::Error::msg(MUST_BE_OPEN_MESSAGE);
                        toast_error(
                            window,
                            cx,
                            error_message(names::SYNC_SONGS_TO_APPLE_MUSIC, &err),
                        );
                        this.finish(&Err(err.to_string()), window, cx);
                    })?;
                    return Ok(());
                }
            }

            let task = this.update_in(cx, |this, window, cx| {
                run_action(
                    &this.state,
                    names::SYNC_SONGS_TO_APPLE_MUSIC,
                    window,
                    cx,
                    move |lib| {
                        if needs_open {
                            lib.apple_music_open_and_wait()?;
                        }
                        lib.sync_to_apple_music()
                    },
                )
            })?;
            // On error `run_action` has already shown the error toast.
            let result = task.await.map_err(|err| err.to_string());
            this.update_in(cx, |this, window, cx| this.finish(&result, window, cx))?;
            Ok(())
        })
        .detach();
    }

    fn finish(
        &mut self,
        result: &std::result::Result<SyncResult, String>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let outcome = sync_outcome(result, now_millis());
        self.sync.finish_sync(outcome.success, outcome.error);
        match outcome.toast {
            Some(SyncToast::Success(message)) => toast_success(window, cx, message),
            Some(SyncToast::Error(message)) => toast_error(window, cx, message),
            None => {}
        }
        cx.notify();
    }
}

/// Asks "Apple Music Closed" and resolves with whether the user chose to open
/// it. The receiver errors if the dialog closes without an answer.
fn ask_to_open_apple_music(window: &mut Window, cx: &mut App) -> oneshot::Receiver<bool> {
    let (tx, rx) = oneshot::channel();
    // The alert builder re-runs, so the sender is shared and taken once.
    let tx = Rc::new(RefCell::new(Some(tx)));
    window.open_alert_dialog(cx, move |alert, _, _| {
        let (on_ok, on_cancel) = (tx.clone(), tx.clone());
        alert
            .title(OPEN_PROMPT_TITLE)
            .description(OPEN_PROMPT_MESSAGE)
            .ok_text(OPEN_PROMPT_BUTTONS[0])
            .cancel_text(OPEN_PROMPT_BUTTONS[1])
            .show_cancel(true)
            .on_ok(move |_, _, _| {
                answer(&on_ok, true);
                true
            })
            .on_cancel(move |_, _, _| {
                answer(&on_cancel, false);
                true
            })
    });
    rx
}

fn answer(tx: &Rc<RefCell<Option<oneshot::Sender<bool>>>>, value: bool) {
    if let Some(tx) = tx.borrow_mut().take() {
        tx.send(value).ok();
    }
}

fn now_millis() -> i64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0)
}

#[derive(Debug, Clone, PartialEq, Eq)]
enum SyncToast {
    Success(String),
    Error(String),
}

/// What a finished sync does to the card: `finish_sync` arguments plus the
/// toast to show (none for a failed call, whose toast `run_action` shows).
#[derive(Debug, Clone, PartialEq, Eq)]
struct SyncOutcome {
    success: bool,
    error: Option<SyncErrorState>,
    toast: Option<SyncToast>,
}

/// `handleSync`'s result handling in `sync-changes-card.svelte`.
fn sync_outcome(result: &std::result::Result<SyncResult, String>, now_ms: i64) -> SyncOutcome {
    match result {
        Err(message) => SyncOutcome {
            success: false,
            error: Some(SyncErrorState {
                message: message.clone(),
                failed_count: 0,
                total_count: 0,
                timestamp: now_ms,
            }),
            toast: None,
        },
        Ok(result) if result.failure_count == 0 => {
            let added = if result.added_count > 0 {
                format!(", {} added", result.added_count)
            } else {
                String::new()
            };
            let updated = if result.updated_count > 0 {
                format!(", {} updated", result.updated_count)
            } else {
                String::new()
            };
            SyncOutcome {
                success: true,
                error: None,
                toast: Some(SyncToast::Success(format!(
                    "Successfully synced {} songs{added}{updated}",
                    result.success_count
                ))),
            }
        }
        Ok(result) => SyncOutcome {
            success: false,
            error: Some(SyncErrorState {
                message: format!("{} songs failed to sync", result.failure_count),
                failed_count: result.failure_count,
                total_count: result.total_songs,
                timestamp: result.completed_at,
            }),
            toast: Some(SyncToast::Error(format!(
                "Sync completed with {} errors",
                result.failure_count
            ))),
        },
    }
}

impl Render for SyncCard {
    fn render(&mut self, _: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        // The sidebar footer is a row: take its width and wrap inside it.
        let root = div().id("sync-card").test_support().flex_1().min_w_0();
        if !self.sync.should_show() {
            return root;
        }
        let theme = cx.theme();
        let syncing = self.sync.is_syncing;
        let error = self.sync.last_sync_error.clone();

        let title = if error.is_some() {
            "Sync Error"
        } else {
            "Unsaved Changes"
        };
        let content = if syncing {
            v_flex()
                .gap_2()
                .child("Syncing changes to Apple Music...")
                .child(Progress::new("sync-progress").loading(true))
        } else if let Some(error) = &error {
            v_flex()
                .child(div().text_color(theme.danger).child(error.message.clone()))
                .child(
                    div()
                        .mt_2()
                        .text_sm()
                        .text_color(theme.muted_foreground)
                        .child(format!(
                            "{} of {} songs failed",
                            error.failed_count, error.total_count
                        )),
                )
        } else {
            v_flex()
                .child("You have changes that have not been synced to your music provider.")
                .child("Would you like to sync them now?")
        };
        let sync_label = if syncing {
            "Syncing..."
        } else if error.is_some() {
            "Retry Sync"
        } else {
            "Sync"
        };

        root.mb_4().child(
            v_flex()
                .w_full()
                .gap_4()
                .p_4()
                .rounded_lg()
                .border_1()
                .border_color(theme.border)
                .bg(theme.background)
                .text_color(theme.foreground)
                .shadow_sm()
                .child(div().font_semibold().child(title))
                .child(div().text_sm().child(content))
                .child(
                    v_flex()
                        .gap_2()
                        .child(
                            Button::new("sync")
                                .primary()
                                .w_full()
                                .label(sync_label)
                                .disabled(syncing)
                                .on_click(cx.listener(|this, _, window, cx| {
                                    this.start_sync(window, cx);
                                })),
                        )
                        .child(
                            Button::new("dismiss")
                                .outline()
                                .w_full()
                                .label("Dismiss")
                                .disabled(syncing)
                                .on_click(cx.listener(|this, _, _, cx| this.dismiss(cx))),
                        ),
                ),
        )
    }
}

#[cfg(test)]
mod tests {
    use std::sync::Arc;
    use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
    use std::time::Duration;

    use gpui_kit::component::WindowExt as _;
    use gpui_kit::test::{TestAppContextExt as _, TestWindowExt as _};
    use gpui_kit::{
        AppContext as _, Bounds, Entity, TestAppContext, WindowBounds, WindowHandle, WindowOptions,
        base::Root, point, px, size,
    };
    use leaks_core::apple_music::{MUST_BE_OPEN_MESSAGE, NOT_MACOS_MESSAGE, ScriptRunner};
    use leaks_core::domain::models::SyncResult;
    use leaks_core::library::Library;
    use tempfile::TempDir;

    use super::{SyncCard, SyncToast, sync_outcome};
    use crate::state::LibraryState;
    use crate::test_support::TestApp;

    fn result(total: usize, added: usize, updated: usize, failed: usize) -> SyncResult {
        SyncResult {
            total_songs: total,
            success_count: added + updated,
            failure_count: failed,
            added_count: added,
            updated_count: updated,
            results: Vec::new(),
            completed_at: 42,
        }
    }

    #[test]
    fn all_succeeded_confirms_the_counts() {
        let outcome = sync_outcome(&Ok(result(5, 2, 3, 0)), 1);
        assert!(outcome.success);
        assert_eq!(outcome.error, None);
        assert_eq!(
            outcome.toast,
            Some(SyncToast::Success(
                "Successfully synced 5 songs, 2 added, 3 updated".into()
            ))
        );
        let outcome = sync_outcome(&Ok(result(3, 0, 3, 0)), 1);
        assert_eq!(
            outcome.toast,
            Some(SyncToast::Success(
                "Successfully synced 3 songs, 3 updated".into()
            ))
        );
        let outcome = sync_outcome(&Ok(result(0, 0, 0, 0)), 1);
        assert_eq!(
            outcome.toast,
            Some(SyncToast::Success("Successfully synced 0 songs".into()))
        );
    }

    #[test]
    fn some_failed_keeps_the_prompt_with_counts() {
        let outcome = sync_outcome(&Ok(result(5, 2, 2, 1)), 1);
        assert!(!outcome.success);
        let error = outcome.error.unwrap();
        assert_eq!(error.message, "1 songs failed to sync");
        assert_eq!((error.failed_count, error.total_count), (1, 5));
        assert_eq!(error.timestamp, 42);
        assert_eq!(
            outcome.toast,
            Some(SyncToast::Error("Sync completed with 1 errors".into()))
        );
    }

    #[test]
    fn a_failed_call_keeps_the_message_and_leaves_the_toast_to_run_action() {
        let outcome = sync_outcome(&Err(MUST_BE_OPEN_MESSAGE.into()), 7);
        assert!(!outcome.success);
        let error = outcome.error.unwrap();
        assert_eq!(error.message, MUST_BE_OPEN_MESSAGE);
        assert_eq!(
            (error.failed_count, error.total_count, error.timestamp),
            (0, 0, 7)
        );
        assert_eq!(outcome.toast, None);
    }

    /// Off macOS the card never shows, even with the setting stored on and
    /// unsynced songs.
    #[cfg(not(target_os = "macos"))]
    #[gpui_kit::test]
    async fn hidden_off_macos(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);
        app.library
            .with_connection(|c| {
                c.execute("UPDATE settings SET import_to_apple_music = 1", [])?;
                c.execute(
                    "INSERT INTO songs (name, filepath, synced) VALUES ('Song', 'uploads/songs/a.mp3', 0)",
                    [],
                )
            })
            .unwrap();
        let reload = app.state.update(cx, |s, cx| s.reload(cx));
        reload.await;
        cx.run_until_parked();
        // The core reads the stored "on" as off here (and so reports no
        // unsynced changes); the unsynced song is in the snapshot.
        assert_eq!(app.state.read_with(cx, |s, _| s.data().songs_count), 1);
        assert!(
            !app.state
                .read_with(cx, |s, _| s.data().settings.import_to_apple_music)
        );
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(window.try_find("sync-card").is_some());
            assert!(window.try_find("sync").is_none(), "no Sync button");
            assert!(window.try_find("dismiss").is_none(), "no Dismiss button");
        })
        .unwrap();
    }

    /// A stub Apple Music: whether it is running, and how often it was opened.
    struct StubRunner {
        running: Arc<AtomicBool>,
        opened: Arc<AtomicUsize>,
    }

    impl ScriptRunner for StubRunner {
        fn run_script(&self, _: &str, _: &[String]) -> leaks_core::Result<String> {
            Ok(String::new())
        }
        fn is_music_running(&self) -> bool {
            self.running.load(Ordering::SeqCst)
        }
        fn open_music(&self) -> leaks_core::Result<()> {
            self.opened.fetch_add(1, Ordering::SeqCst);
            self.running.store(true, Ordering::SeqCst);
            Ok(())
        }
    }

    struct CardApp {
        window: WindowHandle<Root>,
        card: Entity<SyncCard>,
        running: Arc<AtomicBool>,
        opened: Arc<AtomicUsize>,
        _data_dir: TempDir,
    }

    /// A window hosting only the card, over a library whose Apple Music is
    /// stubbed, with sync forced on and unsynced changes.
    fn open_card(cx: &mut TestAppContext) -> CardApp {
        let data_dir = tempfile::tempdir().unwrap();
        let running = Arc::new(AtomicBool::new(false));
        let opened = Arc::new(AtomicUsize::new(0));
        let library = Library::open(data_dir.path())
            .unwrap()
            .with_runner(Box::new(StubRunner {
                running: running.clone(),
                opened: opened.clone(),
            }));
        let state_value = LibraryState::load(Arc::new(library)).unwrap();
        let (window, card) = cx.update(|cx| {
            gpui_kit::init(cx);
            cx.set_reduce_motion(true);
            let state = cx.new(|_| state_value);
            let (window, card) = gpui_kit::open_window(
                WindowOptions {
                    window_bounds: Some(WindowBounds::Windowed(Bounds {
                        origin: point(px(0.), px(0.)),
                        size: size(px(600.), px(800.)),
                    })),
                    ..Default::default()
                },
                cx,
                move |window, cx| {
                    cx.new(|cx| {
                        let mut card = SyncCard::new(state, window, cx);
                        card.forced = Some((true, true));
                        card.configure(cx);
                        card
                    })
                },
            )
            .unwrap();
            (window.downcast::<Root>().unwrap(), card)
        });
        CardApp {
            window,
            card,
            running,
            opened,
            _data_dir: data_dir,
        }
    }

    fn click(
        app: &CardApp,
        cx: &mut TestAppContext,
        scope: Option<&'static str>,
        id: &'static str,
    ) {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            match scope {
                Some(scope) => window.within(scope).click(id, cx),
                None => window.click(id, cx),
            }
        })
        .unwrap();
        cx.run_until_parked();
    }

    fn assert_buttons(app: &CardApp, cx: &mut TestAppContext, label: &str, disabled: bool) {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            let sync = window.within("sync-card").find("sync");
            assert_eq!(sync.label(), Some(label));
            assert_eq!(sync.disabled() == Some(true), disabled, "Sync disabled");
            let dismiss = window.within("sync-card").find("dismiss");
            assert_eq!(
                dismiss.disabled() == Some(true),
                disabled,
                "Dismiss disabled"
            );
            assert_eq!(
                window.try_find("sync-progress").is_some(),
                disabled,
                "progress only while syncing"
            );
        })
        .unwrap();
    }

    async fn wait_alert(app: &CardApp, cx: &mut TestAppContext) {
        cx.wait_for(app.window.into(), Duration::from_secs(5), |window, cx| {
            window.has_active_dialog(cx)
        })
        .await;
    }

    async fn wait_not_syncing(app: &CardApp, cx: &mut TestAppContext) {
        let card = app.card.clone();
        cx.wait_for(app.window.into(), Duration::from_secs(5), move |_, cx| {
            !card.read(cx).sync_state().is_syncing
        })
        .await;
    }

    fn error_message(app: &CardApp, cx: &mut TestAppContext) -> Option<String> {
        app.card.read_with(cx, |card, _| {
            card.sync_state()
                .last_sync_error
                .as_ref()
                .map(|e| e.message.clone())
        })
    }

    /// Idle → Sync → "Apple Music Closed" (actions disabled, progress shown)
    /// → Cancel → error "must be open" with Retry Sync → Retry → Open Apple
    /// Music → opened, then the core sync (which fails off macOS) → error.
    #[gpui_kit::test]
    async fn sync_asks_to_open_apple_music_and_reports_errors(cx: &mut TestAppContext) {
        let app = open_card(cx);
        assert_buttons(&app, cx, "Sync", false);

        click(&app, cx, Some("sync-card"), "sync");
        wait_alert(&app, cx).await;
        assert!(app.card.read_with(cx, |c, _| c.sync_state().is_syncing));
        assert_buttons(&app, cx, "Syncing...", true);

        click(&app, cx, Some("dialog"), "cancel");
        wait_not_syncing(&app, cx).await;
        assert_eq!(
            error_message(&app, cx).as_deref(),
            Some(MUST_BE_OPEN_MESSAGE)
        );
        assert_eq!(app.opened.load(Ordering::SeqCst), 0, "not opened");
        cx.update_window(app.window.into(), |_, window, cx| {
            assert!(!window.has_active_dialog(cx));
            assert!(window.try_find("notification").is_some(), "error toast");
        })
        .unwrap();
        assert_buttons(&app, cx, "Retry Sync", false);

        click(&app, cx, Some("sync-card"), "sync");
        wait_alert(&app, cx).await;
        click(&app, cx, Some("dialog"), "ok");
        wait_not_syncing(&app, cx).await;
        assert_eq!(app.opened.load(Ordering::SeqCst), 1, "Apple Music opened");
        // Off macOS the core refuses to sync; on a Mac this would sync.
        #[cfg(not(target_os = "macos"))]
        assert_eq!(error_message(&app, cx).as_deref(), Some(NOT_MACOS_MESSAGE));
        assert_buttons(&app, cx, "Retry Sync", false);
    }

    /// Escape on the prompt counts as Cancel, so the card never stays stuck
    /// in "Syncing...".
    #[gpui_kit::test]
    async fn escape_on_the_prompt_cancels(cx: &mut TestAppContext) {
        let app = open_card(cx);
        click(&app, cx, Some("sync-card"), "sync");
        wait_alert(&app, cx).await;
        cx.update_window(app.window.into(), |_, window, cx| {
            window.press("escape", cx)
        })
        .unwrap();
        cx.run_until_parked();
        wait_not_syncing(&app, cx).await;
        assert_eq!(
            error_message(&app, cx).as_deref(),
            Some(MUST_BE_OPEN_MESSAGE)
        );
        assert_eq!(app.opened.load(Ordering::SeqCst), 0);
    }

    /// With Apple Music running there is no prompt: straight to the sync.
    #[gpui_kit::test]
    async fn no_prompt_when_apple_music_runs(cx: &mut TestAppContext) {
        let app = open_card(cx);
        app.running.store(true, Ordering::SeqCst);
        click(&app, cx, Some("sync-card"), "sync");
        wait_not_syncing(&app, cx).await;
        cx.update_window(app.window.into(), |_, window, cx| {
            assert!(!window.has_active_dialog(cx), "no prompt");
        })
        .unwrap();
        assert_eq!(app.opened.load(Ordering::SeqCst), 0);
        #[cfg(not(target_os = "macos"))]
        assert_eq!(error_message(&app, cx).as_deref(), Some(NOT_MACOS_MESSAGE));
    }

    fn finish_with(app: &CardApp, cx: &mut TestAppContext, result: SyncResult) {
        let card = app.card.clone();
        cx.update_window(app.window.into(), move |_, window, cx| {
            card.update(cx, |card, cx| {
                card.sync.start_sync();
                card.finish(&Ok(result), window, cx);
            });
        })
        .unwrap();
        cx.run_until_parked();
    }

    /// All succeeded: a confirmation toast and the card disappears.
    #[gpui_kit::test]
    async fn all_succeeded_hides_the_card(cx: &mut TestAppContext) {
        let app = open_card(cx);
        finish_with(&app, cx, result(5, 2, 3, 0));
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(window.try_find("notification").is_some(), "confirmation");
            assert!(window.try_find("sync").is_none(), "card hidden");
        })
        .unwrap();
    }

    /// Some failed: the card stays with "1 of 5 songs failed" and Retry Sync.
    #[gpui_kit::test]
    async fn some_failed_offers_retry(cx: &mut TestAppContext) {
        let app = open_card(cx);
        finish_with(&app, cx, result(5, 2, 2, 1));
        let counts = app.card.read_with(cx, |c, _| {
            let e = c.sync_state().last_sync_error.clone().unwrap();
            (e.failed_count, e.total_count)
        });
        assert_eq!(counts, (1, 5));
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(window.try_find("notification").is_some(), "error toast");
        })
        .unwrap();
        assert_buttons(&app, cx, "Retry Sync", false);
    }

    /// Dismiss hides the card; a later snapshot (an edit) keeps it hidden.
    #[gpui_kit::test]
    async fn dismiss_hides_until_next_sync(cx: &mut TestAppContext) {
        let app = open_card(cx);
        click(&app, cx, Some("sync-card"), "dismiss");
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(window.try_find("sync").is_none(), "hidden after Dismiss");
        })
        .unwrap();
        let state = app.card.read_with(cx, |c, _| c.state.clone());
        let reload = state.update(cx, |s, cx| s.reload(cx));
        reload.await;
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(
                window.try_find("sync").is_none(),
                "still hidden after a reload"
            );
        })
        .unwrap();
    }
}
