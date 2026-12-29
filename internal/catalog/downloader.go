package catalog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"leaks-manager/internal/models"
)

const (
	maxSongBytes = 600 << 20
	// stallTimeout ends a download that stops sending. There is no limit on the total time.
	stallTimeout = 45 * time.Second
)

// Downloader gets files from one host. Each embeds baseDownloader and only adds what its host
// does differently. The transfer itself, with its limits, is the same for all: see
// Catalog.download.
//
// Only hosts that let anyone download without a captcha, a login or a payment have one, and it
// makes the request that the download button on the host's page makes. A link to any other host
// opens in the browser.
type Downloader interface {
	// Host is the host's main name.
	Host() string
	// FileID returns what identifies the file that a link leads to. It is the same for all ways
	// to write the link. ok is false if the link isn't one to a file of this host.
	FileID(link *url.URL) (id string, ok bool)
	// FileURL returns the address that sends the file. It may ask the host for it.
	FileURL(ctx context.Context, c *Catalog, id string) (string, error)
}

// downloaders lists every Downloader. The implementations are in hosts.go.
var downloaders = []Downloader{pillows, imgurGG, juiceWRLD}

// baseDownloader is for a host whose links have the file's ID in their path.
type baseDownloader struct {
	hosts []string // the main name first
	path  *regexp.Regexp
	files string // the address of a file, up to its ID
}

func (d baseDownloader) Host() string { return d.hosts[0] }

// owns reports whether a link leads to this host.
func (d baseDownloader) owns(link *url.URL) bool {
	return slices.ContainsFunc(d.hosts, func(name string) bool { return strings.EqualFold(link.Host, name) })
}

func (d baseDownloader) FileID(link *url.URL) (string, bool) {
	if !d.owns(link) {
		return "", false
	}
	m := d.path.FindStringSubmatch(link.Path)
	if m == nil {
		return "", false
	}
	return m[1], true
}

func (d baseDownloader) FileURL(_ context.Context, _ *Catalog, id string) (string, error) {
	return d.files + url.PathEscape(id), nil
}

func findDownloader(link string) (d Downloader, id string, ok bool) {
	u, err := url.Parse(link)
	if err != nil {
		return nil, "", false
	}
	for _, d := range downloaders {
		if id, ok := d.FileID(u); ok {
			return d, id, true
		}
	}
	return nil, "", false
}

func isDownloadable(link string) bool {
	_, _, ok := findDownloader(link)
	return ok
}

func catalogLinks(urls []string) []models.CatalogLink {
	links := make([]models.CatalogLink, len(urls))
	for i, raw := range urls {
		links[i] = models.CatalogLink{URL: raw, Downloadable: isDownloadable(raw)}
		if u, err := url.Parse(raw); err == nil {
			links[i].Host = strings.TrimPrefix(u.Hostname(), "www.")
		}
	}
	return links
}

var errNeedsBrowser = errors.New("the host asks for a confirmation that only a browser can give")

var errLimited = errors.New("the host is limiting downloads right now; try again in a few minutes")

// errGone is for a link that will probably never work again.
var errGone = errors.New("the file no longer exists on the host")

// statusError is for a host that has a problem itself.
type statusError int

func (e statusError) Error() string { return fmt.Sprintf("the host answered with status %d", int(e)) }

func checkStatus(res *http.Response) error {
	switch {
	case res.StatusCode == http.StatusOK:
		return nil
	case res.StatusCode == http.StatusNotFound, res.StatusCode == http.StatusGone:
		return errGone
	case res.StatusCode == http.StatusUnauthorized, res.StatusCode == http.StatusForbidden:
		return errNeedsBrowser
	case res.StatusCode == http.StatusTooManyRequests:
		return errLimited
	}
	return statusError(res.StatusCode)
}

// download is the part that all Downloaders share. It saves a link's file to dst and returns the name that the host gives it.
func (c *Catalog) download(ctx context.Context, link string, dst io.Writer, progress func(received, total int64)) (filename string, err error) {
	d, id, ok := findDownloader(link)
	if !ok {
		return "", errors.New("the app can't download from this host")
	}
	downloadURL, err := d.FileURL(ctx, c, id)
	if err != nil {
		return "", err
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer func() {
		if cause := context.Cause(ctx); err != nil && errors.Is(cause, errStalled) {
			err = errStalled
		}
	}()
	stall := time.AfterFunc(c.stallTimeout, func() { cancel(errStalled) })
	defer stall.Stop()

	res, err := c.request(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if err := checkStatus(res); err != nil {
		return "", err
	}
	if mediaType, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type")); mediaType == "text/html" {
		return "", errNeedsBrowser
	}
	tooLarge := fmt.Errorf("the file is larger than %d MB", maxSongBytes>>20)
	if res.ContentLength > maxSongBytes {
		return "", tooLarge
	}

	total := max(res.ContentLength, 0)
	received := int64(0)
	progress(0, total)
	buffer := make([]byte, 128<<10)
	for {
		n, err := res.Body.Read(buffer)
		if n > 0 {
			stall.Reset(c.stallTimeout)
			if received += int64(n); received > maxSongBytes {
				return "", tooLarge
			}
			if _, err := dst.Write(buffer[:n]); err != nil {
				return "", fmt.Errorf("save the file: %w", err)
			}
			progress(received, total)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
	}
	if received == 0 {
		return "", errors.New("the host sent an empty file")
	}
	if _, params, err := mime.ParseMediaType(res.Header.Get("Content-Disposition")); err == nil {
		filename = params["filename"]
	}
	if filename == "" {
		filename = filepath.Base(res.Request.URL.Path)
	}
	return filename, nil
}

var errStalled = errors.New("the host stopped sending the file")
