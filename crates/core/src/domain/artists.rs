//! Artists and artist-string parsing. Port of `electron/domain/artists.ts`.

use std::sync::LazyLock;

use regex::Regex;
use rusqlite::{Connection, OptionalExtension, params};

use super::models::{Artist, CreateArtistInput};
use super::rows::{ARTIST_COLS, now, row_to_artist};
use crate::error::Result;

static ARTIST_DELIMITERS: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"(?i)[,&;]|\s+feat\.?\s+|\s+ft\.?\s+|\s+featuring\s+")
        .expect("artist delimiter regex")
});

/// Splits an artist string by common delimiters, trims, and dedupes
/// (case-sensitive) while preserving order.
pub fn parse_artists(artist_string: Option<&str>) -> Vec<String> {
    let Some(artist_string) = artist_string.filter(|s| !s.trim().is_empty()) else {
        return Vec::new();
    };
    let mut result: Vec<String> = Vec::new();
    for part in ARTIST_DELIMITERS.split(artist_string) {
        let trimmed = part.trim();
        if !trimmed.is_empty() && !result.iter().any(|seen| seen == trimmed) {
            result.push(trimmed.to_string());
        }
    }
    result
}

pub fn create_artist(db: &Connection, input: &CreateArtistInput) -> Result<Artist> {
    let ts = now();
    db.execute(
        "INSERT INTO artists (name, career_start_year, career_end_year, created_at, updated_at) VALUES (?, ?, ?, ?, ?)",
        params![input.name, input.career_start_year, input.career_end_year, ts, ts],
    )?;
    Ok(Artist {
        id: db.last_insert_rowid(),
        name: input.name.clone(),
        image: None,
        career_start_year: input.career_start_year,
        career_end_year: input.career_end_year,
        created_at: ts,
        updated_at: ts,
    })
}

pub fn get_artists(db: &Connection) -> Result<Vec<Artist>> {
    let mut stmt = db.prepare(&format!("SELECT {ARTIST_COLS} FROM artists"))?;
    let artists = stmt
        .query_map([], row_to_artist)?
        .collect::<rusqlite::Result<Vec<_>>>()?;
    Ok(artists)
}

pub fn find_artist_by_name(db: &Connection, name: &str) -> Result<Option<Artist>> {
    Ok(db
        .query_row(
            &format!("SELECT {ARTIST_COLS} FROM artists WHERE LOWER(name) = LOWER(?)"),
            [name],
            row_to_artist,
        )
        .optional()?)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::db;

    fn v(items: &[&str]) -> Vec<String> {
        items.iter().map(|s| s.to_string()).collect()
    }

    // Parity mirror of backend/utils.go ParseArtists (SC-006). Same delimiter
    // set, order-preserving dedupe, empty handling.

    #[test]
    fn parse_artists_splits_common_collaboration_delimiters_and_preserves_order() {
        assert_eq!(
            parse_artists(Some("Kanye West feat. Jay-Z & Rihanna")),
            v(&["Kanye West", "Jay-Z", "Rihanna"])
        );
    }

    #[test]
    fn parse_artists_splits_on_comma_ampersand_and_semicolon() {
        assert_eq!(parse_artists(Some("A, B & C; D")), v(&["A", "B", "C", "D"]));
    }

    #[test]
    fn parse_artists_handles_ft_ft_featuring_variants() {
        assert_eq!(parse_artists(Some("A ft. B")), v(&["A", "B"]));
        assert_eq!(parse_artists(Some("A ft B")), v(&["A", "B"]));
        assert_eq!(parse_artists(Some("A featuring B")), v(&["A", "B"]));
        assert_eq!(parse_artists(Some("A feat B")), v(&["A", "B"]));
    }

    #[test]
    fn parse_artists_deduplicates_case_sensitively_while_preserving_order() {
        assert_eq!(
            parse_artists(Some("Drake, Drake & Future")),
            v(&["Drake", "Future"])
        );
        // case-sensitive: different casing is NOT deduped
        assert_eq!(parse_artists(Some("Drake, drake")), v(&["Drake", "drake"]));
    }

    #[test]
    fn parse_artists_returns_an_empty_array_for_empty_whitespace_null_input() {
        assert_eq!(parse_artists(Some("")), Vec::<String>::new());
        assert_eq!(parse_artists(Some("   ")), Vec::<String>::new());
        assert_eq!(parse_artists(None), Vec::<String>::new());
    }

    fn setup() -> Connection {
        let conn = db::open_in_memory().unwrap();
        db::migrate(&conn).unwrap();
        conn
    }

    #[test]
    fn artists_create_list_and_find() {
        let conn = setup();
        let created = create_artist(
            &conn,
            &CreateArtistInput {
                name: "Keef".into(),
                career_start_year: Some(2011),
                career_end_year: None,
            },
        )
        .unwrap();
        assert_eq!(created.image, None);
        assert_eq!(created.career_start_year, Some(2011));

        assert_eq!(get_artists(&conn).unwrap(), vec![created.clone()]);
        assert_eq!(
            find_artist_by_name(&conn, "KEEF").unwrap(),
            Some(created.clone())
        );
        assert_eq!(find_artist_by_name(&conn, "Nobody").unwrap(), None);
    }

    #[test]
    fn artists_find_matches_non_ascii_case_insensitively() {
        let conn = setup();
        let emile = create_artist(
            &conn,
            &CreateArtistInput {
                name: "Émile".into(),
                ..Default::default()
            },
        )
        .unwrap();
        assert_eq!(find_artist_by_name(&conn, "ÉMILE").unwrap(), Some(emile));
    }
}
