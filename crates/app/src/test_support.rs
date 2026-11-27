//! Shared helpers for headless window tests (`#[gpui_kit::test]`).
//!
//! `TestApp::open(cx)` opens the real shell over a fresh `Library` in a temp
//! directory, in a 1200×1400 test window (tall, so pointer events hit
//! everything). Import explicitly in test modules; do not glob-import
//! `gpui_kit::*` (it shadows `#[test]` with GPUI's attribute).

use std::sync::Arc;

use gpui_kit::{
    AppContext as _, Bounds, Entity, TestAppContext, WindowBounds, WindowHandle, WindowOptions,
    base::Root, point, px, size,
};
use leaks_core::library::Library;
use tempfile::TempDir;

use crate::state::LibraryState;
use crate::views::shell::Shell;

pub struct TestApp {
    pub window: WindowHandle<Root>,
    pub shell: Entity<Shell>,
    pub state: Entity<LibraryState>,
    pub library: Arc<Library>,
    /// Keeps the data directory alive for the test.
    pub data_dir: TempDir,
}

impl TestApp {
    pub fn open(cx: &mut TestAppContext) -> Self {
        Self::open_with(cx, |_| {})
    }

    /// Like [`TestApp::open`], seeding the library before the first snapshot.
    pub fn open_with(cx: &mut TestAppContext, seed: impl FnOnce(&Library)) -> Self {
        let data_dir = tempfile::tempdir().expect("temp data dir");
        let library = Arc::new(Library::open(data_dir.path()).expect("open library"));
        seed(&library);
        let state_value = LibraryState::load(library.clone()).expect("load snapshot");
        let (window, shell, state) = cx.update(|cx| {
            gpui_kit::init(cx);
            cx.set_reduce_motion(true);
            let state = cx.new(|_| state_value);
            let (window, shell) = gpui_kit::open_window(
                WindowOptions {
                    window_bounds: Some(WindowBounds::Windowed(Bounds {
                        origin: point(px(0.), px(0.)),
                        size: size(px(1200.), px(1400.)),
                    })),
                    ..Default::default()
                },
                cx,
                {
                    let state = state.clone();
                    move |window, cx| cx.new(|cx| Shell::new(state, window, cx))
                },
            )
            .expect("open test window");
            (window.downcast::<Root>().expect("Base Root"), shell, state)
        });
        Self {
            window,
            shell,
            state,
            library,
            data_dir,
        }
    }
}
