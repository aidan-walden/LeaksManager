-- The song's ID in the iCloud Music Library, set by uploads through the unofficial SDK.
-- apple_music_id is the Music app's own ID, which only AppleScript can use.
ALTER TABLE songs ADD COLUMN icloud_id TEXT;
