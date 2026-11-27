//! Albums section (task 7.5). Port of `inner-view/albums-tab.svelte`: a "+"
//! button that opens the create dialog, then one card per album (newest
//! first) with its artwork or the default image, name, artist names and an
//! actions menu (Edit, Delete). Dropping audio files on a card imports them
//! into that album.

use gpui_kit::base::TestTextExt as _;
use gpui_kit::component::{
    ActiveTheme as _, IconName, Sizable as _, WindowExt as _,
    button::{Button, ButtonVariant, ButtonVariants as _},
    h_flex,
    menu::{DropdownMenu as _, PopupMenu, PopupMenuItem},
    scroll::ScrollableElement as _,
    v_flex,
};
use gpui_kit::prelude::FluentBuilder as _;
use gpui_kit::*;
use leaks_core::domain::models::AlbumSummary;

use crate::actions::{names, run_action};
use crate::components::artwork::artwork_img;
use crate::components::drop_zone::{DropZone, FileKind};
use crate::dialogs::album::{notify_tag_write_failures, open_album_dialog};
use crate::importer;
use crate::state::LibraryState;

/// Card width, as in Svelte (`w-[256px]`, `p-4`, 1 px border).
const CARD_WIDTH: f32 = 256.;
const ARTWORK_SIZE: f32 = CARD_WIDTH - 32. - 2.;

pub struct AlbumsView {
    state: Entity<LibraryState>,
    _observe: Subscription,
}

impl AlbumsView {
    pub fn new(state: Entity<LibraryState>, _window: &mut Window, cx: &mut Context<Self>) -> Self {
        // Re-render whenever the snapshot reloads.
        let _observe = cx.observe(&state, |_, _, cx| cx.notify());
        Self { state, _observe }
    }
}

/// Asks before deleting, then deletes the album (its songs stay, without an
/// album, and their files lose the album's tags) and reports tag failures.
fn confirm_delete(
    state: Entity<LibraryState>,
    album_id: i64,
    album_name: SharedString,
    window: &mut Window,
    cx: &mut App,
) {
    window.open_alert_dialog(cx, move |alert, _, _| {
        let state = state.clone();
        alert
            .title("Delete album?")
            .description(format!(
                "\u{201c}{album_name}\u{201d} will be deleted. Its songs stay in the library without an album."
            ))
            .ok_text("Delete")
            .ok_variant(ButtonVariant::Danger)
            .show_cancel(true)
            .on_ok(move |_, window, cx| {
                delete_album(&state, album_id, window, cx);
                true
            })
    });
}

fn delete_album(state: &Entity<LibraryState>, album_id: i64, window: &mut Window, cx: &mut App) {
    let task = run_action(state, names::DELETE_ALBUM, window, cx, move |lib| {
        lib.delete_album(album_id)
    });
    let window_handle = window.window_handle();
    cx.spawn(async move |cx| {
        if let Ok(batch) = task.await {
            window_handle
                .update(cx, |_, window, cx| {
                    notify_tag_write_failures(window, cx, &batch)
                })
                .ok();
        }
    })
    .detach();
}

fn album_card(state: &Entity<LibraryState>, summary: &AlbumSummary, cx: &App) -> AnyElement {
    let theme = cx.theme();
    let album_id = summary.album.id;
    let library = state.read(cx).library().clone();
    let artists = summary
        .artists
        .iter()
        .map(|a| a.name.as_str())
        .collect::<Vec<_>>()
        .join(", ");

    let menu = {
        let state = state.clone();
        let summary = summary.clone();
        Button::new(("album-menu", album_id as usize))
            .icon(IconName::Ellipsis)
            .ghost()
            .small()
            .dropdown_menu(move |menu: PopupMenu, _, _| {
                let (edit_state, edit_album) = (state.clone(), summary.clone());
                let delete_state = state.clone();
                let delete_name: SharedString = summary.album.name.clone().into();
                menu.label("Actions")
                    .separator()
                    .item(PopupMenuItem::new("Edit").on_click(move |_, window, cx| {
                        open_album_dialog(edit_state.clone(), Some(edit_album.clone()), window, cx);
                    }))
                    .item(
                        PopupMenuItem::element(|_, cx| {
                            div().text_color(cx.theme().danger).child("Delete")
                        })
                        .on_click(move |_, window, cx| {
                            confirm_delete(
                                delete_state.clone(),
                                album_id,
                                delete_name.clone(),
                                window,
                                cx,
                            );
                        }),
                    )
            })
    };

    let drop_state = state.clone();
    div()
        .id(("album-card", album_id as usize))
        .test_support()
        .w(px(CARD_WIDTH))
        .mb_4()
        .p_4()
        .border_1()
        .border_color(theme.border)
        .rounded(theme.radius)
        .child(
            DropZone::new(("album-drop", album_id as usize), FileKind::Audio)
                .on_files(move |paths, window, cx| {
                    importer::start_import(&drop_state, paths, Some(album_id), window, cx)
                })
                .flex()
                .flex_col()
                .gap_2()
                .child(
                    div()
                        .size(px(ARTWORK_SIZE))
                        .rounded_md()
                        .overflow_hidden()
                        .bg(theme.muted)
                        .child(
                            artwork_img(&library, summary.album.artwork_path.as_deref())
                                .size_full(),
                        ),
                )
                .child(
                    h_flex()
                        .justify_between()
                        .items_start()
                        .child(
                            v_flex()
                                .mt_2()
                                .gap_2()
                                .min_w_0()
                                .child(
                                    div()
                                        .text_sm()
                                        .font_weight(FontWeight::MEDIUM)
                                        .child(summary.album.name.clone())
                                        .test_text(summary.album.name.clone()),
                                )
                                .when(!artists.is_empty(), |el| {
                                    el.child(
                                        div()
                                            .text_xs()
                                            .text_color(theme.muted_foreground)
                                            .child(artists.clone())
                                            .test_text(artists),
                                    )
                                }),
                        )
                        .child(menu),
                ),
        )
        .into_any_element()
}

impl Render for AlbumsView {
    fn render(&mut self, _: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let state = self.state.clone();
        let albums = self.state.read(cx).data().albums.clone();
        let cards: Vec<_> = albums
            .iter()
            .map(|album| album_card(&state, album, cx))
            .collect();

        div().id("albums-view").test_support().size_full().child(
            v_flex()
                .id("albums-scroll")
                .size_full()
                .overflow_y_scrollbar()
                .child(
                    h_flex()
                        .gap_4()
                        .child(Button::new("new-album").primary().label("+").on_click(
                            move |_, window, cx| {
                                open_album_dialog(state.clone(), None, window, cx);
                            },
                        )),
                )
                .child(
                    h_flex()
                        .mt_4()
                        .flex_wrap()
                        .items_start()
                        .gap_4()
                        .children(cards),
                ),
        )
    }
}

#[cfg(test)]
mod tests {
    use std::path::{Path, PathBuf};
    use std::time::Duration;

    use gpui_kit::component::WindowExt as _;
    use gpui_kit::test::{TestAppContextExt as _, TestWindowExt as _};
    use gpui_kit::{
        AppContext as _, ElementId, ExternalPaths, FileDropEvent, PlatformInput, TestAppContext,
    };
    use leaks_core::domain::models::{
        AlbumSummary, CreateAlbumInput, CreateArtistInput, CreateSongInput,
    };
    use leaks_core::domain::songs;
    use leaks_core::library::Library;

    use crate::test_support::TestApp;

    fn fixture(name: &str) -> PathBuf {
        Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../core/tests/fixtures")
            .join(name)
    }

    /// Artists Ada (1) and Bea (2); album "Blue" by Ada (genre Rock, 2020)
    /// holding a song with a real MP3 file and a song whose file is missing.
    fn seed(lib: &Library) {
        for name in ["Ada", "Bea"] {
            lib.create_artist(&CreateArtistInput {
                name: name.into(),
                ..Default::default()
            })
            .unwrap();
        }
        let album = lib
            .create_album(&CreateAlbumInput {
                name: "Blue".into(),
                artist_ids: vec![1],
                year: Some(2020),
                genre: Some("Rock".into()),
                is_single: None,
            })
            .unwrap();
        std::fs::copy(
            fixture("clip.mp3"),
            lib.data_dir().join("uploads/songs/clip.mp3"),
        )
        .unwrap();
        for (name, file) in [("One", "clip.mp3"), ("Two", "missing.mp3")] {
            lib.with_connection(|c| {
                songs::create_song(
                    c,
                    &CreateSongInput {
                        name: name.into(),
                        filepath: format!("uploads/songs/{file}"),
                        artist_ids: vec![1],
                        album_id: Some(album.id),
                        ..Default::default()
                    },
                )
            })
            .unwrap();
        }
    }

    fn song_file(app: &TestApp) -> PathBuf {
        app.library.data_dir().join("uploads/songs/clip.mp3")
    }

    fn albums(cx: &mut TestAppContext, app: &TestApp) -> Vec<AlbumSummary> {
        app.state.read_with(cx, |s, _| s.data().albums.clone())
    }

    fn open_albums(cx: &mut TestAppContext, app: &TestApp) {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("sidebar").click("0-0-1", cx);
            window.render_frame(cx);
        })
        .unwrap();
    }

    async fn wait_dialog(cx: &mut TestAppContext, app: &TestApp, open: bool) {
        cx.wait_for(
            app.window.into(),
            Duration::from_secs(5),
            move |window, cx| window.has_active_dialog(cx) == open,
        )
        .await;
        cx.run_until_parked();
    }

    /// Opens the card menu of `album_id` and clicks "Edit" or "Delete".
    async fn card_menu(cx: &mut TestAppContext, app: &TestApp, album_id: i64, label: &str) {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.click(("album-menu", album_id as usize), cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            // Items: the "Actions" label, a separator, Edit, Delete (a
            // custom red element, so it reports no label).
            let mut menu = window.within("popup-menu");
            assert_eq!(menu.find(0usize).label(), Some("Actions"));
            assert_eq!(menu.find(2usize).label(), Some("Edit"));
            let index = if label == "Edit" { 2usize } else { 3usize };
            menu.click(index, cx);
        })
        .unwrap();
        cx.run_until_parked();
    }

    fn set_input(cx: &mut TestAppContext, app: &TestApp, id: &'static str, text: &str) {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            let mut dialog = window.within("dialog");
            dialog.click(id, cx);
            dialog.press("secondary-a", cx);
            dialog.press("backspace", cx);
            if !text.is_empty() {
                dialog.input(text, cx);
            }
        })
        .unwrap();
    }

    fn drop_on(cx: &mut TestAppContext, app: &TestApp, id: impl Into<ElementId>, path: PathBuf) {
        let id = id.into();
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            let position = window.find(id).bounds().center();
            let paths = ExternalPaths(vec![path].into());
            for event in [
                FileDropEvent::Entered { position, paths },
                FileDropEvent::Pending { position },
                FileDropEvent::Submit { position },
            ] {
                window.dispatch_event(PlatformInput::FileDrop(event), cx);
            }
        })
        .unwrap();
        cx.run_until_parked();
    }

    fn click(cx: &mut TestAppContext, app: &TestApp, scope: &'static str, id: &'static str) {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within(scope).click(id, cx);
        })
        .unwrap();
    }

    fn texts(cx: &mut TestAppContext, app: &TestApp) -> Vec<String> {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            gpui_kit::base::test_support::texts(window)
                .iter()
                .map(|t| t.text().to_string())
                .collect()
        })
        .unwrap()
    }

    /// Waits for a toast. Its text is not observable headlessly; the tag
    /// failure text is checked by `dialogs::album`'s unit test.
    async fn wait_toast(cx: &mut TestAppContext, app: &TestApp) {
        cx.wait_for(app.window.into(), Duration::from_secs(5), |window, _| {
            window.try_find("notification").is_some()
        })
        .await;
    }

    fn label_of(cx: &mut TestAppContext, app: &TestApp, id: &'static str) -> Option<String> {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("dialog").find(id).label().map(str::to_string)
        })
        .unwrap()
    }

    /// "Album list": newest first, name and artist names on each card.
    #[gpui_kit::test]
    async fn cards_list_albums_newest_first(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, |lib| {
            seed(lib);
            std::thread::sleep(Duration::from_millis(1100)); // created_at has 1 s resolution
            lib.create_album(&CreateAlbumInput {
                name: "Red".into(),
                artist_ids: vec![2, 1],
                ..Default::default()
            })
            .unwrap();
        });
        open_albums(cx, &app);
        cx.update_window(app.window.into(), |_, window, _| {
            let red = window.find(("album-card", 2usize)).bounds();
            let blue = window.find(("album-card", 1usize)).bounds();
            assert!(red.origin.x < blue.origin.x, "newest first");
        })
        .unwrap();
        let texts = texts(cx, &app);
        for expected in ["Red", "Bea, Ada", "Blue", "Ada"] {
            assert!(texts.iter().any(|t| t == expected), "card shows {expected}");
        }
    }

    /// "Album needs an artist": not created, the user is told why, the
    /// dialog keeps the input.
    #[gpui_kit::test]
    async fn create_without_artist_is_refused(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);
        open_albums(cx, &app);
        click(cx, &app, "albums-view", "new-album");
        wait_dialog(cx, &app, true).await;
        assert_eq!(label_of(cx, &app, "submit").as_deref(), Some("Create"));
        set_input(cx, &app, "name", "Solo");
        click(cx, &app, "dialog", "submit");
        // The toast text ("CreateAlbum: album must have at least one
        // artist") is not observable headlessly; `actions::error_message`
        // and the core error are tested on their own.
        wait_toast(cx, &app).await;
        cx.run_until_parked();
        assert!(albums(cx, &app).is_empty());
        cx.update_window(app.window.into(), |_, window, cx| {
            assert!(window.has_active_dialog(cx));
            assert_eq!(window.within("dialog").find("name").value(), Some("Solo"));
        })
        .unwrap();
    }

    /// Create with an artist, year and a dropped image: the album exists with
    /// its artwork and the dialog closes.
    #[gpui_kit::test]
    async fn create_with_artist_and_dropped_artwork(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, |lib| {
            lib.create_artist(&CreateArtistInput {
                name: "Ada".into(),
                ..Default::default()
            })
            .unwrap();
        });
        open_albums(cx, &app);
        click(cx, &app, "albums-view", "new-album");
        wait_dialog(cx, &app, true).await;
        set_input(cx, &app, "name", "Green");
        set_input(cx, &app, "year", "2019");
        cx.update_window(app.window.into(), |_, window, cx| {
            window.within("dialog").click("artists", cx);
            window.input("Ad", cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.press("enter", cx);
            window.press("escape", cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("form-tabs").click(1usize, cx);
        })
        .unwrap();
        cx.run_until_parked();
        assert!(texts(cx, &app).iter().any(|t| t == "Upload Album Art"));
        drop_on(cx, &app, "artwork", fixture("cover.png"));
        assert!(
            !texts(cx, &app).iter().any(|t| t == "Upload Album Art"),
            "the dropped image replaces the placeholder"
        );
        click(cx, &app, "dialog", "submit");
        wait_dialog(cx, &app, false).await;

        let albums = albums(cx, &app);
        assert_eq!(albums.len(), 1);
        let album = &albums[0];
        assert_eq!(album.album.name, "Green");
        assert_eq!(album.album.year, Some(2019));
        assert_eq!(album.album.genre, None);
        assert_eq!(album.artists[0].name, "Ada");
        let artwork = album.album.artwork_path.as_deref().expect("artwork stored");
        assert!(app.library.upload_file_path(artwork).unwrap().exists());
    }

    /// "Editing with nothing changed": no record and no file is modified.
    #[gpui_kit::test]
    async fn edit_with_nothing_changed_touches_nothing(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed);
        let before_bytes = std::fs::read(song_file(&app)).unwrap();
        let before = albums(cx, &app);
        open_albums(cx, &app);
        card_menu(cx, &app, 1, "Edit").await;
        wait_dialog(cx, &app, true).await;
        assert_eq!(
            label_of(cx, &app, "submit").as_deref(),
            Some("Save Changes")
        );
        click(cx, &app, "dialog", "submit");
        wait_dialog(cx, &app, false).await;
        assert_eq!(albums(cx, &app), before);
        assert_eq!(std::fs::read(song_file(&app)).unwrap(), before_bytes);
        cx.update_window(app.window.into(), |_, window, _| {
            assert!(window.try_find("notification").is_none());
        })
        .unwrap();
    }

    /// "Editing rewrites the songs' tags": the genre reaches the file and the
    /// one unwritable file is reported; an emptied year is cleared and an
    /// empty artist selection keeps the album's artists.
    #[gpui_kit::test]
    async fn edit_rewrites_tags_and_reports_failures(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed);
        open_albums(cx, &app);
        card_menu(cx, &app, 1, "Edit").await;
        wait_dialog(cx, &app, true).await;
        set_input(cx, &app, "genre", "Jazz");
        set_input(cx, &app, "year", "");
        // Removing every artist keeps the album's existing artists.
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("artists").click(("chip-x", 0usize), cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(
                window
                    .within("artists")
                    .try_find(("chip-x", 0usize))
                    .is_none()
            );
        })
        .unwrap();
        click(cx, &app, "dialog", "submit");
        wait_dialog(cx, &app, false).await;
        wait_toast(cx, &app).await; // "Could not write tags to 1 song"

        let album = albums(cx, &app).remove(0);
        assert_eq!(album.album.genre.as_deref(), Some("Jazz"));
        assert_eq!(album.album.year, None);
        assert_eq!(album.artists[0].name, "Ada", "artists kept");
        let tags = leaks_core::metadata::read_metadata(song_file(&app)).unwrap();
        assert_eq!(tags.genre.as_deref(), Some("Jazz"));
        assert_eq!(tags.album.as_deref(), Some("Blue"));
    }

    /// "New artwork reaches the files".
    #[gpui_kit::test]
    async fn new_artwork_reaches_the_files(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed);
        assert!(
            leaks_core::metadata::read_metadata(song_file(&app))
                .unwrap()
                .artwork
                .is_none()
        );
        open_albums(cx, &app);
        card_menu(cx, &app, 1, "Edit").await;
        wait_dialog(cx, &app, true).await;
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("form-tabs").click(1usize, cx);
        })
        .unwrap();
        cx.run_until_parked();
        drop_on(cx, &app, "artwork", fixture("cover.png"));
        click(cx, &app, "dialog", "submit");
        wait_dialog(cx, &app, false).await;
        wait_toast(cx, &app).await; // "Could not write tags to 1 song"

        let album = albums(cx, &app).remove(0);
        assert!(
            album.album.artwork_path.is_some(),
            "album shows new artwork"
        );
        let tags = leaks_core::metadata::read_metadata(song_file(&app)).unwrap();
        assert!(tags.artwork.is_some(), "song file carries the artwork");
    }

    /// "Songs survive" and "A file cannot be rewritten": confirm, then the
    /// album is gone, its songs stay without an album, the failure is told.
    #[gpui_kit::test]
    async fn delete_keeps_songs_and_reports_failures(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed);
        open_albums(cx, &app);
        card_menu(cx, &app, 1, "Delete").await;
        wait_dialog(cx, &app, true).await;
        assert_eq!(label_of(cx, &app, "ok").as_deref(), Some("Delete"));
        assert_eq!(
            albums(cx, &app).len(),
            1,
            "nothing deleted before confirming"
        );
        click(cx, &app, "dialog", "ok");
        wait_dialog(cx, &app, false).await;
        wait_toast(cx, &app).await; // "Could not write tags to 1 song"

        assert!(albums(cx, &app).is_empty());
        let songs = app.state.read_with(cx, |s, _| s.data().songs.clone());
        assert_eq!(songs.len(), 2);
        assert!(songs.iter().all(|s| s.album.is_none()));
        let tags = leaks_core::metadata::read_metadata(song_file(&app)).unwrap();
        assert_eq!(tags.album, None, "file no longer carries the album");
        let links: i64 = app.library.with_connection(|c| {
            c.query_row("SELECT COUNT(*) FROM album_artists", [], |r| r.get(0))
                .unwrap()
        });
        assert_eq!(links, 0, "the album's artist credits are gone");
    }

    /// Cancelling the confirmation deletes nothing.
    #[gpui_kit::test]
    async fn delete_cancel_keeps_the_album(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed);
        open_albums(cx, &app);
        card_menu(cx, &app, 1, "Delete").await;
        wait_dialog(cx, &app, true).await;
        click(cx, &app, "dialog", "cancel");
        wait_dialog(cx, &app, false).await;
        assert_eq!(albums(cx, &app).len(), 1);
    }
}
