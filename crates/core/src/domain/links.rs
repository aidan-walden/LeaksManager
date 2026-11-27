//! Ordered many-to-many junctions. Port of `electron/domain/links.ts`.
//!
//! Table and column names come from [`OrderedLinkTable`], never from input, so
//! interpolating them into SQL is safe. Neither function opens a transaction;
//! callers pass a `Transaction` (via `Deref`) when they need one.

use rusqlite::{Connection, params};

use crate::error::Result;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum OrderedLinkTable {
    SongArtists,
    SongProducers,
    AlbumArtists,
}

impl OrderedLinkTable {
    pub fn table(self) -> &'static str {
        match self {
            OrderedLinkTable::SongArtists => "song_artists",
            OrderedLinkTable::SongProducers => "song_producers",
            OrderedLinkTable::AlbumArtists => "album_artists",
        }
    }

    /// `(owner column, target column)`.
    pub fn columns(self) -> (&'static str, &'static str) {
        match self {
            OrderedLinkTable::SongArtists => ("song_id", "artist_id"),
            OrderedLinkTable::SongProducers => ("song_id", "producer_id"),
            OrderedLinkTable::AlbumArtists => ("album_id", "artist_id"),
        }
    }
}

/// Inserts one link per target, with `"order"` set to the target's index.
pub fn link_ordered(
    tx: &Connection,
    table: OrderedLinkTable,
    owner_id: i64,
    target_ids: &[i64],
    ts: i64,
) -> Result<()> {
    let (owner_col, target_col) = table.columns();
    let mut link = tx.prepare(&format!(
        "INSERT INTO {} ({owner_col}, {target_col}, \"order\", created_at) VALUES (?, ?, ?, ?)",
        table.table()
    ))?;
    for (i, target_id) in target_ids.iter().enumerate() {
        link.execute(params![owner_id, target_id, i as i64, ts])?;
    }
    Ok(())
}

/// Delete-and-reinsert is load-bearing: the sync triggers from migration
/// 000002 fire on these writes and reset `synced`.
pub fn replace_ordered_links(
    tx: &Connection,
    table: OrderedLinkTable,
    owner_id: i64,
    target_ids: &[i64],
    ts: i64,
) -> Result<()> {
    tx.execute(
        &format!(
            "DELETE FROM {} WHERE {} = ?",
            table.table(),
            table.columns().0
        ),
        [owner_id],
    )?;
    link_ordered(tx, table, owner_id, target_ids, ts)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::db;

    fn setup() -> Connection {
        let conn = db::open_in_memory().unwrap();
        db::migrate(&conn).unwrap();
        conn.execute_batch(
            "INSERT INTO artists (id, name) VALUES (1, 'A'), (2, 'B'), (3, 'C');
             INSERT INTO songs (id, name, filepath) VALUES (1, 'S', 'uploads/songs/s.mp3');",
        )
        .unwrap();
        conn
    }

    fn links(conn: &Connection) -> Vec<(i64, i64, i64)> {
        let mut stmt = conn
            .prepare("SELECT artist_id, \"order\", created_at FROM song_artists WHERE song_id = 1 ORDER BY \"order\"")
            .unwrap();
        stmt.query_map([], |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?)))
            .unwrap()
            .map(|r| r.unwrap())
            .collect()
    }

    #[test]
    fn link_ordered_numbers_from_zero() {
        let conn = setup();
        link_ordered(&conn, OrderedLinkTable::SongArtists, 1, &[3, 1], 7).unwrap();
        assert_eq!(links(&conn), vec![(3, 0, 7), (1, 1, 7)]);
    }

    #[test]
    fn replace_ordered_links_replaces_all_and_dirties_song() {
        let conn = setup();
        link_ordered(&conn, OrderedLinkTable::SongArtists, 1, &[1, 2], 7).unwrap();
        conn.execute("UPDATE songs SET synced = 1", []).unwrap();

        replace_ordered_links(&conn, OrderedLinkTable::SongArtists, 1, &[2, 3], 8).unwrap();

        assert_eq!(links(&conn), vec![(2, 0, 8), (3, 1, 8)]);
        let synced: i64 = conn
            .query_row("SELECT synced FROM songs WHERE id = 1", [], |r| r.get(0))
            .unwrap();
        assert_eq!(synced, 0);
    }

    #[test]
    fn link_ordered_works_inside_a_transaction() {
        let mut conn = setup();
        let tx = conn.transaction().unwrap();
        link_ordered(&tx, OrderedLinkTable::SongArtists, 1, &[2], 1).unwrap();
        tx.rollback().unwrap();
        assert!(links(&conn).is_empty());
    }
}
