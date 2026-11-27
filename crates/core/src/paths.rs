//! Upload-path traversal guards and data-directory resolution. Port of
//! `electron/paths.ts`.
//!
//! Trust boundary: keep every guard. Stored relpaths use forward slashes
//! (e.g. `uploads/songs/123-foo.mp3`); they are normalized with POSIX rules and
//! resolved to full paths with the native path type.

use std::ffi::OsString;
use std::path::{Component, Path, PathBuf};

use crate::error::{Error, Result};

pub const UPLOADS_ROOT: &str = "uploads";
pub const DB_FILENAME: &str = "local.db";
pub const DATA_DIR_ENV: &str = "LEAKS_MANAGER_DATA_DIR";
pub const APP_DIR_NAME: &str = "leaks-manager";

/// Port of Node's `path.posix.normalize`: collapses repeated slashes, resolves
/// `.` and `..` lexically, keeps a leading `/` and a trailing `/`, and returns
/// `.` for an empty result.
fn posix_normalize(path: &str) -> String {
    if path.is_empty() {
        return ".".to_string();
    }
    let is_absolute = path.starts_with('/');
    let trailing_slash = path.ends_with('/');

    let mut segments: Vec<&str> = Vec::new();
    for segment in path.split('/') {
        match segment {
            "" | "." => {}
            ".." => {
                if segments.last().is_some_and(|last| *last != "..") {
                    segments.pop();
                } else if !is_absolute {
                    segments.push("..");
                }
            }
            other => segments.push(other),
        }
    }

    let mut out = segments.join("/");
    if out.is_empty() && !is_absolute {
        out.push('.');
    }
    if !out.is_empty() && trailing_slash {
        out.push('/');
    }
    if is_absolute { format!("/{out}") } else { out }
}

/// `JSON.stringify` of a string, used verbatim in one error message.
fn json_string(s: &str) -> String {
    let mut out = String::with_capacity(s.len() + 2);
    out.push('"');
    for c in s.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\u{8}' => out.push_str("\\b"),
            '\u{c}' => out.push_str("\\f"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if (c as u32) < 0x20 => out.push_str(&format!("\\u{:04x}", c as u32)),
            c => out.push(c),
        }
    }
    out.push('"');
    out
}

/// Port of Node's `path.resolve(base, rel)`: makes the path absolute against the
/// current directory and removes `.` and `..` lexically. The file need not exist.
fn resolve(path: &Path) -> PathBuf {
    let absolute = std::path::absolute(path).unwrap_or_else(|_| path.to_path_buf());
    let mut out = PathBuf::new();
    for component in absolute.components() {
        match component {
            Component::CurDir => {}
            Component::ParentDir => {
                out.pop();
            }
            other => out.push(other.as_os_str()),
        }
    }
    out
}

/// Keeps upload paths relative to the data directory. Accepts a leading slash
/// for backward compatibility (legacy stored values).
pub fn normalize_upload_rel_path(rel_path: &str) -> Result<String> {
    let cleaned = posix_normalize(&rel_path.trim().replace('\\', "/"));
    let cleaned = cleaned.trim_start_matches('/').to_string();

    if cleaned.is_empty() || cleaned == "." {
        return Err(Error::msg("empty upload path"));
    }
    // Unreachable after the leading-slash strip above; kept to mirror the TS guard.
    if cleaned.starts_with('/') {
        return Err(Error::msg(format!(
            "absolute upload path not allowed: {rel_path}"
        )));
    }
    if cleaned == ".." || cleaned.starts_with("../") {
        return Err(Error::msg(format!(
            "path traversal not allowed: {rel_path}"
        )));
    }

    Ok(cleaned)
}

pub fn normalize_uploads_root_rel_path(rel_path: &str) -> Result<String> {
    let cleaned = normalize_upload_rel_path(rel_path)?;
    if cleaned != UPLOADS_ROOT && !cleaned.starts_with(&format!("{UPLOADS_ROOT}/")) {
        return Err(Error::msg(format!(
            "path outside uploads root not allowed: {rel_path}"
        )));
    }
    Ok(cleaned)
}

pub fn normalize_upload_filename(filename: &str) -> Result<String> {
    let trimmed = filename.trim();
    if trimmed.is_empty() {
        return Err(Error::msg("empty upload filename"));
    }
    if trimmed.contains('\0') {
        return Err(Error::msg(format!(
            "invalid upload filename: {}",
            json_string(filename)
        )));
    }
    if trimmed.contains(['/', '\\']) {
        return Err(Error::msg(format!(
            "upload filename must not contain path separators: {filename}"
        )));
    }
    let cleaned = posix_normalize(trimmed);
    if cleaned == "." || cleaned == ".." {
        return Err(Error::msg(format!("invalid upload filename: {filename}")));
    }
    Ok(cleaned)
}

pub fn static_file_path(static_path: &Path, rel_path: &str) -> Result<PathBuf> {
    let cleaned = normalize_upload_rel_path(rel_path)?;
    Ok(resolve(&static_path.join(cleaned)))
}

pub fn uploads_file_path(static_path: &Path, rel_path: &str) -> Result<PathBuf> {
    let cleaned = normalize_uploads_root_rel_path(rel_path)?;
    static_file_path(static_path, &cleaned)
}

/// A generated upload location: `rel_path` is stored in the database,
/// `full_path` is where the file is written.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct UploadPath {
    pub rel_path: String,
    pub full_path: PathBuf,
}

fn now_millis() -> u128 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_millis())
        .unwrap_or(0)
}

/// Generates a unique relpath under `uploads/{category}/` and its resolved full
/// path. The timestamp alone is only millisecond-granular, so a bulk import of
/// two identically-named files saved in the same millisecond would collide and
/// silently overwrite; a random token makes the generated name collision-free.
pub fn new_upload_path(static_path: &Path, category: &str, filename: &str) -> Result<UploadPath> {
    let safe_filename = normalize_upload_filename(filename)?;
    let mut bytes = [0u8; 6];
    rand::fill(&mut bytes[..]);
    let token: String = bytes.iter().map(|b| format!("{b:02x}")).collect();
    let rel_path = normalize_uploads_root_rel_path(&posix_normalize(&format!(
        "{UPLOADS_ROOT}/{category}/{}-{token}-{safe_filename}",
        now_millis()
    )))?;
    let full_path = uploads_file_path(static_path, &rel_path)?;
    Ok(UploadPath {
        rel_path,
        full_path,
    })
}

/// Belt-and-suspenders: confirm a resolved full path stays under
/// `static_path/uploads`.
pub fn is_under_uploads(static_path: &Path, full_path: &Path) -> bool {
    let root = resolve(&static_path.join(UPLOADS_ROOT));
    let rel = resolve(full_path);
    rel.starts_with(&root)
}

/// Resolves the data directory: `LEAKS_MANAGER_DATA_DIR` if set and non-empty;
/// else `dev-data/` at the workspace root in a debug build; else the platform
/// data directory plus `leaks-manager`.
pub fn resolve_data_dir() -> Result<PathBuf> {
    resolve_data_dir_from(
        std::env::var_os(DATA_DIR_ENV),
        cfg!(debug_assertions),
        dirs::data_dir(),
    )
}

/// Testable core of [`resolve_data_dir`]; takes the environment value, the
/// build kind and the platform data directory as inputs.
pub fn resolve_data_dir_from(
    env_value: Option<OsString>,
    debug_build: bool,
    platform_data_dir: Option<PathBuf>,
) -> Result<PathBuf> {
    if let Some(value) = env_value.filter(|v| !v.is_empty()) {
        return Ok(PathBuf::from(value));
    }
    if debug_build {
        return Ok(resolve(
            &Path::new(env!("CARGO_MANIFEST_DIR")).join("../../dev-data"),
        ));
    }
    platform_data_dir
        .map(|dir| dir.join(APP_DIR_NAME))
        .ok_or_else(|| Error::msg("could not determine the platform data directory"))
}

/// Path of the SQLite database inside a data directory.
pub fn db_path(data_dir: &Path) -> PathBuf {
    data_dir.join(DB_FILENAME)
}

/// Creates the data directory with its `uploads/songs` and `uploads/artwork`
/// folders, if missing.
pub fn ensure_data_dirs(data_dir: &Path) -> Result<()> {
    for category in ["songs", "artwork"] {
        std::fs::create_dir_all(data_dir.join(UPLOADS_ROOT).join(category))?;
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn err(r: Result<String>) -> String {
        r.unwrap_err().to_string()
    }

    #[test]
    fn paths_posix_normalize_matches_node() {
        for (input, expected) in [
            ("", "."),
            (".", "."),
            ("./", "./"),
            ("a/..", "."),
            ("a/../", "./"),
            ("/../x", "/x"),
            ("a//b", "a/b"),
            ("uploads/", "uploads/"),
            ("..\\x", "..\\x"),
            ("uploads/../local.db", "local.db"),
            ("//a", "/a"),
            ("/", "/"),
            ("a/./b/", "a/b/"),
            ("../", "../"),
            ("uploads/./songs/../a", "uploads/a"),
        ] {
            assert_eq!(posix_normalize(input), expected, "input {input:?}");
        }
    }

    #[test]
    fn paths_rel_path_accepts_and_cleans() {
        assert_eq!(
            normalize_upload_rel_path("uploads/songs/a.mp3").unwrap(),
            "uploads/songs/a.mp3"
        );
        assert_eq!(
            normalize_upload_rel_path("  uploads\\songs\\a.mp3 ").unwrap(),
            "uploads/songs/a.mp3"
        );
        assert_eq!(
            normalize_upload_rel_path("uploads/./songs//a.mp3").unwrap(),
            "uploads/songs/a.mp3"
        );
    }

    #[test]
    fn paths_rel_path_tolerates_leading_slash() {
        assert_eq!(
            normalize_upload_rel_path("/uploads/songs/a.mp3").unwrap(),
            "uploads/songs/a.mp3"
        );
        assert_eq!(
            normalize_uploads_root_rel_path("//uploads/songs/a.mp3").unwrap(),
            "uploads/songs/a.mp3"
        );
        let dir = Path::new("/data");
        assert_eq!(
            uploads_file_path(dir, "/uploads/songs/a.mp3").unwrap(),
            PathBuf::from("/data/uploads/songs/a.mp3")
        );
    }

    #[test]
    fn paths_rel_path_rejects_empty() {
        for input in ["", "   ", ".", "/", "a/..", "./."] {
            assert_eq!(
                err(normalize_upload_rel_path(input)),
                "empty upload path",
                "input {input:?}"
            );
        }
    }

    #[test]
    fn paths_rel_path_rejects_traversal() {
        for input in ["..", "../x", "a/../../x", "..\\x", "../"] {
            assert_eq!(
                err(normalize_upload_rel_path(input)),
                format!("path traversal not allowed: {input}")
            );
        }
    }

    #[test]
    fn paths_rel_path_absolute_is_stripped_not_rejected() {
        // The TS absolute-path guard cannot fire: leading slashes are stripped
        // first, and normalization removes `..` above the root.
        assert_eq!(normalize_upload_rel_path("/../x").unwrap(), "x");
    }

    #[test]
    fn paths_uploads_root_rejects_outside() {
        for input in [
            "uploads/../local.db",
            "local.db",
            "uploadsx/a",
            "songs/a.mp3",
        ] {
            assert_eq!(
                err(normalize_uploads_root_rel_path(input)),
                format!("path outside uploads root not allowed: {input}")
            );
        }
        assert_eq!(
            normalize_uploads_root_rel_path("uploads").unwrap(),
            "uploads"
        );
        assert_eq!(
            err(normalize_uploads_root_rel_path("../uploads/a")),
            "path traversal not allowed: ../uploads/a"
        );
        assert!(uploads_file_path(Path::new("/data"), "uploads/../local.db").is_err());
    }

    #[test]
    fn paths_filename_validation() {
        assert_eq!(normalize_upload_filename(" song.mp3 ").unwrap(), "song.mp3");
        assert_eq!(err(normalize_upload_filename("")), "empty upload filename");
        assert_eq!(
            err(normalize_upload_filename("  ")),
            "empty upload filename"
        );
        assert_eq!(
            err(normalize_upload_filename("a\0b")),
            "invalid upload filename: \"a\\u0000b\""
        );
        assert_eq!(
            err(normalize_upload_filename("a/b.mp3")),
            "upload filename must not contain path separators: a/b.mp3"
        );
        assert_eq!(
            err(normalize_upload_filename("a\\b.mp3")),
            "upload filename must not contain path separators: a\\b.mp3"
        );
        assert_eq!(
            err(normalize_upload_filename(".")),
            "invalid upload filename: ."
        );
        assert_eq!(
            err(normalize_upload_filename(" .. ")),
            "invalid upload filename:  .. "
        );
    }

    #[test]
    fn paths_new_upload_path_shape() {
        let dir = Path::new("/data");
        let a = new_upload_path(dir, "songs", "song.mp3").unwrap();
        let b = new_upload_path(dir, "songs", "song.mp3").unwrap();
        assert_ne!(a.rel_path, b.rel_path);

        let name = a.rel_path.strip_prefix("uploads/songs/").unwrap();
        let mut parts = name.splitn(3, '-');
        let millis = parts.next().unwrap();
        let token = parts.next().unwrap();
        assert_eq!(parts.next().unwrap(), "song.mp3");
        assert!(millis.len() >= 13 && millis.chars().all(|c| c.is_ascii_digit()));
        assert_eq!(token.len(), 12);
        assert!(token.chars().all(|c| c.is_ascii_hexdigit()));
        assert_eq!(a.full_path, dir.join(&a.rel_path));
    }

    #[test]
    fn paths_new_upload_path_rejects() {
        let dir = Path::new("/data");
        assert_eq!(
            new_upload_path(dir, "songs", "a/b.mp3")
                .unwrap_err()
                .to_string(),
            "upload filename must not contain path separators: a/b.mp3"
        );
        assert!(new_upload_path(dir, "../..", "a.mp3").is_err());
    }

    #[test]
    fn paths_is_under_uploads() {
        let dir = Path::new("/data");
        assert!(is_under_uploads(dir, Path::new("/data/uploads")));
        assert!(is_under_uploads(
            dir,
            Path::new("/data/uploads/songs/a.mp3")
        ));
        assert!(!is_under_uploads(
            dir,
            Path::new("/data/uploads/../local.db")
        ));
        assert!(!is_under_uploads(dir, Path::new("/data/uploads-evil/x")));
        assert!(!is_under_uploads(dir, Path::new("/data/local.db")));
    }

    #[test]
    fn paths_data_dir_env_wins() {
        let got = resolve_data_dir_from(
            Some("/custom/dir".into()),
            true,
            Some(PathBuf::from("/platform")),
        )
        .unwrap();
        assert_eq!(got, PathBuf::from("/custom/dir"));
    }

    #[test]
    fn paths_data_dir_debug_uses_workspace_dev_data() {
        let got = resolve_data_dir_from(None, true, Some(PathBuf::from("/platform"))).unwrap();
        let workspace = resolve(&Path::new(env!("CARGO_MANIFEST_DIR")).join("../.."));
        assert_eq!(got, workspace.join("dev-data"));
        assert!(workspace.join("Cargo.toml").exists());
        // An empty variable counts as unset.
        let empty = resolve_data_dir_from(Some("".into()), true, None).unwrap();
        assert_eq!(empty, got);
    }

    #[test]
    fn paths_data_dir_release_uses_platform_dir() {
        let got = resolve_data_dir_from(None, false, Some(PathBuf::from("/platform"))).unwrap();
        assert_eq!(got, PathBuf::from("/platform/leaks-manager"));
        assert_eq!(
            resolve_data_dir_from(None, false, None)
                .unwrap_err()
                .to_string(),
            "could not determine the platform data directory"
        );
    }

    #[test]
    fn paths_ensure_data_dirs_creates_upload_folders() {
        let tmp = tempfile::tempdir().unwrap();
        let data = tmp.path().join("fresh");
        ensure_data_dirs(&data).unwrap();
        assert!(data.join("uploads/songs").is_dir());
        assert!(data.join("uploads/artwork").is_dir());
        ensure_data_dirs(&data).unwrap();
        assert_eq!(db_path(&data), data.join("local.db"));
    }
}
