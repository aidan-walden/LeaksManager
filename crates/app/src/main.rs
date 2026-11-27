//! Leaks Manager: GPUI application entry point. See `ARCHITECTURE.md`.
//!
//! Startup: resolve the data directory, open the `Library` (creates folders,
//! opens `local.db`, migrates), load the first snapshot, open the main
//! window. Any failure (e.g. a dirty migration state) opens a fatal-error
//! window with the message instead.

// Later tasks fill in the modules below in parallel; until each is used,
// its public items would trip `dead_code`.
#![allow(dead_code)]

mod actions;
mod app_assets;
mod artist_mapping;
mod components;
mod dialogs;
#[cfg(test)]
mod drop_import_tests;
mod fatal;
mod import_flow;
mod importer;
mod paging;
mod state;
mod sync_state;
#[cfg(test)]
mod test_support;
mod views;

use std::sync::Arc;

use gpui_kit::*;
use leaks_core::library::Library;

use crate::app_assets::AppAssets;
use crate::fatal::FatalError;
use crate::state::LibraryState;
use crate::views::shell::{Shell, apply_theme};

const WINDOW_TITLE: &str = "Leaks Manager";

/// Opens the library and loads the first snapshot.
fn start() -> leaks_core::Result<LibraryState> {
    let data_dir = leaks_core::paths::resolve_data_dir()?;
    eprintln!("[startup] data directory: {}", data_dir.display());
    let library = Arc::new(Library::open(data_dir)?);
    LibraryState::load(library)
}

fn window_options(cx: &App, width: f32, height: f32) -> WindowOptions {
    WindowOptions {
        titlebar: Some(TitlebarOptions {
            title: Some(WINDOW_TITLE.into()),
            ..Default::default()
        }),
        window_bounds: Some(WindowBounds::Windowed(Bounds::centered(
            None,
            size(px(width), px(height)),
            cx,
        ))),
        ..Default::default()
    }
}

fn main() {
    let startup = start();

    let app = gpui_kit::application().with_assets(AppAssets);
    // Closing the last window quits on Linux and Windows (GPUI's default
    // there; made explicit). macOS keeps running: task 6.5.
    #[cfg(not(target_os = "macos"))]
    let app = app.with_quit_mode(QuitMode::LastWindowClosed);

    app.run(move |cx| {
        gpui_kit::init(cx);
        match startup {
            Ok(state) => {
                let state = cx.new(|_| state);
                gpui_kit::open_window(window_options(cx, 1200., 800.), cx, move |window, cx| {
                    apply_theme(window, cx);
                    cx.new(|cx| Shell::new(state, window, cx))
                })
                .expect("failed to open the main window");
            }
            Err(err) => {
                let message = err.to_string();
                eprintln!("[startup] failed: {message}");
                gpui_kit::open_window(window_options(cx, 640., 320.), cx, move |window, cx| {
                    apply_theme(window, cx);
                    cx.new(|cx| FatalError::new(message, window, cx))
                })
                .expect("failed to open the error window");
            }
        }
    });
}
