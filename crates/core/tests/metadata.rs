//! Tests for `leaks_core::metadata`. The first nine are one-for-one ports of
//! `electron/metadata.test.ts`; its tenth test, the fd leak check, lives alone in
//! `metadata_fd.rs`. The rest cover tasks 4.2 and 4.3 of the port-to-rust-gpui change.

use std::fs::{self, File};
use std::path::{Path, PathBuf};
use std::time::Duration;

use lofty::config::{ParseOptions, WriteOptions};
use lofty::file::{AudioFile, TaggedFileExt};
use lofty::flac::FlacFile;
use lofty::id3::v2::{Frame, Id3v2Tag, PrivateFrame};
use lofty::mp4::{Atom, AtomData, AtomIdent, DataType, Ilst, Mp4File};
use lofty::mpeg::MpegFile;
use lofty::ogg::tag::VorbisComments;
use lofty::ogg::{OggPictureStorage, OpusFile};
use lofty::prelude::{Accessor, TagExt};
use lofty::probe::Probe;
use lofty::tag::{ItemKey, Tag};

use leaks_core::domain::models::ArtworkData;
use leaks_core::metadata::{MetadataTags, read_metadata, write_metadata};
use tempfile::TempDir;

const FIXTURES: &str = concat!(env!("CARGO_MANIFEST_DIR"), "/tests/fixtures");

/// The 8x8 PNG `electron/metadata.test.ts` embeds (`PNG_8x8`).
fn png() -> Vec<u8> {
    fs::read(format!("{FIXTURES}/cover.png")).unwrap()
}

const PRODUCERS: &str = "Prod One, Prod Two";

fn sample_tags() -> MetadataTags {
    MetadataTags {
        title: Some("Test Title".into()),
        artist: Some("Test Artist".into()),
        album_artist: Some("Various Artists".into()),
        album: Some("Test Album".into()),
        genre: Some("Hip-Hop".into()),
        year: Some(2024),
        track_number: Some(3),
        track_total: Some(10),
        producers: Some(PRODUCERS.into()),
        cover: Some(ArtworkData {
            data: png(),
            mime_type: "image/png".into(),
        }),
        clear_album_tags: false,
    }
}

/// Copies a fixture into a fresh temp dir; tests never write to the fixtures.
fn copy_fixture(name: &str) -> (TempDir, PathBuf) {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join(name);
    fs::copy(format!("{FIXTURES}/{name}"), &path).unwrap();
    (dir, path)
}

fn clip(ext: &str) -> (TempDir, PathBuf) {
    copy_fixture(&format!("clip.{ext}"))
}

fn duration(path: &Path) -> Duration {
    Probe::open(path)
        .unwrap()
        .guess_file_type()
        .unwrap()
        .read()
        .unwrap()
        .properties()
        .duration()
}

/// Every native tag item as (key, full debug value), read with the format's own tag
/// type rather than lofty's generic `Tag`.
fn native_items(path: &Path) -> Vec<(String, String)> {
    let ext = path.extension().unwrap().to_str().unwrap().to_lowercase();
    let mut file = File::open(path).unwrap();
    match ext.as_str() {
        "mp3" => {
            let mpeg = MpegFile::read_from(&mut file, ParseOptions::new()).unwrap();
            let Some(tag) = mpeg.id3v2() else {
                return vec![];
            };
            tag.into_iter()
                .map(|f| (f.id_str().to_string(), format!("{f:?}")))
                .collect()
        }
        "m4a" => {
            let mp4 = Mp4File::read_from(&mut file, ParseOptions::new()).unwrap();
            let Some(ilst) = mp4.ilst() else {
                return vec![];
            };
            ilst.into_iter()
                .map(|a| (atom_key(a.ident()), format!("{a:?}")))
                .collect()
        }
        "flac" => {
            let flac = FlacFile::read_from(&mut file, ParseOptions::new()).unwrap();
            let mut items = vorbis_items(flac.vorbis_comments().cloned().unwrap_or_default());
            items.extend(
                flac.pictures()
                    .iter()
                    .map(|(p, _)| ("PICTURE".to_string(), format!("{p:?}"))),
            );
            items
        }
        "ogg" => {
            let opus = OpusFile::read_from(&mut file, ParseOptions::new()).unwrap();
            vorbis_items(opus.vorbis_comments().clone())
        }
        other => panic!("no native reader for {other}"),
    }
}

fn vorbis_items(vc: VorbisComments) -> Vec<(String, String)> {
    let mut items: Vec<(String, String)> = vc
        .items()
        .map(|(k, v)| (k.to_uppercase(), v.to_string()))
        .collect();
    items.extend(
        vc.pictures()
            .iter()
            .map(|(p, _)| ("PICTURE".to_string(), format!("{p:?}"))),
    );
    items
}

fn atom_key(ident: &AtomIdent<'_>) -> String {
    match ident {
        AtomIdent::Fourcc(b) => b.iter().map(|&c| c as char).collect(),
        AtomIdent::Freeform { mean, name } => format!("----:{mean}:{name}"),
    }
}

/// The value of one native text item, as the TS test's `readRawTag` read it.
fn native_value(path: &Path, key: &str) -> Option<String> {
    let ext = path.extension().unwrap().to_str().unwrap().to_lowercase();
    let mut file = File::open(path).unwrap();
    match ext.as_str() {
        "mp3" => {
            let mpeg = MpegFile::read_from(&mut file, ParseOptions::new()).unwrap();
            let id = lofty::id3::v2::FrameId::new(key.to_string()).unwrap();
            match mpeg.id3v2()?.get(&id)? {
                Frame::Text(f) => Some(f.value.to_string()),
                // lofty reads TDRC as a timestamp frame.
                Frame::Timestamp(f) => Some(f.timestamp.to_string()),
                other => Some(format!("{other:?}")),
            }
        }
        "m4a" => {
            let mp4 = Mp4File::read_from(&mut file, ParseOptions::new()).unwrap();
            let ilst = mp4.ilst()?;
            let atom = ilst.into_iter().find(|a| atom_key(a.ident()) == key)?;
            match atom.data().next()? {
                AtomData::UTF8(s) => Some(s.clone()),
                other => Some(format!("{other:?}")),
            }
        }
        _ => native_items(path)
            .into_iter()
            .find(|(k, _)| k == key)
            .map(|(_, v)| v),
    }
}

fn keys(items: &[(String, String)]) -> Vec<String> {
    let mut keys: Vec<String> = items.iter().map(|(k, _)| k.clone()).collect();
    keys.sort();
    keys
}

/// What the TS test read through Mediabunny's `MetadataTags` but `read_metadata` does
/// not return: album artist, track total and picture count, via lofty's generic view.
struct GenericView {
    album_artist: Option<String>,
    album: Option<String>,
    genre: Option<String>,
    title: Option<String>,
    track: Option<u32>,
    track_total: Option<u32>,
    pictures: usize,
}

fn generic_view(path: &Path) -> GenericView {
    let tagged = Probe::open(path)
        .unwrap()
        .guess_file_type()
        .unwrap()
        .read()
        .unwrap();
    let tag = tagged.primary_tag().or_else(|| tagged.first_tag()).unwrap();
    GenericView {
        album_artist: tag.get_string(ItemKey::AlbumArtist).map(str::to_string),
        album: tag.album().map(|v| v.into_owned()),
        genre: tag.genre().map(|v| v.into_owned()),
        title: tag.title().map(|v| v.into_owned()),
        track: tag.track(),
        track_total: tag.track_total(),
        pictures: tag.pictures().len(),
    }
}

/// The audio survived: it still parses and reports a positive duration.
fn assert_audio_intact(path: &Path) {
    assert!(duration(path) > Duration::ZERO, "no audio after write");
}

fn producer_key(ext: &str) -> &'static str {
    match ext {
        "mp3" => "TCOM",
        "m4a" => "\u{a9}wrt",
        _ => "PRODUCER",
    }
}

/// Native keys the writer manages, per format; everything else must survive a write.
fn managed_keys(ext: &str) -> &'static [&'static str] {
    match ext {
        "mp3" => &[
            "TIT2", "TPE1", "TPE2", "TALB", "TCON", "TDRC", "TRCK", "TCOM", "APIC",
        ],
        "m4a" => &[
            "\u{a9}nam",
            "\u{a9}ART",
            "aART",
            "\u{a9}alb",
            "\u{a9}gen",
            "gnre",
            "\u{a9}day",
            "trkn",
            "\u{a9}wrt",
            "covr",
        ],
        _ => &[
            "TITLE",
            "ARTIST",
            "ALBUMARTIST",
            "ALBUM",
            "GENRE",
            "DATE",
            "TRACKNUMBER",
            "TRACKTOTAL",
            "TOTALTRACKS",
            "PRODUCER",
            "PICTURE",
        ],
    }
}

fn unmanaged(ext: &str, items: Vec<(String, String)>) -> Vec<(String, String)> {
    items
        .into_iter()
        .filter(|(k, _)| !managed_keys(ext).contains(&k.as_str()))
        .collect()
}

// ---------------------------------------------------------------------------
// Ports of electron/metadata.test.ts
// ---------------------------------------------------------------------------

fn roundtrip(ext: &str) {
    let (_dir, path) = clip(ext);
    write_metadata(&path, &sample_tags()).unwrap();
    let got = read_metadata(&path).unwrap();

    assert_eq!(got.title.as_deref(), Some("Test Title"));
    assert_eq!(got.artist.as_deref(), Some("Test Artist"));
    assert_eq!(
        generic_view(&path).album_artist.as_deref(),
        Some("Various Artists")
    );
    assert_eq!(got.album.as_deref(), Some("Test Album"));
    assert_eq!(got.genre.as_deref(), Some("Hip-Hop"));
    assert_eq!(got.year, Some(2024));
    assert_eq!(got.track_number, Some(3));
    assert!(got.duration.unwrap() > 0.0);

    let artwork = got.artwork.expect("expected embedded artwork to survive");
    assert!(artwork.mime_type.starts_with("image/"));
    assert!(!artwork.data.is_empty());

    assert_eq!(
        native_value(&path, producer_key(ext)).as_deref(),
        Some(PRODUCERS),
        "expected producers under {} for {ext}",
        producer_key(ext)
    );
    assert_audio_intact(&path);
}

#[test]
fn mp3_written_tags_artwork_and_producers_survive_and_audio_stays_intact() {
    roundtrip("mp3");
}
#[test]
fn flac_written_tags_artwork_and_producers_survive_and_audio_stays_intact() {
    roundtrip("flac");
}
#[test]
fn m4a_written_tags_artwork_and_producers_survive_and_audio_stays_intact() {
    roundtrip("m4a");
}
#[test]
fn ogg_written_tags_artwork_and_producers_survive_and_audio_stays_intact() {
    roundtrip("ogg");
}

fn clear_keeps_others(ext: &str) {
    let (_dir, path) = clip(ext);
    write_metadata(&path, &sample_tags()).unwrap();

    write_metadata(
        &path,
        &MetadataTags {
            clear_album_tags: true,
            ..Default::default()
        },
    )
    .unwrap();

    let got = generic_view(&path);
    assert_eq!(got.album, None);
    assert_eq!(got.genre, None);
    assert_eq!(got.track, None);
    assert_eq!(got.track_total, None);
    assert_eq!(got.pictures, 0);
    assert_eq!(got.title.as_deref(), Some("Test Title"));
    assert_eq!(
        native_value(&path, producer_key(ext)).as_deref(),
        Some(PRODUCERS)
    );
    assert_audio_intact(&path);
}

#[test]
fn mp3_explicit_clear_removes_a_tag_and_keeps_the_others() {
    clear_keeps_others("mp3");
}
#[test]
fn flac_explicit_clear_removes_a_tag_and_keeps_the_others() {
    clear_keeps_others("flac");
}
#[test]
fn m4a_explicit_clear_removes_a_tag_and_keeps_the_others() {
    clear_keeps_others("m4a");
}
#[test]
fn ogg_explicit_clear_removes_a_tag_and_keeps_the_others() {
    clear_keeps_others("ogg");
}

#[test]
fn merge_preserves_existing_raw_tags_instead_of_replacing_all_metadata() {
    let (_dir, path) = clip("m4a");
    write_metadata(
        &path,
        &MetadataTags {
            producers: Some("Original Producer".into()),
            ..Default::default()
        },
    )
    .unwrap();

    write_metadata(
        &path,
        &MetadataTags {
            title: Some("New Title".into()),
            ..Default::default()
        },
    )
    .unwrap();

    assert_eq!(
        read_metadata(&path).unwrap().title.as_deref(),
        Some("New Title")
    );
    assert_eq!(
        native_value(&path, "\u{a9}wrt").as_deref(),
        Some("Original Producer")
    );
}

// ---------------------------------------------------------------------------
// Reading (task 4.2)
// ---------------------------------------------------------------------------

#[test]
fn reads_untagged_clips_with_a_positive_duration() {
    for ext in ["mp3", "flac", "m4a", "ogg"] {
        let got = read_metadata(format!("{FIXTURES}/clip.{ext}")).unwrap();
        assert_eq!(got.title, None, "{ext}");
        assert_eq!(got.artist, None, "{ext}");
        assert_eq!(got.album, None, "{ext}");
        assert_eq!(got.year, None, "{ext}");
        assert_eq!(got.genre, None, "{ext}");
        assert_eq!(got.track_number, None, "{ext}");
        assert_eq!(got.artwork, None, "{ext}");
        assert!(got.duration.unwrap() > 0.0, "{ext}");
    }
}

/// The app-tagged fixtures were written by `electron/metadata.ts`; Mediabunny's read of
/// them is recorded in `fixtures/mediabunny-report.json`. Tags must match exactly.
#[test]
fn reads_app_tagged_files_as_mediabunny_does() {
    for ext in ["mp3", "flac", "m4a", "ogg"] {
        let path = format!("{FIXTURES}/app-tagged.{ext}");
        let got = read_metadata(&path).unwrap();
        assert_eq!(got.title.as_deref(), Some("App Title"), "{ext}");
        assert_eq!(got.artist.as_deref(), Some("Artist A, Artist B"), "{ext}");
        assert_eq!(got.album.as_deref(), Some("App Album"), "{ext}");
        assert_eq!(got.year, Some(2023), "{ext}");
        assert_eq!(got.genre.as_deref(), Some("Rap"), "{ext}");
        assert_eq!(got.track_number, Some(3), "{ext}");
        assert!(got.duration.unwrap() > 0.0, "{ext}");
        let art = got.artwork.unwrap();
        assert_eq!(art.mime_type, "image/png", "{ext}");
        assert_eq!(art.data, png(), "{ext}");

        let view = generic_view(Path::new(&path));
        assert_eq!(view.album_artist.as_deref(), Some("Artist A"), "{ext}");
        assert_eq!(view.track_total, Some(10), "{ext}");
    }
}

#[test]
fn read_fails_on_a_file_that_is_not_audio() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("corrupt.mp3");
    fs::write(&path, "not audio").unwrap();
    assert!(read_metadata(&path).is_err());
}

// ---------------------------------------------------------------------------
// Writing (task 4.3)
// ---------------------------------------------------------------------------

#[test]
fn unsupported_extension_fails_with_the_existing_message() {
    let dir = tempfile::tempdir().unwrap();
    let wav = dir.path().join("song.wav");
    fs::write(&wav, "RIFF").unwrap();
    let err = write_metadata(&wav, &sample_tags()).unwrap_err();
    assert_eq!(
        err.to_string(),
        "writing support for .wav not yet implemented"
    );

    let none = dir.path().join("song");
    fs::write(&none, "x").unwrap();
    let err = write_metadata(&none, &sample_tags()).unwrap_err();
    assert_eq!(err.to_string(), "writing support for  not yet implemented");

    assert_eq!(fs::read_dir(dir.path()).unwrap().count(), 2);
}

#[test]
fn extension_match_is_case_insensitive() {
    let (dir, path) = clip("mp3");
    let upper = dir.path().join("CLIP.MP3");
    fs::rename(&path, &upper).unwrap();
    write_metadata(&upper, &sample_tags()).unwrap();
    assert_eq!(
        read_metadata(&upper).unwrap().title.as_deref(),
        Some("Test Title")
    );
}

#[test]
fn every_supported_extension_is_accepted() {
    for (fixture, ext) in [
        ("m4a", "mp4"),
        ("m4a", "m4b"),
        ("m4a", "m4p"),
        ("ogg", "oga"),
    ] {
        let (dir, path) = clip(fixture);
        let renamed = dir.path().join(format!("song.{ext}"));
        fs::rename(&path, &renamed).unwrap();
        write_metadata(&renamed, &sample_tags()).unwrap();
        assert_eq!(
            read_metadata(&renamed).unwrap().title.as_deref(),
            Some("Test Title"),
            "{ext}"
        );
    }
}

macro_rules! per_format {
    ($helper:ident: $($name:ident => $ext:literal),+ $(,)?) => {
        $(#[test] fn $name() { $helper($ext); })+
    };
}

fn duration_unchanged(ext: &str) {
    let (_dir, path) = clip(ext);
    let before = duration(&path);
    write_metadata(&path, &sample_tags()).unwrap();
    assert_eq!(duration(&path), before);
    write_metadata(
        &path,
        &MetadataTags {
            clear_album_tags: true,
            ..Default::default()
        },
    )
    .unwrap();
    assert_eq!(duration(&path), before);
}

per_format!(duration_unchanged:
    mp3_duration_unchanged_after_write => "mp3",
    flac_duration_unchanged_after_write => "flac",
    m4a_duration_unchanged_after_write => "m4a",
    ogg_duration_unchanged_after_write => "ogg",
);

/// Adds format-native items with no cross-format equivalent, using the native tag type.
fn inject_unmanaged(path: &Path) {
    let ext = path.extension().unwrap().to_str().unwrap().to_string();
    let mut file = fs::OpenOptions::new()
        .read(true)
        .write(true)
        .open(path)
        .unwrap();
    match ext.as_str() {
        "mp3" => {
            let mpeg = MpegFile::read_from(&mut file, ParseOptions::new()).unwrap();
            let mut tag = mpeg.id3v2().cloned().unwrap_or_else(Id3v2Tag::new);
            tag.insert_user_text("CUSTOM".into(), "custom value".into());
            tag.set_comment("a comment".into());
            tag.insert(Frame::Private(PrivateFrame::new(
                "com.example.leaks",
                vec![0u8, 1, 2, 0xFE, 0xFF],
            )));
            drop(file);
            tag.save_to_path(path, WriteOptions::default()).unwrap();
        }
        "m4a" => {
            let mp4 = Mp4File::read_from(&mut file, ParseOptions::new()).unwrap();
            let mut ilst = mp4.ilst().cloned().unwrap_or_else(Ilst::new);
            ilst.insert(Atom::new(
                AtomIdent::Freeform {
                    mean: "com.apple.iTunes".into(),
                    name: "CUSTOM".into(),
                },
                AtomData::UTF8("custom value".into()),
            ));
            ilst.set_comment("a comment".into());
            ilst.insert(Atom::new(
                AtomIdent::Fourcc(*b"xtra"),
                AtomData::Unknown {
                    code: DataType::Reserved,
                    data: vec![0, 1, 2, 0xFE, 0xFF],
                },
            ));
            drop(file);
            ilst.save_to_path(path, WriteOptions::default()).unwrap();
        }
        "flac" => {
            let mut flac = FlacFile::read_from(&mut file, ParseOptions::new()).unwrap();
            let mut vc = flac.vorbis_comments().cloned().unwrap_or_default();
            vc.insert("CUSTOMFIELD".into(), "custom value".into());
            vc.push("CUSTOMFIELD".into(), "second value".into());
            vc.insert("COMMENT".into(), "a comment".into());
            flac.set_vorbis_comments(vc);
            use std::io::Seek;
            file.rewind().unwrap();
            flac.save_to(&mut file, WriteOptions::default()).unwrap();
        }
        "ogg" => {
            let opus = OpusFile::read_from(&mut file, ParseOptions::new()).unwrap();
            let mut vc = opus.vorbis_comments().clone();
            vc.insert("CUSTOMFIELD".into(), "custom value".into());
            vc.push("CUSTOMFIELD".into(), "second value".into());
            vc.insert("COMMENT".into(), "a comment".into());
            drop(file);
            vc.save_to_path(path, WriteOptions::default()).unwrap();
        }
        other => panic!("{other}"),
    }
}

fn unmanaged_native_items_survive(ext: &str) {
    let (_dir, path) = clip(ext);
    inject_unmanaged(&path);
    let before = unmanaged(ext, native_items(&path));
    let injected = match ext {
        "mp3" => vec!["TXXX", "PRIV", "COMM"],
        "m4a" => vec!["----:com.apple.iTunes:CUSTOM", "xtra", "\u{a9}cmt"],
        _ => vec!["CUSTOMFIELD", "COMMENT"],
    };
    for key in &injected {
        assert!(
            before.iter().any(|(k, _)| k == key),
            "{key} not injected: {before:?}"
        );
    }

    // Compared as sorted lists: lofty may reorder MP4 `ilst` atoms on write (freeform
    // atoms move ahead of fourcc ones), and atom order carries no meaning.
    let sorted = |mut v: Vec<(String, String)>| {
        v.sort();
        v
    };
    let before = sorted(before);
    write_metadata(&path, &sample_tags()).unwrap();
    assert_eq!(sorted(unmanaged(ext, native_items(&path))), before);

    write_metadata(
        &path,
        &MetadataTags {
            clear_album_tags: true,
            ..Default::default()
        },
    )
    .unwrap();
    assert_eq!(sorted(unmanaged(ext, native_items(&path))), before);
}

per_format!(unmanaged_native_items_survive:
    mp3_txxx_priv_and_comment_frames_survive_a_write => "mp3",
    flac_custom_vorbis_field_and_comment_survive_a_write => "flac",
    m4a_freeform_unknown_and_comment_atoms_survive_a_write => "m4a",
    ogg_custom_vorbis_field_and_comment_survive_a_write => "ogg",
);

/// On a file the current app tagged, a title-only write changes only the title item.
fn app_tagged_items_survive(ext: &str) {
    let (_dir, path) = copy_fixture(&format!("app-tagged.{ext}"));
    let title_key = match ext {
        "mp3" => "TIT2",
        "m4a" => "\u{a9}nam",
        _ => "TITLE",
    };
    let before: Vec<_> = native_items(&path)
        .into_iter()
        .filter(|(k, _)| k != title_key)
        .collect();

    write_metadata(
        &path,
        &MetadataTags {
            title: Some("Retitled".into()),
            ..Default::default()
        },
    )
    .unwrap();

    let after: Vec<_> = native_items(&path)
        .into_iter()
        .filter(|(k, _)| k != title_key)
        .collect();
    assert_eq!(after, before);
    let got = read_metadata(&path).unwrap();
    assert_eq!(got.title.as_deref(), Some("Retitled"));
    // Emptied-genre scenario: an absent value keeps the file's tag.
    assert_eq!(got.genre.as_deref(), Some("Rap"));
}

per_format!(app_tagged_items_survive:
    mp3_app_tagged_items_survive_a_title_write => "mp3",
    flac_app_tagged_items_survive_a_title_write => "flac",
    m4a_app_tagged_items_survive_a_title_write => "m4a",
    ogg_app_tagged_items_survive_a_title_write => "ogg",
);

/// Expectation (a) only holds for well-formed items. The Electron app wrote every
/// producer key into every format; two of those are malformed for their format (an ID3
/// frame id and a Vorbis field name, both the Latin-1 bytes `A9 'w' 'r' 't'`). lofty
/// skips both on read, so any rewrite drops them. This test records that loss.
#[test]
fn malformed_producer_items_from_the_electron_app_are_dropped_on_write() {
    // Mediabunny wrote the key as Latin-1 bytes in all three formats.
    let needle: &[u8] = &[0xA9, b'w', b'r', b't'];
    for ext in ["mp3", "flac", "ogg"] {
        let (_dir, path) = copy_fixture(&format!("app-tagged.{ext}"));
        let contains = |bytes: &[u8]| bytes.windows(needle.len()).any(|w| w == needle);
        assert!(
            contains(&fs::read(&path).unwrap()),
            "{ext}: fixture lacks it"
        );
        write_metadata(
            &path,
            &MetadataTags {
                title: Some("Retitled".into()),
                ..Default::default()
            },
        )
        .unwrap();
        assert!(!contains(&fs::read(&path).unwrap()), "{ext}: still present");
        // The well-formed producer item is untouched.
        assert_eq!(
            native_value(&path, producer_key(ext)).as_deref(),
            Some(PRODUCERS)
        );
    }
}

fn producers_land_in_exactly_one_field(ext: &str) {
    let (_dir, path) = clip(ext);
    let before = native_items(&path);
    write_metadata(
        &path,
        &MetadataTags {
            producers: Some(PRODUCERS.into()),
            ..Default::default()
        },
    )
    .unwrap();
    let after = native_items(&path);

    let mut expected = keys(&before);
    expected.push(producer_key(ext).to_string());
    expected.sort();
    assert_eq!(keys(&after), expected);
    assert_eq!(
        native_value(&path, producer_key(ext)).as_deref(),
        Some(PRODUCERS)
    );
    for item in &before {
        assert!(after.contains(item), "{item:?} changed");
    }
}

per_format!(producers_land_in_exactly_one_field:
    mp3_producers_land_in_exactly_tcom => "mp3",
    flac_producers_land_in_exactly_producer => "flac",
    m4a_producers_land_in_exactly_wrt => "m4a",
    ogg_producers_land_in_exactly_producer => "ogg",
);

/// Expectation (b): lofty's generic cross-format keys cannot produce today's fields.
/// `ItemKey::Producer` goes to ID3 `TIPL` (not `TCOM`) and is not `©wrt` in MP4;
/// `ItemKey::Composer` reaches `TCOM`/`©wrt` but becomes `COMPOSER` in Vorbis comments.
#[test]
fn generic_keys_do_not_map_producers_to_the_native_fields() {
    let write_generic = |ext: &str, key: ItemKey| {
        let (dir, path) = clip(ext);
        let mut tagged = Probe::open(&path)
            .unwrap()
            .guess_file_type()
            .unwrap()
            .read()
            .unwrap();
        let ty = tagged.primary_tag_type();
        if tagged.primary_tag().is_none() {
            tagged.insert_tag(Tag::new(ty));
        }
        let tag = tagged.primary_tag_mut().unwrap();
        assert!(tag.insert_text(key, PRODUCERS.into()));
        tag.save_to_path(&path, WriteOptions::default()).unwrap();
        (dir, path)
    };

    for ext in ["mp3", "m4a"] {
        let (_dir, path) = write_generic(ext, ItemKey::Producer);
        assert_eq!(native_value(&path, producer_key(ext)), None, "{ext}");
    }
    let (_dir, path) = write_generic("mp3", ItemKey::Producer);
    assert!(keys(&native_items(&path)).contains(&"TIPL".to_string()));

    for ext in ["flac", "ogg"] {
        let (_dir, path) = write_generic(ext, ItemKey::Composer);
        let k = keys(&native_items(&path));
        assert!(k.contains(&"COMPOSER".to_string()), "{ext}: {k:?}");
        assert!(!k.contains(&"PRODUCER".to_string()), "{ext}: {k:?}");
    }
}

fn corrupt_file_untouched(ext: &str) {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join(format!("corrupt.{ext}"));
    fs::write(&path, "not audio").unwrap();
    assert!(write_metadata(&path, &sample_tags()).is_err());
    assert_eq!(fs::read(&path).unwrap(), b"not audio");
    let names: Vec<_> = fs::read_dir(dir.path())
        .unwrap()
        .map(|e| e.unwrap().file_name())
        .collect();
    assert_eq!(names, vec![path.file_name().unwrap().to_owned()]);
}

per_format!(corrupt_file_untouched:
    mp3_corrupt_write_leaves_identical_bytes_and_no_temp_file => "mp3",
    flac_corrupt_write_leaves_identical_bytes_and_no_temp_file => "flac",
    m4a_corrupt_write_leaves_identical_bytes_and_no_temp_file => "m4a",
    ogg_corrupt_write_leaves_identical_bytes_and_no_temp_file => "ogg",
);

#[test]
fn missing_file_write_fails_without_a_temp_file() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("gone.mp3");
    assert!(write_metadata(&path, &sample_tags()).is_err());
    assert_eq!(fs::read_dir(dir.path()).unwrap().count(), 0);
}

fn track_number_alone_keeps_total(ext: &str) {
    let (_dir, path) = copy_fixture(&format!("app-tagged.{ext}"));
    write_metadata(
        &path,
        &MetadataTags {
            track_number: Some(7),
            ..Default::default()
        },
    )
    .unwrap();
    let view = generic_view(&path);
    assert_eq!(view.track, Some(7));
    assert_eq!(view.track_total, Some(10));
}

per_format!(track_number_alone_keeps_total:
    mp3_track_number_alone_keeps_the_total => "mp3",
    flac_track_number_alone_keeps_the_total => "flac",
    m4a_track_number_alone_keeps_the_total => "m4a",
    ogg_track_number_alone_keeps_the_total => "ogg",
);

/// Song-keeps-its-own-values scenario: clearing then setting, the set value wins.
fn clear_keeps_song_values(ext: &str) {
    let (_dir, path) = copy_fixture(&format!("app-tagged.{ext}"));
    let jpeg = vec![0xFF, 0xD8, 0xFF, 0xE0, 0, 0x10, b'J', b'F', b'I', b'F', 0];
    write_metadata(
        &path,
        &MetadataTags {
            clear_album_tags: true,
            genre: Some("Song Genre".into()),
            cover: Some(ArtworkData {
                data: jpeg.clone(),
                mime_type: "image/jpeg".into(),
            }),
            ..Default::default()
        },
    )
    .unwrap();
    let got = read_metadata(&path).unwrap();
    assert_eq!(got.album, None);
    assert_eq!(got.track_number, None);
    assert_eq!(got.genre.as_deref(), Some("Song Genre"));
    let art = got.artwork.unwrap();
    assert_eq!(art.data, jpeg);
    assert_eq!(art.mime_type, "image/jpeg");
    assert_eq!(generic_view(&path).pictures, 1);
    assert_eq!(got.title.as_deref(), Some("App Title"));
}

per_format!(clear_keeps_song_values:
    mp3_clear_keeps_the_songs_own_values => "mp3",
    flac_clear_keeps_the_songs_own_values => "flac",
    m4a_clear_keeps_the_songs_own_values => "m4a",
    ogg_clear_keeps_the_songs_own_values => "ogg",
);

/// A new cover replaces every picture, as Mediabunny's `images` override did.
#[test]
fn a_new_cover_replaces_the_existing_one() {
    for ext in ["mp3", "flac", "m4a", "ogg"] {
        let (_dir, path) = copy_fixture(&format!("app-tagged.{ext}"));
        let jpeg = vec![0xFF, 0xD8, 0xFF, 0xE0, 0, 0x10, b'J', b'F', b'I', b'F', 0];
        write_metadata(
            &path,
            &MetadataTags {
                cover: Some(ArtworkData {
                    data: jpeg.clone(),
                    mime_type: "image/jpeg".into(),
                }),
                ..Default::default()
            },
        )
        .unwrap();
        assert_eq!(generic_view(&path).pictures, 1, "{ext}");
        assert_eq!(read_metadata(&path).unwrap().artwork.unwrap().data, jpeg);
    }
}

/// The year is written as the date the Electron app wrote, so the bytes match.
#[test]
fn year_is_written_as_the_electron_apps_date() {
    for (ext, key) in [
        ("mp3", "TDRC"),
        ("m4a", "\u{a9}day"),
        ("flac", "DATE"),
        ("ogg", "DATE"),
    ] {
        let (_dir, path) = clip(ext);
        write_metadata(
            &path,
            &MetadataTags {
                year: Some(2024),
                ..Default::default()
            },
        )
        .unwrap();
        assert_eq!(
            native_value(&path, key).as_deref(),
            Some("2024-06-15"),
            "{ext}"
        );
        assert_eq!(read_metadata(&path).unwrap().year, Some(2024), "{ext}");
    }
}

/// Vorbis field names are case-insensitive; the TS clear upper-cased keys before
/// matching. Lower-case fields are cleared and replaced, never duplicated.
fn vorbis_keys_match_case_insensitively(ext: &str) {
    let (_dir, path) = clip(ext);
    let mut file = fs::OpenOptions::new()
        .read(true)
        .write(true)
        .open(&path)
        .unwrap();
    let seed = |vc: &mut VorbisComments| {
        for (k, v) in [
            ("title", "old"),
            ("album", "a"),
            ("genre", "g"),
            ("tracknumber", "1"),
            ("totaltracks", "9"),
        ] {
            vc.push(k.into(), v.into());
        }
    };
    if ext == "flac" {
        let mut flac = FlacFile::read_from(&mut file, ParseOptions::new()).unwrap();
        let mut vc = flac.vorbis_comments().cloned().unwrap_or_default();
        seed(&mut vc);
        flac.set_vorbis_comments(vc);
        use std::io::Seek;
        file.rewind().unwrap();
        flac.save_to(&mut file, WriteOptions::default()).unwrap();
    } else {
        let mut vc = OpusFile::read_from(&mut file, ParseOptions::new())
            .unwrap()
            .vorbis_comments()
            .clone();
        seed(&mut vc);
        drop(file);
        vc.save_to_path(&path, WriteOptions::default()).unwrap();
    }
    assert!(keys(&native_items(&path)).contains(&"ALBUM".to_string()));

    write_metadata(
        &path,
        &MetadataTags {
            clear_album_tags: true,
            title: Some("New".into()),
            ..Default::default()
        },
    )
    .unwrap();

    let items = native_items(&path);
    for gone in ["ALBUM", "GENRE", "TRACKNUMBER", "TOTALTRACKS"] {
        assert!(!keys(&items).contains(&gone.to_string()), "{ext}: {gone}");
    }
    let titles: Vec<_> = items.iter().filter(|(k, _)| k == "TITLE").collect();
    assert_eq!(
        titles,
        vec![&("TITLE".to_string(), "New".to_string())],
        "{ext}"
    );
}

per_format!(vorbis_keys_match_case_insensitively:
    flac_lowercase_vorbis_keys_are_cleared_and_replaced => "flac",
    ogg_lowercase_vorbis_keys_are_cleared_and_replaced => "ogg",
);
