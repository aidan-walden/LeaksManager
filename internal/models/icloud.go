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
	Revision uint32
	Full     bool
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
