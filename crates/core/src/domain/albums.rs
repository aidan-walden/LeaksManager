//! Albums. Port of `electron/domain/albums.ts`.
//!
//! `upload_album_art` (base64) is replaced by [`set_album_artwork`], which copies
//! an image file into `uploads/artwork` by path.

use std::path::Path;

use rusqlite::{Connection, OptionalExtension, params};

use super::links::{OrderedLinkTable, link_ordered, replace_ordered_links};
use super::models::{
    Album, AlbumResolutionOpts, AlbumSummary, AlbumWithArtists, Artist, CreateAlbumInput,
    UpdateAlbumInput,
};
use super::rows::{ALBUM_COLS, ARTIST_COLS, now, qualify, row_to_album, row_to_artist};
use crate::error::{Error, Result};
use crate::files::copy_into_uploads;

/// The album columns `insert_album_with_artists` writes.
struct NewAlbum {
    name: String,
    artwork_path: Option<String>,
    genre: Option<String>,
    year: Option<i64>,
    is_single: bool,
}

fn insert_album_with_artists(
    tx: &Connection,
    fields: NewAlbum,
    artist_ids: &[i64],
    ts: i64,
) -> Result<Album> {
    if artist_ids.is_empty() {
        return Err(Error::msg("album must have at least one artist"));
    }
    tx.execute(
        "INSERT INTO albums (name, artwork_path, genre, year, is_single, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
        params![
            fields.name,
            fields.artwork_path,
            fields.genre,
            fields.year,
            fields.is_single as i64,
            ts,
            ts
        ],
    )?;
    let album_id = tx.last_insert_rowid();
    link_ordered(tx, OrderedLinkTable::AlbumArtists, album_id, artist_ids, ts)?;
    Ok(Album {
        id: album_id,
        name: fields.name,
        artwork_path: fields.artwork_path,
        genre: fields.genre,
        year: fields.year,
        is_single: fields.is_single,
        created_at: ts,
        updated_at: ts,
    })
}

pub fn create_album(db: &Connection, input: &CreateAlbumInput) -> Result<Album> {
    let ts = now();
    let tx = db.unchecked_transaction()?;
    let album = insert_album_with_artists(
        &tx,
        NewAlbum {
            name: input.name.clone(),
            artwork_path: None,
            genre: input.genre.clone(),
            year: input.year,
            is_single: input.is_single.unwrap_or(false),
        },
        &input.artist_ids,
        ts,
    )?;
    tx.commit()?;
    Ok(album)
}

/// A `None` name keeps the current one; `None` genre or year clears it. Empty
/// `artist_ids` keeps the current artists.
pub fn update_album(db: &Connection, input: &UpdateAlbumInput) -> Result<()> {
    let ts = now();
    let tx = db.unchecked_transaction()?;
    tx.execute(
        "UPDATE albums SET name = COALESCE(?, name), genre = ?, year = ?, updated_at = ? WHERE id = ?",
        params![input.name, input.genre, input.year, ts, input.id],
    )?;

    if !input.artist_ids.is_empty() {
        replace_ordered_links(
            &tx,
            OrderedLinkTable::AlbumArtists,
            input.id,
            &input.artist_ids,
            ts,
        )?;
    }
    tx.commit()?;
    Ok(())
}

/// Foreign keys handle the rest: songs get `album_id = NULL`, and artist links
/// are deleted.
pub fn delete_album(db: &Connection, album_id: i64) -> Result<()> {
    db.execute("DELETE FROM albums WHERE id = ?", [album_id])?;
    Ok(())
}

/// Every album, newest first, with its ordered artists and song count.
pub fn get_album_summaries(db: &Connection) -> Result<Vec<AlbumSummary>> {
    let mut stmt = db.prepare(&format!(
        "SELECT {ALBUM_COLS}, (SELECT COUNT(*) FROM songs WHERE album_id = albums.id) AS song_count
			 FROM albums ORDER BY created_at DESC"
    ))?;
    let rows = stmt
        .query_map([], |r| {
            Ok((row_to_album(r)?, r.get::<_, i64>("song_count")?))
        })?
        .collect::<rusqlite::Result<Vec<_>>>()?;
    rows.into_iter()
        .map(|(album, song_count)| {
            Ok(AlbumSummary {
                artists: get_artists_for_album(db, album.id)?,
                album,
                song_count,
            })
        })
        .collect()
}

pub fn get_album_by_id(db: &Connection, album_id: i64) -> Result<Option<Album>> {
    Ok(db
        .query_row(
            &format!("SELECT {ALBUM_COLS} FROM albums WHERE id = ?"),
            [album_id],
            row_to_album,
        )
        .optional()?)
}

pub fn get_album_with_artists(db: &Connection, album_id: i64) -> Result<Option<AlbumWithArtists>> {
    match get_album_by_id(db, album_id)? {
        Some(album) => Ok(Some(AlbumWithArtists {
            album,
            artists: get_artists_for_album(db, album_id)?,
        })),
        None => Ok(None),
    }
}

/// The album's artists in credit order.
pub fn get_artists_for_album(db: &Connection, album_id: i64) -> Result<Vec<Artist>> {
    let mut stmt = db.prepare(&format!(
        "SELECT {}
			 FROM artists ar
			 JOIN album_artists aa ON ar.id = aa.artist_id
			 WHERE aa.album_id = ?
			 ORDER BY aa.\"order\"",
        qualify(ARTIST_COLS, "ar")
    ))?;
    let artists = stmt
        .query_map([album_id], row_to_artist)?
        .collect::<rusqlite::Result<Vec<_>>>()?;
    Ok(artists)
}

/// Case-insensitive name lookup. With several matches, returns the first row
/// SQLite yields, as the TS `.get()` did.
pub fn find_album_by_name(db: &Connection, name: &str) -> Result<Option<Album>> {
    Ok(db
        .query_row(
            &format!("SELECT {ALBUM_COLS} FROM albums WHERE LOWER(name) = LOWER(?)"),
            [name],
            row_to_album,
        )
        .optional()?)
}

/// True if the album's ordered artist list equals `artist_ids` exactly.
fn artist_set_matches(db: &Connection, album_id: i64, artist_ids: &[i64]) -> Result<bool> {
    let mut stmt =
        db.prepare("SELECT artist_id FROM album_artists WHERE album_id = ? ORDER BY \"order\"")?;
    let existing = stmt
        .query_map([album_id], |r| r.get::<_, i64>(0))?
        .collect::<rusqlite::Result<Vec<_>>>()?;
    Ok(existing == artist_ids)
}

/// Finds an album by case-insensitive name with the exact ordered artist set,
/// or creates one. An empty trimmed name returns `None`.
///
/// A matched album is promoted to a single when `opts.is_single` is set. A new
/// album takes the artwork of `opts.inherit_artwork_from_song_id`, if any.
pub fn resolve_or_create_album(
    db: &Connection,
    name: &str,
    artist_ids: &[i64],
    opts: AlbumResolutionOpts,
) -> Result<Option<Album>> {
    let trimmed = name.trim();
    if trimmed.is_empty() {
        return Ok(None);
    }
    let ts = now();
    let is_single = opts.is_single.unwrap_or(false);

    let tx = db.unchecked_transaction()?;
    let candidates = {
        let mut stmt = tx.prepare(&format!(
            "SELECT {ALBUM_COLS} FROM albums WHERE LOWER(name) = LOWER(?)"
        ))?;
        stmt.query_map([trimmed], row_to_album)?
            .collect::<rusqlite::Result<Vec<_>>>()?
    };

    for mut alb in candidates {
        if artist_set_matches(&tx, alb.id, artist_ids)? {
            if is_single && !alb.is_single {
                tx.execute(
                    "UPDATE albums SET is_single = 1, updated_at = ? WHERE id = ?",
                    params![ts, alb.id],
                )?;
                alb.is_single = true;
                alb.updated_at = ts;
            }
            tx.commit()?;
            return Ok(Some(alb));
        }
    }

    let mut artwork_path: Option<String> = None;
    if let Some(song_id) = opts.inherit_artwork_from_song_id {
        artwork_path = tx
            .query_row(
                "SELECT artwork_path FROM songs WHERE id = ?",
                [song_id],
                |r| r.get::<_, Option<String>>(0),
            )
            .optional()?
            .flatten();
    }

    let album = insert_album_with_artists(
        &tx,
        NewAlbum {
            name: trimmed.to_string(),
            artwork_path,
            genre: None,
            year: None,
            is_single,
        },
        artist_ids,
        ts,
    )?;
    tx.commit()?;
    Ok(Some(album))
}

/// Copies the image at `source` into `uploads/artwork` and points the album at
/// it. Replaces `uploadAlbumArt`, which took base64 data. Returns the stored
/// relpath.
pub fn set_album_artwork(
    db: &Connection,
    static_path: &Path,
    album_id: i64,
    source: &Path,
) -> Result<String> {
    let rel_path = copy_into_uploads(static_path, "artwork", source)?;
    db.execute(
        "UPDATE albums SET artwork_path = ? WHERE id = ?",
        params![rel_path, album_id],
    )?;
    Ok(rel_path)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::db;
    use crate::domain::artists::create_artist;
    use crate::domain::models::{CreateArtistInput, CreateSongInput};
    use crate::domain::songs::create_song;

    fn setup() -> Connection {
        let conn = db::open_in_memory().unwrap();
        db::migrate(&conn).unwrap();
        conn
    }

    fn artist(db: &Connection, name: &str) -> i64 {
        create_artist(
            db,
            &CreateArtistInput {
                name: name.into(),
                ..Default::default()
            },
        )
        .unwrap()
        .id
    }

    fn album(db: &Connection, name: &str, artist_ids: &[i64]) -> Album {
        create_album(
            db,
            &CreateAlbumInput {
                name: name.into(),
                artist_ids: artist_ids.to_vec(),
                ..Default::default()
            },
        )
        .unwrap()
    }

    fn seed_song(db: &Connection, artist_id: i64, album_id: Option<i64>) -> i64 {
        create_song(
            db,
            &CreateSongInput {
                name: "Track".into(),
                filepath: format!("uploads/songs/{}.mp3", album_id.unwrap_or(0)),
                artist_ids: vec![artist_id],
                album_id,
                ..Default::default()
            },
        )
        .unwrap()
        .id
    }

    fn count(db: &Connection, sql: &str) -> i64 {
        db.query_row(sql, [], |r| r.get(0)).unwrap()
    }

    // --- albums.test.ts ---

    #[test]
    fn deleting_an_album_unlinks_and_dirties_its_songs_and_removes_its_artist_links() {
        let db = setup();
        let artist_id = artist(&db, "Band");
        let album = album(&db, "Album", &[artist_id]);
        let song_id = seed_song(&db, artist_id, Some(album.id));
        db.execute_batch("UPDATE songs SET synced = 1").unwrap();

        delete_album(&db, album.id).unwrap();

        let song: (Option<i64>, i64) = db
            .query_row(
                "SELECT album_id, synced FROM songs WHERE id = ?",
                [song_id],
                |r| Ok((r.get(0)?, r.get(1)?)),
            )
            .unwrap();
        assert_eq!(song, (None, 0));
        assert_eq!(count(&db, "SELECT COUNT(*) AS c FROM album_artists"), 0);
        assert_eq!(count(&db, "SELECT COUNT(*) AS c FROM albums"), 0);
    }

    // The TS reads `getInitialData(db).albums`, which is `getAlbumSummaries(db)`.
    #[test]
    fn initial_data_includes_every_album() {
        let db = setup();
        let artist_id = artist(&db, "Band");
        for i in 0..26 {
            album(&db, &format!("Album {i}"), &[artist_id]);
        }

        let albums = get_album_summaries(&db).unwrap();

        assert_eq!(albums.len(), 26);
        assert!(albums.iter().all(|a| a.artists.len() == 1));
    }

    #[test]
    fn counts_each_albums_songs() {
        let db = setup();
        let artist_id = artist(&db, "Band");
        let with_song = album(&db, "With song", &[artist_id]);
        album(&db, "Empty", &[artist_id]);
        seed_song(&db, artist_id, Some(with_song.id));

        let mut counts: Vec<(String, i64)> = get_album_summaries(&db)
            .unwrap()
            .into_iter()
            .map(|a| (a.album.name, a.song_count))
            .collect();
        counts.sort();

        assert_eq!(
            counts,
            vec![("Empty".to_string(), 0), ("With song".to_string(), 1)]
        );
    }

    // --- create / update / find / artwork ---

    #[test]
    fn create_album_needs_an_artist() {
        let db = setup();
        let err = create_album(
            &db,
            &CreateAlbumInput {
                name: "Lonely".into(),
                ..Default::default()
            },
        )
        .unwrap_err();
        assert_eq!(err.to_string(), "album must have at least one artist");
        assert_eq!(count(&db, "SELECT COUNT(*) FROM albums"), 0);
    }

    #[test]
    fn create_album_keeps_fields_and_artist_order() {
        let db = setup();
        let a = artist(&db, "A");
        let b = artist(&db, "B");
        let created = create_album(
            &db,
            &CreateAlbumInput {
                name: "Blue".into(),
                artist_ids: vec![b, a],
                year: Some(2020),
                genre: Some("Jazz".into()),
                is_single: Some(true),
            },
        )
        .unwrap();

        let loaded = get_album_with_artists(&db, created.id).unwrap().unwrap();
        assert_eq!(loaded.album, created);
        assert!(loaded.album.is_single);
        let names: Vec<_> = loaded.artists.iter().map(|x| x.name.as_str()).collect();
        assert_eq!(names, ["B", "A"]);
    }

    #[test]
    fn update_album_clears_empty_fields_and_keeps_artists_when_none_given() {
        let db = setup();
        let a = artist(&db, "A");
        let created = create_album(
            &db,
            &CreateAlbumInput {
                name: "Blue".into(),
                artist_ids: vec![a],
                year: Some(2020),
                genre: Some("Jazz".into()),
                is_single: None,
            },
        )
        .unwrap();

        update_album(
            &db,
            &UpdateAlbumInput {
                id: created.id,
                ..Default::default()
            },
        )
        .unwrap();

        let loaded = get_album_with_artists(&db, created.id).unwrap().unwrap();
        assert_eq!(loaded.album.name, "Blue");
        assert_eq!(loaded.album.genre, None);
        assert_eq!(loaded.album.year, None);
        assert_eq!(loaded.artists.len(), 1);
    }

    #[test]
    fn update_album_replaces_name_and_artists() {
        let db = setup();
        let a = artist(&db, "A");
        let b = artist(&db, "B");
        let created = album(&db, "Blue", &[a]);

        update_album(
            &db,
            &UpdateAlbumInput {
                id: created.id,
                name: Some("Red".into()),
                year: Some(1999),
                genre: Some("Rock".into()),
                artist_ids: vec![b, a],
            },
        )
        .unwrap();

        let loaded = get_album_with_artists(&db, created.id).unwrap().unwrap();
        assert_eq!(loaded.album.name, "Red");
        assert_eq!(loaded.album.year, Some(1999));
        assert_eq!(loaded.album.genre.as_deref(), Some("Rock"));
        let ids: Vec<_> = loaded.artists.iter().map(|x| x.id).collect();
        assert_eq!(ids, [b, a]);
    }

    #[test]
    fn get_album_by_id_missing_is_none() {
        let db = setup();
        assert_eq!(get_album_by_id(&db, 42).unwrap(), None);
        assert_eq!(get_album_with_artists(&db, 42).unwrap(), None);
    }

    #[test]
    fn find_album_by_name_ignores_case_including_non_ascii() {
        let db = setup();
        let a = artist(&db, "A");
        let created = album(&db, "Été", &[a]);

        assert_eq!(
            find_album_by_name(&db, "éTÉ").unwrap().map(|x| x.id),
            Some(created.id)
        );
        assert_eq!(find_album_by_name(&db, "Hiver").unwrap(), None);
    }

    #[test]
    fn set_album_artwork_copies_the_file_and_points_the_album_at_it() {
        let tmp = tempfile::tempdir().unwrap();
        crate::paths::ensure_data_dirs(tmp.path()).unwrap();
        let source = tmp.path().join("cover.png");
        std::fs::write(&source, b"png").unwrap();
        let db = setup();
        let a = artist(&db, "A");
        let created = album(&db, "Blue", &[a]);

        let rel = set_album_artwork(&db, tmp.path(), created.id, &source).unwrap();

        assert!(rel.starts_with("uploads/artwork/") && rel.ends_with("-cover.png"));
        assert_eq!(std::fs::read(tmp.path().join(&rel)).unwrap(), b"png");
        let loaded = get_album_by_id(&db, created.id).unwrap().unwrap();
        assert_eq!(loaded.artwork_path.as_deref(), Some(rel.as_str()));
    }

    // --- resolve_or_create_album: library-management "Album chosen by name" and "Singles" ---

    #[test]
    fn resolve_matching_album_exists_joins_it_without_creating() {
        let db = setup();
        let a = artist(&db, "A");
        let blue = album(&db, "Blue", &[a]);

        let resolved = resolve_or_create_album(&db, "blue", &[a], Default::default())
            .unwrap()
            .unwrap();

        assert_eq!(resolved, blue);
        assert_eq!(count(&db, "SELECT COUNT(*) FROM albums"), 1);
    }

    #[test]
    fn resolve_same_name_different_artists_creates_a_new_album() {
        let db = setup();
        let a = artist(&db, "A");
        let b = artist(&db, "B");
        let blue_a = album(&db, "Blue", &[a]);

        let resolved = resolve_or_create_album(&db, "Blue", &[b], Default::default())
            .unwrap()
            .unwrap();

        assert_ne!(resolved.id, blue_a.id);
        assert_eq!(resolved.name, "Blue");
        let artists: Vec<_> = get_artists_for_album(&db, resolved.id)
            .unwrap()
            .into_iter()
            .map(|x| x.id)
            .collect();
        assert_eq!(artists, [b]);
        assert_eq!(count(&db, "SELECT COUNT(*) FROM albums"), 2);
    }

    #[test]
    fn resolve_artist_order_must_match() {
        let db = setup();
        let a = artist(&db, "A");
        let b = artist(&db, "B");
        let ab = album(&db, "Blue", &[a, b]);

        let ba = resolve_or_create_album(&db, "Blue", &[b, a], Default::default())
            .unwrap()
            .unwrap();
        let ab_again = resolve_or_create_album(&db, "Blue", &[a, b], Default::default())
            .unwrap()
            .unwrap();

        assert_ne!(ba.id, ab.id);
        assert_eq!(ab_again.id, ab.id);
    }

    #[test]
    fn resolve_new_album_inherits_the_songs_artwork() {
        let db = setup();
        let a = artist(&db, "A");
        let song_id = create_song(
            &db,
            &CreateSongInput {
                name: "Track".into(),
                filepath: "uploads/songs/t.mp3".into(),
                artist_ids: vec![a],
                artwork_path: Some("uploads/artwork/song.jpg".into()),
                ..Default::default()
            },
        )
        .unwrap()
        .id;

        let resolved = resolve_or_create_album(
            &db,
            "Fresh",
            &[a],
            AlbumResolutionOpts {
                is_single: None,
                inherit_artwork_from_song_id: Some(song_id),
            },
        )
        .unwrap()
        .unwrap();

        assert_eq!(
            resolved.artwork_path.as_deref(),
            Some("uploads/artwork/song.jpg")
        );
        assert_eq!(
            get_album_by_id(&db, resolved.id)
                .unwrap()
                .unwrap()
                .artwork_path,
            resolved.artwork_path
        );
    }

    #[test]
    fn resolve_existing_album_keeps_its_own_artwork() {
        let db = setup();
        let a = artist(&db, "A");
        let blue = album(&db, "Blue", &[a]);
        let song_id = create_song(
            &db,
            &CreateSongInput {
                name: "Track".into(),
                filepath: "uploads/songs/t.mp3".into(),
                artist_ids: vec![a],
                artwork_path: Some("uploads/artwork/song.jpg".into()),
                ..Default::default()
            },
        )
        .unwrap()
        .id;

        let resolved = resolve_or_create_album(
            &db,
            "Blue",
            &[a],
            AlbumResolutionOpts {
                is_single: None,
                inherit_artwork_from_song_id: Some(song_id),
            },
        )
        .unwrap()
        .unwrap();

        assert_eq!(resolved.id, blue.id);
        assert_eq!(resolved.artwork_path, None);
    }

    #[test]
    fn resolve_new_album_without_song_artwork_has_none() {
        let db = setup();
        let a = artist(&db, "A");
        let resolved = resolve_or_create_album(
            &db,
            "Fresh",
            &[a],
            AlbumResolutionOpts {
                is_single: None,
                inherit_artwork_from_song_id: Some(999),
            },
        )
        .unwrap()
        .unwrap();
        assert_eq!(resolved.artwork_path, None);
    }

    #[test]
    fn resolve_marking_a_single_creates_an_album_marked_single() {
        let db = setup();
        let a = artist(&db, "A");
        let single = AlbumResolutionOpts {
            is_single: Some(true),
            inherit_artwork_from_song_id: None,
        };

        let resolved = resolve_or_create_album(&db, "Night - Single", &[a], single)
            .unwrap()
            .unwrap();

        assert_eq!(resolved.name, "Night - Single");
        assert!(resolved.is_single);
        assert!(
            get_album_by_id(&db, resolved.id)
                .unwrap()
                .unwrap()
                .is_single
        );
    }

    #[test]
    fn resolve_single_promotes_a_matching_album() {
        let db = setup();
        let a = artist(&db, "A");
        let existing = album(&db, "Night - Single", &[a]);
        assert!(!existing.is_single);

        let resolved = resolve_or_create_album(
            &db,
            "Night - Single",
            &[a],
            AlbumResolutionOpts {
                is_single: Some(true),
                inherit_artwork_from_song_id: None,
            },
        )
        .unwrap()
        .unwrap();

        assert_eq!(resolved.id, existing.id);
        assert!(resolved.is_single);
        assert!(
            get_album_by_id(&db, existing.id)
                .unwrap()
                .unwrap()
                .is_single
        );
        assert_eq!(count(&db, "SELECT COUNT(*) FROM albums"), 1);
    }

    #[test]
    fn resolve_without_single_does_not_demote_a_single() {
        let db = setup();
        let a = artist(&db, "A");
        let existing = create_album(
            &db,
            &CreateAlbumInput {
                name: "Night - Single".into(),
                artist_ids: vec![a],
                is_single: Some(true),
                ..Default::default()
            },
        )
        .unwrap();

        let resolved = resolve_or_create_album(&db, "Night - Single", &[a], Default::default())
            .unwrap()
            .unwrap();

        assert_eq!(resolved.id, existing.id);
        assert!(resolved.is_single);
    }

    #[test]
    fn resolve_blank_name_returns_none_and_trims_otherwise() {
        let db = setup();
        let a = artist(&db, "A");
        assert_eq!(
            resolve_or_create_album(&db, "   ", &[a], Default::default()).unwrap(),
            None
        );
        assert_eq!(count(&db, "SELECT COUNT(*) FROM albums"), 0);

        let resolved = resolve_or_create_album(&db, "  Blue  ", &[a], Default::default())
            .unwrap()
            .unwrap();
        assert_eq!(resolved.name, "Blue");
    }

    #[test]
    fn resolve_creating_with_no_artists_fails_and_rolls_back() {
        let db = setup();
        let err = resolve_or_create_album(&db, "Blue", &[], Default::default()).unwrap_err();
        assert_eq!(err.to_string(), "album must have at least one artist");
        assert_eq!(count(&db, "SELECT COUNT(*) FROM albums"), 0);
    }
}
