// Package models holds the data types that cross the Go/renderer boundary.
//
// JSON contract: a nullable output field is a pointer without omitempty, so it serialises
// as null. Output slices must never be nil, so they serialise as [] instead of null.
// Optional input fields are pointers with omitempty: nil means the renderer left them out.
package models

type ArtworkData struct {
	Data     string `json:"data"` // base64
	MimeType string `json:"mimeType"`
}

type ExtractedMetadata struct {
	Title       *string      `json:"title"`
	Artist      *string      `json:"artist"`
	Album       *string      `json:"album"`
	Year        *int         `json:"year"`
	Genre       *string      `json:"genre"`
	TrackNumber *int         `json:"trackNumber"`
	Duration    *float64     `json:"duration"` // seconds
	Artwork     *ArtworkData `json:"artwork"`
}

type Artist struct {
	ID              int64   `json:"id"`
	Name            string  `json:"name"`
	Image           *string `json:"image"`
	CareerStartYear *int    `json:"careerStartYear"`
	CareerEndYear   *int    `json:"careerEndYear"`
	CreatedAt       int64   `json:"createdAt"`
	UpdatedAt       int64   `json:"updatedAt"`
}

type Album struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	ArtworkPath *string `json:"artworkPath"`
	Genre       *string `json:"genre"`
	Year        *int    `json:"year"`
	IsSingle    bool    `json:"isSingle"`
	CreatedAt   int64   `json:"createdAt"`
	UpdatedAt   int64   `json:"updatedAt"`
}

type AlbumWithArtists struct {
	Album
	Artists []Artist `json:"artists"`
}

type AlbumSummary struct {
	AlbumWithArtists
	SongCount int `json:"songCount"`
}

type Song struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	AlbumID      *int64   `json:"albumId"`
	ArtworkPath  *string  `json:"artworkPath"`
	Genre        *string  `json:"genre"`
	Year         *int     `json:"year"`
	TrackNumber  *int     `json:"trackNumber"`
	Duration     *float64 `json:"duration"`
	Filepath     string   `json:"filepath"`
	AppleMusicID *string  `json:"appleMusicId,omitempty"`
	ICloudID     *string  `json:"-"`
	// DeletedInAppleMusic keeps the song from being uploaded again until the user asks for it.
	DeletedInAppleMusic bool  `json:"deletedInAppleMusic"`
	ChangeCount         int64 `json:"-"` // goes up with every change that has to be pushed
	CreatedAt           int64 `json:"createdAt"`
	UpdatedAt           int64 `json:"updatedAt"`
}

type SongReadable struct {
	Song
	Artist    string     `json:"artist"` // artist names joined with ", "
	Artists   []Artist   `json:"artists"`
	Producers []Producer `json:"producers"`
	Album     *Album     `json:"album"`
}

type SongProcessingResult struct {
	SongID  int64  `json:"songId"`
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

type BatchResult struct {
	SongsFailed int `json:"songsFailed"`
}

type SyncStatus string

const (
	SyncFailed  SyncStatus = "failed"
	SyncAdded   SyncStatus = "added"
	SyncUpdated SyncStatus = "updated"
)

type SyncItemResult struct {
	SongID       int64      `json:"songId"`
	SongName     string     `json:"songName"`
	Status       SyncStatus `json:"status"`
	AppleMusicID string     `json:"appleMusicId,omitempty"`
	ErrorMessage string     `json:"errorMessage,omitempty"`
}

type SyncResult struct {
	TotalSongs   int              `json:"totalSongs"`
	SuccessCount int              `json:"successCount"`
	FailureCount int              `json:"failureCount"`
	AddedCount   int              `json:"addedCount"`
	UpdatedCount int              `json:"updatedCount"`
	Results      []SyncItemResult `json:"results"`
	CompletedAt  int64            `json:"completedAt"`
}

type Producer struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

type ProducerAlias struct {
	ID         int64   `json:"id"`
	ProducerID int64   `json:"producerId"`
	Alias      string  `json:"alias"`
	CreatedAt  int64   `json:"createdAt"`
	ArtistIDs  []int64 `json:"artistIds"` // empty means the alias applies to every artist
}

type ProducerWithAliases struct {
	Producer
	Aliases []ProducerAlias `json:"aliases"`
}

// AppleMusicMethod is how songs get into Apple Music.
type AppleMusicMethod string

const (
	// AppleScript drives the Music app, so it needs macOS.
	AppleScript AppleMusicMethod = "applescript"
	// UnofficialSDK uploads to the user's iCloud Music Library from any platform.
	UnofficialSDK AppleMusicMethod = "sdk"
)

// AppleAccount is the account that UnofficialSDK uploads to.
type AppleAccount struct {
	Username *string `json:"username"` // null when signed out
}

// AppleSignIn is the state of a sign-in after the password.
type AppleSignIn struct {
	LoginID     *string `json:"loginId"`     // null when done; otherwise Apple wants a second factor
	SecurityKey bool    `json:"securityKey"` // The second factor is a security key, not a code.
	KeyProblem  *string `json:"keyProblem"`  // why a code is asked for without knowing about security keys
}

// AppleKeyResult is the state of a sign-in after asking for the security key.
type AppleKeyResult struct {
	Done     bool `json:"done"`     // signed in
	NeedsPIN bool `json:"needsPin"` // Ask for the PIN of the key and try again.
	WrongPIN bool `json:"wrongPin"`
	PINTries int  `json:"pinTries"` // how many are left if WrongPIN, or 0 if unknown
}

type Settings struct {
	ID                       int64            `json:"id"`
	ClearTrackNumberOnUpload bool             `json:"clearTrackNumberOnUpload"`
	ImportToAppleMusic       bool             `json:"importToAppleMusic"`
	AppleMusicMethod         AppleMusicMethod `json:"appleMusicMethod"`
	AutomaticallyMakeSingles bool             `json:"automaticallyMakeSingles"`
	UpdatedAt                int64            `json:"updatedAt"`
}

type InitialData struct {
	Songs              []SongReadable        `json:"songs"`
	SongsCount         int                   `json:"songsCount"`
	Albums             []AlbumSummary        `json:"albums"`
	Artists            []Artist              `json:"artists"`
	Producers          []ProducerWithAliases `json:"producers"`
	Settings           Settings              `json:"settings"`
	IsMac              bool                  `json:"isMac"`
	SongsPerPage       int                   `json:"songsPerPage"`
	HasUnsyncedChanges bool                  `json:"hasUnsyncedChanges"`
}

// --- Inputs ---

type CreateArtistInput struct {
	Name            string `json:"name"`
	CareerStartYear *int   `json:"careerStartYear,omitempty"`
	CareerEndYear   *int   `json:"careerEndYear,omitempty"`
}

type CreateAlbumInput struct {
	Name      string  `json:"name"`
	ArtistIDs []int64 `json:"artistIds"`
	Year      *int    `json:"year,omitempty"`
	Genre     *string `json:"genre,omitempty"`
	IsSingle  bool    `json:"isSingle,omitempty"`
}

// UpdateAlbumInput has only what the user changed. An omitted field stays as it is, and a
// blank genre or a year of 0 clears it.
type UpdateAlbumInput struct {
	ID        int64   `json:"id"`
	Name      *string `json:"name,omitempty"`
	Year      *int    `json:"year,omitempty"`
	Genre     *string `json:"genre,omitempty"`
	ArtistIDs []int64 `json:"artistIds,omitempty"`
}

// CreateSongInput is internal: the renderer creates songs through CreateSongsWithMetadata.
type CreateSongInput struct {
	Name        string
	Filepath    string
	ArtistIDs   []int64
	ProducerIDs []int64
	AlbumID     *int64
	ArtworkPath *string
	Genre       *string
	Year        *int
	TrackNumber *int
	Duration    *float64
}

// UpdateSongInput has only what the user changed, because the sync from iCloud can change the
// rest while a form is open. An omitted field stays as it is. A blank album name, a track
// number of 0 and an empty list clear theirs.
type UpdateSongInput struct {
	ID          int64   `json:"id"`
	Name        *string `json:"name,omitempty"`
	AlbumID     *int64  `json:"albumId,omitempty"`
	AlbumName   *string `json:"albumName,omitempty"`
	ArtistIDs   []int64 `json:"artistIds,omitempty"`
	ProducerIDs []int64 `json:"producerIds,omitempty"`
	TrackNumber *int    `json:"trackNumber,omitempty"`
	IsSingle    *bool   `json:"isSingle,omitempty"`
}

type AliasInput struct {
	Name      string  `json:"name"`
	ArtistIDs []int64 `json:"artistIds"`
}

type CreateProducerInput struct {
	Name    string       `json:"name"`
	Aliases []AliasInput `json:"aliases"`
}

type UpdateProducerInput struct {
	ID      int64        `json:"id"`
	Name    string       `json:"name"`
	Aliases []AliasInput `json:"aliases"`
}

type UpdateSettingsInput struct {
	ClearTrackNumberOnUpload *bool             `json:"clearTrackNumberOnUpload,omitempty"`
	ImportToAppleMusic       *bool             `json:"importToAppleMusic,omitempty"`
	AppleMusicMethod         *AppleMusicMethod `json:"appleMusicMethod,omitempty"`
	AutomaticallyMakeSingles *bool             `json:"automaticallyMakeSingles,omitempty"`
}

// --- Import workflow ---

type FileUpload struct {
	Filename   string `json:"filename"`
	Base64Data string `json:"base64Data"`
}

type SongImportDraft struct {
	OriginalFilename   string            `json:"originalFilename"`
	Filepath           string            `json:"filepath"`
	Metadata           ExtractedMetadata `json:"metadata"`
	ParsedArtists      []string          `json:"parsedArtists"`
	HasUnmappedArtists bool              `json:"hasUnmappedArtists"`
	AlbumID            *int64            `json:"albumId,omitempty"`
}

type UploadAndExtractResult struct {
	FilesData        []SongImportDraft `json:"filesData"`
	UnmappedArtists  []string          `json:"unmappedArtists"`
	FilesWithArtwork int               `json:"filesWithArtwork"`
}

type CreateSongsWithMetadataInput struct {
	FilesData []SongImportDraft `json:"filesData"`
	// ArtistMapping maps a parsed artist name to an existing artist ID. A null ID means
	// "create a new artist with this name".
	ArtistMapping      map[string]*int64 `json:"artistMapping"`
	AlbumID            *int64            `json:"albumId,omitempty"`
	UseEmbeddedArtwork bool              `json:"useEmbeddedArtwork"`
}

// AlbumResolutionOpts tunes how the library finds or creates an album by name.
type AlbumResolutionOpts struct {
	IsSingle                 bool
	InheritArtworkFromSongID *int64
}
