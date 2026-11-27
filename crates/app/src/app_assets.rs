//! The application's asset source: the kit's icons plus the compiled-in
//! default album image (design decision 8).

use std::borrow::Cow;

use gpui_kit::{AssetSource, Result, SharedString};

/// Embedded path of the default album image. `img(DEFAULT_ALBUM_IMAGE)`
/// loads it; see `components::artwork` for the usual helper.
pub const DEFAULT_ALBUM_IMAGE: &str = "images/default-album.png";

static DEFAULT_ALBUM_PNG: &[u8] = include_bytes!("../assets/default-album.png");

pub struct AppAssets;

impl AssetSource for AppAssets {
    fn load(&self, path: &str) -> Result<Option<Cow<'static, [u8]>>> {
        if path == DEFAULT_ALBUM_IMAGE {
            return Ok(Some(Cow::Borrowed(DEFAULT_ALBUM_PNG)));
        }
        gpui_kit::assets::Assets.load(path)
    }

    fn list(&self, path: &str) -> Result<Vec<SharedString>> {
        let mut items = gpui_kit::assets::Assets.list(path)?;
        if DEFAULT_ALBUM_IMAGE.starts_with(path) {
            items.push(DEFAULT_ALBUM_IMAGE.into());
        }
        Ok(items)
    }
}
