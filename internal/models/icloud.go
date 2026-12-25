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

// ICloudEdit has the fields to change in Apple Music. nil leaves a field alone, and a zero
// value clears it.
type ICloudEdit struct {
	Title, Artist, Album, AlbumArtist, Genre, Composer *string
	Year, TrackNumber                                  *int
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
	// Values and ChangeCount belong together: they are the song as of the push.
	Values      ICloudTags
	ChangeCount int64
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
