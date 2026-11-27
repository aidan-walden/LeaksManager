# Spec Delta

## Purpose

Reads tags from audio files and writes the library's view of a song back into its file, so the files stay correct for other players without losing information the library does not hold.

## ADDED Requirements

### Requirement: Reading tags
The system SHALL read from an audio file its title, artist, album, year, genre, track number, duration in fractional seconds, and the first embedded image with its image type. A duration that is missing or not positive SHALL be reported as absent.

#### Scenario: Fully tagged file
- **WHEN** a file carries all of those tags and a cover image
- **THEN** every field is returned, including the image bytes and whether it is PNG or JPEG

#### Scenario: Untagged file
- **WHEN** a readable audio file carries no tags
- **THEN** every tag field is absent and the duration is still returned

### Requirement: Tag contents written from the library
The system SHALL write to a song's file its title, its artist names, the album artist (the album's artists, or the song's artists when there is no album), the album name, the genre (the song's, else the album's), the year, and the cover image (the song's artwork, else the album's).

#### Scenario: Genre falls back to the album
- **WHEN** a song has no genre and its album's genre is "Rap"
- **THEN** the file's genre tag is "Rap"

#### Scenario: Album artist differs from song artist
- **WHEN** a song by A and B sits on an album by A
- **THEN** the file's artist tag is "A, B" and its album artist tag is "A"

#### Scenario: Cover image type
- **WHEN** the artwork file's name ends in ".png"
- **THEN** the cover is embedded as PNG, and as JPEG for any other name

### Requirement: Album name and track numbers
For a song on an album the system SHALL write the album name, the song's track number when it has one, and the album's song count as the track total. For a song with no album the system SHALL write album "<song name> - Single" with track 1 of 1 when the "automatically make singles" setting is on, and SHALL write no album and no track number when it is off.

#### Scenario: Album track
- **WHEN** a song is track 3 on an album of 10 songs
- **THEN** the file is tagged track 3 of 10, whatever the singles setting is

#### Scenario: Automatic single
- **WHEN** a song named "Night" has no album and the setting is on
- **THEN** the file is tagged album "Night - Single", track 1 of 1

#### Scenario: No album, setting off
- **WHEN** a song has no album and the setting is off
- **THEN** no album name and no track number are written

### Requirement: Producer credits in tags
The system SHALL write a song's producer names, joined in credit order, to the composer field of MP3 and M4A files and to the PRODUCER field of FLAC and OGG files. A song with no producers SHALL have no such value written.

#### Scenario: Two producers on an MP3
- **WHEN** a song credited to producers P and Q is written to an MP3 file
- **THEN** the file's composer tag reads "P, Q"

### Requirement: Existing tags are preserved
Writing SHALL change only the tags the library has a value for. Tags the system does not manage, and managed tags for which the library holds no value, SHALL keep what the file already had.

#### Scenario: Unmanaged tag survives
- **WHEN** a file with a comment tag is rewritten
- **THEN** the comment tag is unchanged

#### Scenario: Emptied genre
- **WHEN** a song's genre is empty in the library but the file has genre "Rock"
- **THEN** the file still has genre "Rock" after a write

### Requirement: Clearing tags after an album is deleted
When a song's album is deleted, the system SHALL remove from the song's file the album name, genre, track number, track total and cover image, except for any of those the song still has a value for.

#### Scenario: Album tags removed
- **WHEN** an album is deleted and its song has no genre or artwork of its own and singles are not automatic
- **THEN** the file no longer carries an album, genre, track number, track total or cover

#### Scenario: Song keeps its own values
- **WHEN** the deleted album's song has its own artwork
- **THEN** the file's cover is the song's artwork

### Requirement: Audio is not altered
Writing tags SHALL NOT re-encode or otherwise change the audio stream.

#### Scenario: Round trip
- **WHEN** tags are written to an MP3, an M4A, a FLAC and an OGG file and each is read back
- **THEN** the written tags, cover and producers are returned and each file's duration is unchanged

### Requirement: Supported formats
The system SHALL write tags to MP3 files, MP4 audio files (.m4a, .mp4, .m4b, .m4p), FLAC files and OGG files (.ogg, .oga). A write to any other file type SHALL fail with a message naming the unsupported type.

#### Scenario: WAV file
- **WHEN** tags are written to a song stored as a .wav file
- **THEN** the write fails and reports that writing is not supported for .wav

### Requirement: A failed write does no damage
A failed tag write SHALL leave the original file as it was and SHALL leave no temporary file behind.

#### Scenario: Corrupt file
- **WHEN** a tag write is attempted on a file that cannot be parsed
- **THEN** the file's bytes are unchanged and the folder holds no leftover temporary file

### Requirement: Write failures are reported, not fatal
A tag write for one song SHALL report success or a failure message. A tag write for many songs SHALL attempt every song and report how many failed. Neither SHALL undo the library change that triggered it.

#### Scenario: One of several fails
- **WHEN** an album of four songs is rewritten and one file is missing
- **THEN** three files are updated and the user is told tags could not be written to 1 song
