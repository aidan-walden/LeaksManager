package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"leaks-manager/internal/models"
)

const (
	maxSongBytes = 600 << 20
	// stallTimeout ends a download that stops sending. There is no limit on the total time.
	stallTimeout = 45 * time.Second
)

// host is a file host that lets anyone download without a captcha, a login or a payment.
// Each uses the request that the download button on its page makes. A link to any other
// host opens in the browser.
type host struct {
	names   []string
	path    *regexp.Regexp // captures the file's ID
	resolve func(ctx context.Context, c *Catalog, id string) (downloadURL string, err error)
}

var hosts = []host{
	{
		names: []string{"pillows.su", "www.pillows.su"},
		path:  regexp.MustCompile(`^/f/([0-9A-Za-z]{8,64})/?$`),
		resolve: func(_ context.Context, _ *Catalog, id string) (string, error) {
			return "https://api.pillows.su/api/download/" + id, nil
		},
	},
	{
		names:   []string{"imgur.gg", "www.imgur.gg"},
		path:    regexp.MustCompile(`^/f/([0-9A-Za-z_-]{4,32})/?$`),
		resolve: resolveImgurGG,
	},
}

func findHost(link string) (h host, id string, ok bool) {
	u, err := url.Parse(link)
	if err != nil {
		return host{}, "", false
	}
	for _, h := range hosts {
		for _, name := range h.names {
			if strings.EqualFold(u.Host, name) {
				if m := h.path.FindStringSubmatch(u.Path); m != nil {
					return h, m[1], true
				}
			}
		}
	}
	return host{}, "", false
}

func isDownloadable(link string) bool {
	_, _, ok := findHost(link)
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

func resolveImgurGG(ctx context.Context, c *Catalog, id string) (string, error) {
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

// download saves a link's file to dst and returns the name that the host gives it.
func (c *Catalog) download(ctx context.Context, link string, dst io.Writer, progress func(received, total int64)) (filename string, err error) {
	h, id, ok := findHost(link)
	if !ok {
		return "", errors.New("the app can't download from this host")
	}
	downloadURL, err := h.resolve(ctx, c, id)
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
