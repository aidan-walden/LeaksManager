//! Song import flow. Port of
//! `svelte/src/lib/features/song-import/song-import-controller.svelte.ts`.
//!
//! The controller is a plain state machine with no GPUI types and no I/O. It
//! never calls core itself: every side effect is handed back as an
//! [`ImportCommand`] inside [`ImportStep::Run`]. The UI layer runs the command
//! (on the background executor), then feeds the outcome back through
//! [`ImportFlow::command_finished`] and handles the next step.
//!
//! Driving it:
//!
//! 1. `flow.start(paths, album_id)` returns `Run(UploadAndExtract { .. })`.
//! 2. For `Run(cmd)`: execute `cmd`, then call `flow.command_finished(output)`
//!    with the matching [`CommandOutput`] variant, and handle the step it
//!    returns.
//! 3. For `AwaitArtworkChoice` / `AwaitArtistMapping`: show the dialog the
//!    flags say (`show_artwork_choice_dialog`, `show_artist_mapping_dialog`),
//!    then call `choose_artwork`, `map_artists` or `cancel_artist_mapping`.
//! 4. `Finished(Ok(n))`: `n` songs were created; reload the library (the
//!    controller's `onComplete`). `Finished(Err(e))`: show the error; do not
//!    reload.
//! 5. `Ignored`: the event did not apply (nothing staged, or a command is
//!    still in flight). Nothing to do.

use std::collections::HashMap;
use std::path::PathBuf;

use leaks_core::domain::models::{
    ArtistMappingTarget, CreateSongsWithMetadataInput, SongImportDraft, UploadAndExtractResult,
};

/// A side effect the UI layer must perform for the flow.
#[derive(Debug, Clone, PartialEq)]
pub enum ImportCommand {
    /// Phase 1: copy files into uploads, extract metadata, find unmapped
    /// artists. Answer with [`CommandOutput::Uploaded`].
    UploadAndExtract {
        files: Vec<PathBuf>,
        album_id: Option<i64>,
    },
    /// Phase 2: create songs. Answer with [`CommandOutput::Created`] carrying
    /// the number of songs created.
    CreateSongs(CreateSongsWithMetadataInput),
    /// Delete stored copies (relative upload paths). Answer with
    /// [`CommandOutput::CleanedUp`].
    CleanupFiles(Vec<String>),
}

/// The outcome of an [`ImportCommand`].
#[derive(Debug)]
pub enum CommandOutput<E> {
    Uploaded(Result<UploadAndExtractResult, E>),
    Created(Result<usize, E>),
    CleanedUp(Result<(), E>),
}

/// What the flow needs next.
#[derive(Debug, PartialEq)]
pub enum ImportStep<E> {
    /// Run this command and report back via [`ImportFlow::command_finished`].
    Run(ImportCommand),
    /// The artwork choice dialog is open; wait for [`ImportFlow::choose_artwork`].
    AwaitArtworkChoice,
    /// The artist mapping dialog is open; wait for [`ImportFlow::map_artists`]
    /// or [`ImportFlow::cancel_artist_mapping`].
    AwaitArtistMapping,
    /// The import is over. `Ok(n)` means `n` songs were created and the
    /// library should reload; `Err` should be shown to the user.
    Finished(Result<usize, E>),
    /// The event did not apply. The controller returned 0 here without
    /// calling `onComplete`.
    Ignored,
}

#[derive(Debug, Clone, PartialEq)]
struct StagedImport {
    files_data: Vec<SongImportDraft>,
    album_id: Option<i64>,
    use_embedded_artwork: bool,
}

/// The command currently in flight, and what to do when it finishes.
#[derive(Debug)]
enum Pending<E> {
    Idle,
    Uploading {
        album_id: Option<i64>,
    },
    Creating,
    /// Cleanup of files with unmapped artists after cancel; failure is fatal.
    CancelCleanup {
        files_to_keep: Vec<SongImportDraft>,
    },
    /// Best-effort cleanup after a failed create; finishes with `error`.
    FailureCleanup {
        error: E,
    },
}

#[derive(Debug)]
pub struct ImportFlow<E> {
    show_artist_mapping_dialog: bool,
    show_artwork_choice_dialog: bool,
    unmapped_artists: Vec<String>,
    files_with_artwork_count: usize,
    staged: Option<StagedImport>,
    pending: Pending<E>,
}

impl<E> Default for ImportFlow<E> {
    fn default() -> Self {
        Self::new()
    }
}

impl<E> ImportFlow<E> {
    pub fn new() -> Self {
        Self {
            show_artist_mapping_dialog: false,
            show_artwork_choice_dialog: false,
            unmapped_artists: Vec::new(),
            files_with_artwork_count: 0,
            staged: None,
            pending: Pending::Idle,
        }
    }

    pub fn show_artist_mapping_dialog(&self) -> bool {
        self.show_artist_mapping_dialog
    }

    pub fn show_artwork_choice_dialog(&self) -> bool {
        self.show_artwork_choice_dialog
    }

    /// Artist names the mapping dialog asks about.
    pub fn unmapped_artists(&self) -> &[String] {
        &self.unmapped_artists
    }

    /// Number of files with embedded artwork, for the artwork choice dialog.
    pub fn files_with_artwork_count(&self) -> usize {
        self.files_with_artwork_count
    }

    /// True while a command is in flight.
    pub fn is_busy(&self) -> bool {
        !matches!(self.pending, Pending::Idle)
    }

    /// `handleUpload`: begin an import of `files`, optionally into `album_id`.
    pub fn start(&mut self, files: Vec<PathBuf>, album_id: Option<i64>) -> ImportStep<E> {
        if self.is_busy() {
            return ImportStep::Ignored;
        }
        self.pending = Pending::Uploading { album_id };
        ImportStep::Run(ImportCommand::UploadAndExtract { files, album_id })
    }

    /// `handleArtworkChoice`.
    pub fn choose_artwork(&mut self, use_embedded_artwork: bool) -> ImportStep<E> {
        if self.is_busy() {
            return ImportStep::Ignored;
        }
        let Some(staged) = self.staged.as_mut() else {
            return ImportStep::Ignored;
        };
        staged.use_embedded_artwork = use_embedded_artwork;

        if !self.unmapped_artists.is_empty() {
            self.show_artist_mapping_dialog = true;
            return ImportStep::AwaitArtistMapping;
        }

        self.create_songs(HashMap::new())
    }

    /// `handleArtistMapping`: create songs with the user's mapping.
    pub fn map_artists(
        &mut self,
        artist_mapping: HashMap<String, ArtistMappingTarget>,
    ) -> ImportStep<E> {
        if self.is_busy() {
            return ImportStep::Ignored;
        }
        self.create_songs(artist_mapping)
    }

    /// `handleArtistMappingCancel`: discard files with unmapped artists and
    /// import the rest.
    pub fn cancel_artist_mapping(&mut self) -> ImportStep<E> {
        if self.is_busy() {
            return ImportStep::Ignored;
        }
        let Some(staged) = self.staged.as_ref() else {
            return ImportStep::Ignored;
        };

        let (files_to_delete, files_to_keep): (Vec<_>, Vec<_>) = staged
            .files_data
            .iter()
            .cloned()
            .partition(|file| file.has_unmapped_artists);

        if !files_to_delete.is_empty() {
            self.pending = Pending::CancelCleanup { files_to_keep };
            return ImportStep::Run(ImportCommand::CleanupFiles(
                files_to_delete
                    .into_iter()
                    .map(|file| file.filepath)
                    .collect(),
            ));
        }

        self.continue_after_cancel_cleanup(files_to_keep)
    }

    /// Feed back the outcome of the command from the last `Run` step.
    pub fn command_finished(&mut self, output: CommandOutput<E>) -> ImportStep<E> {
        let pending = std::mem::replace(&mut self.pending, Pending::Idle);
        match (pending, output) {
            (Pending::Uploading { album_id }, CommandOutput::Uploaded(result)) => match result {
                Ok(result) => self.stage_upload(result, album_id),
                Err(error) => ImportStep::Finished(Err(error)),
            },
            (Pending::Creating, CommandOutput::Created(result)) => match result {
                Ok(created) => {
                    self.reset();
                    ImportStep::Finished(Ok(created))
                }
                Err(error) => {
                    // A hard failure of the create call means no songs were created but the
                    // files were already saved to disk in phase 1. Clean them up so they don't
                    // orphan.
                    match self.staged.as_ref() {
                        Some(staged) => {
                            let filepaths = staged
                                .files_data
                                .iter()
                                .map(|f| f.filepath.clone())
                                .collect();
                            self.pending = Pending::FailureCleanup { error };
                            ImportStep::Run(ImportCommand::CleanupFiles(filepaths))
                        }
                        None => ImportStep::Finished(Err(error)),
                    }
                }
            },
            (Pending::CancelCleanup { files_to_keep }, CommandOutput::CleanedUp(result)) => {
                match result {
                    Ok(()) => self.continue_after_cancel_cleanup(files_to_keep),
                    Err(error) => ImportStep::Finished(Err(error)),
                }
            }
            // Best-effort: surface the original error whatever the cleanup did.
            (Pending::FailureCleanup { error }, CommandOutput::CleanedUp(_)) => {
                ImportStep::Finished(Err(error))
            }
            (pending, _) => {
                // Not the outcome we were waiting for; keep waiting.
                self.pending = pending;
                ImportStep::Ignored
            }
        }
    }

    fn stage_upload(
        &mut self,
        result: UploadAndExtractResult,
        album_id: Option<i64>,
    ) -> ImportStep<E> {
        let has_artwork = result.files_with_artwork > 0;
        let can_inherit_artwork = album_id.is_some()
            || result
                .files_data
                .iter()
                .any(|file| file.metadata.artwork.is_some() && file.album_id.is_some());

        self.staged = Some(StagedImport {
            files_data: result.files_data,
            album_id,
            use_embedded_artwork: has_artwork && !can_inherit_artwork,
        });
        self.unmapped_artists = result.unmapped_artists;

        if has_artwork && can_inherit_artwork {
            self.files_with_artwork_count = result.files_with_artwork;
            self.show_artwork_choice_dialog = true;
            return ImportStep::AwaitArtworkChoice;
        }

        if !self.unmapped_artists.is_empty() {
            self.show_artist_mapping_dialog = true;
            return ImportStep::AwaitArtistMapping;
        }

        self.create_songs(HashMap::new())
    }

    fn continue_after_cancel_cleanup(
        &mut self,
        files_to_keep: Vec<SongImportDraft>,
    ) -> ImportStep<E> {
        if !files_to_keep.is_empty() {
            if let Some(staged) = self.staged.as_mut() {
                staged.files_data = files_to_keep;
            }
            return self.create_songs(HashMap::new());
        }

        self.reset();
        ImportStep::Finished(Ok(0))
    }

    fn create_songs(
        &mut self,
        artist_mapping: HashMap<String, ArtistMappingTarget>,
    ) -> ImportStep<E> {
        let Some(staged) = self.staged.as_ref() else {
            return ImportStep::Ignored;
        };
        self.pending = Pending::Creating;
        ImportStep::Run(ImportCommand::CreateSongs(CreateSongsWithMetadataInput {
            files_data: staged.files_data.clone(),
            artist_mapping,
            album_id: staged.album_id,
            use_embedded_artwork: staged.use_embedded_artwork,
        }))
    }

    fn reset(&mut self) {
        self.staged = None;
        self.unmapped_artists = Vec::new();
        self.files_with_artwork_count = 0;
        self.show_artist_mapping_dialog = false;
        self.show_artwork_choice_dialog = false;
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use leaks_core::domain::models::{ArtworkData, ExtractedMetadata};

    /// Stub of the controller's `ipcActions` + `onComplete`, recording calls.
    #[derive(Default)]
    struct FakeBackend {
        upload_result: Option<Result<UploadAndExtractResult, String>>,
        create_error: Option<String>,
        upload_calls: Vec<(Vec<PathBuf>, Option<i64>)>,
        create_calls: Vec<CreateSongsWithMetadataInput>,
        cleanup_calls: Vec<Vec<String>>,
        on_complete_calls: usize,
    }

    impl FakeBackend {
        fn with_upload(result: UploadAndExtractResult) -> Self {
            Self {
                upload_result: Some(Ok(result)),
                ..Self::default()
            }
        }

        fn execute(&mut self, command: ImportCommand) -> CommandOutput<String> {
            match command {
                ImportCommand::UploadAndExtract { files, album_id } => {
                    self.upload_calls.push((files, album_id));
                    CommandOutput::Uploaded(self.upload_result.clone().expect("upload stubbed"))
                }
                ImportCommand::CreateSongs(input) => {
                    self.create_calls.push(input);
                    // `createSongsWithMetadata.mockResolvedValue([{ id: 1 }])`
                    CommandOutput::Created(match &self.create_error {
                        Some(error) => Err(error.clone()),
                        None => Ok(1),
                    })
                }
                ImportCommand::CleanupFiles(paths) => {
                    self.cleanup_calls.push(paths);
                    CommandOutput::CleanedUp(Ok(()))
                }
            }
        }

        /// Run commands until the flow waits on the user or finishes, calling
        /// `onComplete` on success like the controller does.
        fn drive(
            &mut self,
            flow: &mut ImportFlow<String>,
            mut step: ImportStep<String>,
        ) -> ImportStep<String> {
            while let ImportStep::Run(command) = step {
                let output = self.execute(command);
                step = flow.command_finished(output);
            }
            if let ImportStep::Finished(Ok(_)) = step {
                self.on_complete_calls += 1;
            }
            step
        }
    }

    fn draft(filename: &str, has_unmapped_artists: bool) -> SongImportDraft {
        SongImportDraft {
            original_filename: filename.to_string(),
            filepath: format!("uploads/songs/{filename}"),
            metadata: ExtractedMetadata::default(),
            has_unmapped_artists,
            ..SongImportDraft::default()
        }
    }

    fn track_file() -> Vec<PathBuf> {
        vec![PathBuf::from("track.mp3")]
    }

    #[test]
    fn creates_songs_immediately_when_no_follow_up_dialogs_are_needed() {
        let mut backend = FakeBackend::with_upload(UploadAndExtractResult {
            files_data: vec![draft("track.mp3", false)],
            unmapped_artists: vec![],
            files_with_artwork: 0,
        });
        let mut flow = ImportFlow::new();

        let step = flow.start(track_file(), None);
        let step = backend.drive(&mut flow, step);

        assert_eq!(backend.create_calls.len(), 1);
        let input = &backend.create_calls[0];
        assert_eq!(input.files_data.len(), 1);
        assert_eq!(input.files_data[0].filepath, "uploads/songs/track.mp3");
        assert!(input.artist_mapping.is_empty());
        assert_eq!(input.album_id, None);
        assert!(!input.use_embedded_artwork);
        assert!(!flow.show_artwork_choice_dialog());
        assert!(!flow.show_artist_mapping_dialog());
        assert_eq!(step, ImportStep::Finished(Ok(1)));
        assert!(backend.on_complete_calls > 0);
    }

    #[test]
    fn cleans_up_saved_files_when_song_creation_fails_outright() {
        let mut backend = FakeBackend::with_upload(UploadAndExtractResult {
            files_data: vec![draft("track.mp3", false)],
            unmapped_artists: vec![],
            files_with_artwork: 0,
        });
        backend.create_error = Some("boom".to_string());
        let mut flow = ImportFlow::new();

        let step = flow.start(track_file(), None);
        let step = backend.drive(&mut flow, step);

        assert_eq!(step, ImportStep::Finished(Err("boom".to_string())));
        assert_eq!(
            backend.cleanup_calls,
            vec![vec!["uploads/songs/track.mp3".to_string()]]
        );
        assert_eq!(backend.on_complete_calls, 0);
    }

    #[test]
    fn stages_artwork_choice_before_creating_songs_when_artwork_can_be_inherited() {
        let mut file = draft("track.mp3", false);
        file.album_id = Some(4);
        file.metadata.artwork = Some(ArtworkData {
            data: b"x".to_vec(),
            mime_type: "image/jpeg".to_string(),
        });
        let mut backend = FakeBackend::with_upload(UploadAndExtractResult {
            files_data: vec![file],
            unmapped_artists: vec![],
            files_with_artwork: 1,
        });
        let mut flow = ImportFlow::new();

        let step = flow.start(track_file(), None);
        let step = backend.drive(&mut flow, step);
        assert_eq!(step, ImportStep::AwaitArtworkChoice);
        assert!(flow.show_artwork_choice_dialog());

        assert!(backend.create_calls.is_empty());

        let step = flow.choose_artwork(true);
        assert_eq!(backend.drive(&mut flow, step), ImportStep::Finished(Ok(1)));

        assert_eq!(backend.create_calls.len(), 1);
        assert!(backend.create_calls[0].use_embedded_artwork);
    }

    #[test]
    fn cleans_up_cancelled_unmapped_files_and_imports_the_rest() {
        let mut backend = FakeBackend::with_upload(UploadAndExtractResult {
            files_data: vec![draft("keep.mp3", false), draft("drop.mp3", true)],
            unmapped_artists: vec!["Guest Artist".to_string()],
            files_with_artwork: 0,
        });
        let mut flow = ImportFlow::new();

        let step = flow.start(track_file(), None);
        let step = backend.drive(&mut flow, step);
        assert_eq!(step, ImportStep::AwaitArtistMapping);
        assert!(flow.show_artist_mapping_dialog());

        let step = flow.cancel_artist_mapping();
        assert_eq!(backend.drive(&mut flow, step), ImportStep::Finished(Ok(1)));

        assert_eq!(
            backend.cleanup_calls,
            vec![vec!["uploads/songs/drop.mp3".to_string()]]
        );
        assert_eq!(backend.create_calls.len(), 1);
        let files = &backend.create_calls[0].files_data;
        assert_eq!(files.len(), 1);
        assert_eq!(files[0].filepath, "uploads/songs/keep.mp3");
    }

    #[test]
    fn resets_staged_state_when_every_unmapped_file_is_cancelled() {
        let mut backend = FakeBackend::with_upload(UploadAndExtractResult {
            files_data: vec![draft("drop.mp3", true)],
            unmapped_artists: vec!["Guest Artist".to_string()],
            files_with_artwork: 0,
        });
        let mut flow = ImportFlow::new();

        let step = flow.start(track_file(), None);
        let step = backend.drive(&mut flow, step);
        assert_eq!(step, ImportStep::AwaitArtistMapping);
        assert!(flow.show_artist_mapping_dialog());

        let step = flow.cancel_artist_mapping();
        assert_eq!(backend.drive(&mut flow, step), ImportStep::Finished(Ok(0)));

        assert_eq!(
            backend.cleanup_calls,
            vec![vec!["uploads/songs/drop.mp3".to_string()]]
        );
        assert!(backend.create_calls.is_empty());
        assert!(!flow.show_artist_mapping_dialog());
        assert!(backend.on_complete_calls > 0);
    }
}
