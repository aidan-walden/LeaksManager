//! Domain data types. Port of `electron/domain/models.ts`.
//!
//! Differences from the TypeScript models:
//! - Artwork is held as bytes, not base64 (files enter by path; design decision 7).
//! - `FileUpload` is gone; imports take filesystem paths.
//! - `duration` is `f64` so fractional seconds survive a round trip.
//! - The artist mapping value `number | 'CREATE_NEW'` is [`ArtistMappingTarget`].

use std::collections::HashMap;

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ArtworkData {
    pub data: Vec<u8>,
    pub mime_type: String,
}

#[derive(Debug, Clone, PartialEq, Default)]
pub struct ExtractedMetadata {
    pub title: Option<String>,
    pub artist: Option<String>,
    pub album: Option<String>,
    pub year: Option<i64>,
    pub genre: Option<String>,
    pub track_number: Option<i64>,
    pub duration: Option<f64>,
    pub artwork: Option<ArtworkData>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Artist {
    pub id: i64,
    pub name: String,
    pub image: Option<String>,
    pub career_start_year: Option<i64>,
    pub career_end_year: Option<i64>,
    pub created_at: i64,
    pub updated_at: i64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Album {
    pub id: i64,
    pub name: String,
    pub artwork_path: Option<String>,
    pub genre: Option<String>,
    pub year: Option<i64>,
    pub is_single: bool,
    pub created_at: i64,
    pub updated_at: i64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AlbumWithArtists {
    pub album: Album,
    pub artists: Vec<Artist>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AlbumSummary {
    pub album: Album,
    pub artists: Vec<Artist>,
    pub song_count: i64,
}

#[derive(Debug, Clone, PartialEq)]
pub struct Song {
    pub id: i64,
    pub name: String,
    pub album_id: Option<i64>,
    pub artwork_path: Option<String>,
    pub genre: Option<String>,
    pub year: Option<i64>,
    pub track_number: Option<i64>,
    pub duration: Option<f64>,
    pub filepath: String,
    pub apple_music_id: Option<String>,
    pub created_at: i64,
    pub updated_at: i64,
}

/// `SongReadable`: a song with its ordered artists and producers and its album.
#[derive(Debug, Clone, PartialEq)]
pub struct SongReadable {
    pub song: Song,
    /// Artist names joined with ", " in link order.
    pub artist: String,
    pub artists: Vec<Artist>,
    pub producers: Vec<Producer>,
    pub album: Option<Album>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SongProcessingResult {
    pub song_id: i64,
    pub success: bool,
    pub error: Option<String>,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub struct BatchResult {
    pub songs_failed: usize,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SyncResult {
    pub total_songs: usize,
    pub success_count: usize,
    pub failure_count: usize,
    pub added_count: usize,
    pub updated_count: usize,
    pub results: Vec<SyncItemResult>,
    pub completed_at: i64,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum SyncStatus {
    Failed,
    Added,
    Updated,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SyncItemResult {
    pub song_id: i64,
    pub song_name: String,
    pub status: SyncStatus,
    pub apple_music_id: Option<String>,
    pub error_message: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Producer {
    pub id: i64,
    pub name: String,
    pub created_at: i64,
    pub updated_at: i64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ProducerAlias {
    pub id: i64,
    pub producer_id: i64,
    pub alias: String,
    pub created_at: i64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ProducerAliasWithArtists {
    pub alias: ProducerAlias,
    pub artist_ids: Vec<i64>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ProducerWithAliases {
    pub producer: Producer,
    pub aliases: Vec<ProducerAliasWithArtists>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Settings {
    pub id: i64,
    pub clear_track_number_on_upload: bool,
    pub import_to_apple_music: bool,
    pub automatically_make_singles: bool,
    pub updated_at: i64,
}

#[derive(Debug, Clone, PartialEq)]
pub struct InitialData {
    pub songs: Vec<SongReadable>,
    pub songs_count: i64,
    pub albums: Vec<AlbumSummary>,
    pub artists: Vec<Artist>,
    pub producers: Vec<ProducerWithAliases>,
    pub settings: Settings,
    pub is_mac: bool,
    pub songs_per_page: i64,
    pub has_unsynced_changes: bool,
}

// --- Input DTOs ---

#[derive(Debug, Clone, PartialEq, Eq, Default)]
pub struct CreateArtistInput {
    pub name: String,
    pub career_start_year: Option<i64>,
    pub career_end_year: Option<i64>,
}

#[derive(Debug, Clone, PartialEq, Eq, Default)]
pub struct CreateAlbumInput {
    pub name: String,
    pub artist_ids: Vec<i64>,
    pub year: Option<i64>,
    pub genre: Option<String>,
    pub is_single: Option<bool>,
}

#[derive(Debug, Clone, PartialEq, Eq, Default)]
pub struct UpdateAlbumInput {
    pub id: i64,
    pub name: Option<String>,
    pub year: Option<i64>,
    pub genre: Option<String>,
    pub artist_ids: Vec<i64>,
}

#[derive(Debug, Clone, PartialEq, Default)]
pub struct CreateSongInput {
    pub name: String,
    pub filepath: String,
    pub artist_ids: Vec<i64>,
    pub producer_ids: Vec<i64>,
    pub album_id: Option<i64>,
    pub artwork_path: Option<String>,
    pub genre: Option<String>,
    pub year: Option<i64>,
    pub track_number: Option<i64>,
    pub duration: Option<f64>,
}

#[derive(Debug, Clone, PartialEq, Eq, Default)]
pub struct UpdateSongInput {
    pub id: i64,
    pub name: Option<String>,
    pub album_id: Option<i64>,
    pub album_name: Option<String>,
    pub artist_ids: Vec<i64>,
    pub producer_ids: Vec<i64>,
    pub track_number: Option<i64>,
    pub is_single: Option<bool>,
}

#[derive(Debug, Clone, PartialEq, Eq, Default)]
pub struct AliasInput {
    pub name: String,
    pub artist_ids: Vec<i64>,
}

#[derive(Debug, Clone, PartialEq, Eq, Default)]
pub struct CreateProducerInput {
    pub name: String,
    pub aliases: Vec<AliasInput>,
}

#[derive(Debug, Clone, PartialEq, Eq, Default)]
pub struct UpdateProducerInput {
    pub id: i64,
    pub name: String,
    pub aliases: Vec<AliasInput>,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub struct UpdateSettingsInput {
    pub clear_track_number_on_upload: Option<bool>,
    pub import_to_apple_music: Option<bool>,
    pub automatically_make_singles: Option<bool>,
}

// --- Workflow / upload DTOs ---

#[derive(Debug, Clone, PartialEq, Default)]
pub struct SongImportDraft {
    pub original_filename: String,
    /// Relative stored path, e.g. `uploads/songs/123-abc-file.mp3`.
    pub filepath: String,
    pub metadata: ExtractedMetadata,
    pub parsed_artists: Vec<String>,
    pub has_unmapped_artists: bool,
    pub album_id: Option<i64>,
}

#[derive(Debug, Clone, PartialEq, Default)]
pub struct UploadAndExtractResult {
    pub files_data: Vec<SongImportDraft>,
    pub unmapped_artists: Vec<String>,
    pub files_with_artwork: usize,
}

/// A value in the artist mapping: an existing artist id, or `'CREATE_NEW'`.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ArtistMappingTarget {
    Existing(i64),
    CreateNew,
}

#[derive(Debug, Clone, PartialEq, Default)]
pub struct CreateSongsWithMetadataInput {
    pub files_data: Vec<SongImportDraft>,
    pub artist_mapping: HashMap<String, ArtistMappingTarget>,
    pub album_id: Option<i64>,
    pub use_embedded_artwork: bool,
}

/// Album-resolution options (`ResolveOrCreateAlbum`).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub struct AlbumResolutionOpts {
    pub is_single: Option<bool>,
    pub inherit_artwork_from_song_id: Option<i64>,
}
