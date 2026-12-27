package icloud

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net/http"

	amcore "github.com/SyngUp/amcore-hiro-go"
	"github.com/SyngUp/amcore-hiro-go/account"
	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"
)

// An upload announces the song, and from then on Apple may have it, whatever else goes wrong. The
// SDK's errors don't say whether it got that far, so this file watches its requests.

// UploadFailure says what is left of an upload that certainly failed.
type UploadFailure struct {
	// CloudID is of a track without audio that is still there, or 0.
	CloudID uint32
	Err     error
}

func (e *UploadFailure) Error() string { return e.Err.Error() }
func (e *UploadFailure) Unwrap() error { return e.Err }

// uploadError tells the uploads that certainly failed from those that may have arrived. The SDK
// has a *PartialUploadError once the audio is on its way, and then cleans up.
func uploadError(err error) error {
	if failure, ok := errors.AsType[*UploadFailure](err); ok {
		return &UploadFailure{Err: friendly(failure.Err)}
	}
	if partial, ok := errors.AsType[*cloudlibrary.PartialUploadError](err); ok {
		failure := &UploadFailure{Err: friendly(partial.Err)}
		if !partial.CleanedUp {
			failure.CloudID = partial.CloudID
		}
		return failure
	}
	// Apple can also say no to the announcement, or while it looks at it.
	refused, ok := errors.AsType[*cloudlibrary.ProtocolError](err)
	if ok && errors.Is(err, cloudlibrary.ErrUploadRejected) && (refused.Op == "updateLibrary" || refused.Op == "checkCloudUpdateStatus") {
		return &UploadFailure{Err: friendly(err)}
	}
	return friendly(err)
}

// watchedCloud is the SDK's client. Its Upload returns an *UploadFailure if Apple never heard of
// the song.
type watchedCloud struct{ *cloudlibrary.Client }

func openWatchedCloud(client *amcore.Client, options ...cloudlibrary.Option) (watchedCloud, error) {
	if hc := client.HTTPClient(); hc != nil { // as amcore.Client.CloudLibrary does
		uploads := *hc
		uploads.Timeout = 0
		options = append([]cloudlibrary.Option{cloudlibrary.WithHTTPClient(&uploads)}, options...)
	}
	return newWatchedCloud(client.StoreClient(), client.Session(), options...)
}

func newWatchedCloud(store cloudlibrary.StoreRequester, session *account.StoreSession, options ...cloudlibrary.Option) (watchedCloud, error) {
	cloud, err := cloudlibrary.NewClient(watchedStore{store}, session, options...)
	return watchedCloud{cloud}, err
}

func (c watchedCloud) Upload(ctx context.Context, req cloudlibrary.UploadRequest) (*cloudlibrary.UploadResult, error) {
	var progress uploadProgress
	result, err := c.Client.Upload(context.WithValue(ctx, progressKey{}, &progress), req)
	if partial, ok := errors.AsType[*cloudlibrary.PartialUploadError](err); ok && progress.kept {
		return nil, &UploadFailure{Err: partial.Err} // The track isn't left over from the upload.
	}
	if err != nil && !progress.announced {
		return nil, &UploadFailure{Err: err}
	}
	return result, err
}

type progressKey struct{}

type uploadProgress struct {
	allowed   bool // Apple said where to announce the song.
	announced bool
	kept      bool // The SDK wanted to delete a track that was there before.
}

type listedKey struct{}

var errKept = errors.New("the track was there before the upload, so it wasn't deleted")

// keepListed is for an upload. Apple can take the song for a track that it has already, and answers with
// the number of that. If the upload then fails, the SDK would delete the track to clean up.
func (l *Library) keepListed(ctx context.Context) context.Context {
	listed := make(map[uint32]bool, len(l.tracks))
	for _, track := range l.tracks {
		listed[track.CloudID] = true
	}
	return context.WithValue(ctx, listedKey{}, listed)
}

// deletesListed reports whether a request deletes a track that was there before the upload. One that
// can't be read counts as that, because a leftover is better than a lost song.
func deletesListed(ctx context.Context, body []byte) bool {
	listed, ok := ctx.Value(listedKey{}).(map[uint32]bool)
	if !ok || !bytes.HasPrefix(body, []byte("mebr")) {
		return false
	}
	_, ids, _ := bytes.Cut(body, []byte("miid\x00\x00\x00\x04"))
	return len(ids) < 4 || listed[binary.BigEndian.Uint32(ids)]
}

type watchedStore struct{ cloudlibrary.StoreRequester }

func (s watchedStore) Request(ctx context.Context, session *account.StoreSession, method, url string, headers map[string]string, body []byte) (int, http.Header, []byte, error) {
	if progress, ok := ctx.Value(progressKey{}).(*uploadProgress); ok && deletesListed(ctx, body) {
		progress.kept = true
		return 0, nil, nil, errKept
	}
	return s.StoreRequester.Request(ctx, session, method, url, headers, body)
}

func (s watchedStore) RequestWithOptions(ctx context.Context, session *account.StoreSession, method, url string, headers map[string]string, body []byte,
	options account.RequestOptions) (int, http.Header, []byte, error) {
	// Only the requests that belong to an upload have this header here. The first one asks for a
	// permission, and the second one announces the song.
	progress, _ := ctx.Value(progressKey{}).(*uploadProgress)
	isUpload := progress != nil && headers["X-Apple-Cuid"] != ""
	announces := isUpload && progress.allowed
	if announces {
		progress.announced = true
	}
	status, header, answer, err := s.StoreRequester.RequestWithOptions(ctx, session, method, url, headers, body, options)
	if isUpload {
		progress.allowed = true
	}
	return status, header, answer, err
}
