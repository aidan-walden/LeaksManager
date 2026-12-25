package icloud

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/SyngUp/amcore-hiro-go/ampapi"
	"github.com/SyngUp/amcore-hiro-go/ampapi/library"
	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"

	"leaks-manager/internal/models"
)

const assetURL = "https://upp-blobstore.apple.com/song?token=SECRET"

type fakeRemote struct {
	delta    cloudlibrary.TrackDelta
	err      error
	songs    []library.Item
	requests int
	asset    ampapi.UploadAssetInfo
	answers  []*http.Response // to requests for files, in order
}

type notFound struct{ error }

func (notFound) NotFound() bool { return true }

func (f *fakeRemote) DAAPSession(context.Context) (cloudlibrary.DAAPSessionInfo, error) {
	return cloudlibrary.DAAPSessionInfo{Revision: f.delta.Revision}, f.err
}

func (f *fakeRemote) ListTracksDelta(context.Context, uint32) (cloudlibrary.TrackDelta, error) {
	return f.delta, f.err
}

func (f *fakeRemote) Songs(_ context.Context, offset, limit int) (library.Page, error) {
	f.requests++
	end := min(offset+limit, len(f.songs))
	return library.Page{Items: f.songs[offset:end], HasMore: end < len(f.songs)}, nil
}

func (f *fakeRemote) Song(_ context.Context, id string) (library.Song, error) {
	f.requests++
	for _, s := range f.songs {
		if s.ID == id {
			return library.Song{ID: id, CatalogID: s.CatalogID, Uploaded: s.Uploaded}, nil
		}
	}
	return library.Song{}, notFound{errors.New("404")}
}

func (f *fakeRemote) UploadAsset(context.Context, string) (ampapi.UploadAssetInfo, error) {
	f.requests++
	return f.asset, f.err
}

func (f *fakeRemote) RoundTrip(req *http.Request) (*http.Response, error) {
	if len(f.answers) == 0 {
		return nil, &net.OpError{Op: "dial", Err: errors.New("no route")}
	}
	res := f.answers[0]
	f.answers = f.answers[1:]
	res.Request = req
	return res, nil
}

func (f *fakeRemote) remote() *Remote {
	client := newBlobClient()
	client.Transport = f
	return &Remote{account: "a", tracks: f, songs: f, http: client}
}

func answer(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestChanges(t *testing.T) {
	fake := &fakeRemote{delta: cloudlibrary.TrackDelta{Revision: 9, IsDelta: true, DeletedIDs: []uint32{4},
		Tracks: []cloudlibrary.TrackItem{
			{UniversalID: "i.1", CloudID: 1, Title: "T", Artist: "A", Album: "B", AlbumArtist: "C", Genre: "G",
				Composer: "P", Year: 2020, TrackNumber: 3, DurationMS: 5000},
			{CloudID: 2, Title: "not uploaded yet"},
		}}}
	got, err := fake.remote().Changes(t.Context(), 5)
	want := models.ICloudChanges{Revision: 9, Deleted: []uint32{4}, Tracks: []models.ICloudTrack{{ID: "i.1", CloudID: 1,
		DurationMS: 5000, Tags: models.ICloudTags{Title: "T", Artist: "A", Album: "B", AlbumArtist: "C", Genre: "G",
			Composer: "P", Year: 2020, TrackNumber: 3}}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("changes = %+v, %v", got, err)
	}
	fake.delta.IsDelta = false
	if got, _ := fake.remote().Changes(t.Context(), 5); !got.Full || got.Deleted != nil {
		t.Errorf("a full answer must not name deletions: %+v", got)
	}
}

func TestUploaded(t *testing.T) {
	fake := &fakeRemote{}
	for i := range 250 {
		item := library.Item{ID: fmt.Sprintf("i.%d", i)}
		switch i % 3 {
		case 0:
			item.Uploaded = true
		case 1:
			item.CatalogID = "123"
		}
		fake.songs = append(fake.songs, item)
	}
	few := map[string]bool{"i.0": true, "i.1": false}
	got, err := fake.remote().Uploaded(t.Context(), []string{"i.0", "i.1", "i.2", "i.missing"})
	if err != nil || !reflect.DeepEqual(got, few) || fake.requests != 4 {
		t.Errorf("a few songs = %v, %v, with %d requests", got, err, fake.requests)
	}

	fake.requests = 0
	var ids []string
	for i := range 150 {
		ids = append(ids, fmt.Sprintf("i.%d", i))
	}
	got, err = fake.remote().Uploaded(t.Context(), ids)
	if err != nil || len(got) != 100 || !got["i.147"] || got["i.148"] || fake.requests != 2 {
		t.Errorf("many songs = %d, %v, with %d requests", len(got), err, fake.requests)
	}
}

func TestDownload(t *testing.T) {
	asset := ampapi.UploadAssetInfo{URL: assetURL, ArtworkURL: "https://a.mzstatic.com/{w}x{h}.jpg"}
	for name, test := range map[string]struct {
		asset    ampapi.UploadAssetInfo
		answers  []*http.Response
		want     string
		requests int
		fails    bool
	}{
		"works":            {asset, []*http.Response{answer(200, "song")}, "song", 1, false},
		"expired link":     {asset, []*http.Response{answer(403, ""), answer(200, "song")}, "song", 2, false},
		"always refused":   {asset, []*http.Response{answer(403, ""), answer(403, "")}, "", 2, true},
		"missing file":     {asset, []*http.Response{answer(404, "")}, "", 1, true},
		"empty file":       {asset, []*http.Response{answer(200, "")}, "", 1, true},
		"offline":          {asset, nil, "", 1, true},
		"unencrypted link": {ampapi.UploadAssetInfo{URL: "http://upp-blobstore.apple.com/?SECRET"}, nil, "", 1, true},
		"another server":   {ampapi.UploadAssetInfo{URL: "https://blobstore.apple.com.evil.test/?SECRET"}, nil, "", 1, true},
		"redirect away": {asset, []*http.Response{{StatusCode: 302, Body: http.NoBody,
			Header: http.Header{"Location": {"https://127.0.0.1/?SECRET"}}}}, "", 1, true},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeRemote{asset: test.asset, answers: test.answers}
			var got bytes.Buffer
			_, err := fake.remote().Download(t.Context(), "i.1", &got)
			if got.String() != test.want || (err != nil) != test.fails || fake.requests != test.requests {
				t.Errorf("got %q, %v, with %d requests", got.String(), err, fake.requests)
			}
			if err != nil && (strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "://")) {
				t.Errorf("the error shows the link: %v", err)
			}
		})
	}
}

func TestRemoteErrors(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for name, test := range map[string]struct {
		ctx       context.Context
		err, want error
	}{
		"no upload": {t.Context(), errors.New("ampapi: no unencrypted upload asset for song"), ErrNoUpload},
		"expired":   {t.Context(), &cloudlibrary.ProtocolError{HTTPStatus: 401}, ErrExpired},
		"offline":   {t.Context(), &url.Error{Op: "Get", URL: assetURL, Err: &net.DNSError{}}, ErrOffline},
		"canceled":  {canceled, errors.New("anything"), context.Canceled},
	} {
		if got := remoteError(test.ctx, test.err); !errors.Is(got, test.want) {
			t.Errorf("%s: %v", name, got)
		}
	}
}
