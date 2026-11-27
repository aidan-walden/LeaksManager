# Spec Delta

## Purpose

Defines where the library's database and uploaded files live, how the database schema is brought up to date, and how stored file paths are kept inside the uploads folder.

## ADDED Requirements

### Requirement: Data location
A release build SHALL keep the database (`local.db`) and the `uploads/` folder in a per-user application data directory named `leaks-manager`; on macOS this SHALL be the same directory that earlier releases of the app used. A development build SHALL keep them in a project-local directory instead, so development never touches the user's real library. An environment variable SHALL override the location in either build.

#### Scenario: Upgrade on macOS
- **WHEN** a user who ran an earlier release on macOS starts the new app
- **THEN** their existing songs, albums, artists, producers, settings and artwork appear without any import step

#### Scenario: First run
- **WHEN** the app starts with no data directory
- **THEN** it creates the directory, an empty library, and the `uploads/songs` and `uploads/artwork` folders

#### Scenario: Development build
- **WHEN** a development build runs on a machine that also has a release library
- **THEN** the release library is not read or modified

### Requirement: Schema migrations
On startup the system SHALL apply, in order, every schema migration newer than the database's recorded version, each one atomically, and SHALL record the version as a single row holding the latest applied version. Starting again SHALL apply nothing and lose no data. The migrations SHALL be available to a release build without any file beside the executable.

#### Scenario: Fresh database
- **WHEN** the app starts with an empty database
- **THEN** all tables and triggers exist and the recorded version is the latest

#### Scenario: Restart
- **WHEN** the app starts on an up-to-date database that contains data
- **THEN** no migration runs and the data is unchanged

#### Scenario: Interrupted migration
- **WHEN** the recorded state says a migration was left unfinished
- **THEN** the app refuses to continue and tells the user which version is affected

### Requirement: Databases from before version tracking
For a database that has library tables but no version record, the system SHALL work out which migrations it already contains from its structure and SHALL apply only the later ones.

#### Scenario: Old database missing the newest migrations
- **WHEN** such a database has the songs table but no album single flag
- **THEN** the missing migrations are applied and the existing rows survive

#### Scenario: Old database already current
- **WHEN** such a database already has every structural change
- **THEN** it is stamped with the matching version and no migration is re-run

### Requirement: Referential cleanup
Deleting a song, album, artist, producer or alias SHALL remove the credit and restriction rows that refer to it, and deleting an album SHALL detach its songs rather than delete them.

#### Scenario: Song deleted
- **WHEN** a song is deleted
- **THEN** no artist or producer credit row for it remains

### Requirement: Case-insensitive name matching
Wherever names are matched without regard to case (artists, albums, producer aliases), the comparison SHALL handle non-ASCII letters.

#### Scenario: Accented name
- **WHEN** an artist "Émile" exists and a file's artist tag is "ÉMILE"
- **THEN** the tag is recognized as the existing artist

### Requirement: Stored paths stay inside uploads
File paths SHALL be stored relative to the data directory, with forward slashes, under `uploads/`. Before any file is read, written, deleted or revealed through a stored path, the system SHALL reject a path that is empty, absolute, contains a parent-directory step that leaves the root, or falls outside `uploads/`. A leading slash on an otherwise valid stored path SHALL be tolerated.

#### Scenario: Traversal attempt
- **WHEN** a stored path reads `uploads/../local.db`
- **THEN** the operation is refused and no file outside `uploads/` is touched

#### Scenario: Legacy leading slash
- **WHEN** a stored path reads `/uploads/songs/a.mp3`
- **THEN** it resolves to `uploads/songs/a.mp3` inside the data directory

### Requirement: Stored filenames
A file saved into uploads SHALL be named from a timestamp, a random token and the original filename. An original filename that is empty, contains a path separator or a NUL character, or is `.` or `..` SHALL be rejected.

#### Scenario: Filename with a separator
- **WHEN** a file is offered with the name `a/b.mp3`
- **THEN** it is rejected and nothing is written

#### Scenario: Normal filename
- **WHEN** `song.mp3` is saved as a song
- **THEN** it is stored under `uploads/songs/` with a name ending in `-song.mp3`
