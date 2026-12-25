package catalog

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"leaks-manager/internal/metadata"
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

func checkStatus(res *http.Response) error {
	switch {
	case res.StatusCode == http.StatusOK:
		return nil
	case res.StatusCode == http.StatusNotFound, res.StatusCode == http.StatusGone:
		return errors.New("the file no longer exists on the host")
	case res.StatusCode == http.StatusUnauthorized, res.StatusCode == http.StatusForbidden:
		return errNeedsBrowser
	case res.StatusCode == http.StatusTooManyRequests:
		return errors.New("the host is limiting downloads right now; try again in a few minutes")
	}
	return fmt.Errorf("the host answered with status %d", res.StatusCode)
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

// --- Checking what was downloaded ---

// audioFormat is what a file's content shows it to be.
type audioFormat struct {
	ext string
	// canTag is false for formats that metadata.Write doesn't support.
	canTag bool
}

// sniffAudio identifies a file by its content, because names and types from a host prove
// nothing. It fails for anything that isn't a song.
func sniffAudio(f io.ReadSeeker) (audioFormat, error) {
	head := make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return audioFormat{}, fmt.Errorf("read the file: %w", err)
	}
	head = head[:n]
	at := func(i int, magic string) bool {
		return len(head) >= i+len(magic) && string(head[i:i+len(magic)]) == magic
	}

	switch {
	case at(0, "fLaC"):
		return audioFormat{".flac", true}, nil
	case at(0, "OggS"):
		// The first page holds the codec's header.
		if bytes.Contains(head, []byte("\x01vorbis")) {
			return audioFormat{".ogg", true}, nil
		}
		if bytes.Contains(head, []byte("OpusHead")) {
			return audioFormat{".opus", false}, nil
		}
		return audioFormat{}, errors.New("the file is an Ogg file without Vorbis or Opus audio")
	case at(4, "ftyp"):
		if at(8, "M4A") || at(8, "M4B") {
			return audioFormat{".m4a", true}, nil
		}
		video, err := hasVideoTrack(f)
		if err != nil {
			return audioFormat{}, err
		}
		if video {
			return audioFormat{}, errors.New("the file is a video, not a song")
		}
		return audioFormat{".m4a", true}, nil
	case at(0, "RIFF") && at(8, "WAVE"), at(0, "RF64") && at(8, "WAVE"):
		return audioFormat{".wav", false}, nil
	case at(0, "FORM") && (at(8, "AIFF") || at(8, "AIFC")):
		return audioFormat{".aiff", false}, nil
	case at(0, "ID3"), len(head) >= 2 && head[0] == 0xFF && head[1]&0xE0 == 0xE0 && head[1]&0x06 != 0:
		return audioFormat{".mp3", true}, nil // layer bits of zero would be AAC
	case at(0, "PK\x03\x04"), at(0, "Rar!"), at(0, "7z\xBC\xAF"):
		return audioFormat{}, errors.New("the file is an archive, not a single song")
	case at(0, "\x1A\x45\xDF\xA3"):
		return audioFormat{}, errors.New("the file is a video, not a song")
	case strings.HasPrefix(http.DetectContentType(head), "text/html"):
		return audioFormat{}, errNeedsBrowser
	}
	return audioFormat{}, errors.New("the file isn't in a supported audio format")
}

// hasVideoTrack looks for a video handler in the MP4 file's index.
func hasVideoTrack(f io.ReadSeeker) (bool, error) {
	const maxIndex = 64 << 20
	offset := int64(0)
	for range 10_000 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return false, err
		}
		var header [16]byte
		if _, err := io.ReadFull(f, header[:8]); err != nil {
			break // the end of the file
		}
		size, headerSize := int64(binary.BigEndian.Uint32(header[:4])), int64(8)
		if size == 1 {
			if _, err := io.ReadFull(f, header[8:]); err != nil {
				break
			}
			size, headerSize = int64(binary.BigEndian.Uint64(header[8:])), 16
		}
		if string(header[4:8]) == "moov" {
			index, err := io.ReadAll(io.LimitReader(f, min(max(size-headerSize, 0), maxIndex)))
			if err != nil {
				return false, err
			}
			// A handler box is its name, 8 bytes of version and padding, then the type.
			for rest := index; ; {
				i := bytes.Index(rest, []byte("hdlr"))
				if i < 0 || len(rest) < i+16 {
					return false, nil
				}
				if string(rest[i+12:i+16]) == "vide" {
					return true, nil
				}
				rest = rest[i+4:]
			}
		}
		if size < headerSize || offset+size < offset {
			break // the last box, or a broken one
		}
		offset += size
	}
	return false, errors.New("the file is a damaged MP4 file")
}

// checkAudio makes sure that the file at path is a song that can be imported. It renames the
// file to have the extension that fits its content, which TagLib needs, and returns the new
// path.
func checkAudio(path string) (audioFormat, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return audioFormat{}, path, err
	}
	format, err := sniffAudio(f)
	if err := errors.Join(err, f.Close()); err != nil {
		return format, path, err
	}
	named := path + format.ext
	if err := os.Rename(path, named); err != nil {
		return format, path, err
	}
	if _, err := metadata.Read(named); err != nil {
		return format, named, errors.New("the file is damaged or has no audio in it")
	}
	return format, named, nil
}

var fileExtension = regexp.MustCompile(`\.[A-Za-z0-9]{2,5}$`)

// safeFilename makes a host's file name fit for every platform's file system, with the
// extension that the content calls for. The rest of the name stays, because producers are
// matched from it.
func safeFilename(name, ext string) string {
	name = fileExtension.ReplaceAllString(name, "")
	name = strings.Map(func(r rune) rune {
		switch {
		case strings.ContainsRune(`/\:*?"<>|`, r):
			return '_'
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == utf8.RuneError:
			return -1
		}
		return r
	}, name)
	for len(name) > 150 { // most file systems take 255 bytes, and storage adds a prefix
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	name = strings.Trim(name, " .")
	if name == "" {
		name = "song"
	}
	return name + ext
}
