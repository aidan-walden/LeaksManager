//! Audio tag reading and writing, ported from `electron/metadata.ts` (Mediabunny) to
//! `lofty`. See openspec/changes/port-to-rust-gpui/design.md, decision 6.
//!
//! Writes edit each format's native tag in place (ID3v2, MP4 `ilst`, Vorbis comments)
//! on a temporary sibling copy, then rename the copy over the original. Only the
//! fields set in [`MetadataTags`] change; every other well-formed item the file carries
//! is kept. Items lofty cannot parse (e.g. an ID3 frame with an invalid id, or a Vorbis
//! field name with non-ASCII bytes) are skipped on read and so dropped by a write.

use std::fs::{self, File, OpenOptions};
use std::io::Seek;
use std::path::{Path, PathBuf};
use std::time::{SystemTime, UNIX_EPOCH};

use lofty::TextEncoding;
use lofty::config::{ParseOptions, WriteOptions};
use lofty::file::{AudioFile, FileType, TaggedFileExt};
use lofty::flac::FlacFile;
use lofty::id3::v2::{Frame, FrameId, Id3v2Tag, TextInformationFrame};
use lofty::mp4::{Atom, AtomData, AtomIdent, Ilst, Mp4File};
use lofty::mpeg::MpegFile;
use lofty::ogg::tag::VorbisComments;
use lofty::ogg::{OggPictureStorage, OpusFile, SpeexFile, VorbisFile};
use lofty::picture::{MimeType, Picture, PictureInformation, PictureType};
use lofty::prelude::{Accessor, TagExt};
use lofty::probe::Probe;

use crate::domain::models::{ArtworkData, ExtractedMetadata};
use crate::error::{Error, Result};

/// The tags a write applies, mirroring what `electron/metadata.ts`'s writer received
/// from `buildSongTags`.
///
/// A `None` field leaves the file's existing tag alone. `clear_album_tags` is the
/// album-deleted case: it first removes album, genre, track number, track total and
/// cover, then any `Some` field is written on top, so a song's own value wins.
#[derive(Debug, Clone, Default, PartialEq)]
pub struct MetadataTags {
    pub title: Option<String>,
    pub artist: Option<String>,
    pub album_artist: Option<String>,
    pub album: Option<String>,
    pub genre: Option<String>,
    /// Written as `YYYY-06-15`, the date the Electron app wrote (it stored a mid-year
    /// local date so the read-back year was timezone-stable).
    pub year: Option<i64>,
    pub track_number: Option<u32>,
    pub track_total: Option<u32>,
    /// `, `-joined producer names. Written to ID3 `TCOM`, MP4 `©wrt` or Vorbis
    /// `PRODUCER`, whichever matches the file's format.
    pub producers: Option<String>,
    /// The front cover. Replaces every picture the file carries.
    pub cover: Option<ArtworkData>,
    pub clear_album_tags: bool,
}

fn lofty_err(err: impl std::fmt::Display) -> Error {
    Error::msg(err.to_string())
}

/// Reads title, artist, album, year, genre, track number, duration (fractional seconds,
/// `None` unless positive) and the first embedded picture.
pub fn read_metadata(path: impl AsRef<Path>) -> Result<ExtractedMetadata> {
    // Probe by content: `.ogg` is a container, and an Opus file read as Vorbis fails.
    let tagged = Probe::open(path.as_ref())
        .map_err(lofty_err)?
        .guess_file_type()?
        .read()
        .map_err(lofty_err)?;

    let seconds = tagged.properties().duration().as_secs_f64();
    let duration = (seconds.is_finite() && seconds > 0.0).then_some(seconds);

    let Some(tag) = tagged.primary_tag().or_else(|| tagged.first_tag()) else {
        return Ok(ExtractedMetadata {
            duration,
            ..Default::default()
        });
    };

    let artwork = tag.pictures().first().map(|picture| ArtworkData {
        data: picture.data().to_vec(),
        mime_type: picture
            .mime_type()
            .map(|m| m.as_str().to_string())
            .unwrap_or_else(|| "application/octet-stream".to_string()),
    });

    Ok(ExtractedMetadata {
        title: tag.title().map(|v| v.into_owned()),
        artist: tag.artist().map(|v| v.into_owned()),
        album: tag.album().map(|v| v.into_owned()),
        year: tag.date().map(|d| i64::from(d.year)),
        genre: tag.genre().map(|v| v.into_owned()),
        track_number: tag.track().map(i64::from),
        duration,
        artwork,
    })
}

#[derive(Clone, Copy)]
enum WriteFormat {
    Mpeg,
    Mp4,
    Flac,
    Ogg,
}

fn write_format_for(path: &Path) -> Result<WriteFormat> {
    // Node's extname: the extension with its dot, or "" when there is none.
    let ext = path
        .extension()
        .map(|e| format!(".{}", e.to_string_lossy()))
        .unwrap_or_default();
    match ext.to_lowercase().as_str() {
        ".mp3" => Ok(WriteFormat::Mpeg),
        ".m4a" | ".mp4" | ".m4b" | ".m4p" => Ok(WriteFormat::Mp4),
        ".flac" => Ok(WriteFormat::Flac),
        ".ogg" | ".oga" => Ok(WriteFormat::Ogg),
        _ => Err(Error::msg(format!(
            "writing support for {ext} not yet implemented"
        ))),
    }
}

fn temp_sibling(path: &Path) -> PathBuf {
    let millis = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis())
        .unwrap_or_default();
    let mut name = path.as_os_str().to_owned();
    name.push(format!(".tmp-{millis}"));
    PathBuf::from(name)
}

/// Writes `tags` into the file at `path`. The format is chosen by extension; the
/// original is replaced only after the edited copy is complete, so a failed write
/// leaves it untouched and removes the copy.
pub fn write_metadata(path: impl AsRef<Path>, tags: &MetadataTags) -> Result<()> {
    let path = path.as_ref();
    let format = write_format_for(path)?;
    let tmp = temp_sibling(path);

    let result = (|| -> Result<()> {
        fs::copy(path, &tmp)?;
        {
            let mut file = OpenOptions::new().read(true).write(true).open(&tmp)?;
            match format {
                WriteFormat::Mpeg => write_mpeg(&mut file, tags)?,
                WriteFormat::Mp4 => write_mp4(&mut file, tags)?,
                WriteFormat::Flac => write_flac(&mut file, tags)?,
                WriteFormat::Ogg => write_ogg(&mut file, tags)?,
            }
            file.sync_all()?;
        }
        fs::rename(&tmp, path)?;
        Ok(())
    })();

    if result.is_err() && tmp.exists() {
        let _ = fs::remove_file(&tmp);
    }
    result
}

fn date_string(year: i64) -> String {
    format!("{year:04}-06-15")
}

fn cover_picture(cover: &ArtworkData) -> Picture {
    Picture::unchecked(cover.data.clone())
        .pic_type(PictureType::CoverFront)
        .mime_type(MimeType::from_str(&cover.mime_type))
        .build()
}

// ---- ID3v2 (MP3) ----

const TPE2: &str = "TPE2";
const TCOM: &str = "TCOM";
const TDRC: &str = "TDRC";

fn id3_text(tag: &mut Id3v2Tag, id: &'static str, value: &str) {
    tag.insert(Frame::Text(TextInformationFrame::new(
        FrameId::Valid(id.into()),
        TextEncoding::UTF8,
        value.to_string(),
    )));
}

fn id3_remove(tag: &mut Id3v2Tag, id: &'static str) {
    tag.remove(&FrameId::Valid(id.into())).for_each(drop);
}

fn write_mpeg(file: &mut File, tags: &MetadataTags) -> Result<()> {
    let mpeg = MpegFile::read_from(file, ParseOptions::new()).map_err(lofty_err)?;
    let mut tag = mpeg.id3v2().cloned().unwrap_or_default();

    if tags.clear_album_tags {
        id3_remove(&mut tag, "TALB");
        id3_remove(&mut tag, "TCON");
        id3_remove(&mut tag, "TRCK");
        id3_remove(&mut tag, "APIC");
    }
    if let Some(v) = &tags.title {
        tag.set_title(v.clone());
    }
    if let Some(v) = &tags.artist {
        tag.set_artist(v.clone());
    }
    if let Some(v) = &tags.album_artist {
        id3_text(&mut tag, TPE2, v);
    }
    if let Some(v) = &tags.album {
        tag.set_album(v.clone());
    }
    if let Some(v) = &tags.genre {
        tag.set_genre(v.clone());
    }
    if let Some(year) = tags.year {
        id3_text(&mut tag, TDRC, &date_string(year));
    }
    if let Some(n) = tags.track_number {
        tag.set_track(n);
    }
    if let Some(n) = tags.track_total {
        tag.set_track_total(n);
    }
    if let Some(v) = &tags.producers {
        id3_text(&mut tag, TCOM, v);
    }
    if let Some(cover) = &tags.cover {
        id3_remove(&mut tag, "APIC");
        tag.insert_picture(cover_picture(cover));
    }

    file.rewind()?;
    tag.save_to(file, WriteOptions::default())
        .map_err(lofty_err)
}

// ---- MP4 ilst (M4A) ----

const AART: [u8; 4] = *b"aART";
const DAY: [u8; 4] = [0xA9, b'd', b'a', b'y'];
const WRT: [u8; 4] = [0xA9, b'w', b'r', b't'];
const ALB: [u8; 4] = [0xA9, b'a', b'l', b'b'];
const GEN: [u8; 4] = [0xA9, b'g', b'e', b'n'];
const GNRE: [u8; 4] = *b"gnre";
const TRKN: [u8; 4] = *b"trkn";

fn mp4_text(ilst: &mut Ilst, ident: [u8; 4], value: &str) {
    ilst.insert(Atom::new(
        AtomIdent::Fourcc(ident),
        AtomData::UTF8(value.to_string()),
    ));
}

fn mp4_remove(ilst: &mut Ilst, ident: [u8; 4]) {
    ilst.remove(&AtomIdent::Fourcc(ident)).for_each(drop);
}

fn write_mp4(file: &mut File, tags: &MetadataTags) -> Result<()> {
    let mp4 = Mp4File::read_from(file, ParseOptions::new()).map_err(lofty_err)?;
    let mut ilst = mp4.ilst().cloned().unwrap_or_default();

    if tags.clear_album_tags {
        mp4_remove(&mut ilst, ALB);
        mp4_remove(&mut ilst, GEN);
        mp4_remove(&mut ilst, GNRE);
        mp4_remove(&mut ilst, TRKN);
        ilst.remove_pictures();
    }
    if let Some(v) = &tags.title {
        ilst.set_title(v.clone());
    }
    if let Some(v) = &tags.artist {
        ilst.set_artist(v.clone());
    }
    if let Some(v) = &tags.album_artist {
        mp4_text(&mut ilst, AART, v);
    }
    if let Some(v) = &tags.album {
        ilst.set_album(v.clone());
    }
    if let Some(v) = &tags.genre {
        ilst.set_genre(v.clone());
    }
    if let Some(year) = tags.year {
        mp4_text(&mut ilst, DAY, &date_string(year));
    }
    if let Some(n) = tags.track_number {
        ilst.set_track(n);
    }
    if let Some(n) = tags.track_total {
        ilst.set_track_total(n);
    }
    if let Some(v) = &tags.producers {
        mp4_text(&mut ilst, WRT, v);
    }
    if let Some(cover) = &tags.cover {
        ilst.remove_pictures();
        ilst.insert_picture(cover_picture(cover));
    }

    file.rewind()?;
    ilst.save_to(file, WriteOptions::default())
        .map_err(lofty_err)
}

// ---- Vorbis comments (FLAC, OGG) ----

/// Applies the text fields to a Vorbis comment block. Pictures are handled by the
/// caller because FLAC keeps them in their own blocks.
fn edit_vorbis_text(vc: &mut VorbisComments, tags: &MetadataTags) {
    if tags.clear_album_tags {
        for key in ["ALBUM", "GENRE", "TRACKNUMBER", "TRACKTOTAL", "TOTALTRACKS"] {
            vc.remove(key).for_each(drop);
        }
    }
    let fields: [(&str, Option<String>); 9] = [
        ("TITLE", tags.title.clone()),
        ("ARTIST", tags.artist.clone()),
        ("ALBUMARTIST", tags.album_artist.clone()),
        ("ALBUM", tags.album.clone()),
        ("GENRE", tags.genre.clone()),
        ("DATE", tags.year.map(date_string)),
        ("TRACKNUMBER", tags.track_number.map(|n| n.to_string())),
        ("TRACKTOTAL", tags.track_total.map(|n| n.to_string())),
        ("PRODUCER", tags.producers.clone()),
    ];
    for (key, value) in fields {
        if let Some(value) = value {
            if key == "TRACKTOTAL" {
                vc.remove("TOTALTRACKS").for_each(drop);
            }
            vc.insert(key.to_string(), value);
        }
    }
}

fn write_flac(file: &mut File, tags: &MetadataTags) -> Result<()> {
    let mut flac = FlacFile::read_from(file, ParseOptions::new()).map_err(lofty_err)?;
    let mut vc = flac.vorbis_comments().cloned().unwrap_or_default();
    edit_vorbis_text(&mut vc, tags);

    // FLAC pictures live in PICTURE blocks (FlacFile) and, rarely, inside the comment.
    // Clearing or replacing the cover must empty both.
    if tags.clear_album_tags || tags.cover.is_some() {
        flac.remove_pictures();
        vc.remove_pictures();
    }
    if let Some(cover) = &tags.cover {
        let picture = cover_picture(cover);
        let info = PictureInformation::from_picture(&picture).unwrap_or_default();
        flac.insert_picture(picture, Some(info))
            .map_err(lofty_err)?;
    }
    flac.set_vorbis_comments(vc);

    file.rewind()?;
    flac.save_to(file, WriteOptions::default())
        .map_err(lofty_err)
}

fn write_ogg(file: &mut File, tags: &MetadataTags) -> Result<()> {
    let ty = Probe::new(&mut *file).guess_file_type()?.file_type();
    file.rewind()?;
    let mut vc = match ty {
        Some(FileType::Opus) => OpusFile::read_from(file, ParseOptions::new())
            .map_err(lofty_err)?
            .vorbis_comments()
            .clone(),
        Some(FileType::Vorbis) => VorbisFile::read_from(file, ParseOptions::new())
            .map_err(lofty_err)?
            .vorbis_comments()
            .clone(),
        Some(FileType::Speex) => SpeexFile::read_from(file, ParseOptions::new())
            .map_err(lofty_err)?
            .vorbis_comments()
            .clone(),
        _ => return Err(Error::msg("unsupported OGG stream")),
    };

    edit_vorbis_text(&mut vc, tags);
    if tags.clear_album_tags || tags.cover.is_some() {
        vc.remove_pictures();
    }
    if let Some(cover) = &tags.cover {
        let picture = cover_picture(cover);
        let info = PictureInformation::from_picture(&picture).unwrap_or_default();
        vc.insert_picture(picture, Some(info)).map_err(lofty_err)?;
    }

    file.rewind()?;
    vc.save_to(file, WriteOptions::default()).map_err(lofty_err)
}
