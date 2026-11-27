//! SQLite connection setup and the schema migration runner. Port of
//! `electron/db/connection.ts` and `electron/db/migrate.ts`.

use std::path::Path;

use rusqlite::functions::FunctionFlags;
use rusqlite::types::ValueRef;
use rusqlite::{Connection, OptionalExtension};

use crate::error::{Error, Result};

/// One embedded `*.up.sql` migration.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Migration {
    pub version: i64,
    pub sql: &'static str,
}

/// The `electron/migrations/*.up.sql` files, embedded at compile time, in
/// version order. They move to `crates/core/migrations/` at cutover.
pub const MIGRATIONS: &[Migration] = &[
    Migration {
        version: 1,
        sql: include_str!("../../../electron/migrations/000001_initial_schema.up.sql"),
    },
    Migration {
        version: 2,
        sql: include_str!("../../../electron/migrations/000002_sync_triggers.up.sql"),
    },
    Migration {
        version: 3,
        sql: include_str!("../../../electron/migrations/000003_album_is_single.up.sql"),
    },
    Migration {
        version: 4,
        sql: include_str!("../../../electron/migrations/000004_song_album_sync_trigger.up.sql"),
    },
];

/// Unicode-aware `LOWER`, overriding SQLite's ASCII-only builtin. Domain queries
/// use `LOWER(...)` for case-insensitive lookups. Mirrors JavaScript's
/// `String(s).toLowerCase()`; null in, null out.
fn register_lower(conn: &Connection) -> Result<()> {
    conn.create_scalar_function(
        "LOWER",
        1,
        FunctionFlags::SQLITE_UTF8 | FunctionFlags::SQLITE_DETERMINISTIC,
        |ctx| {
            let text = match ctx.get_raw(0) {
                ValueRef::Null => return Ok(None),
                ValueRef::Integer(i) => i.to_string(),
                ValueRef::Real(f) => f.to_string(),
                ValueRef::Text(t) | ValueRef::Blob(t) => String::from_utf8_lossy(t).into_owned(),
            };
            Ok(Some(text.to_lowercase()))
        },
    )?;
    Ok(())
}

/// Shared per-connection setup. The schema relies on ON DELETE CASCADE / SET
/// NULL (junction cleanup, album unlink), so foreign keys must be on. Must run
/// outside any transaction (the pragma is a no-op inside one).
pub fn configure(conn: &Connection) -> Result<()> {
    register_lower(conn)?;
    conn.pragma_update(None, "foreign_keys", "ON")?;
    Ok(())
}

pub fn open(path: &Path) -> Result<Connection> {
    let conn = Connection::open(path)?;
    configure(&conn)?;
    Ok(conn)
}

pub fn open_in_memory() -> Result<Connection> {
    let conn = Connection::open_in_memory()?;
    configure(&conn)?;
    Ok(conn)
}

// Migrations are tracked compatibly with golang-migrate's existing
// schema_migrations table, which is SINGLE-ROW (latest version only), not one
// row per migration. An existing macOS prod DB already has it populated, so we
// read it rather than recreate a conflicting one.

/// Core table whose presence proves a DB predates our tracking (zero-migration).
const CORE_TABLE: &str = "songs";

fn table_exists(conn: &Connection, name: &str) -> Result<bool> {
    Ok(conn
        .query_row(
            "SELECT name FROM sqlite_master WHERE type='table' AND name=?",
            [name],
            |_| Ok(()),
        )
        .optional()?
        .is_some())
}

fn object_exists(conn: &Connection, kind: &str, name: &str) -> Result<bool> {
    Ok(conn
        .query_row(
            "SELECT name FROM sqlite_master WHERE type=? AND name=?",
            [kind, name],
            |_| Ok(()),
        )
        .optional()?
        .is_some())
}

fn column_exists(conn: &Connection, table: &str, column: &str) -> Result<bool> {
    let mut stmt = conn.prepare(&format!("PRAGMA table_info({table})"))?;
    let names = stmt.query_map([], |r| r.get::<_, String>("name"))?;
    for name in names {
        if name? == column {
            return Ok(true);
        }
    }
    Ok(false)
}

/// A tracking-less DB predates our schema_migrations table (golang-migrate era).
/// Infer how far its schema already advanced from feature detection so we don't
/// re-run an already-applied, non-idempotent migration (e.g. 000003's ALTER
/// TABLE ADD COLUMN would fail with "duplicate column"). Newest feature first.
fn detect_legacy_version(conn: &Connection) -> Result<i64> {
    if column_exists(conn, "albums", "is_single")? {
        return Ok(3); // 000003_album_is_single
    }
    if object_exists(conn, "trigger", "album_metadata_update_cascade")? {
        return Ok(2); // 000002_sync_triggers
    }
    Ok(1) // 000001_initial_schema (CORE_TABLE present)
}

fn set_version(conn: &Connection, version: i64) -> Result<()> {
    // golang-migrate keeps exactly one row; mirror that.
    conn.execute("DELETE FROM schema_migrations", [])?;
    conn.execute(
        "INSERT INTO schema_migrations (version, dirty) VALUES (?, 0)",
        [version],
    )?;
    Ok(())
}

/// Applies every embedded migration newer than the recorded version, each in
/// its own transaction.
pub fn migrate(conn: &Connection) -> Result<()> {
    migrate_with(conn, MIGRATIONS)
}

fn migrate_with(conn: &Connection, migrations: &[Migration]) -> Result<()> {
    if migrations.is_empty() {
        return Ok(());
    }

    let current = if table_exists(conn, "schema_migrations")? {
        let row = conn
            .query_row(
                "SELECT version, dirty FROM schema_migrations LIMIT 1",
                [],
                |r| Ok((r.get::<_, i64>(0)?, r.get::<_, i64>(1)?)),
            )
            .optional()?;
        if let Some((version, dirty)) = row
            && dirty != 0
        {
            return Err(Error::msg(format!(
                "database is in a dirty migration state at version {version}"
            )));
        }
        row.map_or(0, |(version, _)| version)
    } else {
        // No tracking table yet. A DB that already has CORE_TABLE predates our
        // tracking (golang-migrate era); infer how far its schema advanced by
        // feature detection so the loop only applies migrations it is actually
        // missing. A truly fresh DB starts at 0 and runs the whole set.
        let current = if table_exists(conn, CORE_TABLE)? {
            detect_legacy_version(conn)?
        } else {
            0
        };
        conn.execute_batch(
            "CREATE TABLE schema_migrations (version BIGINT NOT NULL, dirty BOOLEAN NOT NULL)",
        )?;
        set_version(conn, current)?;
        current
    };

    for m in migrations {
        if m.version <= current {
            continue;
        }
        let tx = conn.unchecked_transaction()?;
        tx.execute_batch(m.sql)?;
        set_version(&tx, m.version)?;
        tx.commit()?;
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    const LATEST: i64 = 4; // electron/migrations: 000001..000004

    fn names(conn: &Connection, kind: &str) -> Vec<String> {
        let mut stmt = conn
            .prepare("SELECT name FROM sqlite_master WHERE type=?")
            .unwrap();
        stmt.query_map([kind], |r| r.get(0))
            .unwrap()
            .map(|r| r.unwrap())
            .collect()
    }

    fn version(conn: &Connection) -> i64 {
        conn.query_row("SELECT version FROM schema_migrations", [], |r| r.get(0))
            .unwrap()
    }

    fn fresh() -> Connection {
        Connection::open_in_memory().unwrap()
    }

    #[test]
    fn migrations_embedded_set_holds_versions_1_to_4_in_order() {
        let versions: Vec<i64> = MIGRATIONS.iter().map(|m| m.version).collect();
        assert_eq!(versions, vec![1, 2, 3, 4]);
        assert!(MIGRATIONS.iter().all(|m| !m.sql.trim().is_empty()));
        assert!(MIGRATIONS[0].sql.contains("CREATE TABLE"));
        assert!(MIGRATIONS[2].sql.contains("is_single"));
    }

    #[test]
    fn connection_lower_is_unicode_aware() {
        let conn = open_in_memory().unwrap();
        let lowered: String = conn
            .query_row("SELECT LOWER('ÉMILE')", [], |r| r.get(0))
            .unwrap();
        assert_eq!(lowered, "émile");
        let null: Option<String> = conn
            .query_row("SELECT LOWER(NULL)", [], |r| r.get(0))
            .unwrap();
        assert_eq!(null, None);
        let number: String = conn.query_row("SELECT LOWER(5)", [], |r| r.get(0)).unwrap();
        assert_eq!(number, "5");
    }

    #[test]
    fn connection_configure_turns_foreign_keys_on() {
        // Bundled SQLite already defaults foreign keys on; prove configure sets it.
        let conn = Connection::open_in_memory().unwrap();
        conn.pragma_update(None, "foreign_keys", "OFF").unwrap();
        let off: i64 = conn
            .query_row("PRAGMA foreign_keys", [], |r| r.get(0))
            .unwrap();
        assert_eq!(off, 0);
        configure(&conn).unwrap();
        let fk: i64 = conn
            .query_row("PRAGMA foreign_keys", [], |r| r.get(0))
            .unwrap();
        assert_eq!(fk, 1);
    }

    #[test]
    fn connection_foreign_keys_on_and_delete_cascades() {
        let conn = open_in_memory().unwrap();
        let fk: i64 = conn
            .query_row("PRAGMA foreign_keys", [], |r| r.get(0))
            .unwrap();
        assert_eq!(fk, 1);

        conn.execute_batch(
            "CREATE TABLE parent (id INTEGER PRIMARY KEY);
             CREATE TABLE child (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES parent(id) ON DELETE CASCADE);
             INSERT INTO parent (id) VALUES (1);
             INSERT INTO child (id, parent_id) VALUES (10, 1);
             DELETE FROM parent WHERE id = 1;",
        )
        .unwrap();
        let count: i64 = conn
            .query_row("SELECT COUNT(*) FROM child", [], |r| r.get(0))
            .unwrap();
        assert_eq!(count, 0);
    }

    #[test]
    fn connection_open_file_is_configured() {
        let tmp = tempfile::tempdir().unwrap();
        let conn = open(&tmp.path().join("local.db")).unwrap();
        let fk: i64 = conn
            .query_row("PRAGMA foreign_keys", [], |r| r.get(0))
            .unwrap();
        assert_eq!(fk, 1);
        let lowered: String = conn
            .query_row("SELECT LOWER('ÉMILE')", [], |r| r.get(0))
            .unwrap();
        assert_eq!(lowered, "émile");
    }

    #[test]
    fn migrate_applies_all_migrations_to_a_fresh_db_tables_triggers_version() {
        let db = fresh();
        migrate(&db).unwrap();

        let tables = names(&db, "table");
        for t in [
            "songs",
            "albums",
            "artists",
            "producers",
            "settings",
            "schema_migrations",
        ] {
            assert!(tables.contains(&t.to_string()), "missing table {t}");
        }
        // 000002 sync_triggers must be present (sync-dirty invariant depends on them).
        assert!(names(&db, "trigger").contains(&"song_metadata_update_cascade".to_string()));
        assert_eq!(version(&db), LATEST);
    }

    #[test]
    fn migrate_is_idempotent_re_running_is_a_no_op_and_data_survives() {
        let db = fresh();
        migrate(&db).unwrap();
        db.execute("INSERT INTO artists (name) VALUES ('Keef')", [])
            .unwrap();

        migrate(&db).unwrap();

        assert_eq!(version(&db), LATEST);
        let name: String = db
            .query_row("SELECT name FROM artists", [], |r| r.get(0))
            .unwrap();
        assert_eq!(name, "Keef");
    }

    #[test]
    fn migrate_zero_migration_a_pre_tracking_db_gets_later_migrations_applied_not_re_run_from_scratch()
     {
        // Simulate a legacy DB (golang-migrate era) that already has migration 1's
        // schema but no schema_migrations row our code recognizes. We must NOT
        // re-run migration 1, but we MUST still apply migrations 2 and 3.
        let db = fresh();
        db.execute_batch(MIGRATIONS[0].sql).unwrap();
        db.execute(
            "INSERT INTO songs (id, name, filepath) VALUES (1, 'leak', 'uploads/songs/1-leak.mp3')",
            [],
        )
        .unwrap();

        migrate(&db).unwrap();

        assert_eq!(version(&db), LATEST);
        let count: i64 = db
            .query_row("SELECT COUNT(*) AS c FROM songs", [], |r| r.get(0))
            .unwrap();
        assert_eq!(count, 1);

        // Migration 3 must have run: the is_single column exists on albums.
        assert!(column_exists(&db, "albums", "is_single").unwrap());

        // Migration 2 must have run: at least one sync trigger exists.
        assert!(!names(&db, "trigger").is_empty());
    }

    #[test]
    fn migrate_legacy_db_already_at_the_latest_schema_is_stamped_correctly_not_re_migrated() {
        // A tracking-less legacy DB that had ALL migrations applied in the
        // golang-migrate era (is_single column + triggers present). Re-running
        // 000003's non-idempotent ALTER TABLE ADD COLUMN would throw "duplicate
        // column"; feature detection must stamp it at LATEST and skip re-application.
        let db = fresh();
        db.execute_batch(MIGRATIONS[0].sql).unwrap();
        db.execute_batch(MIGRATIONS[1].sql).unwrap();
        db.execute_batch(MIGRATIONS[2].sql).unwrap();

        migrate(&db).unwrap();
        assert_eq!(version(&db), LATEST);
    }

    #[test]
    fn migrate_refuses_a_dirty_database() {
        let db = fresh();
        db.execute_batch(
            "CREATE TABLE schema_migrations (version BIGINT NOT NULL, dirty BOOLEAN NOT NULL);
             INSERT INTO schema_migrations (version, dirty) VALUES (2, 1);",
        )
        .unwrap();

        let err = migrate(&db).unwrap_err();

        assert_eq!(
            err.to_string(),
            "database is in a dirty migration state at version 2"
        );
        assert!(!names(&db, "table").contains(&"songs".to_string()));
    }

    #[test]
    fn migrate_failed_migration_rolls_back() {
        let db = fresh();
        let broken = [
            Migration {
                version: 1,
                sql: "CREATE TABLE a (id INTEGER);",
            },
            Migration {
                version: 2,
                sql: "CREATE TABLE b (id INTEGER); NOT VALID SQL;",
            },
        ];
        assert!(migrate_with(&db, &broken).is_err());
        assert_eq!(version(&db), 1);
        assert!(!names(&db, "table").contains(&"b".to_string()));
    }
}
