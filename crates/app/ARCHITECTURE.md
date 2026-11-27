# Leaks Manager app crate: architecture

The GPUI app (`leaks-manager`) on top of `leaks-core`. Plan: `openspec/changes/port-to-rust-gpui/`. Kit API notes: `SPIKE.md` and `examples/gallery.rs`.

```bash
export PATH=$HOME/.cargo/bin:$PATH
LEAKS_MANAGER_DATA_DIR=/tmp/lm cargo run -p leaks-manager   # never point it at a real library while developing
LEAKS_MANAGER_THEME=dark|light ...                           # force a theme (screenshots); default follows the system
cargo test -p leaks-manager                                  # unit + headless window tests
```

## Module map

| Module | What | Owner |
| --- | --- | --- |
| `main.rs` | Startup: resolve the data dir, `Library::open` (dirs, DB, migrations), first snapshot, main window; any failure opens `fatal::FatalError` instead. Assets, quit mode. | foundation |
| `app_assets.rs` | Kit icons plus the compiled-in default album image (`DEFAULT_ALBUM_IMAGE`). | foundation |
| `state.rs` | `LibraryState`: the snapshot entity every view reads. | foundation |
| `actions.rs` | `run_action` / `run_query`, the action names, `toast_success` / `toast_error`. | foundation |
| `components/form_dialog.rs` | `FormDialog<F: FormFields>`: the reusable create/edit dialog. | foundation |
| `components/multi_select.rs` | `MultiSelect` + `MultiSelectField`: artists and producers with chips. | foundation |
| `components/single_select.rs` | `SingleSelect` + `SingleSelectField`: free-text album picker. | foundation |
| `components/drop_zone.rs` | `DropZone`: file drop target with optional click-to-pick; `FileKind` filters. | foundation |
| `components/artwork.rs` | `artwork_img(lib, rel_path)`: stored path → image with the default fallback. | foundation |
| `views/shell.rs` | Sidebar, header, section switching, theme following. | foundation |
| `views/songs.rs` | `SongsView` (placeholder) | 7.1, 7.2, 7.9 |
| `views/albums.rs` | `AlbumsView` (placeholder) | 7.5, 7.9 |
| `views/artists.rs` | `ArtistsView` (placeholder) | 7.6 |
| `views/producers.rs` | `ProducersView` (placeholder) | 7.7 |
| `views/sync_card.rs` | `SyncCard` (placeholder, sidebar footer) + `sync_state.rs` | 7.10 |
| `dialogs/settings.rs` | `open_settings_dialog` (stub; the sidebar already calls it) | 6.4 |
| `dialogs/song.rs` | `open_song_dialog(state, song, window, cx)` (stub; the Songs row menu calls it) | 7.4 |
| `dialogs/{album,artist,producer}.rs` | empty (opened from their own views) | 7.5, 7.6, 7.7 |
| `dialogs/{artwork_choice,artist_mapping}.rs` | empty | 7.9 |
| `importer.rs` | `start_import` (stub; views call it with dropped audio paths) + `import_flow.rs`, `artist_mapping.rs` | 7.9 |
| `paging.rs` | `clamp_songs_page` (used by `LibraryState`) | done |
| `test_support.rs` | `TestApp::open(cx)` / `open_with(cx, seed)`: real shell over a temp `Library`. | foundation |

Every `mod` line exists already; later tasks only edit their own files. Keep the stub signatures (constructors, `open_settings_dialog`, `open_song_dialog`, `start_import`); add fields and private helpers freely. `main.rs` carries `#![allow(dead_code)]` while the stubs are unused; remove it once every view is in.

## Core facade

`leaks_core::library::Library` (in an `Arc`) has one method per former IPC handler: `initial_data`, `songs_page`, `songs_count`, `create_artist`, `create_album`, `update_album`, `delete_album` (clears tags, returns `BatchResult`), `set_album_artwork(album_id, &Path)`, `create_producer`, `update_producer`, `delete_producer`, `write_producer_metadata`, `update_song`, `delete_song`, `write_song_metadata`, `write_album_metadata`, `update_settings`, `cleanup_files`, `upload_file_path` (the uploads guard: images and reveal), `upload_and_extract_metadata(&[PathBuf], Option<i64>)`, `create_songs_with_metadata`, `apple_music_is_running`, `apple_music_open_and_wait`, `sync_to_apple_music`.

Its calls block (database, file I/O, `osascript`; `sync_to_apple_music` holds the DB lock for the whole sync). **Never call it on the main thread**: go through `run_action` / `run_query`.

## Reading the snapshot in a view

```rust
pub struct AlbumsView { state: Entity<LibraryState>, _observe: Subscription }

impl AlbumsView {
    pub fn new(state: Entity<LibraryState>, window: &mut Window, cx: &mut Context<Self>) -> Self {
        let _observe = cx.observe(&state, |_, _, cx| cx.notify()); // re-render on reload
        Self { state, _observe }
    }
}
// render:
let state = self.state.read(cx);
let data = state.data();           // InitialData: albums, artists, producers, settings, is_mac, songs_count, songs_per_page, has_unsynced_changes
let songs = state.page_songs();    // current songs page; state.page() (0-based), state.total_pages()
// paging: self.state.update(cx, |s, cx| s.set_page(page, cx)).detach();
```

`LibraryState::reload` reads on the background executor and keeps the current page (clamped). You rarely call it yourself: `run_action` does.

Layout: the shell gives each section view a bounded box (below the header, inside 16 px padding) and does not scroll it. Make your view's root `.size_full()` and scroll inside it (`div().id(..).overflow_y_scrollbar()`); a `DataTable` can take `flex_1()` of that box directly.

## Running an action

```rust
use crate::actions::{names, run_action, toast_success};

let task = run_action(&self.state, names::DELETE_SONG, window, cx, move |lib| lib.delete_song(song_id));
task.detach(); // the work, the toast and the reload happen even if you drop or detach the task
```

On error it shows the toast `"<ActionName>: <message>"` (the Svelte app's `RuntimeErrorNotifier` text, e.g. `"DeleteSong: song 9 not found"`). It always reloads the snapshot, then resolves the task with `leaks_core::Result<T>`. Use the `names::*` constants; they are the old IPC names. A chained action (save, then write tags, then `"Could not write tags to N songs"`), as compiled in `form_dialog.rs`'s tests:

```rust
let save = run_action(&state, names::UPDATE_SONG, window, cx, move |lib| lib.update_song(&input));
let chained = cx.spawn_in(window, async move |_, cx| -> gpui_kit::Result<()> {
    save.await?;                                             // core error → anyhow via `?`
    let write = cx.update(|window, cx| {
        run_action(&state, names::WRITE_SONG_METADATA, window, cx, move |lib| lib.write_song_metadata(id))
    })?;
    write.await?;
    // for BatchResult writes: if batch.songs_failed > 0 { cx.update(|w, cx| toast_error(w, cx, format!("Could not write tags to {} songs", batch.songs_failed)))?; }
    Ok(())
});
// in a FormDialog: Submit::run(chained); elsewhere: chained.detach();
```

`run_query(&state, cx, |lib| lib.apple_music_is_running())` runs a read with no toast and no reload.

Toasts: `toast_success(window, cx, "Settings saved successfully")`, `toast_error(window, cx, msg)`, or `window.push_notification(Notification::..., cx)` directly.

## Opening a form dialog

Create and edit dialogs use `FormDialog` (port of `create-card.svelte`): title, a "Metadata" tab plus an optional artwork tab, Cancel and a submit button (default label "Create"). While a submit runs, the buttons and tabs are disabled and `busy` is passed to your fields to disable them too. On failure the dialog stays open with the input intact, and `run_action` has already shown the toast and reloaded. On success it closes.

```rust
struct ArtistForm { state: Entity<LibraryState>, name: Entity<InputState> }

impl FormFields for ArtistForm {
    fn render_fields(&mut self, busy: bool, _: &mut Window, cx: &mut Context<FormDialog<Self>>) -> AnyElement {
        v_flex().gap_2().child(Label::new("Name")).child(Input::new(&self.name).disabled(busy)).into_any_element()
    }
    // optional: fn render_artwork(&mut self, busy, window, cx) -> AnyElement
    fn submit(&mut self, window: &mut Window, cx: &mut Context<FormDialog<Self>>) -> Submit {
        let name = self.name.read(cx).value().trim().to_string();
        if name.is_empty() { return Submit::Abort; }        // stays open, never busy
        // Submit::Done closes without a core call ("skip when unchanged")
        Submit::run(run_action(&self.state, names::CREATE_ARTIST, window, cx, move |lib| {
            lib.create_artist(&CreateArtistInput { name, ..Default::default() })
        }))                                                  // or Submit::run(chained task), any Result<_, impl Display>
    }
}

FormDialog::open(
    FormDialogOptions::new("Create Artist"),                // .submit_label("Save") .artwork_tab("Album Art")
    window, cx,
    move |window, cx| ArtistForm { state, name: cx.new(|cx| InputState::new(window, cx)) },
);
```

- Create every input/select entity in the build closure (or in your form's constructor). The kit re-runs the dialog builder, so state must live in entities.
- Listeners in `render_fields` receive `&mut FormDialog<Self>`; reach your state as `dialog.fields`.
- Test ids: `"dialog"`, `"submit"`, `"cancel"`, `"form-tabs"` (tabs `0usize`, `1usize`).
- Plain confirmations (delete) use the kit's alert dialog: `window.open_alert_dialog(cx, |alert, _, _| alert.title(..).description(..).show_cancel(true).on_ok(..))`; see `SPIKE.md`. Do not use `window.prompt`; on Linux it is an unstyled fallback.
- Other dialogs (artwork choice, artist mapping): `window.open_dialog(cx, move |dialog, _, _| dialog.title(..).child(view.clone()).footer(footer.clone()))`, with the footer as its own view that observes the form (pattern in `form_dialog.rs` and `SPIKE.md`). Close with `window.close_dialog(cx)`.

## Selects

```rust
// in the form constructor (window + cx available):
let artists = cx.new(|cx| MultiSelect::artists("artists", &data.artists, &song_artist_ids, window, cx));
let producers = cx.new(|cx| MultiSelect::producers("producers", &data.producers, &song_producer_ids, window, cx));
let album = cx.new(|cx| SingleSelect::albums("album", &data.albums, Some(current_album_name), window, cx));

// render:
MultiSelectField::new(&self.artists).disabled(busy)
SingleSelectField::new(&self.album).disabled(busy || is_single)

// read:
self.artists.read(cx).selected_ids()   // Vec<i64>, in pick order (= stored link order)
self.album.read(cx).value(cx)          // Option<String>, free text allowed
// write: set_selected_ids(&ids, window, cx), set_value(Some(..) | None, window, cx), set_choices / set_options
// events: cx.subscribe(&self.album, |this, _, SingleSelectEvent::Change(v), cx| ..) and MultiSelectEvent::Change(ids)
```

Use a distinct id per select in one form. Chip buttons are `("chip-x", position)` inside it. `SingleSelect::albums` lists the non-single albums. A value that is not among the options (a single's album name) still shows and stays selected. The single-select's × button (id `"clean"`) clears it to `None`. The kit keeps the last search text when its popup reopens.

## Images

`components::artwork::artwork_img(&library, album.artwork_path.as_deref()).size(px(224.))` resolves a stored path through the uploads guard (`Library::upload_file_path`) and falls back to the compiled-in default album image. `file_img(path)` previews a just-picked file. Reveal a stored file with `cx.reveal_path(&library.upload_file_path(rel)?)`. `library()` is safe to read on the main thread here because it is pure path logic and takes no lock.

## Where file drops go

- **Audio** (Songs view, album cards): wrap the area in `DropZone::new(id, FileKind::Audio).on_files(move |paths, window, cx| importer::start_import(&state, paths, album_id, window, cx))`. The songs table is not clickable (`clickable(false)` in Svelte), so do not call `.clickable(..)` there. `start_import` (task 7.9) owns the import flow and its dialogs.
- **Artwork** (album dialog tab): `DropZone::new("artwork", FileKind::Image).single().clickable("Album Art").on_files(..)` (placeholder child "Upload Album Art", as in Svelte) accepts a drop or a click (native file prompt). Paths are filtered by extension because the prompt has no type filter.
- A real drag from the file manager needs a manual check; headless tests can simulate one with `PlatformInput::FileDrop` (see `SPIKE.md`).

## Tests

Use `#[gpui_kit::test]` with `crate::test_support::TestApp`. Import explicitly; never use `gpui_kit::*` in a test module. Examples: `actions.rs` (failing action → toast + reload), `views/shell.rs` (navigation), `components/form_dialog.rs` (busy, failure, abort, done, selects inside a dialog), `components/single_select.rs`.
