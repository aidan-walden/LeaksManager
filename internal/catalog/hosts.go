package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// --- pillows.su ---

var pillows = baseDownloader{
	hosts: []string{"pillows.su", "www.pillows.su"},
	path:  regexp.MustCompile(`^/f/([0-9A-Za-z]{8,64})/?$`),
	files: "https://api.pillows.su/api/download/",
}

// --- imgur.gg ---

type imgurGGDownloader struct{ baseDownloader }

var imgurGG = imgurGGDownloader{baseDownloader{
	hosts: []string{"imgur.gg", "www.imgur.gg"},
	path:  regexp.MustCompile(`^/f/([0-9A-Za-z_-]{4,32})/?$`),
}}

// FileURL asks the host, which signs an address for each download.
func (imgurGGDownloader) FileURL(ctx context.Context, c *Catalog, id string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := c.request(ctx, http.MethodPost, "https://imgur.gg/api/file/"+url.PathEscape(id)+"/download", strings.NewReader("{}"))
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if err := checkStatus(res); err != nil {
		return "", err
	}
	body, err := readLimited(res.Body, 1<<20)
	if err != nil {
		return "", err
	}
	var answer struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(body, &answer); err != nil || answer.URL == "" {
		return "", errNeedsBrowser // such as a password form
	}
	u, err := url.Parse(answer.URL)
	if err != nil || !strings.HasSuffix(u.Hostname(), ".imgur.gg") {
		return "", errors.New("the host answered with an unexpected link")
	}
	return answer.URL, nil
}

// --- The Juice WRLD API ---

type juiceWRLDDownloader struct{ baseDownloader }

// path matches the name of a file here. The API also has archives of recording sessions,
// videos and so on, which the app can't import.
var juiceWRLD = juiceWRLDDownloader{baseDownloader{
	hosts: []string{juiceWRLDID, "www." + juiceWRLDID},
	path:  regexp.MustCompile(`(?i).\.(?:mp3|m4a|flac|wav|aiff?|ogg|opus)$`),
	files: juiceDownload + "?",
}}

// FileID is the query that names the file, because the same path can exist in two channels.
func (d juiceWRLDDownloader) FileID(link *url.URL) (string, bool) {
	query := link.Query()
	path := query.Get("path")
	if !d.owns(link) || strings.TrimSuffix(link.Path, "/") != "/juicewrld/files/download" || !d.path.MatchString(path) {
		return "", false
	}
	return juiceFileQuery(query.Get("channel"), path), true
}

func (d juiceWRLDDownloader) FileURL(_ context.Context, _ *Catalog, id string) (string, error) {
	return d.files + id, nil
}
