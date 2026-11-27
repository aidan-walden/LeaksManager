//! Searchable multi-select with removable chips, for artists and producers.
//! Port of `forms/multi-artist-combobox.svelte`.
//!
//! The state is an entity (`Entity<MultiSelect>`) that you create once (in
//! your form's constructor) and render with [`MultiSelectField`]:
//!
//! ```ignore
//! let artists = cx.new(|cx| MultiSelect::artists("artists", &data.artists, &song_artist_ids, window, cx));
//! // render:
//! MultiSelectField::new(&self.artists).disabled(busy)
//! // submit:
//! let artist_ids = self.artists.read(cx).selected_ids(); // in selection order
//! ```
//!
//! Values are ids. The selection order is the order the user picked them
//! (initial ids first, new picks appended), which is the order the core
//! stores links in. Subscribe to [`MultiSelectEvent`] for changes.
//!
//! Kit gotchas handled here (see SPIKE.md): chips are drawn in
//! `render_trigger`; removal is by value, not `remove_selected_index`; the
//! kit emits no event for programmatic changes, so this type emits its own.

use gpui_kit::component::{
    ActiveTheme as _, Disableable as _, IconName, IndexPath, Sizable as _,
    button::{Button, ButtonVariants as _},
    combobox::{Combobox, ComboboxEvent, ComboboxState},
    h_flex,
    searchable_list::{SearchableListItem, SearchableVec},
    tag::Tag,
};
use gpui_kit::prelude::FluentBuilder as _;
use gpui_kit::*;
use leaks_core::domain::models::{Artist, ProducerWithAliases};

/// One selectable entry: an id and its display name.
#[derive(Debug, Clone, PartialEq)]
pub struct Choice {
    pub id: i64,
    pub name: SharedString,
}

impl Choice {
    pub fn new(id: i64, name: impl Into<SharedString>) -> Self {
        Self {
            id,
            name: name.into(),
        }
    }
}

impl SearchableListItem for Choice {
    type Value = i64;

    fn title(&self) -> SharedString {
        self.name.clone()
    }

    fn value(&self) -> &i64 {
        &self.id
    }
}

pub fn artist_choices(artists: &[Artist]) -> Vec<Choice> {
    artists
        .iter()
        .map(|a| Choice::new(a.id, a.name.clone()))
        .collect()
}

pub fn producer_choices(producers: &[ProducerWithAliases]) -> Vec<Choice> {
    producers
        .iter()
        .map(|p| Choice::new(p.producer.id, p.producer.name.clone()))
        .collect()
}

#[derive(Debug, Clone, PartialEq)]
pub enum MultiSelectEvent {
    /// The selected ids, in selection order.
    Change(Vec<i64>),
}

type Combo = ComboboxState<SearchableVec<Choice>>;

pub struct MultiSelect {
    id: ElementId,
    combo: Entity<Combo>,
    choices: Vec<Choice>,
    order: Vec<i64>,
    placeholder: SharedString,
    search_placeholder: SharedString,
    empty_text: SharedString,
    _subscription: Subscription,
}

impl EventEmitter<MultiSelectEvent> for MultiSelect {}

impl MultiSelect {
    /// `id` scopes the element ids (chip buttons are `("chip-x", position)`
    /// inside it), so two selects can live in one form.
    pub fn new(
        id: impl Into<ElementId>,
        choices: Vec<Choice>,
        selected: &[i64],
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Self {
        let order: Vec<i64> = dedup(selected)
            .into_iter()
            .filter(|id| choices.iter().any(|c| c.id == *id))
            .collect();
        let indices = order
            .iter()
            .filter_map(|id| choices.iter().position(|c| c.id == *id))
            .map(|row| IndexPath::default().row(row))
            .collect();
        let combo = cx.new(|cx| {
            ComboboxState::new(SearchableVec::new(choices.clone()), indices, window, cx)
                .multiple(true)
                .searchable(true)
        });
        let _subscription = cx.subscribe(&combo, |this, _, event: &ComboboxEvent<_>, cx| {
            if let ComboboxEvent::Change(values) = event {
                this.merge_order(values);
                cx.emit(MultiSelectEvent::Change(this.order.clone()));
                cx.notify();
            }
        });
        Self {
            id: id.into(),
            combo,
            choices,
            order,
            placeholder: "Select artists...".into(),
            search_placeholder: "Search artists...".into(),
            empty_text: "No artist found.".into(),
            _subscription,
        }
    }

    /// Artists: "Select artists..." / "Search artists...".
    pub fn artists(
        id: impl Into<ElementId>,
        artists: &[Artist],
        selected: &[i64],
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Self {
        Self::new(id, artist_choices(artists), selected, window, cx)
    }

    /// Producers: "Select producers..." / "Search producers...".
    pub fn producers(
        id: impl Into<ElementId>,
        producers: &[ProducerWithAliases],
        selected: &[i64],
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Self {
        let mut this = Self::new(id, producer_choices(producers), selected, window, cx);
        this.placeholder = "Select producers...".into();
        this.search_placeholder = "Search producers...".into();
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

    /// The selected ids in selection order.
    pub fn selected_ids(&self) -> Vec<i64> {
        self.order.clone()
    }

    /// Replaces the selection (ids not among the choices are dropped). Emits
    /// [`MultiSelectEvent::Change`].
    pub fn set_selected_ids(&mut self, ids: &[i64], window: &mut Window, cx: &mut Context<Self>) {
        self.order = dedup(ids)
            .into_iter()
            .filter(|id| self.choices.iter().any(|c| c.id == *id))
            .collect();
        let order = self.order.clone();
        self.combo.update(cx, |combo, cx| {
            combo.set_selected_values(&order, window, cx)
        });
        cx.emit(MultiSelectEvent::Change(self.order.clone()));
        cx.notify();
    }

    /// Removes one id from the selection.
    pub fn remove(&mut self, id: i64, window: &mut Window, cx: &mut Context<Self>) {
        let rest: Vec<i64> = self.order.iter().copied().filter(|v| *v != id).collect();
        self.set_selected_ids(&rest, window, cx);
    }

    /// Replaces the choices (e.g. after the snapshot reloaded), keeping the
    /// selected ids that still exist.
    pub fn set_choices(
        &mut self,
        choices: Vec<Choice>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.choices = choices.clone();
        self.combo.update(cx, |combo, cx| {
            combo.set_items(SearchableVec::new(choices), window, cx)
        });
        let order = self.order.clone();
        self.set_selected_ids(&order, window, cx);
    }

    fn name_of(&self, id: i64) -> SharedString {
        self.choices
            .iter()
            .find(|c| c.id == id)
            .map(|c| c.name.clone())
            .unwrap_or_default()
    }

    /// Keeps existing order for ids still selected and appends new ones.
    fn merge_order(&mut self, values: &[i64]) {
        self.order.retain(|id| values.contains(id));
        for id in values {
            if !self.order.contains(id) {
                self.order.push(*id);
            }
        }
    }
}

fn dedup(ids: &[i64]) -> Vec<i64> {
    let mut out = Vec::with_capacity(ids.len());
    for id in ids {
        if !out.contains(id) {
            out.push(*id);
        }
    }
    out
}

/// Renders an `Entity<MultiSelect>`. Pass `disabled(busy)` from your form.
#[derive(IntoElement)]
pub struct MultiSelectField {
    select: Entity<MultiSelect>,
    disabled: bool,
}

impl MultiSelectField {
    pub fn new(select: &Entity<MultiSelect>) -> Self {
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

impl RenderOnce for MultiSelectField {
    fn render(self, _: &mut Window, cx: &mut App) -> impl IntoElement {
        let select = self.select.read(cx);
        let id = select.id.clone();
        let combo = select.combo.clone();
        let placeholder = select.placeholder.clone();
        let search_placeholder = select.search_placeholder.clone();
        let empty_text = select.empty_text.clone();
        let entity = self.select.clone();
        let disabled = self.disabled;

        div().id(id).test_support().w_full().child(
            Combobox::new(&combo)
                .placeholder(placeholder.clone())
                .search_placeholder(search_placeholder)
                .disabled(disabled)
                .empty(move |_, cx| {
                    div()
                        .py_6()
                        .w_full()
                        .text_center()
                        .text_sm()
                        .text_color(cx.theme().muted_foreground)
                        .child(empty_text.clone())
                })
                .render_trigger(move |ctx, _, cx| {
                    let chips_disabled = disabled || ctx.is_disabled();
                    let select = entity.read(cx);
                    let chips: Vec<_> = select
                        .order
                        .iter()
                        .enumerate()
                        .map(|(pos, id)| {
                            let id = *id;
                            let entity = entity.clone();
                            Tag::secondary().child(
                                h_flex().gap_1().child(select.name_of(id)).child(
                                    Button::new(("chip-x", pos))
                                        .icon(IconName::Close)
                                        .ghost()
                                        .xsmall()
                                        .disabled(chips_disabled)
                                        .on_click(move |_, window, cx| {
                                            cx.stop_propagation();
                                            entity.update(cx, |s, cx| s.remove(id, window, cx));
                                        }),
                                ),
                            )
                        })
                        .collect();
                    let empty = chips.is_empty();
                    h_flex()
                        .flex_wrap()
                        .gap_1()
                        .children(chips)
                        .when(empty, |el| {
                            el.child(
                                div()
                                    .text_color(cx.theme().muted_foreground)
                                    .child(placeholder.clone()),
                            )
                        })
                }),
        )
    }
}
