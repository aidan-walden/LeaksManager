//! Producers section (task 7.7).
//!
//! Placeholder: the shell already creates this view with [`ProducersView::new`] and
//! renders it when the section is selected. Replace the body; keep the
//! constructor signature (add fields freely).

use gpui_kit::component::ActiveTheme as _;
use gpui_kit::*;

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

impl Render for ProducersView {
    fn render(&mut self, _: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let data = self.state.read(cx).data();
        let count = data.producers.len();
        // The shell gives the view a bounded box: fill it and scroll inside
        // (`.overflow_y_scrollbar()` on an element with an id).
        div()
            .size_full()
            .id("producers-view")
            .test_support()
            .text_sm()
            .text_color(cx.theme().muted_foreground)
            .child(format!("{count} producers"))
    }
}
