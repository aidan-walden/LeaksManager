-- What the sync from the iCloud Music Library knows, per Apple account, so that signing in
-- with another account never looks like deleted songs. account is a hash.
CREATE TABLE icloud_accounts (
    account TEXT PRIMARY KEY NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 0,
    -- The library's revision that icloud_tracks is up to date with, or 0.
    revision INTEGER NOT NULL DEFAULT 0,
    synced_at INTEGER
);

-- One row per song in the iCloud library, including the ones that the sync leaves alone.
-- It is also the queue: work that failed or was interrupted is still visible in it.
CREATE TABLE icloud_tracks (
    account TEXT NOT NULL,
    track_id TEXT NOT NULL,
    cloud_id INTEGER NOT NULL,
    -- 1 for a song that the user uploaded, 0 for one from the catalog, NULL if not known yet.
    uploaded INTEGER,
    -- What Apple says now, as JSON.
    tags TEXT NOT NULL,
    -- What Apple said when the local song was last brought up to date, or NULL if there never
    -- was a local song. A remote edit is a difference between the two.
    seen TEXT,
    duration_ms INTEGER NOT NULL DEFAULT 0,
    song_id INTEGER REFERENCES songs(id) ON DELETE SET NULL,
    -- 1 if the sync created the song, 0 if it was here before.
    imported INTEGER NOT NULL DEFAULT 0,
    attempts INTEGER NOT NULL DEFAULT 0,
    retry_at INTEGER NOT NULL DEFAULT 0,
    error TEXT,
    PRIMARY KEY (account, track_id)
);
CREATE INDEX icloud_tracks_song ON icloud_tracks(song_id);
CREATE INDEX icloud_tracks_cloud ON icloud_tracks(account, cloud_id);

-- Songs that the user deleted here. They stay in iCloud and must not come back. Track IDs
-- are unique across accounts.
CREATE TABLE icloud_deleted (
    track_id TEXT PRIMARY KEY NOT NULL
);

-- BEFORE, because the foreign key above clears song_id with the delete.
CREATE TRIGGER icloud_remember_deleted_song
BEFORE DELETE ON songs
FOR EACH ROW
BEGIN
    INSERT OR IGNORE INTO icloud_deleted (track_id)
    SELECT OLD.icloud_id WHERE OLD.icloud_id IS NOT NULL
    UNION SELECT track_id FROM icloud_tracks WHERE song_id = OLD.id;
END;
