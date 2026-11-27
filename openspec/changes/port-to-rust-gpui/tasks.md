# Tasks

Tasks marked **(macOS)** need a Mac. Everything else can be done and verified on Linux.

## 1. Toolchain and spike

- [x] 1.1 Install the Rust stable toolchain and the Linux system libraries GPUI links against; verify `cargo --version` works and record the package list for step 1.6
- [x] 1.2 Create the Cargo workspace at the repo root with `crates/core` (`leaks-core`, library) and `crates/app` (`leaks-manager`, binary), add `target/` and `dev-data/` to `.gitignore`, and anchor its `specs/` line to `/specs/` so OpenSpec spec files are tracked; verify `cargo build` succeeds, `pnpm test` still passes, and `git check-ignore openspec/changes/port-to-rust-gpui/specs/app-shell/spec.md` prints nothing
- [x] 1.3 Add `gpui-kit` pinned to an exact version and commit `Cargo.lock`; verify `cargo run -p leaks-manager` opens an empty window titled "Leaks Manager" on Linux
- [ ] 1.4 Read the pinned GPUI Kit version's documentation (installing the kit's agent skill is optional and needs the user's go-ahead), then build a throwaway gallery view exercising every row of the component table in design.md decision 3 plus: external file drop yielding paths, native open-file prompt filtered to images, native confirm prompt, image loaded from a filesystem path, reveal-in-file-manager; verify each works and write the component chosen for each row (or "hand-built") into design.md
- [ ] 1.5 **(macOS)** Build and run the gallery on a Mac; verify the window, file drop and file prompt behave the same
- [x] 1.6 Add a "Rust port (in progress)" section to `README.md` with prerequisites and `cargo` commands; verify a clean clone builds by following it

## 2. Core: storage

- [x] 2.1 Port `electron/paths.ts` to `core/src/paths.rs` (relative-path normalization, uploads-root check, filename validation, unique upload path with millisecond timestamp and random token, under-uploads check) with tests for every rejection and the leading-slash case; verify `cargo test -p leaks-core paths` passes
- [x] 2.2 Implement data-directory resolution (environment variable, debug `dev-data/`, release platform directory named `leaks-manager`) and creation of `uploads/songs` and `uploads/artwork`; verify with tests for each of the three branches
- [x] 2.3 Port `electron/files.ts` as path-based copy, delete and best-effort cleanup that returns the count deleted; verify with tests including a missing file
- [x] 2.4 Embed `electron/migrations/*.up.sql` in the core crate at compile time, reading them from their current location so the Electron code is untouched; verify with a test that the embedded set holds versions 1 to 4 in order
- [x] 2.5 Implement the connection setup (`rusqlite` bundled, `foreign_keys = ON`, Unicode-aware `LOWER` override); verify with a test that `LOWER('ÉMILE') = 'émile'` and that deleting a parent row cascades
- [x] 2.6 Port `electron/db/migrate.ts` (single-row version table, dirty check, legacy structure detection) and the four tests in `migrate.test.ts`, plus a dirty-state test; verify `cargo test -p leaks-core migrate` passes
- [x] 2.7 Port `electron/domain/sync.test.ts` (seven trigger tests) against the Rust connection; verify they pass, proving the embedded migrations behave identically

## 3. Core: library domain

- [x] 3.1 Port `models.ts` and `rows.ts` to Rust structs and row mappers (null timestamps become 0, fractional duration kept); verify with a mapper test per entity
- [x] 3.2 Port `links.ts` (ordered insert, delete-and-reinsert replace) and `artists.ts` (`parse_artists`, create, list, case-insensitive find) with the five `parseArtists` tests; verify they pass
- [x] 3.3 Port `albums.ts` (create with at-least-one-artist rule, update, delete, summaries with song count, find by name, resolve-or-create with ordered artist match, single flag and artwork inheritance, set artwork from a file path) with `albums.test.ts` and resolve-or-create tests for each scenario in the library-management spec; verify they pass
- [x] 3.4 Port `songs.ts` CRUD and reads (create, full-state update, delete with file cleanup, paged list newest first, count, readable song with ordered artists and producers) with the CRUD tests from `songs.test.ts`; verify they pass
- [x] 3.5 Port `producers.ts` (create, update with alias replacement, delete, list with aliases, alias uniqueness, pattern loading, `match_patterns` using an explicit ASCII word boundary) with `producers.test.ts`; verify they pass, including a test with a non-ASCII filename
- [ ] 3.6 Port `settings.ts` (lazy singleton row, partial update, Apple Music forced off away from macOS) and `initial-data.ts` (snapshot and unsynced check) with their tests; verify they pass
- [ ] 3.7 Add the `Library` facade that owns the connection mutex and data directory and exposes one method per former IPC handler; verify with a test that drives create-artist, create-album, and snapshot through it

## 4. Core: audio metadata

- [x] 4.1 Extract the base64 MP3, FLAC and OGG clips from `electron/metadata.test.ts` and one generated M4A into `crates/core/tests/fixtures/`, and add one file per format tagged by the current Electron app; verify each fixture opens in an audio player
- [x] 4.2 Implement `read_metadata` with `lofty` (title, artist, album, year, genre, track number, positive duration, first picture with MIME type); verify against every fixture, including the app-tagged ones
- [ ] 4.3 Implement `write_metadata` (copy to temporary sibling, edit tags in place, rename, clean up on failure; format chosen by extension; unsupported extensions fail with the existing message) with explicit clearing of album, genre, track number, track total and cover; verify with round-trip tests per format, the clear-one-keep-others test, a test per format that a format-native tag with no cross-format equivalent survives a write, a test that producers land in exactly `TCOM`, `©wrt` or `PRODUCER`, an unchanged-duration check, and a corrupt-file test asserting identical bytes and no leftover file
- [x] 4.4 Port `build_song_tags` (genre and artwork fallback to the album, album artist, effective album name, track number rules, producers under `TCOM`, `©wrt` and `PRODUCER`, clear-album-tags option) with the tag-rule tests from `songs.test.ts`; verify they pass
- [x] 4.5 Implement single, batch (four workers), album and producer tag writes and delete-album-and-clear-tags, returning failures as results; port the `writeAlbumMetadata` and `deleteAlbumAndClearTags` tests; verify they pass
- [ ] 4.6 **(macOS)** Tag one file per format with the new writer and open them in Apple Music; verify title, artist, album, track, cover and composer display correctly

## 5. Core: import and Apple Music

- [ ] 5.1 Port `upload_and_extract_metadata` taking file paths (copy in, read tags with empty-metadata fallback, parse artists, flag unknown ones, link albums by tag unless a target album is given, count files with artwork); verify with the matching tests from `workflows.test.ts`
- [ ] 5.2 Port `create_songs_with_metadata` (artist mapping with create-new, album artist inheritance, artwork resolution, producer matching, settings-driven track number, per-file failure cleanup, tag write after creation); verify with the remaining `workflows.test.ts` tests
- [ ] 5.3 Port `apple-music.ts` behind a script-runner trait: running check, open-and-wait, find by identifier then by name and artist, update, add, mark synced, per-song failure results; keep the AppleScript text and argv ordering unchanged; verify by porting `apple-music-sync.test.ts` with a stub runner and adding tests for a lookup error and a tag-write failure
- [x] 5.4 Add a test that the metadata and artwork script builders place every text value in the argument list and none in the script source; verify it passes on Linux
- [ ] 5.5 **(macOS)** Port `apple-music.test.ts` (real `osascript` with a hostile string) as a macOS-only test; verify it passes on a Mac

## 6. App: shell and state

- [ ] 6.1 Implement startup (resolve data directory, open database, migrate, build `Library`, open the main window) and a fatal-error window for a dirty migration state; verify the app starts on a fresh directory and on a copy of an existing `local.db`
- [ ] 6.2 Implement the `LibraryState` snapshot entity with `reload()` and the action helper that runs core calls on the background executor, reloads afterwards and shows a notification naming the action on error; verify with a headless test that a failing action produces a notification and still reloads
- [ ] 6.3 Build the shell: collapsible sidebar with Library and Application groups, current-section highlight, header with sidebar toggle, system light and dark appearance; verify by switching sections and toggling the OS appearance
- [ ] 6.4 Build the settings dialog (three options, Apple Music option disabled with a note away from macOS, save with confirmation toast); verify a saved option survives a restart
- [ ] 6.5 Implement window lifecycle: quit on close on Linux; **(macOS)** stay running and reopen on activation; verify on each platform

## 7. App: library views and dialogs

- [ ] 7.1 Port page clamping and build the Songs table (Title, Artist, Album, actions) with paging against the core paged query; verify with the three clamp tests and by paging a library of more than 25 songs
- [ ] 7.2 Add the song hover preview and the row menu (Edit, Show in File Explorer, Delete); verify delete removes the row and file, and reveal opens the file manager at the file
- [ ] 7.3 Build the reusable form dialog (title, optional artwork tab, cancel and submit, disabled while busy, stays open and reloads on failure) and the searchable multi-select for artists and producers; verify with a headless test of the busy and failure paths
- [ ] 7.4 Build the song edit dialog (name, artists, producers, album picker with free text and non-single albums, single toggle that saves and restores album and track, track number enablement, "of N" total, read-only artwork, skip when unchanged, tag write with failure notice); verify each scenario under "Editing a song", "Album chosen by name" and "Singles" in the library-management spec by hand
- [ ] 7.5 Build the Albums grid and album dialog (create and edit, artwork by file prompt or drop, tag rewrite on edit with failure count, skip when unchanged) and album delete; verify each album scenario in the library-management spec by hand
- [ ] 7.6 Build the Artists grid (no actions menu) and the create-artist dialog without an artwork tab; verify a created artist appears and is selectable in other forms
- [ ] 7.7 Build the Producers grid and producer dialog (alias rows with artist restrictions, blank aliases dropped, tag rewrite only on rename) and producer delete; verify the duplicate-alias error appears as a notification with the dialog still open
- [ ] 7.8 Port `SongImportController` to `import_flow.rs` as a GPUI-free state machine with its five tests and the artist-mapping coercion tests; verify `cargo test -p leaks-manager import_flow` passes
- [ ] 7.9 Wire file drop on the Songs view and on album cards (audio only) to the import flow, and build the artwork-choice and artist-mapping dialogs; verify each scenario in the song-import spec by hand with real files
- [ ] 7.10 Port the sync-state transitions with their test and build the sync prompt card (unsynced notice, Sync, Dismiss, progress, error with retry, result toasts) including the "open Apple Music?" prompt; verify the state test passes and, on Linux, that the card never appears
- [ ] 7.11 **(macOS)** Run a real sync: add a new song, edit a synced song, remove a song from its album; verify the tracks in Apple Music match and the prompt clears

## 8. Packaging

- [ ] 8.1 **(macOS)** Confirm the data directory earlier releases use by inspecting an existing install, and set the constant; verify the new app opens that library with no import step
- [ ] 8.2 **(macOS)** Configure bundling to produce `Leaks Manager.app` and a `.dmg`; verify the app launches from the mounted image on a Mac without Rust installed
- [ ] 8.3 Build a release binary on Linux and run it from an empty directory; verify it starts with no files beside it and creates its library under the XDG data directory

## 9. Cutover

- [ ] 9.1 **(macOS)** Parity pass on a copy of a real library via `LEAKS_MANAGER_DATA_DIR`: walk every scenario in the six specs and record pass or fail in a checklist in the pull request; verify no scenario fails
- [ ] 9.2 Move `electron/migrations/` to `crates/core/migrations/` with `git mv` and update the embed path, then delete `electron/`, `svelte/`, `package.json`, `pnpm-lock.yaml`, `pnpm-workspace.yaml`, `forge.config.js`, `electron.vite.config.ts`, `vitest.config.ts`, `tsconfig.json` and `.npmrc`, and prune `.gitignore`; verify `cargo build` and `cargo test --workspace` pass and no file references the deleted paths
- [ ] 9.3 Rewrite `AGENTS.md` (commands, architecture, conventions for the Rust workspace; `CLAUDE.md` is a symlink to it) and `README.md` (requirements, development, packaging, data locations including the one-time move of `svelte/local.db` and `svelte/uploads/` to `dev-data/`); verify every command in both files runs as written
- [ ] 9.4 Run `cargo fmt --check`, `cargo clippy --workspace -- -D warnings` and `cargo test --workspace` on the final tree; verify all three pass

## Workflow follow-up

- Archive the change after review so the six specs become the main specs under `openspec/specs/`.
