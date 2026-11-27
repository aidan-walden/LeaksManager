//! Song edit dialog (task 7.4). Port of `features/create-song-card.svelte`
//! on top of [`FormDialog`]: name, artists, producers, album picker (free
//! text, non-single albums), "Song is a single" (saves and restores album and
//! track), track number (only with an album) with its "of N" total, and the
//! song's artwork read-only on the "Song Art" tab.
//!
//! Saving with nothing changed closes without touching the library. Otherwise
//! `UpdateSong` runs, then `WriteSongMetadata`; a failed tag write is
//! reported ("Could not write tags to 1 song") without undoing the save.

use std::path::PathBuf;

use gpui_kit::component::{
    ActiveTheme as _, Disableable as _,
    checkbox::Checkbox,
    h_flex,
    input::{Input, InputEvent, InputState, NumberInput},
    label::Label,
    v_flex,
};
use gpui_kit::*;
use leaks_core::domain::models::{AlbumSummary, SongReadable, UpdateSongInput};

use crate::actions::{names, run_action, toast_error};
use crate::components::artwork::{artwork_img, resolve_upload};
use crate::components::form_dialog::{FormDialog, FormDialogOptions, FormFields, Submit};
use crate::components::multi_select::{MultiSelect, MultiSelectField};
use crate::components::single_select::{SingleSelect, SingleSelectEvent, SingleSelectField};
use crate::state::LibraryState;

/// Opens the edit dialog for `song`.
pub fn open_song_dialog(
    state: Entity<LibraryState>,
    song: SongReadable,
    window: &mut Window,
    cx: &mut App,
) {
    open(state, song, window, cx);
}

fn open(
    state: Entity<LibraryState>,
    song: SongReadable,
    window: &mut Window,
    cx: &mut App,
) -> Entity<FormDialog<SongForm>> {
    FormDialog::open(
        FormDialogOptions::new("Edit Song")
            .submit_label("Save Changes")
            .artwork_tab("Song Art"),
        window,
        cx,
        move |window, cx| SongForm::new(state, song, window, cx),
    )
}

/// The form's values, compared to skip a save when nothing changed.
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct SongFormValues {
    pub name: String,
    pub album: Option<String>,
    pub artist_ids: Vec<i64>,
    pub producer_ids: Vec<i64>,
    pub track_number: Option<i64>,
    pub is_single: bool,
}

impl SongFormValues {
    /// The full new state of the song: an empty album or track number is
    /// removed from it.
    pub fn to_input(&self, song_id: i64) -> UpdateSongInput {
        UpdateSongInput {
            id: song_id,
            name: Some(self.name.clone()),
            album_id: None,
            album_name: self
                .album
                .as_deref()
                .map(str::trim)
                .filter(|a| !a.is_empty())
                .map(str::to_string),
            artist_ids: self.artist_ids.clone(),
            producer_ids: self.producer_ids.clone(),
            track_number: self.track_number,
            is_single: Some(self.is_single),
        }
    }
}

/// `makeSingleAlbumName`: "<song name> - Single".
pub(crate) fn single_album_name(song_name: &str) -> String {
    format!("{} - Single", song_name.trim())
}

/// The track number typed in the field; empty or not a number is none.
pub(crate) fn parse_track(text: &str) -> Option<i64> {
    text.trim().parse::<i64>().ok()
}

/// The "of N" total: 1 for a single, else the song count of the album whose
/// name matches (trimmed, ignoring case), else 0.
pub(crate) fn track_total(
    albums: &[AlbumSummary],
    album_name: Option<&str>,
    is_single: bool,
) -> i64 {
    if is_single {
        return 1;
    }
    let wanted = album_name.unwrap_or("").trim().to_lowercase();
    albums
        .iter()
        .find(|a| a.album.name.trim().to_lowercase() == wanted)
        .map(|a| a.song_count)
        .unwrap_or(0)
}

pub(crate) struct SongForm {
    state: Entity<LibraryState>,
    song_id: i64,
    initial: SongFormValues,
    name: Entity<InputState>,
    artists: Entity<MultiSelect>,
    producers: Entity<MultiSelect>,
    album: Entity<SingleSelect>,
    track: Entity<InputState>,
    is_single: bool,
    /// Album and track the user had before ticking "Song is a single".
    manual_album: Option<String>,
    manual_track: String,
    /// The song's own artwork, or the one it inherits from its album.
    artwork: Option<PathBuf>,
    _subscriptions: Vec<Subscription>,
}

impl SongForm {
    fn new(
        state: Entity<LibraryState>,
        song: SongReadable,
        window: &mut Window,
        cx: &mut Context<FormDialog<Self>>,
    ) -> Self {
        let (data, library) = {
            let s = state.read(cx);
            (s.data().clone(), s.library().clone())
        };
        let is_single = song.album.as_ref().is_some_and(|a| a.is_single);
        let album_name = song.album.as_ref().map(|a| a.name.clone());
        let track_text = song
            .song
            .track_number
            .map(|t| t.to_string())
            .unwrap_or_default();
        let artist_ids: Vec<i64> = song.artists.iter().map(|a| a.id).collect();
        let producer_ids: Vec<i64> = song.producers.iter().map(|p| p.id).collect();

        let name = cx.new(|cx| {
            InputState::new(window, cx)
                .placeholder("Song Name")
                .default_value(song.song.name.clone())
        });
        let artists =
            cx.new(|cx| MultiSelect::artists("artists", &data.artists, &artist_ids, window, cx));
        let producers = cx.new(|cx| {
            MultiSelect::producers("producers", &data.producers, &producer_ids, window, cx)
        });
        let album = cx.new(|cx| {
            SingleSelect::albums("album", &data.albums, album_name.as_deref(), window, cx)
        });
        let track = cx.new(|cx| {
            InputState::new(window, cx)
                .placeholder(track_text.clone())
                .default_value(track_text.clone())
                .step(1.0)
                .min(1.0)
        });

        let artwork_path = song
            .song
            .artwork_path
            .clone()
            .or_else(|| song.album.as_ref().and_then(|a| a.artwork_path.clone()));
        let artwork = resolve_upload(&library, artwork_path.as_deref());

        let _subscriptions = vec![
            // A single's album name follows the song name.
            cx.subscribe_in(
                &name,
                window,
                |dialog, _, event: &InputEvent, window, cx| {
                    if matches!(event, InputEvent::Change) && dialog.fields.is_single {
                        let name = dialog.fields.name.read(cx).value().to_string();
                        dialog.fields.album.update(cx, |album, cx| {
                            album.set_value(Some(&single_album_name(&name)), window, cx)
                        });
                    }
                },
            ),
            // The "of N" total and the track field's state follow the album.
            cx.subscribe(&album, |_, _, _: &SingleSelectEvent, cx| cx.notify()),
            cx.observe(&track, |_, _, cx| cx.notify()),
        ];

        let mut this = Self {
            state,
            song_id: song.song.id,
            initial: SongFormValues {
                name: String::new(),
                album: None,
                artist_ids: Vec::new(),
                producer_ids: Vec::new(),
                track_number: None,
                is_single,
            },
            name,
            artists,
            producers,
            album,
            track,
            is_single,
            manual_album: None,
            manual_track: track_text,
            artwork,
            _subscriptions,
        };
        // Read the initial values back from the widgets, so the comparison
        // uses the same normalisation as the values read on submit.
        this.initial = this.values(cx);
        this.manual_album = if is_single {
            None
        } else {
            this.initial.album.clone()
        };
        this
    }

    /// The values currently in the form.
    pub(crate) fn values(&self, cx: &App) -> SongFormValues {
        SongFormValues {
            name: self.name.read(cx).value().to_string(),
            album: self.album.read(cx).value(cx),
            artist_ids: self.artists.read(cx).selected_ids(),
            producer_ids: self.producers.read(cx).selected_ids(),
            track_number: parse_track(&self.track.read(cx).value()),
            is_single: self.is_single,
        }
    }

    /// Track number needs an album name (or the single toggle).
    pub(crate) fn track_enabled(&self, cx: &App) -> bool {
        !self.is_single && self.album.read(cx).value(cx).is_some()
    }

    /// Ticks or unticks "Song is a single". Ticking remembers the album and
    /// track and sets "<name> - Single", track 1; unticking restores them.
    pub(crate) fn set_single(
        &mut self,
        checked: bool,
        window: &mut Window,
        cx: &mut Context<FormDialog<Self>>,
    ) {
        if checked == self.is_single {
            return;
        }
        if checked {
            self.manual_album = self.album.read(cx).value(cx);
            self.manual_track = self.track.read(cx).value().to_string();
            let name = self.name.read(cx).value().to_string();
            self.album.update(cx, |album, cx| {
                album.set_value(Some(&single_album_name(&name)), window, cx)
            });
            self.track
                .update(cx, |track, cx| track.set_value("1", window, cx));
        } else {
            let album_name = self.manual_album.clone();
            self.album.update(cx, |album, cx| {
                album.set_value(album_name.as_deref(), window, cx)
            });
            let track_text = self.manual_track.clone();
            self.track
                .update(cx, |track, cx| track.set_value(track_text, window, cx));
        }
        self.is_single = checked;
        cx.notify();
    }
}

impl FormFields for SongForm {
    fn render_fields(
        &mut self,
        busy: bool,
        _: &mut Window,
        cx: &mut Context<FormDialog<Self>>,
    ) -> AnyElement {
        let album_value = self.album.read(cx).value(cx);
        let total = track_total(
            &self.state.read(cx).data().albums,
            album_value.as_deref(),
            self.is_single,
        );
        let track_enabled = self.track_enabled(cx);
        let theme = cx.theme();
        let muted = theme.muted_foreground;

        let field = |label: &'static str| v_flex().gap_2().child(Label::new(label));

        v_flex()
            .gap_6()
            .child(field("Name").child(Input::new(&self.name).id("name").disabled(busy)))
            .child(field("Artist").child(MultiSelectField::new(&self.artists).disabled(busy)))
            .child(field("Producer").child(MultiSelectField::new(&self.producers).disabled(busy)))
            .child(
                field("Album")
                    .child(SingleSelectField::new(&self.album).disabled(busy || self.is_single)),
            )
            .child(
                Checkbox::new("song-is-single")
                    .label("Song is a single")
                    .checked(self.is_single)
                    .disabled(busy)
                    .on_click(cx.listener(|dialog, checked: &bool, window, cx| {
                        dialog.fields.set_single(*checked, window, cx)
                    })),
            )
            .child(
                field("Track Number").child(
                    h_flex()
                        .gap_2()
                        .items_center()
                        .child(div().text_sm().text_color(muted).child("Track"))
                        .child(
                            div().id("track-number").test_support().w(px(120.)).child(
                                NumberInput::new(&self.track).disabled(busy || !track_enabled),
                            ),
                        )
                        .child(div().text_sm().text_color(muted).child("of"))
                        .child(
                            div()
                                .id("track-total")
                                .test_support()
                                .w(px(80.))
                                .h(px(36.))
                                .px_3()
                                .flex()
                                .items_center()
                                .rounded(theme.radius)
                                .border_1()
                                .border_color(theme.input)
                                .text_sm()
                                .text_color(muted)
                                .opacity(0.6)
                                .child(total.to_string()),
                        ),
                ),
            )
            .into_any_element()
    }

    fn render_artwork(
        &mut self,
        _: bool,
        _: &mut Window,
        cx: &mut Context<FormDialog<Self>>,
    ) -> AnyElement {
        let library = self.state.read(cx).library().clone();
        let image = match &self.artwork {
            Some(path) => crate::components::artwork::file_img(path.clone()),
            None => artwork_img(&library, None),
        };
        h_flex()
            .id("song-artwork")
            .test_support()
            .size_full()
            .justify_center()
            .items_start()
            .child(image.size(px(320.)))
            .into_any_element()
    }

    fn submit(&mut self, window: &mut Window, cx: &mut Context<FormDialog<Self>>) -> Submit {
        let values = self.values(cx);
        if values.name.is_empty() {
            return Submit::Abort; // the name is required
        }
        if values == self.initial {
            return Submit::Done; // don't rewrite the song or its file
        }
        let song_id = self.song_id;
        let input = values.to_input(song_id);
        let state = self.state.clone();
        let save = run_action(&state, names::UPDATE_SONG, window, cx, move |lib| {
            lib.update_song(&input)
        });
        Submit::run(
            cx.spawn_in(window, async move |_, cx| -> gpui_kit::Result<()> {
                save.await?;
                // A failed tag write is reported, not raised: the save stands.
                let write = cx.update(|window, cx| {
                    run_action(&state, names::WRITE_SONG_METADATA, window, cx, move |lib| {
                        Ok(lib.write_song_metadata(song_id).is_ok())
                    })
                })?;
                if !write.await? {
                    cx.update(|window, cx| {
                        toast_error(window, cx, "Could not write tags to 1 song")
                    })?;
                }
                Ok(())
            }),
        )
    }
}

#[cfg(test)]
mod tests {
    use std::time::Duration;

    use gpui_kit::component::WindowExt as _;
    use gpui_kit::test::{TestAppContextExt as _, TestWindowExt as _};
    use gpui_kit::{AppContext as _, Context, Entity, TestAppContext, Window};
    use leaks_core::domain::models::{
        AlbumSummary, CreateAlbumInput, CreateArtistInput, CreateSongInput, SongReadable,
    };
    use leaks_core::library::Library;

    use super::{SongForm, open, parse_track, single_album_name, track_total};
    use crate::components::form_dialog::FormDialog;
    use crate::test_support::TestApp;
    use crate::views::songs::tests::{fixture, seed_song};

    type Dialog = Entity<FormDialog<SongForm>>;

    /// Artists Ada (1) and Bea (2); album "Blue" by Ada; song "Night" by Ada,
    /// track 4 of "Blue" (id 1); song "Loose" by Bea, no album (id 2).
    fn seed(lib: &Library) {
        let ada = lib
            .create_artist(&CreateArtistInput {
                name: "Ada".into(),
                ..Default::default()
            })
            .unwrap();
        let bea = lib
            .create_artist(&CreateArtistInput {
                name: "Bea".into(),
                ..Default::default()
            })
            .unwrap();
        let blue = lib
            .create_album(&CreateAlbumInput {
                name: "Blue".into(),
                artist_ids: vec![ada.id],
                ..Default::default()
            })
            .unwrap();
        seed_song(
            lib,
            CreateSongInput {
                name: "Night".into(),
                artist_ids: vec![ada.id],
                album_id: Some(blue.id),
                track_number: Some(4),
                ..Default::default()
            },
            2,
        );
        seed_song(
            lib,
            CreateSongInput {
                name: "Loose".into(),
                artist_ids: vec![bea.id],
                ..Default::default()
            },
            1,
        );
    }

    fn song(lib: &Library, id: i64) -> SongReadable {
        lib.songs_page(100, 0)
            .unwrap()
            .into_iter()
            .find(|s| s.song.id == id)
            .expect("song")
    }

    fn albums(lib: &Library) -> Vec<AlbumSummary> {
        lib.initial_data().unwrap().albums
    }

    async fn open_dialog(cx: &mut TestAppContext, app: &TestApp, id: i64) -> Dialog {
        let song = song(&app.library, id);
        let state = app.state.clone();
        let form = cx
            .update_window(app.window.into(), |_, window, cx| {
                open(state, song, window, cx)
            })
            .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(2), |window, _| {
            window.try_find("dialog").is_some()
        })
        .await;
        form
    }

    fn edit(
        cx: &mut TestAppContext,
        app: &TestApp,
        form: &Dialog,
        f: impl FnOnce(&mut SongForm, &mut Window, &mut Context<FormDialog<SongForm>>),
    ) {
        cx.update_window(app.window.into(), |_, window, cx| {
            form.update(cx, |dialog, cx| f(&mut dialog.fields, window, cx))
        })
        .unwrap();
        cx.run_until_parked();
    }

    async fn submit_and_close(cx: &mut TestAppContext, app: &TestApp) {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("dialog").click("submit", cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(5), |window, cx| {
            !window.has_active_dialog(cx)
        })
        .await;
        cx.run_until_parked();
    }

    fn type_name(cx: &mut TestAppContext, app: &TestApp, text: &str) {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            let mut dialog = window.within("dialog");
            dialog.click("name", cx);
            dialog.press("secondary-a", cx);
            dialog.input(text, cx);
        })
        .unwrap();
        cx.run_until_parked();
    }

    fn file_bytes(lib: &Library, id: i64) -> Vec<u8> {
        std::fs::read(lib.data_dir().join(song(lib, id).song.filepath)).unwrap()
    }

    fn has_notification(cx: &mut TestAppContext, app: &TestApp) -> bool {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.try_find("notification").is_some()
        })
        .unwrap()
    }

    #[test]
    fn helpers_match_the_web_form() {
        assert_eq!(single_album_name("  Night "), "Night - Single");
        assert_eq!(parse_track(" 7 "), Some(7));
        assert_eq!(parse_track(""), None);
        assert_eq!(parse_track("x"), None);
    }

    /// Spec "Nothing changed": open and save leaves the record and the file.
    #[gpui_kit::test]
    async fn saving_unchanged_touches_nothing(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed);
        let before = song(&app.library, 1);
        let bytes = file_bytes(&app.library, 1);
        let form = open_dialog(cx, &app, 1).await;
        let values = form.read_with(cx, |d, cx| d.fields.values(cx));
        assert_eq!(values.album.as_deref(), Some("Blue"));
        assert_eq!(values.track_number, Some(4));
        submit_and_close(cx, &app).await;
        assert_eq!(song(&app.library, 1), before);
        assert_eq!(file_bytes(&app.library, 1), bytes);
    }

    /// Spec "Tags are written after a save".
    #[gpui_kit::test]
    async fn a_changed_song_is_saved_and_its_tags_rewritten(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed);
        let bytes = file_bytes(&app.library, 1);
        open_dialog(cx, &app, 1).await;
        type_name(cx, &app, "Renamed");
        submit_and_close(cx, &app).await;
        let after = song(&app.library, 1);
        assert_eq!(after.song.name, "Renamed");
        assert_eq!(after.album.unwrap().name, "Blue");
        assert_eq!(after.song.track_number, Some(4));
        assert_ne!(file_bytes(&app.library, 1), bytes, "file rewritten");
        assert!(!has_notification(cx, &app));
    }

    /// Spec "Tags are written after a save": a failed write is reported and
    /// the save stands.
    #[gpui_kit::test]
    async fn a_failed_tag_write_is_reported_without_undoing_the_save(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed);
        std::fs::remove_file(
            app.library
                .data_dir()
                .join(song(&app.library, 1).song.filepath),
        )
        .unwrap();
        open_dialog(cx, &app, 1).await;
        type_name(cx, &app, "Saved anyway");
        submit_and_close(cx, &app).await;
        assert_eq!(song(&app.library, 1).song.name, "Saved anyway");
        assert!(has_notification(cx, &app), "tag failure toast");
    }

    /// Spec "Clearing the track number" and "Removing the album".
    #[gpui_kit::test]
    async fn clearing_track_and_album_removes_them(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed);
        let form = open_dialog(cx, &app, 1).await;
        edit(cx, &app, &form, |f, window, cx| {
            f.track.update(cx, |t, cx| t.set_value("", window, cx));
        });
        submit_and_close(cx, &app).await;
        let after = song(&app.library, 1);
        assert_eq!(after.song.track_number, None);
        assert_eq!(after.album.as_ref().unwrap().name, "Blue");

        let form = open_dialog(cx, &app, 1).await;
        edit(cx, &app, &form, |f, window, cx| {
            f.album.update(cx, |a, cx| a.set_value(None, window, cx));
        });
        assert!(!form.read_with(cx, |d, cx| d.fields.track_enabled(cx)));
        submit_and_close(cx, &app).await;
        assert_eq!(song(&app.library, 1).album, None);
    }

    /// Spec "Marking a single", "Unmarking restores earlier values", "Track
    /// total shown" (single), and the album following the song name.
    #[gpui_kit::test]
    async fn single_toggle_saves_and_restores_album_and_track(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed);
        let form = open_dialog(cx, &app, 1).await;
        let values = |cx: &mut TestAppContext| form.read_with(cx, |d, cx| d.fields.values(cx));

        edit(cx, &app, &form, |f, window, cx| {
            f.set_single(true, window, cx)
        });
        let v = values(cx);
        assert_eq!(v.album.as_deref(), Some("Night - Single"));
        assert_eq!(v.track_number, Some(1));
        assert!(v.is_single);
        assert!(!form.read_with(cx, |d, cx| d.fields.track_enabled(cx)));
        assert_eq!(
            track_total(&albums(&app.library), v.album.as_deref(), true),
            1
        );

        edit(cx, &app, &form, |f, window, cx| {
            f.set_single(false, window, cx)
        });
        let v = values(cx);
        assert_eq!(v.album.as_deref(), Some("Blue"));
        assert_eq!(v.track_number, Some(4));
        assert!(!v.is_single);

        // Ticking through the checkbox; the album follows a renamed song.
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("dialog").click("song-is-single", cx);
        })
        .unwrap();
        cx.run_until_parked();
        assert!(values(cx).is_single);
        type_name(cx, &app, "Day");
        assert_eq!(values(cx).album.as_deref(), Some("Day - Single"));
        type_name(cx, &app, "Night");

        submit_and_close(cx, &app).await;
        let after = song(&app.library, 1);
        let album = after.album.unwrap();
        assert_eq!(album.name, "Night - Single");
        assert!(album.is_single);
        assert_eq!(after.song.track_number, Some(1));

        // Reopened, a single unticks to an empty album.
        let form = open_dialog(cx, &app, 1).await;
        let v = form.read_with(cx, |d, cx| d.fields.values(cx));
        assert!(v.is_single);
        assert_eq!(v.album.as_deref(), Some("Night - Single"));
        edit(cx, &app, &form, |f, window, cx| {
            f.set_single(false, window, cx)
        });
        assert_eq!(form.read_with(cx, |d, cx| d.fields.values(cx)).album, None);
    }

    /// Spec "Track number needs an album".
    #[gpui_kit::test]
    async fn track_number_needs_an_album(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed);
        let form = open_dialog(cx, &app, 2).await;
        assert!(!form.read_with(cx, |d, cx| d.fields.track_enabled(cx)));
        edit(cx, &app, &form, |f, window, cx| {
            f.album
                .update(cx, |a, cx| a.set_value(Some("Anything"), window, cx));
        });
        assert!(form.read_with(cx, |d, cx| d.fields.track_enabled(cx)));
    }

    /// Spec "Track total shown": matches by name ignoring case, across all
    /// albums; 1 for a single; 0 without a match.
    #[gpui_kit::test]
    async fn track_total_counts_the_matching_album(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, |lib| {
            seed(lib);
            for i in 0..11 {
                seed_song(
                    lib,
                    CreateSongInput {
                        name: format!("Extra {i}"),
                        album_id: Some(1),
                        ..Default::default()
                    },
                    10 + i,
                );
            }
        });
        let albums = albums(&app.library);
        assert_eq!(track_total(&albums, Some("blue "), false), 12);
        assert_eq!(track_total(&albums, Some("blue"), true), 1);
        assert_eq!(track_total(&albums, Some("Green"), false), 0);
        assert_eq!(track_total(&albums, None, false), 0);
    }

    /// Spec "Matching album exists", "Same name, different artists" and "New
    /// album inherits artwork", through the dialog.
    #[gpui_kit::test]
    async fn album_is_chosen_by_name_and_artists(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, |lib| {
            seed(lib);
            let rel = "uploads/artwork/song-own.png";
            std::fs::copy(fixture("cover.png"), lib.data_dir().join(rel)).unwrap();
            seed_song(
                lib,
                CreateSongInput {
                    name: "Painted".into(),
                    artist_ids: vec![1],
                    artwork_path: Some(rel.into()),
                    ..Default::default()
                },
                0,
            );
        });
        let set_album = |cx: &mut TestAppContext, form: &Dialog, name: &'static str| {
            edit(cx, &app, form, |f, window, cx| {
                f.album
                    .update(cx, |a, cx| a.set_value(Some(name), window, cx));
            });
        };

        // Song 1 (Ada) is on "Blue" by Ada; move song 2 (Bea) to "Blue".
        let form = open_dialog(cx, &app, 2).await;
        set_album(cx, &form, "Blue");
        submit_and_close(cx, &app).await;
        let bea_blue = song(&app.library, 2).album.unwrap();
        assert_ne!(bea_blue.id, 1, "same name, different artists: new album");
        assert_eq!(bea_blue.name, "Blue");
        assert_eq!(albums(&app.library).len(), 2);

        // Song 3 (Ada) typed as "blue" joins Ada's "Blue".
        let form = open_dialog(cx, &app, 3).await;
        set_album(cx, &form, "blue");
        submit_and_close(cx, &app).await;
        assert_eq!(song(&app.library, 3).album.unwrap().id, 1);
        assert_eq!(albums(&app.library).len(), 2, "no album created");

        // Song 3 has its own artwork; a new album takes it.
        let form = open_dialog(cx, &app, 3).await;
        set_album(cx, &form, "Fresh");
        submit_and_close(cx, &app).await;
        let fresh = song(&app.library, 3).album.unwrap();
        assert_eq!(fresh.name, "Fresh");
        assert_eq!(
            fresh.artwork_path,
            song(&app.library, 3).song.artwork_path,
            "new album inherits the song's artwork"
        );
        assert!(fresh.artwork_path.is_some());
    }
}
