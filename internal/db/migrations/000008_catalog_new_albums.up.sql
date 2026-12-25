-- Catalog albums whose songs go to a new local album that doesn't exist yet. The first
-- successful download creates the album and turns the row into one of
-- catalog_album_mappings. An album is never in both tables.
CREATE TABLE catalog_new_albums (
    spreadsheet_id TEXT NOT NULL,
    album_key TEXT NOT NULL,
    PRIMARY KEY (spreadsheet_id, album_key)
);
