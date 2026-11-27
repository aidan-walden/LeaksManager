//! Song import entry point (task 7.9): runs `import_flow::ImportFlow` against
//! the core and opens the artwork-choice and artist-mapping dialogs.
//!
//! Placeholder: the Songs view and album cards call [`start_import`] with the
//! dropped audio paths (already filtered with
//! `components::drop_zone::FileKind::Audio`). Fill in its body; keep the
//! signature so the views need no change.

use std::path::PathBuf;

use gpui_kit::{App, Entity, Window};

use crate::state::LibraryState;

/// Starts importing `files` (absolute paths), into `album_id` when the files
/// were dropped on an album card.
pub fn start_import(
    state: &Entity<LibraryState>,
    files: Vec<PathBuf>,
    album_id: Option<i64>,
    window: &mut Window,
    cx: &mut App,
) {
    let _ = (state, files, album_id, window, cx);
}
