# Audio metadata fixtures

Used by `crates/core/tests/metadata*.rs`. Tests copy these to a temp dir before writing.

| File | Origin |
| --- | --- |
| `clip.mp3`, `clip.flac`, `clip.ogg` | The base64 clips `FIXTURE_MP3`, `FIXTURE_FLAC`, `FIXTURE_OGG` from `electron/metadata.test.ts` (silent ffmpeg clips; the OGG one is Opus). |
| `clip.m4a` | Generated with Mediabunny exactly as `makeSilentM4a` in that test does (4410 frames of stereo PCM s16 at 44.1 kHz in MP4). |
| `cover.png` | `PNG_8x8` from that test. |
| `app-tagged.{mp3,flac,m4a,ogg}` | The matching `clip.*` tagged by `writeMetadata` in `electron/metadata.ts` (the current app's writer) with title "App Title", artist "Artist A, Artist B", album artist "Artist A", album "App Album", genre "Rap", date 2023-06-15, track 3 of 10, cover `cover.png`, and `raw: { TCOM, ©wrt, PRODUCER }` = "Prod One, Prod Two" (what `buildSongTags` emits). |
| `mediabunny-report.json` | What Mediabunny's `readMetadata` (plus raw tags) reported for each file above, for comparison with the Rust reader. |

All eight audio files decode with `ffprobe` and report a positive duration.

Note: Mediabunny wrote every `raw` key into every format, not only the native one. The
app-tagged MP3 has a `TCOM` frame and a malformed frame with id `A9 77 72 74` (`©wrt` in
Latin-1); the M4A has `©wrt` and a `TCOM` atom; FLAC and OGG have `PRODUCER`, `TCOM` and a
malformed field named with the same Latin-1 bytes.
