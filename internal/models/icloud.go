package models

import "slices"

// ICloudTags are the values of a song in the iCloud Music Library that the app also has.
// They are stored as JSON, so a renamed key would look like an edit in Apple Music.
type ICloudTags struct {
	Title       string `json:"title"`
	Artist      string `json:"artist"`
	Album       string `json:"album"`
	AlbumArtist string `json:"albumArtist"`
	Genre       string `json:"genre"`
	Composer    string `json:"composer"`
	Year        int    `json:"year"`
	TrackNumber int    `json:"trackNumber"`
}

// ICloudTrack is a song in the iCloud Music Library.
type ICloudTrack struct {
	ID         string // "i.…", the same for as long as the song is there
	CloudID    uint32 // the number that Apple's list of deletions uses
	Tags       ICloudTags
	DurationMS int
	Artwork    string // changes with the artwork, or "" if Apple doesn't say
}

// ICloudChanges is what changed in the iCloud Music Library since a revision, or if Full,
// all that is in it.
type ICloudChanges struct {
	Tracks   []ICloudTrack
	Deleted  []uint32 // CloudIDs; empty if Full
	Unready  []uint32 // CloudIDs of songs that have no ID yet
	Since    uint32   // the revision that Apple was asked for changes since
	Revision uint32
	Full     bool
}

// ICloudKind says what a song in the iCloud Music Library is.
type ICloudKind string

const (
	ICloudUploaded    ICloudKind = "uploaded"
	ICloudFromCatalog ICloudKind = "catalog"
	ICloudUnclear     ICloudKind = "unclear"  // Apple says neither
	ICloudNotFound    ICloudKind = "notfound" // not in the library
)

// ICloudLookup is the answer about one song.
type ICloudLookup struct {
	Kind ICloudKind
	Err  error // The other songs' answers are still good.
}

// ICloudEdit has some of a song's values, such as the ones to change in Apple Music. A zero
// value clears a field, and nil says nothing about it. The JSON keys are those of ICloudTags.
type ICloudEdit struct {
	Title       *string `json:"title,omitempty"`
	Artist      *string `json:"artist,omitempty"`
	Album       *string `json:"album,omitempty"`
	AlbumArtist *string `json:"albumArtist,omitempty"`
	Genre       *string `json:"genre,omitempty"`
	Composer    *string `json:"composer,omitempty"`
	Year        *int    `json:"year,omitempty"`
	TrackNumber *int    `json:"trackNumber,omitempty"`
}

// Apply makes the edit in tags.
func (e ICloudEdit) Apply(tags *ICloudTags) {
	apply(&tags.Title, e.Title)
	apply(&tags.Artist, e.Artist)
	apply(&tags.Album, e.Album)
	apply(&tags.AlbumArtist, e.AlbumArtist)
	apply(&tags.Genre, e.Genre)
	apply(&tags.Composer, e.Composer)
	apply(&tags.Year, e.Year)
	apply(&tags.TrackNumber, e.TrackNumber)
}

func apply[T any](field, value *T) {
	if value != nil {
		*field = *value
	}
}

// ICloudPush is what to do with a song's track in a push.
type ICloudPush struct {
	ID string // of the song's track, or "" to upload the song
	// Known means that the sync to the app has seen the track in this account.
	Known bool
	// Edit has what changed here since both sides agreed. It is nil if that is not known, and
	// then everything is sent.
	Edit *ICloudEdit
	// MadeUp says that Edit has values that the app makes up, such as the name of a single. They
	// must only replace what Apple has right now, not at the start of a long push.
	MadeUp bool
	// The rest belongs together: it is the song as of the push. Values is all that Apple can
	// get, and Base what the song itself says that Apple has after the push.
	Values      ICloudTags
	Base        ICloudEdit
	ChangeCount int64
	Synced      bool   // Apple Music has all of the values.
	File        string // the stored path of the audio, or "" if nobody knows which one the track has
	Found       bool   // The track was found by its details and its sound: Apple never said that it is this upload.
	// EarlierMS is for a song that has no known track, and may have to be found by its name: the
	// lengths of its earlier files.
	EarlierMS []int
}

// ICloudReplacementState says how far the replacement of a track is. The migration that
// creates icloud_replacements explains the states.
type ICloudReplacementState string

const (
	ReplacementWanted    ICloudReplacementState = "wanted"
	ReplacementElsewhere ICloudReplacementState = "elsewhere"
	ReplacementKept      ICloudReplacementState = "kept"
	ReplacementUploading ICloudReplacementState = "uploading"
	ReplacementUploaded  ICloudReplacementState = "uploaded"
	ReplacementLinked    ICloudReplacementState = "linked"
)

// ICloudReplacement is a track whose audio was replaced in the app, but not in iCloud yet.
type ICloudReplacement struct {
	OldID         string
	HadFile       string // stored path of what the old track has, or "" if nobody has listened to it yet
	State         ICloudReplacementState
	OldDurationMS int
	NoFileSince   int64             // Unix seconds, or 0: since when Apple has no file for the old track
	Version       *ICloudNewVersion // for the last three states
}

// SongAudio is a file that a song has or had.
type SongAudio struct {
	File string // stored path
	Path string // full, or "" if it is gone
	Hash string // audio.Hash, or "" if nobody knows
}

// ICloudNewVersion is an upload that is to take the place of a track.
type ICloudNewVersion struct {
	ID        int64 `json:"-"`
	OldID     string
	StartedAt int64
	Tags      ICloudTags // that the track gets
	// TempTitle is the title that was sent instead, or "". Apple would take the upload for the old
	// track otherwise. The app renames the new track before it links that.
	TempTitle  string
	OldTags    ICloudTags // what the old track said, as far as the new one has that
	DurationMS int
	File       string // stored path
	Hash       string // of the whole file, with its tags: the user can edit those later
	Audio      string // audio.Hash of the file, or "" if it can't be decoded
	Found      bool   // like that of ICloudPush
	OldAudio   string // audio.Hash of the old track, after its audio was found to be the replaced one
	// Before has the CloudIDs of similar tracks that are something else.
	Before []uint32
	Push   ICloudPush
	// Both are empty until Apple says which track it is, or it is found.
	CloudID uint32
	TrackID string
}

// Sent returns what the upload said.
func (v ICloudNewVersion) Sent() ICloudTags {
	tags := v.Tags
	if v.TempTitle != "" {
		tags.Title = v.TempTitle
	}
	return tags
}

// MayBe reports whether a track can be this upload. If nobody knows its number, any similar
// track that wasn't there before can be: the user can have edited it already.
func (v ICloudNewVersion) MayBe(track ICloudTrack) bool {
	switch {
	case track.ID == v.OldID || slices.Contains(v.Before, track.CloudID):
		return false
	case v.CloudID != 0:
		return track.CloudID == v.CloudID
	}
	return max(track.DurationMS, v.DurationMS)-min(track.DurationMS, v.DurationMS) < 2000 &&
		(track.Tags.Title == v.Tags.Title || track.Tags.Title == v.Sent().Title || track.Tags.Artist != "" && track.Tags.Artist == v.Tags.Artist)
}

// ICloudSyncState says what the sync from the iCloud Music Library is doing.
type ICloudSyncState string

const (
	ICloudSyncOff      ICloudSyncState = "off"
	ICloudSyncIdle     ICloudSyncState = "idle"
	ICloudSyncChecking ICloudSyncState = "checking"
	ICloudSyncLoading  ICloudSyncState = "loading" // Done of Total songs
	ICloudSyncFailed   ICloudSyncState = "failed"  // tries again by itself
	ICloudSyncExpired  ICloudSyncState = "expired" // waits for a sign-in
)

type ICloudSyncStatus struct {
	SignedIn bool            `json:"signedIn"`
	Enabled  bool            `json:"enabled"` // for the account that is signed in
	State    ICloudSyncState `json:"state"`
	Done     int             `json:"done"`
	Total    int             `json:"total"`
	Waiting  int             `json:"waiting"` // songs that failed and will be tried again
	Error    *string         `json:"error"`
	SyncedAt *int64          `json:"syncedAt"` // Unix seconds
	// LibraryChanges counts the changes that the sync made to the library since the start.
	LibraryChanges int64 `json:"libraryChanges"`
	// Revision grows with each status, because events can overtake a call's answer.
	Revision int64 `json:"revision"`
}
