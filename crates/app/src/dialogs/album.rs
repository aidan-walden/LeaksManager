//! Album create/edit dialog (task 7.5). Port of
//! `features/create-album-card.svelte` on [`FormDialog`]: name, artists, year
//! and genre on the "Metadata" tab, artwork on the "Album Art" tab (a dropped
//! image or the native file prompt). Saving an edit rewrites the album's
//! songs' tags last, so the files also get new artwork, and reports how many
//! files could not be written. An edit with nothing changed closes without
//! touching the library.

use std::path::PathBuf;

use gpui_kit::base::TestTextExt as _;
use gpui_kit::component::{
    ActiveTheme as _,
    input::{Input, InputState, MaskPattern},
    label::Label,
    v_flex,
};
use gpui_kit::*;
use leaks_core::domain::models::{AlbumSummary, BatchResult, CreateAlbumInput, UpdateAlbumInput};

use crate::actions::{names, run_action, toast_error};
use crate::components::artwork::{artwork_img, file_img};
use crate::components::drop_zone::{DropZone, FileKind};
use crate::components::form_dialog::{FormDialog, FormDialogOptions, FormFields, Submit};
use crate::components::multi_select::{MultiSelect, MultiSelectField};
use crate::state::LibraryState;

/// The toast text for a tag write that failed on some files
/// (`notifyTagWriteFailures` in Svelte), or `None` when every file was written.
pub fn tag_write_failure_message(batch: &BatchResult) -> Option<String> {
    let n = batch.songs_failed;
    (n > 0).then(|| {
        format!(
            "Could not write tags to {n} {}",
            if n == 1 { "song" } else { "songs" }
        )
    })
}

/// Shows [`tag_write_failure_message`] as an error toast, if any.
pub fn notify_tag_write_failures(window: &mut Window, cx: &mut App, batch: &BatchResult) {
    if let Some(message) = tag_write_failure_message(batch) {
        toast_error(window, cx, message);
    }
}

/// Opens the dialog: "Create Album" for `None`, "Edit Album" for an album.
pub fn open_album_dialog(
    state: Entity<LibraryState>,
    album: Option<AlbumSummary>,
    window: &mut Window,
    cx: &mut App,
) -> Entity<FormDialog<AlbumForm>> {
    let options = if album.is_some() {
        FormDialogOptions::new("Edit Album").submit_label("Save Changes")
    } else {
        FormDialogOptions::new("Create Album")
    }
    .artwork_tab("Album Art");
    FormDialog::open(options, window, cx, move |window, cx| {
        AlbumForm::new(state, album, window, cx)
    })
}

/// The values the "nothing changed" check compares.
#[derive(Debug, Clone, PartialEq)]
struct Values {
    name: String,
    artist_ids: Vec<i64>,
    year: Option<i64>,
    genre: String,
}

pub struct AlbumForm {
    state: Entity<LibraryState>,
    album: Option<AlbumSummary>,
    initial: Values,
    name: Entity<InputState>,
    artists: Entity<MultiSelect>,
    year: Entity<InputState>,
    genre: Entity<InputState>,
    /// Newly picked artwork (absolute path), uploaded on save.
    file: Option<PathBuf>,
}

impl AlbumForm {
    fn new(
        state: Entity<LibraryState>,
        album: Option<AlbumSummary>,
        window: &mut Window,
        cx: &mut Context<FormDialog<Self>>,
    ) -> Self {
        let initial = Values {
            name: album
                .as_ref()
                .map(|a| a.album.name.clone())
                .unwrap_or_default(),
            artist_ids: album
                .as_ref()
                .map(|a| a.artists.iter().map(|artist| artist.id).collect())
                .unwrap_or_default(),
            year: album.as_ref().and_then(|a| a.album.year),
            genre: album
                .as_ref()
                .and_then(|a| a.album.genre.clone())
                .unwrap_or_default(),
        };
        let artists = state.read(cx).data().artists.clone();
        let name = cx.new(|cx| {
            InputState::new(window, cx)
                .placeholder("Album Name")
                .default_value(initial.name.clone())
        });
        let artists =
            cx.new(|cx| MultiSelect::artists("artists", &artists, &initial.artist_ids, window, cx));
        let year = cx.new(|cx| {
            InputState::new(window, cx)
                .placeholder("Year")
                .mask_pattern(MaskPattern::number(None))
                .default_value(initial.year.map(|y| y.to_string()).unwrap_or_default())
        });
        let genre = cx.new(|cx| {
            InputState::new(window, cx)
                .placeholder("Genre")
                .default_value(initial.genre.clone())
        });
        Self {
            state,
            album,
            initial,
            name,
            artists,
            year,
            genre,
            file: None,
        }
    }

    /// The form's values, or `None` when the year is not a whole number (the
    /// web number input refused to submit then).
    fn values(&self, cx: &App) -> Option<Values> {
        let year = self.year.read(cx).value().trim().to_string();
        let year = if year.is_empty() {
            None
        } else {
            Some(year.parse::<i64>().ok()?)
        };
        Some(Values {
            name: self.name.read(cx).value().to_string(),
            artist_ids: self.artists.read(cx).selected_ids(),
            year,
            genre: self.genre.read(cx).value().to_string(),
        })
    }
}

fn field(label: &'static str, input: impl IntoElement) -> Div {
    v_flex().gap_2().child(Label::new(label)).child(input)
}

impl FormFields for AlbumForm {
    fn render_fields(
        &mut self,
        busy: bool,
        _: &mut Window,
        _: &mut Context<FormDialog<Self>>,
    ) -> AnyElement {
        v_flex()
            .w_full()
            .max_w(px(400.))
            .gap_6()
            .child(field(
                "Name",
                Input::new(&self.name).id("name").disabled(busy),
            ))
            .child(field(
                "Artist",
                MultiSelectField::new(&self.artists).disabled(busy),
            ))
            .child(field(
                "Year",
                Input::new(&self.year).id("year").disabled(busy),
            ))
            .child(field(
                "Genre",
                Input::new(&self.genre).id("genre").disabled(busy),
            ))
            .into_any_element()
    }

    fn render_artwork(
        &mut self,
        busy: bool,
        _: &mut Window,
        cx: &mut Context<FormDialog<Self>>,
    ) -> AnyElement {
        let stored = self
            .album
            .as_ref()
            .and_then(|a| a.album.artwork_path.clone())
            .filter(|p| !p.trim().is_empty());
        let preview: Option<AnyElement> = match (&self.file, stored) {
            (Some(file), _) => Some(file_img(file.clone()).size_full().into_any_element()),
            (None, Some(stored)) => {
                let library = self.state.read(cx).library().clone();
                Some(
                    artwork_img(&library, Some(&stored))
                        .size_full()
                        .into_any_element(),
                )
            }
            (None, None) => None,
        };
        let dialog = cx.entity();
        let radius = cx.theme().radius;
        div()
            .size_full()
            .flex()
            .items_center()
            .justify_center()
            .p_4()
            .child(
                DropZone::new("artwork", FileKind::Image)
                    .single()
                    .clickable("Album Art")
                    .disabled(busy)
                    .on_files(move |paths, _, cx| {
                        dialog.update(cx, |dialog, cx| {
                            dialog.fields.file = paths.into_iter().next();
                            cx.notify();
                        });
                    })
                    .size(px(320.))
                    .border_1()
                    .border_dashed()
                    .rounded(radius)
                    .overflow_hidden()
                    .flex()
                    .items_center()
                    .justify_center()
                    .text_center()
                    .child(preview.unwrap_or_else(|| {
                        div()
                            .child("Upload Album Art")
                            .test_text("Upload Album Art")
                            .into_any_element()
                    })),
            )
            .into_any_element()
    }

    fn submit(&mut self, window: &mut Window, cx: &mut Context<FormDialog<Self>>) -> Submit {
        let Some(values) = self.values(cx) else {
            return Submit::Abort;
        };
        // The web form's name input was `required`.
        if values.name.trim().is_empty() {
            return Submit::Abort;
        }
        // Don't rewrite the album's files when nothing changed.
        if self.album.is_some() && self.file.is_none() && values == self.initial {
            return Submit::Done;
        }

        let state = self.state.clone();
        let file = self.file.clone();
        let genre = Some(values.genre).filter(|g| !g.is_empty());
        let edit_id = self.album.as_ref().map(|a| a.album.id);
        let save = match edit_id {
            Some(id) => {
                let input = UpdateAlbumInput {
                    id,
                    name: Some(values.name),
                    year: values.year,
                    genre,
                    artist_ids: values.artist_ids,
                };
                run_action(&state, names::UPDATE_ALBUM, window, cx, move |lib| {
                    lib.update_album(&input).map(|()| id)
                })
            }
            None => {
                let input = CreateAlbumInput {
                    name: values.name,
                    artist_ids: values.artist_ids,
                    year: values.year,
                    genre,
                    is_single: None,
                };
                run_action(&state, names::CREATE_ALBUM, window, cx, move |lib| {
                    lib.create_album(&input).map(|album| album.id)
                })
            }
        };

        Submit::run(
            cx.spawn_in(window, async move |_, cx| -> gpui_kit::Result<()> {
                let album_id = save.await?;
                if let Some(file) = file {
                    let upload = cx.update(|window, cx| {
                        run_action(&state, names::UPLOAD_ALBUM_ART, window, cx, move |lib| {
                            lib.set_album_artwork(album_id, &file)
                        })
                    })?;
                    upload.await?;
                }
                // Write tags last, so the files also get the new artwork.
                if edit_id.is_some() {
                    let write = cx.update(|window, cx| {
                        run_action(
                            &state,
                            names::WRITE_ALBUM_METADATA,
                            window,
                            cx,
                            move |lib| lib.write_album_metadata(album_id),
                        )
                    })?;
                    let batch = write.await?;
                    cx.update(|window, cx| notify_tag_write_failures(window, cx, &batch))?;
                }
                Ok(())
            }),
        )
    }
}

#[cfg(test)]
mod tests {
    use leaks_core::domain::models::BatchResult;

    use super::tag_write_failure_message;

    #[test]
    fn failure_message_matches_svelte() {
        assert_eq!(
            tag_write_failure_message(&BatchResult { songs_failed: 0 }),
            None
        );
        assert_eq!(
            tag_write_failure_message(&BatchResult { songs_failed: 1 }).as_deref(),
            Some("Could not write tags to 1 song")
        );
        assert_eq!(
            tag_write_failure_message(&BatchResult { songs_failed: 3 }).as_deref(),
            Some("Could not write tags to 3 songs")
        );
    }
}
