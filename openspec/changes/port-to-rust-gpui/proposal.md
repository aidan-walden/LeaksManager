# Proposal

## Why

Leaks Manager ships a full Chromium and Node runtime (Electron), a native SQLite module that must be rebuilt for Electron's ABI on every package, and a three-layer IPC bridge, all to run a small single-user library manager. Porting it to one native Rust binary with a [GPUI](https://github.com/zed-industries/zed/tree/main/crates/gpui) interface removes that runtime, the ABI rebuild step and the IPC boundary, and leaves one language and one type system from the database to the screen.

## What Changes

- **BREAKING (developer-facing)**: replace the Electron main process (`electron/`) and the SvelteKit renderer (`svelte/`) with a Rust workspace: a UI-independent core library and a GPUI application. The pnpm/Node toolchain, electron-vite, electron-forge and the `window.api` IPC surface are removed at the end of the change.
- Keep every user-facing behavior the app has today: the songs table with paging, album/artist/producer grids, create and edit dialogs, the two-step song import with artist mapping and artwork choice, producer matching from filenames, tag reading and writing, settings, and Apple Music sync on macOS.
- Keep existing user data working without a conversion step: the same SQLite file, the same migration history (`schema_migrations` single-row contract), the same `uploads/` layout and stored relative paths.
- Replace the tag engine: Mediabunny (JavaScript, remuxes the file) gives way to a Rust tag library that edits tags in place. Supported write targets stay MP3, FLAC, M4A and OGG.
- Change how files enter the app: files are read from the paths the user drops or picks and copied into the library, instead of being base64-encoded in the renderer and sent over IPC.
- Stop serving uploads through the `app://` protocol. The UI reads artwork straight from disk, behind the same path guards.
- Drop three controls that do nothing today instead of porting them: the "Song Art" and "Artist Art" upload tabs (the chosen file is never saved) and the artist Edit/Delete menu items (empty handlers).
- Build for macOS and Linux. Packaging produces a macOS `.app`/`.dmg` and a plain Linux binary.
- Rewrite `AGENTS.md` (which `CLAUDE.md` links to) and `README.md` for the new stack.

Out of scope: new features, schema changes, Windows packaging, artist editing or deletion, and any change to what is written into audio files.

## Capabilities

### New Capabilities

`openspec/specs/` is empty, so each capability below is new. Together they record the behavior the port must preserve.

- `library-management`: songs, albums, artists and producers — creating, editing, deleting and listing them, their ordered relationships, album resolution from a typed name, singles, and producer aliases.
- `song-import`: bringing audio files into the library — file intake, metadata extraction, artist parsing and mapping, the artwork choice, album linking, producer matching from filenames, and cleanup of abandoned files.
- `audio-metadata`: reading tags from audio files and writing library state back into them, including what is preserved, what is cleared, and how failures are reported.
- `apple-music-sync`: tracking which songs changed since the last sync and pushing them to Apple Music on macOS.
- `data-storage`: where the database and uploaded files live, schema migrations, compatibility with existing databases, and confinement of stored paths to the uploads folder.
- `app-shell`: the window, navigation between library sections, settings, appearance, and how errors reach the user.

### Modified Capabilities

None. No specs exist yet.

## Impact

- **Removed code**: `electron/`, `svelte/`, `package.json`, `pnpm-*.yaml`, `forge.config.js`, `electron.vite.config.ts`, `vitest.config.ts`, `tsconfig.json`, `.npmrc`. `electron/migrations/*.sql` moves into the Rust workspace unchanged.
- **New code**: a Cargo workspace at the repo root with a core crate (database, domain logic, metadata, Apple Music, paths) and an application crate (GPUI views).
- **Dependencies**: Rust stable toolchain (not installed on the current dev machine); GPUI through the GPUI Kit component library; a bundled SQLite; an audio tag library. Linux builds need the system libraries GPUI links against.
- **Tests**: the Vitest suites are replaced by Rust tests. Domain, migration, metadata, sync-trigger and import-flow tests are ported; tests that only cover web UI primitives (shadcn barrels, sidebar context, IPC bindings) have no equivalent and are dropped.
- **Users**: existing macOS installs keep their library. A user-visible difference is limited to look and feel, the native file picker, and the removal of the three dead controls.
- **Docs and tooling**: `AGENTS.md`, `README.md` and `.gitignore` change; commands move from `pnpm` to `cargo`.
