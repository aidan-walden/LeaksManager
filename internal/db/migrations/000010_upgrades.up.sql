-- An early development build of the version before this one lacked the two tables. The very first
-- one lacks columns too: this fails there, instead of leaving a database that doesn't work.
SELECT base, presence FROM icloud_tracks LIMIT 0;
CREATE TABLE IF NOT EXISTS icloud_uploads (
    id INTEGER PRIMARY KEY,
    account TEXT NOT NULL,
    song_id INTEGER REFERENCES songs(id) ON DELETE SET NULL,
    duration_ms INTEGER NOT NULL,
    seen TEXT NOT NULL,
    base TEXT NOT NULL,
    others TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS icloud_albums (
    album_id INTEGER PRIMARY KEY REFERENCES albums(id) ON DELETE CASCADE
);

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
    -- failed:   the host had a problem, and the next check tries again. After a few times it is dead.
    -- dead:     the link or its file is broken. A check tries again after some days.
    -- applied:  the song has this file now, or had it before the user undid that
    state TEXT NOT NULL,
    dismissed INTEGER NOT NULL DEFAULT 0,
    -- What the user was asked to choose between and left for later. NULL if they weren't asked.
    asked TEXT,
    -- The downloaded file, or NULL if only a browser can get it.
    file TEXT,
    data TEXT NOT NULL, -- models.Upgrade as JSON
    checked_at INTEGER NOT NULL, -- in milliseconds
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
    -- 1 as soon as iCloud may have new_path as this song: a push sent it, or found it there.
    in_icloud INTEGER NOT NULL DEFAULT 0,
    deleted INTEGER NOT NULL DEFAULT 0,
    replaced_at INTEGER NOT NULL
);
CREATE INDEX replaced_files_song ON replaced_files(song_id);

-- The audio that a song had before. A track in iCloud can have any of it, and is only replaced if
-- it does. So the file of an upgrade is left out if it never got to iCloud (in_icloud): a track that
-- has it anyway is another song, above all if the user undid the upgrade because it was the wrong one.
CREATE TABLE earlier_audio (
    id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
    song_id INTEGER NOT NULL REFERENCES songs(id) ON DELETE CASCADE,
    path TEXT NOT NULL, -- where the song had the file, in uploads/. It can be gone.
    duration REAL,
    hash TEXT NOT NULL, -- audio.Hash, or '' if the file couldn't be decoded
    UNIQUE (song_id, path)
);

-- The tracks that are certainly a song's: the app uploaded the song and Apple answered with this ID,
-- or the sync made the song from this track. Everything else that links the two goes by a name, a
-- length or a sound, which another mix of the song can have too. That includes all links from before this
-- table. An upgrade only replaces such a track if it has exactly the audio that the song had.
CREATE TABLE icloud_own_tracks (
    song_id INTEGER NOT NULL REFERENCES songs(id) ON DELETE CASCADE,
    track_id TEXT NOT NULL,
    PRIMARY KEY (song_id, track_id)
);

-- Tracks in iCloud that still have the audio from before an upgrade. The protocol can't
-- replace audio, so a new track takes the place of the old one. A row lasts until the old
-- track is deleted, or until the song has its earlier file again.
CREATE TABLE icloud_replacements (
    old_track_id TEXT PRIMARY KEY NOT NULL,
    account TEXT, -- NULL if the song only has an ID
    away INTEGER NOT NULL DEFAULT 0, -- 1 while the user is signed in to another account
    song_id INTEGER REFERENCES songs(id) ON DELETE SET NULL,
    had_file TEXT NOT NULL, -- the file that the old track has, or '' until the app has listened to it
    -- wanted:    nothing has happened yet
    -- elsewhere: Apple doesn't list the old track. If it does again, this is wanted again.
    -- kept:      the old track can't be replaced. Another upgrade tries again.
    -- uploading: a new track may exist
    -- uploaded:  it does, but it isn't certain that it is all right
    -- linked:    the song has the new track. The old one has to be deleted.
    state TEXT NOT NULL DEFAULT 'wanted',
    old_duration_ms INTEGER NOT NULL DEFAULT 0,
    -- When Apple first had no file for the old track, or 0. It can't be checked without.
    no_file_since INTEGER NOT NULL DEFAULT 0,
    -- The upload that the last three states are about.
    version_id INTEGER REFERENCES icloud_new_versions(id) ON DELETE SET NULL
);
CREATE INDEX icloud_replacements_song ON icloud_replacements(song_id);

-- The uploads of new versions. Apple's list can lag behind, so one that got no answer can turn
-- up long after the app gave up on it, or after its song is gone. A row lasts until then, or
-- for a month, so that its track never becomes a song of its own.
CREATE TABLE icloud_new_versions (
    id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
    account TEXT NOT NULL,
    started_at INTEGER NOT NULL,
    data TEXT NOT NULL -- models.ICloudNewVersion as JSON
);

-- The file that was sent. If the song has another one by the time that its track is found, the
-- track has to get that audio.
ALTER TABLE icloud_uploads ADD COLUMN file TEXT NOT NULL DEFAULT '';
-- When the upload began. For a while after that the song isn't uploaded again, because Apple's
-- list can lag behind. Nobody noted it for the uploads that are there already, so it is now.
ALTER TABLE icloud_uploads ADD COLUMN started_at INTEGER NOT NULL DEFAULT 0;
UPDATE icloud_uploads SET started_at = unixepoch();
-- 1 if the song got its track from another upload. If this one turns up too, it is ignored.
ALTER TABLE icloud_uploads ADD COLUMN superseded INTEGER NOT NULL DEFAULT 0;
-- 1 if its track may have gone to another song with the same name, so that what is found as its
-- own can be that song's. Then the next push listens to it.
ALTER TABLE icloud_uploads ADD COLUMN doubt INTEGER NOT NULL DEFAULT 0;

-- Apple's name for the artwork of a track, now and when it was that of the song. Only the user
-- can change it, in Apple Music. artwork_seen is '' until Apple says it, and NULL if nobody knows
-- whether the two ever had the same artwork.
ALTER TABLE icloud_tracks ADD COLUMN artwork TEXT NOT NULL DEFAULT '';
ALTER TABLE icloud_tracks ADD COLUMN artwork_seen TEXT DEFAULT '';
UPDATE icloud_tracks SET artwork_seen = NULL;
