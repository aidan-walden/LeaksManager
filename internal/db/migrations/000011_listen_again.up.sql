-- Apple took some uploads of upgraded songs for the old track and ignored the new audio, and a
-- development build counted that as done. So the next push listens to the tracks of all upgraded songs
-- again. It does nothing else to those that have the song's audio.
INSERT OR IGNORE INTO icloud_replacements (old_track_id, song_id, had_file)
SELECT icloud_id, id, '' FROM songs
WHERE COALESCE(icloud_id, '') != '' AND EXISTS (SELECT 1 FROM replaced_files r WHERE r.song_id = songs.id AND r.new_path = songs.filepath AND r.in_icloud);
