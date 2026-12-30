// Package catalog lists the songs in public Google Sheets and downloads them into the
// library. Everything runs on the user's machine.
//
// A sheet's owner can turn off downloads, which also blocks the export formats, so the
// parser reads the web page that anyone with the link can see. Sheets and files are
// untrusted: see client.go for the rules on connections and downloader.go for those on files.
package catalog

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// workbook is what the overview page says about a sheet.
type workbook struct {
	title  string
	artist string // the main artist, if the source names one
	tabs   []workbookTab
}

type workbookTab struct{ gid, name string }

var (
	titlePattern = regexp.MustCompile(`(?s)<title>(.*?)</title>`)
	titleSuffix  = regexp.MustCompile(`(?i)\s+-\s+Google\s+(?:Drive|Sheets)\s*$`)
	tabPattern   = regexp.MustCompile(`items\.push\(\{\s*name:\s*"((?:[^"\\]|\\.)*)"[^}]*?\bgid:\s*"(\d+)"`)
)

func parseWorkbook(page []byte) (workbook, error) {
	var book workbook
	if m := titlePattern.FindSubmatch(page); m != nil {
		book.title = tidyLines(titleSuffix.ReplaceAllString(html.UnescapeString(string(m[1])), ""))
	}
	for _, m := range tabPattern.FindAllSubmatch(page, -1) {
		book.tabs = append(book.tabs, workbookTab{gid: string(m[2]), name: tidyLines(unescapeJS(string(m[1])))})
	}
	if len(book.tabs) == 0 {
		return book, errors.New("the page has no sheets in it")
	}
	return book, nil
}

var hexEscape = regexp.MustCompile(`\\x([0-9a-fA-F]{2})`)

// unescapeJS decodes a JavaScript string literal's content. JSON knows every escape that
// Google uses except \x.
func unescapeJS(s string) string {
	s = hexEscape.ReplaceAllString(s, `\u00$1`)
	s = strings.ReplaceAll(s, `\'`, `'`)
	var out string
	if err := json.Unmarshal([]byte(`"`+s+`"`), &out); err != nil {
		return s
	}
	return out
}

var titleFiller = regexp.MustCompile(`(?i)\b(?:the|updated|new|official|unofficial|unreleased|released|discography|music|songs?|leaks?|leaked|tracker|spreadsheet|sheet|catalog(?:ue)?|archive|public|copy of)\b|[+|]+|\s-\s*$|^\s*-\s`)

// guessArtist finds the artist in a title such as "Updated Some Artist Tracker".
func guessArtist(title string) string {
	title = regexp.MustCompile(`[(\[][^)\]]*[)\]]`).ReplaceAllString(title, " ")
	title, _ = cutMarkers(title)
	// "The" stays when it belongs to a name, as in "The Weeknd Tracker".
	guess := titleFiller.ReplaceAllStringFunc(title, func(word string) string {
		if strings.EqualFold(word, "the") {
			return word
		}
		return " "
	})
	guess = strings.Trim(strings.Join(strings.Fields(guess), " "), " -–—:|")
	if regexp.MustCompile(`(?i)^the\s+\S*(?:updated|official)\b`).MatchString(title) {
		guess = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(guess, "The"), "the"))
	}
	return guess
}

// tab is a parsed sheet tab. It is stored as JSON, so changing a field's name or meaning
// needs a new parserVersion.
type tab struct {
	// HasSongs is false for a tab whose columns aren't those of a song list.
	HasSongs bool    `json:"hasSongs"`
	Albums   []album `json:"albums"`
	Songs    []song  `json:"songs"`
}

// parserVersion marks stored tabs. An older one is still shown, until the next refresh.
const parserVersion = 2

type album struct {
	Key           string   `json:"key"`
	Name          string   `json:"name"`
	AltNames      []string `json:"altNames,omitempty"`
	With          []string `json:"with,omitempty"` // the artists next to the main one
	ExecProducers []string `json:"execProducers,omitempty"`
	Year          int      `json:"year,omitempty"`
	Label         string   `json:"label,omitempty"`
	Description   string   `json:"description,omitempty"`
	Timeline      string   `json:"timeline,omitempty"`
	Artwork       string   `json:"artwork,omitempty"` // a stored path

	imageURL string // only valid for a few minutes, so it isn't stored
}

type song struct {
	Key   string `json:"key"`
	Title string `json:"title,omitempty"`
	// Leads is empty when the song is by the sheet's main artist, unless LeadUnknown.
	Leads        []string `json:"leads,omitempty"`
	LeadUnknown  bool     `json:"leadUnknown,omitempty"`
	Features     []string `json:"features,omitempty"`
	Producers    []string `json:"producers,omitempty"`
	Engineers    []string `json:"engineers,omitempty"`
	AltTitles    []string `json:"altTitles,omitempty"`
	Markers      []string `json:"markers,omitempty"`
	AlbumKey     string   `json:"albumKey,omitempty"`
	Section      string   `json:"section,omitempty"`
	Notes        string   `json:"notes,omitempty"`
	Length       string   `json:"length,omitempty"`
	Recorded     string   `json:"recorded,omitempty"`
	Surfaced     string   `json:"surfaced,omitempty"`
	Year         int      `json:"year,omitempty"`
	Type         string   `json:"type,omitempty"`
	Availability string   `json:"availability,omitempty"`
	Quality      string   `json:"quality,omitempty"`
	Links        []string `json:"links,omitempty"`
	// Edit is true for a file that isn't the song itself, such as a fan's remaster or an
	// instrumental, although its name may not say so. It is never an upgrade for the song.
	Edit bool `json:"edit,omitempty"`
}

// artists returns who performs the song, or nothing if the sheet doesn't know.
func (s song) artists(mainArtist string) []string {
	artists := s.Leads
	if len(artists) == 0 && !s.LeadUnknown {
		artists = splitNames(mainArtist)
	}
	if len(artists) == 0 {
		// At most the guests are known, and they alone would credit the song wrongly.
		return nil
	}
	return appendNames(slices.Clone(artists), s.Features)
}

func (a album) artists(mainArtist string) []string {
	return appendNames(splitNames(mainArtist), a.With)
}

// columns holds the position of each kind of column, or -1.
type columns struct {
	album, name, artist, features, producers, notes, length, recorded, surfaced,
	released, kind, availability, quality int
	links []int
}

// matchColumns reads a header row. Sheets word their headers differently and put remarks in
// them, so it goes by keywords, from the most to the least specific.
func matchColumns(row []cell) columns {
	cols := columns{-1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, nil}
	var streaming []int
	recordingAlbum := -1
	for i, c := range row {
		text := strings.ToLower(strings.Join(strings.Fields(c.text), " "))
		first, _, _ := strings.Cut(strings.ToLower(c.text), "\n")
		text = strings.TrimSpace(strings.TrimSuffix(text, ":"))
		has := func(words ...string) bool {
			return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(text, w) })
		}
		set := func(col *int) {
			if *col < 0 {
				*col = i
			}
		}
		switch {
		case text == "" || len(text) > 400:
		case text == "era" || text == "release era" || text == "album" || text == "project" || text == "eras" || text == "album/era" || text == "era/album":
			set(&cols.album)
		case text == "recording era":
			set(&recordingAlbum)
		case has("streaming") && !has("download", "links/"):
			streaming = append(streaming, i)
		case has("link", "download") && !strings.HasPrefix(text, "note"):
			cols.links = append(cols.links, i)
		case strings.HasPrefix(first, "note") || strings.HasPrefix(first, "description") || text == "info" || text == "information":
			set(&cols.notes)
		case has("availab", "portion"):
			set(&cols.availability)
		case has("quality"):
			set(&cols.quality)
		case has("length", "duration", "runtime"):
			set(&cols.length)
		case has("date") && has("record", "file", "created", "made"):
			set(&cols.recorded)
		case has("date") && has("surface", "leak"):
			set(&cols.surfaced)
		case has("release date"):
			set(&cols.released)
		case text == "date":
			set(&cols.surfaced)
		case has("produce", "prod."):
			set(&cols.producers)
		case strings.HasPrefix(text, "feat"):
			set(&cols.features)
		case strings.HasPrefix(text, "artist") || strings.HasPrefix(text, "performer"):
			set(&cols.artist)
		case text == "type" || text == "category" || text == "song type":
			set(&cols.kind)
		case regexp.MustCompile(`^(?:song |track )?(?:name|title)s?\b|^(?:song|track)s?$`).MatchString(text):
			set(&cols.name)
		}
	}
	if cols.album < 0 {
		cols.album = recordingAlbum
	}
	cols.links = append(cols.links, streaming...)
	return cols
}

// listsSongs tells a song list from the tabs for artwork, compilations and so on, which
// also have names and links.
func (c columns) listsSongs() bool {
	return c.name >= 0 && len(c.links) > 0 && (c.length >= 0 || c.quality >= 0)
}

func (c columns) text(row []cell, col int) string {
	if col < 0 || col >= len(row) {
		return ""
	}
	return row[col].text
}

// headerSearchRows is how far down the header row can be. Some sheets start with a banner.
const headerSearchRows = 30

func parseTab(r io.Reader) (tab, error) {
	grid, err := readGrid(r)
	if err != nil {
		return tab{}, err
	}
	for i, row := range grid[:min(headerSearchRows, len(grid))] {
		if cols := matchColumns(row); cols.listsSongs() {
			if cols.album < 0 {
				cols.album = unnamedAlbumColumn(row, grid[i+1:], cols)
			}
			return parseRows(grid[i+1:], cols), nil
		}
	}
	return tab{Albums: []album{}, Songs: []song{}}, nil
}

// unnamedAlbumColumn finds an album column whose header is blank, which is common because
// the album names speak for themselves: a column before the name that most rows fill.
func unnamedAlbumColumn(header []cell, rows [][]cell, cols columns) int {
	for col := cols.name - 1; col >= 0; col-- {
		if cols.text(header, col) != "" || col == cols.artist {
			continue
		}
		named, filled := 0, 0
		for _, row := range rows {
			if cols.text(row, cols.name) != "" {
				named++
				if cols.text(row, col) != "" {
					filled++
				}
			}
		}
		if filled*2 > named {
			return col
		}
	}
	return -1
}

var (
	// statsPattern matches the counts next to an album's name, such as "5 Full".
	statsPattern  = regexp.MustCompile(`(?i)^\d+\s+(?:og|full|tagged|partial|snippet|unavailable|stem|cdq|lossless|total|confirmed|rumou?red|lq|hq)`)
	labelPattern  = regexp.MustCompile(`(?m)^\s*[℗©]\s*(\d{4})?\s*(.*)$`)
	lengthPattern = regexp.MustCompile(`\d:[0-5]\d`)
	yearPattern   = regexp.MustCompile(`\b(?:19|20)\d\d\b`)
)

func parseRows(rows [][]cell, cols columns) tab {
	p := rowParser{cols: cols, tab: tab{HasSongs: true, Albums: []album{}, Songs: []song{}},
		byKey: map[string]int{}, altNames: map[string][]string{}, albumNames: map[string]bool{}, current: -1}
	for _, row := range rows {
		if name := cols.text(row, cols.album); name != "" && cols.text(row, cols.name) != "" && !statsPattern.MatchString(name) {
			p.albumNames[nameKey(firstLine(name))] = true
		}
	}
	// Two passes, because a song can come before its album's header or belong to another one.
	kinds := make([]rowKind, len(rows))
	for i, row := range rows {
		if kinds[i] = p.kindOf(row); kinds[i] == albumRow {
			p.addAlbum(parseAlbumRow(row, cols))
		}
	}
	for i, row := range rows {
		switch kinds[i] {
		case albumRow:
			p.section = ""
			p.current = p.byKey[nameKey(parseAlbumRow(row, cols).Name)]
		case sectionRow:
			p.section = firstLine(cols.text(row, cols.name))
		case songRow:
			p.addSong(row)
		}
	}
	p.dedupeKeys()
	return p.tab
}

type rowKind int

const (
	otherRow rowKind = iota
	albumRow
	sectionRow
	songRow
)

type rowParser struct {
	cols       columns
	tab        tab
	byKey      map[string]int      // album key to index
	altNames   map[string][]string // key of an alternative name to album keys
	albumNames map[string]bool     // the keys of names in the album column
	current    int                 // index of the album whose rows these are, or -1
	section    string
}

func (p *rowParser) kindOf(row []cell) rowKind {
	cols := p.cols
	name, albumName := cols.text(row, cols.name), cols.text(row, cols.album)
	if statsPattern.MatchString(albumName) {
		return albumRow
	}
	hasLink := slices.ContainsFunc(cols.links, func(i int) bool { return i < len(row) && len(row[i].links) > 0 })
	hasLength := lengthPattern.MatchString(cols.text(row, cols.length))

	filled, hasImage, label := 0, false, false
	for _, c := range row {
		if c.text != "" || c.image != "" {
			filled++
		}
		hasImage = hasImage || c.image != ""
		label = label || labelPattern.MatchString(c.text)
	}
	if name == "" && albumName != "" && (hasImage || label) {
		return albumRow // its name is merged with the cell before
	}
	if cols.album >= 0 && albumName == "" || cols.album < 0 && !hasLink && !hasLength {
		switch {
		case filled == 0:
			return otherRow
		case hasImage && filled > 1 && albumNameOf(row, cols) != "" || label && !hasLink:
			return albumRow
		case filled == 1 && name != "":
			if p.albumNames[nameKey(firstLine(name))] {
				return albumRow
			}
			return sectionRow
		case name != "" && !hasLink && !hasLength:
			if p.albumNames[nameKey(firstLine(name))] {
				return albumRow
			}
			return sectionRow // with a remark next to it
		}
	}
	if name == "" {
		return otherRow
	}
	if cols.album >= 0 && albumName == "" && !hasLink && !hasLength {
		return otherRow
	}
	return songRow
}

// albumNameOf finds the name in an album's row. The name column can be covered by a cell
// that is merged with the one before it.
func albumNameOf(row []cell, cols columns) string {
	for i := cols.name; i >= 0; i-- {
		if text := cols.text(row, i); text != "" && !statsPattern.MatchString(text) {
			return text
		}
	}
	return ""
}

var timelinePattern = regexp.MustCompile(`^\([^)]*(?:\d{4}|\d+/\d+/\d+|\?\?)[^)]*\)\s*\(`)

func parseAlbumRow(row []cell, cols columns) album {
	text := clip(albumNameOf(row, cols))
	var a album
	if m := labelPattern.FindStringSubmatch(text); m != nil {
		a.Year, _ = strconv.Atoi(m[1])
		a.Label = strings.TrimSpace(m[2])
		text = labelPattern.ReplaceAllString(text, "")
	}
	first, rest, _ := strings.Cut(strings.TrimSpace(text), "\n")
	a.Name, _ = cutMarkers(first)
	a.Key = nameKey(a.Name)
	for _, g := range splitGroups(rest) {
		if g.bracket != '(' {
			continue
		}
		switch role, names := parseCredit(g); role {
		case roleExecProducer:
			a.ExecProducers = appendNames(a.ExecProducers, names)
		case roleFeature:
			a.With = appendNames(a.With, names)
		case roleNone:
			a.AltNames = append(a.AltNames, splitAltNames(g.text)...)
		}
	}
	for i, c := range row {
		if a.imageURL == "" {
			a.imageURL = c.image
		}
		if i <= cols.name || c.text == "" {
			continue
		}
		if timelinePattern.MatchString(c.text) {
			a.Timeline = cmp.Or(a.Timeline, c.text)
		} else if len(c.text) > len(a.Description) {
			a.Description = c.text
		}
	}
	return a
}

// splitAltNames splits at commas, except inside brackets or quotes.
func splitAltNames(s string) []string {
	var names []string
	depth, quoted, start := 0, false, 0
	add := func(name string) {
		if name = strings.TrimSpace(name); name != "" {
			names = append(names, name)
		}
	}
	for i, r := range s {
		switch r {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case '"', '“', '”':
			quoted = !quoted
		case ',', '\n':
			if depth <= 0 && !quoted {
				add(s[start:i])
				start = i + 1
			}
		}
	}
	add(s[start:])
	return names
}

func (p *rowParser) addAlbum(a album) int {
	if a.Key == "" {
		return -1
	}
	if i, ok := p.byKey[a.Key]; ok {
		return i
	}
	i := len(p.tab.Albums)
	p.tab.Albums = append(p.tab.Albums, a)
	p.byKey[a.Key] = i
	for _, alt := range a.AltNames {
		key := nameKey(alt)
		p.altNames[key] = append(p.altNames[key], a.Key)
	}
	return i
}

// albumFor finds the album that a song's album cell names. A name with no header gets an
// album of its own, because many tabs only have the column.
func (p *rowParser) albumFor(name string) string {
	name, _ = cutMarkers(firstLine(clip(name)))
	if isUnknown(name) {
		if p.current >= 0 && name == "" {
			return p.tab.Albums[p.current].Key
		}
		return ""
	}
	key := nameKey(name)
	if _, ok := p.byKey[key]; ok {
		return key
	}
	if keys := p.altNames[key]; len(keys) == 1 {
		return keys[0]
	}
	if p.current >= 0 && isTypo(key, p.tab.Albums[p.current].Key) {
		return p.tab.Albums[p.current].Key
	}
	p.addAlbum(album{Key: key, Name: name})
	return key
}

func (p *rowParser) addSong(row []cell) {
	text := func(col int) string { return p.cols.text(row, col) }
	name := parseSongName(text(p.cols.name), text(p.cols.artist))
	s := song{
		Title:        name.title,
		Leads:        name.leads,
		LeadUnknown:  name.leadUnknown,
		Features:     appendNames(name.features, splitNames(text(p.cols.features))),
		Producers:    appendNames(name.producers, splitNames(text(p.cols.producers))),
		Engineers:    name.engineers,
		AltTitles:    name.altTitles,
		Markers:      name.markers,
		AlbumKey:     p.albumFor(text(p.cols.album)),
		Section:      p.section,
		Notes:        text(p.cols.notes),
		Length:       known(text(p.cols.length)),
		Recorded:     known(text(p.cols.recorded)),
		Surfaced:     known(cmp.Or(text(p.cols.surfaced), text(p.cols.released))),
		Type:         known(text(p.cols.kind)),
		Availability: known(text(p.cols.availability)),
		Quality:      known(text(p.cols.quality)),
	}
	// The year a song came out, or else when it was recorded. When it leaked says nothing
	// about the song.
	for _, date := range []string{text(p.cols.released), s.Recorded} {
		if year := yearPattern.FindString(date); year != "" && s.Year == 0 {
			s.Year, _ = strconv.Atoi(year)
		}
	}
	for _, col := range p.cols.links {
		if col < len(row) {
			for _, link := range row[col].links {
				if !slices.Contains(s.Links, link) {
					s.Links = append(s.Links, link)
				}
			}
		}
	}
	s.Key = songKey(s)
	p.tab.Songs = append(p.tab.Songs, s)
}

func known(s string) string {
	if isUnknown(s) {
		return ""
	}
	return s
}

func firstLine(s string) string {
	first, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(first)
}

// songKey identifies a song across refreshes and tabs. It leaves out everything that a
// sheet's editors keep changing, such as credits, rankings and links.
func songKey(s song) string {
	return hashKey(s.AlbumKey, nameKey(strings.Join(s.Leads, " ")), nameKey(s.Title))
}

func hashKey(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:12])
}

// dedupeKeys tells apart songs with the same key, such as several called "???", by their
// first link. Without a link only the order is left, which matters little: those can't be
// downloaded.
func (p *rowParser) dedupeKeys() {
	count := map[string]int{}
	for _, s := range p.tab.Songs {
		count[s.Key]++
	}
	used := map[string]bool{}
	for i := range p.tab.Songs {
		s := &p.tab.Songs[i]
		if count[s.Key] > 1 && len(s.Links) > 0 {
			s.Key = hashKey(s.Key, s.Links[0])
		}
		for n := 2; used[s.Key]; n++ {
			s.Key = hashKey(s.Key, strconv.Itoa(n))
		}
		used[s.Key] = true
	}
}

// isTypo reports whether two keys differ by one or two letters. Digits must match, since
// they tell a sequel or a version from the original.
func isTypo(a, b string) bool {
	// Comparing takes the product of the lengths, and a hostile sheet has long names.
	const maxLength, maxEdits = 64, 2
	lengthA, lengthB := utf8.RuneCountInString(a), utf8.RuneCountInString(b)
	if max(lengthA, lengthB) > maxLength || max(lengthA, lengthB)-min(lengthA, lengthB) > maxEdits {
		return false
	}
	digits := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, s)
	}
	return min(len(a), len(b)) >= 6 && digits(a) == digits(b) && editDistance([]rune(a), []rune(b)) <= maxEdits
}

func editDistance(a, b []rune) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range a {
		diagonal := row[0]
		row[0] = i + 1
		for j := range b {
			cost := diagonal
			if a[i] != b[j] {
				cost++
			}
			diagonal = row[j+1]
			row[j+1] = min(cost, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(b)]
}
