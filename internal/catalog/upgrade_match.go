package catalog

import (
	"cmp"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"leaks-manager/internal/audio"
	"leaks-manager/internal/library"
)

// entry is a song in a sheet, with the names it can go by.
type entry struct {
	song    song
	source  source
	names   []songIdentity
	artists []string // keys; empty if unknown
}

// songIdentity tells songs and their versions apart. Another version is another song.
type songIdentity struct{ title, version string }

var (
	// versionWord matches what names a version, in brackets or at the end of a title.
	versionWord = `v\s?[\d?]+(?:[.\-][\d?]+)*|(?:version|ver\.?|take|draft|mix|session|demo|og|edit|remix) ?\d*|original|og file|alt(?:ernate|ernative)?(?: mix| version| take)?|` +
		`ref(?:erence)?(?: track)?|instrumental|inst\.?|beat(?: only)?|a ?cap+ell?a|live|acoustic|sped[ -]?up|slowed(?: ?(?:\+|&|and|n) ?reverb)?|nightcore|reverb|extended|snippet|stems?|` +
		`clean|explicit|radio(?: edit)?|rough(?: mix)?|unfinished|unmixed|unmastered|mixed|mastered|final|deluxe|solo|open verse|hook only|no feature|cdq|lq|hq|(?:tv|studio) mix`
	inBrackets   = regexp.MustCompile(`(?i)\b(?:v\s?[\d?]+|version|take|draft|mix|session|sessions|demo|og|edit|remix|original|alt|alternate|alternative|ref|reference|instrumental|inst|beat|beat only|a ?cap+ell?a|live|acoustic|sped|slowed|nightcore|reverb|extended|snippet|stems?|clean|explicit|radio|rough|unfinished|unmixed|unmastered|final|solo|open verse|hook|cover|freestyle|screamo|\d{4})\b|^v\?+$`)
	atTheEnd     = regexp.MustCompile(`(?i)[\s\-–—]+(` + versionWord + `)$`)
	aboutTheFile = regexp.MustCompile(`(?i)^(?:cdq|lq|hq|full|tagged|untagged|og file|lossless|\d+ ?kbps|og filename.*)$`)
	numbered     = regexp.MustCompile(`(?i)\b(?:version|ver\.?|v)\s*(\d+)\b`)
)

// identify splits a title into the song and its version, and returns the guests that the
// title names. What a bracket says stays part of the title, unless it is a credit or a version.
func identify(title string) (id songIdentity, guests []string) {
	title = strings.ReplaceAll(title, "_", " ")
	var base strings.Builder
	var versions []string
	for _, g := range splitGroups(title) {
		if g.bracket == 0 {
			base.WriteString(g.text)
			continue
		}
		switch role, names := parseCredit(g); {
		case role == roleFeature:
			guests = append(guests, names...)
		case role != roleNone, aboutTheFile.MatchString(g.text):
		case inBrackets.MatchString(g.text):
			versions = append(versions, g.text)
		default:
			base.WriteString(" " + g.text + " ")
		}
	}
	text, _ := cutMarkers(strings.Join(strings.Fields(base.String()), " "))
	if at := featuring.FindStringIndex(text); at != nil && at[0] > 0 { // without brackets
		guests = append(guests, splitNames(text[at[1]:])...)
		text = text[:at[0]]
	}
	for {
		m := atTheEnd.FindStringSubmatchIndex(text)
		if m == nil {
			break
		}
		if word := text[m[2]:m[3]]; !aboutTheFile.MatchString(word) {
			versions = append(versions, word)
		}
		text = text[:m[0]]
	}
	return songIdentity{nameKey(strings.Trim(text, " -–—*")), versionKey(versions)}, guests
}

var featuring = regexp.MustCompile(`(?i)\s(?:feat\.?|ft\.?|featuring)\s`)

func versionKey(versions []string) string {
	keys := make([]string, len(versions))
	for i, v := range versions {
		if strings.Contains(v, "?") || strings.ContainsAny(v, "-–") && numbered.MatchString(v) {
			keys[i] = "?" + v // An unknown version is like no other.
			continue
		}
		keys[i] = nameKey(numbered.ReplaceAllString(v, "v$1"))
	}
	slices.Sort(keys)
	return strings.Join(keys, "+")
}

// typeVersions are the types that make a song another version, although its title may not say so.
var typeVersions = map[string]string{"demo": "demo", "altmix": "altmix", "alt": "alt", "remix": "remix", "reftrack": "ref", "reference": "ref",
	"referencetrack": "ref", "og": "og", "ogfile": "og", "instrumental": "instrumental", "beat": "beat", "acapella": "acapella", "live": "live", "cover": "cover",
	"originaldemotrack": "demo", "originalsolodemotrack": "demo", "alternatedemotrack": "demo"}

func newEntry(s song, from source) entry {
	e := entry{song: s, source: from}
	for _, name := range append([]string{s.Title}, s.AltTitles...) {
		id, _ := identify(name)
		if id.title == "" || isUnknown(name) || isPlaceholder(name) {
			continue
		}
		if len(e.names) > 0 && id.version == "" { // an alternative title of this version
			id.version = e.names[0].version
		}
		if id.version == "" {
			id.version = typeVersions[nameKey(s.Type)]
		}
		if id.version == "" && nameKey(s.Availability) == "beatonly" {
			id.version = "beatonly"
		}
		if s.Edit {
			id.version += "+edit"
		}
		if !slices.Contains(e.names, id) {
			e.names = append(e.names, id)
		}
	}
	if s.Title == "" {
		e.names = nil
	}
	for _, artist := range s.artists(from.mainArtist) {
		e.artists = append(e.artists, nameKey(artist))
	}
	return e
}

// match is an entry that is about a song of the library.
type match struct {
	entry entry
	// certain is false if the entry can be about another song.
	certain bool
	// unnamed means that only the artist is missing: the sheet doesn't name one. Then the sound
	// can settle it.
	unnamed bool
	// linked means that the song was downloaded from this entry.
	linked bool
}

// entryIndex finds the entries for a song.
type entryIndex struct {
	all    []entry
	byName map[songIdentity][]int
	byKey  map[string][]int // spreadsheet and song key
	byURL  map[string][]int
}

func indexEntries(all []entry) entryIndex {
	x := entryIndex{all: all, byName: map[songIdentity][]int{}, byKey: map[string][]int{}, byURL: map[string][]int{}}
	for i, e := range all {
		for _, name := range e.names {
			x.byName[name] = append(x.byName[name], i)
		}
		key := e.source.spreadsheetID + "\x00" + e.song.Key
		x.byKey[key] = append(x.byKey[key], i)
		for _, link := range e.song.Links {
			if id := linkID(link); isDownloadable(link) && !slices.Contains(x.byURL[id], i) {
				x.byURL[id] = append(x.byURL[id], i)
			}
		}
	}
	return x
}

// linkID is the same for all ways to write a link to a file.
func linkID(link string) string {
	if d, id, ok := findDownloader(link); ok {
		return d.Host() + "/" + id
	}
	return link
}

// commonTitles name too many songs to go by.
var commonTitles = map[string]bool{"intro": true, "outro": true, "interlude": true, "untitled": true, "unknown": true, "skit": true, "freestyle": true,
	"song": true, "track": true, "beat": true, "demo": true, "idea": true, "newsong": true, "audio": true, "recording": true, "voicememo": true}

func (x entryIndex) find(s library.UpgradeSong) []match {
	var found []match
	seen := map[int]bool{}
	add := func(i int, m match) {
		if !seen[i] {
			seen[i] = true
			m.entry = x.all[i]
			found = append(found, m)
		}
	}
	if s.Origin != nil {
		for _, i := range x.byKey[s.Origin.SpreadsheetID+"\x00"+s.Origin.SongKey] {
			add(i, match{certain: true, linked: true})
		}
		byURL := x.byURL[linkID(s.Origin.URL)]
		titles := map[string]bool{}
		for _, i := range byURL {
			if len(x.all[i].names) > 0 {
				titles[x.all[i].names[0].title+"\x00"+x.all[i].names[0].version] = true
			}
		}
		for _, i := range byURL { // The same file can be listed as different songs by mistake.
			add(i, match{certain: len(titles) <= 1, linked: len(titles) <= 1})
		}
	}

	name, guests := identify(s.Title)
	if name.title == "" || isUnknown(s.Title) {
		return found
	}
	artists := map[string]bool{}
	for _, artist := range slices.Concat(s.Artists, guests) {
		artists[nameKey(artist)] = true
	}
	type named struct {
		match
		index int
	}
	var byName []named
	songs := map[string]bool{} // by their main title
	for _, i := range x.byName[name] {
		e := x.all[i]
		shared := 0
		for _, artist := range e.artists {
			if artists[artist] {
				shared++
			}
		}
		if len(e.artists) > 0 && len(artists) > 0 && shared == 0 {
			continue
		}
		songs[e.names[0].title] = true
		all := shared > 0 && shared == len(e.artists) && shared == len(artists)
		telling := !commonTitles[name.title] && len([]rune(name.title)) > 2
		byName = append(byName, named{match{certain: all && telling, unnamed: len(e.artists) == 0 && telling}, i})
	}
	for _, m := range byName {
		m.certain, m.unnamed = m.certain && len(songs) == 1, m.unnamed && len(songs) == 1
		if len(found) > 0 && found[0].linked && !m.certain {
			continue // The link says which song it is.
		}
		add(m.index, m.match)
	}
	return found
}

// --- What a sheet claims ---

type fullness int

const (
	unknownPart fullness = iota
	notThere             // nothing to download, or less than a song
	partOfIt
	taggedCopy
	whole
)

func (s song) fullness() fullness {
	text := strings.ToLower(s.Availability)
	has := func(words ...string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(text, w) })
	}
	switch {
	case text == "":
		return unknownPart
	case has("snippet", "confirmed", "rumor", "rumour", "unavailable", "not available", "beat only", "instrumental", "stem", "lost", "conflicting"):
		return notThere
	case has("partial", "cut"):
		return partOfIt
	case has("untagged"):
		return whole
	case has("tagged"):
		return taggedCopy
	case has("full", "og", "complete"):
		return whole
	}
	return unknownPart
}

// claimedBitrate is what a sheet's word for the quality promises at least, on the scale of
// audio.Info.Bitrate, or 0 for words that promise nothing.
func (s song) claimedBitrate() int {
	switch key := nameKey(s.Quality); {
	case strings.Contains(key, "lossless"), key == "flac", key == "wav", key == "aiff":
		return audio.Info{Lossless: true}.Bitrate()
	case strings.HasPrefix(key, "cdquality"), key == "cdq", key == "cd":
		return 320
	case strings.HasPrefix(key, "highquality"), key == "hq", key == "high":
		return 200
	}
	return 0
}

// isPoor reports whether the sheet says that the file isn't good.
func (s song) isPoor() bool {
	text := strings.ToLower(s.Quality)
	return slices.ContainsFunc([]string{"record", "low", "not available", "unavailable"}, func(w string) bool { return strings.Contains(text, w) }) ||
		nameKey(text) == "lq"
}

var lengthText = regexp.MustCompile(`^\D*(?:(\d{1,2}):)?(\d{1,3}):([0-5]\d)\D*$`)

// seconds is 0 for a length that isn't clear.
func seconds(length string) int {
	m := lengthText.FindStringSubmatch(length)
	if m == nil {
		return 0
	}
	hours, _ := strconv.Atoi(cmp.Or(m[1], "0"))
	minutes, _ := strconv.Atoi(m[2])
	rest, _ := strconv.Atoi(m[3])
	return hours*3600 + minutes*60 + rest
}

// streaming hosts have no files, only a player.
var streamingHosts = regexp.MustCompile(`(?i)(?:^|\.)(?:spotify\.com|soundcloud\.com|youtube\.com|youtu\.be|apple\.com|tidal\.com|deezer\.com|genius\.com|instagram\.com|twitter\.com|x\.com|tiktok\.com|` +
	`discord\.(?:com|gg)|reddit\.com|google\.com|complex\.com|bandcamp\.com|imgur\.com|wikipedia\.org|facebook\.com|twitch\.tv|vimeo\.com|streamable\.com)$`)

// candidate is a file that can be better than the user's, going by what the sheet says.
type candidate struct {
	match
	url string
	// These are the claims that make it one.
	bitrate, longer, untagged, complete, newFile bool
	failedAt                                     int64 // of knownResult
	failures                                     int   // of storedUpgrade
}

const lengthMargin = 3 // seconds that a sheet's length can be off

// candidates lists the files worth a look, the most promising first. yours is the user's
// file.
func candidates(s library.UpgradeSong, yours audio.Info, matches []match) []candidate {
	var all []candidate
	ownURL := ""
	var was song // what the sheet said about the user's file
	if s.Origin != nil {
		ownURL = linkID(s.Origin.URL)
		was = song{Quality: s.Origin.Quality, Availability: s.Origin.Availability}
	}
	seen := map[string]bool{ownURL: true}
	for _, m := range matches {
		e := m.entry.song
		c := candidate{match: m}
		full, length := e.fullness(), seconds(e.Length)
		c.bitrate = yours.Bitrate() > 0 && audio.Higher(audio.Info{Codec: "MP3", Lossless: e.claimedBitrate() > 1000, Kbps: e.claimedBitrate()}, yours)
		c.longer = s.Seconds > 0 && float64(length) > s.Seconds+lengthMargin
		c.untagged = was.fullness() == taggedCopy && full == whole
		c.complete = was.fullness() == partOfIt && full == whole
		ownListed := slices.ContainsFunc(e.Links, func(link string) bool { return linkID(link) == ownURL })
		c.newFile = m.linked && !ownListed
		shorter := length > 0 && float64(length) < s.Seconds-lengthMargin
		switch {
		case full == notThere, e.isPoor():
			continue
		case (full == partOfIt || full == taggedCopy) && !c.longer:
			continue
		case shorter && !c.untagged:
			continue
		case !c.bitrate && !c.longer && !c.untagged && !c.complete && !c.newFile:
			continue
		}
		for _, link := range e.Links {
			u, err := url.Parse(link)
			id := linkID(link)
			if err != nil || seen[id] || u.Scheme != "https" && u.Scheme != "http" || streamingHosts.MatchString(u.Hostname()) {
				continue
			}
			seen[id] = true
			c.url = link
			all = append(all, c)
		}
	}
	slices.SortStableFunc(all, func(a, b candidate) int {
		return cmp.Or(
			compareBool(isDownloadable(a.url), isDownloadable(b.url)),
			compareBool(a.certain, b.certain),
			cmp.Compare(b.entry.song.fullness(), a.entry.song.fullness()),
			cmp.Compare(b.entry.song.claimedBitrate(), a.entry.song.claimedBitrate()),
			compareBool(a.linked, b.linked),
		)
	})
	return all
}

// compareBool puts true first.
func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}
