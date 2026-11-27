//! Metadata write-back: the database's view of a song written into its audio
//! file. Port of `buildSongTags`, `writeSongMetadata`, `writeSongsMetadata`,
//! `writeAlbumMetadata` and `deleteAlbumAndClearTags` from
//! `electron/domain/songs.ts` (itself a port of `backend/metadata.go`).

use std::fs;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::{Mutex, MutexGuard};
use std::thread;

use rusqlite::Connection;

use super::albums::get_artists_for_album;
use super::models::{ArtworkData, BatchResult};
use super::songs::{album_song_ids, effective_album_name, get_song_readable};
use crate::error::{Error, Result};
use crate::metadata::{MetadataTags, write_metadata};
use crate::paths::static_file_path;

/// Each write holds the cover art in memory and rewrites a whole audio file, so a
/// large album or producer must not start them all at once.
pub const METADATA_WRITE_CONCURRENCY: usize = 4;

/// `TagWriteOptions` in the TS.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub struct TagWriteOptions {
    /// Clear the tags that came from a former album (album, genre, track
    /// number, track total, cover) instead of leaving the file's values alone.
    pub clear_album_tags: bool,
}

/// Assembles the tags to write from the database: genre and album artist fall
/// back song→album, artwork falls back song→album, and the singles track-number
/// rule is driven by the settings. Returns the tags plus the resolved full path
/// of the audio file to write. A value the song doesn't have normally leaves the
/// file's tag alone, because the tag may be the only copy of it;
/// `clear_album_tags` clears the tags that came from a former album instead.
pub fn build_song_tags(
    db: &Connection,
    static_path: &Path,
    song_id: i64,
    options: TagWriteOptions,
) -> Result<(MetadataTags, PathBuf)> {
    prepare_song_tags(db, static_path, song_id, options)?.load_cover()
}

/// The database half of [`build_song_tags`]: everything but the cover bytes,
/// which [`PreparedTags::load_cover`] reads, so batch writers can read them
/// outside the connection lock.
struct PreparedTags {
    tags: MetadataTags,
    full_path: PathBuf,
    /// Resolved artwork path and its MIME type.
    cover: Option<(PathBuf, &'static str)>,
}

impl PreparedTags {
    fn load_cover(self) -> Result<(MetadataTags, PathBuf)> {
        let mut tags = self.tags;
        if let Some((art_full, mime_type)) = self.cover {
            tags.cover = Some(ArtworkData {
                data: fs::read(art_full)?,
                mime_type: mime_type.to_string(),
            });
        }
        Ok((tags, self.full_path))
    }
}

fn prepare_song_tags(
    db: &Connection,
    static_path: &Path,
    song_id: i64,
    options: TagWriteOptions,
) -> Result<PreparedTags> {
    let Some(song) = get_song_readable(db, song_id)? else {
        return Err(Error::msg("song not found"));
    };

    let album = song.album.as_ref();
    let full_path = static_file_path(static_path, &song.song.filepath)?;
    let genre = non_empty(song.song.genre.as_deref())
        .or_else(|| album.and_then(|a| non_empty(a.genre.as_deref())));
    let album_artists = match album {
        Some(a) => get_artists_for_album(db, a.id)?,
        None => Vec::new(),
    };
    let joined_album_artists = album_artists
        .iter()
        .map(|a| a.name.as_str())
        .collect::<Vec<_>>()
        .join(", ");
    let album_artist = if joined_album_artists.is_empty() {
        song.artist.clone()
    } else {
        joined_album_artists
    };

    let album_name = effective_album_name(db, &song)?;
    let mut track_number = song.song.track_number.unwrap_or(0);
    let mut track_total = 0;

    if let Some(album) = album.filter(|a| !a.name.is_empty()) {
        track_total = db.query_row(
            "SELECT COUNT(*) AS c FROM songs WHERE album_id = ?",
            [album.id],
            |r| r.get::<_, i64>("c"),
        )?;
    } else if !album_name.is_empty() {
        track_number = 1;
        track_total = 1;
    } else {
        track_number = 0;
    }

    let mut tags = MetadataTags {
        clear_album_tags: options.clear_album_tags,
        ..Default::default()
    };
    if !song.song.name.is_empty() {
        tags.title = Some(song.song.name.clone());
    }
    if !song.artist.is_empty() {
        tags.artist = Some(song.artist.clone());
    }
    if !album_artist.is_empty() {
        tags.album_artist = Some(album_artist);
    }
    if !album_name.is_empty() {
        tags.album = Some(album_name);
    }
    if let Some(genre) = genre {
        tags.genre = Some(genre.to_string());
    }
    if let Some(year) = song.song.year.filter(|y| *y > 0) {
        tags.year = Some(year);
    }
    if track_number > 0 {
        tags.track_number = u32::try_from(track_number).ok();
        if track_total > 0 {
            tags.track_total = u32::try_from(track_total).ok();
        }
    }

    let artwork = non_empty(song.song.artwork_path.as_deref())
        .or_else(|| album.and_then(|a| non_empty(a.artwork_path.as_deref())));
    let cover = match artwork {
        Some(artwork) => {
            let art_full = static_file_path(static_path, artwork)?;
            let mime_type = if artwork.to_lowercase().ends_with(".png") {
                "image/png"
            } else {
                "image/jpeg"
            };
            Some((art_full, mime_type))
        }
        None => None,
    };

    // The writer puts the names in the one format-native field (ID3 TCOM, MP4
    // ©wrt or Vorbis PRODUCER) that matches the file.
    let producers = song
        .producers
        .iter()
        .map(|p| p.name.as_str())
        .collect::<Vec<_>>()
        .join(", ");
    if !producers.is_empty() {
        tags.producers = Some(producers);
    }

    Ok(PreparedTags {
        tags,
        full_path,
        cover,
    })
}

/// JS truthiness of an optional string: `None` and `""` are both absent.
fn non_empty(value: Option<&str>) -> Option<&str> {
    value.filter(|v| !v.is_empty())
}

/// `writeSongMetadataInternal`: builds the tags and writes them, failing on any
/// error without logging.
pub fn write_song_metadata_internal(
    db: &Connection,
    static_path: &Path,
    song_id: i64,
    options: TagWriteOptions,
) -> Result<()> {
    let (tags, full_path) = build_song_tags(db, static_path, song_id, options)?;
    write_metadata(full_path, &tags)
}

/// Writes the assembled tags back into the song's file. A failure is logged and
/// returned, never panicked on.
pub fn write_song_metadata(db: &Connection, static_path: &Path, song_id: i64) -> Result<()> {
    write_song_metadata_internal(db, static_path, song_id, TagWriteOptions::default())
        .inspect_err(|err| log_write_failure(song_id, err))
}

fn log_write_failure(song_id: i64, err: &Error) {
    eprintln!("metadata write failed for song {song_id}: {err}");
}

/// Locks the connection, recovering it if another thread panicked while
/// holding the lock: the connection itself is still usable.
fn lock(db: &Mutex<Connection>) -> MutexGuard<'_, Connection> {
    db.lock().unwrap_or_else(|poisoned| poisoned.into_inner())
}

/// Writes tags to each song and counts the failures. At most
/// [`METADATA_WRITE_CONCURRENCY`] songs are written at once; each worker holds
/// the lock only while it reads its song, and writes the file outside it.
pub fn write_songs_metadata(
    db: &Mutex<Connection>,
    static_path: &Path,
    song_ids: &[i64],
    options: TagWriteOptions,
) -> BatchResult {
    let cursor = AtomicUsize::new(0);
    let failed = AtomicUsize::new(0);
    let workers = METADATA_WRITE_CONCURRENCY.min(song_ids.len());

    thread::scope(|scope| {
        for _ in 0..workers {
            scope.spawn(|| {
                loop {
                    let index = cursor.fetch_add(1, Ordering::Relaxed);
                    let Some(&song_id) = song_ids.get(index) else {
                        break;
                    };
                    let prepared = {
                        let conn = lock(db);
                        prepare_song_tags(&conn, static_path, song_id, options)
                    };
                    let result = prepared
                        .and_then(PreparedTags::load_cover)
                        .and_then(|(tags, path)| write_metadata(path, &tags));
                    if let Err(err) = result {
                        log_write_failure(song_id, &err);
                        failed.fetch_add(1, Ordering::Relaxed);
                    }
                }
            });
        }
    });

    BatchResult {
        songs_failed: failed.into_inner(),
    }
}

/// Writes tags to every song in an album.
pub fn write_album_metadata(
    db: &Mutex<Connection>,
    static_path: &Path,
    album_id: i64,
) -> Result<BatchResult> {
    let song_ids = album_song_ids(&lock(db), album_id)?;
    Ok(write_songs_metadata(
        db,
        static_path,
        &song_ids,
        TagWriteOptions::default(),
    ))
}

/// Deletes an album, then rewrites its former songs' files so they stop
/// carrying its tags. The album stays deleted whatever the writes do.
pub fn delete_album_and_clear_tags(
    db: &Mutex<Connection>,
    static_path: &Path,
    album_id: i64,
) -> Result<BatchResult> {
    let song_ids = super::songs::delete_album_and_clear_tags(&lock(db), album_id)?;
    Ok(write_songs_metadata(
        db,
        static_path,
        &song_ids,
        TagWriteOptions {
            clear_album_tags: true,
        },
    ))
}
