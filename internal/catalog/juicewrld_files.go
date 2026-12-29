package catalog

import (
	"cmp"
	"context"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"leaks-manager/internal/models"
)

// The file browser of the Juice WRLD API has several channels, each with its own folders. They
// hold the original files, instrumentals, edits and so on, about which only a path is known.

const (
	juiceFilesTab    = "files:" // before the channel's name, in a tab's ID
	juiceMainChannel = "comp"
)

type juiceEntry struct {
	Type      string `json:"type"`
	Path      string `json:"path"`
	SizeHuman string `json:"size_human"`
}

func (c *Catalog) fetchJuiceChannels(ctx context.Context) ([]workbookTab, error) {
	var answer struct {
		Channels []struct {
			Slug string `json:"slug"`
			Name string `json:"name"`
		} `json:"channels"`
	}
	if err := c.fetchJuice(ctx, "files/channels/", nil, &answer); err != nil {
		return nil, err
	}
	var tabs []workbookTab
	for _, channel := range answer.Channels {
		if channel.Slug != "" {
			tabs = append(tabs, workbookTab{gid: juiceFilesTab + channel.Slug, name: "Files: " + cmp.Or(channel.Name, channel.Slug)})
		}
	}
	return tabs, nil
}

func (c *Catalog) fetchJuiceFiles(ctx context.Context, channel string) (tab, error) {
	var list struct {
		Items    []juiceEntry `json:"items"`
		Building bool         `json:"building"`
	}
	if err := c.fetchJuice(ctx, "files/list-all/", url.Values{"channel": {channel}}, &list); err != nil {
		return tab{}, err
	}
	if list.Building {
		return tab{}, &problemError{kind: models.CatalogOther,
			message: "The Juice WRLD API is still preparing its list of files. Try again in a minute."}
	}
	listed := map[string]bool{} // the files that the other tabs have, with far more details
	if channel == juiceMainChannel {
		var playable struct {
			Results []struct {
				Path string `json:"path"`
			} `json:"results"`
		}
		if err := c.fetchJuice(ctx, "playable_songs/", nil, &playable); err != nil {
			return tab{}, err
		}
		for _, s := range playable.Results {
			listed[s.Path] = true
		}
	}
	albums, err := fetchJuiceList(ctx, c, "albums/", nil, func(a juiceAlbum) int64 { return a.ID })
	if err != nil {
		return tab{}, err
	}
	eras, err := fetchJuiceList(ctx, c, "eras/", nil, func(e juiceEra) int64 { return e.ID })
	if err != nil {
		return tab{}, err
	}
	files := slices.DeleteFunc(list.Items, func(e juiceEntry) bool { return e.Type != "file" || listed[e.Path] })
	return juiceFilesOf(channel, files, albums, eras), nil
}

// juiceKinds are the files worth a row, and what they are called. The app can't import the
// last two, so those open in the browser. All others are images, videos and the like.
var juiceKinds = map[string]string{".mp3": "MP3", ".m4a": "M4A", ".flac": "FLAC", ".wav": "WAV", ".aif": "AIFF", ".aiff": "AIFF",
	".ogg": "OGG", ".opus": "Opus", ".caf": "CAF", ".zip": "ZIP"}

func juiceFilesOf(channel string, files []juiceEntry, albums []juiceAlbum, eras []juiceEra) tab {
	p := rowParser{tab: tab{HasSongs: true, Albums: []album{}, Songs: []song{}}, byKey: map[string]int{}, altNames: map[string][]string{}}
	known := map[string]album{}
	for _, a := range albums {
		if a := a.album(); known[a.Key].Key == "" {
			known[a.Key] = a
		}
	}
	for _, era := range eras {
		name := era.albumName()
		if name == "" {
			continue
		}
		a, ok := known[nameKey(name)]
		if !ok {
			a = album{Key: nameKey(name), Name: name}
		}
		a.Timeline = tidyLines(era.TimeFrame)
		known[a.Key] = a
		if short := nameKey(era.Name); known[short].Key == "" { // some folders are called "GB&GR"
			known[short] = a
		}
	}
	for _, file := range files {
		kind := juiceKinds[strings.ToLower(path.Ext(file.Path))]
		if kind == "" {
			continue
		}
		s := juiceFileSong(file.Path)
		s.Key = hashKey("file", channel, file.Path)
		s.Quality, s.Notes = kind, tidyLines(file.SizeHuman)
		s.Links = []string{juiceFile(channel, file.Path)}
		folders := strings.Split(path.Dir(file.Path), "/")
		for _, folder := range slices.Backward(folders) {
			if a, ok := known[folderKey(folder)]; ok {
				p.addAlbum(a)
				s.AlbumKey = a.Key
				break
			}
		}
		p.tab.Songs = append(p.tab.Songs, s)
	}
	return p.tab
}

var (
	folderNumber = regexp.MustCompile(`^\d+\s*[.\-]?\s+`)
	folderWords  = regexp.MustCompile(`(?i)[\s(\[]+(?:sessions?|edits|masters)[)\]]*$|\s*\[JW3\]$|\s*\(JW3\)$`)
	// juiceSongs are the folders whose files are the songs themselves.
	juiceSongs  = regexp.MustCompile(`(?i)^(?:compilation|original files|(?:un)?released discogra\w+)$`)
	trackNumber = regexp.MustCompile(`^\d{1,2}-\s+`)
	juiceLead   = regexp.MustCompile(`(?i)^(?:juice(?: ?wrld)?|jw)\s*[-–_]\s*`)
)

// folderKey is the key of the album that a folder such as "10. OUTSIDERS (JW3) SESSIONS" is for.
func folderKey(folder string) string {
	folder = folderNumber.ReplaceAllString(clip(folder), "")
	for {
		short := folderWords.ReplaceAllString(folder, "")
		if short == folder || short == "" {
			return nameKey(folder)
		}
		folder = short
	}
}

// juiceFileSong reads what a file's path says about it.
func juiceFileSong(filePath string) song {
	base := path.Base(filePath)
	base = strings.TrimSpace(strings.TrimSuffix(base, path.Ext(base)))
	title := juiceLead.ReplaceAllString(trackNumber.ReplaceAllString(base, ""), "")
	// Everything here is about one artist. Other names that a file starts with stay in the title.
	name := parseSongName(cmp.Or(title, base), juiceArtist)
	top, folders, _ := strings.Cut(path.Dir(filePath), "/")
	top = folderNumber.ReplaceAllString(top, "")
	s := song{
		Title: cmp.Or(name.title, base), Leads: name.leads, Features: name.features, Producers: name.producers,
		Engineers: name.engineers, Markers: name.markers, Section: folders, Type: top, Edit: !juiceSongs.MatchString(top),
	}
	if strings.EqualFold(top, "Instrumentals") { // by its producer, whom the file's tags may name
		s.Leads, s.LeadUnknown = nil, true
	}
	return s
}
