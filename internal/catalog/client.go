package catalog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"

	"golang.org/x/image/webp"

	"leaks-manager/internal/models"
)

const (
	maxPageBytes  = 48 << 20 // a tab with 3,000 songs is about 4 MB
	maxImageBytes = 12 << 20
	pageTimeout   = 90 * time.Second

	// userAgent is generic on purpose: hosts have no need to know which app this is.
	userAgent = "Mozilla/5.0 (compatible; MusicLibrary/1.0)"
)

// problemError is a failure that the catalog explains to the user.
type problemError struct {
	kind    models.CatalogProblemKind
	message string
	cause   error
}

func (e *problemError) Error() string { return e.message }
func (e *problemError) Unwrap() error { return e.cause }

// asProblem describes why a sheet couldn't be read. It returns nil for a cancelled request.
func asProblem(err error) *models.CatalogProblem {
	if problem, ok := errors.AsType[*problemError](err); ok {
		return &models.CatalogProblem{Kind: problem.kind, Message: problem.message}
	}
	if isNetworkError(err) {
		return &models.CatalogProblem{Kind: models.CatalogOffline,
			Message: "Could not reach Google Sheets. Check your internet connection."}
	}
	return &models.CatalogProblem{Kind: models.CatalogOther, Message: "Could not read the sheet: " + err.Error()}
}

func isNetworkError(err error) bool {
	if errors.Is(err, errBlockedAddress) || errors.Is(err, errInsecureURL) {
		return false
	}
	_, isNet := errors.AsType[net.Error](err)
	return isNet || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded)
}

var (
	errBlockedAddress = errors.New("the link points to a private network address")
	errInsecureURL    = errors.New("the link is not a secure (https) web link")
	errLoginPage      = errors.New("redirected to a login page")
)

// newHTTPClient returns a client for untrusted links. It only makes https connections to
// public addresses, and checks that again for every redirect. The address check happens
// after the name is resolved, so a host can't get around it with its DNS records. That is
// also why it ignores proxy settings.
func newHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 15 * time.Second, Control: refusePrivateAddress}
	return &http.Client{
		Transport: &http.Transport{
			DialContext:           dialer.DialContext,
			ForceAttemptHTTP2:     true,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 45 * time.Second,
			IdleConnTimeout:       60 * time.Second,
			MaxIdleConnsPerHost:   6,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 8 {
				return errors.New("too many redirects")
			}
			if req.URL.Host == "accounts.google.com" {
				return errLoginPage
			}
			return checkURL(req.URL)
		},
	}
}

func checkURL(u *url.URL) error {
	if u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Port() != "" && u.Port() != "443" {
		return errInsecureURL
	}
	return nil
}

func refusePrivateAddress(_, address string, _ syscall.RawConn) error {
	addr, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if !isPublic(addr.Addr()) {
		return errBlockedAddress
	}
	return nil
}

// reserved lists what netip's own checks leave out.
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // carrier NAT and Tailscale
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/32"), // Teredo and 6to4 can wrap a private address
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("fec0::/10"),
	netip.MustParsePrefix("::/96"),          // IPv4-compatible, long deprecated
	netip.MustParsePrefix("64:ff9b:1::/48"), // NAT64 inside a private network
}

var nat64 = netip.MustParsePrefix("64:ff9b::/96")

func isPublic(addr netip.Addr) bool {
	addr = addr.Unmap().WithZone("")
	if nat64.Contains(addr) {
		b := addr.As16()
		addr = netip.AddrFrom4([4]byte(b[12:]))
	}
	if !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return false
	}
	for _, prefix := range reserved {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

func (c *Catalog) request(ctx context.Context, method, rawURL string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, err
	}
	if err := checkURL(req.URL); err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.http.Do(req)
}

// readLimited reads a body and fails if it is larger than limit.
func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("the response is too large")
	}
	return data, nil
}

// --- Google Sheets ---

const sheetsRoot = "https://docs.google.com/spreadsheets/d/"

// parseSourceURL reads which source a link leads to: a sheet, or the Juice WRLD API. gid is
// the tab to show first, if the link names one.
func parseSourceURL(raw string) (sourceID, gid string, err error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err == nil && isJuiceURL(u) {
		return juiceWRLDID, juiceFirstTab, nil // every page stands for the whole database
	}
	return parseSheetURL(raw)
}

var sheetPath = regexp.MustCompile(`^/spreadsheets/(?:u/\d+/)?d/([A-Za-z0-9_-]{20,100})(?:/|$)`)

// parseSheetURL reads the ID of a sheet, and of the tab if the link names one.
func parseSheetURL(raw string) (spreadsheetID, gid string, err error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() != "docs.google.com" {
		return "", "", &problemError{kind: models.CatalogInvalid,
			message: "This link is not supported. Use one that starts with https://docs.google.com/spreadsheets/, or " + juiceSite + "."}
	}
	if strings.HasPrefix(u.Path, "/spreadsheets/d/e/") {
		return "", "", &problemError{kind: models.CatalogInvalid,
			message: "This is a “published to the web” link. Use the sheet's normal link, which ends in /edit."}
	}
	m := sheetPath.FindStringSubmatch(u.Path)
	if m == nil {
		return "", "", &problemError{kind: models.CatalogInvalid, message: "The link doesn't lead to a Google Sheet."}
	}
	gid = u.Query().Get("gid")
	if fragment, err := url.ParseQuery(u.Fragment); err == nil && gid == "" {
		gid = fragment.Get("gid")
	}
	if !gidPattern.MatchString(gid) {
		gid = ""
	}
	return m[1], gid, nil
}

var gidPattern = regexp.MustCompile(`^\d{1,20}$`)

func (c *Catalog) fetchWorkbook(ctx context.Context, spreadsheetID string) (workbook, error) {
	if spreadsheetID == juiceWRLDID {
		return c.fetchJuiceWorkbook(ctx)
	}
	var book workbook
	err := c.fetchSheetPage(ctx, sheetsRoot+spreadsheetID+"/htmlview", func(r io.Reader) (err error) {
		page, err := readLimited(r, maxPageBytes)
		if err != nil {
			return err
		}
		book, err = parseWorkbook(page)
		return err
	})
	return book, err
}

func (c *Catalog) fetchTab(ctx context.Context, spreadsheetID, gid string) (tab, error) {
	if spreadsheetID == juiceWRLDID {
		return c.fetchJuiceTab(ctx, gid)
	}
	var t tab
	err := c.fetchSheetPage(ctx, sheetsRoot+spreadsheetID+"/htmlview/sheet?headers=true&gid="+url.QueryEscape(gid),
		func(r io.Reader) (err error) {
			t, err = parseTab(&limitedReader{r: r, left: maxPageBytes})
			return err
		})
	return t, err
}

func (c *Catalog) fetchSheetPage(ctx context.Context, pageURL string, read func(io.Reader) error) error {
	ctx, cancel := context.WithTimeout(ctx, pageTimeout)
	defer cancel()
	private := &problemError{kind: models.CatalogPrivate,
		message: "This sheet is private. Its owner has to share it with “Anyone with the link”."}
	res, err := c.request(ctx, http.MethodGet, pageURL, nil)
	if errors.Is(err, errLoginPage) {
		return private
	}
	if err != nil {
		return err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		return read(res.Body)
	case http.StatusUnauthorized, http.StatusForbidden:
		return private
	case http.StatusNotFound, http.StatusGone, http.StatusBadRequest:
		return &problemError{kind: models.CatalogMissing, message: "Google has no sheet at this link. It may have been deleted."}
	case http.StatusTooManyRequests:
		return &problemError{kind: models.CatalogOther, message: "Google is limiting requests right now. Try again in a few minutes."}
	}
	return fmt.Errorf("Google answered with status %d", res.StatusCode)
}

// limitedReader is io.LimitReader, except that reaching the limit is an error and not the
// end: a sheet that is cut off would look like one that lost its songs.
type limitedReader struct {
	r    io.Reader
	left int64
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.left <= 0 {
		return 0, errors.New("the sheet is too large")
	}
	n, err := l.r.Read(p[:min(int64(len(p)), l.left)])
	l.left -= int64(n)
	return n, err
}

var imageSize = regexp.MustCompile(`=[a-z0-9-]*$`)

// fetchArtwork downloads an album's image. Google signs these links for a few minutes only,
// so this has to follow right after the fetch of the tab.
func (c *Catalog) fetchArtwork(ctx context.Context, imageURL string) (data []byte, ext string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	u, err := url.Parse(imageURL)
	if err != nil {
		return nil, "", err
	}
	if isJuiceURL(u) {
		return c.fetchImage(ctx, imageURL)
	}
	if u.Hostname() != "docs.google.com" && !strings.HasSuffix(u.Hostname(), ".googleusercontent.com") {
		return nil, "", errors.New("the image isn't on Google's servers")
	}
	// The page asks for a thumbnail. This asks for up to 1200 pixels.
	return c.fetchImage(ctx, imageSize.ReplaceAllString(imageURL, "")+"=s1200")
}

func (c *Catalog) fetchImage(ctx context.Context, imageURL string) (data []byte, ext string, err error) {
	res, err := c.request(ctx, http.MethodGet, imageURL, nil)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("status %d", res.StatusCode)
	}
	if data, err = readLimited(res.Body, maxImageBytes); err != nil {
		return nil, "", err
	}
	switch mime := http.DetectContentType(data); mime {
	case "image/jpeg":
		return data, ".jpg", nil
	case "image/png":
		return data, ".png", nil
	case "image/webp":
		data, err = webpToJPEG(data)
		return data, ".jpg", err
	default: // audio tags can only hold these two
		return nil, "", fmt.Errorf("unsupported image type %s", mime)
	}
}

// webpToJPEG is for artwork, which audio tags can't hold as WebP.
func webpToJPEG(data []byte) ([]byte, error) {
	const maxPixels = 24 << 20 // a small file can claim to be huge
	size, err := webp.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if int64(size.Width)*int64(size.Height) > maxPixels {
		return nil, errors.New("the image is too large")
	}
	img, err := webp.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err = jpeg.Encode(&out, img, &jpeg.Options{Quality: 92})
	return out.Bytes(), err
}
