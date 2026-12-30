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

	"leaks-manager/internal/metadata"
)

// An upload announces the song, and from then on Apple may have it, whatever else goes wrong. The
// SDK's errors don't say whether it got that far, so this file watches its requests.

// courierRounds is how often an upload asks Apple what to do next. The SDK's 30 can be over before Apple
// is done with a song.
const courierRounds = 150

// How Apple lists the MP3s that its own Music app uploaded.
const (
	codecMPEG  = 0x6d706567 // "mpeg"
	mpegLayer3 = 3
)

// describeMP3 says what an MP3 is. The SDK's own name for the codec means nothing to Apple, which then
// asks for the song as AAC. The SDK sends the MP3 anyway, and Apple lists that as AAC: it plays on the
// web, but not on an iPhone. If Apple still asks for AAC, the upload fails with ErrFormat.
func describeMP3(req *cloudlibrary.UploadRequest, path string) {
	if bytes.HasPrefix(req.Audio, []byte("fLaC")) || len(req.Audio) >= 8 && string(req.Audio[4:8]) == "ftyp" {
		return
	}
	p, err := metadata.ReadProperties(path)
	if err == nil && p.Codec != "MP3" {
		return
	}
	m := &req.Metadata
	m.AudioCodec, m.AudioCodecSub, m.SampleRate, m.BitRateKbps = codecMPEG, mpegLayer3, p.SampleRate, p.Kbps
	req.Transcode = func(context.Context, cloudlibrary.TranscodeRequest) ([]byte, error) { return nil, ErrFormat }
}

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
		if errors.Is(err, ErrReused) {
			return failure
		}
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
	if err != nil && (!progress.announced || errors.Is(err, ErrReused)) {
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

type listedTracks struct {
	ids      map[uint32]bool
	readOnly bool
}

var errKept = errors.New("the track was there before the upload, so it wasn't deleted")

// keepListed is for an upload. Apple can take the song for a track that it has already, and answers with
// the number of that. If the upload then fails, the SDK would delete the track to clean up. With
// readOnly, such an upload fails with ErrReused before anything changes.
func (l *Library) keepListed(ctx context.Context, readOnly bool) context.Context {
	listed := listedTracks{make(map[uint32]bool, len(l.tracks)), readOnly}
	for _, track := range l.tracks {
		listed.ids[track.CloudID] = true
	}
	return context.WithValue(ctx, listedKey{}, listed)
}

// refuse returns an error for a request that must not change a track that was there before the upload.
// One that can't be read counts as that, because a leftover is better than a lost song.
func (t listedTracks) refuse(body []byte) error {
	deletes, edits := bytes.HasPrefix(body, []byte("mebr")), bytes.HasPrefix(body, []byte("mebs"))
	if !deletes && !(edits && t.readOnly) {
		return nil
	}
	_, id, _ := bytes.Cut(body, []byte("miid\x00\x00\x00\x04"))
	switch {
	case len(id) >= 4 && !t.ids[binary.BigEndian.Uint32(id)]:
		return nil
	case edits:
		return ErrReused
	}
	return errKept
}

type watchedStore struct{ cloudlibrary.StoreRequester }

func (s watchedStore) Request(ctx context.Context, session *account.StoreSession, method, url string, headers map[string]string, body []byte) (int, http.Header, []byte, error) {
	progress, isUpload := ctx.Value(progressKey{}).(*uploadProgress)
	if listed, ok := ctx.Value(listedKey{}).(listedTracks); ok && isUpload {
		if err := listed.refuse(body); err != nil {
			progress.kept = true
			return 0, nil, nil, err
		}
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
