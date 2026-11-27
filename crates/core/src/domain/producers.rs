//! Producers, aliases and filename matching. Port of `electron/domain/producers.ts`.

use std::collections::{BTreeSet, HashSet};
use std::path::Path;
use std::sync::{LazyLock, Mutex};

use regex::Regex;
use rusqlite::{Connection, OptionalExtension, params};

use super::models::{
    AliasInput, BatchResult, CreateProducerInput, Producer, ProducerAlias,
    ProducerAliasWithArtists, ProducerWithAliases, UpdateProducerInput,
};
use super::rows::{now, row_to_producer};
use super::tags::{TagWriteOptions, write_songs_metadata};
use crate::error::{Error, Result};

/// A flat producer-matching term: a producer name or one of its aliases.
/// `alias_artist_ids` is `None` or empty for names and unrestricted aliases.
#[derive(Debug, Clone, PartialEq, Eq, Default)]
pub struct Pattern {
    pub term: String,
    pub producer_id: i64,
    pub alias_artist_ids: Option<Vec<i64>>,
}

/// JS `/\.[^/.]+$/`: the trailing extension.
static EXTENSION: LazyLock<Regex> =
    LazyLock::new(|| Regex::new(r"\.[^/.]+$").expect("extension regex"));

/// Alias uniqueness (case-insensitive) across all producers, except the one being edited.
fn assert_aliases_unique(
    tx: &Connection,
    aliases: &[AliasInput],
    exclude_producer_id: Option<i64>,
) -> Result<()> {
    let mut dupe = tx.prepare(
        "SELECT COUNT(*) AS c FROM producer_aliases WHERE LOWER(alias) = LOWER(?) AND producer_id IS NOT ?",
    )?;
    for alias in aliases {
        let c: i64 = dupe.query_row(params![alias.name, exclude_producer_id], |r| r.get(0))?;
        if c > 0 {
            return Err(Error::msg(format!(
                "alias \"{}\" already exists for another producer",
                alias.name
            )));
        }
    }
    Ok(())
}

fn insert_aliases(
    tx: &Connection,
    producer_id: i64,
    aliases: &[AliasInput],
    ts: i64,
) -> Result<()> {
    let mut ins_alias = tx.prepare(
        "INSERT INTO producer_aliases (producer_id, alias, created_at) VALUES (?, ?, ?)",
    )?;
    let mut ins_alias_artist = tx.prepare(
        "INSERT INTO producer_alias_artists (alias_id, artist_id, created_at) VALUES (?, ?, ?)",
    )?;
    for alias in aliases {
        ins_alias.execute(params![producer_id, alias.name, ts])?;
        let alias_id = tx.last_insert_rowid();
        for artist_id in &alias.artist_ids {
            ins_alias_artist.execute(params![alias_id, artist_id, ts])?;
        }
    }
    Ok(())
}

pub fn create_producer_with_aliases(
    db: &Connection,
    input: &CreateProducerInput,
) -> Result<Producer> {
    let ts = now();
    let tx = db.unchecked_transaction()?;
    assert_aliases_unique(&tx, &input.aliases, None)?;

    tx.execute(
        "INSERT INTO producers (name, created_at, updated_at) VALUES (?, ?, ?)",
        params![input.name, ts, ts],
    )?;
    let producer_id = tx.last_insert_rowid();

    insert_aliases(&tx, producer_id, &input.aliases, ts)?;
    tx.commit()?;

    Ok(Producer {
        id: producer_id,
        name: input.name.clone(),
        created_at: ts,
        updated_at: ts,
    })
}

/// Updates the name and replaces the whole alias list.
///
/// The caller is responsible for re-tagging the producer's songs afterwards
/// (the Electron renderer calls `WriteProducerMetadata` after this): see
/// [`write_producer_metadata`].
pub fn update_producer_with_aliases(
    db: &Connection,
    input: &UpdateProducerInput,
) -> Result<Producer> {
    let ts = now();
    let tx = db.unchecked_transaction()?;
    let existing: Option<Option<i64>> = tx
        .query_row(
            "SELECT created_at FROM producers WHERE id = ?",
            [input.id],
            |r| r.get(0),
        )
        .optional()?;
    let Some(created_at) = existing else {
        return Err(Error::msg(format!("producer {} not found", input.id)));
    };

    assert_aliases_unique(&tx, &input.aliases, Some(input.id))?;

    tx.execute(
        "UPDATE producers SET name = ?, updated_at = ? WHERE id = ?",
        params![input.name, ts, input.id],
    )?;

    // Replace existing aliases; their artist restrictions go with them via ON DELETE CASCADE.
    tx.execute(
        "DELETE FROM producer_aliases WHERE producer_id = ?",
        [input.id],
    )?;
    insert_aliases(&tx, input.id, &input.aliases, ts)?;
    tx.commit()?;

    Ok(Producer {
        id: input.id,
        name: input.name.clone(),
        // TS returns the raw column (possibly null); the model has no null, so 0.
        created_at: created_at.unwrap_or(0),
        updated_at: ts,
    })
}

pub fn delete_producer(db: &Connection, producer_id: i64) -> Result<()> {
    db.execute("DELETE FROM producers WHERE id = ?", [producer_id])?;
    Ok(())
}

pub fn get_producers_with_aliases(db: &Connection) -> Result<Vec<ProducerWithAliases>> {
    let mut stmt = db.prepare("SELECT id, name, created_at, updated_at FROM producers")?;
    let producers = stmt
        .query_map([], row_to_producer)?
        .collect::<rusqlite::Result<Vec<_>>>()?;
    producers
        .into_iter()
        .map(|producer| {
            let aliases = get_aliases_for_producer(db, producer.id)?;
            Ok(ProducerWithAliases { producer, aliases })
        })
        .collect()
}

fn get_aliases_for_producer(
    db: &Connection,
    producer_id: i64,
) -> Result<Vec<ProducerAliasWithArtists>> {
    let mut stmt = db.prepare(
        "SELECT id, producer_id, alias, created_at FROM producer_aliases WHERE producer_id = ?",
    )?;
    let aliases = stmt
        .query_map([producer_id], |r| {
            Ok(ProducerAlias {
                id: r.get("id")?,
                producer_id: r.get("producer_id")?,
                alias: r.get("alias")?,
                created_at: r.get::<_, Option<i64>>("created_at")?.unwrap_or(0),
            })
        })?
        .collect::<rusqlite::Result<Vec<_>>>()?;

    let mut artists =
        db.prepare("SELECT artist_id FROM producer_alias_artists WHERE alias_id = ?")?;
    aliases
        .into_iter()
        .map(|alias| {
            let artist_ids = artists
                .query_map([alias.id], |r| r.get::<_, i64>("artist_id"))?
                .collect::<rusqlite::Result<Vec<_>>>()?;
            Ok(ProducerAliasWithArtists { alias, artist_ids })
        })
        .collect()
}

/// Loads all producer-matching patterns in one query (no N+1). Each producer
/// contributes one name row + one row per alias; artist restrictions via GROUP_CONCAT.
pub fn load_producer_patterns(db: &Connection) -> Result<Vec<Pattern>> {
    let mut stmt = db.prepare(
        "SELECT p.id AS producer_id, p.name, pa.alias, GROUP_CONCAT(paa.artist_id) AS artist_ids
			 FROM producers p
			 LEFT JOIN producer_aliases pa ON pa.producer_id = p.id
			 LEFT JOIN producer_alias_artists paa ON paa.alias_id = pa.id
			 GROUP BY p.id, pa.id",
    )?;
    let rows = stmt
        .query_map([], |r| {
            Ok((
                r.get::<_, i64>("producer_id")?,
                r.get::<_, String>("name")?,
                r.get::<_, Option<String>>("alias")?,
                r.get::<_, Option<String>>("artist_ids")?,
            ))
        })?
        .collect::<rusqlite::Result<Vec<_>>>()?;

    let mut seen_name = HashSet::new();
    let mut patterns = Vec::new();
    for (producer_id, name, alias, artist_ids) in rows {
        if seen_name.insert(producer_id) {
            patterns.push(Pattern {
                term: name.to_lowercase(),
                producer_id,
                alias_artist_ids: None,
            });
        }
        if let Some(alias) = alias {
            let ids = match artist_ids.filter(|s| !s.is_empty()) {
                // JS `.map(Number)`; ids come from an INTEGER column, so parsing succeeds.
                Some(s) => s.split(',').filter_map(|id| id.parse().ok()).collect(),
                None => Vec::new(),
            };
            patterns.push(Pattern {
                term: alias.to_lowercase(),
                producer_id,
                alias_artist_ids: Some(ids),
            });
        }
    }
    Ok(patterns)
}

/// Pure matching algorithm: word-boundary scan then substring fallback, longest
/// term first, artist-restriction filter, range-tracking to avoid overlaps.
///
/// The word boundary is ASCII (`(?-u:\b)`) to match JavaScript's `\b`, which
/// treats only `[A-Za-z0-9_]` as word characters. Ranges are byte offsets
/// here (UTF-16 offsets in JS); overlap checks are equivalent either way.
pub fn match_patterns(filename: &str, patterns: &[Pattern], song_artist_ids: &[i64]) -> Vec<i64> {
    let lower = filename.to_lowercase();
    let name_without_ext = EXTENSION.replace(&lower, "");

    let is_artist_context_valid = |alias_artist_ids: &Option<Vec<i64>>| match alias_artist_ids {
        Some(ids) if !ids.is_empty() => song_artist_ids.iter().any(|aid| ids.contains(aid)),
        _ => true,
    };

    let mut eligible: Vec<&Pattern> = patterns
        .iter()
        .filter(|p| !p.term.is_empty() && is_artist_context_valid(&p.alias_artist_ids))
        .collect();
    // JS sorts by `.length` (UTF-16 code units); stable sort like Array.prototype.sort.
    eligible.sort_by_key(|p| std::cmp::Reverse(p.term.encode_utf16().count()));

    let mut consumed: Vec<(usize, usize)> = Vec::new();
    let mut matched = BTreeSet::new();

    let mut claim = |producer_id: i64, start: usize, end: usize| {
        if consumed.iter().any(|&(s, e)| start < e && end > s) {
            return;
        }
        matched.insert(producer_id);
        consumed.push((start, end));
    };

    // pass 1: word-boundary matches
    for p in &eligible {
        let re = Regex::new(&format!(r"(?-u:\b){}(?-u:\b)", regex::escape(&p.term)))
            .expect("escaped producer term is a valid regex");
        for m in re.find_iter(&name_without_ext) {
            claim(p.producer_id, m.start(), m.end());
        }
    }

    // pass 2: substring fallback
    for p in &eligible {
        if let Some(idx) = name_without_ext.find(p.term.as_str()) {
            claim(p.producer_id, idx, idx + p.term.len());
        }
    }

    matched.into_iter().collect()
}

/// Song ids credited to a producer: the database half of the TS
/// `writeProducerMetadata`.
pub fn producer_song_ids(db: &Connection, producer_id: i64) -> Result<Vec<i64>> {
    let mut stmt = db.prepare("SELECT song_id FROM song_producers WHERE producer_id = ?")?;
    let ids = stmt
        .query_map([producer_id], |r| r.get::<_, i64>("song_id"))?
        .collect::<rusqlite::Result<Vec<_>>>()?;
    Ok(ids)
}

/// Writes tags to every song by a producer (re-tagging so each file reflects
/// current state). The UI calls it after `update_producer_with_aliases` so a
/// rename rewrites tags.
pub fn write_producer_metadata(
    db: &Mutex<Connection>,
    static_path: &Path,
    producer_id: i64,
) -> Result<BatchResult> {
    let song_ids = {
        let conn = db.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
        producer_song_ids(&conn, producer_id)?
    };
    Ok(write_songs_metadata(
        db,
        static_path,
        &song_ids,
        TagWriteOptions::default(),
    ))
}

pub fn match_producers_from_filename(
    db: &Connection,
    filename: &str,
    song_artist_ids: &[i64],
) -> Result<Vec<i64>> {
    Ok(match_patterns(
        filename,
        &load_producer_patterns(db)?,
        song_artist_ids,
    ))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::db;
    use crate::domain::artists::create_artist;
    use crate::domain::models::CreateArtistInput;

    fn fresh_db() -> Connection {
        let c = db::open_in_memory().unwrap();
        db::migrate(&c).unwrap();
        c
    }

    fn alias(name: &str, artist_ids: &[i64]) -> AliasInput {
        AliasInput {
            name: name.into(),
            artist_ids: artist_ids.to_vec(),
        }
    }

    fn artist(c: &Connection, name: &str) -> i64 {
        create_artist(
            c,
            &CreateArtistInput {
                name: name.into(),
                ..Default::default()
            },
        )
        .unwrap()
        .id
    }

    fn pat(term: &str, producer_id: i64, alias_artist_ids: Option<Vec<i64>>) -> Pattern {
        Pattern {
            term: term.into(),
            producer_id,
            alias_artist_ids,
        }
    }

    // Parity mirror of backend/producers_test.go TestMatchPatterns — pure algorithm.
    fn patterns() -> Vec<Pattern> {
        vec![
            pat("metro boomin", 1, None),
            pat("metro", 1, Some(vec![100])),
            pat("wheezy", 2, None),
            pat("wheezy outta here", 2, None),
            pat("cash", 3, None),
        ]
    }

    #[test]
    fn match_patterns_cases() {
        let cases: &[(&str, &str, &[i64], &[i64])] = &[
            (
                "exact producer name match",
                "Song [Metro Boomin].mp3",
                &[],
                &[1],
            ),
            (
                "alias match with valid artist",
                "Song [Metro].mp3",
                &[100],
                &[1],
            ),
            (
                "restricted alias skipped when artist not in context",
                "Song [Metro].mp3",
                &[999],
                &[],
            ),
            (
                "restricted alias skipped when no song artists",
                "Song [Metro].mp3",
                &[],
                &[],
            ),
            (
                "multi-word term does not match inside concatenated token",
                "metroboomintrack.mp3",
                &[],
                &[],
            ),
            (
                "longer alias wins over substring",
                "Track (Wheezy Outta Here).mp3",
                &[],
                &[2],
            ),
            (
                "multiple producers in filename",
                "Song [Metro] (Wheezy Outta Here).mp3",
                &[100],
                &[1, 2],
            ),
            (
                "real filename matches both via names",
                "Metro Boomin x Wheezy.mp3",
                &[],
                &[1, 2],
            ),
        ];
        for (name, filename, song_artist_ids, want) in cases {
            assert_eq!(
                match_patterns(filename, &patterns(), song_artist_ids),
                *want,
                "{name}"
            );
        }
    }

    // JS `\b` is ASCII, so "é" is a non-word character and "émetro boomin"
    // has a word boundary before "m". A Unicode `\b` would see no boundary,
    // skip "metro boomin" in pass 1, let "boomin" claim its range, and then
    // block "metro boomin" in pass 2 — returning [2] instead of JS's [1].
    #[test]
    fn match_patterns_uses_ascii_word_boundary_for_non_ascii_filename() {
        let patterns = vec![pat("metro boomin", 1, None), pat("boomin", 2, None)];
        assert_eq!(match_patterns("Émetro Boomin.mp3", &patterns, &[]), vec![1]);
        // Multi-byte characters before a match don't skew range tracking.
        assert_eq!(
            match_patterns(
                "Café — Metro Boomin x Wheezy.flac",
                &super::tests::patterns(),
                &[]
            ),
            vec![1, 2]
        );
    }

    // Parity mirror of TestMatchProducersFromFilenameHonorsAliasRestrictionsAndLongestMatches.
    #[test]
    fn match_producers_from_filename_honors_alias_restrictions_and_longest_matches() {
        let c = fresh_db();
        let restricted = artist(&c, "Restricted Artist");
        let other = artist(&c, "Other Artist");

        let metro = create_producer_with_aliases(
            &c,
            &CreateProducerInput {
                name: "Metro Boomin".into(),
                aliases: vec![alias("Metro", &[restricted])],
            },
        )
        .unwrap();
        let wheezy = create_producer_with_aliases(
            &c,
            &CreateProducerInput {
                name: "Wheezy".into(),
                aliases: vec![alias("Wheezy Outta Here", &[])],
            },
        )
        .unwrap();
        assert_ne!(metro.id, wheezy.id);

        assert_eq!(
            match_producers_from_filename(
                &c,
                "Song [Metro] (Wheezy Outta Here).mp3",
                &[restricted]
            )
            .unwrap()
            .len(),
            2
        );
        assert_eq!(
            match_producers_from_filename(&c, "Song [Metro].mp3", &[other])
                .unwrap()
                .len(),
            0
        );
        assert_eq!(
            match_producers_from_filename(&c, "Metro Boomin x Wheezy.mp3", &[restricted])
                .unwrap()
                .len(),
            2
        );
    }

    #[test]
    fn rejects_a_duplicate_alias_across_producers_case_insensitive() {
        let c = fresh_db();
        create_producer_with_aliases(
            &c,
            &CreateProducerInput {
                name: "A".into(),
                aliases: vec![alias("Dupe", &[])],
            },
        )
        .unwrap();
        let err = create_producer_with_aliases(
            &c,
            &CreateProducerInput {
                name: "B".into(),
                aliases: vec![alias("dupe", &[])],
            },
        )
        .unwrap_err();
        assert_eq!(
            err.to_string(),
            "alias \"dupe\" already exists for another producer"
        );
    }

    #[test]
    fn replaces_aliases_and_their_artist_restrictions_on_update_keeping_its_own_alias_valid() {
        let c = fresh_db();
        let a = artist(&c, "Artist");
        let producer = create_producer_with_aliases(
            &c,
            &CreateProducerInput {
                name: "Metro Boomin".into(),
                aliases: vec![alias("Metro", &[a])],
            },
        )
        .unwrap();

        update_producer_with_aliases(
            &c,
            &UpdateProducerInput {
                id: producer.id,
                name: "Metro Boomin".into(),
                aliases: vec![alias("metro", &[])],
            },
        )
        .unwrap();

        let aliases: Vec<String> = c
            .prepare("SELECT alias FROM producer_aliases")
            .unwrap()
            .query_map([], |r| r.get(0))
            .unwrap()
            .collect::<rusqlite::Result<_>>()
            .unwrap();
        assert_eq!(aliases, vec!["metro".to_string()]);
        let links: i64 = c
            .query_row("SELECT COUNT(*) FROM producer_alias_artists", [], |r| {
                r.get(0)
            })
            .unwrap();
        assert_eq!(links, 0);
    }

    // delete_producer relies on ON DELETE CASCADE to clear producer_aliases,
    // producer_alias_artists and song_producers. Requires FK enforcement
    // (db::configure); otherwise these rows orphan and stale aliases re-match.
    #[test]
    fn delete_producer_removes_aliases_alias_artist_links_and_song_producers() {
        let c = fresh_db();
        let a = artist(&c, "Artist");
        let producer = create_producer_with_aliases(
            &c,
            &CreateProducerInput {
                name: "Metro Boomin".into(),
                aliases: vec![alias("Metro", &[a])],
            },
        )
        .unwrap();
        // The TS test uses createSong; songs.rs is ported separately, so insert
        // the song and its credits directly.
        c.execute(
            "INSERT INTO songs (name, filepath, created_at, updated_at) VALUES ('Track', 'uploads/songs/track.mp3', 0, 0)",
            [],
        )
        .unwrap();
        let song_id = c.last_insert_rowid();
        c.execute(
            "INSERT INTO song_artists (song_id, artist_id, \"order\") VALUES (?, ?, 0)",
            [song_id, a],
        )
        .unwrap();
        c.execute(
            "INSERT INTO song_producers (song_id, producer_id, \"order\") VALUES (?, ?, 0)",
            [song_id, producer.id],
        )
        .unwrap();

        let count = |table: &str, col: &str, id: i64| -> i64 {
            c.query_row(
                &format!("SELECT COUNT(*) AS c FROM {table} WHERE {col} = ?"),
                [id],
                |r| r.get(0),
            )
            .unwrap()
        };

        assert_eq!(count("producer_aliases", "producer_id", producer.id), 1);
        assert_eq!(count("song_producers", "producer_id", producer.id), 1);
        assert_eq!(producer_song_ids(&c, producer.id).unwrap(), vec![song_id]);
        let alias_id: i64 = c
            .query_row(
                "SELECT id FROM producer_aliases WHERE producer_id = ?",
                [producer.id],
                |r| r.get(0),
            )
            .unwrap();
        assert_eq!(count("producer_alias_artists", "alias_id", alias_id), 1);

        delete_producer(&c, producer.id).unwrap();

        assert_eq!(count("producer_aliases", "producer_id", producer.id), 0);
        assert_eq!(count("producer_alias_artists", "alias_id", alias_id), 0);
        assert_eq!(count("song_producers", "producer_id", producer.id), 0);
        // The song row itself survives (only the producer link cascades).
        assert_eq!(count("songs", "id", song_id), 1);
    }

    #[test]
    fn lists_producers_with_aliases_and_artist_ids() {
        let c = fresh_db();
        let a1 = artist(&c, "A1");
        let a2 = artist(&c, "A2");
        let p = create_producer_with_aliases(
            &c,
            &CreateProducerInput {
                name: "Metro Boomin".into(),
                aliases: vec![alias("Metro", &[a1, a2]), alias("MB", &[])],
            },
        )
        .unwrap();
        create_producer_with_aliases(
            &c,
            &CreateProducerInput {
                name: "Wheezy".into(),
                aliases: vec![],
            },
        )
        .unwrap();

        let all = get_producers_with_aliases(&c).unwrap();
        assert_eq!(all.len(), 2);
        assert_eq!(all[0].producer, p);
        let names: Vec<&str> = all[0]
            .aliases
            .iter()
            .map(|a| a.alias.alias.as_str())
            .collect();
        assert_eq!(names, vec!["Metro", "MB"]);
        assert_eq!(all[0].aliases[0].artist_ids, vec![a1, a2]);
        assert!(all[0].aliases[1].artist_ids.is_empty());
        assert!(all[1].aliases.is_empty());

        let mut pats = load_producer_patterns(&c).unwrap();
        pats.sort_by(|x, y| x.term.cmp(&y.term));
        assert!(pats.contains(&pat("metro", p.id, Some(vec![a1, a2]))));
        assert!(pats.contains(&pat("mb", p.id, Some(vec![]))));
        assert!(pats.contains(&pat("metro boomin", p.id, None)));
        assert_eq!(pats.len(), 4);
    }

    #[test]
    fn update_missing_producer_errors() {
        let c = fresh_db();
        let err = update_producer_with_aliases(
            &c,
            &UpdateProducerInput {
                id: 42,
                name: "X".into(),
                aliases: vec![],
            },
        )
        .unwrap_err();
        assert_eq!(err.to_string(), "producer 42 not found");
    }
}
