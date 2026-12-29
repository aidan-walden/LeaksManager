# Leaks Manager

Desktop app for managing music leaks and supporting metadata.

- Go backend in a [Wails v3](https://v3.wails.io) window
- SvelteKit (Svelte 5) renderer
- SQLite database with SQL migrations

## Features

- Manage songs, albums, artists, and producers
- Ordered many-to-many relationships
- Metadata extraction on upload, with artist parsing and a mapping flow
- Metadata writing back to audio files
- Producer alias matching from filenames
- Artwork handling with album-to-song inheritance
- Optional Apple Music sync: through the Music app on macOS, or by uploading to your iCloud Music Library on any platform (unofficial, needs a subscription)
- Optional sync from your iCloud Music Library: downloads the songs that you uploaded yourself, and follows later edits and deletions
- Catalog: browse the songs that a Google Sheets tracker or the [Juice WRLD API](https://juicewrldapi.com/) lists, and download them into your library with the metadata from there
- Upgrades: finds better files in your sheets for songs you already have, compares how they sound, and replaces only the audio

## Requirements

- Node.js `20+`
- Go, pnpm and the `wails3` CLI, at the versions in `mise.toml`. With [mise](https://mise.jdx.dev), run `mise install`.
- Linux: a C compiler, GTK 4 and WebKitGTK 6.0
  - Arch: `sudo pacman -S --needed base-devel gtk4 webkitgtk-6.0`
  - Debian/Ubuntu: `sudo apt install build-essential libgtk-4-dev libwebkitgtk-6.0-dev`
- macOS: Xcode command line tools

## Development

```bash
pnpm install    # renderer dependencies
pnpm dev:app    # run the app with hot reload
pnpm test       # Go and renderer tests
pnpm check      # go vet and svelte-check
```

## Building

```bash
pnpm build      # the app, in bin/
pnpm package    # Linux: .deb, .rpm and Arch packages; macOS: .app and .dmg; Windows: installer
```

Build on the platform you are targeting.

## Database and Storage

The library is one folder that holds `local.db` and `uploads/`:

- Development: `svelte/`
- Release:
  - macOS: `~/Library/Application Support/leaks-manager/`
  - Windows: `%AppData%\leaks-manager\`
  - Linux: `~/.config/leaks-manager/`

Set `LEAKS_MANAGER_DATA_DIR` to use another folder, such as a copy for testing.

If you sign in to upload to Apple Music, the folder also holds `apple-account/`. It isn't encrypted and gives access to your account, so leave it out when you share a library.

The sign-in accepts two-factor codes and, experimentally, the security keys of your Apple account. On Linux, a security key needs a udev rule that lets your user open it. systemd has one, and so does the `libfido2` package of most distributions.

Songs are saved in `uploads/songs/` and artwork in `uploads/artwork/`. The app creates both.

When a song that came from your iCloud Music Library is deleted in Apple Music, it leaves the library here too, but its file is kept in `removed/`. Nothing in the app needs that folder. A song that you added here yourself, or that has edits you haven't synced, stays. It isn't uploaded again unless you choose "Upload to Apple Music Again" in its menu.

In Catalog → Upgrades, choose the songs to compare, or compare all. Choosing downloads nothing: the list comes from the copies of your sheets in the app.

An upgrade keeps the song's earlier file in `replaced/`, so that you can undo it. Only upgrades that are certain are marked “Better”, and the app would rather say “Not certain” than be wrong. Catalog → Upgrades shows how much space these files take up and can delete them. If the song is in your iCloud Music Library, the next sync uploads the new audio there and then deletes the old track. WAV and AIFF files are saved as ALAC (`.m4a`), which sounds exactly the same, but can carry the tags and artwork and be uploaded to iCloud.

The old track is only deleted if it is certainly that song: the app uploaded or downloaded it itself, or it has exactly the audio that the song had here. If the app only found the track by its name, for example because the Music app uploaded the song or an earlier version of Leaks Manager did, and Apple converted the file, then both stay and the app tells you. To replace the track yourself, delete it in Apple Music, sync, and choose "Upload to Apple Music Again" in the song's menu.

Known limit: if you use Leaks Manager on several computers with the same Apple account, only the one with the upgrade knows that the two tracks are the same song. The others move their song to `removed/` and get the new track as a new song, without what only the app there knew about it.

## Metadata Workflow

An import calls the backend twice, both times in `internal/library/workflows.go`:

1. `UploadAndExtractMetadata` saves the files, reads their tags, and returns the artists that the library doesn't know.
2. The user maps those artists in the renderer.
3. `CreateSongsWithMetadata` creates the songs and any new artists, matches producers from the filename, and writes tags back to each file.

Tags can be written to MP3, M4A, FLAC, and OGG files.

## Project Structure

```text
.
├── main.go                    # embeds the renderer and starts the app
├── internal/
│   ├── app/                   # window, methods the renderer calls, file routes
│   ├── applemusic/            # Apple Music sync
│   ├── audio/                 # decodes and compares songs, for upgrades
│   ├── audiofile/             # recognizes downloaded audio files
│   ├── catalog/               # songs from Google Sheets trackers and the Juice WRLD API
│   ├── db/                    # SQLite connection and migrations
│   ├── grandslam/             # the part of the Apple sign-in that accepts security keys
│   ├── icloud/                # Apple sign-in, and access to the iCloud Music Library
│   ├── icloudsync/            # sync from the iCloud Music Library to the app
│   ├── library/               # CRUD, import workflow, tag write-back, settings
│   ├── metadata/              # reading and writing audio tags
│   ├── models/                # types shared with the renderer
│   ├── mp4box/                # walks through the boxes of MP4 files
│   ├── securitykey/           # FIDO2 keys: USB, or the dialog of Windows
│   └── storage/               # data folder and upload path guards
├── build/                     # packaging for each platform
└── svelte/                    # SvelteKit renderer
```

## Adding a Migration

1. Add `00000N_name.up.sql` and `00000N_name.down.sql` to `internal/db/migrations/`.
2. Restart the app. The `.up.sql` files are embedded in the binary and applied at startup.

## License

Leaks Manager is free software under the [GNU Affero General Public License v3.0](LICENSE). It includes [amcore-hiro-go](https://github.com/SyngUp/amcore-hiro-go), which has the same license. [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) has the notices of the audio decoders.
