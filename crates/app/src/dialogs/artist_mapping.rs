//! Artist-mapping dialog of the song import (task 7.9). Port of
//! `svelte/src/lib/components/artist-mapping-dialog.svelte`; the select
//! values and their coercion are in `crate::artist_mapping`.
//!
//! One row per unmapped artist name: a select whose first option is
//! "Create new artist: <name>" (the default), followed by the group "Map to
//! existing artist" listing every artist. OK reports the mapping, Cancel
//! reports a cancel; both close the dialog and run at most once. There is no
//! other way out (no close button, Escape or overlay click), because the
//! import waits on the answer with its files already stored.
//!
//! Test ids: `"dialog"`, the selects `("artist", row)`, buttons `"cancel"`
//! and `"ok"`.

use std::cell::Cell;
use std::collections::HashMap;
use std::rc::Rc;

use gpui_kit::component::{
    IndexPath, StyledExt as _, WindowExt as _,
    button::{Button, ButtonVariants as _},
    dialog::{DialogDescription, DialogFooter},
    label::Label,
    scroll::ScrollableElement as _,
    searchable_list::{SearchableListDelegate, SearchableListItem},
    select::{Select, SelectState},
    v_flex,
};
use gpui_kit::*;
use leaks_core::domain::models::{Artist, ArtistMappingTarget};

use crate::actions::toast_error;
use crate::artist_mapping::{CREATE_NEW, coerce_artist_mapping, create_artist_selection_state};

const DESCRIPTION: &str = "The following artists were found in your files but don't exist in \
the database. For each artist, you can either create a new artist or map to an existing one.";

/// One option of a row's select. `value` is the select value of
/// `crate::artist_mapping`: `CREATE_NEW` or an artist id.
#[derive(Clone)]
pub struct MappingChoice {
    value: SharedString,
    title: SharedString,
}

impl SearchableListItem for MappingChoice {
    type Value = SharedString;

    fn title(&self) -> SharedString {
        self.title.clone()
    }

    fn value(&self) -> &SharedString {
        &self.value
    }
}

/// The options of one row: an untitled section with "Create new artist", then
/// the "Map to existing artist" section (the `<optgroup>`).
pub struct MappingChoices {
    sections: Vec<(Option<SharedString>, Vec<MappingChoice>)>,
}

impl MappingChoices {
    fn new(artist_name: &str, existing_artists: &[Artist]) -> Self {
        let create = MappingChoice {
            value: CREATE_NEW.into(),
            title: format!("Create new artist: {artist_name}").into(),
        };
        let mut sections = vec![(None, vec![create])];
        if !existing_artists.is_empty() {
            sections.push((
                Some("Map to existing artist".into()),
                existing_artists
                    .iter()
                    .map(|artist| MappingChoice {
                        value: artist.id.to_string().into(),
                        title: artist.name.clone().into(),
                    })
                    .collect(),
            ));
        }
        Self { sections }
    }
}

impl SearchableListDelegate for MappingChoices {
    type Item = MappingChoice;

    fn sections_count(&self, _: &App) -> usize {
        self.sections.len()
    }

    fn section(&self, section: usize) -> Option<AnyElement> {
        let title = self.sections.get(section)?.0.clone()?;
        Some(title.into_any_element())
    }

    fn items_count(&self, section: usize) -> usize {
        self.sections
            .get(section)
            .map_or(0, |(_, items)| items.len())
    }

    fn item(&self, ix: IndexPath) -> Option<&MappingChoice> {
        self.sections.get(ix.section)?.1.get(ix.row)
    }

    fn position<V>(&self, value: &V) -> Option<IndexPath>
    where
        MappingChoice: SearchableListItem<Value = V>,
        V: PartialEq,
    {
        self.sections
            .iter()
            .enumerate()
            .find_map(|(section, (_, items))| {
                let row = items.iter().position(|item| item.value() == value)?;
                Some(IndexPath::default().section(section).row(row))
            })
    }
}

/// The dialog body: one labelled select per unmapped artist.
pub struct ArtistMappingForm {
    rows: Vec<(String, Entity<SelectState<MappingChoices>>)>,
}

impl ArtistMappingForm {
    fn new(
        unmapped_artists: &[String],
        existing_artists: &[Artist],
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Self {
        let rows = unmapped_artists
            .iter()
            .map(|name| {
                let choices = MappingChoices::new(name, existing_artists);
                let select =
                    cx.new(|cx| SelectState::new(choices, Some(IndexPath::default()), window, cx));
                (name.clone(), select)
            })
            .collect();
        Self { rows }
    }

    /// The select values by artist name (`CREATE_NEW` or an artist id).
    pub fn selection(&self, cx: &App) -> HashMap<String, String> {
        let names: Vec<String> = self.rows.iter().map(|(name, _)| name.clone()).collect();
        let mut selection = create_artist_selection_state(&names);
        for (name, select) in &self.rows {
            if let Some(value) = select.read(cx).selected_value() {
                selection.insert(name.clone(), value.to_string());
            }
        }
        selection
    }
}

impl Render for ArtistMappingForm {
    fn render(&mut self, _: &mut Window, _: &mut Context<Self>) -> impl IntoElement {
        div()
            .id("artist-mapping-rows")
            .max_h(px(420.))
            .overflow_y_scrollbar()
            .child(
                v_flex()
                    .gap_4()
                    .py_4()
                    .px_0p5()
                    .children(self.rows.iter().enumerate().map(|(ix, (name, select))| {
                        v_flex()
                            .gap_2()
                            .child(Label::new(name.clone()).font_medium())
                            .child(Select::new(select).id(("artist", ix)))
                    })),
            )
    }
}

/// Opens the dialog for `unmapped_artists`. `on_resolve` gets the typed
/// mapping for every name; `on_cancel` runs when the user cancels. Exactly
/// one of them runs, once, after the dialog has closed.
pub fn open_artist_mapping_dialog(
    unmapped_artists: &[String],
    existing_artists: &[Artist],
    window: &mut Window,
    cx: &mut App,
    on_resolve: impl Fn(HashMap<String, ArtistMappingTarget>, &mut Window, &mut App) + 'static,
    on_cancel: impl Fn(&mut Window, &mut App) + 'static,
) -> Entity<ArtistMappingForm> {
    let form = cx.new(|cx| ArtistMappingForm::new(unmapped_artists, existing_artists, window, cx));
    let on_resolve = Rc::new(on_resolve);
    let on_cancel = Rc::new(on_cancel);
    let answered = Rc::new(Cell::new(false));

    let dialog_form = form.clone();
    window.open_dialog(cx, move |dialog, _, _| {
        let cancel = {
            let (on_cancel, answered) = (on_cancel.clone(), answered.clone());
            move |_: &ClickEvent, window: &mut Window, cx: &mut App| {
                if answered.replace(true) {
                    return;
                }
                window.close_dialog(cx);
                on_cancel(window, cx);
            }
        };
        let ok = {
            let (on_resolve, answered, form) =
                (on_resolve.clone(), answered.clone(), dialog_form.clone());
            move |_: &ClickEvent, window: &mut Window, cx: &mut App| {
                if answered.get() {
                    return;
                }
                match coerce_artist_mapping(&form.read(cx).selection(cx)) {
                    Ok(mapping) => {
                        answered.set(true);
                        window.close_dialog(cx);
                        on_resolve(mapping, window, cx);
                    }
                    Err(err) => toast_error(window, cx, err.to_string()),
                }
            }
        };
        dialog
            .title("Map Artists")
            .w(px(672.))
            .close_button(false)
            .overlay_closable(false)
            .keyboard(false)
            .child(DialogDescription::new().child(DESCRIPTION))
            .child(dialog_form.clone())
            .footer(
                DialogFooter::new()
                    .child(
                        Button::new("cancel")
                            .outline()
                            .label("Cancel")
                            .on_click(cancel),
                    )
                    .child(Button::new("ok").primary().label("OK").on_click(ok)),
            )
    });
    form
}
