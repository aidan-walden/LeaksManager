//! The two-phase song import. Port of `electron/domain/workflows.ts`, with files
//! entering by path (design.md decision 7) instead of as base64 uploads.
//!
//! Abandoned uploads (a cancelled artist mapping) are removed with
//! [`crate::files::cleanup_files`], the port of the `CleanupFiles` IPC handler.

use std::collections::HashSet;
use std::path::{Path, PathBuf};

use rusqlite::Connection;

use crate::domain::albums::{find_album_by_name, get_album_with_artists};
use crate::domain::artists::{create_artist, find_artist_by_name, parse_artists};
use crate::domain::models::{
    AlbumWithArtists, ArtistMappingTarget, CreateArtistInput, CreateSongInput,
    CreateSongsWithMetadataInput, ExtractedMetadata, Song, SongImportDraft, UploadAndExtractResult,
};
use crate::domain::producers::match_producers_from_filename;
use crate::domain::settings::get_settings;
use crate::domain::songs::create_song;
use crate::domain::tags::write_song_metadata;
use crate::error::Result;
use crate::files::{cleanup_files, copy_into_uploads, save_bytes};
use crate::metadata::read_metadata;
use crate::paths::static_file_path;

/// JS truthiness of an optional string: `None` and `""` are both absent.
fn non_empty(value: Option<&str>) -> Option<&str> {
    value.filter(|v| !v.is_empty())
}

// Picks artwork for an uploaded song: embedded when requested + present (falling
// back to none if it can't be saved), otherwise the album's artwork.
fn resolve_upload_artwork(
    static_path: &Path,
    use_embedded: bool,
    metadata: &ExtractedMetadata,
    album: Option<&AlbumWithArtists>,
) -> Option<String> {
    if use_embedded && let Some(artwork) = &metadata.artwork {
        let ext = if artwork.mime_type == "image/png" {
            "png"
        } else {
            "jpg"
        };
        return save_bytes(
            static_path,
            "artwork",
            &format!("artwork.{ext}"),
            &artwork.data,
        )
        .ok();
    }
    if let Some(album) = album
        && let Some(artwork_path) = non_empty(album.album.artwork_path.as_deref())
    {
        return Some(artwork_path.to_owned());
    }
    None
}

// First step of the metadata-extraction workflow: save + extract + parse, flag
// which artists are unmapped, and map files to existing albums by name.
pub fn upload_and_extract_metadata(
    db: &Connection,
    static_path: &Path,
    paths: &[PathBuf],
    album_id: Option<i64>,
) -> Result<UploadAndExtractResult> {
    let mut files_data = Vec::with_capacity(paths.len());
    let mut unmapped_artists: Vec<String> = Vec::new();
    let mut seen_unmapped: HashSet<String> = HashSet::new();
    let mut files_with_artwork = 0;
    // Every copy made so far. If any file fails, the call fails and none of these
    // become songs, so they are removed ("Failed imports leave no orphans").
    let mut copied: Vec<String> = Vec::new();

    let mut extract = || -> Result<()> {
        for path in paths {
            let rel_path = copy_into_uploads(static_path, "songs", path)?;
            copied.push(rel_path.clone());
            let original_filename = path
                .file_name()
                .map(|name| name.to_string_lossy().into_owned())
                .unwrap_or_default();

            let metadata = static_file_path(static_path, &rel_path)
                .and_then(read_metadata)
                .unwrap_or_default();

            let parsed_artists = parse_artists(metadata.artist.as_deref());
            let mut unmapped = Vec::new();
            for name in &parsed_artists {
                if find_artist_by_name(db, name)?.is_none() {
                    unmapped.push(name.clone());
                }
            }
            for name in &unmapped {
                if seen_unmapped.insert(name.clone()) {
                    unmapped_artists.push(name.clone());
                }
            }

            if metadata.artwork.is_some() {
                files_with_artwork += 1;
            }

            let album = match (album_id, non_empty(metadata.album.as_deref())) {
                (None, Some(album_name)) => find_album_by_name(db, album_name)?,
                _ => None,
            };

            files_data.push(SongImportDraft {
                original_filename,
                filepath: rel_path,
                metadata,
                parsed_artists,
                has_unmapped_artists: !unmapped.is_empty(),
                album_id: album.map(|a| a.id),
            });
        }
        Ok(())
    };
    if let Err(err) = extract() {
        cleanup_files(static_path, &copied);
        return Err(err);
    }

    Ok(UploadAndExtractResult {
        files_data,
        unmapped_artists,
        files_with_artwork,
    })
}

/// The mapping's keys in the order the TS walked `Object.entries`: the frontend
/// builds the mapping from `unmappedArtists`, i.e. first appearance across the
/// files' parsed artists. `artist_mapping` is a `HashMap`, so that order is
/// rebuilt here; keys not found in any file come last, sorted.
fn mapping_order(input: &CreateSongsWithMetadataInput) -> Vec<&str> {
    let mut seen = HashSet::new();
    let mut order: Vec<&str> = input
        .files_data
        .iter()
        .flat_map(|fd| &fd.parsed_artists)
        .map(String::as_str)
        .filter(|name| input.artist_mapping.contains_key(*name) && seen.insert(*name))
        .collect();
    let mut rest: Vec<&str> = input
        .artist_mapping
        .keys()
        .map(String::as_str)
        .filter(|name| !seen.contains(name))
        .collect();
    rest.sort_unstable();
    order.extend(rest);
    order
}

// Second step: resolve the artist mapping (CREATE_NEW → new artist), inherit album
// artists/artwork, and create songs.
pub fn create_songs_with_metadata(
    db: &Connection,
    static_path: &Path,
    input: &CreateSongsWithMetadataInput,
) -> Result<Vec<Song>> {
    let settings = get_settings(db)?;

    let mut mapped_artist_ids = std::collections::HashMap::new();
    for artist_name in mapping_order(input) {
        let id = match &input.artist_mapping[artist_name] {
            ArtistMappingTarget::CreateNew => {
                create_artist(
                    db,
                    &CreateArtistInput {
                        name: artist_name.to_owned(),
                        ..Default::default()
                    },
                )?
                .id
            }
            ArtistMappingTarget::Existing(id) => *id,
        };
        mapped_artist_ids.insert(artist_name, id);
    }

    let mut created = Vec::new();
    for fd in &input.files_data {
        let album_id = input.album_id.or(fd.album_id);
        let album = match album_id {
            Some(id) => get_album_with_artists(db, id)?,
            None => None,
        };

        let mut parsed_artist_ids = Vec::new();
        for name in &fd.parsed_artists {
            let id = match mapped_artist_ids.get(name.as_str()) {
                Some(&id) => Some(id),
                None => find_artist_by_name(db, name)?.map(|a| a.id),
            };
            parsed_artist_ids.extend(id);
        }
        // A file with no known artists inherits its album's artists.
        let artist_ids = match &album {
            Some(album) if parsed_artist_ids.is_empty() => {
                album.artists.iter().map(|a| a.id).collect()
            }
            _ => parsed_artist_ids,
        };

        let metadata = &fd.metadata;
        let artwork_path = resolve_upload_artwork(
            static_path,
            input.use_embedded_artwork,
            metadata,
            album.as_ref(),
        );
        // Embedded artwork is saved per song; the album's artwork is shared and kept.
        let saved_artwork = artwork_path
            .as_deref()
            .filter(|_| input.use_embedded_artwork && metadata.artwork.is_some())
            .map(str::to_owned);
        let song_input = CreateSongInput {
            name: non_empty(metadata.title.as_deref())
                .unwrap_or(&fd.original_filename)
                .to_owned(),
            filepath: fd.filepath.clone(),
            producer_ids: match_producers_from_filename(db, &fd.original_filename, &artist_ids)?,
            artist_ids,
            album_id,
            artwork_path: artwork_path.clone(),
            genre: non_empty(metadata.genre.as_deref()).map(str::to_owned),
            year: metadata.year.filter(|&y| y > 0),
            track_number: if settings.clear_track_number_on_upload {
                None
            } else {
                metadata.track_number.filter(|&n| n > 0)
            },
            duration: metadata.duration.filter(|&d| d > 0.0),
        };

        // Each createSong commits on its own. Skip a failed file and remove its saved
        // upload, so the rest of the batch still imports and nothing is left orphaned.
        let song = match create_song(db, &song_input) {
            Ok(song) => song,
            Err(err) => {
                eprintln!("createSong failed for {}: {err}", fd.original_filename);
                let mut orphans = vec![fd.filepath.as_str()];
                orphans.extend(saved_artwork.as_deref());
                cleanup_files(static_path, &orphans);
                continue;
            }
        };
        let song_id = song.id;
        created.push(song);

        // The song stays created if its tags can't be written, such as for an unsupported format.
        let _ = write_song_metadata(db, static_path, song_id);
    }
    Ok(created)
}
