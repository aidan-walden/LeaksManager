# Spec Delta

## Purpose

Lets the user keep a library of songs, albums, artists and producers, with ordered credits between them, and view, create, edit and delete those entries.

## ADDED Requirements

### Requirement: Song list
The system SHALL list songs newest first in pages of 25, showing each song's title, its artist names and its album name, together with the total song count and controls to move between pages.

#### Scenario: First page on launch
- **WHEN** the library holds 60 songs and the user opens the Songs view
- **THEN** the 25 most recently added songs are shown and the pager reports 3 pages

#### Scenario: Page disappears after a deletion
- **WHEN** the user is on the last page, which holds one song, and deletes that song
- **THEN** the view moves to the new last page instead of showing an empty page

#### Scenario: Library becomes empty
- **WHEN** the last remaining song is deleted
- **THEN** the view shows the first page with no rows

### Requirement: Song detail preview
The system SHALL show a preview for a song when the user hovers its title, containing the title, the artist names, the producer names prefixed with "Prod.", the album name, and the album artwork when the album has any.

#### Scenario: Song with producers and album artwork
- **WHEN** the user hovers the title of a song credited to two producers on an album that has artwork
- **THEN** the preview shows both producer names after "Prod.", the album name and the album artwork

#### Scenario: Song with no producers or album
- **WHEN** the user hovers the title of a song with no producers and no album
- **THEN** the preview shows only the title and the artist names

### Requirement: Ordered credits
The system SHALL keep the order in which artists are credited on a song or album, and producers on a song, and SHALL use that order wherever the names are displayed or written, joined with a comma and a space.

#### Scenario: Credit order is not id order
- **WHEN** a song is saved with artist B selected before artist A, where A was created first
- **THEN** the song's artist text reads "B, A"

### Requirement: Editing a song
The system SHALL let the user edit a song's name, artists, producers, album, single status and track number. Saving SHALL replace the song's full state: an album or track number left empty is removed from the song. Saving with nothing changed SHALL NOT modify the library or the audio file.

#### Scenario: Clearing the track number
- **WHEN** the user empties the track number of a song that had one and saves
- **THEN** the song has no track number

#### Scenario: Removing the album
- **WHEN** the user clears the album of a song and saves
- **THEN** the song belongs to no album

#### Scenario: Nothing changed
- **WHEN** the user opens the edit dialog and saves without changing a field
- **THEN** the song's record and its audio file are left untouched

#### Scenario: Tags are written after a save
- **WHEN** the user saves a changed song
- **THEN** the song's audio file is rewritten with the new tags, and a failure to write them is reported to the user without undoing the save

### Requirement: Album chosen by name
When a song is saved with an album name, the system SHALL attach the song to the existing album whose name matches without regard to case and whose ordered artist list equals the song's, and SHALL otherwise create a new album with that name and those artists. A new album created this way SHALL take the song's artwork. The album picker SHALL offer existing albums that are not singles and SHALL accept a typed name.

#### Scenario: Matching album exists
- **WHEN** a song by artist A is saved with album name "blue" and an album "Blue" by artist A exists
- **THEN** the song joins the existing album and no album is created

#### Scenario: Same name, different artists
- **WHEN** a song by artist B is saved with album name "Blue" and the only album "Blue" is by artist A
- **THEN** a new album "Blue" by artist B is created and the song joins it

#### Scenario: New album inherits artwork
- **WHEN** a song that has its own artwork is saved with an album name that matches no album
- **THEN** the new album uses the song's artwork

### Requirement: Singles
The system SHALL let the user mark a song as a single. Doing so SHALL set the album name to "<song name> - Single" and the track number to 1, lock both fields, and mark the resulting album as a single. Unmarking SHALL restore the album name and track number the user had before.

#### Scenario: Marking a single
- **WHEN** the user ticks "Song is a single" on a song named "Night" and saves
- **THEN** the song belongs to an album named "Night - Single" that is marked as a single, with track number 1

#### Scenario: Unmarking restores earlier values
- **WHEN** the user ticks and then unticks "Song is a single" on a song that was track 4 of "Blue"
- **THEN** the form shows album "Blue" and track 4 again

#### Scenario: Track number needs an album
- **WHEN** a song has no album name and is not a single
- **THEN** the track number field is disabled

#### Scenario: Track total shown
- **WHEN** the album name in the form matches an album with 12 songs
- **THEN** the form shows the track number as "of 12", and "of 1" for a single

### Requirement: Deleting a song
The system SHALL delete a song on request, removing its artist and producer credits and its audio file from the uploads folder. A file that cannot be removed SHALL NOT prevent the song from being deleted.

#### Scenario: Song and file removed
- **WHEN** the user deletes a song
- **THEN** the song no longer appears, its credits are gone, and its audio file is removed from disk

#### Scenario: File already missing
- **WHEN** the user deletes a song whose audio file no longer exists
- **THEN** the song is still deleted

### Requirement: Reveal a song's file
The system SHALL let the user reveal a song's audio file in the operating system's file manager.

#### Scenario: Reveal from the song menu
- **WHEN** the user chooses "Show in File Explorer" for a song
- **THEN** the file manager opens at the song's audio file

### Requirement: Creating and editing albums
The system SHALL let the user create an album with a name, at least one artist, an optional year, an optional genre and optional artwork, and edit the same fields later. Editing SHALL clear a year or genre left empty and SHALL keep the existing artists when none are selected.

#### Scenario: Album needs an artist
- **WHEN** the user creates an album with no artist
- **THEN** the album is not created and the user is told an album must have at least one artist

#### Scenario: Editing rewrites the songs' tags
- **WHEN** the user changes an album's genre and saves
- **THEN** every song on the album has its audio file rewritten, and the number of files that could not be written is reported

#### Scenario: Editing with nothing changed
- **WHEN** the user saves an album's edit dialog without changing a field or picking new artwork
- **THEN** no record and no audio file is modified

#### Scenario: New artwork reaches the files
- **WHEN** the user picks new artwork for an existing album and saves
- **THEN** the album shows the new artwork and the songs that inherit it carry it in their files

### Requirement: Album list
The system SHALL show all albums newest first as cards with artwork (or a default image), name and artist names, and SHALL know each album's song count.

#### Scenario: Album without artwork
- **WHEN** an album has no artwork
- **THEN** its card shows the default album image

### Requirement: Deleting an album
The system SHALL delete an album on request while keeping its songs. The songs SHALL be left without an album, and their audio files SHALL stop carrying the deleted album's tags.

#### Scenario: Songs survive
- **WHEN** the user deletes an album with three songs
- **THEN** the three songs remain in the library with no album, and the album's artist credits are gone

#### Scenario: A file cannot be rewritten
- **WHEN** an album is deleted and one of its songs has a file that cannot be written
- **THEN** the album is still deleted and the user is told one song's tags could not be written

### Requirement: Artists
The system SHALL let the user create an artist with a name and optional career start and end years, and SHALL list all artists as cards.

#### Scenario: Create an artist
- **WHEN** the user creates an artist named "Ada" with career start 2016
- **THEN** "Ada" appears in the artist list and can be chosen in song, album and alias forms

### Requirement: Producers and aliases
The system SHALL let the user create, edit and delete producers. A producer has a name and any number of aliases; each alias MAY be restricted to chosen artists. Aliases with a blank name SHALL be discarded on save. Saving an edit SHALL replace the producer's whole alias list.

#### Scenario: Producer card
- **WHEN** a producer has aliases "Metro" and "MB"
- **THEN** its card lists both aliases, and a producer with none shows "No aliases"

#### Scenario: Alias already used
- **WHEN** the user saves a producer with alias "metro" while another producer has alias "Metro"
- **THEN** the save is rejected with a message that the alias already exists for another producer

#### Scenario: Keeping its own alias
- **WHEN** the user edits a producer and saves without changing its existing alias
- **THEN** the save succeeds

#### Scenario: Renaming rewrites tags
- **WHEN** the user renames a producer credited on five songs
- **THEN** those five songs' audio files are rewritten, and files that could not be written are counted and reported

#### Scenario: Deleting a producer
- **WHEN** the user deletes a producer
- **THEN** its aliases, their artist restrictions and its song credits are removed, and the songs remain

### Requirement: Views reflect changes
The system SHALL show the current library after every create, edit, delete or import without requiring a restart, including when an action only partly succeeded.

#### Scenario: After a failed save
- **WHEN** a save changes the record but a later step of the same action fails
- **THEN** the dialog stays open, the error is shown, and the lists behind it show the changed record
