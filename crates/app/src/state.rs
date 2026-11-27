//! `LibraryState`: the one snapshot entity every view renders from (design
//! decision 4). It replaces SvelteKit's `page.data` plus `invalidateAll()`.
//!
//! - [`LibraryState::data`] is the `InitialData` snapshot (albums, artists,
//!   producers, settings, unsynced flag, first page of songs, song count).
//! - [`LibraryState::page_songs`] is the songs page currently shown, which the
//!   Songs view pages through with [`LibraryState::set_page`].
//! - [`LibraryState::reload`] re-reads both on the background executor and
//!   notifies observers. Actions go through `actions::run_action`, which
//!   reloads for you.
//!
//! Views keep an `Entity<LibraryState>` and `cx.observe(&state, ..)` it (or
//! just read it in `render`, after observing so they re-render).

use std::sync::Arc;

use futures_channel::oneshot;
use gpui_kit::{Context, Task};
use leaks_core::domain::models::{InitialData, SongReadable};
use leaks_core::library::Library;

use crate::paging::clamp_songs_page;

pub struct LibraryState {
    library: Arc<Library>,
    data: InitialData,
    /// Zero-based songs page.
    page: usize,
    page_songs: Vec<SongReadable>,
    /// Incremented per reload; a result is applied only if it is the latest.
    generation: u64,
    /// The last reload failure, if the latest reload failed.
    load_error: Option<String>,
}

/// What a background reload reads.
struct Loaded {
    data: InitialData,
    page: usize,
    page_songs: Vec<SongReadable>,
}

impl LibraryState {
    /// Builds the state from a snapshot already loaded (at startup), showing
    /// the first songs page.
    pub fn new(library: Arc<Library>, data: InitialData) -> Self {
        let page_songs = data.songs.clone();
        Self {
            library,
            data,
            page: 0,
            page_songs,
            generation: 0,
            load_error: None,
        }
    }

    /// Loads the snapshot synchronously. Startup only: on the main thread
    /// everywhere else, use [`LibraryState::reload`].
    pub fn load(library: Arc<Library>) -> leaks_core::Result<Self> {
        let data = library.initial_data()?;
        Ok(Self::new(library, data))
    }

    /// The shared core facade. Call it from the background executor only
    /// (see `actions::run_action` / `actions::run_query`).
    pub fn library(&self) -> &Arc<Library> {
        &self.library
    }

    pub fn data(&self) -> &InitialData {
        &self.data
    }

    /// Zero-based index of the songs page shown.
    pub fn page(&self) -> usize {
        self.page
    }

    /// The songs on the current page, newest first.
    pub fn page_songs(&self) -> &[SongReadable] {
        &self.page_songs
    }

    /// Number of songs pages (at least 1).
    pub fn total_pages(&self) -> usize {
        let per_page = self.data.songs_per_page.max(1) as usize;
        (self.data.songs_count.max(0) as usize)
            .div_ceil(per_page)
            .max(1)
    }

    /// The message of the latest reload failure, if it failed.
    pub fn load_error(&self) -> Option<&str> {
        self.load_error.as_deref()
    }

    /// Shows songs page `page` (zero-based, clamped) and reloads.
    pub fn set_page(&mut self, page: usize, cx: &mut Context<Self>) -> Task<()> {
        self.page = page;
        self.reload(cx)
    }

    /// Re-reads the snapshot and the current songs page (clamped to the pages
    /// that still exist) on the background executor, then notifies. The work
    /// runs even if the returned task is dropped; await it to know when the
    /// state is fresh. A failed reload keeps the old data and records the
    /// error in [`LibraryState::load_error`].
    pub fn reload(&mut self, cx: &mut Context<Self>) -> Task<()> {
        self.generation += 1;
        let generation = self.generation;
        let library = self.library.clone();
        let requested_page = self.page;
        let (done_tx, done_rx) = oneshot::channel::<()>();

        cx.spawn(async move |this, cx| {
            let loaded = cx
                .background_executor()
                .spawn(async move { load(&library, requested_page) })
                .await;
            this.update(cx, |this, cx| {
                if this.generation != generation {
                    return; // a newer reload is in flight
                }
                match loaded {
                    Ok(loaded) => {
                        this.data = loaded.data;
                        this.page = loaded.page;
                        this.page_songs = loaded.page_songs;
                        this.load_error = None;
                    }
                    Err(err) => {
                        eprintln!("[LibraryState] reload failed: {err}");
                        this.load_error = Some(err.to_string());
                    }
                }
                cx.notify();
            })
            .ok();
            done_tx.send(()).ok();
        })
        .detach();

        cx.background_executor().spawn(async move {
            done_rx.await.ok();
        })
    }
}

fn load(library: &Library, requested_page: usize) -> leaks_core::Result<Loaded> {
    let data = library.initial_data()?;
    let per_page = data.songs_per_page.max(1);
    let page = clamp_songs_page(
        requested_page,
        data.songs_count.max(0) as usize,
        per_page as usize,
    );
    let page_songs = if page == 0 {
        data.songs.clone()
    } else {
        library.songs_page(per_page, page as i64 * per_page)?
    };
    Ok(Loaded {
        data,
        page,
        page_songs,
    })
}
