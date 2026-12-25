ALTER TABLE settings ADD COLUMN apple_music_method TEXT NOT NULL DEFAULT 'applescript'
    CHECK (apple_music_method IN ('applescript', 'sdk'));
