package icloud

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	amcore "github.com/SyngUp/amcore-hiro-go"
	"github.com/SyngUp/amcore-hiro-go/ampapi"
	"github.com/SyngUp/amcore-hiro-go/ampapi/library"
	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"

	"leaks-manager/internal/models"
)

const (
	maxSongBytes  = 2 << 30
	maxImageBytes = 12 << 20
	// stallTimeout ends a download that stops sending. There is no limit on the total time.
	stallTimeout = 45 * time.Second
	// maxLookups is how many songs to look up one by one. For more it is cheaper to page
	// through the whole library, 100 songs at a time.
	maxLookups = 25
	pageSize   = 100
)

var (
	// ErrNoUpload means that Apple has no unencrypted file for a song, so the user didn't
	// upload it, or Apple isn't done with it.
	ErrNoUpload = errors.New("Apple Music has no uploaded file for this song")
	// ErrOffline means that Apple couldn't be reached at all.
	ErrOffline = errors.New("couldn't reach Apple Music: check your internet connection")

	errStalled = errors.New("Apple Music stopped sending the file")
)

// Remote reads the user's iCloud Music Library. It never changes anything in it.
type Remote struct {
	account string
	tracks  trackLister
	songs   songReader
	http    *http.Client
}

// trackLister is what a Remote needs from *cloudlibrary.Client.
type trackLister interface {
	DAAPSession(ctx context.Context) (cloudlibrary.DAAPSessionInfo, error)
	ListTracksDelta(ctx context.Context, sinceRevision uint32) (cloudlibrary.TrackDelta, error)
}

// songReader is what a Remote needs from the web API. Tests replace it.
type songReader interface {
	Songs(ctx context.Context, offset, limit int) (library.Page, error)
	Song(ctx context.Context, id string) (library.Song, error)
	UploadAsset(ctx context.Context, id string) (ampapi.UploadAssetInfo, error)
}

// Account is Account.Key for the account that this library belongs to.
func (r *Remote) Account() string { return r.account }

// Revision returns the library's current revision, with a single small request.
func (r *Remote) Revision(ctx context.Context) (uint32, error) {
	session, err := r.tracks.DAAPSession(ctx)
	if err != nil {
		return 0, remoteError(ctx, err)
	}
	return session.Revision, nil
}

// Changes returns what changed since a revision, or for 0, the whole library. Apple can also
// answer with the whole library when it was asked for changes.
func (r *Remote) Changes(ctx context.Context, since uint32) (models.ICloudChanges, error) {
	delta, err := r.tracks.ListTracksDelta(ctx, since)
	if err != nil {
		return models.ICloudChanges{}, remoteError(ctx, err)
	}
	changes := models.ICloudChanges{Revision: delta.Revision, Full: !delta.IsDelta}
	if delta.IsDelta {
		changes.Deleted = delta.DeletedIDs
	}
	for _, t := range delta.Tracks {
		if t.UniversalID == "" {
			continue // still being uploaded; it changes again once it has an ID
		}
		changes.Tracks = append(changes.Tracks, models.ICloudTrack{
			ID: t.UniversalID, CloudID: t.CloudID, DurationMS: int(t.DurationMS),
			Tags: models.ICloudTags{
				Title: t.Title, Artist: t.Artist, Album: t.Album, AlbumArtist: t.AlbumArtist, Genre: t.Genre,
				Composer: t.Composer, Year: int(t.Year), TrackNumber: int(t.TrackNumber),
			},
		})
	}
	return changes, nil
}

// Uploaded tells for each song whether the user uploaded it: true if it has no counterpart in
// the catalog, false if it has one. It leaves out the songs that Apple says neither about,
// such as one that the catalog lost, or one that was uploaded only just now.
func (r *Remote) Uploaded(ctx context.Context, ids []string) (map[string]bool, error) {
	uploaded := map[string]bool{}
	note := func(id string, isUpload bool, catalogID string) {
		if isUpload || catalogID != "" {
			uploaded[id] = isUpload
		}
	}
	if len(ids) <= maxLookups {
		for _, id := range ids {
			song, err := r.songs.Song(ctx, id)
			if ampapi.IsNotFound(err) {
				continue
			}
			if err != nil {
				return nil, remoteError(ctx, err)
			}
			note(id, song.Uploaded, song.CatalogID)
		}
		return uploaded, nil
	}

	missing := make(map[string]bool, len(ids))
	for _, id := range ids {
		missing[id] = true
	}
	for offset := 0; len(missing) > 0; {
		page, err := r.songs.Songs(ctx, offset, pageSize)
		if err != nil {
			return nil, remoteError(ctx, err)
		}
		for _, item := range page.Items {
			if missing[item.ID] {
				delete(missing, item.ID)
				note(item.ID, item.Uploaded, item.CatalogID)
			}
		}
		// A change to the library during the scan can shift a song past it. The song is
		// then left out, and looked up again later.
		offset += len(page.Items)
		if !page.HasMore || len(page.Items) == 0 {
			break
		}
	}
	return uploaded, nil
}

// Download writes the file that the user uploaded to dst, and returns where its artwork is,
// or "". It fails with ErrNoUpload for a song that only exists with copy protection.
func (r *Remote) Download(ctx context.Context, id string, dst io.Writer) (artworkURL string, err error) {
	for retried := false; ; retried = true {
		asset, err := r.songs.UploadAsset(ctx, id)
		if err != nil {
			return "", remoteError(ctx, err)
		}
		err = r.fetch(ctx, asset.URL, maxSongBytes, dst)
		// The link is new, but a refused one may still have expired: Apple caches them.
		if status, ok := errors.AsType[statusError](err); ok && !retried &&
			(status == http.StatusForbidden || status == http.StatusGone || status == http.StatusUnauthorized) {
			continue
		}
		return asset.ArtworkURL, err
	}
}

// Artwork downloads the image that Download returned the address of.
func (r *Remote) Artwork(ctx context.Context, rawURL string) ([]byte, error) {
	rawURL = strings.NewReplacer("{w}", "1200", "{h}", "1200", "{c}", "bb", "{f}", "jpg").Replace(rawURL)
	var data strings.Builder
	if err := r.fetch(ctx, rawURL, maxImageBytes, &data); err != nil {
		return nil, err
	}
	return []byte(data.String()), nil
}

type statusError int

func (e statusError) Error() string {
	return fmt.Sprintf("Apple Music answered with status %d", int(e))
}

// fetch never puts the URL in an error: whoever has it can download the file.
func (r *Remote) fetch(ctx context.Context, rawURL string, limit int64, dst io.Writer) error {
	u, err := url.Parse(rawURL)
	if err != nil || !fromApple(u) {
		return errors.New("Apple Music sent an unexpected link")
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stall := time.AfterFunc(stallTimeout, func() { cancel(errStalled) })
	defer stall.Stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return errors.New("Apple Music sent an unexpected link")
	}
	res, err := r.http.Do(req)
	if err != nil {
		return fetchError(ctx, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return statusError(res.StatusCode)
	}
	written, err := io.Copy(dst, &watchedReader{io.LimitReader(res.Body, limit+1), stall})
	switch {
	case err != nil:
		return fetchError(ctx, err)
	case written > limit:
		return fmt.Errorf("the file is larger than %d MB", limit>>20)
	case written == 0:
		return errors.New("Apple Music sent an empty file")
	}
	return nil
}

type watchedReader struct {
	io.Reader
	stall *time.Timer
}

func (r *watchedReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.stall.Reset(stallTimeout)
	}
	return n, err
}

func fetchError(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if withURL, ok := errors.AsType[*url.Error](err); ok {
		err = withURL.Err
	}
	return fmt.Errorf("download: %w", err)
}

// fromApple accepts the servers that keep uploaded songs and their artwork.
func fromApple(u *url.URL) bool {
	host := u.Hostname()
	return u.Scheme == "https" && u.User == nil && (strings.HasSuffix(host, ".blobstore.apple.com") ||
		strings.HasSuffix(host, "-blobstore.apple.com") || strings.HasSuffix(host, ".mzstatic.com"))
}

// newBlobClient returns a client that has no cookies and stays on Apple's servers.
func newBlobClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = stallTimeout
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || !fromApple(req.URL) {
				return errors.New("refused a redirect")
			}
			return nil
		},
	}
}

// remoteError is friendly, and lets the caller tell apart what to do about the error.
func remoteError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if protocol, ok := errors.AsType[*cloudlibrary.ProtocolError](err); ok && protocol.HTTPStatus == http.StatusUnauthorized {
		return ErrExpired
	}
	// The SDK has no name for this error.
	if strings.Contains(err.Error(), "no unencrypted upload asset") {
		return ErrNoUpload
	}
	if _, ok := errors.AsType[net.Error](err); ok {
		return ErrOffline
	}
	return friendly(err)
}

// accountSongs is the web API with the token of one sign-in.
type accountSongs struct {
	binding *amcore.PlaybackAccount
	library *library.Client
}

func (a *accountSongs) Songs(ctx context.Context, offset, limit int) (page library.Page, err error) {
	err = a.withToken(ctx, func(token string) error {
		page, err = a.library.Items(ctx, token, library.KindSongs,
			library.ItemsOptions{NewestFirst: true, Offset: offset, Limit: limit})
		return err
	})
	return page, err
}

func (a *accountSongs) Song(ctx context.Context, id string) (song library.Song, err error) {
	err = a.withToken(ctx, func(token string) error {
		song, err = a.library.Song(ctx, token, id)
		return err
	})
	return song, err
}

func (a *accountSongs) UploadAsset(ctx context.Context, id string) (ampapi.UploadAssetInfo, error) {
	return a.binding.UploadAsset(ctx, id)
}

// withToken gets a new token if Apple refuses the one that the SDK kept.
func (a *accountSongs) withToken(ctx context.Context, call func(token string) error) error {
	token, err := a.binding.MediaUserToken(ctx, "", false)
	if err != nil {
		return err
	}
	if err = call(token.MusicToken); !ampapi.IsUserTokenRejected(err) {
		return err
	}
	if token, err = a.binding.MediaUserToken(ctx, "", true); err != nil {
		return err
	}
	return call(token.MusicToken)
}
