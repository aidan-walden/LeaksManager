//! Tests for `leaks_core::import`: one-for-one ports of
//! `electron/domain/workflows.test.ts`.
//!
//! Files enter by path, so the base64 inputs become temp files with the same
//! bytes. The TS tests that mock `readMetadata` instead tag real copies of the
//! MP3 fixture with the mocked artist and album.

use std::collections::HashMap;
use std::fs;
use std::path::{Path, PathBuf};

use rusqlite::{Connection, params};
use tempfile::TempDir;

use leaks_core::db;
use leaks_core::domain::albums::create_album;
use leaks_core::domain::artists::{create_artist, find_artist_by_name};
use leaks_core::domain::models::{
    Album, ArtistMappingTarget, CreateAlbumInput, CreateArtistInput, CreateSongsWithMetadataInput,
    ExtractedMetadata, SongImportDraft, UploadAndExtractResult,
};
use leaks_core::domain::songs::get_songs_readable;
use leaks_core::import::{create_songs_with_metadata, upload_and_extract_metadata};
use leaks_core::metadata::{MetadataTags, write_metadata};

const FIXTURES: &str = concat!(env!("CARGO_MANIFEST_DIR"), "/tests/fixtures");

struct Fixture {
    db: Connection,
    static_dir: TempDir,
    /// Where the "dropped" source files live, outside the static dir.
    source_dir: TempDir,
}

impl Fixture {
    fn new() -> Self {
        let db = db::open_in_memory().unwrap();
        db::migrate(&db).unwrap();
        let static_dir = tempfile::tempdir().unwrap();
        fs::create_dir_all(static_dir.path().join("uploads").join("songs")).unwrap();
        fs::create_dir_all(static_dir.path().join("uploads").join("artwork")).unwrap();
        Self {
            db,
            static_dir,
            source_dir: tempfile::tempdir().unwrap(),
        }
    }

    fn static_path(&self) -> &Path {
        self.static_dir.path()
    }

    fn source_file(&self, name: &str, bytes: &[u8]) -> PathBuf {
        let path = self.source_dir.path().join(name);
        fs::write(&path, bytes).unwrap();
        path
    }

    fn artist(&self, name: &str) -> i64 {
        create_artist(
            &self.db,
            &CreateArtistInput {
                name: name.into(),
                ..Default::default()
            },
        )
        .unwrap()
        .id
    }

    fn album(&self, name: &str, artist_ids: &[i64]) -> Album {
        create_album(
            &self.db,
            &CreateAlbumInput {
                name: name.into(),
                artist_ids: artist_ids.to_vec(),
                ..Default::default()
            },
        )
        .unwrap()
    }

    fn set_album_artwork(&self, album_id: i64, artwork_path: &str) {
        self.db
            .execute(
                "UPDATE albums SET artwork_path = ? WHERE id = ?",
                params![artwork_path, album_id],
            )
            .unwrap();
    }

    /// `extractTagged`: one file per tag set, named `{i}.mp3`, run through
    /// `upload_and_extract_metadata`.
    fn extract_tagged(
        &self,
        tags: &[MetadataTags],
        album_id: Option<i64>,
    ) -> UploadAndExtractResult {
        let clip = fs::read(Path::new(FIXTURES).join("clip.mp3")).unwrap();
        let files: Vec<PathBuf> = tags
            .iter()
            .enumerate()
            .map(|(i, tag)| {
                let path = self.source_file(&format!("{i}.mp3"), &clip);
                write_metadata(&path, tag).unwrap();
                path
            })
            .collect();
        upload_and_extract_metadata(&self.db, self.static_path(), &files, album_id).unwrap()
    }
}

fn tagged(artist: Option<&str>, album: Option<&str>) -> MetadataTags {
    MetadataTags {
        artist: artist.map(str::to_owned),
        album: album.map(str::to_owned),
        ..Default::default()
    }
}

// Mirror: TestUploadAndExtractMetadataKeepsUnreadableFilesInWorkflow
#[test]
fn keeps_unreadable_files_with_empty_metadata_and_saves_them_to_disk() {
    let f = Fixture::new();
    let source = f.source_file("demo.txt", b"not audio metadata");

    let result = upload_and_extract_metadata(&f.db, f.static_path(), &[source], None).unwrap();

    assert_eq!(result.files_data.len(), 1);
    assert_eq!(result.files_data[0].metadata.title, None);
    assert_eq!(result.files_with_artwork, 0);
    assert!(
        f.static_path()
            .join(&result.files_data[0].filepath)
            .exists()
    );
}

// Mirror: TestCreateSongsWithMetadataCreatesArtistsAndInheritsAlbumArtwork
#[test]
fn creates_create_new_artists_inherits_album_artwork_preserves_fields_links_in_order() {
    let f = Fixture::new();
    let existing = f.artist("Existing Artist");
    let album = f.album("Inherited Album", &[existing]);

    let artwork_path = "uploads/artwork/inherited.jpg";
    f.set_album_artwork(album.id, artwork_path);

    let songs = create_songs_with_metadata(
        &f.db,
        f.static_path(),
        &CreateSongsWithMetadataInput {
            album_id: Some(album.id),
            files_data: vec![SongImportDraft {
                original_filename: "seed.mp3".into(),
                filepath: "uploads/songs/seed.mp3".into(),
                album_id: Some(album.id),
                metadata: ExtractedMetadata {
                    title: Some("Imported Song".into()),
                    genre: Some("Rap".into()),
                    year: Some(2024),
                    track_number: Some(2),
                    duration: Some(184.5),
                    ..Default::default()
                },
                parsed_artists: vec!["Existing Artist".into(), "New Artist".into()],
                has_unmapped_artists: true,
            }],
            artist_mapping: HashMap::from([(
                "New Artist".to_owned(),
                ArtistMappingTarget::CreateNew,
            )]),
            use_embedded_artwork: false,
        },
    )
    .unwrap();

    assert_eq!(songs.len(), 1);
    assert_eq!(songs[0].artwork_path.as_deref(), Some(artwork_path));
    assert_eq!(songs[0].track_number, Some(2));

    assert!(find_artist_by_name(&f.db, "New Artist").unwrap().is_some());

    let readable = get_songs_readable(&f.db, 10, 0).unwrap();
    assert_eq!(readable.len(), 1);
    assert_eq!(readable[0].artist, "Existing Artist, New Artist");
    assert_eq!(
        readable[0].album.as_ref().map(|a| a.name.as_str()),
        Some("Inherited Album")
    );
}

#[test]
fn flags_unknown_artists_per_file_and_links_albums_by_name_ignoring_case() {
    let f = Fixture::new();
    let artist = f.artist("Known Artist");
    let album = f.album("Known Album", &[artist]);

    let result = f.extract_tagged(
        &[
            tagged(Some("known artist"), Some("KNOWN ALBUM")),
            tagged(Some("New One, Known Artist"), Some("Other Album")),
            tagged(Some("New One"), None),
        ],
        None,
    );

    assert_eq!(result.unmapped_artists, vec!["New One".to_owned()]);
    assert_eq!(
        result
            .files_data
            .iter()
            .map(|f| f.has_unmapped_artists)
            .collect::<Vec<_>>(),
        vec![false, true, true]
    );
    assert_eq!(
        result
            .files_data
            .iter()
            .map(|f| f.album_id)
            .collect::<Vec<_>>(),
        vec![Some(album.id), None, None]
    );
}

#[test]
fn does_not_link_files_by_name_when_an_album_was_selected() {
    let f = Fixture::new();
    let artist = f.artist("Known Artist");
    let selected = f.album("Selected", &[artist]);
    f.album("Tagged", &[artist]);

    let result = f.extract_tagged(&[tagged(None, Some("Tagged"))], Some(selected.id));

    assert_eq!(result.files_data[0].album_id, None);
}

#[test]
fn inherits_artists_and_artwork_from_each_files_own_album() {
    let f = Fixture::new();
    let albums: Vec<Album> = ["One", "Two"]
        .iter()
        .map(|name| {
            let artist = f.artist(&format!("{name} Artist"));
            let album = f.album(name, &[artist]);
            f.set_album_artwork(album.id, &format!("uploads/artwork/{name}.jpg"));
            album
        })
        .collect();

    let songs = create_songs_with_metadata(
        &f.db,
        f.static_path(),
        &CreateSongsWithMetadataInput {
            files_data: albums
                .iter()
                .map(|album| SongImportDraft {
                    original_filename: format!("{}.mp3", album.name),
                    filepath: format!("uploads/songs/{}.mp3", album.name),
                    album_id: Some(album.id),
                    metadata: ExtractedMetadata::default(),
                    parsed_artists: vec![],
                    has_unmapped_artists: false,
                })
                .collect(),
            artist_mapping: HashMap::new(),
            ..Default::default()
        },
    )
    .unwrap();

    assert_eq!(
        songs
            .iter()
            .map(|s| s.artwork_path.as_deref())
            .collect::<Vec<_>>(),
        vec![
            Some("uploads/artwork/One.jpg"),
            Some("uploads/artwork/Two.jpg")
        ]
    );
    let readable = get_songs_readable(&f.db, 10, 0).unwrap();
    assert_eq!(
        readable
            .iter()
            .map(|s| (s.album.as_ref().map(|a| a.name.clone()), s.artist.clone()))
            .collect::<HashMap<_, _>>(),
        HashMap::from([
            (Some("One".to_owned()), "One Artist".to_owned()),
            (Some("Two".to_owned()), "Two Artist".to_owned()),
        ])
    );
}

// Beyond workflows.test.ts: the TS created CREATE_NEW artists in mapping
// insertion order (first appearance); `artist_mapping` is a HashMap here.
#[test]
fn creates_new_artists_in_first_appearance_order() {
    let f = Fixture::new();
    let names = ["Zed", "Alpha", "Mid", "Bravo"];
    let input = CreateSongsWithMetadataInput {
        files_data: vec![
            SongImportDraft {
                original_filename: "a.mp3".into(),
                filepath: "uploads/songs/a.mp3".into(),
                parsed_artists: vec!["Zed".into(), "Alpha".into()],
                has_unmapped_artists: true,
                ..Default::default()
            },
            SongImportDraft {
                original_filename: "b.mp3".into(),
                filepath: "uploads/songs/b.mp3".into(),
                parsed_artists: vec!["Alpha".into(), "Mid".into(), "Bravo".into()],
                has_unmapped_artists: true,
                ..Default::default()
            },
        ],
        artist_mapping: names
            .iter()
            .map(|n| ((*n).to_owned(), ArtistMappingTarget::CreateNew))
            .collect(),
        ..Default::default()
    };

    create_songs_with_metadata(&f.db, f.static_path(), &input).unwrap();

    let ids: Vec<i64> = names
        .iter()
        .map(|n| find_artist_by_name(&f.db, n).unwrap().unwrap().id)
        .collect();
    assert!(ids.windows(2).all(|w| w[0] < w[1]), "{ids:?}");
}

// Beyond workflows.test.ts: embedded artwork (now held as bytes) counted in
// phase one and saved into uploads/artwork in phase two.
#[test]
fn uses_embedded_artwork_end_to_end() {
    let f = Fixture::new();
    let source = Path::new(FIXTURES).join("app-tagged.mp3");

    let extracted =
        upload_and_extract_metadata(&f.db, f.static_path(), std::slice::from_ref(&source), None)
            .unwrap();
    assert_eq!(extracted.files_with_artwork, 1);
    assert_eq!(extracted.files_data[0].original_filename, "app-tagged.mp3");

    let songs = create_songs_with_metadata(
        &f.db,
        f.static_path(),
        &CreateSongsWithMetadataInput {
            files_data: extracted.files_data,
            artist_mapping: extracted
                .unmapped_artists
                .into_iter()
                .map(|n| (n, ArtistMappingTarget::CreateNew))
                .collect(),
            use_embedded_artwork: true,
            ..Default::default()
        },
    )
    .unwrap();

    let artwork = songs[0].artwork_path.as_deref().unwrap();
    assert!(artwork.starts_with("uploads/artwork/") && artwork.ends_with("-artwork.png"));
    assert_eq!(
        fs::read(f.static_path().join(artwork)).unwrap(),
        fs::read(Path::new(FIXTURES).join("cover.png")).unwrap()
    );
    assert_eq!(songs[0].name, "App Title");
    assert!(source.exists());
}

#[test]
fn a_failed_upload_removes_the_copies_it_already_made() {
    let f = Fixture::new();
    let good = f.source_file(
        "good.mp3",
        &fs::read(Path::new(FIXTURES).join("clip.mp3")).unwrap(),
    );
    let missing = f.source_dir.path().join("missing.mp3");

    let result = upload_and_extract_metadata(&f.db, f.static_path(), &[good, missing], None);

    assert!(result.is_err());
    let left: Vec<_> = fs::read_dir(f.static_path().join("uploads").join("songs"))
        .unwrap()
        .collect();
    assert!(left.is_empty(), "orphaned copies: {left:?}");
}

#[test]
fn a_failed_song_removes_its_saved_embedded_artwork() {
    let f = Fixture::new();
    let src = f.source_file(
        "tagged.mp3",
        &fs::read(Path::new(FIXTURES).join("app-tagged.mp3")).unwrap(),
    );
    let uploaded = upload_and_extract_metadata(&f.db, f.static_path(), &[src], None).unwrap();
    assert_eq!(uploaded.files_with_artwork, 1);
    f.db.execute_batch(
        "CREATE TRIGGER fail_insert BEFORE INSERT ON songs BEGIN SELECT RAISE(ABORT, 'boom'); END;",
    )
    .unwrap();
    let mapping: HashMap<String, ArtistMappingTarget> = uploaded
        .unmapped_artists
        .iter()
        .map(|name| (name.clone(), ArtistMappingTarget::CreateNew))
        .collect();

    let created = create_songs_with_metadata(
        &f.db,
        f.static_path(),
        &CreateSongsWithMetadataInput {
            files_data: uploaded.files_data,
            artist_mapping: mapping,
            album_id: None,
            use_embedded_artwork: true,
        },
    )
    .unwrap();

    assert!(created.is_empty());
    for dir in ["songs", "artwork"] {
        let left: Vec<_> = fs::read_dir(f.static_path().join("uploads").join(dir))
            .unwrap()
            .collect();
        assert!(left.is_empty(), "orphaned {dir}: {left:?}");
    }
}
