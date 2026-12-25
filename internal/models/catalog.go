package models

// --- Catalog: songs listed in Google Sheets ---

// CatalogProblem says why a sheet could not be read. It is data, not an error, so the
// catalog can show it next to the copy it still has.
type CatalogProblem struct {
	Kind    CatalogProblemKind `json:"kind"`
	Message string             `json:"message"`
}

type CatalogProblemKind string

const (
	CatalogOffline CatalogProblemKind = "offline"
	CatalogPrivate CatalogProblemKind = "private"
	CatalogMissing CatalogProblemKind = "missing"
	CatalogInvalid CatalogProblemKind = "invalid" // the link is not a sheet's link
	CatalogOther   CatalogProblemKind = "other"
)

type CatalogTab struct {
	GID  string `json:"gid"`
	Name string `json:"name"`
	// HasSongs is false for a tab that lists something else. Null until it is fetched.
	HasSongs  *bool  `json:"hasSongs"`
	FetchedAt *int64 `json:"fetchedAt"`
}

type CatalogSource struct {
	ID         int64        `json:"id"`
	Title      string       `json:"title"`
	MainArtist string       `json:"mainArtist"` // empty when unknown
	URL        string       `json:"url"`
	Tabs       []CatalogTab `json:"tabs"`
}

// CatalogPreview is what adding a sheet would add.
type CatalogPreview struct {
	Title      string          `json:"title"`
	MainArtist string          `json:"mainArtist"` // a guess from the title
	TabCount   int             `json:"tabCount"`
	Problem    *CatalogProblem `json:"problem"`
}

type CatalogSourceResult struct {
	Source  *CatalogSource  `json:"source"`
	Problem *CatalogProblem `json:"problem"`
}

type CatalogAlbum struct {
	Key           string   `json:"key"` // the same in every tab and after every refresh
	Name          string   `json:"name"`
	AltNames      []string `json:"altNames"`
	Artists       []string `json:"artists"`
	ExecProducers []string `json:"execProducers"`
	Year          *int     `json:"year"`
	Label         *string  `json:"label"`
	Description   *string  `json:"description"`
	Timeline      *string  `json:"timeline"`
	ArtworkPath   *string  `json:"artworkPath"`

	SongCount         int `json:"songCount"`
	DownloadableCount int `json:"downloadableCount"`
	InLibraryCount    int `json:"inLibraryCount"`

	// LocalAlbumID is where the album's songs go. It is null if the user hasn't chosen yet,
	// or chose a new album.
	LocalAlbumID *int64 `json:"localAlbumId"`
	// CreatesAlbum is true while the chosen new album doesn't exist yet. The first
	// successful download creates it.
	CreatesAlbum bool `json:"createsAlbum"`
	// SuggestedAlbumID is the local album with the most similar name, if one is close.
	SuggestedAlbumID *int64 `json:"suggestedAlbumId"`
}

type CatalogLink struct {
	URL          string `json:"url"`
	Host         string `json:"host"`
	Downloadable bool   `json:"downloadable"`
}

type CatalogSong struct {
	Key          string        `json:"key"`
	Title        string        `json:"title"`    // "" when the sheet doesn't know it
	Artists      []string      `json:"artists"`  // empty when the sheet doesn't know them
	Features     []string      `json:"features"` // the guests, when Artists is empty
	Producers    []string      `json:"producers"`
	Engineers    []string      `json:"engineers"`
	AltTitles    []string      `json:"altTitles"`
	Markers      []string      `json:"markers"` // such as "⭐" or "Unfinished"
	AlbumKey     string        `json:"albumKey"`
	AlbumName    string        `json:"albumName"`
	Section      string        `json:"section"`
	Notes        string        `json:"notes"`
	Length       string        `json:"length"`
	RecordedDate string        `json:"recordedDate"`
	SurfacedDate string        `json:"surfacedDate"`
	Type         string        `json:"type"`
	Availability string        `json:"availability"`
	Quality      string        `json:"quality"`
	Links        []CatalogLink `json:"links"`
	// LibrarySongID is the song this one was downloaded as, if it is still in the library.
	LibrarySongID *int64 `json:"librarySongId"`
}

// CatalogQuery selects songs of one tab. An empty field doesn't filter.
type CatalogQuery struct {
	SourceID         int64   `json:"sourceId"`
	GID              string  `json:"gid"`
	AlbumKey         *string `json:"albumKey,omitempty"`
	Search           string  `json:"search"`
	DownloadableOnly bool    `json:"downloadableOnly"`
	HideInLibrary    bool    `json:"hideInLibrary"`
	Type             string  `json:"type"`
	Availability     string  `json:"availability"`
	Quality          string  `json:"quality"`
}

type CatalogSongPage struct {
	Songs []CatalogSong `json:"songs"`
	Total int           `json:"total"`
	// DownloadableTotal counts the matches that can be downloaded and aren't in the library.
	DownloadableTotal int `json:"downloadableTotal"`
}

// CatalogTabView is a tab without its songs, which come in pages.
type CatalogTabView struct {
	Albums         []CatalogAlbum `json:"albums"`
	SongCount      int            `json:"songCount"`
	Types          []string       `json:"types"`
	Availabilities []string       `json:"availabilities"`
	Qualities      []string       `json:"qualities"`
}

// CatalogDownloadInput names the songs to download: those in SongKeys, or if there are
// none, every song that Query matches and that isn't in the library.
type CatalogDownloadInput struct {
	Query    CatalogQuery `json:"query"`
	SongKeys []string     `json:"songKeys"`
}

// CatalogDownloadStart is the answer to a download request. When albums need a choice,
// nothing was started.
type CatalogDownloadStart struct {
	Started        int            `json:"started"`
	UnmappedAlbums []CatalogAlbum `json:"unmappedAlbums"`
}

type CatalogDownloadStatus string

const (
	DownloadQueued       CatalogDownloadStatus = "queued"
	DownloadRunning      CatalogDownloadStatus = "downloading"
	DownloadImporting    CatalogDownloadStatus = "importing"
	DownloadNeedsArtists CatalogDownloadStatus = "needsArtists"
	DownloadDone         CatalogDownloadStatus = "done"
	DownloadFailed       CatalogDownloadStatus = "failed"
	DownloadCancelled    CatalogDownloadStatus = "cancelled"
)

// CatalogDownloadList is every download, as of a revision.
type CatalogDownloadList struct {
	Revision  int64             `json:"revision"`
	Downloads []CatalogDownload `json:"downloads"`
}

type CatalogDownload struct {
	ID int64 `json:"id"`
	// Revision grows with every change to any download. Reports and calls can arrive out
	// of order, and the higher revision is the newer one.
	Revision int64                 `json:"revision"`
	SourceID int64                 `json:"sourceId"`
	GID      string                `json:"gid"`
	SongKey  string                `json:"songKey"`
	Title    string                `json:"title"`
	Status   CatalogDownloadStatus `json:"status"`
	Received int64                 `json:"received"`
	Total    int64                 `json:"total"` // 0 when the host doesn't say
	Error    *string               `json:"error"`
	// Note is a caveat about a finished download.
	Note *string `json:"note"`
	// BrowserURL is a page where the user can get a file that the app couldn't.
	BrowserURL *string `json:"browserUrl"`
	SongID     *int64  `json:"songId"`
	// UnmappedArtists are names from the file's tags that the library doesn't know. The
	// download waits for ResolveCatalogArtists.
	UnmappedArtists []string `json:"unmappedArtists"`
}
