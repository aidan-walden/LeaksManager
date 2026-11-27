//! Producers section (task 7.7). Port of `inner-view/producers-tab.svelte`: a
//! "+" button opening the create dialog and a card per producer with its name,
//! an actions menu (Edit, Delete) and its aliases.
//!
//! Delete asks for confirmation first (the kit's alert dialog); the web app
//! deleted on the menu click.

use gpui_kit::component::{
    ActiveTheme as _, IconName, Sizable as _, WindowExt as _,
    button::{Button, ButtonVariant, ButtonVariants as _},
    h_flex,
    label::Label,
    menu::{DropdownMenu as _, PopupMenuItem},
    scroll::ScrollableElement as _,
    v_flex,
};
use gpui_kit::*;
use leaks_core::domain::models::ProducerWithAliases;

use crate::actions::{names, run_action};
use crate::dialogs::producer::open_producer_dialog;
use crate::state::LibraryState;

pub struct ProducersView {
    state: Entity<LibraryState>,
    _observe: Subscription,
}

impl ProducersView {
    pub fn new(state: Entity<LibraryState>, _window: &mut Window, cx: &mut Context<Self>) -> Self {
        // Re-render whenever the snapshot reloads.
        let _observe = cx.observe(&state, |_, _, cx| cx.notify());
        Self { state, _observe }
    }
}

/// Asks before deleting; on OK deletes the producer (its aliases, their artist
/// restrictions and its song credits; the songs remain).
fn confirm_delete(
    state: Entity<LibraryState>,
    producer: &ProducerWithAliases,
    window: &mut Window,
    cx: &mut App,
) {
    let id = producer.producer.id;
    let title: SharedString = format!("Delete {}?", producer.producer.name).into();
    window.open_alert_dialog(cx, move |alert, _, _| {
        let state = state.clone();
        alert
            .title(title.clone())
            .description("Its aliases and song credits are removed. The songs remain.")
            .ok_text("Delete")
            .ok_variant(ButtonVariant::Danger)
            .show_cancel(true)
            .on_ok(move |_, window, cx| {
                run_action(&state, names::DELETE_PRODUCER, window, cx, move |lib| {
                    lib.delete_producer(id)
                })
                .detach();
                true
            })
    });
}

fn actions_menu(
    state: &Entity<LibraryState>,
    producer: &ProducerWithAliases,
    danger: Hsla,
) -> impl IntoElement {
    let state = state.clone();
    let producer = producer.clone();
    Button::new(("producer-actions", producer.producer.id as u64))
        .icon(IconName::Ellipsis)
        .ghost()
        .small()
        .dropdown_menu(move |menu, _, _| {
            let (edit_state, edit_producer) = (state.clone(), producer.clone());
            let (delete_state, delete_producer) = (state.clone(), producer.clone());
            menu.label("Actions")
                .separator()
                .item(PopupMenuItem::new("Edit").on_click(move |_, window, cx| {
                    open_producer_dialog(
                        edit_state.clone(),
                        Some(edit_producer.clone()),
                        window,
                        cx,
                    );
                }))
                .item(
                    PopupMenuItem::element(move |_, _| div().text_color(danger).child("Delete"))
                        .on_click(move |_, window, cx| {
                            confirm_delete(delete_state.clone(), &delete_producer, window, cx);
                        }),
                )
        })
}

impl Render for ProducersView {
    fn render(&mut self, _: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let state = self.state.read(cx);
        let theme = cx.theme();
        let (border, muted, danger) = (theme.border, theme.muted_foreground, theme.danger);

        let cards = state.data().producers.iter().map(|producer| {
            let aliases = if producer.aliases.is_empty() {
                Label::new("No aliases")
                    .mt_2()
                    .text_xs()
                    .italic()
                    .text_color(muted)
                    .into_any_element()
            } else {
                v_flex()
                    .mt_2()
                    .text_xs()
                    .text_color(muted)
                    .child(Label::new("Aliases").font_weight(FontWeight::SEMIBOLD))
                    .child(
                        v_flex().mt_1().gap_1().children(
                            producer
                                .aliases
                                .iter()
                                .map(|a| Label::new(a.alias.alias.clone())),
                        ),
                    )
                    .into_any_element()
            };
            v_flex()
                .id(("producer-card", producer.producer.id as u64))
                .test_support()
                .w(px(256.))
                .mb_4()
                .gap_2()
                .p_4()
                .rounded_sm()
                .border_1()
                .border_color(border)
                .child(
                    h_flex()
                        .items_start()
                        .justify_between()
                        .gap_2()
                        .child(
                            Label::new(producer.producer.name.clone())
                                .text_sm()
                                .font_weight(FontWeight::MEDIUM),
                        )
                        .child(actions_menu(&self.state, producer, danger)),
                )
                .child(aliases)
        });

        let create_state = self.state.clone();
        // The scrollbar wraps its element, so the test id sits on a parent.
        div().id("producers-view").test_support().size_full().child(
            v_flex()
                .id("producers-scroll")
                .size_full()
                .overflow_y_scrollbar()
                .child(
                    h_flex().gap_4().child(
                        Button::new("create-producer")
                            .primary()
                            .label("+")
                            .on_click(move |_, window, cx| {
                                open_producer_dialog(create_state.clone(), None, window, cx);
                            }),
                    ),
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
    use std::time::Duration;

    use gpui_kit::base::test_support::texts;
    use gpui_kit::component::WindowExt as _;
    use gpui_kit::test::{TestAppContextExt as _, TestWindowExt as _};
    use gpui_kit::{AppContext as _, TestAppContext};
    use leaks_core::domain::models::{AliasInput, CreateProducerInput, CreateSongInput};
    use leaks_core::domain::songs::create_song;
    use leaks_core::library::Library;

    use crate::test_support::TestApp;

    fn seed(lib: &Library) {
        let metro = lib
            .create_producer(&CreateProducerInput {
                name: "Metro Boomin".into(),
                aliases: ["Metro", "MB"]
                    .into_iter()
                    .map(|name| AliasInput {
                        name: name.into(),
                        artist_ids: vec![],
                    })
                    .collect(),
            })
            .unwrap();
        lib.create_producer(&CreateProducerInput {
            name: "Wheezy".into(),
            aliases: vec![],
        })
        .unwrap();
        lib.with_connection(|db| {
            create_song(
                db,
                &CreateSongInput {
                    name: "Song".into(),
                    filepath: "uploads/songs/song.mp3".into(),
                    producer_ids: vec![metro.id],
                    ..Default::default()
                },
            )
        })
        .unwrap();
    }

    fn open_section(cx: &mut TestAppContext, app: &TestApp) {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("sidebar").click("0-0-3", cx);
            window.render_frame(cx);
        })
        .unwrap();
    }

    fn card_texts(window: &gpui_kit::Window) -> Vec<String> {
        texts(window).iter().map(|t| t.text().to_string()).collect()
    }

    /// Spec "Producer card": aliases listed, or "No aliases".
    #[gpui_kit::test]
    fn cards_list_aliases_or_no_aliases(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed);
        open_section(cx, &app);
        cx.update_window(app.window.into(), |_, window, _| {
            let texts = card_texts(window);
            let expected = [
                "Metro Boomin",
                "Aliases",
                "Metro",
                "MB",
                "Wheezy",
                "No aliases",
            ];
            let start = texts
                .iter()
                .position(|t| t == "Metro Boomin")
                .unwrap_or_else(|| panic!("{texts:?}"));
            assert_eq!(&texts[start..start + expected.len()], expected);
        })
        .unwrap();
    }

    /// Spec "Deleting a producer": the menu's Delete asks first; OK removes the
    /// producer and its credits, and the song remains.
    #[gpui_kit::test]
    async fn delete_from_the_menu_after_confirming(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed);
        open_section(cx, &app);
        cx.update_window(app.window.into(), |_, window, cx| {
            window.click(("producer-actions", 1u64), cx);
            window.render_frame(cx);
            // Items: label, separator, Edit, Delete.
            window.within("popup-menu").click(3usize, cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(2), |window, _| {
            window.try_find("dialog").is_some()
        })
        .await;
        assert_eq!(app.state.read_with(cx, |s, _| s.data().producers.len()), 2);
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            window.within("dialog").click("ok", cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(5), |window, cx| {
            !window.has_active_dialog(cx)
        })
        .await;
        cx.run_until_parked();
        let names: Vec<String> = app.state.read_with(cx, |s, _| {
            s.data()
                .producers
                .iter()
                .map(|p| p.producer.name.clone())
                .collect()
        });
        assert_eq!(names, ["Wheezy"]);
        let songs = app.state.read_with(cx, |s, _| s.data().songs.clone());
        assert_eq!(songs.len(), 1, "the song remains");
        assert!(songs[0].producers.is_empty(), "its credit is gone");
    }

    /// The menu's Edit opens the producer dialog filled in.
    #[gpui_kit::test]
    async fn edit_from_the_menu_opens_the_filled_dialog(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed);
        open_section(cx, &app);
        cx.update_window(app.window.into(), |_, window, cx| {
            window.click(("producer-actions", 1u64), cx);
            window.render_frame(cx);
            window.within("popup-menu").click(2usize, cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(2), |window, _| {
            window.try_find("dialog").is_some()
        })
        .await;
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            let dialog = window.within("dialog");
            assert_eq!(dialog.find("name").value(), Some("Metro Boomin"));
            assert_eq!(dialog.find("submit").label(), Some("Save Changes"));
        })
        .unwrap();
    }
}
