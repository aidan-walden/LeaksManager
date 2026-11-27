//! Apple Music sync prompt card (task 7.10), shown at the bottom of the
//! sidebar as in `app-sidebar.svelte`. State machine: `crate::sync_state`.
//!
//! Placeholder: the shell already creates it with [`SyncCard::new`] and puts
//! it in the sidebar footer. It renders nothing yet (on Linux the card never
//! appears anyway). Replace the body; keep the constructor signature.

use gpui_kit::*;

use crate::state::LibraryState;

pub struct SyncCard {
    #[allow(dead_code)]
    state: Entity<LibraryState>,
    _observe: Subscription,
}

impl SyncCard {
    pub fn new(state: Entity<LibraryState>, _window: &mut Window, cx: &mut Context<Self>) -> Self {
        let _observe = cx.observe(&state, |_, _, cx| cx.notify());
        Self { state, _observe }
    }
}

impl Render for SyncCard {
    fn render(&mut self, _: &mut Window, _: &mut Context<Self>) -> impl IntoElement {
        div().id("sync-card").test_support()
    }
}
