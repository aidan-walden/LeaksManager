package icloud

import (
	"context"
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
	if partial, ok := errors.AsType[*cloudlibrary.PartialUploadError](err); ok {
		failure := &UploadFailure{Err: friendly(partial.Err)}
		if !partial.CleanedUp {
			failure.CloudID = partial.CloudID
		}
		return failure
	}
	if failure, ok := errors.AsType[*UploadFailure](err); ok {
		return &UploadFailure{Err: friendly(failure.Err)}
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
	if err != nil && !progress.announced {
		return nil, &UploadFailure{Err: err}
	}
	return result, err
}

type progressKey struct{}

type uploadProgress struct {
	allowed   bool // Apple said where to announce the song.
	announced bool
}

type watchedStore struct{ cloudlibrary.StoreRequester }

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
