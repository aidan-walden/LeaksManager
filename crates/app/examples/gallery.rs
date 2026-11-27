//! Throwaway UI spike gallery (task 1.4). Not part of the app.
//!
//! Run:   cargo run -p leaks-manager --example gallery
//! Test:  cargo test -p leaks-manager --example gallery
//!
//! `GALLERY_SCENE` selects a start-up state so a screenshot can show things
//! that otherwise need a pointer: `dialog`, `toast`, `collapsed`, `dark`,
//! `prompt`, `light`. Anything else (or unset) shows the plain gallery.

use std::path::{Path, PathBuf};
use std::time::Duration;

use gpui_kit::component::{
    ActiveTheme as _, Disableable as _, IconName, IndexPath, Sizable as _, Theme, ThemeMode,
    WindowExt as _,
    badge::Badge,
    button::{Button, ButtonVariant, ButtonVariants as _},
    checkbox::Checkbox,
    combobox::{Combobox, ComboboxEvent, ComboboxState},
    dialog::DialogFooter,
    h_flex,
    hover_card::HoverCard,
    input::{Input, InputState, NumberInput},
    label::Label,
    menu::{DropdownMenu as _, PopupMenu, PopupMenuItem},
    notification::Notification,
    pagination::Pagination,
    progress::Progress,
    scroll::ScrollableElement as _,
    searchable_list::{SearchableListDelegate, SearchableListItem, SearchableVec},
    sidebar::{
        Sidebar, SidebarCollapsible, SidebarGroup, SidebarMenu, SidebarMenuItem,
        SidebarToggleButton,
    },
    tab::{Tab, TabBar},
    table::{Column, DataTable, TableDelegate, TableState},
    tag::Tag,
    v_flex,
};
use gpui_kit::prelude::FluentBuilder as _;
use gpui_kit::*;

const PAGE_SIZE: usize = 8;
const TOTAL_SONGS: usize = 53;
const IMAGE_EXTENSIONS: &[&str] = &["png", "jpg", "jpeg", "webp", "gif", "bmp"];

/// Counts menu item activations so headless tests can see them.
static MENU_CLICKS: std::sync::atomic::AtomicUsize = std::sync::atomic::AtomicUsize::new(0);

fn log(msg: impl AsRef<str>) {
    println!("[gallery] {}", msg.as_ref());
}

fn scene() -> String {
    std::env::var("GALLERY_SCENE").unwrap_or_default()
}

// ---------------------------------------------------------------------------
// Table with external paging
// ---------------------------------------------------------------------------

/// The delegate only holds the rows of the current page; paging happens
/// outside the table (as `listSongsPage` does today).
struct SongsPage {
    rows: Vec<(usize, String, String)>,
}

impl SongsPage {
    fn load(page: usize) -> Self {
        let start = (page - 1) * PAGE_SIZE;
        let end = (start + PAGE_SIZE).min(TOTAL_SONGS);
        Self {
            rows: (start..end)
                .map(|i| {
                    (
                        i + 1,
                        format!("Song {}", i + 1),
                        format!("Artist {}", i % 5 + 1),
                    )
                })
                .collect(),
        }
    }
}

impl TableDelegate for SongsPage {
    fn columns_count(&self, _: &App) -> usize {
        4
    }

    fn rows_count(&self, _: &App) -> usize {
        self.rows.len()
    }

    fn column(&self, col_ix: usize, _: &App) -> Column {
        match col_ix {
            0 => Column::new("id", "#").width(px(50.)),
            1 => Column::new("title", "Title").width(px(220.)),
            2 => Column::new("artist", "Artist").width(px(160.)),
            _ => Column::new("actions", "").width(px(60.)),
        }
    }

    fn render_td(
        &mut self,
        row_ix: usize,
        col_ix: usize,
        _: &mut Window,
        _: &mut Context<TableState<Self>>,
    ) -> impl IntoElement {
        let (id, title, artist) = self.rows[row_ix].clone();
        match col_ix {
            0 => id.to_string().into_any_element(),
            1 => title.into_any_element(),
            2 => artist.into_any_element(),
            _ => Button::new(("row-menu", id))
                .icon(IconName::Ellipsis)
                .ghost()
                .xsmall()
                .dropdown_menu(move |menu: PopupMenu, _, _| {
                    let title = title.clone();
                    let title2 = title.clone();
                    menu.item(PopupMenuItem::new("Edit").on_click(move |_, _, _| {
                        MENU_CLICKS.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
                        log(format!("row menu: edit {title}"))
                    }))
                    .separator()
                    .item(
                        PopupMenuItem::new("Delete")
                            .on_click(move |_, _, _| log(format!("row menu: delete {title2}"))),
                    )
                })
                .into_any_element(),
        }
    }

    fn context_menu(
        &mut self,
        row_ix: usize,
        menu: PopupMenu,
        _: &mut Window,
        _: &mut Context<TableState<Self>>,
    ) -> PopupMenu {
        let title = self.rows[row_ix].1.clone();
        menu.item(
            PopupMenuItem::new("Edit (context)")
                .on_click(move |_, _, _| log(format!("context menu: edit {title}"))),
        )
    }
}

// ---------------------------------------------------------------------------
// Single select that accepts free text
// ---------------------------------------------------------------------------

#[derive(Clone, PartialEq)]
struct AlbumChoice {
    title: SharedString,
    /// True when the item is the "use what I typed" row.
    is_new: bool,
}

impl SearchableListItem for AlbumChoice {
    type Value = SharedString;

    /// Shown in the closed trigger, so it stays the plain value.
    fn title(&self) -> SharedString {
        self.title.clone()
    }

    /// The dropdown row; only here does the synthetic item say "Create".
    fn render(&self, _: &mut Window, _: &mut App) -> impl IntoElement {
        if self.is_new {
            SharedString::from(format!("Create “{}”", self.title))
        } else {
            self.title.clone()
        }
    }

    fn value(&self) -> &SharedString {
        &self.title
    }
}

/// A delegate that filters a fixed list and, when the query matches no item
/// exactly, offers the query itself as the first row.
struct FreeTextAlbums {
    all: Vec<AlbumChoice>,
    shown: Vec<AlbumChoice>,
}

impl FreeTextAlbums {
    fn new(titles: &[&str]) -> Self {
        let all: Vec<_> = titles
            .iter()
            .map(|t| AlbumChoice {
                title: SharedString::from(t.to_string()),
                is_new: false,
            })
            .collect();
        Self {
            shown: all.clone(),
            all,
        }
    }
}

impl SearchableListDelegate for FreeTextAlbums {
    type Item = AlbumChoice;

    fn items_count(&self, _: usize) -> usize {
        self.shown.len()
    }

    fn item(&self, ix: IndexPath) -> Option<&AlbumChoice> {
        self.shown.get(ix.row)
    }

    fn position<V>(&self, value: &V) -> Option<IndexPath>
    where
        AlbumChoice: SearchableListItem<Value = V>,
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
        if !q.is_empty() && !self.all.iter().any(|i| i.title.eq_ignore_ascii_case(q)) {
            self.shown.insert(
                0,
                AlbumChoice {
                    title: SharedString::from(q.to_string()),
                    is_new: true,
                },
            );
        }
        Task::ready(())
    }
}

// ---------------------------------------------------------------------------
// Dialog with tabs, form and footer actions; submit runs in the background
// ---------------------------------------------------------------------------

struct EditForm {
    tab: usize,
    busy: bool,
    name: Entity<InputState>,
    track: Entity<InputState>,
    single: bool,
}

impl EditForm {
    fn new(window: &mut Window, cx: &mut Context<Self>) -> Self {
        Self {
            tab: 0,
            busy: false,
            name: cx.new(|cx| {
                InputState::new(window, cx)
                    .placeholder("Name (type \"fail\" to see an error)")
                    .default_value("Demo song")
            }),
            track: cx.new(|cx| {
                InputState::new(window, cx)
                    .step(1.0)
                    .min(0.0)
                    .default_value("1")
            }),
            single: false,
        }
    }

    /// The action helper pattern from design decision 4: run the work on the
    /// background executor, then update entities on the main thread.
    fn submit(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if self.busy {
            return;
        }
        self.busy = true;
        cx.notify();
        let name = self.name.read(cx).value().to_string();
        log(format!("dialog submit started: name={name:?}"));
        cx.spawn_in(window, async move |this, cx| {
            let result: Result<String, String> = cx
                .background_executor()
                .spawn(async move {
                    // Stand-in for a blocking core call.
                    std::thread::sleep(Duration::from_millis(1200));
                    if name.trim().eq_ignore_ascii_case("fail") {
                        Err("duplicate alias \"fail\"".to_string())
                    } else {
                        Ok(name)
                    }
                })
                .await;
            this.update_in(cx, |this, window, cx| {
                this.busy = false;
                cx.notify();
                match result {
                    Ok(name) => {
                        log(format!("dialog submit ok: {name}"));
                        window.close_dialog(cx);
                        window
                            .push_notification(Notification::success(format!("Saved {name}")), cx);
                    }
                    Err(err) => {
                        log(format!("dialog submit failed: {err}"));
                        window.push_notification(
                            Notification::error(format!("Could not save song: {err}")),
                            cx,
                        );
                    }
                }
            })
            .ok();
        })
        .detach();
    }
}

impl Render for EditForm {
    fn render(&mut self, _: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let busy = self.busy;
        let body = match self.tab {
            0 => v_flex()
                .gap_3()
                .child(Label::new("Name"))
                .child(Input::new(&self.name).id("name").disabled(busy))
                .child(Label::new("Track number"))
                .child(NumberInput::new(&self.track).disabled(busy))
                .child(
                    Checkbox::new("single")
                        .label("Make a single")
                        .checked(self.single)
                        .disabled(busy)
                        .on_click(cx.listener(|this, checked: &bool, _, cx| {
                            this.single = *checked;
                            log(format!("checkbox single = {checked}"));
                            cx.notify();
                        })),
                )
                .into_any_element(),
            _ => div().child("Artwork tab content").into_any_element(),
        };
        v_flex()
            .gap_3()
            .child(
                TabBar::new("edit-tabs")
                    .selected_index(self.tab)
                    .child(Tab::new().label("Details").disabled(busy))
                    .child(Tab::new().label("Artwork").disabled(busy))
                    .on_click(cx.listener(|this, ix: &usize, _, cx| {
                        this.tab = *ix;
                        cx.notify();
                    })),
            )
            .child(body)
    }
}

/// The footer is its own view so it re-renders when `busy` changes; the
/// dialog builder itself is not re-run on entity notifications.
struct EditFooter {
    form: Entity<EditForm>,
    _observe: Subscription,
}

impl EditFooter {
    fn new(form: Entity<EditForm>, cx: &mut Context<Self>) -> Self {
        let _observe = cx.observe(&form, |_, _, cx| cx.notify());
        Self { form, _observe }
    }
}

impl Render for EditFooter {
    fn render(&mut self, _: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let busy = self.form.read(cx).busy;
        let form = self.form.clone();
        DialogFooter::new()
            .child(
                Button::new("cancel")
                    .label("Cancel")
                    .disabled(busy)
                    .on_click(|_, window, cx| window.close_dialog(cx)),
            )
            .child(
                Button::new("save")
                    .primary()
                    .label(if busy { "Saving…" } else { "Save" })
                    .loading(busy)
                    .disabled(busy)
                    .on_click(move |_, window, cx| {
                        form.update(cx, |form, cx| form.submit(window, cx));
                    }),
            )
    }
}

/// A yes/no confirmation drawn by the kit (the cross-platform alternative to
/// `window.prompt`, which is a crude GPUI fallback on Linux).
fn confirm_delete(window: &mut Window, cx: &mut App) {
    window.open_alert_dialog(cx, |alert, _, _| {
        alert
            .title("Delete album?")
            .description("The album is removed from its songs and from Apple Music.")
            .ok_text("Delete")
            .ok_variant(ButtonVariant::Danger)
            .show_cancel(true)
            .on_ok(|_, _, _| {
                log("alert dialog: delete confirmed");
                true
            })
            .on_cancel(|_, _, _| {
                log("alert dialog: cancelled");
                true
            })
    });
}

fn open_edit_dialog(window: &mut Window, cx: &mut App) {
    // Persistent state is created before open_dialog: the builder re-runs.
    let form = cx.new(|cx| EditForm::new(window, cx));
    let footer = cx.new(|cx| EditFooter::new(form.clone(), cx));
    window.open_dialog(cx, move |dialog, _, _| {
        dialog
            .title("Edit song")
            .w(px(460.))
            .child(form.clone())
            .footer(footer.clone())
    });
}

// ---------------------------------------------------------------------------
// Gallery root view
// ---------------------------------------------------------------------------

struct Gallery {
    collapsed: bool,
    section: usize,
    page: usize,
    table: Entity<TableState<SongsPage>>,
    artists: Entity<ComboboxState<SearchableVec<SharedString>>>,
    album: Entity<ComboboxState<FreeTextAlbums>>,
    search: Entity<InputState>,
    count: Entity<InputState>,
    agree: bool,
    dropped: Vec<PathBuf>,
    image_path: PathBuf,
    progress: f32,
    _subscriptions: Vec<Subscription>,
}

impl Gallery {
    fn new(window: &mut Window, cx: &mut Context<Self>) -> Self {
        let table = cx.new(|cx| TableState::new(SongsPage::load(1), window, cx));
        let artists = cx.new(|cx| {
            let names: Vec<SharedString> = ["Ada", "Bea", "Cy", "Dot", "Eve", "Fox"]
                .into_iter()
                .map(SharedString::from)
                .collect();
            ComboboxState::new(
                SearchableVec::new(names),
                vec![IndexPath::default().row(0), IndexPath::default().row(2)],
                window,
                cx,
            )
            .multiple(true)
            .searchable(true)
        });
        let album = cx.new(|cx| {
            ComboboxState::new(
                FreeTextAlbums::new(&["Blue Tape", "Red Tape", "Night Drive"]),
                vec![],
                window,
                cx,
            )
            .searchable(true)
        });
        let search = cx.new(|cx| InputState::new(window, cx).placeholder("Plain text input"));
        let count = cx.new(|cx| {
            InputState::new(window, cx)
                .step(1.0)
                .min(0.0)
                .default_value("3")
        });

        let subscriptions = vec![
            cx.subscribe(&artists, |_, _, ev: &ComboboxEvent<_>, _| match ev {
                ComboboxEvent::Change(v) => log(format!("multi-select change: {v:?}")),
                ComboboxEvent::Confirm(v) => log(format!("multi-select confirm: {v:?}")),
            }),
            cx.subscribe(&album, |_, _, ev: &ComboboxEvent<_>, _| {
                if let ComboboxEvent::Change(v) = ev {
                    log(format!("free-text select change: {v:?}"));
                }
            }),
            // Follow the system appearance (theme::init forces Light).
            cx.observe_window_appearance(window, |_, window, cx| {
                log(format!("appearance changed: {:?}", window.appearance()));
                if !matches!(scene().as_str(), "dark" | "light") {
                    Theme::sync_system_appearance(Some(window), cx);
                }
            }),
        ];

        let image_path = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("../../svelte/static/images/default-album.png");

        let mut this = Self {
            collapsed: false,
            section: 0,
            page: 1,
            table,
            artists,
            album,
            search,
            count,
            agree: true,
            dropped: vec![],
            image_path,
            progress: 0.42,
            _subscriptions: subscriptions,
        };

        match scene().as_str() {
            "collapsed" => this.collapsed = true,
            "dialog" => cx.defer_in(window, |_, window, cx| open_edit_dialog(window, cx)),
            "toast" => cx.defer_in(window, |_, window, cx| {
                window
                    .push_notification(Notification::success("Saved 3 songs").autohide(false), cx);
                window.push_notification(
                    Notification::error("Could not write tags to 2 songs").autohide(false),
                    cx,
                );
            }),
            "prompt" => cx.defer_in(window, |this, window, cx| this.confirm(window, cx)),
            "alert" => cx.defer_in(window, |_, window, cx| confirm_delete(window, cx)),
            "close" => cx
                .spawn_in(window, async move |_, cx| {
                    cx.background_executor().timer(Duration::from_secs(2)).await;
                    log("closing the only window");
                    cx.update(|window, _| window.remove_window()).ok();
                })
                .detach(),
            _ => {}
        }
        this
    }

    fn set_page(&mut self, page: usize, cx: &mut Context<Self>) {
        self.page = page;
        self.table.update(cx, |table, cx| {
            *table.delegate_mut() = SongsPage::load(page);
            table.refresh(cx);
        });
        log(format!("page -> {page}"));
        cx.notify();
    }

    fn pick_image(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        // PathPromptOptions has no file-type filter in this GPUI snapshot.
        let rx = cx.prompt_for_paths(PathPromptOptions {
            files: true,
            directories: false,
            multiple: false,
            prompt: Some("Use as artwork".into()),
        });
        cx.spawn_in(window, async move |this, cx| {
            let picked = match rx.await {
                Ok(Ok(Some(paths))) => paths.into_iter().next(),
                Ok(Ok(None)) => {
                    log("open-file prompt cancelled");
                    None
                }
                Ok(Err(err)) => {
                    log(format!("open-file prompt error: {err:#}"));
                    None
                }
                Err(_) => None,
            };
            let Some(path) = picked else { return };
            this.update_in(cx, |this, window, cx| {
                if is_image(&path) {
                    log(format!("open-file prompt picked image: {}", path.display()));
                    this.image_path = path;
                    cx.notify();
                } else {
                    log(format!(
                        "open-file prompt rejected non-image: {}",
                        path.display()
                    ));
                    window.push_notification(Notification::warning("Not an image file"), cx);
                }
            })
            .ok();
        })
        .detach();
    }

    fn confirm(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let answer = window.prompt(
            PromptLevel::Info,
            "Open Apple Music?",
            Some("Apple Music is not running. Open it and sync?"),
            &["Yes", "No"],
            cx,
        );
        cx.spawn(async move |_, _| match answer.await {
            Ok(0) => log("confirm prompt answered: Yes"),
            Ok(1) => log("confirm prompt answered: No"),
            Ok(n) => log(format!("confirm prompt answered: {n}")),
            Err(_) => log("confirm prompt dropped"),
        })
        .detach();
    }

    fn render_sidebar(&self, cx: &mut Context<Self>) -> impl IntoElement {
        let library = ["Songs", "Albums", "Artists", "Producers"];
        let entity = cx.entity();
        let items = library.iter().enumerate().map(|(ix, label)| {
            let entity = entity.clone();
            SidebarMenuItem::new(*label)
                .active(self.section == ix)
                .on_click(move |_, _, cx| {
                    entity.update(cx, |this, cx| {
                        this.section = ix;
                        log(format!("sidebar -> {}", library[ix]));
                        cx.notify();
                    })
                })
        });
        Sidebar::new("sidebar")
            .collapsible(SidebarCollapsible::Offcanvas)
            .collapsed(self.collapsed)
            .header(div().p_2().child("Leaks Manager"))
            .child(SidebarGroup::new("Library").child(SidebarMenu::new().children(items)))
            .child(
                SidebarGroup::new("Application").child(
                    SidebarMenu::new().child(
                        SidebarMenuItem::new("Settings")
                            .on_click(|_, window, cx| open_edit_dialog(window, cx)),
                    ),
                ),
            )
    }

    fn section(title: &str) -> Div {
        v_flex().gap_2().p_3().border_1().rounded_md().child(
            div()
                .text_sm()
                .font_weight(FontWeight::SEMIBOLD)
                .child(title.to_string()),
        )
    }
}

fn is_image(path: &Path) -> bool {
    path.extension()
        .and_then(|e| e.to_str())
        .is_some_and(|e| IMAGE_EXTENSIONS.contains(&e.to_ascii_lowercase().as_str()))
}

impl Render for Gallery {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let total_pages = TOTAL_SONGS.div_ceil(PAGE_SIZE);
        let border = cx.theme().border;
        let muted = cx.theme().muted_foreground;
        let accent = cx.theme().accent;
        let artists = self.artists.clone();
        let image_path = self.image_path.clone();
        let appearance = format!(
            "window.appearance() = {:?}, theme dark = {}",
            window.appearance(),
            cx.theme().is_dark()
        );

        let header = h_flex()
            .gap_2()
            .p_2()
            .border_b_1()
            .border_color(border)
            .child(
                SidebarToggleButton::new()
                    .collapsed(self.collapsed)
                    .accessibility_label("Toggle sidebar")
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.collapsed = !this.collapsed;
                        log(format!("sidebar collapsed = {}", this.collapsed));
                        cx.notify();
                    })),
            )
            .child(div().text_color(muted).text_sm().child(appearance));

        // Row 1: table + pagination.
        let table = Self::section("Table with external paging").child(
            v_flex()
                .h(px(300.))
                .gap_2()
                .child(DataTable::new(&self.table).stripe(true).bordered(true))
                .child(
                    Pagination::new("pages")
                        .current_page(self.page)
                        .total_pages(total_pages)
                        .on_click(
                            cx.listener(|this, page: &usize, _, cx| this.set_page(*page, cx)),
                        ),
                ),
        );

        // Row 2: form controls.
        let agree = self.agree;
        let form = Self::section("Form controls").child(
            h_flex()
                .gap_3()
                .items_center()
                .child(Input::new(&self.search).w(px(200.)))
                .child(NumberInput::new(&self.count).w(px(140.)))
                .child(
                    Checkbox::new("agree")
                        .label("Checkbox")
                        .checked(agree)
                        .on_click(cx.listener(|this, checked: &bool, _, cx| {
                            this.agree = *checked;
                            log(format!("checkbox agree = {checked}"));
                            cx.notify();
                        })),
                )
                .child(
                    Button::new("open-dialog")
                        .primary()
                        .label("Open dialog")
                        .on_click(|_, window, cx| open_edit_dialog(window, cx)),
                ),
        );

        // Row 3: selects.
        let selects = Self::section("Searchable selects").child(
            h_flex()
                .gap_3()
                .items_start()
                .child(
                    v_flex()
                        .w(px(320.))
                        .gap_1()
                        .child("Multi-select with chips")
                        .child(
                            div().id("artists-field").test_support().child(
                                Combobox::new(&self.artists)
                                    .placeholder("Artists")
                                    .search_placeholder("Search artists")
                                    .render_trigger(move |ctx, _, cx| {
                                        // Chips are keyed by position in the selection, and removal
                                        // is by value: stored IndexPaths are positions in the
                                        // filtered view and can collide after a search.
                                        let chips = ctx.selection().iter().enumerate().map(
                                            |(pos, (_, item))| {
                                                let artists = artists.clone();
                                                let value = item.clone();
                                                Tag::secondary().child(
                                                    h_flex().gap_1().child(item.clone()).child(
                                                        Button::new(("chip-x", pos))
                                                            .icon(IconName::Close)
                                                            .ghost()
                                                            .xsmall()
                                                            .on_click(move |_, window, cx| {
                                                                cx.stop_propagation();
                                                                artists.update(cx, |s, cx| {
                                                                    let rest: Vec<SharedString> = s
                                                                        .selected_values()
                                                                        .into_iter()
                                                                        .filter(|v| v != &value)
                                                                        .collect();
                                                                    s.set_selected_values(
                                                                        &rest, window, cx,
                                                                    );
                                                                });
                                                                log(format!(
                                                                    "chip removed: {value}"
                                                                ));
                                                            }),
                                                    ),
                                                )
                                            },
                                        );
                                        h_flex().flex_wrap().gap_1().children(chips).when(
                                            ctx.selection().is_empty(),
                                            |el| {
                                                el.child(
                                                    div()
                                                        .text_color(cx.theme().muted_foreground)
                                                        .child("Artists"),
                                                )
                                            },
                                        )
                                    }),
                            ),
                        ),
                )
                .child(
                    v_flex()
                        .w(px(260.))
                        .gap_1()
                        .child("Single select, accepts free text")
                        .child(
                            div().id("album-field").test_support().child(
                                Combobox::new(&self.album)
                                    .placeholder("Album")
                                    .search_placeholder("Type an album"),
                            ),
                        ),
                ),
        );

        // Row 4: hover, menus, toast, prompts.
        let actions = Self::section("Hover, menus, toasts, prompts").child(
            h_flex()
                .gap_3()
                .flex_wrap()
                .child(
                    HoverCard::new("producer-hover")
                        .trigger(Button::new("hover-trigger").label("Hover me"))
                        .content(|_, _, _| {
                            v_flex()
                                .id("hover-content")
                                .test_support()
                                .w(px(200.))
                                .gap_1()
                                .child("Producer: Demo")
                                .child("Aliases: D, Dem")
                        }),
                )
                .child(
                    // Card action menu.
                    v_flex()
                        .w(px(160.))
                        .p_2()
                        .border_1()
                        .border_color(border)
                        .rounded_md()
                        .child(
                            h_flex().justify_between().child("Album card").child(
                                Button::new("card-menu")
                                    .icon(IconName::EllipsisVertical)
                                    .ghost()
                                    .xsmall()
                                    .dropdown_menu(|menu: PopupMenu, _, _| {
                                        menu.item(PopupMenuItem::new("Edit").on_click(|_, _, _| {
                                            MENU_CLICKS
                                                .fetch_add(1, std::sync::atomic::Ordering::SeqCst);
                                            log("card menu: edit")
                                        }))
                                        .item(
                                            PopupMenuItem::new("Delete")
                                                .on_click(|_, _, _| log("card menu: delete")),
                                        )
                                    }),
                            ),
                        ),
                )
                .child(
                    Button::new("toast")
                        .label("Toast")
                        .on_click(|_, window, cx| {
                            window.push_notification(Notification::info("Hello from a toast"), cx)
                        }),
                )
                .child(
                    Button::new("delete")
                        .label("Delete… (alert dialog)")
                        .on_click(|_, window, cx| confirm_delete(window, cx)),
                )
                .child(
                    Button::new("confirm")
                        .label("Confirm prompt")
                        .on_click(cx.listener(|this, _, window, cx| this.confirm(window, cx))),
                )
                .child(
                    Button::new("pick")
                        .label("Pick image…")
                        .on_click(cx.listener(|this, _, window, cx| this.pick_image(window, cx))),
                )
                .child(
                    Button::new("reveal")
                        .label("Reveal image in file manager")
                        .on_click({
                            let path = image_path.clone();
                            move |_, _, cx| {
                                log(format!("reveal_path {}", path.display()));
                                cx.reveal_path(&path);
                            }
                        }),
                ),
        );

        // Row 5: drop target, image, progress, scroll, badge.
        let dropped = if self.dropped.is_empty() {
            "Drop files here".to_string()
        } else {
            self.dropped
                .iter()
                .map(|p| p.display().to_string())
                .collect::<Vec<_>>()
                .join("\n")
        };
        let misc = Self::section("Drop, image, progress, scroll, badge").child(
            h_flex()
                .gap_3()
                .items_start()
                .child(
                    div()
                        .id("drop-target")
                        .test_support()
                        .w(px(220.))
                        .h(px(110.))
                        .p_2()
                        .border_2()
                        .border_dashed()
                        .border_color(border)
                        .rounded_md()
                        .text_xs()
                        .child(dropped)
                        .drag_over::<ExternalPaths>(move |style, _, _, _| style.bg(accent))
                        .on_drop(cx.listener(|this, paths: &ExternalPaths, _, cx| {
                            this.dropped = paths.paths().to_vec();
                            for p in &this.dropped {
                                log(format!("dropped path: {}", p.display()));
                            }
                            cx.notify();
                        })),
                )
                .child(
                    img(image_path.clone())
                        .size(px(110.))
                        .rounded_md()
                        .object_fit(ObjectFit::Cover)
                        .with_fallback(|| div().child("image failed").into_any_element()),
                )
                .child(
                    v_flex()
                        .w(px(160.))
                        .gap_2()
                        .child(Progress::new("progress").value(self.progress * 100.))
                        .child(
                            div()
                                .id("scroll")
                                .h(px(70.))
                                .border_1()
                                .border_color(border)
                                .overflow_y_scrollbar()
                                .children(
                                    (1..=20).map(|i| div().px_1().child(format!("Line {i}"))),
                                ),
                        ),
                )
                .child(
                    h_flex()
                        .gap_4()
                        .child(
                            Badge::new()
                                .count(3)
                                .child(Button::new("inbox").icon(IconName::Inbox)),
                        )
                        .child(Tag::primary().child("Unsynced")),
                ),
        );

        h_flex().size_full().child(self.render_sidebar(cx)).child(
            v_flex().flex_1().h_full().child(header).child(
                div()
                    .id("main-content")
                    .flex_1()
                    .overflow_y_scrollbar()
                    .child(
                        v_flex()
                            .p_3()
                            .gap_3()
                            .child(table)
                            .child(form)
                            .child(selects)
                            .child(actions)
                            .child(misc),
                    ),
            ),
        )
    }
}

fn main() {
    let wayland = std::env::var_os("WAYLAND_DISPLAY").is_some();
    log(format!(
        "WAYLAND_DISPLAY set = {wayland}, DISPLAY set = {}",
        std::env::var_os("DISPLAY").is_some()
    ));
    gpui_kit::application()
        .with_assets(gpui_kit::assets::Assets)
        .run(|cx| {
            gpui_kit::init(cx);
            let options = WindowOptions {
                titlebar: Some(TitlebarOptions {
                    title: Some("Leaks Manager Gallery".into()),
                    ..Default::default()
                }),
                window_bounds: Some(WindowBounds::Windowed(Bounds::centered(
                    None,
                    size(px(1200.), px(900.)),
                    cx,
                ))),
                ..Default::default()
            };
            gpui_kit::open_window(options, cx, |window, cx| {
                match scene().as_str() {
                    "dark" => Theme::change(ThemeMode::Dark, Some(window), cx),
                    "light" => Theme::change(ThemeMode::Light, Some(window), cx),
                    _ => Theme::sync_system_appearance(Some(window), cx),
                }
                log(format!("initial appearance: {:?}", window.appearance()));
                cx.new(|cx| Gallery::new(window, cx))
            })
            .expect("failed to open window");
        });
}

// ---------------------------------------------------------------------------
// Headless window tests (`cargo test -p leaks-manager --example gallery`).
// Explicit imports: with `test-support`, the `gpui_kit::*` glob brings GPUI's
// `test` attribute into scope and shadows Rust's `#[test]`.
// ---------------------------------------------------------------------------

#[cfg(test)]
mod tests {
    use super::{EditForm, Gallery};
    use gpui_kit::component::WindowExt as _;
    use gpui_kit::component::searchable_list::SearchableListItem;
    use gpui_kit::test::{TestAppContextExt as _, TestWindowExt as _};
    use gpui_kit::{
        AppContext as _, Bounds, Entity, TestAppContext, WindowBounds, WindowHandle, WindowOptions,
        base::Root, point, px, size,
    };
    use std::time::Duration;

    fn open(cx: &mut TestAppContext) -> (WindowHandle<Root>, Entity<Gallery>) {
        cx.update(|cx| {
            gpui_kit::init(cx);
            cx.set_reduce_motion(true);
            let (window, view) = gpui_kit::open_window(
                WindowOptions {
                    window_bounds: Some(WindowBounds::Windowed(Bounds {
                        origin: point(px(0.), px(0.)),
                        size: size(px(1200.), px(1400.)),
                    })),
                    ..Default::default()
                },
                cx,
                |window, cx| cx.new(|cx| Gallery::new(window, cx)),
            )
            .expect("open test window");
            (window.downcast::<Root>().expect("Base Root"), view)
        })
    }

    #[gpui_kit::test]
    fn sidebar_toggle_and_navigation(cx: &mut TestAppContext) {
        let (handle, view) = open(cx);
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            window.click("collapse", cx);
        })
        .unwrap();
        assert!(view.read_with(cx, |g, _| g.collapsed));

        cx.update_window(handle.into(), |_, window, cx| {
            window.click("collapse", cx);
            window.render_frame(cx);
            // SidebarMenuItem ids are "<group>-<menu>-<item>" inside "sidebar".
            window.within("sidebar").click("0-0-1", cx);
        })
        .unwrap();
        assert!(!view.read_with(cx, |g, _| g.collapsed));
        assert_eq!(view.read_with(cx, |g, _| g.section), 1);
    }

    #[gpui_kit::test]
    async fn dialog_submit_runs_in_background_then_closes(cx: &mut TestAppContext) {
        let (handle, _) = open(cx);
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            window.click("open-dialog", cx);
        })
        .unwrap();
        cx.wait_for(handle.into(), Duration::from_secs(2), |window, _| {
            window.try_find("dialog").is_some()
        })
        .await;
        cx.update_window(handle.into(), |_, window, cx| {
            window.within("dialog").click("save", cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.wait_for(handle.into(), Duration::from_secs(5), |window, cx| {
            !window.has_active_dialog(cx) && window.try_find("notification").is_some()
        })
        .await;
    }

    fn artist_values(view: &Entity<Gallery>, cx: &mut TestAppContext) -> Vec<String> {
        view.read_with(cx, |g, cx| {
            g.artists
                .read(cx)
                .selected_values()
                .iter()
                .map(|v| v.to_string())
                .collect()
        })
    }

    #[gpui_kit::test]
    fn chip_remove_button_removes_one_selection(cx: &mut TestAppContext) {
        let (handle, view) = open(cx);
        assert_eq!(artist_values(&view, cx), ["Ada", "Cy"]);
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            window.click(("chip-x", 0usize), cx);
        })
        .unwrap();
        cx.run_until_parked();
        assert_eq!(artist_values(&view, cx), ["Cy"]);
    }

    /// Select through a search (the filtered row index collides with an
    /// existing selection), then remove a chip: the right one must go.
    #[gpui_kit::test]
    async fn multi_select_search_then_remove_chip(cx: &mut TestAppContext) {
        let (handle, view) = open(cx);
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            window.click("artists-field", cx);
            window.input("Fo", cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            window.press("enter", cx);
        })
        .unwrap();
        cx.run_until_parked();
        assert_eq!(artist_values(&view, cx), ["Ada", "Cy", "Fox"]);
        cx.update_window(handle.into(), |_, window, cx| {
            window.press("escape", cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            window.click(("chip-x", 1usize), cx); // Cy
        })
        .unwrap();
        cx.run_until_parked();
        assert_eq!(artist_values(&view, cx), ["Ada", "Fox"]);
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            window.click(("chip-x", 1usize), cx); // Fox
        })
        .unwrap();
        cx.run_until_parked();
        assert_eq!(artist_values(&view, cx), ["Ada"]);
    }

    #[gpui_kit::test]
    async fn hover_card_opens_on_hover(cx: &mut TestAppContext) {
        let (handle, _) = open(cx);
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(window.try_find("hover-content").is_none());
            window.hover("hover-trigger", cx);
        })
        .unwrap();
        cx.wait_for(handle.into(), Duration::from_secs(2), |window, _| {
            window
                .try_find("hover-content")
                .is_some_and(|s| s.visible())
        })
        .await;
    }

    #[gpui_kit::test]
    async fn card_menu_opens_and_runs_item(cx: &mut TestAppContext) {
        use std::sync::atomic::Ordering;
        let before = super::MENU_CLICKS.load(Ordering::SeqCst);
        let (handle, _) = open(cx);
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            window.click("card-menu", cx);
            assert!(window.find("popup-menu").visible());
            window.within("popup-menu").click(0usize, cx);
        })
        .unwrap();
        cx.wait_for(handle.into(), Duration::from_secs(1), |window, _| {
            window.try_find("popup-menu").is_none()
        })
        .await;
        assert!(super::MENU_CLICKS.load(Ordering::SeqCst) > before);
    }

    #[gpui_kit::test]
    async fn free_text_select_accepts_typed_value(cx: &mut TestAppContext) {
        let (handle, view) = open(cx);
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            window.click("album-field", cx);
            window.input("Brand New", cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            window.press("enter", cx);
        })
        .unwrap();
        cx.run_until_parked();
        let (value, title, is_new) = view.read_with(cx, |g, cx| {
            let state = g.album.read(cx);
            let (_, item) = state.selection()[0].clone();
            (
                state.selected_value(),
                SearchableListItem::title(&item),
                item.is_new,
            )
        });
        assert_eq!(value.as_deref(), Some("Brand New"));
        assert_eq!(
            title.as_ref(),
            "Brand New",
            "closed trigger shows the plain value"
        );
        assert!(is_new);
    }

    #[gpui_kit::test]
    async fn failed_submit_disables_then_keeps_dialog_open(cx: &mut TestAppContext) {
        let (handle, _) = open(cx);
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            window.click("open-dialog", cx);
        })
        .unwrap();
        cx.wait_for(handle.into(), Duration::from_secs(2), |window, _| {
            window.try_find("dialog").is_some()
        })
        .await;
        cx.update_window(handle.into(), |_, window, cx| {
            let mut dialog = window.within("dialog");
            dialog.click("name", cx);
            dialog.press("secondary-a", cx);
            dialog.input("fail", cx);
            assert_eq!(window.within("dialog").find("name").value(), Some("fail"));
            window.within("dialog").click("save", cx);
            window.render_frame(cx);
            assert_eq!(window.within("dialog").find("save").disabled(), Some(true));
            assert_eq!(
                window.within("dialog").find("cancel").disabled(),
                Some(true)
            );
            // Input reports no `disabled` state to tests; check behaviour instead.
            window.within("dialog").click("name", cx);
            window.within("dialog").input("xyz", cx);
            assert_eq!(window.within("dialog").find("name").value(), Some("fail"));
            assert_eq!(
                window.within("dialog").find("single").disabled(),
                Some(true)
            );
            assert_eq!(
                window.within("edit-tabs").find(1usize).disabled(),
                Some(true)
            );
        })
        .unwrap();
        cx.wait_for(handle.into(), Duration::from_secs(5), |window, _| {
            window.try_find("notification").is_some()
        })
        .await;
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(
                window.has_active_dialog(cx),
                "dialog must stay open on failure"
            );
            assert_eq!(window.within("dialog").find("name").value(), Some("fail"));
            assert_ne!(window.within("dialog").find("save").disabled(), Some(true));
        })
        .unwrap();
    }

    #[gpui_kit::test]
    fn pagination_click_loads_next_page_into_table(cx: &mut TestAppContext) {
        let (handle, view) = open(cx);
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            // Page buttons are `Button::new(page)` (a usize id) inside "pages".
            window.within("pages").click(2usize, cx);
        })
        .unwrap();
        cx.run_until_parked();
        let (page, first) = view.read_with(cx, |g, cx| {
            (g.page, g.table.read(cx).delegate().rows[0].1.clone())
        });
        assert_eq!(page, 2);
        assert_eq!(first, "Song 9");
    }

    /// Simulates the platform file-drop sequence; a real drag from the file
    /// manager still needs a manual check.
    #[gpui_kit::test]
    fn simulated_external_file_drop_yields_paths(cx: &mut TestAppContext) {
        use gpui_kit::{ExternalPaths, FileDropEvent, PlatformInput};
        let (handle, view) = open(cx);
        let path = std::path::PathBuf::from("/tmp/some song.mp3");
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            let position = window.find("drop-target").bounds().center();
            let paths = ExternalPaths(vec![path.clone()].into());
            window.dispatch_event(
                PlatformInput::FileDrop(FileDropEvent::Entered { position, paths }),
                cx,
            );
            window.dispatch_event(
                PlatformInput::FileDrop(FileDropEvent::Pending { position }),
                cx,
            );
            window.dispatch_event(
                PlatformInput::FileDrop(FileDropEvent::Submit { position }),
                cx,
            );
        })
        .unwrap();
        cx.run_until_parked();
        assert_eq!(view.read_with(cx, |g, _| g.dropped.clone()), vec![path]);
    }

    #[gpui_kit::test]
    async fn table_row_menu_opens_and_runs_item(cx: &mut TestAppContext) {
        use std::sync::atomic::Ordering;
        let (handle, _) = open(cx);
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            window.click(("row-menu", 2usize), cx);
            assert!(window.find("popup-menu").visible());
        })
        .unwrap();
        let before = super::MENU_CLICKS.load(Ordering::SeqCst);
        cx.update_window(handle.into(), |_, window, cx| {
            window.within("popup-menu").click(0usize, cx);
        })
        .unwrap();
        cx.wait_for(handle.into(), Duration::from_secs(1), |window, _| {
            window.try_find("popup-menu").is_none()
        })
        .await;
        assert!(super::MENU_CLICKS.load(Ordering::SeqCst) > before);
    }

    #[gpui_kit::test]
    async fn dialog_tabs_switch_and_checkbox_toggles(cx: &mut TestAppContext) {
        let (handle, _) = open(cx);
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            window.click("open-dialog", cx);
        })
        .unwrap();
        cx.wait_for(handle.into(), Duration::from_secs(2), |window, _| {
            window.try_find("dialog").is_some()
        })
        .await;
        cx.update_window(handle.into(), |_, window, cx| {
            assert_eq!(
                window.within("dialog").find("single").checked(),
                Some(false)
            );
            window.within("dialog").click("single", cx);
            window.render_frame(cx);
            assert_eq!(window.within("dialog").find("single").checked(), Some(true));
            window.within("edit-tabs").click(1usize, cx);
            window.render_frame(cx);
            assert_eq!(
                window.within("edit-tabs").find(1usize).selected(),
                Some(true)
            );
            assert!(window.within("dialog").try_find("name").is_none());
        })
        .unwrap();
    }

    #[gpui_kit::test]
    fn number_input_steps_with_arrow_key_and_checkbox_toggles(cx: &mut TestAppContext) {
        use gpui_kit::Focusable as _;
        let (handle, view) = open(cx);
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            let count = view.read(cx).count.clone();
            count.focus_handle(cx).focus(window, cx);
            window.render_frame(cx);
            window.press("up", cx);
            window.press("up", cx);
            assert_eq!(count.read(cx).value().as_ref(), "5");
            window.click("agree", cx);
        })
        .unwrap();
        assert!(!view.read_with(cx, |g, _| g.agree));
    }

    #[gpui_kit::test]
    async fn table_row_right_click_opens_context_menu(cx: &mut TestAppContext) {
        let (handle, _) = open(cx);
        cx.update_window(handle.into(), |_, window, cx| {
            window.render_frame(cx);
            window.right_click(("row", 1usize), cx);
        })
        .unwrap();
        cx.wait_for(handle.into(), Duration::from_secs(1), |window, _| {
            window.try_find("popup-menu").is_some()
        })
        .await;
    }

    #[gpui_kit::test]
    fn edit_form_is_an_entity(cx: &mut TestAppContext) {
        // Smoke test that the form state lives outside the dialog builder.
        let (handle, _) = open(cx);
        cx.update_window(handle.into(), |_, window, cx| {
            let form = cx.new(|cx| EditForm::new(window, cx));
            assert!(!form.read(cx).busy);
        })
        .unwrap();
    }
}
