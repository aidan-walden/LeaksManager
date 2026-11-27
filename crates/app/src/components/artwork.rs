//! Images from stored paths (design decision 8): a stored relative path
//! (`uploads/artwork/...`) is resolved through the uploads guard and loaded
//! from disk; a missing, refused or broken path shows the compiled-in default
//! album image.

use std::path::PathBuf;

use gpui_kit::*;
use leaks_core::library::Library;

use crate::app_assets::DEFAULT_ALBUM_IMAGE;

/// Resolves a stored relative path through the uploads guard. `None` for an
/// empty or refused path.
pub fn resolve_upload(library: &Library, rel_path: Option<&str>) -> Option<PathBuf> {
    let rel_path = rel_path.filter(|p| !p.trim().is_empty())?;
    library.upload_file_path(rel_path).ok()
}

/// The default album image.
pub fn default_album_img() -> Img {
    img(DEFAULT_ALBUM_IMAGE).object_fit(ObjectFit::Cover)
}

/// An image for a stored artwork path, falling back to the default album
/// image. Size it like any element: `artwork_img(lib, path).size(px(224.))`.
///
/// Note: GPUI caches images by path. After overwriting a file in place, call
/// `ImageSource::from(path).remove_asset(cx)`; new uploads get new paths.
pub fn artwork_img(library: &Library, rel_path: Option<&str>) -> Img {
    match resolve_upload(library, rel_path) {
        Some(path) => img(path)
            .object_fit(ObjectFit::Cover)
            .with_fallback(|| default_album_img().size_full().into_any_element()),
        None => default_album_img(),
    }
}

/// [`artwork_img`] for a filesystem path (e.g. a just-picked file preview).
pub fn file_img(path: PathBuf) -> Img {
    img(path)
        .object_fit(ObjectFit::Cover)
        .with_fallback(|| default_album_img().size_full().into_any_element())
}
