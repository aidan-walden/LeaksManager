//! Artist mapping dialog helpers. Port of
//! `svelte/src/lib/components/artist-mapping.ts`.
//!
//! The dialog's select values are strings: `"CREATE_NEW"` or an artist id.
//! [`coerce_artist_mapping`] turns them back into typed targets for
//! [`crate::import_flow::ImportFlow::map_artists`].

use std::collections::HashMap;
use std::fmt;

use leaks_core::domain::models::ArtistMappingTarget;

/// The select value meaning "create a new artist".
pub const CREATE_NEW: &str = "CREATE_NEW";

/// A select value that is neither `CREATE_NEW` nor a positive artist id.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct InvalidArtistMapping {
    pub artist_name: String,
}

impl fmt::Display for InvalidArtistMapping {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "invalid artist mapping for \"{}\"", self.artist_name)
    }
}

impl std::error::Error for InvalidArtistMapping {}

/// Initial select state: every unmapped artist defaults to `CREATE_NEW`.
pub fn create_artist_selection_state(unmapped_artists: &[String]) -> HashMap<String, String> {
    unmapped_artists
        .iter()
        .map(|artist| (artist.clone(), CREATE_NEW.to_string()))
        .collect()
}

/// Convert select values back into typed mapping targets.
pub fn coerce_artist_mapping(
    selection: &HashMap<String, String>,
) -> Result<HashMap<String, ArtistMappingTarget>, InvalidArtistMapping> {
    selection
        .iter()
        .map(|(artist_name, selected_value)| {
            if selected_value == CREATE_NEW {
                return Ok((artist_name.clone(), ArtistMappingTarget::CreateNew));
            }

            match selected_value.trim().parse::<i64>() {
                Ok(artist_id) if artist_id > 0 => Ok((
                    artist_name.clone(),
                    ArtistMappingTarget::Existing(artist_id),
                )),
                _ => Err(InvalidArtistMapping {
                    artist_name: artist_name.clone(),
                }),
            }
        })
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn selection(pairs: &[(&str, &str)]) -> HashMap<String, String> {
        pairs
            .iter()
            .map(|(k, v)| (k.to_string(), v.to_string()))
            .collect()
    }

    #[test]
    fn initializes_select_state_with_create_new_markers() {
        assert_eq!(
            create_artist_selection_state(&["Artist".to_string(), "Guest".to_string()]),
            selection(&[("Artist", "CREATE_NEW"), ("Guest", "CREATE_NEW")])
        );
    }

    #[test]
    fn coerces_numeric_select_values_back_to_typed_ids() {
        assert_eq!(
            coerce_artist_mapping(&selection(&[("Artist", "12"), ("Guest", "CREATE_NEW")])),
            Ok(HashMap::from([
                ("Artist".to_string(), ArtistMappingTarget::Existing(12)),
                ("Guest".to_string(), ArtistMappingTarget::CreateNew),
            ]))
        );
    }

    #[test]
    fn rejects_invalid_select_values_instead_of_leaking_strings() {
        let error = coerce_artist_mapping(&selection(&[("Artist", "abc")])).unwrap_err();
        assert!(error.to_string().contains("invalid artist mapping"));
    }
}
