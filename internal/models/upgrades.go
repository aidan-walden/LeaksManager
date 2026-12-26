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

type UpgradeCheck struct {
	State UpgradeCheckState `json:"state"`
	Done  int               `json:"done"`
	Total int               `json:"total"` // songs
	Files int               `json:"files"` // at most, that the check downloads
	Title string            `json:"title"` // of the current song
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
