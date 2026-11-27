//! The window shown instead of the main window when startup fails (data
//! directory, database, migrations — notably a dirty migration state).

use gpui_kit::component::{
    ActiveTheme as _,
    button::{Button, ButtonVariants as _},
    v_flex,
};
use gpui_kit::*;

pub struct FatalError {
    message: SharedString,
    _subscription: Subscription,
}

impl FatalError {
    pub fn new(
        message: impl Into<SharedString>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Self {
        let _subscription = cx.observe_window_appearance(window, |_, window, cx| {
            crate::views::shell::apply_theme(window, cx);
        });
        Self {
            message: message.into(),
            _subscription,
        }
    }
}

impl Render for FatalError {
    fn render(&mut self, _: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let theme = cx.theme();
        v_flex()
            .id("fatal-error")
            .test_support()
            .size_full()
            .p_8()
            .gap_4()
            .justify_center()
            .bg(theme.background)
            .text_color(theme.foreground)
            .child(
                div()
                    .text_lg()
                    .font_weight(FontWeight::SEMIBOLD)
                    .child("Leaks Manager could not start"),
            )
            .child(
                div()
                    .id("fatal-message")
                    .test_support()
                    .p_3()
                    .rounded_md()
                    .border_1()
                    .border_color(theme.border)
                    .text_sm()
                    .font_family("monospace")
                    .child(self.message.clone()),
            )
            .child(
                div().child(
                    Button::new("quit")
                        .primary()
                        .label("Quit")
                        .on_click(|_, _, cx| cx.quit()),
                ),
            )
    }
}
