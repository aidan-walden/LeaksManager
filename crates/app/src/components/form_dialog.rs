//! Reusable form dialog. Port of `forms/create-card.svelte`: a title, the
//! form on a "Metadata" tab plus an optional artwork tab, Cancel and a submit
//! button (default "Create"), everything disabled while the submit runs; on
//! failure the dialog stays open with the user's input (the action helper
//! already showed the error and reloaded), on success it closes.
//!
//! Implement [`FormFields`] for your form's state and open it with
//! [`FormDialog::open`]:
//!
//! ```ignore
//! struct ArtistForm { name: Entity<InputState>, state: Entity<LibraryState> }
//!
//! impl FormFields for ArtistForm {
//!     fn render_fields(&mut self, busy: bool, _: &mut Window, _: &mut Context<FormDialog<Self>>) -> AnyElement {
//!         v_flex().gap_2().child(Label::new("Name")).child(Input::new(&self.name).disabled(busy)).into_any_element()
//!     }
//!     fn submit(&mut self, window: &mut Window, cx: &mut Context<FormDialog<Self>>) -> Submit {
//!         let name = self.name.read(cx).value().trim().to_string();
//!         if name.is_empty() { return Submit::Abort; }
//!         let task = run_action(&self.state, names::CREATE_ARTIST, window, cx, move |lib| {
//!             lib.create_artist(&CreateArtistInput { name, ..Default::default() })
//!         });
//!         Submit::run(task)
//!     }
//! }
//!
//! FormDialog::open(FormDialogOptions::new("Create Artist"), window, cx, |window, cx| ArtistForm::new(state, window, cx));
//! ```
//!
//! Callbacks inside `render_fields` get a `Context<FormDialog<Self>>`, so
//! `cx.listener(|dialog, ev, window, cx| dialog.fields.x = ..)` reaches your
//! state through `dialog.fields`.

use gpui_kit::component::{
    Disableable as _, WindowExt as _,
    button::{Button, ButtonVariants as _},
    dialog::DialogFooter,
    scroll::ScrollableElement as _,
    tab::{Tab, TabBar},
    v_flex,
};
use gpui_kit::prelude::FluentBuilder as _;
use gpui_kit::*;
use std::future::Future;
use std::pin::Pin;

/// What a submit does.
pub enum Submit {
    /// Validation failed: stay open, never busy. Show your own message.
    Abort,
    /// Nothing to run (e.g. nothing changed): close now.
    Done,
    /// Await this; the dialog is busy until it resolves. `Ok` closes the
    /// dialog; `Err` keeps it open. The error must already have been shown
    /// (`run_action` does that); the dialog does not show it again. Build it
    /// with [`Submit::run`].
    Run(Pin<Box<dyn Future<Output = Result<(), String>>>>),
}

impl Submit {
    /// Awaits a `run_action` task, or any future returning a `Result` (e.g. a
    /// `cx.spawn_in` task chaining several actions, which can return
    /// `gpui_kit::Result<()>` and use `?` on both core and window errors),
    /// discarding its success value.
    pub fn run<T: 'static, E: std::fmt::Display + 'static>(
        fut: impl Future<Output = Result<T, E>> + 'static,
    ) -> Self {
        Submit::Run(Box::pin(async move {
            fut.await.map(|_| ()).map_err(|err| err.to_string())
        }))
    }
}

/// A form shown inside a [`FormDialog`].
pub trait FormFields: Sized + 'static {
    /// The "Metadata" tab (or the whole body without an artwork tab).
    /// Disable every input while `busy`.
    fn render_fields(
        &mut self,
        busy: bool,
        window: &mut Window,
        cx: &mut Context<FormDialog<Self>>,
    ) -> AnyElement;

    /// The artwork tab body. Only called when the options name an artwork tab.
    fn render_artwork(
        &mut self,
        _busy: bool,
        _window: &mut Window,
        _cx: &mut Context<FormDialog<Self>>,
    ) -> AnyElement {
        div().into_any_element()
    }

    /// Called on the submit button. See [`Submit`].
    fn submit(&mut self, window: &mut Window, cx: &mut Context<FormDialog<Self>>) -> Submit;
}

#[derive(Debug, Clone)]
pub struct FormDialogOptions {
    pub title: SharedString,
    /// Default "Create".
    pub submit_label: SharedString,
    /// Label of the optional second tab (e.g. "Album Art").
    pub artwork_tab: Option<SharedString>,
    pub width: Pixels,
}

impl FormDialogOptions {
    pub fn new(title: impl Into<SharedString>) -> Self {
        Self {
            title: title.into(),
            submit_label: "Create".into(),
            artwork_tab: None,
            width: px(512.),
        }
    }

    pub fn submit_label(mut self, label: impl Into<SharedString>) -> Self {
        self.submit_label = label.into();
        self
    }

    pub fn artwork_tab(mut self, label: impl Into<SharedString>) -> Self {
        self.artwork_tab = Some(label.into());
        self
    }

    pub fn width(mut self, width: Pixels) -> Self {
        self.width = width;
        self
    }
}

/// Body height of the dialog, as in the web app (450 px min and max).
const BODY_HEIGHT: f32 = 450.;

pub struct FormDialog<F: FormFields> {
    /// Your form state.
    pub fields: F,
    options: FormDialogOptions,
    busy: bool,
    tab: usize,
    /// Set once the dialog has been dismissed, so a late success does not
    /// close whatever dialog is on top by then.
    closed: bool,
}

impl<F: FormFields> FormDialog<F> {
    /// Builds the form state, then opens the dialog. Test ids: the dialog is
    /// `"dialog"`, its buttons `"cancel"` and `"submit"`, the tabs
    /// `"form-tabs"` (tab buttons `0usize`, `1usize`).
    pub fn open(
        options: FormDialogOptions,
        window: &mut Window,
        cx: &mut App,
        build: impl FnOnce(&mut Window, &mut Context<Self>) -> F,
    ) -> Entity<Self> {
        let width = options.width;
        let title = options.title.clone();
        let form = cx.new(|cx| Self {
            fields: build(window, cx),
            options,
            busy: false,
            tab: 0,
            closed: false,
        });
        let footer = cx.new(|cx| FormDialogFooter::new(form.clone(), cx));
        let dialog_form = form.clone();
        // The builder re-runs whenever the dialog layer rebuilds, so all state
        // lives in the entities created above.
        window.open_dialog(cx, move |dialog, _, cx| {
            let busy = dialog_form.read(cx).busy;
            let on_close_form = dialog_form.clone();
            dialog
                .title(title.clone())
                .w(width)
                .close_button(false)
                .overlay_closable(false)
                .keyboard(!busy)
                .on_close(move |_, _, cx| {
                    on_close_form.update(cx, |form, _| form.closed = true);
                })
                .child(dialog_form.clone())
                .footer(footer.clone())
        });
        form
    }

    pub fn is_busy(&self) -> bool {
        self.busy
    }

    pub fn options(&self) -> &FormDialogOptions {
        &self.options
    }

    /// Runs the submit (the submit button calls this).
    pub fn submit(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if self.busy {
            return;
        }
        match self.fields.submit(window, cx) {
            Submit::Abort => {}
            Submit::Done => self.close(window, cx),
            Submit::Run(task) => {
                self.busy = true;
                cx.notify();
                cx.spawn_in(window, async move |this, cx| {
                    let result = task.await;
                    this.update_in(cx, |this, window, cx| {
                        this.busy = false;
                        cx.notify();
                        match result {
                            Ok(()) => this.close(window, cx),
                            Err(err) => eprintln!("[form-dialog] submit failed: {err}"),
                        }
                    })
                    .ok();
                })
                .detach();
            }
        }
    }

    fn close(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if !self.closed {
            self.closed = true;
            window.close_dialog(cx);
        }
    }
}

impl<F: FormFields> Render for FormDialog<F> {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let busy = self.busy;
        let body = if self.options.artwork_tab.is_some() && self.tab == 1 {
            self.fields.render_artwork(busy, window, cx)
        } else {
            self.fields.render_fields(busy, window, cx)
        };
        let body = div()
            .id("form-body")
            .size_full()
            .pt_4()
            .px_0p5()
            .overflow_y_scrollbar()
            .child(body);

        v_flex()
            .id("form-dialog")
            .test_support()
            .w_full()
            .h(px(BODY_HEIGHT))
            .gap_2()
            .when_some(self.options.artwork_tab.clone(), |el, artwork_tab| {
                el.child(
                    TabBar::new("form-tabs")
                        .selected_index(self.tab)
                        .child(Tab::new().label("Metadata").disabled(busy))
                        .child(Tab::new().label(artwork_tab).disabled(busy))
                        .on_click(cx.listener(|this, ix: &usize, _, cx| {
                            if !this.busy {
                                this.tab = *ix;
                                cx.notify();
                            }
                        })),
                )
            })
            .child(div().flex_1().min_h_0().child(body))
    }
}

/// The footer is its own view observing the form, so it re-renders when
/// `busy` changes (the dialog builder is not re-run on entity notifications).
struct FormDialogFooter<F: FormFields> {
    form: Entity<FormDialog<F>>,
    _observe: Subscription,
}

impl<F: FormFields> FormDialogFooter<F> {
    fn new(form: Entity<FormDialog<F>>, cx: &mut Context<Self>) -> Self {
        let _observe = cx.observe(&form, |_, _, cx| cx.notify());
        Self { form, _observe }
    }
}

impl<F: FormFields> Render for FormDialogFooter<F> {
    fn render(&mut self, _: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let form = self.form.read(cx);
        let busy = form.busy;
        let submit_label = form.options.submit_label.clone();
        let entity = self.form.clone();
        DialogFooter::new()
            .child(
                Button::new("cancel")
                    .label("Cancel")
                    .outline()
                    .disabled(busy)
                    .on_click(move |_, window, cx| {
                        let form = entity.clone();
                        form.update(cx, |form, cx| form.close(window, cx));
                    }),
            )
            .child({
                let form = self.form.clone();
                Button::new("submit")
                    .primary()
                    .label(submit_label)
                    .loading(busy)
                    .disabled(busy)
                    .on_click(move |_, window, cx| {
                        form.update(cx, |form, cx| form.submit(window, cx));
                    })
            })
    }
}

#[cfg(test)]
mod tests {
    use std::time::Duration;

    use gpui_kit::component::input::{Input, InputState};
    use gpui_kit::component::{WindowExt as _, v_flex};
    use gpui_kit::test::{TestAppContextExt as _, TestWindowExt as _};
    use gpui_kit::{
        AnyElement, AppContext as _, Context, Entity, InteractiveElement as _, IntoElement as _,
        ParentElement as _, Styled as _, TestAppContext, TestSupportExt as _, Window, div,
    };
    use leaks_core::domain::models::{BatchResult, CreateArtistInput};

    use super::{FormDialog, FormDialogOptions, FormFields, Submit};
    use crate::actions::{names, run_action, toast_error};
    use crate::components::multi_select::{MultiSelect, MultiSelectField};
    use crate::state::LibraryState;
    use crate::test_support::TestApp;

    /// Name "" aborts, "same" finishes without a core call, "fail…" creates
    /// the artist and then fails, anything else creates the artist.
    struct TestForm {
        state: Entity<LibraryState>,
        name: Entity<InputState>,
        artists: Entity<MultiSelect>,
    }

    impl TestForm {
        fn new(
            state: Entity<LibraryState>,
            window: &mut Window,
            cx: &mut Context<FormDialog<Self>>,
        ) -> Self {
            let data = state.read(cx).data().clone();
            let selected: Vec<i64> = data.artists.iter().rev().map(|a| a.id).take(2).collect();
            Self {
                name: cx.new(|cx| InputState::new(window, cx).default_value("Ada")),
                artists: cx.new(|cx| {
                    MultiSelect::artists("artists", &data.artists, &selected, window, cx)
                }),
                state,
            }
        }
    }

    impl TestForm {
        /// Save, then a tag write that reports failures, then a toast; the
        /// pattern the song/album/producer dialogs use.
        fn chained_submit(
            &mut self,
            window: &mut Window,
            cx: &mut Context<FormDialog<Self>>,
        ) -> Submit {
            let state = self.state.clone();
            let save = run_action(&state, names::CREATE_ARTIST, window, cx, |lib| {
                lib.create_artist(&CreateArtistInput {
                    name: "chain".into(),
                    ..Default::default()
                })
            });
            Submit::run(
                cx.spawn_in(window, async move |_, cx| -> gpui_kit::Result<()> {
                    let artist = save.await?;
                    let write = cx.update(|window, cx| {
                        run_action(&state, names::WRITE_ALBUM_METADATA, window, cx, move |_| {
                            let _ = artist.id;
                            Ok(BatchResult { songs_failed: 2 })
                        })
                    })?;
                    let batch = write.await?;
                    if batch.songs_failed > 0 {
                        cx.update(|window, cx| {
                            toast_error(
                                window,
                                cx,
                                format!("Could not write tags to {} songs", batch.songs_failed),
                            )
                        })?;
                    }
                    Ok(())
                }),
            )
        }
    }

    impl FormFields for TestForm {
        fn render_fields(
            &mut self,
            busy: bool,
            _: &mut Window,
            _: &mut Context<FormDialog<Self>>,
        ) -> AnyElement {
            v_flex()
                .gap_2()
                .child(Input::new(&self.name).id("name").disabled(busy))
                .child(MultiSelectField::new(&self.artists).disabled(busy))
                .into_any_element()
        }

        fn render_artwork(
            &mut self,
            _: bool,
            _: &mut Window,
            _: &mut Context<FormDialog<Self>>,
        ) -> AnyElement {
            div()
                .id("artwork-body")
                .test_support()
                .child("art")
                .into_any_element()
        }

        fn submit(&mut self, window: &mut Window, cx: &mut Context<FormDialog<Self>>) -> Submit {
            let name = self.name.read(cx).value().trim().to_string();
            if name.is_empty() {
                return Submit::Abort;
            }
            if name == "same" {
                return Submit::Done;
            }
            if name == "chain" {
                return self.chained_submit(window, cx);
            }
            let fail = name.starts_with("fail");
            Submit::run(run_action(
                &self.state,
                names::CREATE_ARTIST,
                window,
                cx,
                move |lib| {
                    let artist = lib.create_artist(&CreateArtistInput {
                        name,
                        ..Default::default()
                    })?;
                    if fail {
                        return Err(leaks_core::Error::msg("duplicate alias"));
                    }
                    Ok(artist)
                },
            ))
        }
    }

    fn seed_artists(lib: &leaks_core::library::Library) {
        for name in ["Ada", "Bea", "Cy", "Fox"] {
            lib.create_artist(&CreateArtistInput {
                name: name.into(),
                ..Default::default()
            })
            .unwrap();
        }
    }

    async fn open_form(cx: &mut TestAppContext, app: &TestApp) -> Entity<FormDialog<TestForm>> {
        let state = app.state.clone();
        let form = cx
            .update_window(app.window.into(), |_, window, cx| {
                FormDialog::open(
                    FormDialogOptions::new("Create Artist").artwork_tab("Artist Art"),
                    window,
                    cx,
                    |window, cx| TestForm::new(state, window, cx),
                )
            })
            .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(2), |window, _| {
            window.try_find("dialog").is_some()
        })
        .await;
        form
    }

    fn type_name(cx: &mut TestAppContext, app: &TestApp, text: &str) {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            let mut dialog = window.within("dialog");
            dialog.click("name", cx);
            dialog.press("secondary-a", cx);
            if text.is_empty() {
                dialog.press("backspace", cx);
            } else {
                dialog.input(text, cx);
            }
        })
        .unwrap();
    }

    fn artist_names(cx: &mut TestAppContext, app: &TestApp) -> Vec<String> {
        app.state.read_with(cx, |s, _| {
            s.data().artists.iter().map(|a| a.name.clone()).collect()
        })
    }

    #[gpui_kit::test]
    async fn busy_then_failure_keeps_dialog_open_and_reloads(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);
        let form = open_form(cx, &app).await;
        type_name(cx, &app, "fail-x");

        cx.update_window(app.window.into(), |_, window, cx| {
            window.within("dialog").click("submit", cx);
            window.render_frame(cx);
            // Busy: buttons and tabs report disabled, typing changes nothing.
            let dialog = window.within("dialog");
            assert_eq!(dialog.find("submit").disabled(), Some(true));
            assert_eq!(dialog.find("cancel").disabled(), Some(true));
            assert_eq!(
                window.within("form-tabs").find(1usize).disabled(),
                Some(true)
            );
            window.within("dialog").click("name", cx);
            window.within("dialog").input("zzz", cx);
            assert_eq!(window.within("dialog").find("name").value(), Some("fail-x"));
        })
        .unwrap();
        assert!(form.read_with(cx, |f, _| f.is_busy()));

        cx.wait_for(app.window.into(), Duration::from_secs(5), |window, _| {
            window.try_find("notification").is_some()
        })
        .await;
        cx.run_until_parked();
        assert!(!form.read_with(cx, |f, _| f.is_busy()));
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(
                window.has_active_dialog(cx),
                "dialog must stay open on failure"
            );
            let dialog = window.within("dialog");
            assert_eq!(dialog.find("name").value(), Some("fail-x"));
            assert_ne!(dialog.find("submit").disabled(), Some(true));
        })
        .unwrap();
        assert_eq!(
            artist_names(cx, &app),
            ["fail-x"],
            "snapshot reloaded after the failure"
        );
    }

    #[gpui_kit::test]
    async fn success_closes_the_dialog(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);
        open_form(cx, &app).await;
        type_name(cx, &app, "Zed");
        cx.update_window(app.window.into(), |_, window, cx| {
            window.within("dialog").click("submit", cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(5), |window, cx| {
            !window.has_active_dialog(cx)
        })
        .await;
        assert_eq!(artist_names(cx, &app), ["Zed"]);
        cx.update_window(app.window.into(), |_, window, _| {
            assert!(window.try_find("notification").is_none());
        })
        .unwrap();
    }

    #[gpui_kit::test]
    async fn abort_never_goes_busy_and_done_closes(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);
        let form = open_form(cx, &app).await;
        type_name(cx, &app, "");
        cx.update_window(app.window.into(), |_, window, cx| {
            window.within("dialog").click("submit", cx);
            window.render_frame(cx);
            assert_ne!(
                window.within("dialog").find("submit").disabled(),
                Some(true)
            );
        })
        .unwrap();
        cx.run_until_parked();
        assert!(!form.read_with(cx, |f, _| f.is_busy()));
        cx.update_window(app.window.into(), |_, window, cx| {
            assert!(window.has_active_dialog(cx));
        })
        .unwrap();

        type_name(cx, &app, "same");
        cx.update_window(app.window.into(), |_, window, cx| {
            window.within("dialog").click("submit", cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(2), |window, cx| {
            !window.has_active_dialog(cx)
        })
        .await;
        assert!(artist_names(cx, &app).is_empty());
    }

    #[gpui_kit::test]
    async fn cancel_closes_and_artwork_tab_switches(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);
        open_form(cx, &app).await;
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(window.try_find("artwork-body").is_none());
            window.within("form-tabs").click(1usize, cx);
            window.render_frame(cx);
            assert!(window.try_find("artwork-body").is_some());
            assert!(window.within("dialog").try_find("name").is_none());
            window.within("dialog").click("cancel", cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(2), |window, cx| {
            !window.has_active_dialog(cx)
        })
        .await;
    }

    fn selected_ids(cx: &mut TestAppContext, form: &Entity<FormDialog<TestForm>>) -> Vec<i64> {
        form.read_with(cx, |f, cx| f.fields.artists.read(cx).selected_ids())
    }

    /// The multi-select inside the dialog: initial order is kept, a search
    /// pick appends, Escape closes the popup but not the dialog, and chips
    /// remove by value.
    #[gpui_kit::test]
    async fn multi_select_in_dialog_keeps_order_and_removes_chips(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed_artists);
        let form = open_form(cx, &app).await;
        // Seeded ids: Ada 1, Bea 2, Cy 3, Fox 4. TestForm preselects [4, 3].
        assert_eq!(selected_ids(cx, &form), [4, 3]);

        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("dialog").click("artists", cx);
            window.input("Ad", cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.press("enter", cx);
        })
        .unwrap();
        cx.run_until_parked();
        assert_eq!(selected_ids(cx, &form), [4, 3, 1], "new picks append");

        cx.update_window(app.window.into(), |_, window, cx| {
            window.press("escape", cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(
                window.has_active_dialog(cx),
                "Escape in the select must not close the dialog"
            );
            // Chip 1 is Cy (id 3).
            window.within("artists").click(("chip-x", 1usize), cx);
        })
        .unwrap();
        cx.run_until_parked();
        assert_eq!(selected_ids(cx, &form), [4, 1]);
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("artists").click(("chip-x", 0usize), cx);
        })
        .unwrap();
        cx.run_until_parked();
        assert_eq!(selected_ids(cx, &form), [1]);
    }

    #[gpui_kit::test]
    async fn chained_submit_toasts_tag_failures_and_closes(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);
        open_form(cx, &app).await;
        type_name(cx, &app, "chain");
        cx.update_window(app.window.into(), |_, window, cx| {
            window.within("dialog").click("submit", cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(5), |window, cx| {
            !window.has_active_dialog(cx) && window.try_find("notification").is_some()
        })
        .await;
        assert_eq!(artist_names(cx, &app), ["chain"]);
    }

    #[gpui_kit::test]
    async fn escape_dismisses_and_marks_the_dialog_closed(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);
        let form = open_form(cx, &app).await;
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("dialog").click("name", cx);
            window.press("escape", cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(2), |window, cx| {
            !window.has_active_dialog(cx)
        })
        .await;
        assert!(form.read_with(cx, |f, _| f.closed), "on_close ran");
    }
}
