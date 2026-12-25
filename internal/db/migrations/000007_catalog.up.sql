-- Google Sheets that list songs, and a copy of what was last read from them.
CREATE TABLE catalog_sources (
    id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
    spreadsheet_id TEXT NOT NULL UNIQUE,
    title TEXT NOT NULL,
    main_artist TEXT NOT NULL,
    created_at INTEGER NOT NULL
);

-- One tab of a sheet. data is the parsed tab as JSON, or NULL until it is first fetched.
CREATE TABLE catalog_tabs (
    source_id INTEGER NOT NULL REFERENCES catalog_sources(id) ON DELETE CASCADE,
    gid TEXT NOT NULL,
    name TEXT NOT NULL,
    position INTEGER NOT NULL,
    has_songs INTEGER,
    fetched_at INTEGER,
    parser_version INTEGER,
    data TEXT,
    PRIMARY KEY (source_id, gid)
);

-- The next two tables name the sheet by its Google ID and not by its row, so the user's
-- choices outlive a refresh and come back if a removed sheet is added again.

-- Which local album the songs of a catalog album go to. Deleting that album deletes the
-- choice, so the app asks again.
CREATE TABLE catalog_album_mappings (
    spreadsheet_id TEXT NOT NULL,
    album_key TEXT NOT NULL,
    album_id INTEGER NOT NULL REFERENCES albums(id) ON DELETE CASCADE,
    PRIMARY KEY (spreadsheet_id, album_key)
);
CREATE INDEX catalog_album_mappings_album ON catalog_album_mappings(album_id);

-- Which song a catalog song was downloaded as. Deleting that song makes it downloadable
-- again.
CREATE TABLE catalog_downloads (
    song_id INTEGER PRIMARY KEY NOT NULL REFERENCES songs(id) ON DELETE CASCADE,
    spreadsheet_id TEXT NOT NULL,
    song_key TEXT NOT NULL,
    url TEXT NOT NULL
);
CREATE INDEX catalog_downloads_song ON catalog_downloads(spreadsheet_id, song_key);
