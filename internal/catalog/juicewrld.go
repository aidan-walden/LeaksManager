package catalog

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"leaks-manager/internal/models"
)

// The Juice WRLD API (https://juicewrldapi.com) is a public database of one artist's songs.
// It is read into the same tabs, albums and songs as a sheet, so everything after the fetch
// is shared. Its categories, such as "Unreleased", are the tabs, and so are the channels of its
// file browser, which have many files that no song links to: see juicewrld_files.go.

const (
	// juiceWRLDID takes the place of a spreadsheet's ID. Google's have no dots.
	juiceWRLDID = "juicewrldapi.com"
	juiceSite   = "https://juicewrldapi.com/"
	// The paths need their slash at the end, or the server redirects to an http address.
	juiceAPI      = juiceSite + "juicewrld/"
	juiceDownload = juiceAPI + "files/download/"

	juiceArtist = "Juice WRLD"
	// juiceFirstTab is shown after the source is added, if the API still has it.
	juiceFirstTab = "unreleased"
	juiceName     = "the Juice WRLD API"

	juicePageSize = 100 // the most that the API returns
	juiceMaxPages = 300
)

// isJuiceURL reports whether a link leads to the API's site.
func isJuiceURL(u *url.URL) bool {
	host := strings.ToLower(u.Hostname())
	return host == juiceWRLDID || host == "www."+juiceWRLDID
}

// sourceURL is the page of a source for the browser.
func sourceURL(sourceID string) string {
	if sourceID == juiceWRLDID {
		return juiceSite
	}
	return sheetsRoot + sourceID + "/edit"
}

// juicePage is one page of a list.
type juicePage[T any] struct {
	Count   int     `json:"count"`
	Next    *string `json:"next"`
	Results []T     `json:"results"`
}

type juiceEra struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	TimeFrame   string `json:"time_frame"`
}

type juiceSong struct {
	ID          int64    `json:"id"`
	Name        string   `json:"name"`
	Category    string   `json:"category"`
	Era         juiceEra `json:"era"`
	Album       string   `json:"album"`
	Path        string   `json:"path"` // of the file; empty if there is none
	TrackTitles []string `json:"track_titles"`
	Artists     string   `json:"credited_artists"`
	Producers   string   `json:"producers"`
	Engineers   string   `json:"engineers"`
	Locations   string   `json:"recording_locations"`
	Recorded    string   `json:"record_dates"`
	Released    string   `json:"release_date"`
	Leaked      string   `json:"date_leaked"`
	Length      string   `json:"length"`
	Bitrate     string   `json:"bitrate"` // of the known originals, not of the file at Path
	Info        string   `json:"additional_information"`
	FileNames   string   `json:"file_names"`
	LeakType    string   `json:"leak_type"`
	ImageURL    string   `json:"image_url"`
}

type juiceAlbum struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	ReleaseDate string `json:"release_date"`
	Description string `json:"description"`
	CoverURL    string `json:"cover_url"`
}

func (a juiceAlbum) album() album {
	year, _ := strconv.Atoi(yearPattern.FindString(a.ReleaseDate))
	return album{Key: nameKey(a.Title), Name: strings.TrimSpace(a.Title), Description: tidyLines(a.Description),
		Year: year, imageURL: juiceImage(a.CoverURL)}
}

func (c *Catalog) fetchJuiceWorkbook(ctx context.Context) (workbook, error) {
	var answer struct {
		Categories []struct {
			Value string `json:"value"`
			Label string `json:"label"`
		} `json:"categories"`
	}
	if err := c.fetchJuice(ctx, "categories/", nil, &answer); err != nil {
		return workbook{}, err
	}
	book := workbook{title: "Juice WRLD API", artist: juiceArtist}
	for _, category := range answer.Categories {
		if category.Value != "" {
			book.tabs = append(book.tabs, workbookTab{gid: category.Value, name: cmp.Or(category.Label, category.Value)})
		}
	}
	channels, err := c.fetchJuiceChannels(ctx)
	if err != nil {
		return book, err
	}
	book.tabs = append(book.tabs, channels...)
	if len(book.tabs) == 0 {
		return book, &problemError{kind: models.CatalogOther, message: "The Juice WRLD API lists no songs right now."}
	}
	return book, nil
}

func (c *Catalog) fetchJuiceTab(ctx context.Context, category string) (tab, error) {
	if channel, ok := strings.CutPrefix(category, juiceFilesTab); ok {
		return c.fetchJuiceFiles(ctx, channel)
	}
	albums, err := fetchJuiceList(ctx, c, "albums/", nil, func(a juiceAlbum) int64 { return a.ID })
	if err != nil {
		return tab{}, err
	}
	songs, err := fetchJuiceList(ctx, c, "songs/", url.Values{"category": {category}}, func(s juiceSong) int64 { return s.ID })
	if err != nil {
		return tab{}, err
	}
	songs = slices.DeleteFunc(songs, func(s juiceSong) bool { return s.Category != category })
	return juiceTab(albums, songs), nil
}

// fetchJuiceList reads all pages of a list. Fewer entries than the API counts are an error,
// because they would look like songs that were removed.
func fetchJuiceList[T any](ctx context.Context, c *Catalog, path string, query url.Values, id func(T) int64) ([]T, error) {
	var all []T
	seen := map[int64]bool{}
	for number := 1; number <= juiceMaxPages; number++ {
		q := url.Values{"page": {strconv.Itoa(number)}, "page_size": {strconv.Itoa(juicePageSize)}}
		for key, values := range query {
			q[key] = values
		}
		var page juicePage[T]
		if err := c.fetchJuice(ctx, path, q, &page); err != nil {
			return nil, err
		}
		for _, item := range page.Results {
			// An entry moves to the next page if another one is added before it meanwhile.
			if !seen[id(item)] {
				seen[id(item)] = true
				all = append(all, item)
			}
		}
		if page.Next == nil {
			if len(all) < page.Count {
				break
			}
			return all, nil
		}
	}
	return nil, &problemError{kind: models.CatalogOther,
		message: "The Juice WRLD API sent an incomplete list. Try again in a few minutes."}
}

// fetchJuice reads one address of the API into answer.
func (c *Catalog) fetchJuice(ctx context.Context, path string, query url.Values, answer any) error {
	ctx, cancel := context.WithTimeout(ctx, pageTimeout)
	defer cancel()
	address := juiceAPI + path
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	fail := func(err error) error {
		if isNetworkError(err) {
			return &problemError{kind: models.CatalogOffline, cause: err,
				message: "Could not reach " + juiceName + ". Check your internet connection."}
		}
		return &problemError{kind: models.CatalogOther, cause: err, message: "Could not read " + juiceName + ": " + err.Error()}
	}
	res, err := c.request(ctx, http.MethodGet, address, nil)
	if err != nil {
		return fail(err)
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusTooManyRequests:
		return &problemError{kind: models.CatalogOther,
			message: "The Juice WRLD API is limiting requests right now. Try again in a few minutes."}
	default:
		return fail(fmt.Errorf("it answered with status %d", res.StatusCode))
	}
	data, err := readLimited(res.Body, maxPageBytes)
	if err != nil {
		return fail(err)
	}
	if err := json.Unmarshal(data, answer); err != nil {
		return fail(fmt.Errorf("its answer has an unknown format: %w", err))
	}
	return nil
}

func juiceTab(albums []juiceAlbum, songs []juiceSong) tab {
	p := rowParser{tab: tab{HasSongs: true, Albums: []album{}, Songs: []song{}}, byKey: map[string]int{}, altNames: map[string][]string{}}
	official := map[string]juiceAlbum{}
	for _, a := range albums {
		if key := nameKey(a.Title); official[key].Title == "" {
			official[key] = a
		}
	}
	covers := map[string]map[string]int{} // how often an album's songs have each image
	for _, entry := range songs {
		s := entry.song()
		if name := entry.albumName(); name != "" {
			s.AlbumKey = nameKey(name)
			a := album{Key: s.AlbumKey, Name: name}
			if known, ok := official[a.Key]; ok {
				a = known.album()
			}
			if strings.TrimSpace(entry.Album) == "" {
				a.Timeline = tidyLines(entry.Era.TimeFrame)
			}
			p.addAlbum(a)
			if image := juiceImage(entry.ImageURL); image != "" {
				if covers[a.Key] == nil {
					covers[a.Key] = map[string]int{}
				}
				covers[a.Key][image]++
			}
		}
		s.Key = songKey(s)
		p.tab.Songs = append(p.tab.Songs, s)
	}
	for i := range p.tab.Albums {
		a := &p.tab.Albums[i]
		if a.imageURL != "" {
			continue
		}
		for image, n := range covers[a.Key] {
			if best := covers[a.Key][a.imageURL]; n > best || n == best && image < a.imageURL {
				a.imageURL = image
			}
		}
	}
	p.dedupeKeys()
	return p.tab
}

// curlyBrackets are how the API nests a third pair of brackets, as in "Skit (X) [feat. Y] {v1}".
var curlyBrackets = strings.NewReplacer("{", "[", "}", "]")

func (e juiceSong) song() song {
	title := curlyBrackets.Replace(e.Name)
	name := parseSongName(title, e.Artists)
	s := song{
		Title:       name.title,
		Leads:       name.leads,
		LeadUnknown: name.leadUnknown,
		Features:    name.features,
		Producers:   appendNames(name.producers, splitNames(e.Producers)),
		Engineers:   appendNames(name.engineers, splitNames(e.Engineers)),
		Markers:     name.markers,
		Notes:       e.notes(),
		Length:      known(tidyLines(e.Length)),
		Recorded:    juiceDate(e.Recorded),
		Surfaced:    juiceDate(cmp.Or(e.Leaked, e.Released)),
	}
	s.Type, s.Availability = e.kind()
	for _, alt := range e.TrackTitles {
		alt = strings.TrimSpace(curlyBrackets.Replace(clip(alt)))
		if key := nameKey(alt); !isUnknown(alt) && key != nameKey(title) && key != nameKey(s.Title) {
			s.AltTitles = appendNames(s.AltTitles, []string{alt})
		}
	}
	for _, date := range []string{e.Released, e.Recorded} {
		if year := yearPattern.FindString(date); year != "" && s.Year == 0 {
			s.Year, _ = strconv.Atoi(year)
		}
	}
	if e.Path != "" {
		s.Links = []string{juiceFile("", e.Path)}
	}
	return s
}

var (
	eraRemark = regexp.MustCompile(`\s*\([^)]*\)\s*$`)
	eraWord   = regexp.MustCompile(`(?i)\s+(?:era|project|collection)$`)
	// eraOfSingles matches the eras that only say where a song came out.
	eraOfSingles = regexp.MustCompile(`(?i)\breleases grouping$`)
)

// albumName is the album that a song is on, or else the era it is from, as in the sheets. It
// is empty for a single.
func (e juiceSong) albumName() string {
	if name := strings.TrimSpace(clip(e.Album)); name != "" {
		return name
	}
	return e.Era.albumName()
}

func (e juiceEra) albumName() string {
	era := strings.TrimSpace(eraRemark.ReplaceAllString(clip(cmp.Or(e.Description, e.Name)), ""))
	if eraOfSingles.MatchString(era) || isUnknown(era) {
		return ""
	}
	return eraWord.ReplaceAllString(era, "")
}

// kind splits "Throwaway Track (Open Verse)" into the type and what there is of the song. In
// other categories, the brackets say something else, such as "(First Lead Single)".
func (e juiceSong) kind() (kind, availability string) {
	text := strings.Join(strings.Fields(clip(e.LeakType)), " ")
	if e.Category != "unreleased" && e.Category != "unsurfaced" {
		return known(text), ""
	}
	var base strings.Builder
	var remarks []string
	for _, g := range splitGroups(text) {
		if g.bracket == 0 {
			base.WriteString(g.text)
		} else {
			remarks = append(remarks, g.text)
		}
	}
	availability = strings.Join(remarks, ", ")
	if availability == "Completed" { // both spellings are common
		availability = "Complete"
	}
	return known(strings.Join(strings.Fields(base.String()), " ")), known(availability)
}

func (e juiceSong) notes() string {
	var notes []string
	for _, note := range []struct{ label, text string }{
		{"", e.Info}, {"File name: ", e.FileNames}, {"Originals: ", e.Bitrate}, {"Recorded at: ", e.Locations},
	} {
		text := tidyLines(note.text)
		if isUnknown(text) {
			continue
		}
		if note.label != "" {
			text = strings.Join(strings.Fields(text), " ")
		}
		notes = append(notes, note.label+text)
	}
	return strings.Join(notes, "\n")
}

var dateLabel = regexp.MustCompile(`^(?:Recorded|Surfaced|Released)\s*`)

// juiceDate drops the word that repeats the field's name, as in "Recorded\nMay 1, 2018."
func juiceDate(text string) string {
	text = dateLabel.ReplaceAllString(strings.Join(strings.Fields(clip(text)), " "), "")
	return known(strings.TrimSuffix(text, "."))
}

// juiceFile is the public download of a file, given its path in a channel.
func juiceFile(channel, path string) string {
	return juiceDownload + "?" + juiceFileQuery(channel, path)
}

// juiceFileQuery leaves out the main channel, which is the default.
func juiceFileQuery(channel, path string) string {
	query := "path=" + strings.ReplaceAll(url.QueryEscape(path), "+", "%20")
	if channel != "" && channel != juiceMainChannel {
		query += "&channel=" + url.QueryEscape(channel)
	}
	return query
}

// juiceImage is the address of an image, which is a path on the site or of a file. It is
// empty for anything else.
func juiceImage(path string) string {
	switch path = strings.TrimSpace(path); {
	case path == "", strings.Contains(path, "://"):
		return ""
	case strings.HasPrefix(path, "/"):
		return juiceSite + (&url.URL{Path: strings.TrimLeft(path, "/")}).EscapedPath()
	}
	return juiceFile("", path)
}
