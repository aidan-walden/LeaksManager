//! Artwork-choice dialog of the song import (task 7.9). Port of
//! `svelte/src/lib/components/artwork-choice-dialog.svelte`.
//!
//! Asks whether imported files should keep their embedded artwork or inherit
//! the album's. Either button closes the dialog and reports the choice once.
//! There is no third way out (no close button, Escape or overlay click),
//! because the import waits on the answer with its files already stored.
//!
//! Test ids: `"dialog"`, buttons `"inherit"` and `"use-embedded"`.

use std::cell::Cell;
use std::rc::Rc;

use gpui_kit::component::{
    WindowExt as _,
    button::{Button, ButtonVariants as _},
    dialog::{DialogDescription, DialogFooter},
};
use gpui_kit::{App, ParentElement as _, Window, px};

/// The dialog's description for `files_with_artwork` files.
pub fn description(files_with_artwork: usize) -> String {
    let files = if files_with_artwork == 1 {
        "file has"
    } else {
        "files have"
    };
    format!(
        "{files_with_artwork} {files} embedded artwork. Would you like to use the embedded \
         artwork for these songs, or inherit artwork from the album?"
    )
}

/// Opens the dialog. `on_choice(true)` means "Use Embedded Artwork",
/// `on_choice(false)` "Inherit from Album". It runs at most once, after the
/// dialog has closed.
pub fn open_artwork_choice_dialog(
    files_with_artwork: usize,
    window: &mut Window,
    cx: &mut App,
    on_choice: impl Fn(bool, &mut Window, &mut App) + 'static,
) {
    let on_choice = Rc::new(on_choice);
    let chosen = Rc::new(Cell::new(false));
    let description = description(files_with_artwork);

    window.open_dialog(cx, move |dialog, _, _| {
        let choose = |use_embedded: bool| {
            let on_choice = on_choice.clone();
            let chosen = chosen.clone();
            move |_: &gpui_kit::ClickEvent, window: &mut Window, cx: &mut App| {
                if chosen.replace(true) {
                    return;
                }
                window.close_dialog(cx);
                on_choice(use_embedded, window, cx);
            }
        };
        dialog
            .title("Embedded Artwork Found")
            .w(px(512.))
            .close_button(false)
            .overlay_closable(false)
            .keyboard(false)
            .child(DialogDescription::new().child(description.clone()))
            .footer(
                DialogFooter::new()
                    .child(
                        Button::new("inherit")
                            .outline()
                            .label("Inherit from Album")
                            .on_click(choose(false)),
                    )
                    .child(
                        Button::new("use-embedded")
                            .primary()
                            .label("Use Embedded Artwork")
                            .on_click(choose(true)),
                    ),
            )
    });
}

#[cfg(test)]
mod tests {
    use super::description;

    #[test]
    fn description_counts_files() {
        assert_eq!(
            description(1),
            "1 file has embedded artwork. Would you like to use the embedded artwork for \
             these songs, or inherit artwork from the album?"
        );
        assert!(description(3).starts_with("3 files have embedded artwork."));
    }
}
