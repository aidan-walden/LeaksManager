//! Songs section (tasks 7.1, 7.2, drop wiring for 7.9). Port of
//! `inner-view/songs-tab.svelte`, `columns.ts`, `table/song-hover.svelte` and
//! `features/song-row-actions.svelte`.
//!
//! - A table of the current songs page (Title, Artist, Album, actions), read
//!   from [`LibraryState::page_songs`]; the pager drives
//!   [`LibraryState::set_page`], which clamps with `paging::clamp_songs_page`.
//! - Hovering a title shows the song preview; the row menu offers Edit, Show
//!   in File Explorer and Delete.
//! - Dropping audio files on the view starts an import (`importer`).

use std::sync::Arc;

use gpui_kit::component::{
    ActiveTheme as _, IconName, Sizable as _, StyledExt as _,
    button::{Button, ButtonVariants as _},
    h_flex,
    hover_card::HoverCard,
    menu::{DropdownMenu as _, PopupMenu, PopupMenuItem},
    pagination::Pagination,
    table::{Column, DataTable, TableDelegate, TableState},
    v_flex,
};
use gpui_kit::prelude::FluentBuilder as _;
use gpui_kit::*;
use leaks_core::domain::models::SongReadable;
use leaks_core::library::Library;

use crate::actions::{error_message, names, run_action, toast_error};
use crate::components::artwork::resolve_upload;
use crate::components::drop_zone::{DropZone, FileKind};
use crate::dialogs::song::open_song_dialog;
use crate::importer;
use crate::state::LibraryState;

pub struct SongsView {
    state: Entity<LibraryState>,
    table: Entity<TableState<SongsTable>>,
    _observe: Subscription,
}

impl SongsView {
    pub fn new(state: Entity<LibraryState>, window: &mut Window, cx: &mut Context<Self>) -> Self {
        let (library, rows) = {
            let s = state.read(cx);
            (s.library().clone(), s.page_songs().to_vec())
        };
        let delegate = SongsTable {
            state: state.clone(),
            library,
            rows,
        };
        let table = cx.new(|cx| TableState::new(delegate, window, cx));
        // Re-render (and refill the table) whenever the snapshot reloads.
        let _observe = cx.observe(&state, |this: &mut Self, state, cx| {
            let rows = state.read(cx).page_songs().to_vec();
            this.table.update(cx, |table, cx| {
                table.delegate_mut().rows = rows;
                table.refresh(cx);
            });
            cx.notify();
        });
        debug_start_hooks(&state, window, cx);
        Self {
            state,
            table,
            _observe,
        }
    }

    fn show_page(&mut self, page: usize, cx: &mut Context<Self>) {
        self.state
            .update(cx, |state, cx| state.set_page(page, cx))
            .detach();
    }
}

/// Development-only start-up hooks for screenshots, which cannot click:
/// `LEAKS_MANAGER_SONGS_PAGE=<1-based page>` opens that page and
/// `LEAKS_MANAGER_SONGS_EDIT=1` opens the edit dialog for the first song shown.
#[cfg(debug_assertions)]
fn debug_start_hooks(
    state: &Entity<LibraryState>,
    window: &mut Window,
    cx: &mut Context<SongsView>,
) {
    if let Some(page) = std::env::var("LEAKS_MANAGER_SONGS_PAGE")
        .ok()
        .and_then(|p| p.parse::<usize>().ok())
    {
        state
            .update(cx, |s, cx| s.set_page(page.saturating_sub(1), cx))
            .detach();
    }
    if std::env::var_os("LEAKS_MANAGER_SONGS_EDIT").is_some() {
        let state = state.clone();
        cx.spawn_in(window, async move |_, cx| {
            cx.background_executor()
                .timer(std::time::Duration::from_millis(800))
                .await;
            cx.update(|window, cx| {
                let song = state.read(cx).page_songs().first().cloned();
                if let Some(song) = song {
                    open_song_dialog(state.clone(), song, window, cx);
                }
            })
            .ok();
        })
        .detach();
    }
}

#[cfg(not(debug_assertions))]
fn debug_start_hooks(_: &Entity<LibraryState>, _: &mut Window, _: &mut Context<SongsView>) {}

impl Render for SongsView {
    fn render(&mut self, _: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let state = self.state.read(cx);
        let count = state.data().songs_count;
        let page = state.page();
        let total_pages = state.total_pages();
        let drop_state = self.state.clone();

        // The songs table is a drop target but not clickable (`clickable={false}`).
        DropZone::new("songs-drop", FileKind::Audio)
            .on_files(move |paths, window, cx| {
                importer::start_import(&drop_state, paths, None, window, cx)
            })
            .size_full()
            .flex()
            .flex_col()
            .gap_2()
            .child(
                div()
                    .id("songs-view")
                    .test_support()
                    .flex_1()
                    .min_h_0()
                    .child(DataTable::new(&self.table).bordered(true)),
            )
            .child(
                h_flex()
                    .flex_none()
                    .justify_between()
                    .items_center()
                    .child(
                        div()
                            .text_sm()
                            .text_color(cx.theme().muted_foreground)
                            .child(if count == 1 {
                                "1 song".to_string()
                            } else {
                                format!("{count} songs")
                            }),
                    )
                    .child(
                        Pagination::new("pages")
                            .current_page(page + 1)
                            .total_pages(total_pages)
                            .on_click(cx.listener(|this, page: &usize, _, cx| {
                                this.show_page(page.saturating_sub(1), cx)
                            })),
                    ),
            )
    }
}

/// Table delegate holding the current page's rows.
struct SongsTable {
    state: Entity<LibraryState>,
    library: Arc<Library>,
    rows: Vec<SongReadable>,
}

const COL_TITLE: usize = 0;
const COL_ARTIST: usize = 1;
const COL_ALBUM: usize = 2;
const COL_ACTIONS: usize = 3;

impl TableDelegate for SongsTable {
    fn columns_count(&self, _: &App) -> usize {
        4
    }

    fn rows_count(&self, _: &App) -> usize {
        self.rows.len()
    }

    fn column(&self, col_ix: usize, _: &App) -> Column {
        match col_ix {
            COL_TITLE => Column::new("name", "Title").width(px(320.)),
            COL_ARTIST => Column::new("artist", "Artist").width(px(260.)),
            COL_ALBUM => Column::new("album", "Album").width(px(260.)),
            _ => Column::new("actions", "")
                .width(px(56.))
                .resizable(false)
                .movable(false),
        }
    }

    fn render_td(
        &mut self,
        row_ix: usize,
        col_ix: usize,
        _: &mut Window,
        cx: &mut Context<TableState<Self>>,
    ) -> impl IntoElement {
        let Some(song) = self.rows.get(row_ix) else {
            return div().into_any_element();
        };
        match col_ix {
            COL_TITLE => song_hover(song, &self.library, cx).into_any_element(),
            COL_ARTIST => div()
                .truncate()
                .child(song.artist.clone())
                .into_any_element(),
            COL_ALBUM => div()
                .truncate()
                .child(
                    song.album
                        .as_ref()
                        .map(|a| a.name.clone())
                        .unwrap_or_default(),
                )
                .into_any_element(),
            COL_ACTIONS => row_actions(song, &self.state).into_any_element(),
            _ => div().into_any_element(),
        }
    }

    fn cell_label(&self, row_ix: usize, col_ix: usize, _: &App) -> Option<SharedString> {
        let song = self.rows.get(row_ix)?;
        match col_ix {
            COL_TITLE => Some(song.song.name.clone().into()),
            COL_ARTIST => Some(song.artist.clone().into()),
            COL_ALBUM => song.album.as_ref().map(|a| a.name.clone().into()),
            _ => None,
        }
    }

    fn render_empty(
        &mut self,
        _: &mut Window,
        cx: &mut Context<TableState<Self>>,
    ) -> impl IntoElement {
        h_flex()
            .id("songs-empty")
            .test_support()
            .size_full()
            .justify_center()
            .text_sm()
            .text_color(cx.theme().muted_foreground)
            .child("No results.")
    }
}

/// What the hover preview shows for a song (`song-hover.svelte`).
#[derive(Debug, Clone, PartialEq)]
pub(crate) struct SongPreview {
    pub title: String,
    pub artist: String,
    /// "Prod. A, B", or `None` without producers.
    pub producers: Option<String>,
    pub album: Option<String>,
    /// The album's stored artwork path, if the album has artwork.
    pub artwork_path: Option<String>,
}

impl SongPreview {
    pub fn of(song: &SongReadable) -> Self {
        let producers = song
            .producers
            .iter()
            .map(|p| p.name.as_str())
            .collect::<Vec<_>>()
            .join(", ");
        let album = song.album.as_ref();
        Self {
            title: song.song.name.clone(),
            artist: song.artist.clone(),
            producers: (!producers.is_empty()).then(|| format!("Prod. {producers}")),
            album: album.map(|a| a.name.clone()).filter(|n| !n.is_empty()),
            artwork_path: album
                .and_then(|a| a.artwork_path.clone())
                .filter(|p| !p.trim().is_empty()),
        }
    }
}

fn song_hover(song: &SongReadable, library: &Arc<Library>, cx: &App) -> HoverCard {
    let preview = SongPreview::of(song);
    // Resolve the artwork through the uploads guard once, not per frame.
    let artwork = resolve_upload(library, preview.artwork_path.as_deref());
    let hover_bg = cx.theme().foreground;
    HoverCard::new(("song-hover", song.song.id as u64))
        .trigger(
            div()
                .id(("song-title", song.song.id as u64))
                .test_support()
                .truncate()
                .cursor_pointer()
                .hover(move |style| style.underline().text_decoration_color(hover_bg))
                .child(preview.title.clone()),
        )
        .content(move |_, _, cx| song_preview(&preview, artwork.clone(), cx))
}

fn song_preview(
    preview: &SongPreview,
    artwork: Option<std::path::PathBuf>,
    cx: &App,
) -> impl IntoElement + use<> {
    let muted = cx.theme().muted_foreground;
    h_flex()
        .id("song-preview")
        .test_support()
        .min_w(px(320.))
        .max_w(px(400.))
        .gap_4()
        .items_start()
        .child(
            v_flex()
                .flex_1()
                .min_w_0()
                .gap_1()
                .child(div().text_sm().font_semibold().child(preview.title.clone()))
                .child(
                    div()
                        .text_sm()
                        .italic()
                        .text_color(muted)
                        .child(preview.artist.clone()),
                )
                .when_some(preview.producers.clone(), |el, producers| {
                    el.child(
                        div()
                            .id("song-preview-producers")
                            .test_support()
                            .pt_2()
                            .text_xs()
                            .text_color(muted)
                            .child(producers),
                    )
                })
                .when_some(preview.album.clone(), |el, album| {
                    el.child(
                        div()
                            .id("song-preview-album")
                            .test_support()
                            .pt_2()
                            .text_xs()
                            .text_color(muted)
                            .child(album),
                    )
                }),
        )
        .when_some(artwork, |el, path| {
            el.child(
                div()
                    .id("song-preview-artwork")
                    .test_support()
                    .flex_none()
                    .w(px(96.))
                    .child(img(path).w(px(96.)).object_fit(ObjectFit::Contain)),
            )
        })
}

fn row_actions(song: &SongReadable, state: &Entity<LibraryState>) -> impl IntoElement {
    let song = song.clone();
    let state = state.clone();
    Button::new(("song-menu", song.song.id as u64))
        .icon(IconName::Ellipsis)
        .ghost()
        .small()
        .dropdown_menu(move |menu: PopupMenu, _, _| {
            let (edit_state, edit_song) = (state.clone(), song.clone());
            let reveal_state = state.clone();
            let reveal_path = song.song.filepath.clone();
            let delete_state = state.clone();
            let song_id = song.song.id;
            menu.label("Actions")
                .separator()
                .item(PopupMenuItem::new("Edit").on_click(move |_, window, cx| {
                    open_song_dialog(edit_state.clone(), edit_song.clone(), window, cx);
                }))
                .item(
                    PopupMenuItem::new("Show in File Explorer").on_click(move |_, window, cx| {
                        show_in_file_explorer(&reveal_state, &reveal_path, window, cx);
                    }),
                )
                .item(
                    PopupMenuItem::element(|_, cx| {
                        div().text_color(cx.theme().danger).child("Delete")
                    })
                    .on_click(move |_, window, cx| {
                        delete_song(&delete_state, song_id, window, cx);
                    }),
                )
        })
}

/// Reveals a stored song file, resolved through the uploads guard.
fn show_in_file_explorer(
    state: &Entity<LibraryState>,
    rel_path: &str,
    window: &mut Window,
    cx: &mut App,
) {
    let library = state.read(cx).library().clone();
    match library.upload_file_path(rel_path) {
        Ok(path) => cx.reveal_path(&path),
        Err(err) => toast_error(
            window,
            cx,
            error_message(names::SHOW_IN_FILE_EXPLORER, &err),
        ),
    }
}

/// Deletes the song (and its file); the reload moves to the last remaining
/// page if the current one is gone.
fn delete_song(state: &Entity<LibraryState>, song_id: i64, window: &mut Window, cx: &mut App) {
    run_action(state, names::DELETE_SONG, window, cx, move |lib| {
        lib.delete_song(song_id)
    })
    .detach();
}

#[cfg(test)]
pub(crate) mod tests {
    use std::path::PathBuf;
    use std::time::Duration;

    use gpui_kit::component::WindowExt as _;
    use gpui_kit::test::{TestAppContextExt as _, TestWindowExt as _};
    use gpui_kit::{AppContext as _, ElementId, TestAppContext};
    use leaks_core::domain::models::{
        CreateAlbumInput, CreateArtistInput, CreateProducerInput, CreateSongInput,
    };
    use leaks_core::domain::songs::create_song;
    use leaks_core::library::Library;

    use super::SongPreview;
    use crate::test_support::TestApp;

    /// Menu item positions inside `"popup-menu"` (the label and the separator
    /// count): Edit, Show in File Explorer, Delete.
    pub const MENU_EDIT: usize = 2;
    pub const MENU_DELETE: usize = 4;

    pub fn fixture(name: &str) -> PathBuf {
        PathBuf::from(env!("CARGO_MANIFEST_DIR")).join(format!("../core/tests/fixtures/{name}"))
    }

    /// Creates a song whose file is a copy of `clip.mp3` in the uploads, with
    /// `created_at = order` (so a higher `order` lists first).
    pub fn seed_song(lib: &Library, input: CreateSongInput, order: i64) -> i64 {
        let rel = format!("uploads/songs/{order}-{}.mp3", input.name.replace(' ', "_"));
        std::fs::copy(fixture("clip.mp3"), lib.data_dir().join(&rel)).expect("copy fixture");
        let input = CreateSongInput {
            filepath: rel,
            ..input
        };
        lib.with_connection(|c| {
            let song = create_song(c, &input).expect("create song");
            c.execute_batch(&format!(
                "UPDATE songs SET created_at = {order}, updated_at = {order} WHERE id = {}",
                song.id
            ))
            .expect("set created_at");
            song.id
        })
    }

    /// `n` songs "Song 1" .. "Song n" by one artist, "Song n" newest.
    pub fn seed_songs(lib: &Library, n: i64) {
        let artist = lib
            .create_artist(&CreateArtistInput {
                name: "Ada".into(),
                ..Default::default()
            })
            .unwrap();
        for i in 1..=n {
            seed_song(
                lib,
                CreateSongInput {
                    name: format!("Song {i}"),
                    artist_ids: vec![artist.id],
                    ..Default::default()
                },
                1000 + i,
            );
        }
    }

    fn page_names(cx: &mut TestAppContext, app: &TestApp) -> (usize, Vec<String>) {
        app.state.read_with(cx, |s, _| {
            (
                s.page(),
                s.page_songs().iter().map(|s| s.song.name.clone()).collect(),
            )
        })
    }

    fn click_page(cx: &mut TestAppContext, app: &TestApp, page: usize) {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("pages").click(page, cx);
        })
        .unwrap();
    }

    pub fn click_menu(cx: &mut TestAppContext, app: &TestApp, song_id: i64, item: usize) {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.click(ElementId::from(("song-menu", song_id as u64)), cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("popup-menu").click(item, cx);
        })
        .unwrap();
        cx.run_until_parked();
    }

    async fn wait_page(cx: &mut TestAppContext, app: &TestApp, page: usize, rows: usize) {
        let state = app.state.clone();
        for _ in 0..200 {
            cx.run_until_parked();
            let ok = state.read_with(cx, |s, _| s.page() == page && s.page_songs().len() == rows);
            if ok {
                return;
            }
            cx.background_executor
                .timer(Duration::from_millis(10))
                .await;
        }
        panic!(
            "expected page {page} with {rows} rows, got {:?}",
            page_names(cx, app)
        );
    }

    /// Spec "First page on launch": 60 songs, 25 newest shown, 3 pages; the
    /// pager moves to page 2.
    #[gpui_kit::test]
    async fn pages_through_sixty_songs(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, |lib| seed_songs(lib, 60));
        let (page, names) = page_names(cx, &app);
        assert_eq!(page, 0);
        assert_eq!(names.len(), 25);
        assert_eq!(names[0], "Song 60");
        assert_eq!(names[24], "Song 36");
        assert_eq!(app.state.read_with(cx, |s, _| s.total_pages()), 3);
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            // Pager buttons for 3 pages, rows rendered in the table.
            assert!(window.within("pages").try_find(3usize).is_some());
            assert!(
                window
                    .try_find(ElementId::from(("song-title", 60u64)))
                    .is_some()
            );
        })
        .unwrap();

        click_page(cx, &app, 2);
        wait_page(cx, &app, 1, 25).await;
        assert_eq!(page_names(cx, &app).1[0], "Song 35");
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(
                window
                    .try_find(ElementId::from(("song-title", 35u64)))
                    .is_some()
            );
            assert!(
                window
                    .try_find(ElementId::from(("song-title", 60u64)))
                    .is_none()
            );
        })
        .unwrap();

        click_page(cx, &app, 3);
        wait_page(cx, &app, 2, 10).await;
        assert_eq!(page_names(cx, &app).1.last().unwrap(), "Song 1");
    }

    /// Spec "Page disappears after a deletion" and "Song and file removed":
    /// deleting the only song on the last page moves to the new last page,
    /// and the song's file leaves the uploads folder.
    #[gpui_kit::test]
    async fn deleting_the_last_row_of_the_last_page_moves_back(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, |lib| seed_songs(lib, 26));
        click_page(cx, &app, 2);
        wait_page(cx, &app, 1, 1).await;
        let (song_id, rel) = app.state.read_with(cx, |s, _| {
            let song = &s.page_songs()[0].song;
            (song.id, song.filepath.clone())
        });
        let file = app.library.data_dir().join(&rel);
        assert!(file.exists());

        click_menu(cx, &app, song_id, super::tests::MENU_DELETE);
        wait_page(cx, &app, 0, 25).await;
        assert!(!file.exists(), "the audio file is removed");
        assert_eq!(app.state.read_with(cx, |s, _| s.data().songs_count), 25);
        let credits: i64 = app.library.with_connection(|c| {
            c.query_row(
                "SELECT COUNT(*) FROM song_artists WHERE song_id = ?1",
                [song_id],
                |r| r.get(0),
            )
            .unwrap()
        });
        assert_eq!(credits, 0, "credits are gone");
    }

    /// Spec "Library becomes empty" and "File already missing".
    #[gpui_kit::test]
    async fn deleting_the_last_song_shows_an_empty_first_page(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, |lib| seed_songs(lib, 1));
        let (song_id, rel) = app.state.read_with(cx, |s, _| {
            let song = &s.page_songs()[0].song;
            (song.id, song.filepath.clone())
        });
        std::fs::remove_file(app.library.data_dir().join(rel)).unwrap();
        click_menu(cx, &app, song_id, MENU_DELETE);
        wait_page(cx, &app, 0, 0).await;
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(window.try_find("songs-empty").is_some(), "No results.");
            assert!(window.try_find("notification").is_none(), "no error");
        })
        .unwrap();
    }

    #[gpui_kit::test]
    async fn edit_menu_opens_the_song_dialog(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, |lib| seed_songs(lib, 2));
        click_menu(cx, &app, 2, MENU_EDIT);
        cx.wait_for(app.window.into(), Duration::from_secs(2), |window, cx| {
            window.has_active_dialog(cx) && window.try_find("song-is-single").is_some()
        })
        .await;
    }

    fn seed_preview_songs(lib: &Library) {
        let ada = lib
            .create_artist(&CreateArtistInput {
                name: "Ada".into(),
                ..Default::default()
            })
            .unwrap();
        let fox = lib
            .create_producer(&CreateProducerInput {
                name: "Fox".into(),
                ..Default::default()
            })
            .unwrap();
        let gil = lib
            .create_producer(&CreateProducerInput {
                name: "Gil".into(),
                ..Default::default()
            })
            .unwrap();
        let album = lib
            .create_album(&CreateAlbumInput {
                name: "Blue".into(),
                artist_ids: vec![ada.id],
                ..Default::default()
            })
            .unwrap();
        lib.set_album_artwork(album.id, &fixture("cover.png"))
            .unwrap();
        seed_song(
            lib,
            CreateSongInput {
                name: "Credited".into(),
                artist_ids: vec![ada.id],
                producer_ids: vec![fox.id, gil.id],
                album_id: Some(album.id),
                ..Default::default()
            },
            2,
        );
        seed_song(
            lib,
            CreateSongInput {
                name: "Bare".into(),
                artist_ids: vec![ada.id],
                ..Default::default()
            },
            1,
        );
    }

    /// Spec "Song with producers and album artwork" / "Song with no
    /// producers or album": the preview content and the hover itself.
    #[gpui_kit::test]
    async fn hover_preview_shows_credits_album_and_artwork(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed_preview_songs);
        let songs = app.state.read_with(cx, |s, _| s.page_songs().to_vec());
        let credited = SongPreview::of(&songs[0]);
        assert_eq!(credited.title, "Credited");
        assert_eq!(credited.artist, "Ada");
        assert_eq!(credited.producers.as_deref(), Some("Prod. Fox, Gil"));
        assert_eq!(credited.album.as_deref(), Some("Blue"));
        assert!(credited.artwork_path.is_some());
        let bare = SongPreview::of(&songs[1]);
        assert_eq!(
            bare,
            SongPreview {
                title: "Bare".into(),
                artist: "Ada".into(),
                producers: None,
                album: None,
                artwork_path: None,
            }
        );

        let credited_id = songs[0].song.id as u64;
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.hover(ElementId::from(("song-title", credited_id)), cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(3), |window, _| {
            window.try_find("song-preview").is_some()
        })
        .await;
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            let preview = window.within("song-preview");
            assert!(preview.try_find("song-preview-producers").is_some());
            assert!(preview.try_find("song-preview-album").is_some());
            assert!(preview.try_find("song-preview-artwork").is_some());
        })
        .unwrap();
    }
}
