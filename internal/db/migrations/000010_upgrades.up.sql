-- What the sheet said about a file when it was downloaded, so that better news shows. NULL
-- if nobody knows any more.
ALTER TABLE catalog_downloads ADD COLUMN quality TEXT;
ALTER TABLE catalog_downloads ADD COLUMN availability TEXT;
ALTER TABLE catalog_downloads ADD COLUMN length TEXT;

-- What a check for better versions found out: one row per song and file in a sheet.
CREATE TABLE song_upgrades (
    id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
    song_id INTEGER NOT NULL REFERENCES songs(id) ON DELETE CASCADE,
    url TEXT NOT NULL,
    -- The song's file and what the sheet says about the other one. After a change of either,
    -- the result is out of date.
    fingerprint TEXT NOT NULL,
    -- offer:    the user can take it
    -- rejected: it isn't better, or it is another recording
    -- skipped:  it wasn't checked, because the song has an offer
    -- failed:   the host had a problem, and the next check tries again
    -- dead:     the link or its file is broken. A check tries again after some days.
    -- applied:  the song has this file now, or had it before the user undid that
    state TEXT NOT NULL,
    dismissed INTEGER NOT NULL DEFAULT 0,
    -- The downloaded file, or NULL if only a browser can get it.
    file TEXT,
    data TEXT NOT NULL, -- models.Upgrade as JSON
    checked_at INTEGER NOT NULL,
    UNIQUE (song_id, url)
);

-- The files that upgrades replaced, for undoing them. A row stays after its file is deleted,
-- because the duration still helps to recognize the song in iCloud.
CREATE TABLE replaced_files (
    id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
    song_id INTEGER REFERENCES songs(id) ON DELETE SET NULL,
    path TEXT NOT NULL,     -- where the song had it, in uploads/
    new_path TEXT NOT NULL, -- the file that took its place
    duration REAL,
    origin TEXT,            -- the row of catalog_downloads, as JSON
    deleted INTEGER NOT NULL DEFAULT 0,
    replaced_at INTEGER NOT NULL
);
CREATE INDEX replaced_files_song ON replaced_files(song_id);

-- Tracks in iCloud that still have the audio from before an upgrade. The protocol can't
-- replace audio, so a new track takes the place of the old one. A row lasts until the old
-- track is deleted, so that nothing is uploaded twice or forgotten.
CREATE TABLE icloud_replacements (
    old_track_id TEXT PRIMARY KEY NOT NULL,
    account TEXT, -- NULL if the song only has an ID
    away INTEGER NOT NULL DEFAULT 0, -- 1 while the user is signed in to another account
    song_id INTEGER REFERENCES songs(id) ON DELETE SET NULL,
    had_file TEXT NOT NULL, -- the file that the old track has
    -- wanted:    nothing has happened yet
    -- elsewhere: Apple doesn't list the old track, so there is nothing to replace
    -- uploading: a new track may exist
    -- uploaded:  it does, but it isn't certain that it is all right
    -- linked:    the song has the new track. The old one has to be deleted.
    state TEXT NOT NULL DEFAULT 'wanted',
    old_duration_ms INTEGER NOT NULL DEFAULT 0,
    old_tags TEXT NOT NULL DEFAULT '{}', -- what the old track said when the new one was made from it
    title TEXT NOT NULL DEFAULT '',      -- of the new track
    duration_ms INTEGER NOT NULL DEFAULT 0,
    sent_file TEXT NOT NULL DEFAULT '',
    sent_hash TEXT NOT NULL DEFAULT '',  -- the user can edit the tags of the file during the upload
    before TEXT NOT NULL DEFAULT '[]',   -- the cloud IDs with that title that aren't the new track
    new_cloud_id INTEGER,
    new_track_id TEXT,
    push TEXT,                           -- what was sent, as JSON
    -- When the new track turned up in a list, because an upload never reported back. 0 if it did.
    adopted_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX icloud_replacements_song ON icloud_replacements(song_id);

-- The file that was sent. If the song has another one by the time that its track is found, the
-- track has to get that audio.
ALTER TABLE icloud_uploads ADD COLUMN file TEXT NOT NULL DEFAULT '';
