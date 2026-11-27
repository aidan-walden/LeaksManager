//! Settings dialog (task 6.4): three options, the Apple Music one disabled
//! with a note away from macOS, save with a confirmation toast.
//!
//! Placeholder: the shell's "Settings" sidebar entry already calls
//! [`open_settings_dialog`]; fill in its body (keep the signature).

use gpui_kit::{App, Entity, Window};

use crate::state::LibraryState;

/// Opens the settings dialog. Called by the shell's "Settings" entry.
pub fn open_settings_dialog(state: Entity<LibraryState>, window: &mut Window, cx: &mut App) {
    let _ = (state, window, cx);
}
