package models

// ReplacedFiles is about the files that songs had before an upgrade.
type ReplacedFiles struct {
	Songs []ReplacedSong `json:"songs"` // whose upgrade can be undone
	Files int            `json:"files"` // that can be deleted
	Bytes int64          `json:"bytes"`
	// InMusicApp counts the files that stay, because the Music app may play them.
	InMusicApp int `json:"inMusicApp"`
}

type ReplacedSong struct {
	SongID     int64  `json:"songId"`
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	ReplacedAt int64  `json:"replacedAt"` // Unix seconds
}

// UpgradeCertainty says how sure the app is that a file is better.
type UpgradeCertainty string

const (
	// UpgradeConfirmed means the same recording, better in some way and worse in none.
	UpgradeConfirmed UpgradeCertainty = "confirmed"
	UpgradeUncertain UpgradeCertainty = "uncertain"
	// UpgradeTradeOff is better in one way and worse in another.
	UpgradeTradeOff UpgradeCertainty = "tradeoff"
	// UpgradeUnchecked means that the app couldn't compare the files.
	UpgradeUnchecked UpgradeCertainty = "unchecked"
	// UpgradeInBrowser is for a file that the app can't download. Only the sheet says that it
	// is better.
	UpgradeInBrowser UpgradeCertainty = "browser"
)

// UpgradeFile describes one of the two files.
type UpgradeFile struct {
	Path     *string `json:"path"`   // stored, or null for a file that isn't here
	Format   string  `json:"format"` // such as "MP3", or "" if unknown
	Lossless bool    `json:"lossless"`
	Kbps     int     `json:"kbps"`
	Seconds  float64 `json:"seconds"`
}

// UpgradeICloud says what taking an upgrade means for the song's copy in iCloud.
type UpgradeICloud string

const (
	UpgradeNoICloud       UpgradeICloud = ""
	UpgradeReplacesICloud UpgradeICloud = "replaced"
	// UpgradeWrongFormat means that Apple doesn't take the new format, so its copy stays.
	UpgradeWrongFormat UpgradeICloud = "format"
	// UpgradeUnknownTrack means that the app doesn't know which song in iCloud it is.
	UpgradeUnknownTrack UpgradeICloud = "unknown"
)

// Upgrade is a file from a sheet that can be better than the one that a song has.
type Upgrade struct {
	ID          int64            `json:"id"`
	SongID      int64            `json:"songId"`
	Title       string           `json:"title"`
	Artist      string           `json:"artist"`
	ArtworkPath *string          `json:"artworkPath"`
	Certainty   UpgradeCertainty `json:"certainty"`
	Reasons     []string         `json:"reasons"`   // why it is better
	Drawbacks   []string         `json:"drawbacks"` // why it isn't
	Notes       []string         `json:"notes"`     // why the app isn't sure
	Yours       UpgradeFile      `json:"yours"`
	Theirs      UpgradeFile      `json:"theirs"`
	// Offset is how many seconds into the new file the user's one starts. It can be negative.
	Offset     float64 `json:"offset"`
	SheetTitle string  `json:"sheetTitle"` // how the sheet names the song
	SheetName  string  `json:"sheetName"`
	URL        string  `json:"url"`
	Host       string  `json:"host"`
	// CanTag is false if the new format can't carry the song's details.
	CanTag     bool          `json:"canTag"`
	ICloud     UpgradeICloud `json:"icloud"`
	InMusicApp bool          `json:"inMusicApp"` // The Music app keeps its copy of the old file.
	// Decision is set if each file is better in some way, so that the user has to choose. Such an
	// offer is only taken by itself.
	Decision *UpgradeDecision `json:"decision"`
	// Asked is true if the user saw that choice before, and left it for later.
	Asked bool `json:"asked"`
	// Revision is another one when a check finds out something else under the same ID.
	Revision string `json:"revision"`
}

// UpgradeDecision is what speaks for and against each file.
type UpgradeDecision struct {
	Yours  UpgradeSide `json:"yours"`
	Theirs UpgradeSide `json:"theirs"`
	// Extras are the parts at the start or the end that only one of them has.
	Extras []UpgradeExtra `json:"extras"`
}

type UpgradeSide struct {
	Pluses  []string `json:"pluses"`
	Minuses []string `json:"minuses"`
}

type UpgradeExtra struct {
	InTheirs bool    `json:"inTheirs"`
	At       float64 `json:"at"` // where to listen from, in seconds of its own file
	Label    string  `json:"label"`
}

// UpgradeChoice is an offer as the user saw it. One that changed since isn't taken.
type UpgradeChoice struct {
	ID       int64  `json:"id"`
	Revision string `json:"revision"`
}

type UpgradeCheckState string

const (
	UpgradeCheckIdle     UpgradeCheckState = "idle"
	UpgradeCheckSearch   UpgradeCheckState = "searching"   // in the sheets
	UpgradeCheckWaiting  UpgradeCheckState = "waiting"     // for ContinueUpgradeCheck, because it would download a lot
	UpgradeCheckDownload UpgradeCheckState = "downloading" // and comparing
)

// UpgradeSelection is what the user chose to compare.
type UpgradeSelection struct {
	SongIDs []int64 `json:"songIds"`
	// Files is how many downloads the user saw that this takes at most. The check asks again
	// before it downloads more.
	Files int `json:"files"`
}

// UpgradeCandidateState says what earlier checks found out about a song's files in the sheets.
type UpgradeCandidateState string

const (
	UpgradeCandidateNew UpgradeCandidateState = "new"
	// UpgradeCandidateMore means that a check looked at the song, and that there is a file or a
	// claim of the sheet that it didn't see.
	UpgradeCandidateMore UpgradeCandidateState = "more"
	// UpgradeCandidateFailed means that the host had a problem.
	UpgradeCandidateFailed UpgradeCandidateState = "failed"
	// UpgradeCandidateBroken means that the link or its file doesn't work. A check of all songs
	// leaves it alone for some days.
	UpgradeCandidateBroken UpgradeCandidateState = "broken"
	// UpgradeCandidateDone means that comparing the song again can't find anything new.
	UpgradeCandidateDone UpgradeCandidateState = "done"
)

// UpgradeCandidate is a song of the library with a file in the sheets that may be better. Only
// the sheets say so: nothing was downloaded for this.
type UpgradeCandidate struct {
	SongID      int64                 `json:"songId"`
	Title       string                `json:"title"`
	Artist      string                `json:"artist"`
	Album       string                `json:"album"` // or ""
	ArtworkPath *string               `json:"artworkPath"`
	State       UpgradeCandidateState `json:"state"`
	Offered     bool                  `json:"offered"` // It is in the list of upgrades.
	Yours       UpgradeFile           `json:"yours"`
	// The rest is what the sheet says about the most promising file.
	SheetTitle   string `json:"sheetTitle"`
	SheetName    string `json:"sheetName"`
	Quality      string `json:"quality"`
	Availability string `json:"availability"`
	Length       string `json:"length"`
	// Certain is false if the sheet can mean another song.
	Certain bool `json:"certain"`
	// Files is how many downloads the comparison takes at most. It is 0 if only a browser can
	// get the files, or if there is nothing to compare.
	Files int `json:"files"`
}

type UpgradeCandidates struct {
	Songs []UpgradeCandidate `json:"songs"`
	// These say why there are none.
	LibrarySongs int `json:"librarySongs"`
	SheetSongs   int `json:"sheetSongs"`
	// FetchedAt is the age of the oldest tab, in seconds since 1970, or null without one.
	FetchedAt *int64 `json:"fetchedAt"`
}

type UpgradeCheck struct {
	State UpgradeCheckState `json:"state"`
	Done  int               `json:"done"`
	Total int               `json:"total"` // songs
	Files int               `json:"files"` // at most, that the check downloads
	Title string            `json:"title"` // of the current song
	// Chosen is how many songs the user chose for this check, or 0 if it looks at all.
	Chosen int `json:"chosen"`
	// Finished is true after a check that wasn't cancelled and didn't fail.
	Finished bool     `json:"finished"`
	Problems []string `json:"problems"`
	Failed   int      `json:"failed"` // files that the next check tries again
	// Changes counts the changes to the list of upgrades.
	Changes int64 `json:"changes"`
	// Revision grows with each status, because events can overtake a call's answer.
	Revision int64 `json:"revision"`
}

type UpgradeList struct {
	Upgrades []Upgrade     `json:"upgrades"`
	Replaced ReplacedFiles `json:"replaced"`
	Check    UpgradeCheck  `json:"check"`
}

type UpgradeFailure struct {
	Title string `json:"title"`
	Error string `json:"error"`
}

type UpgradeResult struct {
	Applied  int              `json:"applied"`
	Failures []UpgradeFailure `json:"failures"`
}
