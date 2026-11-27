//! Song edit dialog (task 7.4).
//!
//! Placeholder: the Songs view's row menu "Edit" calls [`open_song_dialog`];
//! fill in its body (keep the signature). Build it on
//! `crate::components::form_dialog` (see `ARCHITECTURE.md`).

use gpui_kit::{App, Entity, Window};
use leaks_core::domain::models::SongReadable;

use crate::state::LibraryState;

/// Opens the edit dialog for `song`.
pub fn open_song_dialog(
    state: Entity<LibraryState>,
    song: SongReadable,
    window: &mut Window,
    cx: &mut App,
) {
    let _ = (state, song, window, cx);
}
