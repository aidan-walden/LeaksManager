package models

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
	File        string // the stored path of the audio
}

// ICloudReplacementState says how far the replacement of a track is. The migration that
// creates icloud_replacements explains the states.
type ICloudReplacementState string

const (
	ReplacementWanted    ICloudReplacementState = "wanted"
	ReplacementUploading ICloudReplacementState = "uploading"
	ReplacementUploaded  ICloudReplacementState = "uploaded"
	ReplacementLinked    ICloudReplacementState = "linked"
)

// ICloudReplacement is a track whose audio was replaced in the app, but not in iCloud yet.
type ICloudReplacement struct {
	OldID         string
	SongID        *int64 // nil if the song was deleted here
	HadFile       string // stored path of what the old track has
	State         ICloudReplacementState
	OldDurationMS int

	// The upload:
	Title      string
	DurationMS int
	OldTags    ICloudTags // what the old track said then
	SentFile   string
	SentHash   string   // of the whole file, with its tags
	Before     []uint32 // CloudIDs of tracks with that title that aren't the new one
	NewCloudID uint32   // or 0
	NewTrackID string
	Push       ICloudPush
	AdoptedAt  int64 // 0 if the upload reported that it is complete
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
