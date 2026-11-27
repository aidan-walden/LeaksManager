//! The main window's root view. Port of `routes/[tab]/+layout.svelte` and
//! `app-sidebar.svelte`: a collapsible sidebar with a Library group (Songs,
//! Albums, Artists, Producers) and an Application group (Settings), the sync
//! card at its bottom, and a header with the sidebar toggle and the section
//! title above the current section's view.

use gpui_kit::component::{
    ActiveTheme as _, Theme, ThemeMode, h_flex,
    sidebar::{
        Sidebar, SidebarCollapsible, SidebarGroup, SidebarMenu, SidebarMenuItem,
        SidebarToggleButton,
    },
    v_flex,
};
use gpui_kit::*;

use crate::dialogs::settings::open_settings_dialog;
use crate::state::LibraryState;
use crate::views::{
    albums::AlbumsView, artists::ArtistsView, producers::ProducersView, songs::SongsView,
    sync_card::SyncCard,
};

/// Environment variable forcing the theme (`light` or `dark`) instead of
/// following the system; for screenshots and debugging.
pub const THEME_ENV: &str = "LEAKS_MANAGER_THEME";

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Section {
    Songs,
    Albums,
    Artists,
    Producers,
}

impl Section {
    pub const ALL: [Section; 4] = [
        Section::Songs,
        Section::Albums,
        Section::Artists,
        Section::Producers,
    ];

    pub fn title(self) -> &'static str {
        match self {
            Section::Songs => "Songs",
            Section::Albums => "Albums",
            Section::Artists => "Artists",
            Section::Producers => "Producers",
        }
    }
}

/// Applies the theme: the forced one from [`THEME_ENV`], else the system
/// appearance. Call at window creation and from the appearance observer
/// (on Wayland the appearance is only known a moment after the window opens).
pub fn apply_theme(window: &mut Window, cx: &mut App) {
    match std::env::var(THEME_ENV).as_deref() {
        Ok("dark") => Theme::change(ThemeMode::Dark, Some(window), cx),
        Ok("light") => Theme::change(ThemeMode::Light, Some(window), cx),
        _ => Theme::sync_system_appearance(Some(window), cx),
    }
}

pub struct Shell {
    state: Entity<LibraryState>,
    section: Section,
    collapsed: bool,
    songs: Entity<SongsView>,
    albums: Entity<AlbumsView>,
    artists: Entity<ArtistsView>,
    producers: Entity<ProducersView>,
    sync_card: Entity<SyncCard>,
    _subscriptions: Vec<Subscription>,
}

impl Shell {
    pub fn new(state: Entity<LibraryState>, window: &mut Window, cx: &mut Context<Self>) -> Self {
        let songs = cx.new(|cx| SongsView::new(state.clone(), window, cx));
        let albums = cx.new(|cx| AlbumsView::new(state.clone(), window, cx));
        let artists = cx.new(|cx| ArtistsView::new(state.clone(), window, cx));
        let producers = cx.new(|cx| ProducersView::new(state.clone(), window, cx));
        let sync_card = cx.new(|cx| SyncCard::new(state.clone(), window, cx));
        let _subscriptions = vec![cx.observe_window_appearance(window, |_, window, cx| {
            apply_theme(window, cx);
        })];
        Self {
            state,
            section: Section::Songs,
            collapsed: false,
            songs,
            albums,
            artists,
            producers,
            sync_card,
            _subscriptions,
        }
    }

    pub fn section(&self) -> Section {
        self.section
    }

    pub fn set_section(&mut self, section: Section, cx: &mut Context<Self>) {
        self.section = section;
        cx.notify();
    }

    pub fn is_collapsed(&self) -> bool {
        self.collapsed
    }

    fn render_sidebar(&self, cx: &mut Context<Self>) -> impl IntoElement {
        let entity = cx.entity();
        let items = Section::ALL.into_iter().map(|section| {
            let entity = entity.clone();
            SidebarMenuItem::new(section.title())
                .active(self.section == section)
                .on_click(move |_, _, cx| {
                    entity.update(cx, |this, cx| this.set_section(section, cx));
                })
        });
        let state = self.state.clone();
        // Test ids: menu items are "<group>-<menu>-<item>" inside "sidebar",
        // so Albums is "0-0-1" and Settings "1-0-0"; the toggle is "collapse".
        Sidebar::new("sidebar")
            .collapsible(SidebarCollapsible::Offcanvas)
            .collapsed(self.collapsed)
            .child(SidebarGroup::new("Library").child(SidebarMenu::new().children(items)))
            .child(
                SidebarGroup::new("Application").child(SidebarMenu::new().child(
                    SidebarMenuItem::new("Settings").on_click(move |_, window, cx| {
                        open_settings_dialog(state.clone(), window, cx);
                    }),
                )),
            )
            .footer(self.sync_card.clone())
    }

    fn render_section(&self) -> AnyView {
        match self.section {
            Section::Songs => self.songs.clone().into(),
            Section::Albums => self.albums.clone().into(),
            Section::Artists => self.artists.clone().into(),
            Section::Producers => self.producers.clone().into(),
        }
    }
}

impl Render for Shell {
    fn render(&mut self, _: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let theme = cx.theme();
        let border = theme.border;
        let background = theme.background;
        let foreground = theme.foreground;

        let header = h_flex()
            .id("header")
            .test_support()
            .h(px(64.))
            .flex_shrink_0()
            .items_center()
            .gap_2()
            .px_4()
            .border_b_1()
            .border_color(border)
            .child(
                SidebarToggleButton::new()
                    .collapsed(self.collapsed)
                    .accessibility_label("Toggle Sidebar")
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.collapsed = !this.collapsed;
                        cx.notify();
                    })),
            )
            .child(div().mr_2().h(px(16.)).w(px(1.)).bg(border))
            .child(
                div()
                    .id("section-title")
                    .test_support()
                    .text_sm()
                    .font_weight(FontWeight::MEDIUM)
                    .child(self.section.title()),
            );

        h_flex()
            .size_full()
            .bg(background)
            .text_color(foreground)
            .child(self.render_sidebar(cx))
            .child(
                v_flex().flex_1().min_w_0().h_full().child(header).child(
                    // Bounded: each view fills it and scrolls itself, so a
                    // DataTable gets the fixed-height parent it needs.
                    v_flex()
                        .id("section")
                        .flex_1()
                        .min_h_0()
                        .p_4()
                        .child(self.render_section()),
                ),
            )
    }
}

#[cfg(test)]
mod tests {
    use gpui_kit::test::TestWindowExt as _;
    use gpui_kit::{AppContext as _, TestAppContext};

    use super::Section;
    use crate::test_support::TestApp;

    #[gpui_kit::test]
    fn sidebar_switches_sections_and_collapses(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);
        assert_eq!(app.shell.read_with(cx, |s, _| s.section()), Section::Songs);
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(window.try_find("songs-view").is_some());
            window.within("sidebar").click("0-0-1", cx);
            window.render_frame(cx);
            assert!(window.try_find("albums-view").is_some());
            assert!(window.try_find("songs-view").is_none());
        })
        .unwrap();
        assert_eq!(app.shell.read_with(cx, |s, _| s.section()), Section::Albums);

        for (id, section) in [("0-0-2", Section::Artists), ("0-0-3", Section::Producers)] {
            cx.update_window(app.window.into(), |_, window, cx| {
                window.within("sidebar").click(id, cx);
                window.render_frame(cx);
            })
            .unwrap();
            assert_eq!(app.shell.read_with(cx, |s, _| s.section()), section);
        }

        cx.update_window(app.window.into(), |_, window, cx| {
            window.click("collapse", cx);
            window.render_frame(cx);
        })
        .unwrap();
        assert!(app.shell.read_with(cx, |s, _| s.is_collapsed()));
    }
}
