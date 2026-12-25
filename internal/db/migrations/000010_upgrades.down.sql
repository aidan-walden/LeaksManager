DROP TABLE icloud_replacements;
ALTER TABLE icloud_uploads DROP COLUMN file;
DROP TABLE replaced_files;
DROP TABLE song_upgrades;
ALTER TABLE catalog_downloads DROP COLUMN length;
ALTER TABLE catalog_downloads DROP COLUMN availability;
ALTER TABLE catalog_downloads DROP COLUMN quality;
