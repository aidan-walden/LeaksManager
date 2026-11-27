//! Saving files into uploads and removing them. Port of `electron/files.ts`,
//! with files entering by path instead of as base64 strings.

use std::path::Path;

use crate::error::Result;
use crate::paths::{new_upload_path, uploads_file_path};

/// Copies `source` into `uploads/{category}/` under a fresh unique name derived
/// from its filename, and returns the stored relpath. The category folder must
/// already exist (see [`crate::paths::ensure_data_dirs`]).
pub fn copy_into_uploads(static_path: &Path, category: &str, source: &Path) -> Result<String> {
    let filename = source
        .file_name()
        .map(|name| name.to_string_lossy().into_owned())
        .unwrap_or_default();
    let upload = new_upload_path(static_path, category, &filename)?;
    std::fs::copy(source, &upload.full_path)?;
    Ok(upload.rel_path)
}

/// Writes `data` into `uploads/{category}/` under a fresh unique name derived
/// from `filename`, and returns the stored relpath. Replaces `saveBase64`, for
/// data held in memory such as embedded artwork.
pub fn save_bytes(
    static_path: &Path,
    category: &str,
    filename: &str,
    data: &[u8],
) -> Result<String> {
    let upload = new_upload_path(static_path, category, filename)?;
    std::fs::write(&upload.full_path, data)?;
    Ok(upload.rel_path)
}

pub fn delete_file(static_path: &Path, rel_path: &str) -> Result<()> {
    std::fs::remove_file(uploads_file_path(static_path, rel_path)?)?;
    Ok(())
}

/// Best-effort delete; returns how many files were actually deleted.
pub fn cleanup_files<S: AsRef<str>>(static_path: &Path, rel_paths: &[S]) -> usize {
    rel_paths
        .iter()
        .filter(|rel_path| delete_file(static_path, rel_path.as_ref()).is_ok())
        .count()
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::paths::ensure_data_dirs;

    fn setup() -> tempfile::TempDir {
        let tmp = tempfile::tempdir().unwrap();
        ensure_data_dirs(tmp.path()).unwrap();
        tmp
    }

    #[test]
    fn files_copy_into_uploads_keeps_source() {
        let tmp = setup();
        let source = tmp.path().join("song.mp3");
        std::fs::write(&source, b"audio").unwrap();

        let rel = copy_into_uploads(tmp.path(), "songs", &source).unwrap();

        assert!(rel.starts_with("uploads/songs/"));
        assert!(rel.ends_with("-song.mp3"));
        assert_eq!(std::fs::read(tmp.path().join(&rel)).unwrap(), b"audio");
        assert!(source.exists());
    }

    #[test]
    fn files_copy_missing_source_fails() {
        let tmp = setup();
        assert!(copy_into_uploads(tmp.path(), "songs", &tmp.path().join("nope.mp3")).is_err());
    }

    #[test]
    fn files_save_bytes_writes_artwork() {
        let tmp = setup();
        let rel = save_bytes(tmp.path(), "artwork", "cover.jpg", &[1, 2, 3]).unwrap();
        assert!(rel.starts_with("uploads/artwork/") && rel.ends_with("-cover.jpg"));
        assert_eq!(std::fs::read(tmp.path().join(&rel)).unwrap(), vec![1, 2, 3]);
        assert!(save_bytes(tmp.path(), "artwork", "a/b.jpg", &[1]).is_err());
    }

    #[test]
    fn files_delete_file() {
        let tmp = setup();
        let rel = save_bytes(tmp.path(), "songs", "a.mp3", b"x").unwrap();
        delete_file(tmp.path(), &rel).unwrap();
        assert!(!tmp.path().join(&rel).exists());
        // Missing file is an error.
        assert!(delete_file(tmp.path(), &rel).is_err());
    }

    #[test]
    fn files_delete_refuses_outside_uploads() {
        let tmp = setup();
        let db = tmp.path().join("local.db");
        std::fs::write(&db, b"db").unwrap();
        assert!(delete_file(tmp.path(), "uploads/../local.db").is_err());
        assert!(delete_file(tmp.path(), "local.db").is_err());
        assert!(db.exists());
    }

    #[test]
    fn files_cleanup_counts_only_successes() {
        let tmp = setup();
        let db = tmp.path().join("local.db");
        std::fs::write(&db, b"db").unwrap();
        let a = save_bytes(tmp.path(), "songs", "a.mp3", b"x").unwrap();
        let b = save_bytes(tmp.path(), "artwork", "b.jpg", b"y").unwrap();

        let deleted = cleanup_files(
            tmp.path(),
            &[
                a.as_str(),
                "uploads/songs/missing.mp3",
                "uploads/../local.db",
                b.as_str(),
            ],
        );

        assert_eq!(deleted, 2);
        assert!(!tmp.path().join(&a).exists());
        assert!(!tmp.path().join(&b).exists());
        assert!(db.exists());
    }
}
