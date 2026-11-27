//! The `Library` facade: the Rust replacement for the IPC boundary in
//! `electron/ipc-handlers.ts`. It owns the database connection (behind a
//! mutex) and the data directory, and offers one method per former IPC
//! handler. The UI shares it through an `Arc<Library>` and calls it from
//! background threads.
//!
//! Locking rules:
//! - Every method that touches the database takes the connection lock for its
//!   own duration only. Batch tag writes (`delete_album`, `write_album_metadata`,
//!   `write_producer_metadata`) hand the mutex itself to the core, whose workers
//!   lock only to read a song and write files outside the lock.
//! - `sync_to_apple_music` holds the lock for the whole sync (the core's
//!   `apple_music::sync` takes a `&Connection`), so other calls wait for it.
//!   Call this type from a background thread only.
//! - Methods that need no database (`apple_music_is_running`,
//!   `apple_music_open_and_wait`, `upload_file_path`, `cleanup_files`) never
//!   take the lock.

use std::path::{Path, PathBuf};
use std::sync::{Mutex, MutexGuard};

use rusqlite::Connection;

use crate::apple_music::{self, OsascriptRunner, ScriptRunner};
use crate::domain::models::{
    Album, Artist, BatchResult, CreateAlbumInput, CreateArtistInput, CreateProducerInput,
    CreateSongsWithMetadataInput, InitialData, Producer, Settings, Song, SongReadable, SyncResult,
    UpdateAlbumInput, UpdateProducerInput, UpdateSettingsInput, UpdateSongInput,
    UploadAndExtractResult,
};
use crate::domain::{albums, artists, initial_data, producers, settings, songs, tags};
use crate::error::Result;
use crate::{db, files, import, paths};

/// The process runner used for Apple Music. Boxed so tests can stub it.
pub type BoxedScriptRunner = Box<dyn ScriptRunner + Send + Sync>;

pub struct Library {
    conn: Mutex<Connection>,
    data_dir: PathBuf,
    runner: BoxedScriptRunner,
}

impl std::fmt::Debug for Library {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("Library")
            .field("data_dir", &self.data_dir)
            .finish_non_exhaustive()
    }
}

impl Library {
    /// Creates the data directory and its `uploads/songs` and `uploads/artwork`
    /// folders, opens (or creates) `local.db` inside it and applies pending
    /// migrations. Fails on a dirty migration state with the core's message
    /// ("database is in a dirty migration state at version N").
    pub fn open(data_dir: impl Into<PathBuf>) -> Result<Self> {
        let data_dir = data_dir.into();
        paths::ensure_data_dirs(&data_dir)?;
        let conn = db::open(&paths::db_path(&data_dir))?;
        db::migrate(&conn)?;
        Ok(Self::from_connection(conn, data_dir))
    }

    /// Wraps an already opened and migrated connection. `data_dir` is where
    /// stored relative paths (`uploads/...`) resolve.
    pub fn from_connection(conn: Connection, data_dir: impl Into<PathBuf>) -> Self {
        Self {
            conn: Mutex::new(conn),
            data_dir: data_dir.into(),
            runner: Box::new(OsascriptRunner),
        }
    }

    /// Replaces the Apple Music process runner (tests).
    pub fn with_runner(mut self, runner: BoxedScriptRunner) -> Self {
        self.runner = runner;
        self
    }

    /// The data directory (holds `local.db` and `uploads/`).
    pub fn data_dir(&self) -> &Path {
        &self.data_dir
    }

    /// Locks the connection, recovering it if another thread panicked while
    /// holding the lock: the connection itself is still usable.
    fn conn(&self) -> MutexGuard<'_, Connection> {
        self.conn.lock().unwrap_or_else(|p| p.into_inner())
    }

    /// Runs `f` with the locked connection. Escape hatch for reads the facade
    /// does not cover; prefer adding a method.
    pub fn with_connection<T>(&self, f: impl FnOnce(&Connection) -> T) -> T {
        f(&self.conn())
    }

    // --- App -------------------------------------------------------------

    /// `GetInitialData`: the snapshot every view renders from.
    pub fn initial_data(&self) -> Result<InitialData> {
        initial_data::get_initial_data(&self.conn())
    }

    // --- Artists ---------------------------------------------------------

    /// `CreateArtist`.
    pub fn create_artist(&self, input: &CreateArtistInput) -> Result<Artist> {
        artists::create_artist(&self.conn(), input)
    }

    // --- Albums ----------------------------------------------------------

    /// `CreateAlbum`.
    pub fn create_album(&self, input: &CreateAlbumInput) -> Result<Album> {
        albums::create_album(&self.conn(), input)
    }

    /// `UpdateAlbum`. Does not rewrite tags; call
    /// [`Library::write_album_metadata`] afterwards.
    pub fn update_album(&self, input: &UpdateAlbumInput) -> Result<()> {
        albums::update_album(&self.conn(), input)
    }

    /// `DeleteAlbum`: deletes the album (its songs are detached, not deleted)
    /// and rewrites the former songs' files without the album's tags. The
    /// album stays deleted whatever the writes do; failures are counted.
    pub fn delete_album(&self, album_id: i64) -> Result<BatchResult> {
        tags::delete_album_and_clear_tags(&self.conn, &self.data_dir, album_id)
    }

    /// `UploadAlbumArt`, taking a filesystem path instead of base64: copies the
    /// image into `uploads/artwork` and points the album at it. Returns the
    /// stored relative path.
    pub fn set_album_artwork(&self, album_id: i64, source: &Path) -> Result<String> {
        albums::set_album_artwork(&self.conn(), &self.data_dir, album_id, source)
    }

    // --- Producers -------------------------------------------------------

    /// `CreateProducerWithAliases`. Fails on a duplicate alias.
    pub fn create_producer(&self, input: &CreateProducerInput) -> Result<Producer> {
        producers::create_producer_with_aliases(&self.conn(), input)
    }

    /// `UpdateProducerWithAliases`. Does not rewrite tags; call
    /// [`Library::write_producer_metadata`] after a rename.
    pub fn update_producer(&self, input: &UpdateProducerInput) -> Result<Producer> {
        producers::update_producer_with_aliases(&self.conn(), input)
    }

    /// `DeleteProducer`.
    pub fn delete_producer(&self, producer_id: i64) -> Result<()> {
        producers::delete_producer(&self.conn(), producer_id)
    }

    /// `WriteProducerMetadata`: rewrites the tags of every song by the producer.
    pub fn write_producer_metadata(&self, producer_id: i64) -> Result<BatchResult> {
        producers::write_producer_metadata(&self.conn, &self.data_dir, producer_id)
    }

    // --- Songs -----------------------------------------------------------

    /// `UpdateSong`. Returns the updated song, `None` if it does not exist.
    /// Does not rewrite tags; call [`Library::write_song_metadata`] afterwards.
    pub fn update_song(&self, input: &UpdateSongInput) -> Result<Option<SongReadable>> {
        songs::update_song(&self.conn(), input)
    }

    /// `DeleteSong`: deletes the song and, best-effort, its audio file.
    pub fn delete_song(&self, song_id: i64) -> Result<()> {
        songs::delete_song(&self.conn(), &self.data_dir, song_id)
    }

    /// `GetSongsReadable`: one page of songs, newest first.
    pub fn songs_page(&self, limit: i64, offset: i64) -> Result<Vec<SongReadable>> {
        songs::get_songs_readable(&self.conn(), limit, offset)
    }

    /// `GetSongsCount`.
    pub fn songs_count(&self) -> Result<i64> {
        songs::get_songs_count(&self.conn())
    }

    // --- Metadata --------------------------------------------------------

    /// `WriteSongMetadata`: writes the song's database state into its file.
    pub fn write_song_metadata(&self, song_id: i64) -> Result<()> {
        tags::write_song_metadata(&self.conn(), &self.data_dir, song_id)
    }

    /// `WriteAlbumMetadata`: rewrites the tags of every song in the album.
    pub fn write_album_metadata(&self, album_id: i64) -> Result<BatchResult> {
        tags::write_album_metadata(&self.conn, &self.data_dir, album_id)
    }

    // --- Settings --------------------------------------------------------

    /// `UpdateSettings`: changes only the options the input names.
    pub fn update_settings(&self, input: &UpdateSettingsInput) -> Result<Settings> {
        settings::update_settings(&self.conn(), input)
    }

    // --- Files -----------------------------------------------------------

    /// `CleanupFiles`: best-effort delete of stored files; returns the count
    /// deleted. Paths outside `uploads/` are skipped.
    pub fn cleanup_files<S: AsRef<str>>(&self, rel_paths: &[S]) -> usize {
        files::cleanup_files(&self.data_dir, rel_paths)
    }

    /// Resolves a stored relative path (`uploads/...`) to a filesystem path
    /// through the uploads guard. Use it for images and for
    /// `ShowInFileExplorer` (pass the result to GPUI's `reveal_path`). Refuses
    /// empty, absolute and traversing paths and anything outside `uploads/`.
    pub fn upload_file_path(&self, rel_path: &str) -> Result<PathBuf> {
        paths::uploads_file_path(&self.data_dir, rel_path)
    }

    // --- Workflows -------------------------------------------------------

    /// `UploadAndExtractMetadata`, taking filesystem paths: copies each file
    /// into `uploads/songs`, reads its tags and reports unmapped artists.
    pub fn upload_and_extract_metadata(
        &self,
        paths: &[PathBuf],
        album_id: Option<i64>,
    ) -> Result<UploadAndExtractResult> {
        import::upload_and_extract_metadata(&self.conn(), &self.data_dir, paths, album_id)
    }

    /// `CreateSongsWithMetadata`.
    pub fn create_songs_with_metadata(
        &self,
        input: &CreateSongsWithMetadataInput,
    ) -> Result<Vec<Song>> {
        import::create_songs_with_metadata(&self.conn(), &self.data_dir, input)
    }

    // --- Apple Music -----------------------------------------------------

    /// Whether Apple Music is running (always false away from macOS).
    pub fn apple_music_is_running(&self) -> bool {
        apple_music::is_running(self.runner.as_ref())
    }

    /// Opens Apple Music and waits up to five seconds for it. The UI asks the
    /// user first (decision 9).
    pub fn apple_music_open_and_wait(&self) -> Result<()> {
        apple_music::open_and_wait(self.runner.as_ref())
    }

    /// `SyncSongsToAppleMusic` (without the "open Apple Music?" question, which
    /// the UI asks between [`Library::apple_music_is_running`] and
    /// [`Library::apple_music_open_and_wait`]). Fails away from macOS. Holds the
    /// connection lock for the whole sync.
    pub fn sync_to_apple_music(&self) -> Result<SyncResult> {
        apple_music::sync(&self.conn(), &self.data_dir, self.runner.as_ref())
    }
}
