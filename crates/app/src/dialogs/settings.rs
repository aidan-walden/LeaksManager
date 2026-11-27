//! Settings dialog (task 6.4). Port of `settings-dialog.svelte`: three
//! options, the Apple Music one disabled with a note away from macOS, and
//! "Save changes", which persists, confirms with a toast and closes.
//!
//! One deliberate difference from Svelte: off macOS the (disabled) Apple
//! Music option is not sent at all, so saving there never overwrites a value
//! stored on a Mac. Svelte sent the displayed `false`.

use gpui_kit::component::{
    ActiveTheme as _, Disableable as _, WindowExt as _,
    button::{Button, ButtonVariants as _},
    checkbox::Checkbox,
    dialog::DialogFooter,
    tooltip::Tooltip,
    v_flex,
};
use gpui_kit::prelude::FluentBuilder as _;
use gpui_kit::*;
use leaks_core::domain::models::UpdateSettingsInput;

use crate::actions::{names, run_action, toast_success};
use crate::state::LibraryState;

/// Opens the settings dialog. Called by the shell's "Settings" entry.
pub fn open_settings_dialog(state: Entity<LibraryState>, window: &mut Window, cx: &mut App) {
    // The dialog builder re-runs, so the form state lives in entities made
    // before `open_dialog`.
    let form = cx.new(|cx| SettingsForm::new(state, cx));
    let footer = cx.new(|cx| SettingsFooter::new(form.clone(), cx));
    window.open_dialog(cx, move |dialog, _, _| {
        dialog
            .title("Settings")
            .w(px(425.))
            .child(form.clone())
            .footer(footer.clone())
    });
}

pub struct SettingsForm {
    state: Entity<LibraryState>,
    is_mac: bool,
    clear_track_number: bool,
    auto_make_singles: bool,
    import_to_apple_music: bool,
    is_submitting: bool,
}

impl SettingsForm {
    fn new(state: Entity<LibraryState>, cx: &App) -> Self {
        let data = state.read(cx).data();
        let settings = &data.settings;
        Self {
            is_mac: data.is_mac,
            clear_track_number: settings.clear_track_number_on_upload,
            auto_make_singles: settings.automatically_make_singles,
            import_to_apple_music: settings.import_to_apple_music,
            is_submitting: false,
            state,
        }
    }

    /// The update sent on save. The Apple Music option is left out off macOS
    /// (it is disabled there and reads as off).
    fn input(&self) -> UpdateSettingsInput {
        UpdateSettingsInput {
            clear_track_number_on_upload: Some(self.clear_track_number),
            automatically_make_singles: Some(self.auto_make_singles),
            import_to_apple_music: self.is_mac.then_some(self.import_to_apple_music),
        }
    }

    fn save(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if self.is_submitting {
            return;
        }
        self.is_submitting = true;
        cx.notify();
        let input = self.input();
        let task = run_action(
            &self.state,
            names::UPDATE_SETTINGS,
            window,
            cx,
            move |lib| lib.update_settings(&input),
        );
        cx.spawn_in(window, async move |this, cx| {
            // `run_action` has already shown the error toast and reloaded.
            let saved = task.await.is_ok();
            this.update_in(cx, |this, window, cx| {
                this.is_submitting = false;
                cx.notify();
                if saved {
                    toast_success(window, cx, "Settings saved successfully");
                    window.close_dialog(cx);
                }
            })
            .ok();
        })
        .detach();
    }
}

impl Render for SettingsForm {
    fn render(&mut self, _: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let muted = cx.theme().muted_foreground;
        v_flex()
            .gap_4()
            .py_4()
            .child(
                Checkbox::new("clear-track-num")
                    .checked(self.clear_track_number)
                    .label("Clear track number on newly uploaded songs")
                    .on_click(cx.listener(|this, checked: &bool, _, cx| {
                        this.clear_track_number = *checked;
                        cx.notify();
                    })),
            )
            .child(
                Checkbox::new("auto-make-singles")
                    .checked(self.auto_make_singles)
                    .label("Automatically make songs with no album into singles")
                    .on_click(cx.listener(|this, checked: &bool, _, cx| {
                        this.auto_make_singles = *checked;
                        cx.notify();
                    })),
            )
            .child(
                v_flex()
                    .id("import-to-apple-music-row")
                    .gap_1()
                    .tooltip(|window, cx| {
                        Tooltip::new("Requires executing commands automatically in the terminal")
                            .build(window, cx)
                    })
                    .child(
                        Checkbox::new("import-to-apple-music")
                            .checked(self.import_to_apple_music)
                            .disabled(!self.is_mac)
                            .label("Import songs to Apple Music via AppleScript")
                            .on_click(cx.listener(|this, checked: &bool, _, cx| {
                                this.import_to_apple_music = *checked;
                                cx.notify();
                            })),
                    )
                    .when(!self.is_mac, |row| {
                        row.child(
                            div()
                                .pl_6()
                                .text_sm()
                                .text_color(muted)
                                .child("This setting is only available on macOS."),
                        )
                    }),
            )
    }
}

/// The footer is its own view observing the form, so its busy state stays
/// current when the dialog builder does not re-run.
pub struct SettingsFooter {
    form: Entity<SettingsForm>,
    _observe: Subscription,
}

impl SettingsFooter {
    fn new(form: Entity<SettingsForm>, cx: &mut Context<Self>) -> Self {
        let _observe = cx.observe(&form, |_, _, cx| cx.notify());
        Self { form, _observe }
    }
}

impl Render for SettingsFooter {
    fn render(&mut self, _: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let busy = self.form.read(cx).is_submitting;
        let form = self.form.clone();
        DialogFooter::new().child(
            Button::new("save")
                .primary()
                .label("Save changes")
                .loading(busy)
                .disabled(busy)
                .on_click(move |_, window, cx| {
                    form.update(cx, |form, cx| form.save(window, cx));
                }),
        )
    }
}

#[cfg(test)]
mod tests {
    use std::time::Duration;

    use gpui_kit::component::WindowExt as _;
    use gpui_kit::test::{TestAppContextExt as _, TestWindowExt as _};
    use gpui_kit::{AppContext as _, TestAppContext};
    use leaks_core::domain::models::UpdateSettingsInput;
    use leaks_core::library::Library;

    use crate::test_support::TestApp;

    fn open_dialog(app: &TestApp, cx: &mut TestAppContext) {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("sidebar").click("1-0-0", cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, cx| {
            assert!(window.has_active_dialog(cx), "Settings opens the dialog");
        })
        .unwrap();
    }

    /// Ticking "make singles" and saving persists it (a reopened library
    /// reads it), confirms with a toast, closes the dialog, and leaves the
    /// other stored option as it was.
    #[gpui_kit::test]
    async fn save_persists_confirms_and_closes(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, |lib| {
            lib.update_settings(&UpdateSettingsInput {
                clear_track_number_on_upload: Some(true),
                ..Default::default()
            })
            .unwrap();
        });
        open_dialog(&app, cx);

        cx.update_window(app.window.into(), |_, window, cx| {
            let mut dialog = window.within("dialog");
            dialog.click("auto-make-singles", cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, cx| {
            window.within("dialog").click("save", cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(5), |window, cx| {
            !window.has_active_dialog(cx) && window.try_find("notification").is_some()
        })
        .await;

        let snapshot = app
            .state
            .read_with(cx, |s, _| s.data().settings.automatically_make_singles);
        assert!(snapshot, "the snapshot reloaded with the new value");

        let reopened = Library::open(app.data_dir.path()).expect("reopen library");
        let settings = reopened.initial_data().unwrap().settings;
        assert!(settings.automatically_make_singles, "persisted");
        assert!(
            settings.clear_track_number_on_upload,
            "the untouched option keeps its stored value"
        );
    }

    /// On a library that never stored settings, a save takes effect.
    #[gpui_kit::test]
    async fn save_on_a_fresh_library(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);
        app.library
            .with_connection(|c| c.execute("DELETE FROM settings", []))
            .unwrap();
        open_dialog(&app, cx);
        cx.update_window(app.window.into(), |_, window, cx| {
            window.within("dialog").click("clear-track-num", cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, cx| {
            window.within("dialog").click("save", cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(5), |window, cx| {
            !window.has_active_dialog(cx)
        })
        .await;
        let reopened = Library::open(app.data_dir.path()).expect("reopen library");
        assert!(
            reopened
                .initial_data()
                .unwrap()
                .settings
                .clear_track_number_on_upload
        );
    }

    /// Off macOS the Apple Music option is disabled, shows the note, and a
    /// save does not overwrite the value stored in the database.
    #[cfg(not(target_os = "macos"))]
    #[gpui_kit::test]
    async fn apple_music_option_is_disabled_off_macos(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);
        app.library
            .with_connection(|c| c.execute("UPDATE settings SET import_to_apple_music = 1", []))
            .unwrap();
        open_dialog(&app, cx);
        cx.update_window(app.window.into(), |_, window, cx| {
            let mut dialog = window.within("dialog");
            assert_eq!(
                dialog.find("import-to-apple-music").disabled(),
                Some(true),
                "disabled off macOS"
            );
            assert_ne!(dialog.find("clear-track-num").disabled(), Some(true));
            dialog.click("clear-track-num", cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, cx| {
            window.within("dialog").click("save", cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(5), |window, cx| {
            !window.has_active_dialog(cx)
        })
        .await;
        let stored: i64 = app
            .library
            .with_connection(|c| {
                c.query_row(
                    "SELECT import_to_apple_music FROM settings WHERE id = 1",
                    [],
                    |r| r.get(0),
                )
            })
            .unwrap();
        assert_eq!(stored, 1, "the stored Apple Music value is not overwritten");
        let reopened = Library::open(app.data_dir.path()).expect("reopen library");
        assert!(
            reopened
                .initial_data()
                .unwrap()
                .settings
                .clear_track_number_on_upload,
            "the save ran"
        );
    }
}
