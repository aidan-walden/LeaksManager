# AGENTS.md

## What This Is

Leaks Manager is a **Wails v3 desktop app**: a Go backend (`main.go`, `internal/`) with a SvelteKit/Svelte 5 renderer (`svelte/`) and an embedded SQLite database. It manages songs, albums, artists, and producers, reads/writes audio metadata, stores uploaded audio/artwork, and can sync to Apple Music on macOS.

## Commands

Run all commands from the repo root unless noted. `mise.toml` pins Go, pnpm and the `wails3` CLI; prefix commands with `mise exec --` if mise isn't active in your shell.

```bash
pnpm install                     # renderer dependencies
pnpm dev:app                     # run the app with hot reload
pnpm build                       # build the app into bin/
pnpm package                     # build installers for this platform

pnpm test                        # Go tests, then renderer tests
go test -race ./...              # Go tests only
pnpm test:frontend               # renderer tests only
pnpm check                       # go vet and svelte-check
wails3 task generate:bindings    # regenerate the TypeScript bindings

cd svelte && pnpm lint           # prettier --check
```

Set `LEAKS_MANAGER_DATA_DIR` to a temporary folder when running the app for a test, so real data is never touched.

## Architecture: Renderer to Go

The renderer calls methods on `Service` in `internal/app/service.go` through generated Wails bindings.

**Layers** (each wraps the one below):
1. `svelte/src/lib/ipc/generated/` is generated from `Service` and `internal/models`. Never edit it; commit it after regenerating.
2. `svelte/src/lib/ipc/bindings.ts` exposes `RawIpcBindings`: the generated calls, plus the conversions where the renderer's types differ from Go's. `types.ts` has the data types.
3. `svelte/src/lib/services/ipc-actions.svelte.ts` provides the camelCased component-facing API and shows a notification when a call fails.
4. `svelte/src/lib/contexts/app-services.ts` provides the app-services context (`syncState`, `runtimeErrors`, `ipcActions`) consumed through `getAppServicesContext()`.

To add a method: add it to `Service`, regenerate the bindings, then add it to `ipc-actions.svelte.ts`.

A form sends only the fields that the user changed (`changedFields`), because the sync from iCloud can change the others while it is open. In `UpdateSongInput` and `UpdateAlbumInput`, an omitted field stays as it is, and a blank or 0 clears it.

JSON contract (`internal/models/models.go`): a nullable output is a pointer without `omitempty`, so it arrives as `null`. Output slices are never nil. Optional inputs are pointers with `omitempty`.

**Files don't travel in method calls.** Wails rejects calls over 64 MiB. `internal/app/assets.go` routes these paths:
- `/uploads/...` serves saved audio and artwork.
- `/staged-uploads/{id}` receives a file in chunks, ahead of the call that imports it.
- `/dropped-files/{id}` serves files dropped on the window, on Linux only, because WebKitGTK hides them from the page.

## Architecture: Go Backend

- `internal/app/` is the only package that knows about Wails: window, dialogs, service, routes.
- `internal/library/` is the domain logic. `query.go` has the shared query helpers.
- `internal/metadata/` reads and writes tags with TagLib (WASM, no CGO). A zero field in `Tags` leaves the file's tag alone. `sandbox.go` replaces the runtime of the `taglib` package, through two of its unexported variables, by one that limits the memory and the time of every call. `TestLimitsOfTagLib` guards that when the package is updated.
- `internal/applemusic/` drives the Music app via `osascript`. Titles and paths are untrusted: pass them as `argv`, never inside the script.
- `internal/icloud/` signs in to Apple and uploads to the iCloud Music Library through the unofficial `amcore-hiro-go` SDK. It works on every platform. Never log a sign-in's arguments. `signin.go` asks `grandslam` first whether the account has security keys, because the SDK's sign-in only knows codes.
- `internal/icloudsync/` brings the songs that the user uploaded to iCloud down into the library. See "iCloud Sync".
- `internal/audio/` decodes songs and compares them: the same recording, what is missing, how good. It has no CGO and needs no ffmpeg. See "Upgrades".
- `internal/audiofile/` recognizes a downloaded file by its content. Use it for every file that didn't come from the user. It counts a file's parts first (`limits.go`), because a crafted file of a few megabytes keeps TagLib busy until its limits stop it. That only refuses the usual ones early, so don't chase what gets around it, and never refuse a valid file.
- `internal/mp4box/` walks through an MP4 file's boxes. Use it instead of a parser that builds an object for every box.
- `internal/grandslam/` signs in to Apple's GrandSlam service and trades a confirmed security key for a token that the SDK takes as the password. It links to one unexported SDK function; `TestProvisionOptionsMatchTheSDK` guards it when the SDK is updated. `grandslamtest` is a fake Apple for tests: never test with a real account.
- `internal/securitykey/` gets a signature from a FIDO2 key, over USB or through `webauthn.dll` on Windows.
- `internal/catalog/` reads Google Sheets trackers and the Juice WRLD API, caches them, and downloads their songs. Sheets, API answers and downloads are untrusted: make every request through `request` in `client.go`, which refuses private addresses. It never writes library tables itself.
- `internal/storage/` finds the data folder and guards upload paths. Any path from the renderer must go through `UploadsFilePath`.
- `internal/db/` opens SQLite and runs migrations.

Inside `db.InTx`, query only through `tx`. The transaction holds the write lock, so writing through the `*sql.DB` would block.

## Metadata Upload Workflow

The import is two-phase by design:
1. `UploadAndExtractMetadata(files, albumID)` saves files, extracts metadata, parses artist strings, and returns unmapped artists.
2. The frontend collects mapping decisions.
3. `CreateSongsWithMetadata(input)` resolves/creates artists, applies album/artwork inheritance, matches producers from the filename, creates songs, and writes metadata back.

It returns an error only if it created no songs, because the renderer deletes every upload after an error.

Tags can be written to MP3, M4A, FLAC, and OGG.

## Catalog

`parse.go` reads a sheet's public HTML view, so it also works for sheets with downloads disabled. Each tab is cached as JSON in `catalog_tabs`, and a failed refresh keeps that copy.

- **What the sheet lists wins, field by field.** Listed artists and producers are found or created by their exact names. Only a field that the sheet lacks (`???` counts as lacking) uses the file's tags, artist mapping or producer aliases. If only the lead artist is unknown, the listed guests are kept. See `internal/library/catalog.go`.
- **Every catalog album maps to a local album**, which the user chooses once. `StartCatalogDownloads` starts nothing while an album in the batch has no choice. Deleting the local album deletes the choice, so the user is asked again.
- "Create New" is only a choice until the first download succeeds. `ImportDownload` looks up the choice and creates the album, artists, producers and song in one transaction, so a failed import leaves nothing behind.
- Mappings and download records use the spreadsheet's ID and keys made from names, never row IDs, so they survive a refresh.
- **The Juice WRLD API is a source like a sheet** (`juicewrld.go`). It is read into the same `tab`, so only the fetch differs. Its ID in the `spreadsheet_id` columns is `juicewrldapi.com`, and its tabs are the API's categories and the channels of its file browser (`juicewrld_files.go`). Of a file, only the path is known: it is keyed by that, and `song.Edit` marks what isn't the song itself (instrumentals, fans' edits), so that it is never an upgrade. Any link to its site adds the whole database. A song is on its album or else in its era, and one from an era such as "Mainstream releases grouping" is a single. The API's own IDs aren't used, and a list shorter than its `count` is an error. `bitrate` describes the known originals and not the file, so it is a note and never the quality.
- **Every file host is a `Downloader`** (`downloader.go`). To support another one, embed `baseDownloader` in `hosts.go`, override only what differs, and add it to `downloaders`. The transfer with its limits is shared by all, so never write another one. Only use a host's ordinary public download. Anything that needs a login or captcha opens in the browser.
- Go reports download progress with the `catalog-downloads` event. Events and `GetCatalogDownloads` can arrive out of order, so the renderer compares revisions.

## iCloud Sync

The checkbox in Settings → Apple Music brings the user's uploads from iCloud down to the app. The other direction is the ordinary sync button.

- **It only reads from iCloud.** `icloud.Remote` has no method that changes anything, and must not get one. It only downloads files that the user uploaded, without copy protection. Never use the SDK's key, licence or decryption functions. Never log or show a download link: whoever has it can download the file.
- `icloud_tracks` has every track of the account and is also the queue, so `SaveICloudChanges` can store Apple's revision before the downloads are done.
- **Both directions merge field by field** (`icloud_merge.go`), against two snapshots of the last moment that both sides agreed: `seen` is what Apple said, and `base` what the song itself said. An edit in Apple Music is a difference between `tags` (now) and `seen`, and an edit here is one between the song and `base`. Never compare the song with Apple's values, because the app writes some differently, such as credits. An edit here wins, and a snapshot only moves on for fields that are equal again.
- **`base` never has a made-up value.** `songValues.own` is what the user entered on the song or its album, and is blank where the app fills a gap (the album artist of a song without an album, the name of an automatic single). Only a change of `own` is an edit. A made-up value follows the value that it is made from (`followers`), if Apple's does too. It is only sent after another look at Apple's list (`ICloudPush.MadeUp`), or it could replace what the user set there during the push. A key that `base` lacks is unknown, and counts as an edit unless both sides are equal.
- A push first merges (`PrepareICloudPush`), then sends only the fields that changed here (`Song.Edit`).
- **An upload must say what an MP3 is as Apple's own app does** (`describeMP3`). Otherwise Apple asks for AAC, the SDK sends the MP3 anyway, and Apple lists it as AAC. That plays on the web, but not on an iPhone.
- An upload is noted in `icloud_uploads` before it starts. If its answer is lost, `linkLostUploads` finds the track, in a push or in the sync, and nothing is uploaded or downloaded twice.
- **Apple's list can lag behind an upload, so "not listed" never means "not there".** A song with an unanswered upload isn't uploaded again within an hour (`lostAfter`), and one with a known ID only if Apple doesn't find that either. After the hour, look at a new list first. Only an error from before the SDK announced the song is a certain failure (`internal/icloud/upload.go`), which can be repeated at once. An upload that turns up after another one took its place is ignored.
- A song that is linked by its name can get a track with the audio from before an upgrade (`linkByName`). So the next push listens to it, if the song ever had other audio. A song that never had any other is linked without a comparison, which is a known limit: a track of another recording with the same name stays unnoticed until the song gets an upgrade. Nothing is deleted then. Songs with the same name are told apart by the album, then by what they are called and how long they are now.
- An album that the user renames in Apple Music for all of its songs at once is renamed here. Otherwise the song moves to a new album that takes over the genre, year and artwork. An album that this leaves empty is only deleted if the sync created it (`icloud_albums`). What it has comes along first (`completeICloudAlbum`).
- `songs.change_count` goes up with every change that has to be pushed. Read it before a push and pass it on to mark the song as synced, or an edit made during the push is lost.
- **`linkICloudTrack` is the only place that makes a song and a track one.** It sets the snapshots, `songs.icloud_id`, and replaces the song's earlier track.
- `markSynced` comes last in a transaction, or the triggers undo it and the song is pushed again.
- `presence` says whether Apple still has a track. A full list without it is only a suspicion, which `Lookup` has to confirm. If many are missing, nothing is removed or downloaded (`ManyMissingError`). A removed song's file goes to `removed/`.
- A song that isn't the sync's own, or has unpushed edits, stays when its track is deleted. The track is then `gone`, and the song isn't uploaded until the user asks for that (`UploadSongAgain`). The same goes for a song that was pushed before the sync was on and whose track nobody finds (`unsure`, then `gone`): it may be in another account.
- One song that fails must not hold up the others: put it off with `DelayICloudTrack`. `icloud_unready` has the songs that Apple lists without an ID yet.
- A trigger records songs that the user deletes here in `icloud_deleted`, so they never come back.
- All state is per account. The two directions never run at once: a push calls `Pause`, which interrupts the sync.
- After a change to the merge or to the replacements, run `TestRandomSync` with more seeds; its comment says how.
- Go reports the status with the `icloud-sync` event. The renderer compares revisions, and doesn't refresh while a dialog or menu is open.

## Upgrades

Finds better files in the sheets for songs of the library (`internal/catalog/upgrade*.go`), and swaps only the audio.

- **Nothing is downloaded before the user chose songs, or all of them.** `UpgradeCandidates` lists the songs from the stored sheets and changes nothing. `CheckChosen` also goes by the stored sheets, because a refresh would make the offers of other songs out of date, and it leaves the rows and files of all other songs alone. So don't add anything to a check that isn't about its own songs, unless it is for all songs (`chosen == nil`).
- A chosen song that is up to date isn't compared again. Only a dead link is tried at once, and not after some days as in a check of all songs. The check asks again if it would download more than the user saw (`UpgradeSelection.Files`).
- The selection is in the renderer's `localStorage`, for a check that was interrupted. What was compared drops out, because Go says that it is up to date.
- **Another version is another song.** `identify` splits a title into song and version. An uncertain match may be offered, but never as "Better" (`confirmed`).
- **"Better" is applied without anyone listening, so it has to be right.** In doubt an offer is "Not certain", with the plain reason. Only a wrong song or a file that is clearly worse is rejected.
- **Only what was heard counts.** A bitrate can be fake, so `JudgeQuality` compares the treble, the bass and the stereo sides (`audio.Detail`). A high cutoff proves nothing, and more treble alone is never "Better". `OtherMix` finds other drums, louder vocals and the like, and `OtherSides` what is only on the left or right. Compare the worst seconds, not the usual one, because a change can be short. The limits come from many real encodes: after a change, compare a lot of real songs again, not only the generated clips.
- If each file wins at something and one has more of the song or fewer tags, only the user can choose. `decide` (`upgrade_decision.go`) says for which offers, and what speaks for each file. Don't work that out in the renderer, and only claim what was measured. Such an offer is never taken together with others (`TakeUpgrades` refuses it). The dialog asks once by itself, after a check or when the view opens. `song_upgrades.asked` has a hash of what the user was asked, so a new copy of the same file is no reason to ask again, but another choice is.
- What is new at the end only belongs to the song if yours stops abruptly there and the new length fits the sheet. What is new at the start can always be talk, so it is never "Better".
- If yours is cut or tagged, a file at the same bitrate can still be a fake. It is only "Better" if its treble is the same as yours (`SoundsAsGood`).
- Results are in `song_upgrades`, with a fingerprint of the song's file and the sheet's claims. The same result isn't found out or offered twice. The migration explains the states.
- A link that failed waits until all others had their turn, and is dead after a few errors of the host. A host that fails several times in a row is left alone for the rest of the check, which goes on with the others.
- An offer stays when a later check fails or doesn't get to its link (`judgeAgain`), and follows the sheet and the song's name (`reviewOffers`). The renderer sends the `Revision` that the user saw, and another one is refused.
- `Library.ReplaceAudio` is the only way to swap a file: complete new file, then the database, then the old file goes to `replaced/`. `FinishUpgrades` repeats the last step after a crash. A song in the Music app keeps its old file in place.
- **A song gets WAV and AIFF as ALAC in an M4A file** (`audio.WriteALAC`, our own encoder in `alac.go`), because they take no tags here and Apple refuses them. ALAC is the only lossless format that both the tags and the Music app support. `WriteALAC` decodes the result again and compares every sample, so keep that check. The offer itself stays a WAV file until the user takes it. More than two channels aren't converted. Ordinary downloads and imports of WAV aren't either.
- The swap changes nothing in iCloud and doesn't reset `synced`. It adds a row to `icloud_replacements`, which the next push works off (`internal/applemusic/replace.go`): upload the new track, compare its audio, link it, then delete the old one by its stored ID. **Any doubt keeps the old track.** Save the state before each step that Apple sees, so that a crash never causes a second upload.
- **A track is only deleted after the app listened to it and heard the song's earlier audio** (`listenToOld`), once before the upload and again right before the deletion. A name or a length proves nothing. **It must have exactly the audio (`audio.Hash`) that the song had, or the link must be certain** (`icloud_own_tracks`: Apple answered an upload of this song with this ID, or the sync made the song from this track) and then it may also sound like it (`audio.IsConversion`). Every other link counts as one by name: a lost upload that was found, a new version that was found (`Found`), and all links from before migration 10. For those, a track that only sounds the same is `kept` (`errOnlyByName`), because no comparison hears every other mix. Don't soften that by a better comparison. `earlier_audio` has the hash of what a song had, so the files can be deleted. The file of an upgrade only gets into it if iCloud may have had it as this song (`replaced_files.in_icloud`): if the user undid an upgrade to a wrong song, a track with that audio is their other song, and must not be deleted. If the audio is another one or can't be compared, nothing is uploaded and the user is told once (`kept`). A failed download is tried again.
- A track that was only found by its name has an empty `had_file` until a push has listened to it. If it already has the song's audio, that ends the replacement.
- Two songs with one name can get each other's lost upload. Both are in `doubt` then, and the next push listens to their tracks.
- A track has one row in `icloud_replacements`. Drop it with `dropReplacements`, or another song that shares the track is forgotten.
- If two songs share a track, the upgraded one gets a track of its own (`UnshareICloudTrack`), and the other one keeps the shared one. Only copies of one recording may share a track (`taken`).
- `audio.IsConversion` says whether a file is the same mix and complete. Only the quiet end of a long fade can be missing (`MaxFade`). For the new version it compares from the start (`fromStart`), so that short songs and loops work too.
- If the file that was sent is gone, only its hash (`ICloudNewVersion.Audio`) proves a new version, never the length. `DeleteReplacedFiles` keeps the files that `icloud_new_versions` names.
- **Apple takes an upload for the old track if both say the same, and then ignores the new audio.** So a new version is uploaded with `TempTitle`, and `CarryOver` gives it its real title before it is linked. If Apple still answers with the number of a track that was there before, `keepListed` stops the upload before anything changes (`ErrReused`). The SDK deletes the track of a failed upload, which `keepListed` also refuses for those tracks.
- A replacement may start with a list that is seconds old (`RefreshOlder`). The one right before the deletion is always new.
- On another computer with the same account, the song is removed and arrives as a new one. That is a known limit.
- **No state of a replacement may hold up the song's details or be without a way out.** What can't be replaced is `kept` until the next upgrade. An undo drops a replacement that isn't linked yet, leaves both tracks alone, and tells the user that there are two. If the user deletes the new track before the old one is gone, the song gets the old one back (`unlinkICloudReplacement`).
- Each upload of a new version has a row in `icloud_new_versions` until it is linked or a month old, also after the app gave up on it, so that a late one never becomes a song of its own. While its number is unknown, every similar track is left alone (`MayBe`), until a push or the sync to the app (`SettleVersions`) finds out by the audio and the details (`isVersion`). The user's own upload of the same song must not be taken for it. It isn't in `icloud_uploads`, because `linkLostUploads` links what it finds by name.
- What the user edits on the old track after the upload is carried over to the new one before the song is linked, and again before the deletion (`CarryOver` in `internal/icloud/replace.go`). `OldTags` moves on each time, or an edit would be carried over twice.
- The new track takes over what only iCloud has: the rating, and the artwork if the song has none here or the user chose another one there. If that can't be read, nothing is uploaded. `artwork_seen` is NULL if nobody knows whether the track ever had the song's artwork, and then iCloud's wins.
- The player plays from `/uploads/...`, and from a blob only if that fails, because WebKitGTK refuses about every fifth blob. It also often says that a file is 0 seconds long until something seeks in it (`measure`). A browser shows neither, so try changes in the real window.

## Database & Migrations

Migrations live in `internal/db/migrations/*.sql` and are embedded in the binary. The runner keeps the single-row `schema_migrations` contract from earlier releases, so existing databases open unchanged.

Core tables include `songs`, `albums`, `artists`, `producers`, `producer_aliases`, `settings`, and ordered many-to-many junctions such as `song_artists`, `album_artists`, `song_producers`, and `producer_alias_artists`.

Migrations `000002_sync_triggers` and `000004_song_album_sync_trigger` reset `synced = 0` when relevant metadata changes. Keep that invariant in mind when editing metadata-affecting columns.

To add a migration, create matching `00000N_name.up.sql` and `00000N_name.down.sql` files, then restart the app.

## Frontend

- A list that scrolls inside of the page needs `containScroll`, and one next to the page's own list `ownScroll` (`features/catalog/own-scroll.ts`). `overscroll-behavior` alone does nothing for a list that fits, and in Chromium it breaks Page Down there.
- Svelte 5 (runes), SvelteKit with `adapter-static`, SSR disabled under `svelte/src/routes/`.
- Routing is tab-based under `routes/[tab]/`; entity views live in `lib/components/inner-view/`.
- What the Albums view is filtered to is in the query (`/albums/?artist=3&album=5`, `lib/features/library/library-view.ts`). Don't make it a route of its own: that mounts `inner-view.svelte` again, which loses the running imports and downloads.
- `page.data.songs` is only the first page. A view that needs all songs takes them from `LibrarySongs`, which loads them again after each change.
- Components read loaded entities from `page.data` (`$app/state`), typed as `InitialData` in `app.d.ts`; `lib/stores/sync.svelte.ts` tracks Apple Music sync state.
- UI uses shadcn-svelte-extras (jsrepo) + Tailwind v4. Prefer an existing component from `@ieedan/shadcn-svelte-extras` via jsrepo before hand-writing a new one.

## Conventions

- Tests are colocated: `*_test.go` and `*.test.ts`. Go tests use real SQLite files in `t.TempDir()`.
- Run `pnpm test` and `pnpm check` before considering a change done.
- Platform code (`*_darwin.go`, `*_windows.go`) needs a check on that platform; at least run `GOOS=... go vet` on packages without CGO.
