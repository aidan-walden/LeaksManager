-- What the sync from the iCloud Music Library knows, per Apple account, so that signing in
-- with another account never looks like deleted songs. account is a hash.
CREATE TABLE icloud_accounts (
    account TEXT PRIMARY KEY NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 0,
    -- The library's revision that icloud_tracks is up to date with, or 0.
    -- 0 asks for the whole library.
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
    -- Both sides at the last moment that they agreed: seen is what Apple said, and base what
    -- the song said. They are written differently, so one can't stand in for the other. An
    -- edit in Apple Music is a difference between tags and seen, and an edit here one between
    -- the song and base. seen is NULL if there never was a local song.
    seen TEXT,
    -- Only what the song itself said: a value that the app made up from others, such as the
    -- album artist of a song without an album, is blank. A key is missing if nobody knows
    -- whether Apple has the song's value.
    base TEXT,
    -- listed:   Apple's library has it
    -- unlisted: a full list lacks it, which can be a mistake
    -- notfound: and Apple doesn't find it by its ID either
    -- deleted:  Apple says that it was deleted
    -- gone:     deleted, and its song stays here. It is never uploaded again by itself.
    -- unsure:   a song has this ID from before the sync was on, and no list ever had it
    presence TEXT NOT NULL DEFAULT 'listed',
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

-- Songs that Apple lists without an ID yet. Nothing says when they get one, so ask again for
-- the changes since the revision that came before them.
CREATE TABLE icloud_unready (
    account TEXT NOT NULL,
    cloud_id INTEGER NOT NULL,
    since INTEGER NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    retry_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (account, cloud_id)
);

-- Songs that the user deleted here. They stay in iCloud and must not come back. Track IDs
-- are unique across accounts.
CREATE TABLE icloud_deleted (
    track_id TEXT PRIMARY KEY NOT NULL
);

-- Uploads that were started and whose answer didn't arrive yet, or never did. Apple may have
-- the song, so look for it before uploading it again.
CREATE TABLE icloud_uploads (
    id INTEGER PRIMARY KEY,
    account TEXT NOT NULL,
    song_id INTEGER REFERENCES songs(id) ON DELETE SET NULL,
    duration_ms INTEGER NOT NULL,
    -- What was sent: seen and base of the track, if there is one.
    seen TEXT NOT NULL,
    base TEXT NOT NULL,
    -- The tracks that looked the same before, as a JSON list of IDs. They are other songs.
    others TEXT NOT NULL
);

-- Albums that the sync created. It deletes one again when it moves the last song out of it.
CREATE TABLE icloud_albums (
    album_id INTEGER PRIMARY KEY REFERENCES albums(id) ON DELETE CASCADE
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

-- Goes up with every change that has to be pushed. A push compares it, so that an edit made
-- in the meantime isn't marked as synced.
ALTER TABLE songs ADD COLUMN change_count INTEGER NOT NULL DEFAULT 0;

CREATE TRIGGER song_change_count
AFTER UPDATE OF synced ON songs
FOR EACH ROW
WHEN NEW.synced = 0
BEGIN
    UPDATE songs SET change_count = change_count + 1 WHERE id = NEW.id;
END;

-- Producers are the composer in Apple Music, but the earlier triggers left them out.
CREATE TRIGGER song_producers_insert_cascade
AFTER INSERT ON song_producers
FOR EACH ROW
BEGIN
    UPDATE songs SET synced = 0 WHERE id = NEW.song_id;
END;

CREATE TRIGGER song_producers_delete_cascade
AFTER DELETE ON song_producers
FOR EACH ROW
BEGIN
    UPDATE songs SET synced = 0 WHERE id = OLD.song_id;
END;

CREATE TRIGGER producer_name_update_cascade
AFTER UPDATE OF name ON producers
FOR EACH ROW
WHEN OLD.name IS NOT NEW.name
BEGIN
    UPDATE songs SET synced = 0 WHERE id IN (SELECT song_id FROM song_producers WHERE producer_id = NEW.id);
END;
