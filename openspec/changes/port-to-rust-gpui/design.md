# Design

## Context

See `proposal.md` for motivation. This document covers how the port is built.

What exists today, as read from the code:

- **Main process** (`electron/`, about 2,500 lines without tests): SQLite through `better-sqlite3`, four migrations, domain modules for songs, albums, artists, producers, settings and the import workflow, tag I/O through Mediabunny, Apple Music through `osascript`, and path guards for `uploads/`.
- **Renderer** (`svelte/`, about 3,100 lines without the vendored shadcn components): four library views, five dialogs, an import controller, a sync-state store.
- **Bridge**: 22 IPC methods. Every one is a thin call into a domain function, so the domain modules already form the API the new UI needs.
- **Tests**: about 60 main-process tests that open a real temporary SQLite database and real audio fixtures, plus renderer tests of which only a few cover app logic (import controller, artist mapping, page clamping, sync state).

Constraints found during inspection:

- Rust is not installed on the current development machine (Linux x86_64). The only packaged target so far is macOS, and Apple Music sync can only be exercised on a Mac.
- Existing libraries must keep working: the database file, the single-row `schema_migrations` table inherited from golang-migrate, and relative paths such as `uploads/songs/123-file.mp3`.
- The sync triggers from migrations 000002 and 000004 depend on how rows are written. Replacing links by delete-and-reinsert is what marks songs unsynced.
- GPUI is pre-1.0 and its distribution is in flux. As of 2026-11-26: the `gpui` crate on crates.io is 0.2.2 from October 2025; Zed announced a standalone `zed-industries/gpui` repository on 2026-11-23 whose README is still a placeholder; GPUI Kit 0.11.0 (the `gpui-kit` crate, which bundles `gpui-component`; released 2026-11-23) depends on pinned snapshots of upstream GPUI published as `gpui-pre =0.3.14`.
- The repository's `.gitignore` has an unanchored `specs/` line left from an earlier tool. It matches `openspec/changes/*/specs/` and `openspec/specs/`, so OpenSpec spec files are ignored by git until that line is anchored to `/specs/`.

## Goals / Non-Goals

**Goals:**

- One Rust binary with the behavior recorded in the six specs of this change.
- Domain logic that compiles and is tested without a window, on Linux and macOS.
- Existing macOS libraries open unchanged, and the old Electron build can still open a library the new app has used (no schema change in this change).
- The Electron and Svelte code is deleted only after parity is checked.

**Non-Goals:**

- Redesigning the interface. Layout follows the current app; pixel parity is not required.
- New migrations, new settings, new features.
- Windows builds, code signing, notarization, auto-update.
- Artist editing or deletion, and saving song or artist art (neither works today).

## Decisions

### 1. Replace in place, delete last

Build the Rust workspace at the repository root beside `electron/` and `svelte/`, on a branch. The two stacks share nothing but the migration SQL, so both keep building until the final task group removes the old one.

*Alternative considered:* a new repository. Rejected: it would lose history and the specs, and the old code is the reference during the port.

*Alternative considered:* keep Electron as a shell and move only the main process to Rust (napi or a sidecar). Rejected: it keeps the runtime the proposal sets out to remove.

### 2. Two crates: `leaks-core` and `leaks-manager`

```
Cargo.toml                  workspace
crates/core/                library, no GPUI dependency
  migrations/*.sql          moved from electron/migrations at cutover, unchanged
  src/{db,paths,files,metadata,apple_music,import}.rs
  src/domain/{songs,albums,artists,producers,settings,links,models}.rs
  tests/fixtures/           audio clips extracted from metadata.test.ts
crates/app/                 binary, GPUI views
  src/{main,state,actions,import_flow}.rs
  src/views/{shell,songs,albums,artists,producers}.rs
  src/dialogs/{song,album,artist,producer,settings,artist_mapping,artwork_choice}.rs
  assets/default-album.png
```

The module split mirrors `electron/` file for file so each function can be ported next to its test. The core crate exposes one `Library` type that owns the database connection and the data directory and offers the same operations the IPC handlers did.

*Why a separate core crate:* GPUI needs a GPU and system libraries to link; domain tests should not. It also keeps the "IPC boundary" as a plain Rust API that a compiler checks.

### 3. GPUI through GPUI Kit, pinned

Depend on `gpui-kit` at an exact version (0.11.0 at the time of writing) and commit `Cargo.lock`. The kit supplies shadcn-style components, which is what the current UI is built from, and brings GPUI with it.

This means the app does not build against Zed's `gpui` crate directly. It builds against the kit's republished snapshot of upstream GPUI (`gpui-pre`), which is the same code at a pinned commit under another crate name.

| Current (shadcn-svelte) | Needed in the port |
| --- | --- |
| sidebar, separator | collapsible sidebar with groups |
| data-table + pagination | table with external paging |
| alert-dialog, dialog, tabs | modal dialog with tabs and footer actions |
| input, label, checkbox, button | form controls, numeric input |
| popover + command (multi-select combobox) | searchable multi-select with removable chips; searchable single-select that accepts free text |
| hover-card | hover popover |
| dropdown-menu | row and card action menus |
| sonner | toast notifications |
| file-drop-zone | external file drop target |
| progress, scroll-area, badge | same |

The first task group is a spike that confirms each row against the pinned version before any view is written. Where the kit has no match, build the piece on GPUI directly.

**Spike results (task 1.4, GPUI Kit 0.11.0).** Paths are under `gpui_kit::component` unless prefixed. Details, gotchas and an API cheat sheet are in `crates/app/SPIKE.md`; the gallery is `crates/app/examples/gallery.rs`.

| Needed | Chosen |
| --- | --- |
| collapsible sidebar with groups | `sidebar::{Sidebar, SidebarGroup, SidebarMenu, SidebarMenuItem, SidebarToggleButton}`, `SidebarCollapsible::Offcanvas` |
| table with external paging | `table::{DataTable, TableState, TableDelegate, Column}` + `pagination::Pagination` |
| modal dialog with tabs and footer actions | `WindowExt::open_dialog` with `dialog::{Dialog, DialogFooter}` and `tab::{TabBar, Tab}` |
| form controls, numeric input | `input::{Input, InputState, NumberInput}`, `checkbox::Checkbox`, `button::Button` |
| searchable multi-select with removable chips | `combobox::{Combobox, ComboboxState}` with `.multiple(true)`; chips hand-built in `render_trigger` |
| searchable single-select accepting free text | `Combobox` with a custom `SearchableListDelegate` (typed text as a synthetic first item) |
| hover popover | `hover_card::HoverCard` |
| row and card action menus | `menu::{DropdownMenu, PopupMenu, PopupMenuItem}` |
| toast notifications | `WindowExt::push_notification` with `notification::Notification` |
| external file drop target | hand-built: `div().on_drop::<ExternalPaths>` + `drag_over::<ExternalPaths>` |
| progress, scroll area, badge | `progress::Progress`, `scroll::ScrollableElement::overflow_y_scrollbar`, `badge::Badge` / `tag::Tag` |
| open-file prompt filtered to images | `gpui_kit::App::prompt_for_paths`; it has no type filter, so the extension is checked after picking |
| confirm prompt | `WindowExt::open_alert_dialog` (GPUI's `Window::prompt` falls back to an unstyled in-window prompt on Linux) |
| image from a filesystem path | `gpui_kit::img(PathBuf)` with `.with_fallback(..)` |
| reveal in file manager | `gpui_kit::App::reveal_path` |
| system light/dark appearance | `Theme::sync_system_appearance` + `observe_window_appearance` (not automatic) |
| headless window tests | `#[gpui_kit::test]` with the `test-support` feature as a dev-dependency |

*Alternative considered:* raw `gpui` from crates.io. Rejected for now: 0.2.2 is a year old and every control above would be hand-written. `AGENTS.md` already prefers existing components over hand-written ones.

*Alternative considered:* a git dependency on the Zed monorepo or the new standalone repository. Rejected: heavy and unpinned (monorepo), or not ready (standalone). The kit's components are compiled against its own GPUI snapshot, so the app can move to an official GPUI release only when the kit does, or by replacing the kit's components. View code written against GPUI's own element and entity API carries over either way.

GPUI API names are deliberately not quoted here. The spike reads the pinned version's documentation rather than relying on memory. The kit also publishes an agent skill (`longbridge/gpui-kit`); installing it is optional and the user's call, since it adds third-party instructions to the agent.

### 4. State: one snapshot entity, reload after every action

The renderer loads one `InitialData` payload and calls `invalidateAll()` after each mutation. Keep that model: a single `LibraryState` entity holds the snapshot (first page of songs, count, albums, artists, producers, settings, unsynced flag) and a `reload()` that views observe. It is simple, matches the specs' "views reflect changes" requirement, and the data set is small.

Core calls are synchronous and run on GPUI's background executor; results return to the main thread to update entities. One helper wraps every user action, turns an error into a notification that names the action, and always reloads the snapshot. It replaces `ipc-actions.svelte.ts` and `RuntimeErrorNotifier`.

The import flow (artwork choice, then artist mapping, then create, with cleanup on cancel or failure) is ported from `SongImportController` as a plain state machine in `import_flow.rs` with no GPUI types, so its five tests port directly.

*Alternative considered:* fine-grained entities per song and album. Rejected: more code, no user-visible gain at this scale.

### 5. SQLite: `rusqlite` with bundled SQLite, SQL ported verbatim

- `foreign_keys = ON` on every connection, as today.
- Register a Unicode-aware `LOWER` function that overrides SQLite's ASCII-only builtin. The current app does the same with JavaScript's `toLowerCase`; without it, non-ASCII artist and album names stop matching.
- Port the migration runner as is: single-row version table, dirty check, structure-based detection for databases with no version table. Migrations are compiled into the binary, which replaces the `process.resourcesPath/migrations` copy step. Until cutover the SQL files stay in `electron/migrations/` and the core crate embeds them from there, so the old stack is not touched; they move to `crates/core/migrations/` in the cutover commit.
- Copy the SQL statements unchanged, including delete-and-reinsert for ordered links and the full-state `UPDATE` in song editing. The triggers and the specs depend on both.
- The connection sits behind a mutex inside `Library`. Batch tag writes use at most four worker threads, as today: each worker takes the lock only to read the song, and does file I/O outside it.

*Alternative considered:* `sqlx` or an ORM. Rejected: async and compile-time query checking add build complexity for a single-user embedded database, and an ORM would rewrite queries whose exact shape matters to the triggers.

### 6. Tags: `lofty`, edited in place on a copy

Mediabunny remuxes the whole file and needed a merge step to avoid dropping tags. A tag library that edits the file's existing tag in place is expected to keep unmanaged tags without such a step. `lofty` (0.25.5) reads and writes ID3v2, MP4 atoms, FLAC and OGG comments.

Two points below are expectations about `lofty`, not verified facts: that an in-place edit keeps every unmanaged frame, and that its generic cross-format keys would not map producers to the three fields used today. Task 4.3 proves or disproves both, using a format-native tag with no cross-format equivalent, before the rest of group 4 builds on them.

- **Safe write:** copy the file to a temporary sibling, write tags to the copy, rename it over the original, and remove the copy on any failure. This keeps the existing guarantee that a failed write leaves the original intact, at the same I/O cost as today's remux.
- **Producers:** write through format-specific keys so the result matches today's files exactly: `TCOM` for ID3, `©wrt` for MP4, `PRODUCER` for Vorbis comments.
- **Clearing:** the album-deleted case removes album, genre, track number, track total and cover. An absent value otherwise leaves the file's tag alone.
- **Supported extensions:** unchanged. Anything else fails with "writing support for <ext> not yet implemented".
- The M4A passthrough special case and the `disposeInput` workaround disappear.

*Alternative considered:* separate `id3`, `mp4ameta` and `metaflac` crates. Rejected: three APIs and no OGG. *Alternative considered:* keep remuxing with `symphonia`. Rejected: it does not write.

### 7. Files enter by path

GPUI delivers dropped files and picker results as paths. The import takes paths and copies each file into `uploads/songs`; album art is copied into `uploads/artwork`. `FileUpload { filename, base64Data }` and the base64 round trip go away, and embedded artwork is held as bytes.

Album art needs a way in besides drag-and-drop, since the web drop zone was also clickable: the artwork tab opens the native file picker, filtered to images, and also accepts a dropped image.

Path guards stay for anything read from the database: the functions in `electron/paths.ts` are ported one for one. That file has no tests today, so the port adds them.

### 8. Images are read from disk

The `app://` protocol existed because a browser cannot read arbitrary files. The GPUI views resolve a stored path through the uploads guard and load the image from the filesystem. The default album image is compiled in as an asset. The content security policy, navigation hardening and preload script have no equivalent and are dropped.

### 9. Apple Music: same scripts, injectable runner

The AppleScript text and the rule that untrusted values travel only as `argv` are kept unchanged. `std::process::Command` passes arguments without a shell, like `execFile`.

- A small runner trait wraps "run osascript with script and args" so the sync tests can stub it, as the Vitest suite stubs `execFile`.
- The module compiles on every platform and checks the platform at run time. Script builders are pure functions and are tested on Linux; the injection test that really runs `osascript` is macOS-only.
- The "open Apple Music?" question moves from Electron's dialog to a native prompt owned by the UI. Core exposes `is_running`, `open_and_wait` and `sync`; the UI asks the question between the first two. Core never depends on a window.

### 10. Data directory

Resolution order: the `LEAKS_MANAGER_DATA_DIR` environment variable; else, in a debug build, `dev-data/` at the workspace root (git-ignored); else the platform data directory plus `leaks-manager`.

- **macOS:** `~/Library/Application Support/leaks-manager`. Electron derives this from the `name` in `package.json`, and the README agrees. Because `forge.config.js` sets a different display name ("Leaks Manager"), a task confirms the directory on a real install before the constant is fixed.
- **Linux:** `$XDG_DATA_HOME/leaks-manager` (normally `~/.local/share/leaks-manager`), as the README states. Note the conflict: Electron would in fact have used `~/.config/leaks-manager`. No Linux package was ever produced (the Forge makers are macOS-only) and neither directory exists on the development machine, so there is nothing to stay compatible with and the README's path is adopted.
- **Development data** moves from `svelte/local.db` and `svelte/uploads/` to `dev-data/`. This is a one-time manual move, documented in the README.

### 11. Dead controls are not ported

- "Song Art" and "Artist Art" tabs: the selected file is used for a preview and never sent to the main process.
- Artist Edit and Delete: the handlers are empty functions.

The song dialog keeps showing the current artwork read-only. The artist card has no actions menu. Making these work would be a feature and belongs in its own change.

### 12. Tests

Port, with the function they cover: migrations (4), sync triggers (7), songs, albums, producers and matching, artists and parsing, settings, workflows (5), metadata round trip per format, tag building rules, Apple Music sync (stubbed runner) and the argv boundary (macOS only), paths, import flow (5), artist-mapping coercion, page clamping, sync-state transitions.

Drop: tests of shadcn barrels, sidebar context, data-table helpers, file-drop-zone helpers, IPC bindings and `$state` snapshotting. Their subjects no longer exist.

The MP3, FLAC and OGG fixtures are base64 strings inside `electron/metadata.test.ts`; extract them to files before that test is deleted. The M4A fixture is generated by Mediabunny in the test, so capture one generated file as a fixture too. Add one fixture per format that was tagged by the current app, to prove the new reader and writer agree with files already in users' libraries.

View code gets a small number of headless window tests where the kit's test support makes them cheap (navigation, a dialog submit). Most UI checking is the manual parity pass in the last task group.

### 13. Packaging

macOS: build a `.app` and `.dmg` with a Cargo bundling tool (`cargo-packager`, falling back to `cargo-bundle` plus `hdiutil` if it does not fit), unsigned like today's Forge output. Linux: the release binary. The bundle identifier does not affect the data directory, which is computed from the constant in decision 10.

## Risks / Trade-offs

- **GPUI and the kit change between releases** → Pin exact versions, commit `Cargo.lock`, upgrade deliberately. The spike runs before any view is written.
- **A needed component is missing or behaves differently** (multi-select with chips, hover popover, file drop) → The spike checks each one. Fallback is building it on GPUI directly. Budget for this in group 6.
- **Tag output differs from Mediabunny's** (for example which ID3 frame holds the year) → Round-trip tests per format, plus fixtures tagged by the current app, plus a manual check in another player.
- **Word-boundary semantics differ** → JavaScript's `\b` is ASCII; Rust's `regex` crate defaults to Unicode. Use the ASCII boundary explicitly and port the matching tests.
- **macOS behavior cannot be checked on the Linux development machine** → Tasks that need a Mac are marked. Nothing macOS-specific is merged on the strength of a Linux run alone.
- **Rust toolchain and Linux system libraries are not installed** → First task. Record the package list in the README.
- **Big-bang cutover** → The old stack stays buildable until the last group. No schema change means the old app can still open the data, so rollback is checking out the previous commit.
- **Blocking core calls on the wrong thread freeze the window** → All core calls go through the one action helper, which always uses the background executor.
- **Trade-off: build time and binary toolchain.** A cold GPUI build takes minutes and contributors need Rust plus platform SDKs instead of Node. Accepted for a smaller, faster app.
- **Trade-off: fewer UI tests.** The web component tests are not replaced one for one. Logic moves into core and `import_flow`, where it is tested without a window.

## Migration Plan

1. Work on a branch. Groups 1 to 6 add the Rust workspace beside the existing code.
2. Before cutover, copy a real macOS library, point `LEAKS_MANAGER_DATA_DIR` at the copy, and run the parity checklist (group 8) against it.
3. Cut over: delete the Electron and Svelte code and rewrite the docs in one commit, so a single revert restores the old stack.
4. Rollback: revert that commit. The database schema is untouched, so the Electron build opens the same library. Files tagged by the new app remain valid for the old one.

## Open Questions

- Should macOS builds be signed and notarized? Today's are not; this does not affect the port.
- When an official GPUI release appears, switch to it or stay on the kit's pinned snapshot? Decide at the next dependency upgrade.
