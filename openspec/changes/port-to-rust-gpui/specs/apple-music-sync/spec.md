# Spec Delta

## Purpose

Keeps the user's Apple Music library on macOS in step with this library by tracking which songs changed and adding or updating their tracks on request.

## ADDED Requirements

### Requirement: Change tracking
The system SHALL treat a song as unsynced when it is new, or when its name, genre, year, track number, artwork, album assignment or artist credits change, when its album's name, year, genre, artwork or artist credits change, or when one of its artists is renamed. Writing a value identical to the stored one SHALL NOT make a song unsynced.

#### Scenario: Album edit reaches its songs
- **WHEN** an album's genre changes
- **THEN** that album's songs become unsynced and songs on other albums do not

#### Scenario: Album deleted
- **WHEN** an album is deleted
- **THEN** the songs that were on it become unsynced

#### Scenario: Artist renamed
- **WHEN** an artist is renamed
- **THEN** only songs crediting that artist become unsynced

#### Scenario: No real change
- **WHEN** a song's name is saved with the same value
- **THEN** the song stays synced

### Requirement: macOS only
Apple Music sync SHALL be available only on macOS. On other systems the setting SHALL read as off, SHALL be shown disabled with a note that it is only available on macOS, and a sync request SHALL fail with that explanation. On macOS the setting SHALL default to on for a new library.

#### Scenario: Linux
- **WHEN** the app runs on Linux with a database in which the setting was on
- **THEN** the setting reads as off and no sync prompt appears

### Requirement: Sync prompt
While sync is enabled and at least one song is unsynced, the system SHALL show a prompt with Sync and Dismiss actions. Dismissing SHALL hide the prompt until the next successful sync or the next launch.

#### Scenario: Unsynced songs exist
- **WHEN** sync is enabled and a song was just edited
- **THEN** the prompt appears offering to sync

#### Scenario: Dismissed
- **WHEN** the user dismisses the prompt and then edits another song
- **THEN** the prompt stays hidden

### Requirement: Apple Music must be running
Before syncing, the system SHALL check that Apple Music is running. If it is not, the system SHALL ask the user whether to open it. Declining SHALL abort the sync with an explanation. Accepting SHALL open Apple Music and wait a few seconds for it to start, aborting with an explanation if it does not.

#### Scenario: User declines
- **WHEN** Apple Music is closed and the user chooses Cancel
- **THEN** the sync stops and reports that Apple Music must be open to continue

#### Scenario: User accepts
- **WHEN** Apple Music is closed and the user chooses to open it
- **THEN** Apple Music is launched and the sync proceeds once it is running

### Requirement: Syncing a song
For each unsynced song, in the order the songs were created, the system SHALL write the song's tags to its file, then locate its Apple Music track by the saved track identifier, falling back to an exact name-and-artist match. A found track SHALL be updated; otherwise the file SHALL be added as a new track. The song SHALL then be marked synced and the track identifier saved.

#### Scenario: Track never synced before
- **WHEN** neither lookup finds a track
- **THEN** the file is added to Apple Music, its metadata is set, and the result counts it as added

#### Scenario: Track synced earlier
- **WHEN** the saved identifier still resolves to a track
- **THEN** that track is updated and the result counts it as updated

### Requirement: Track metadata sent
The system SHALL set a track's name, artist and album, its genre when the song has one, and its year and track number when present. The album SHALL always be set, so that an empty album name clears it. On an update the track's artwork SHALL be replaced with the song's artwork (or the album's), or removed when there is none.

#### Scenario: Song left its album
- **WHEN** a synced song is removed from its album and synced again with automatic singles off
- **THEN** the track's album is cleared in Apple Music

#### Scenario: Artwork removed
- **WHEN** a song with no artwork of its own or from an album is updated
- **THEN** the track's artwork is removed

### Requirement: Failures stay per song
A failure at any step for one song SHALL mark that song as failed with a message, leave it unsynced, and let the remaining songs proceed. A track lookup that errors SHALL count as a failure and SHALL NOT be treated as "not found", so that no duplicate track is added.

#### Scenario: Lookup error
- **WHEN** the name-and-artist lookup returns an error for a song
- **THEN** the song is reported as failed, nothing is added to Apple Music, and the song stays unsynced

#### Scenario: Tag write fails
- **WHEN** a song's file cannot be tagged
- **THEN** that song is reported as failed and the next song is still synced

### Requirement: Sync result
The system SHALL report, after a sync, how many songs were processed, added, updated and failed. With no failures it SHALL hide the prompt and confirm the counts. With failures it SHALL keep the prompt, show how many of the total failed, and offer to retry. While a sync runs, the prompt SHALL show progress and its actions SHALL be disabled.

#### Scenario: All succeeded
- **WHEN** five songs sync, two added and three updated
- **THEN** the user sees a confirmation naming 5 synced, 2 added and 3 updated, and the prompt disappears

#### Scenario: Some failed
- **WHEN** one of five songs fails
- **THEN** the prompt reads "1 of 5 songs failed" and offers "Retry Sync"

#### Scenario: Sync disabled
- **WHEN** a sync is requested while the setting is off
- **THEN** nothing is sent to Apple Music and the result reports zero songs

### Requirement: Song text never becomes script code
Song names, artist names, album names, genres and file paths SHALL reach Apple Music as data only. No such value SHALL be able to alter the commands the system issues, whatever characters it contains.

#### Scenario: Hostile song name
- **WHEN** a song is named `" & (do shell script "id") & "`
- **THEN** the track is given exactly that name and no other command runs
