//! Create-artist dialog (task 7.6). Port of `features/create-artist-card.svelte`
//! without the "Artist Art" tab (design decision 11: the picked file was never
//! sent to the main process).

use gpui_kit::component::{
    Disableable as _,
    input::{Input, InputState, NumberInput},
    label::Label,
    v_flex,
};
use gpui_kit::*;
use leaks_core::domain::models::CreateArtistInput;

use crate::actions::{names, run_action};
use crate::components::form_dialog::{FormDialog, FormDialogOptions, FormFields, Submit};
use crate::state::LibraryState;

/// Opens the "Create Artist" dialog.
pub fn open_artist_dialog(state: Entity<LibraryState>, window: &mut Window, cx: &mut App) {
    FormDialog::open(
        FormDialogOptions::new("Create Artist"),
        window,
        cx,
        move |window, cx| ArtistForm::new(state, window, cx),
    );
}

pub(crate) struct ArtistForm {
    state: Entity<LibraryState>,
    name: Entity<InputState>,
    career_start: Entity<InputState>,
    career_end: Entity<InputState>,
}

/// A year field: digits only (the web form used `type="number"`), stepping by 1.
fn year_input(placeholder: &'static str, window: &mut Window, cx: &mut App) -> Entity<InputState> {
    cx.new(|cx| {
        InputState::new(window, cx)
            .placeholder(placeholder)
            .step(1.0)
            .validate(|text, _| text.chars().all(|c| c.is_ascii_digit()))
    })
}

/// `parseInt` of a year field: empty (or unparsable) is no year.
fn parse_year(text: &str) -> Option<i64> {
    text.trim().parse().ok()
}

impl ArtistForm {
    fn new(
        state: Entity<LibraryState>,
        window: &mut Window,
        cx: &mut Context<FormDialog<Self>>,
    ) -> Self {
        Self {
            state,
            name: cx.new(|cx| InputState::new(window, cx).placeholder("Artist Name")),
            career_start: year_input("2016", window, cx),
            career_end: year_input("2020", window, cx),
        }
    }
}

impl FormFields for ArtistForm {
    fn render_fields(
        &mut self,
        busy: bool,
        _: &mut Window,
        _: &mut Context<FormDialog<Self>>,
    ) -> AnyElement {
        v_flex()
            .gap_6()
            .child(
                v_flex()
                    .gap_2()
                    .child(Label::new("Name"))
                    .child(Input::new(&self.name).id("name").disabled(busy)),
            )
            .child(
                v_flex().gap_2().child(Label::new("Career Start")).child(
                    div()
                        .id("career-start")
                        .test_support()
                        .child(NumberInput::new(&self.career_start).disabled(busy)),
                ),
            )
            .child(
                v_flex().gap_2().child(Label::new("Career End")).child(
                    div()
                        .id("career-end")
                        .test_support()
                        .child(NumberInput::new(&self.career_end).disabled(busy)),
                ),
            )
            .into_any_element()
    }

    fn submit(&mut self, window: &mut Window, cx: &mut Context<FormDialog<Self>>) -> Submit {
        // The web form's `required` name: an empty field does not submit.
        let name = self.name.read(cx).value().to_string();
        if name.is_empty() {
            return Submit::Abort;
        }
        let input = CreateArtistInput {
            name,
            career_start_year: parse_year(&self.career_start.read(cx).value()),
            career_end_year: parse_year(&self.career_end.read(cx).value()),
        };
        Submit::run(run_action(
            &self.state,
            names::CREATE_ARTIST,
            window,
            cx,
            move |lib| lib.create_artist(&input),
        ))
    }
}

#[cfg(test)]
mod tests {
    #[test]
    fn parse_year_treats_empty_as_none() {
        assert_eq!(super::parse_year(""), None);
        assert_eq!(super::parse_year("2016"), Some(2016));
        assert_eq!(super::parse_year(" 2020 "), Some(2020));
    }
}
