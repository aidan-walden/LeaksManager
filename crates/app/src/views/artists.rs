//! Artists section (task 7.6). Port of `inner-view/artists-tab.svelte` and
//! `shared/entity-grid.svelte`: a "+" button opening the create dialog and a
//! grid of artist cards. The cards have no actions menu (design decision 11:
//! artist edit and delete did nothing).

use gpui_kit::component::{
    ActiveTheme as _,
    button::{Button, ButtonVariants as _},
    h_flex,
    scroll::ScrollableElement as _,
    v_flex,
};
use gpui_kit::*;

use crate::components::artwork::artwork_img;
use crate::dialogs::artist::open_artist_dialog;
use crate::state::LibraryState;

/// Card width (`w-[256px]`) and the square image inside its 16 px padding.
const CARD_WIDTH: f32 = 256.;
const IMAGE_SIZE: f32 = CARD_WIDTH - 2. * 16. - 2.;

pub struct ArtistsView {
    state: Entity<LibraryState>,
    _observe: Subscription,
}

impl ArtistsView {
    pub fn new(state: Entity<LibraryState>, _window: &mut Window, cx: &mut Context<Self>) -> Self {
        // Re-render whenever the snapshot reloads.
        let _observe = cx.observe(&state, |_, _, cx| cx.notify());
        Self { state, _observe }
    }
}

impl Render for ArtistsView {
    fn render(&mut self, _: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let state = self.state.read(cx);
        let library = state.library().clone();
        let border = cx.theme().border;
        let muted = cx.theme().muted;

        let cards = state.data().artists.iter().map(|artist| {
            v_flex()
                .id(("artist-card", artist.id as u64))
                .test_support()
                .w(px(CARD_WIDTH))
                .mb_4()
                .gap_2()
                .p_4()
                .rounded_sm()
                .border_1()
                .border_color(border)
                .child(
                    div()
                        .size(px(IMAGE_SIZE))
                        .bg(muted)
                        .rounded_md()
                        .overflow_hidden()
                        .child(
                            artwork_img(&library, artist.image.as_deref())
                                .size_full()
                                .rounded_md(),
                        ),
                )
                .child(
                    div()
                        .mt_2()
                        .text_sm()
                        .font_weight(FontWeight::MEDIUM)
                        .child(artist.name.clone()),
                )
        });

        let state = self.state.clone();
        // The scrollbar wraps its element, so the test id sits on a parent.
        div().id("artists-view").test_support().size_full().child(
            v_flex()
                .id("artists-scroll")
                .size_full()
                .overflow_y_scrollbar()
                .child(h_flex().gap_4().child(
                    Button::new("create-artist").primary().label("+").on_click(
                        move |_, window, cx| open_artist_dialog(state.clone(), window, cx),
                    ),
                ))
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
    use std::time::Duration;

    use gpui_kit::component::WindowExt as _;
    use gpui_kit::test::{TestAppContextExt as _, TestWindowExt as _};
    use gpui_kit::{AppContext as _, TestAppContext};

    use crate::components::multi_select::MultiSelect;
    use crate::test_support::TestApp;

    /// Spec "Create an artist": the "+" dialog creates "Ada" with career start
    /// 2016, the card appears, and the artist is a choice in the artist
    /// multi-select the song, album and alias forms build from the snapshot.
    #[gpui_kit::test]
    async fn create_artist_appears_and_is_selectable(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("sidebar").click("0-0-2", cx);
            window.render_frame(cx);
            window.within("artists-view").click("create-artist", cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(2), |window, _| {
            window.try_find("dialog").is_some()
        })
        .await;
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            let mut dialog = window.within("dialog");
            assert!(dialog.try_find("form-tabs").is_none(), "no artwork tab");
            dialog.click("name", cx);
            dialog.input("Ada", cx);
            dialog.click("career-start", cx);
            dialog.input("2016", cx);
            dialog.click("career-end", cx);
            dialog.input("x", cx); // digits only
        })
        .unwrap();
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

        let artists = app.state.read_with(cx, |s, _| s.data().artists.clone());
        assert_eq!(artists.len(), 1);
        let ada = &artists[0];
        assert_eq!(ada.name, "Ada");
        assert_eq!(ada.career_start_year, Some(2016));
        assert_eq!(ada.career_end_year, None);

        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(window.try_find("notification").is_none());
            assert!(
                window
                    .within("artists-view")
                    .try_find(("artist-card", ada.id as u64))
                    .is_some(),
                "the card appears"
            );
            // Selectable wherever a form builds its artist select from the snapshot.
            let state = app.state.clone();
            let select = cx.new(|cx| {
                let data = state.read(cx).data().clone();
                MultiSelect::artists("artists", &data.artists, &[], window, cx)
            });
            select.update(cx, |s, cx| s.set_selected_ids(&[ada.id], window, cx));
            assert_eq!(select.read(cx).selected_ids(), [ada.id]);
        })
        .unwrap();
    }

    /// An empty name does not submit (the web form's `required`).
    #[gpui_kit::test]
    async fn empty_name_keeps_the_dialog_open(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("sidebar").click("0-0-2", cx);
            window.render_frame(cx);
            window.within("artists-view").click("create-artist", cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(2), |window, _| {
            window.try_find("dialog").is_some()
        })
        .await;
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("dialog").click("submit", cx);
        })
        .unwrap();
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, cx| {
            assert!(window.has_active_dialog(cx));
        })
        .unwrap();
        assert!(app.state.read_with(cx, |s, _| s.data().artists.is_empty()));
    }
}
