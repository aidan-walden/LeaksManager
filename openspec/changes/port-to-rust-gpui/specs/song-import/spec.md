# Spec Delta

## Purpose

Brings audio files into the library: copies them in, reads their tags, resolves artists, albums, artwork and producers with the user's help, and creates the songs.

## ADDED Requirements

### Requirement: File intake
The system SHALL import audio files that the user drops on the Songs view, or on an album card to import into that album. Each file SHALL be copied into the uploads folder under a unique name that ends with the original filename; the original file SHALL NOT be moved or modified. An album card SHALL accept audio files only.

#### Scenario: Drop on the Songs view
- **WHEN** the user drops two audio files on the Songs view
- **THEN** both are copied into the songs uploads folder and the originals are unchanged

#### Scenario: Two files with the same name
- **WHEN** one import contains two files that are both named "track.mp3"
- **THEN** both are stored and neither overwrites the other

#### Scenario: Drop on an album card
- **WHEN** the user drops an audio file on an album's card
- **THEN** the file is imported into that album

### Requirement: Metadata extraction
The system SHALL read each imported file's title, artist, album, year, genre, track number, duration and embedded artwork. A file whose tags cannot be read SHALL still be imported, with no metadata.

#### Scenario: Unreadable file
- **WHEN** the user imports a file that is not recognizable audio
- **THEN** the file is stored and a song is created whose name is the original filename

### Requirement: Artist parsing
The system SHALL split a file's artist tag into separate names on commas, ampersands, semicolons and the words "feat", "feat.", "ft", "ft." and "featuring" (in any letter case, with whitespace on both sides). Names SHALL be trimmed, kept in order, and repeated names with identical letter case SHALL be dropped.

#### Scenario: Mixed delimiters
- **WHEN** the artist tag is "A, B & C feat. D"
- **THEN** the parsed artists are A, B, C, D in that order

#### Scenario: Repeated name
- **WHEN** the artist tag is "A; A; a"
- **THEN** the parsed artists are A and a

#### Scenario: Empty tag
- **WHEN** the artist tag is missing or only whitespace
- **THEN** no artists are parsed

### Requirement: Artist mapping
When parsed artist names match no existing artist (compared without regard to case), the system SHALL ask the user, for each such name, either to create a new artist (the default) or to map the name to an existing artist, before any song is created.

#### Scenario: Create new by default
- **WHEN** an import contains the unknown artist "Zed" and the user confirms the dialog unchanged
- **THEN** an artist "Zed" is created and credited on the song

#### Scenario: Map to existing
- **WHEN** the user maps the unknown name "Zedd" to the existing artist "Zed"
- **THEN** the song is credited to "Zed" and no artist is created

#### Scenario: All artists known
- **WHEN** every parsed artist already exists
- **THEN** no mapping dialog is shown

### Requirement: Cancelling artist mapping
When the user cancels the mapping dialog, the system SHALL discard the files that had unknown artists, removing their stored copies, and SHALL import the remaining files.

#### Scenario: Some files unaffected
- **WHEN** an import has one file with an unknown artist and one with known artists, and the user cancels
- **THEN** the first file's copy is deleted, and the second file is imported

#### Scenario: Every file affected
- **WHEN** every file in the import has an unknown artist and the user cancels
- **THEN** all stored copies are deleted and no song is created

### Requirement: Album linking
When no target album was chosen, the system SHALL link a file to the existing album whose name equals the file's album tag without regard to case. When a target album was chosen, the system SHALL use it for every file and ignore the album tags.

#### Scenario: Tag matches an album
- **WHEN** a file tagged with album "BLUE" is dropped on the Songs view and an album "Blue" exists
- **THEN** the song is created on the album "Blue"

#### Scenario: Target album wins
- **WHEN** a file tagged with album "Blue" is dropped on the card of album "Red"
- **THEN** the song is created on "Red"

### Requirement: Artwork choice
When imported files carry embedded artwork and album artwork could be inherited instead, the system SHALL ask the user whether to use the embedded artwork or inherit from the album, stating how many files have artwork. Inheriting is possible when a target album was chosen or when a file with artwork was linked to an album. When no inheriting is possible, embedded artwork SHALL be used without asking.

#### Scenario: Choice offered
- **WHEN** three files with embedded artwork are dropped on an album card
- **THEN** the user is asked to choose between "Use Embedded Artwork" and "Inherit from Album" for 3 files

#### Scenario: No album involved
- **WHEN** a file with embedded artwork and no album is dropped on the Songs view
- **THEN** the song uses the embedded artwork and no question is asked

#### Scenario: Choice comes before mapping
- **WHEN** an import needs both the artwork choice and artist mapping
- **THEN** the artwork question is asked first and the mapping dialog follows

#### Scenario: Inherit chosen
- **WHEN** the user chooses to inherit and the album has artwork
- **THEN** the song uses the album's artwork

### Requirement: Song creation from a file
The system SHALL create one song per imported file. The name SHALL be the title tag, or the original filename when there is none. Genre, and year, track number and duration when positive, SHALL come from the tags. The track number SHALL be omitted when the "clear track number on upload" setting is on. A file with no known artists that has an album SHALL take the album's artists.

#### Scenario: Track number cleared by setting
- **WHEN** the setting is on and a file tagged as track 7 is imported
- **THEN** the song has no track number

#### Scenario: Artists inherited from the album
- **WHEN** a file with no artist tag is imported into an album by artists A and B
- **THEN** the song is credited to A and B in that order

#### Scenario: Tags written after creation
- **WHEN** a song is created from an import
- **THEN** its stored file is rewritten with the library's tags, and a failure to write them leaves the song in place

### Requirement: Producer matching from the filename
The system SHALL credit producers whose name or alias appears in the original filename, compared in lower case without the extension. Longer terms SHALL be tried first, whole-word occurrences before plain substrings, and a stretch of the filename already matched SHALL NOT match another term. An alias restricted to artists SHALL count only when the song has one of those artists.

#### Scenario: Longest term wins
- **WHEN** producers "Metro" and "Metro Boomin" exist and the filename is "song (prod. metro boomin).mp3"
- **THEN** only "Metro Boomin" is credited

#### Scenario: Restricted alias
- **WHEN** alias "MB" is restricted to artist A and a file named "x mb.mp3" is imported for artist B
- **THEN** the alias does not match

#### Scenario: Substring fallback
- **WHEN** producer "wheezy" exists and the filename is "trackwheezybeat.mp3"
- **THEN** "wheezy" is credited

### Requirement: Failed imports leave no orphans
The system SHALL remove the stored copy of any file that does not become a song. A file that fails SHALL NOT stop the other files in the same import.

#### Scenario: One file fails
- **WHEN** one of three files cannot be turned into a song
- **THEN** its stored copy is removed and the other two songs are created

#### Scenario: The whole import fails
- **WHEN** song creation fails before any song is created
- **THEN** every stored copy from that import is removed and the error is shown
