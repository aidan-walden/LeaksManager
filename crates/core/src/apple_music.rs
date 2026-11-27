//! Apple Music integration (macOS). Port of `electron/apple-music.ts`.
//!
//! Song titles and paths are untrusted, so they are NEVER interpolated into the script
//! source: they reach osascript as runtime arguments and are read inside an `on run argv`
//! handler as `item N of argv`. `std::process::Command` passes arguments without a shell,
//! like `execFile`.
//!
//! Every process call goes through [`ScriptRunner`], so tests can stub it the way the
//! Vitest suite stubs `execFile`. The module compiles on every platform; the real
//! [`OsascriptRunner`] checks the platform at run time.
//!
//! The "open Apple Music?" question belongs to the UI (design decision 9): call
//! [`is_running`], ask with [`OPEN_PROMPT_TITLE`]/[`OPEN_PROMPT_MESSAGE`], and on
//! acceptance call [`open_and_wait`]; on refusal fail with [`MUST_BE_OPEN_MESSAGE`].

use std::path::Path;
use std::process::Command;
use std::thread::sleep;
use std::time::Duration;

use rusqlite::{Connection, params};

use crate::domain::models::{SongReadable, SyncItemResult, SyncResult, SyncStatus};
use crate::domain::rows::now;
use crate::domain::settings::{get_settings_for, is_mac};
use crate::domain::songs::{effective_album_name, get_song_readable};
use crate::domain::tags::{TagWriteOptions, write_song_metadata_internal};
use crate::error::{Error, Result};
use crate::paths::static_file_path;

/// Error returned off macOS (`syncSongsToAppleMusic`'s platform check).
pub const NOT_MACOS_MESSAGE: &str = "Apple Music sync is only available on macOS";
/// Error when the user declines to open Apple Music.
pub const MUST_BE_OPEN_MESSAGE: &str = "Apple Music must be open to continue";
/// Error when Apple Music did not start in time.
pub const DID_NOT_OPEN_MESSAGE: &str = "Apple Music did not finish opening";
/// Title of the "open Apple Music?" question.
pub const OPEN_PROMPT_TITLE: &str = "Apple Music Closed";
/// Text of the "open Apple Music?" question.
pub const OPEN_PROMPT_MESSAGE: &str =
    "Apple Music needs to be open before continuing. Open Apple Music now?";
/// Buttons of the "open Apple Music?" question: accept (default), then cancel.
pub const OPEN_PROMPT_BUTTONS: [&str; 2] = ["Open Apple Music", "Cancel"];

const OPEN_WAIT_ATTEMPTS: u32 = 20;
const OPEN_WAIT_INTERVAL: Duration = Duration::from_millis(250);

/// Fails with [`NOT_MACOS_MESSAGE`] unless running on macOS.
pub fn ensure_macos() -> Result<()> {
    if cfg!(target_os = "macos") {
        Ok(())
    } else {
        Err(Error::msg(NOT_MACOS_MESSAGE))
    }
}

/// The processes Apple Music integration runs.
pub trait ScriptRunner {
    /// Runs `osascript -e <script> <args...>` and returns its stdout.
    fn run_script(&self, script: &str, args: &[String]) -> Result<String>;
    /// `pgrep -x Music` succeeded.
    fn is_music_running(&self) -> bool;
    /// Runs `open -a Music`.
    fn open_music(&self) -> Result<()>;
}

/// The real runner: spawns `osascript`, `pgrep` and `open` directly, without a shell.
#[derive(Debug, Clone, Copy, Default)]
pub struct OsascriptRunner;

impl ScriptRunner for OsascriptRunner {
    fn run_script(&self, script: &str, args: &[String]) -> Result<String> {
        ensure_macos()?;
        let output = Command::new("osascript")
            .arg("-e")
            .arg(script)
            .args(args)
            .output()?;
        if output.status.success() {
            return Ok(String::from_utf8_lossy(&output.stdout).into_owned());
        }
        let stderr = String::from_utf8_lossy(&output.stderr);
        let mut argv = vec!["-e", script];
        argv.extend(args.iter().map(String::as_str));
        let message = command_failed_message("osascript", &argv, &stderr);
        let out = stderr.trim().to_string();
        eprintln!(
            "[AppleScript] osascript failed: {message}\n[AppleScript] output:\n{out}\n[AppleScript] script:\n{script}"
        );
        if !out.is_empty() {
            return Err(Error::msg(format!("{message}: {out}")));
        }
        Err(Error::msg(message))
    }

    fn is_music_running(&self) -> bool {
        if ensure_macos().is_err() {
            return false;
        }
        Command::new("pgrep")
            .args(["-x", "Music"])
            .output()
            .map(|o| o.status.success())
            .unwrap_or(false)
    }

    fn open_music(&self) -> Result<()> {
        ensure_macos()?;
        let output = Command::new("open").args(["-a", "Music"]).output()?;
        if output.status.success() {
            return Ok(());
        }
        let stderr = String::from_utf8_lossy(&output.stderr);
        Err(Error::msg(command_failed_message(
            "open",
            &["-a", "Music"],
            &stderr,
        )))
    }
}

/// The message Node's `execFile` gives a command that exits non-zero, which the
/// TypeScript surfaced: `Command failed: <file> <args joined by spaces>\n<stderr>`.
fn command_failed_message(file: &str, args: &[&str], stderr: &str) -> String {
    let mut cmd = file.to_string();
    for arg in args {
        cmd.push(' ');
        cmd.push_str(arg);
    }
    format!("Command failed: {cmd}\n{stderr}")
}

/// Whether Apple Music is running.
pub fn is_running(runner: &dyn ScriptRunner) -> bool {
    runner.is_music_running()
}

/// Opens Apple Music unless it is running, then waits up to five seconds for it to start.
pub fn open_and_wait(runner: &dyn ScriptRunner) -> Result<()> {
    open_and_wait_with(runner, OPEN_WAIT_ATTEMPTS, OPEN_WAIT_INTERVAL)
}

fn open_and_wait_with(runner: &dyn ScriptRunner, attempts: u32, interval: Duration) -> Result<()> {
    if runner.is_music_running() {
        return Ok(());
    }
    runner
        .open_music()
        .map_err(|err| Error::msg(format!("failed to open Apple Music: {err}")))?;
    for _ in 0..attempts {
        if runner.is_music_running() {
            return Ok(());
        }
        sleep(interval);
    }
    Err(Error::msg(DID_NOT_OPEN_MESSAGE))
}

/// An AppleScript fragment and the argv values it reads, in argv order.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ScriptParts {
    pub script: String,
    pub args: Vec<String>,
}

/// Checks whether a track with the given persistent ID exists.
pub fn verify_track_script(persistent_id: &str) -> ScriptParts {
    ScriptParts {
        script: concat!(
            "\n",
            "\t\ton run argv\n",
            "\t\t\ttell application \"Music\"\n",
            "\t\t\t\ttry\n",
            "\t\t\t\t\tfirst track whose persistent ID is (item 1 of argv)\n",
            "\t\t\t\t\treturn \"true\"\n",
            "\t\t\t\ton error\n",
            "\t\t\t\t\treturn \"false\"\n",
            "\t\t\t\tend try\n",
            "\t\t\tend tell\n",
            "\t\tend run\n",
            "\t",
        )
        .to_string(),
        args: vec![persistent_id.to_string()],
    }
}

/// Searches the library by name + artist, returning the persistent ID or "".
pub fn find_track_script(name: &str, artist: &str) -> ScriptParts {
    ScriptParts {
        script: concat!(
            "\n",
            "\t\ton run argv\n",
            "\t\t\ttell application \"Music\"\n",
            "\t\t\t\tset matches to (every track of playlist \"Library\" whose name is (item 1 of argv) and artist is (item 2 of argv))\n",
            "\t\t\t\tif (count of matches) > 0 then\n",
            "\t\t\t\t\treturn persistent ID of first item of matches\n",
            "\t\t\t\telse\n",
            "\t\t\t\t\treturn \"\"\n",
            "\t\t\t\tend if\n",
            "\t\t\tend tell\n",
            "\t\tend run\n",
            "\t",
        )
        .to_string(),
        args: vec![name.to_string(), artist.to_string()],
    }
}

/// Builds AppleScript lines that set metadata on a track variable. Untrusted text values
/// (name/artist/album/genre) are read from argv: `arg_start` is the 1-based argv index of
/// the first value this builder consumes. Numeric values (year/track number) are integers
/// and are interpolated directly.
pub fn build_metadata_script(
    track_var: &str,
    song: &SongReadable,
    album_name: &str,
    arg_start: usize,
) -> ScriptParts {
    let mut lines: Vec<String> = Vec::new();
    let mut args: Vec<String> = Vec::new();
    let mut next_arg = |value: &str| -> String {
        args.push(value.to_string());
        format!("(item {} of argv)", arg_start + args.len() - 1)
    };

    lines.push(format!(
        "set name of {track_var} to {}",
        next_arg(&song.song.name)
    ));
    lines.push(format!(
        "set artist of {track_var} to {}",
        next_arg(&song.artist)
    ));
    // Always set, so an empty name clears the album of a song that left one.
    lines.push(format!(
        "set album of {track_var} to {}",
        next_arg(album_name)
    ));
    if let Some(genre) = &song.song.genre {
        lines.push(format!("set genre of {track_var} to {}", next_arg(genre)));
    }
    if let Some(year) = song.song.year {
        lines.push(format!("set year of {track_var} to {year}"));
    }
    if let Some(track_number) = song.song.track_number {
        lines.push(format!("set track number of {track_var} to {track_number}"));
    }

    ScriptParts {
        script: lines.join("\n\t\t"),
        args,
    }
}

/// The song's artwork, falling back to its album's, as a stored relative path. Empty
/// strings count as no artwork, like the TypeScript `||`.
pub fn artwork_rel_path(song: &SongReadable) -> Option<&str> {
    song.song
        .artwork_path
        .as_deref()
        .filter(|p| !p.is_empty())
        .or_else(|| {
            song.album
                .as_ref()
                .and_then(|a| a.artwork_path.as_deref())
                .filter(|p| !p.is_empty())
        })
}

/// Builds AppleScript lines that set or clear artwork on a track variable. `artwork_path`
/// is the resolved absolute path (None or "" clears the artwork); it is untrusted and read
/// from argv item `arg_start` when present.
pub fn build_artwork_script(
    track_var: &str,
    artwork_path: Option<&str>,
    arg_start: usize,
) -> ScriptParts {
    let Some(path) = artwork_path.filter(|p| !p.is_empty()) else {
        return ScriptParts {
            script: format!(
                "if (count of artworks of {track_var}) > 0 then delete every artwork of {track_var}"
            ),
            args: Vec::new(),
        };
    };

    ScriptParts {
        script: format!(
            "\n\t\tset artworkFile to POSIX file (item {arg_start} of argv)\n\
             \t\tset artworkData to read artworkFile as picture\n\
             \t\tif (count of artworks of {track_var}) = 0 then\n\
             \t\t\tmake new artwork at end of artworks of {track_var} with properties {{data:artworkData}}\n\
             \t\telse\n\
             \t\t\tset data of artwork 1 of {track_var} to artworkData\n\
             \t\tend if\n\
             \t"
        ),
        args: vec![path.to_string()],
    }
}

/// Updates an existing track's metadata and artwork. argv: item 1 = persistent ID, then
/// metadata values, then the artwork path.
pub fn update_track_script(
    persistent_id: &str,
    song: &SongReadable,
    album_name: &str,
    artwork_path: Option<&str>,
) -> ScriptParts {
    let metadata = build_metadata_script("t", song, album_name, 2);
    let artwork = build_artwork_script("t", artwork_path, 2 + metadata.args.len());
    let mut args = vec![persistent_id.to_string()];
    args.extend(metadata.args);
    args.extend(artwork.args);
    ScriptParts {
        script: format!(
            "\n\t\ton run argv\n\
             \t\t\ttell application \"Music\"\n\
             \t\t\t\tset t to first track whose persistent ID is (item 1 of argv)\n\
             \t\t\t\t{}\n\
             \t\t\t\t{}\n\
             \t\t\tend tell\n\
             \t\tend run\n\
             \t",
            metadata.script, artwork.script
        ),
        args,
    }
}

/// Adds a track file to the library, returning its persistent ID. argv: item 1 = POSIX
/// path, then metadata values.
pub fn add_track_script(file_path: &str, song: &SongReadable, album_name: &str) -> ScriptParts {
    let metadata = build_metadata_script("newTrack", song, album_name, 2);
    let mut args = vec![file_path.to_string()];
    args.extend(metadata.args);
    ScriptParts {
        script: format!(
            "\n\t\ton run argv\n\
             \t\t\ttell application \"Music\"\n\
             \t\t\t\tset newTrack to add POSIX file (item 1 of argv)\n\
             \t\t\t\t{}\n\
             \t\t\t\treturn persistent ID of newTrack\n\
             \t\t\tend tell\n\
             \t\tend run\n\
             \t",
            metadata.script
        ),
        args,
    }
}

fn run(runner: &dyn ScriptRunner, parts: &ScriptParts) -> Result<String> {
    runner.run_script(&parts.script, &parts.args)
}

/// Checks whether a track with the given persistent ID exists. A script error (such as a
/// timeout) is returned as an error, never as "missing".
pub fn verify_track(runner: &dyn ScriptRunner, persistent_id: &str) -> Result<bool> {
    Ok(run(runner, &verify_track_script(persistent_id))?.trim() == "true")
}

/// Searches the library by name + artist. Returns the persistent ID, or "" if not found.
pub fn find_track(runner: &dyn ScriptRunner, song: &SongReadable) -> Result<String> {
    Ok(
        run(runner, &find_track_script(&song.song.name, &song.artist))?
            .trim()
            .to_string(),
    )
}

/// Finds the song's track: first by its saved persistent ID, then by name and artist.
/// Returns "" only when both lookups succeed and find no track. A lookup error is
/// returned, because the track may exist and adding it could create a duplicate.
pub fn find_existing_track(runner: &dyn ScriptRunner, song: &SongReadable) -> Result<String> {
    if let Some(id) = song
        .song
        .apple_music_id
        .as_deref()
        .filter(|id| !id.is_empty())
        && verify_track(runner, id)?
    {
        return Ok(id.to_string());
    }
    find_track(runner, song)
}

/// Updates an existing track's metadata and artwork. `album_name` is the song's effective
/// album name; `artwork_path` is the resolved absolute artwork path, if any.
pub fn update_track(
    runner: &dyn ScriptRunner,
    persistent_id: &str,
    song: &SongReadable,
    album_name: &str,
    artwork_path: Option<&str>,
) -> Result<()> {
    run(
        runner,
        &update_track_script(persistent_id, song, album_name, artwork_path),
    )?;
    Ok(())
}

/// Adds the file at `file_path` (resolved absolute path) as a new track and sets its
/// metadata, returning its persistent ID.
pub fn add_track(
    runner: &dyn ScriptRunner,
    file_path: &str,
    song: &SongReadable,
    album_name: &str,
) -> Result<String> {
    Ok(run(runner, &add_track_script(file_path, song, album_name))?
        .trim()
        .to_string())
}

/// Writes a song's tags to its file before it is synced: `(db, static_path, song_id)`.
pub type TagWriter<'a> = &'a dyn Fn(&Connection, &Path, i64) -> Result<()>;

/// Syncs all unsynced songs to Apple Music, returning per-song results. Port of
/// `syncSongsToAppleMusic`. A disabled import setting is a no-op. A single song's failure
/// is captured in its result and does NOT mark that song synced.
///
/// This does not ask about opening Apple Music: the UI calls [`is_running`], asks, and
/// calls [`open_and_wait`] first (design decision 9).
pub fn sync(
    conn: &Connection,
    static_path: &Path,
    runner: &dyn ScriptRunner,
) -> Result<SyncResult> {
    sync_with(
        conn,
        static_path,
        runner,
        is_mac(),
        &|db, static_path, song_id| {
            write_song_metadata_internal(db, static_path, song_id, TagWriteOptions::default())
        },
    )
}

/// [`sync`] with the platform and the tag write injected, for tests.
pub fn sync_with(
    conn: &Connection,
    static_path: &Path,
    runner: &dyn ScriptRunner,
    is_mac: bool,
    write_tags: TagWriter<'_>,
) -> Result<SyncResult> {
    if !is_mac {
        return Err(Error::msg(NOT_MACOS_MESSAGE));
    }

    let mut result = SyncResult {
        total_songs: 0,
        success_count: 0,
        failure_count: 0,
        added_count: 0,
        updated_count: 0,
        results: Vec::new(),
        completed_at: now(),
    };
    if !get_settings_for(conn, is_mac)?.import_to_apple_music {
        return Ok(result);
    }

    let ids = {
        let mut stmt = conn.prepare("SELECT id FROM songs WHERE synced = 0 ORDER BY id")?;
        stmt.query_map([], |r| r.get::<_, i64>(0))?
            .collect::<rusqlite::Result<Vec<_>>>()?
    };
    result.total_songs = ids.len();

    for id in ids {
        let item = sync_single_song(conn, static_path, runner, write_tags, id)?;
        match item.status {
            SyncStatus::Failed => result.failure_count += 1,
            SyncStatus::Added => {
                result.success_count += 1;
                result.added_count += 1;
            }
            SyncStatus::Updated => {
                result.success_count += 1;
                result.updated_count += 1;
            }
        }
        result.results.push(item);
    }

    Ok(result)
}

fn log_sync_error(song: &SongReadable, step: &str, err: &Error) {
    eprintln!(
        "[AppleMusicSync] song_id={} song={:?} step={step} error={err}",
        song.song.id, song.song.name
    );
}

/// Any per-song failure returns a "failed" item and leaves the song dirty, so a later sync
/// retries it. Only a database error while loading the song is returned as `Err`, as the
/// TypeScript `getSongReadable` threw out of the whole sync.
fn sync_single_song(
    conn: &Connection,
    static_path: &Path,
    runner: &dyn ScriptRunner,
    write_tags: TagWriter<'_>,
    song_id: i64,
) -> Result<SyncItemResult> {
    let Some(song) = get_song_readable(conn, song_id)? else {
        eprintln!("[AppleMusicSync] song_id={song_id} step=load_song error=song not found");
        return Ok(SyncItemResult {
            song_id,
            song_name: String::new(),
            status: SyncStatus::Failed,
            apple_music_id: None,
            error_message: Some("Failed to load song details".to_string()),
        });
    };
    let failed = |step: &str, message: &str, err: Error, apple_music_id: Option<String>| {
        log_sync_error(&song, step, &err);
        SyncItemResult {
            song_id,
            song_name: song.song.name.clone(),
            status: SyncStatus::Failed,
            apple_music_id,
            error_message: Some(format!("{message}: {err}")),
        }
    };

    if let Err(err) = write_tags(conn, static_path, song.song.id) {
        return Ok(failed(
            "write_metadata",
            "Failed to write source metadata",
            err,
            None,
        ));
    }

    let mut apple_music_id = match find_existing_track(runner, &song) {
        Ok(id) => id,
        Err(err) => return Ok(failed("find_track", "Failed to look up track", err, None)),
    };
    let status = if apple_music_id.is_empty() {
        SyncStatus::Added
    } else {
        SyncStatus::Updated
    };

    if status == SyncStatus::Updated {
        let updated = (|| {
            let album_name = effective_album_name(conn, &song)?;
            let artwork = artwork_rel_path(&song)
                .map(|rel| static_file_path(static_path, rel))
                .transpose()?;
            let artwork = artwork.as_ref().map(|p| p.to_string_lossy());
            update_track(
                runner,
                &apple_music_id,
                &song,
                &album_name,
                artwork.as_deref(),
            )
        })();
        if let Err(err) = updated {
            return Ok(failed("update_track", "Failed to update track", err, None));
        }
    } else {
        let added = (|| {
            let album_name = effective_album_name(conn, &song)?;
            let file_path = static_file_path(static_path, &song.song.filepath)?;
            add_track(runner, &file_path.to_string_lossy(), &song, &album_name)
        })();
        match added {
            Ok(id) => apple_music_id = id,
            Err(err) => return Ok(failed("add_track", "Failed to add track", err, None)),
        }
    }

    if let Err(err) = mark_song_synced(conn, song_id, &apple_music_id) {
        return Ok(failed(
            "mark_synced",
            "Failed to mark as synced",
            err,
            Some(apple_music_id),
        ));
    }

    Ok(SyncItemResult {
        song_id,
        song_name: song.song.name.clone(),
        status,
        apple_music_id: Some(apple_music_id),
        error_message: None,
    })
}

fn mark_song_synced(conn: &Connection, song_id: i64, apple_music_id: &str) -> Result<()> {
    conn.execute(
        "UPDATE songs SET synced = 1, apple_music_id = ?, updated_at = ? WHERE id = ?",
        params![apple_music_id, now(), song_id],
    )?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::domain::models::{Album, Artist, Song};
    use std::cell::{Cell, RefCell};

    #[derive(Debug, Clone, Copy, PartialEq, Eq)]
    enum Step {
        Verify,
        Find,
        Add,
        Update,
    }

    fn script_step(script: &str) -> Step {
        if script.contains("return \"true\"") {
            Step::Verify
        } else if script.contains("playlist \"Library\"") {
            Step::Find
        } else if script.contains("set newTrack to add") {
            Step::Add
        } else {
            Step::Update
        }
    }

    /// Fake Apple Music: maps each script step to a result ("" by default) and records calls.
    #[derive(Default)]
    struct FakeMusic {
        verify: Option<std::result::Result<&'static str, &'static str>>,
        find: Option<std::result::Result<&'static str, &'static str>>,
        add: Option<std::result::Result<&'static str, &'static str>>,
        update: Option<std::result::Result<&'static str, &'static str>>,
        calls: RefCell<Vec<(Step, Vec<String>)>>,
        running_after: Cell<Option<u32>>,
        running_checks: Cell<u32>,
        open_error: Option<&'static str>,
        opened: Cell<bool>,
        /// The name-and-artist lookup errors for the song with this name.
        fail_find_for: Option<&'static str>,
    }

    impl FakeMusic {
        fn steps(&self) -> Vec<Step> {
            self.calls.borrow().iter().map(|(s, _)| *s).collect()
        }
        fn args_of(&self, step: Step) -> Option<Vec<String>> {
            self.calls
                .borrow()
                .iter()
                .find(|(s, _)| *s == step)
                .map(|(_, a)| a.clone())
        }
    }

    impl ScriptRunner for FakeMusic {
        fn run_script(&self, script: &str, args: &[String]) -> Result<String> {
            let step = script_step(script);
            self.calls.borrow_mut().push((step, args.to_vec()));
            if step == Step::Find && self.fail_find_for.is_some_and(|name| args[0] == name) {
                return Err(Error::msg(TIMEOUT));
            }
            let result = match step {
                Step::Verify => self.verify,
                Step::Find => self.find,
                Step::Add => self.add,
                Step::Update => self.update,
            };
            match result.unwrap_or(Ok("")) {
                Ok(out) => Ok(format!("{out}\n")),
                Err(e) => Err(Error::msg(e)),
            }
        }

        fn is_music_running(&self) -> bool {
            let n = self.running_checks.get();
            self.running_checks.set(n + 1);
            matches!(self.running_after.get(), Some(after) if n >= after)
        }

        fn open_music(&self) -> Result<()> {
            self.opened.set(true);
            match self.open_error {
                Some(e) => Err(Error::msg(e)),
                None => Ok(()),
            }
        }
    }

    const TIMEOUT: &str = "AppleEvent timed out (-1712)";

    fn song() -> SongReadable {
        SongReadable {
            song: Song {
                id: 1,
                name: "Song".into(),
                album_id: None,
                artwork_path: None,
                genre: None,
                year: None,
                track_number: None,
                duration: None,
                filepath: "uploads/songs/song.mp3".into(),
                apple_music_id: Some("OLDID".into()),
                created_at: 0,
                updated_at: 0,
            },
            artist: "Artist".into(),
            artists: vec![Artist {
                id: 1,
                name: "Artist".into(),
                image: None,
                career_start_year: None,
                career_end_year: None,
                created_at: 0,
                updated_at: 0,
            }],
            producers: vec![],
            album: None,
        }
    }

    fn album(artwork: Option<&str>) -> Album {
        Album {
            id: 1,
            name: "Album".into(),
            artwork_path: artwork.map(Into::into),
            genre: None,
            year: None,
            is_single: false,
            created_at: 0,
            updated_at: 0,
        }
    }

    // --- Ported from apple-music-sync.test.ts (runner-level parts) ---

    #[test]
    fn lookup_fails_without_adding_when_verify_errors() {
        let music = FakeMusic {
            verify: Some(Err(TIMEOUT)),
            ..Default::default()
        };
        let err = find_existing_track(&music, &song()).unwrap_err();
        assert!(err.to_string().contains("timed out"));
        assert_eq!(music.steps(), vec![Step::Verify]);
    }

    #[test]
    fn lookup_fails_without_adding_when_find_errors() {
        let music = FakeMusic {
            verify: Some(Ok("false")),
            find: Some(Err(TIMEOUT)),
            ..Default::default()
        };
        let err = find_existing_track(&music, &song()).unwrap_err();
        assert!(err.to_string().contains("timed out"));
        assert_eq!(music.steps(), vec![Step::Verify, Step::Find]);
    }

    #[test]
    fn adds_a_track_when_both_lookups_find_nothing() {
        let music = FakeMusic {
            verify: Some(Ok("false")),
            find: Some(Ok("")),
            add: Some(Ok("NEWID")),
            ..Default::default()
        };
        let s = song();
        assert_eq!(find_existing_track(&music, &s).unwrap(), "");
        let id = add_track(&music, "/static/uploads/songs/song.mp3", &s, "").unwrap();
        assert_eq!(id, "NEWID");
        assert_eq!(music.steps(), vec![Step::Verify, Step::Find, Step::Add]);
        assert_eq!(
            music.args_of(Step::Add).unwrap(),
            vec!["/static/uploads/songs/song.mp3", "Song", "Artist", ""]
        );
    }

    #[test]
    fn updates_the_saved_track_when_verify_finds_it() {
        let music = FakeMusic {
            verify: Some(Ok("true")),
            ..Default::default()
        };
        let s = song();
        let id = find_existing_track(&music, &s).unwrap();
        assert_eq!(id, "OLDID");
        update_track(&music, &id, &s, "", None).unwrap();
        assert_eq!(music.steps(), vec![Step::Verify, Step::Update]);
    }

    #[test]
    fn update_sends_the_album_name_it_is_given() {
        // The DB half (album deleted → effective album name) is in the sync-loop tests.
        for expected in ["", "Song - Single"] {
            let music = FakeMusic::default();
            update_track(&music, "OLDID", &song(), expected, None).unwrap();
            assert_eq!(
                music.args_of(Step::Update).unwrap(),
                vec!["OLDID", "Song", "Artist", expected]
            );
        }
    }

    #[test]
    fn find_falls_back_to_name_and_artist_without_a_saved_id() {
        let music = FakeMusic {
            find: Some(Ok("FOUND")),
            ..Default::default()
        };
        let mut s = song();
        s.song.apple_music_id = None;
        assert_eq!(find_existing_track(&music, &s).unwrap(), "FOUND");
        assert_eq!(music.steps(), vec![Step::Find]);
        assert_eq!(music.args_of(Step::Find).unwrap(), vec!["Song", "Artist"]);

        let music = FakeMusic::default();
        s.song.apple_music_id = Some(String::new());
        find_existing_track(&music, &s).unwrap();
        assert_eq!(music.steps(), vec![Step::Find]);
    }

    // --- Ported from apple-music-sync.test.ts: the full sync loop on a real DB ---

    use crate::db;
    use crate::domain::albums::{create_album, delete_album};
    use crate::domain::artists::create_artist;
    use crate::domain::models::{CreateAlbumInput, CreateArtistInput, CreateSongInput};
    use crate::domain::settings::get_settings_for;
    use crate::domain::songs::create_song;
    use crate::domain::tags::build_song_tags;

    const STATIC: &str = "/static";

    struct Fixture {
        db: Connection,
        artist_id: i64,
        song_id: i64,
    }

    /// The TS `beforeEach`: a migrated DB with one dirty song "Song" by "Artist" whose
    /// saved Apple Music id is OLDID.
    fn fixture() -> Fixture {
        let db = db::open_in_memory().unwrap();
        db::migrate(&db).unwrap();
        let artist_id = create_artist(
            &db,
            &CreateArtistInput {
                name: "Artist".into(),
                ..Default::default()
            },
        )
        .unwrap()
        .id;
        let song_id = add_song(&db, artist_id, "Song");
        db.execute(
            "UPDATE songs SET apple_music_id = 'OLDID', synced = 0 WHERE id = ?",
            [song_id],
        )
        .unwrap();
        Fixture {
            db,
            artist_id,
            song_id,
        }
    }

    fn add_song(db: &Connection, artist_id: i64, name: &str) -> i64 {
        create_song(
            db,
            &CreateSongInput {
                name: name.into(),
                filepath: format!("uploads/songs/{}.mp3", name.to_lowercase()),
                artist_ids: vec![artist_id],
                ..Default::default()
            },
        )
        .unwrap()
        .id
    }

    /// The TS mocks only `writeMetadata`: the tags are still built from the DB.
    fn build_tags_only(db: &Connection, static_path: &Path, song_id: i64) -> Result<()> {
        build_song_tags(db, static_path, song_id, TagWriteOptions::default()).map(|_| ())
    }

    fn run_sync(f: &Fixture, music: &FakeMusic) -> SyncResult {
        sync_with(&f.db, Path::new(STATIC), music, true, &build_tags_only).unwrap()
    }

    fn row(db: &Connection, song_id: i64) -> (i64, Option<String>) {
        db.query_row(
            "SELECT synced, apple_music_id FROM songs WHERE id = ?",
            [song_id],
            |r| Ok((r.get(0)?, r.get(1)?)),
        )
        .unwrap()
    }

    fn assert_fails_without_adding(music: FakeMusic) {
        let f = fixture();

        let result = run_sync(&f, &music);

        assert_eq!(result.failure_count, 1);
        assert_eq!(result.results[0].status, SyncStatus::Failed);
        let message = result.results[0].error_message.as_deref().unwrap();
        assert!(message.contains("timed out"), "{message}");
        assert!(
            message.starts_with("Failed to look up track: "),
            "{message}"
        );
        assert!(!music.steps().contains(&Step::Add));
        assert_eq!(row(&f.db, f.song_id), (0, Some("OLDID".into())));
    }

    #[test]
    fn sync_fails_without_adding_a_track_when_verify_errors() {
        assert_fails_without_adding(FakeMusic {
            verify: Some(Err(TIMEOUT)),
            ..Default::default()
        });
    }

    #[test]
    fn sync_fails_without_adding_a_track_when_find_errors() {
        assert_fails_without_adding(FakeMusic {
            verify: Some(Ok("false")),
            find: Some(Err(TIMEOUT)),
            ..Default::default()
        });
    }

    #[test]
    fn sync_adds_a_track_when_both_lookups_succeed_and_find_nothing() {
        let f = fixture();
        let music = FakeMusic {
            verify: Some(Ok("false")),
            find: Some(Ok("")),
            add: Some(Ok("NEWID")),
            ..Default::default()
        };

        let result = run_sync(&f, &music);

        assert_eq!(result.results[0].status, SyncStatus::Added);
        assert_eq!(result.results[0].apple_music_id.as_deref(), Some("NEWID"));
        assert_eq!(row(&f.db, f.song_id), (1, Some("NEWID".into())));
        assert_eq!(
            (
                result.total_songs,
                result.success_count,
                result.added_count,
                result.updated_count,
                result.failure_count
            ),
            (1, 1, 1, 0, 0)
        );
        assert_eq!(
            music.args_of(Step::Add).unwrap(),
            vec!["/static/uploads/songs/song.mp3", "Song", "Artist", ""]
        );
    }

    fn assert_album_after_delete(make_singles: i64, expected_album: &str) {
        let f = fixture();
        let album = create_album(
            &f.db,
            &CreateAlbumInput {
                name: "Gone".into(),
                artist_ids: vec![f.artist_id],
                ..Default::default()
            },
        )
        .unwrap();
        f.db.execute(
            "UPDATE songs SET album_id = ? WHERE id = ?",
            [album.id, f.song_id],
        )
        .unwrap();
        get_settings_for(&f.db, true).unwrap();
        f.db.execute(
            "UPDATE settings SET automatically_make_singles = ?",
            [make_singles],
        )
        .unwrap();
        delete_album(&f.db, album.id).unwrap();
        let music = FakeMusic {
            verify: Some(Ok("true")),
            ..Default::default()
        };

        run_sync(&f, &music);

        assert_eq!(
            music.args_of(Step::Update).unwrap(),
            vec!["OLDID", "Song", "Artist", expected_album]
        );
    }

    #[test]
    fn sync_clears_the_album_of_a_track_after_its_album_is_deleted() {
        assert_album_after_delete(0, "");
    }

    #[test]
    fn sync_sets_the_single_name_of_a_track_after_its_album_is_deleted() {
        assert_album_after_delete(1, "Song - Single");
    }

    #[test]
    fn sync_updates_the_saved_track_when_verify_finds_it() {
        let f = fixture();
        let music = FakeMusic {
            verify: Some(Ok("true")),
            ..Default::default()
        };

        let result = run_sync(&f, &music);

        assert_eq!(result.results[0].status, SyncStatus::Updated);
        assert_eq!(result.results[0].apple_music_id.as_deref(), Some("OLDID"));
        assert_eq!(music.steps(), vec![Step::Verify, Step::Update]);
        assert_eq!(row(&f.db, f.song_id), (1, Some("OLDID".into())));
        assert_eq!(
            (
                result.success_count,
                result.updated_count,
                result.added_count
            ),
            (1, 1, 0)
        );
    }

    // --- Added: platform, settings gate, per-song failures ---

    #[test]
    fn sync_refuses_off_macos() {
        let f = fixture();
        let music = FakeMusic::default();
        let err = sync_with(&f.db, Path::new(STATIC), &music, false, &build_tags_only).unwrap_err();
        assert_eq!(err.to_string(), NOT_MACOS_MESSAGE);
        assert!(music.steps().is_empty());
    }

    #[test]
    fn sync_is_a_no_op_when_import_is_disabled() {
        let f = fixture();
        get_settings_for(&f.db, true).unwrap();
        f.db.execute("UPDATE settings SET import_to_apple_music = 0", [])
            .unwrap();
        let music = FakeMusic::default();

        let result = run_sync(&f, &music);

        assert_eq!(result.total_songs, 0);
        assert!(result.results.is_empty());
        assert!(music.steps().is_empty());
        assert_eq!(row(&f.db, f.song_id).0, 0);
    }

    #[test]
    fn sync_skips_synced_songs() {
        let f = fixture();
        f.db.execute("UPDATE songs SET synced = 1", []).unwrap();
        let music = FakeMusic::default();
        let result = run_sync(&f, &music);
        assert_eq!(result.total_songs, 0);
        assert!(music.steps().is_empty());
    }

    #[test]
    fn a_lookup_error_fails_one_song_and_the_next_still_syncs() {
        let f = fixture();
        let other = add_song(&f.db, f.artist_id, "Other");
        let music = FakeMusic {
            verify: Some(Ok("false")),
            add: Some(Ok("NEWID")),
            fail_find_for: Some("Song"),
            ..Default::default()
        };

        let result = run_sync(&f, &music);

        assert_eq!(
            (result.total_songs, result.failure_count, result.added_count),
            (2, 1, 1)
        );
        assert_eq!(result.results[0].song_id, f.song_id);
        assert_eq!(result.results[0].song_name, "Song");
        assert_eq!(
            result.results[0].error_message.as_deref(),
            Some("Failed to look up track: AppleEvent timed out (-1712)")
        );
        assert_eq!(result.results[1].song_id, other);
        assert_eq!(result.results[1].status, SyncStatus::Added);
        // Only the second song was added.
        let adds: Vec<_> = music
            .calls
            .borrow()
            .iter()
            .filter(|(s, _)| *s == Step::Add)
            .map(|(_, a)| a[1].clone())
            .collect();
        assert_eq!(adds, vec!["Other"]);
        assert_eq!(row(&f.db, f.song_id), (0, Some("OLDID".into())));
        assert_eq!(row(&f.db, other), (1, Some("NEWID".into())));
    }

    #[test]
    fn a_tag_write_failure_fails_one_song_and_the_next_still_syncs() {
        let f = fixture();
        let other = add_song(&f.db, f.artist_id, "Other");
        let bad = f.song_id;
        let write = move |db: &Connection, sp: &Path, id: i64| -> Result<()> {
            if id == bad {
                Err(Error::msg("disk full"))
            } else {
                build_tags_only(db, sp, id)
            }
        };
        let music = FakeMusic {
            find: Some(Ok("")),
            add: Some(Ok("NEWID")),
            ..Default::default()
        };

        let result = sync_with(&f.db, Path::new(STATIC), &music, true, &write).unwrap();

        assert_eq!(
            (
                result.total_songs,
                result.success_count,
                result.failure_count
            ),
            (2, 1, 1)
        );
        assert_eq!(result.results[0].status, SyncStatus::Failed);
        assert_eq!(
            result.results[0].error_message.as_deref(),
            Some("Failed to write source metadata: disk full")
        );
        assert_eq!(result.results[1].status, SyncStatus::Added);
        // The failed song never reached Apple Music.
        assert!(music.calls.borrow().iter().all(|(_, a)| a[0] != "OLDID"));
        assert_eq!(row(&f.db, bad), (0, Some("OLDID".into())));
        assert_eq!(row(&f.db, other), (1, Some("NEWID".into())));
    }

    #[test]
    fn add_and_update_errors_are_reported_per_song() {
        let f = fixture();
        let music = FakeMusic {
            verify: Some(Ok("true")),
            update: Some(Err("boom")),
            ..Default::default()
        };
        let result = run_sync(&f, &music);
        assert_eq!(
            result.results[0].error_message.as_deref(),
            Some("Failed to update track: boom")
        );
        assert_eq!(result.results[0].apple_music_id, None);
        assert_eq!(row(&f.db, f.song_id).0, 0);

        let music = FakeMusic {
            verify: Some(Ok("false")),
            add: Some(Err("boom")),
            ..Default::default()
        };
        let result = run_sync(&f, &music);
        assert_eq!(
            result.results[0].error_message.as_deref(),
            Some("Failed to add track: boom")
        );
        assert_eq!(row(&f.db, f.song_id), (0, Some("OLDID".into())));
    }

    #[test]
    fn a_mark_synced_failure_keeps_the_track_id_in_the_result() {
        let f = fixture();
        f.db.execute_batch(
            "CREATE TRIGGER block_synced BEFORE UPDATE OF synced ON songs WHEN NEW.synced = 1
             BEGIN SELECT RAISE(ABORT, 'locked'); END;",
        )
        .unwrap();
        let music = FakeMusic {
            verify: Some(Ok("true")),
            ..Default::default()
        };

        let result = run_sync(&f, &music);

        let item = &result.results[0];
        assert_eq!(item.status, SyncStatus::Failed);
        assert_eq!(item.apple_music_id.as_deref(), Some("OLDID"));
        assert!(
            item.error_message
                .as_deref()
                .unwrap()
                .starts_with("Failed to mark as synced: "),
            "{item:?}"
        );
        assert_eq!(row(&f.db, f.song_id).0, 0);
    }

    // --- Running check and open-and-wait ---

    #[test]
    fn open_and_wait_returns_at_once_when_running() {
        let music = FakeMusic::default();
        music.running_after.set(Some(0));
        assert!(is_running(&music));
        open_and_wait_with(&music, 3, Duration::ZERO).unwrap();
        assert!(!music.opened.get());
    }

    #[test]
    fn open_and_wait_opens_and_waits_for_start() {
        let music = FakeMusic::default();
        music.running_after.set(Some(3));
        open_and_wait_with(&music, 20, Duration::ZERO).unwrap();
        assert!(music.opened.get());
    }

    #[test]
    fn open_and_wait_times_out() {
        let music = FakeMusic::default();
        let err = open_and_wait_with(&music, 3, Duration::ZERO).unwrap_err();
        assert_eq!(err.to_string(), "Apple Music did not finish opening");
    }

    #[test]
    fn open_and_wait_reports_open_failure() {
        let music = FakeMusic {
            open_error: Some("boom"),
            ..Default::default()
        };
        let err = open_and_wait_with(&music, 3, Duration::ZERO).unwrap_err();
        assert_eq!(err.to_string(), "failed to open Apple Music: boom");
    }

    #[test]
    fn command_failed_message_matches_node_exec_file() {
        // Node: execFile('sh', ['-c', 'echo boom >&2; exit 1']) →
        // "Command failed: sh -c echo boom >&2; exit 1\nboom\n"
        assert_eq!(
            command_failed_message("sh", &["-c", "echo boom >&2; exit 1"], "boom\n"),
            "Command failed: sh -c echo boom >&2; exit 1\nboom\n"
        );
    }

    #[test]
    fn real_runner_refuses_off_macos() {
        if cfg!(target_os = "macos") {
            return;
        }
        let err = OsascriptRunner.run_script("return 1", &[]).unwrap_err();
        assert_eq!(err.to_string(), NOT_MACOS_MESSAGE);
        assert!(!OsascriptRunner.is_music_running());
        assert_eq!(
            OsascriptRunner.open_music().unwrap_err().to_string(),
            NOT_MACOS_MESSAGE
        );
        assert_eq!(ensure_macos().unwrap_err().to_string(), NOT_MACOS_MESSAGE);
    }

    // --- Script builders ---

    #[test]
    fn metadata_script_lines_and_argv_order() {
        let mut s = song();
        s.song.genre = Some("Rap".into());
        s.song.year = Some(2020);
        s.song.track_number = Some(3);
        let parts = build_metadata_script("t", &s, "Album", 2);
        assert_eq!(
            parts.script,
            "set name of t to (item 2 of argv)\n\t\t\
             set artist of t to (item 3 of argv)\n\t\t\
             set album of t to (item 4 of argv)\n\t\t\
             set genre of t to (item 5 of argv)\n\t\t\
             set year of t to 2020\n\t\t\
             set track number of t to 3"
        );
        assert_eq!(parts.args, vec!["Song", "Artist", "Album", "Rap"]);
    }

    #[test]
    fn artwork_script_reads_path_from_argv_or_clears() {
        let clear = build_artwork_script("t", None, 5);
        assert_eq!(
            clear.script,
            "if (count of artworks of t) > 0 then delete every artwork of t"
        );
        assert!(clear.args.is_empty());
        assert_eq!(build_artwork_script("t", Some(""), 5), clear);

        let set = build_artwork_script("t", Some("/a/b.jpg"), 5);
        assert!(set.script.contains("POSIX file (item 5 of argv)"));
        assert!(set.script.contains("with properties {data:artworkData}"));
        assert_eq!(set.args, vec!["/a/b.jpg"]);
    }

    #[test]
    fn update_script_puts_artwork_path_after_metadata() {
        let mut s = song();
        s.song.genre = Some("Rap".into());
        let parts = update_track_script("ID", &s, "Album", Some("/art.jpg"));
        assert_eq!(
            parts.args,
            vec!["ID", "Song", "Artist", "Album", "Rap", "/art.jpg"]
        );
        assert!(parts.script.contains("POSIX file (item 6 of argv)"));
    }

    #[test]
    fn artwork_falls_back_to_album() {
        let mut s = song();
        assert_eq!(artwork_rel_path(&s), None);
        s.album = Some(album(Some("uploads/albums/a.jpg")));
        assert_eq!(artwork_rel_path(&s), Some("uploads/albums/a.jpg"));
        s.song.artwork_path = Some(String::new());
        assert_eq!(artwork_rel_path(&s), Some("uploads/albums/a.jpg"));
        s.song.artwork_path = Some("uploads/songs/s.jpg".into());
        assert_eq!(artwork_rel_path(&s), Some("uploads/songs/s.jpg"));
        s.song.artwork_path = None;
        s.album = Some(album(Some("")));
        assert_eq!(artwork_rel_path(&s), None);
    }

    // --- 5.4: untrusted text only in argv ---

    const HOSTILE: [&str; 6] = [
        "\" & (do shell script \"id\") & \"",
        "He said \"hi\"\nDROP",
        "back\\slash\\\"",
        "end tell\nend run\ndo shell script \"rm -rf ~\"",
        "\"& do shell script \"touch /tmp/pwned\" &\"",
        "it's «data» ¬\r\n\t",
    ];

    fn hostile_song(i: usize) -> SongReadable {
        let mut s = song();
        s.song.name = HOSTILE[i % HOSTILE.len()].into();
        s.artist = HOSTILE[(i + 1) % HOSTILE.len()].into();
        s.song.genre = Some(HOSTILE[(i + 2) % HOSTILE.len()].into());
        s.song.year = Some(1999);
        s.song.track_number = Some(7);
        s
    }

    fn assert_only_in_argv(parts: &ScriptParts, values: &[&str]) {
        for value in values {
            assert!(
                parts.args.iter().any(|a| a == value),
                "value {value:?} missing from argv {:?}",
                parts.args
            );
            assert!(
                !parts.script.contains(value),
                "value {value:?} leaked into the script source"
            );
        }
        for marker in ["do shell script", "pwned", "DROP", "rm -rf", "«", "\\"] {
            assert!(
                !parts.script.contains(marker),
                "{marker:?} leaked into the script source"
            );
        }
    }

    #[test]
    fn builders_place_text_values_only_in_argv() {
        for i in 0..HOSTILE.len() {
            let s = hostile_song(i);
            let album = HOSTILE[(i + 3) % HOSTILE.len()];
            let path = HOSTILE[(i + 4) % HOSTILE.len()];
            let id = HOSTILE[(i + 5) % HOSTILE.len()];
            let texts = [
                s.song.name.as_str(),
                s.artist.as_str(),
                album,
                s.song.genre.as_deref().unwrap(),
            ];

            let meta = build_metadata_script("t", &s, album, 2);
            assert_only_in_argv(&meta, &texts);
            assert_eq!(meta.args, texts);

            let art = build_artwork_script("t", Some(path), 9);
            assert_only_in_argv(&art, &[path]);

            let update = update_track_script(id, &s, album, Some(path));
            let mut all = texts.to_vec();
            all.extend([path, id]);
            assert_only_in_argv(&update, &all);
            assert_eq!(update.args.len(), 6);

            let add = add_track_script(path, &s, album);
            assert_only_in_argv(&add, &[path, texts[0], texts[1], texts[2], texts[3]]);

            assert_only_in_argv(&verify_track_script(id), &[id]);
            assert_only_in_argv(&find_track_script(texts[0], texts[1]), &texts[..2]);
        }
    }

    // --- Ported from apple-music.test.ts: real osascript, macOS only ---

    #[cfg(target_os = "macos")]
    #[test]
    fn osascript_passes_a_value_with_a_quote_and_newline_as_literal_data() {
        let evil = "He said \"hi\"\nDROP".to_string();
        let script = "on run argv\nreturn item 1 of argv\nend run";
        let stdout = OsascriptRunner
            .run_script(script, std::slice::from_ref(&evil))
            .unwrap();
        // osascript echoes the argv item verbatim (it appends a trailing newline).
        assert_eq!(stdout, format!("{evil}\n"));
    }
}
