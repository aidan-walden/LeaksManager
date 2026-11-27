//! Searchable single-select that accepts free text: the song dialog's album
//! picker. Port of the album popover in `create-song-card.svelte`.
//!
//! ```ignore
//! let album = cx.new(|cx| SingleSelect::albums("album", &data.albums, Some(current_name), window, cx));
//! // render:
//! SingleSelectField::new(&self.album).disabled(busy || is_single)
//! // read:
//! let name: Option<String> = self.album.read(cx).value();
//! ```
//!
//! Typing text that matches no option offers it as the first row
//! (`Create “…”`); picking it selects the typed text. A value that is not
//! among the options (a single's album name, a programmatic set) is shown and
//! offered as an option too. The × button clears it (`value()` becomes `None`,
//! as emptying the Svelte album field did). Subscribe to [`SingleSelectEvent`]
//! for changes.

use gpui_kit::component::{
    ActiveTheme as _, IndexPath,
    combobox::{Combobox, ComboboxEvent, ComboboxState},
    searchable_list::{SearchableListDelegate, SearchableListItem},
};
use gpui_kit::*;
use leaks_core::domain::models::AlbumSummary;

#[derive(Debug, Clone, PartialEq)]
pub struct TextChoice {
    pub text: SharedString,
    /// The "use what I typed" row.
    pub is_new: bool,
}

impl SearchableListItem for TextChoice {
    type Value = SharedString;

    /// Shown in the closed trigger, so it stays the plain value.
    fn title(&self) -> SharedString {
        self.text.clone()
    }

    fn render(&self, _: &mut Window, _: &mut App) -> impl IntoElement {
        if self.is_new {
            SharedString::from(format!("Create “{}”", self.text))
        } else {
            self.text.clone()
        }
    }

    fn value(&self) -> &SharedString {
        &self.text
    }
}

/// Filters the options and, when the query matches none exactly (ignoring
/// case and surrounding spaces), offers the query as the first row.
pub struct FreeTextChoices {
    all: Vec<TextChoice>,
    shown: Vec<TextChoice>,
}

impl FreeTextChoices {
    pub fn new(options: Vec<SharedString>, extra: Option<&str>) -> Self {
        let mut all: Vec<TextChoice> = Vec::new();
        for text in options {
            if !all.iter().any(|c| same(&c.text, &text)) {
                all.push(TextChoice {
                    text,
                    is_new: false,
                });
            }
        }
        if let Some(extra) = extra.map(str::trim).filter(|e| !e.is_empty())
            && !all.iter().any(|c| same(&c.text, extra))
        {
            all.insert(
                0,
                TextChoice {
                    text: SharedString::from(extra.to_string()),
                    is_new: false,
                },
            );
        }
        Self {
            shown: all.clone(),
            all,
        }
    }
}

fn same(a: &str, b: &str) -> bool {
    a.trim().to_lowercase() == b.trim().to_lowercase()
}

impl SearchableListDelegate for FreeTextChoices {
    type Item = TextChoice;

    fn items_count(&self, _: usize) -> usize {
        self.shown.len()
    }

    fn item(&self, ix: IndexPath) -> Option<&TextChoice> {
        self.shown.get(ix.row)
    }

    fn position<V>(&self, value: &V) -> Option<IndexPath>
    where
        TextChoice: SearchableListItem<Value = V>,
        V: PartialEq,
    {
        self.shown
            .iter()
            .position(|item| item.value() == value)
            .map(|ix| IndexPath::default().row(ix))
    }

    fn perform_search(&mut self, query: &str, _: &mut Window, _: &mut App) -> Task<()> {
        let q = query.trim();
        self.shown = self
            .all
            .iter()
            .filter(|item| item.matches(q))
            .cloned()
            .collect();
        if !q.is_empty() && !self.all.iter().any(|i| same(&i.text, q)) {
            self.shown.insert(
                0,
                TextChoice {
                    text: SharedString::from(q.to_string()),
                    is_new: true,
                },
            );
        }
        Task::ready(())
    }
}

#[derive(Debug, Clone, PartialEq)]
pub enum SingleSelectEvent {
    Change(Option<String>),
}

type Combo = ComboboxState<FreeTextChoices>;

pub struct SingleSelect {
    id: ElementId,
    combo: Entity<Combo>,
    options: Vec<SharedString>,
    placeholder: SharedString,
    search_placeholder: SharedString,
    empty_text: SharedString,
    _subscription: Subscription,
}

impl EventEmitter<SingleSelectEvent> for SingleSelect {}

impl SingleSelect {
    pub fn new(
        id: impl Into<ElementId>,
        options: Vec<SharedString>,
        initial: Option<&str>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Self {
        let initial = initial.map(str::trim).filter(|v| !v.is_empty());
        let delegate = FreeTextChoices::new(options.clone(), initial);
        let selected = initial
            .and_then(|v| delegate.all.iter().position(|c| same(&c.text, v)))
            .map(|row| vec![IndexPath::default().row(row)])
            .unwrap_or_default();
        let combo =
            cx.new(|cx| ComboboxState::new(delegate, selected, window, cx).searchable(true));
        let _subscription = cx.subscribe(&combo, |_, _, event: &ComboboxEvent<_>, cx| {
            if let ComboboxEvent::Change(values) = event {
                let value = values.first().map(|v| v.to_string());
                cx.emit(SingleSelectEvent::Change(value));
                cx.notify();
            }
        });
        Self {
            id: id.into(),
            combo,
            options,
            placeholder: "Select...".into(),
            search_placeholder: "Search...".into(),
            empty_text: "No results.".into(),
            _subscription,
        }
    }

    /// The album picker: options are the non-single albums' names.
    /// "Select album..." / "Search or type album name..." /
    /// "Type to set a custom album name.".
    pub fn albums(
        id: impl Into<ElementId>,
        albums: &[AlbumSummary],
        initial: Option<&str>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Self {
        let options = albums
            .iter()
            .filter(|a| !a.album.is_single)
            .map(|a| SharedString::from(a.album.name.clone()))
            .collect();
        let mut this = Self::new(id, options, initial, window, cx);
        this.placeholder = "Select album...".into();
        this.search_placeholder = "Search or type album name...".into();
        this.empty_text = "Type to set a custom album name.".into();
        this
    }

    pub fn with_placeholder(mut self, placeholder: impl Into<SharedString>) -> Self {
        self.placeholder = placeholder.into();
        self
    }

    pub fn with_search_placeholder(mut self, placeholder: impl Into<SharedString>) -> Self {
        self.search_placeholder = placeholder.into();
        self
    }

    pub fn with_empty_text(mut self, text: impl Into<SharedString>) -> Self {
        self.empty_text = text.into();
        self
    }

    /// The selected text, `None` when empty.
    pub fn value(&self, cx: &App) -> Option<String> {
        self.combo
            .read(cx)
            .selected_value()
            .map(|v| v.to_string())
            .filter(|v| !v.trim().is_empty())
    }

    /// Sets (or with `None`, clears) the value. A value not among the options
    /// is added as one. Emits [`SingleSelectEvent::Change`].
    pub fn set_value(&mut self, value: Option<&str>, window: &mut Window, cx: &mut Context<Self>) {
        let value = value.map(str::trim).filter(|v| !v.is_empty());
        let delegate = FreeTextChoices::new(self.options.clone(), value);
        let selected = value.and_then(|v| {
            delegate
                .all
                .iter()
                .find(|c| same(&c.text, v))
                .map(|c| c.text.clone())
        });
        self.combo.update(cx, |combo, cx| {
            combo.set_items(delegate, window, cx);
            match &selected {
                Some(text) => combo.set_selected_values(std::slice::from_ref(text), window, cx),
                None => combo.set_selected_indices([], window, cx),
            }
        });
        cx.emit(SingleSelectEvent::Change(selected.map(|s| s.to_string())));
        cx.notify();
    }

    /// Replaces the options, keeping the current value.
    pub fn set_options(
        &mut self,
        options: Vec<SharedString>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.options = options;
        let value = self.value(cx);
        self.set_value(value.as_deref(), window, cx);
    }
}

/// Renders an `Entity<SingleSelect>`. Pass `disabled(busy)` from your form.
#[derive(IntoElement)]
pub struct SingleSelectField {
    select: Entity<SingleSelect>,
    disabled: bool,
}

impl SingleSelectField {
    pub fn new(select: &Entity<SingleSelect>) -> Self {
        Self {
            select: select.clone(),
            disabled: false,
        }
    }

    pub fn disabled(mut self, disabled: bool) -> Self {
        self.disabled = disabled;
        self
    }
}

impl RenderOnce for SingleSelectField {
    fn render(self, _: &mut Window, cx: &mut App) -> impl IntoElement {
        let select = self.select.read(cx);
        let empty_text = select.empty_text.clone();
        div().id(select.id.clone()).test_support().w_full().child(
            Combobox::new(&select.combo)
                .placeholder(select.placeholder.clone())
                .search_placeholder(select.search_placeholder.clone())
                .cleanable(true)
                .disabled(self.disabled)
                .empty(move |_, cx| {
                    div()
                        .py_6()
                        .w_full()
                        .text_center()
                        .text_sm()
                        .text_color(cx.theme().muted_foreground)
                        .child(empty_text.clone())
                }),
        )
    }
}

#[cfg(test)]
mod tests {
    use std::time::Duration;

    use gpui_kit::component::WindowExt as _;
    use gpui_kit::test::{TestAppContextExt as _, TestWindowExt as _};
    use gpui_kit::{
        AppContext as _, Context, Entity, IntoElement, ParentElement as _, Render, SharedString,
        TestAppContext, Window, div,
    };

    use super::{SingleSelect, SingleSelectEvent, SingleSelectField};
    use crate::test_support::TestApp;

    struct Holder {
        select: Entity<SingleSelect>,
        events: Vec<Option<String>>,
        _sub: gpui_kit::Subscription,
    }

    impl Render for Holder {
        fn render(&mut self, _: &mut Window, _: &mut Context<Self>) -> impl IntoElement {
            div().w_full().child(SingleSelectField::new(&self.select))
        }
    }

    use gpui_kit::Styled as _;

    fn options() -> Vec<SharedString> {
        vec!["Blue Tape".into(), "Red Tape".into()]
    }

    async fn open(
        cx: &mut TestAppContext,
        initial: Option<&'static str>,
    ) -> (TestApp, Entity<Holder>) {
        let app = TestApp::open(cx);
        let holder = cx
            .update_window(app.window.into(), |_, window, cx| {
                let holder = cx.new(|cx| {
                    let select =
                        cx.new(|cx| SingleSelect::new("album", options(), initial, window, cx));
                    let _sub = cx.subscribe(
                        &select,
                        |this: &mut Holder, _, ev: &SingleSelectEvent, _| {
                            let SingleSelectEvent::Change(v) = ev;
                            this.events.push(v.clone());
                        },
                    );
                    Holder {
                        select,
                        events: vec![],
                        _sub,
                    }
                });
                let child = holder.clone();
                window.open_dialog(cx, move |dialog, _, _| dialog.child(child.clone()));
                holder
            })
            .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(2), |window, _| {
            window.try_find("dialog").is_some()
        })
        .await;
        (app, holder)
    }

    fn value(cx: &mut TestAppContext, holder: &Entity<Holder>) -> Option<String> {
        holder.read_with(cx, |h, cx| h.select.read(cx).value(cx))
    }

    #[gpui_kit::test]
    async fn typed_text_becomes_the_value(cx: &mut TestAppContext) {
        let (app, holder) = open(cx, Some("Blue Tape")).await;
        assert_eq!(value(cx, &holder).as_deref(), Some("Blue Tape"));
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("dialog").click("album", cx);
            window.input("Brand New", cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.press("enter", cx);
        })
        .unwrap();
        cx.run_until_parked();
        assert_eq!(value(cx, &holder).as_deref(), Some("Brand New"));
        assert_eq!(
            holder.read_with(cx, |h, _| h.events.clone()),
            [Some("Brand New".to_string())]
        );
        cx.update_window(app.window.into(), |_, window, cx| {
            assert!(
                window.has_active_dialog(cx),
                "picking must not close the dialog"
            );
        })
        .unwrap();
    }

    #[gpui_kit::test]
    async fn initial_value_outside_the_options_and_programmatic_set(cx: &mut TestAppContext) {
        let (app, holder) = open(cx, Some("My Song - Single")).await;
        assert_eq!(value(cx, &holder).as_deref(), Some("My Song - Single"));

        cx.update_window(app.window.into(), |_, window, cx| {
            let select = holder.read(cx).select.clone();
            select.update(cx, |s, cx| s.set_value(Some("red tape"), window, cx));
        })
        .unwrap();
        // Matches an option case-insensitively and takes its spelling.
        assert_eq!(value(cx, &holder).as_deref(), Some("Red Tape"));

        cx.update_window(app.window.into(), |_, window, cx| {
            let select = holder.read(cx).select.clone();
            select.update(cx, |s, cx| s.set_value(Some("Other"), window, cx));
        })
        .unwrap();
        assert_eq!(value(cx, &holder).as_deref(), Some("Other"));

        cx.update_window(app.window.into(), |_, window, cx| {
            let select = holder.read(cx).select.clone();
            select.update(cx, |s, cx| s.set_value(None, window, cx));
        })
        .unwrap();
        assert_eq!(value(cx, &holder), None);
        assert_eq!(
            holder.read_with(cx, |h, _| h.events.clone()),
            [Some("Red Tape".into()), Some("Other".into()), None]
        );
    }

    /// The user clears the value with the × button, then picks an existing
    /// option after free text (the stored row index changes meaning).
    #[gpui_kit::test]
    async fn clear_button_then_pick_existing_after_free_text(cx: &mut TestAppContext) {
        let (app, holder) = open(cx, Some("Blue Tape")).await;
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("album").click("clean", cx);
        })
        .unwrap();
        cx.run_until_parked();
        assert_eq!(value(cx, &holder), None);
        assert_eq!(holder.read_with(cx, |h, _| h.events.clone()), [None]);

        for text in ["Brand New", "Red Tape"] {
            cx.update_window(app.window.into(), |_, window, cx| {
                window.render_frame(cx);
                window.within("dialog").click("album", cx);
                // The kit keeps the last search text when the popup reopens.
                window.press("secondary-a", cx);
                window.input(text, cx);
            })
            .unwrap();
            cx.run_until_parked();
            cx.update_window(app.window.into(), |_, window, cx| {
                window.render_frame(cx);
                window.press("enter", cx);
            })
            .unwrap();
            cx.run_until_parked();
            assert_eq!(value(cx, &holder).as_deref(), Some(text));
        }
        let selection_is_new = holder.read_with(cx, |h, cx| {
            h.select.read(cx).combo.read(cx).selection()[0].1.is_new
        });
        assert!(!selection_is_new, "Red Tape is the existing option");
    }
}
