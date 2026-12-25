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
	failing  map[any]error    // lookups of an ID, or of the page at an offset
	hidden   int              // songs that Apple counts but doesn't list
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
	if err := f.failing[offset]; err != nil {
		return library.Page{}, err
	}
	end := min(offset+limit, len(f.songs))
	return library.Page{Items: f.songs[offset:end], Total: len(f.songs) + f.hidden, HasMore: end < len(f.songs)}, nil
}

func (f *fakeRemote) Song(_ context.Context, id string) (library.Song, error) {
	f.requests++
	if err := f.failing[id]; err != nil {
		return library.Song{}, err
	}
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
			{CloudID: 2, Title: "without an ID"},
		}}}
	got, err := fake.remote().Changes(t.Context(), 5)
	want := models.ICloudChanges{Since: 5, Revision: 9, Deleted: []uint32{4}, Unready: []uint32{2}, Tracks: []models.ICloudTrack{{ID: "i.1", CloudID: 1,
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

func TestLookup(t *testing.T) {
	var songs []library.Item
	for i := range 250 {
		item := library.Item{ID: fmt.Sprintf("i.%d", i)}
		switch i % 3 {
		case 0:
			item.Uploaded = true
		case 1:
			item.CatalogID = "123"
		}
		songs = append(songs, item)
	}
	ids := func(from, to int) (ids []string) {
		for i := from; i < to; i++ {
			ids = append(ids, fmt.Sprintf("i.%d", i))
		}
		return ids
	}
	offline := &net.DNSError{}
	expired := &cloudlibrary.ProtocolError{HTTPStatus: 401}
	broken := errors.New("broken")
	type counts map[models.ICloudKind]int
	for name, test := range map[string]struct {
		ids      []string
		failing  map[any]error
		hidden   int
		want     counts
		failed   int // answers with an error
		requests int
		err      error
	}{
		"a few": {ids: append(ids(0, 3), "i.missing"), requests: 4,
			want: counts{models.ICloudUploaded: 1, models.ICloudFromCatalog: 1, models.ICloudUnclear: 1, models.ICloudNotFound: 1}},
		"one of a few fails": {ids: ids(0, 3), failing: map[any]error{"i.0": broken}, failed: 1, requests: 3,
			want: counts{models.ICloudFromCatalog: 1, models.ICloudUnclear: 1}},
		"offline":       {ids: ids(0, 9), failing: map[any]error{"i.1": offline, "i.2": offline, "i.3": offline}, failed: 2, requests: 4, want: counts{models.ICloudUploaded: 1}, err: ErrOffline},
		"expired":       {ids: ids(0, 9), failing: map[any]error{"i.1": expired}, requests: 2, want: counts{models.ICloudUploaded: 1}, err: ErrExpired},
		"many":          {ids: ids(0, 150), requests: 2, want: counts{models.ICloudUploaded: 50, models.ICloudFromCatalog: 50, models.ICloudUnclear: 50}},
		"many missing":  {ids: append(ids(0, 30), ids(250, 280)...), requests: 3, want: counts{models.ICloudUploaded: 10, models.ICloudFromCatalog: 10, models.ICloudUnclear: 10, models.ICloudNotFound: 30}},
		"a few missing": {ids: append(ids(0, 30), "i.missing"), requests: 4, want: counts{models.ICloudUploaded: 10, models.ICloudFromCatalog: 10, models.ICloudUnclear: 10, models.ICloudNotFound: 1}},
		// A page that fails says nothing about its songs, and doesn't keep the next page's back.
		"one page fails": {ids: ids(0, 250), failing: map[any]error{100: broken}, requests: 3, failed: 100,
			want: counts{models.ICloudUploaded: 51, models.ICloudFromCatalog: 49, models.ICloudUnclear: 50}},
		"incomplete list": {ids: append(ids(0, 30), ids(250, 280)...), hidden: 1, requests: 3, failed: 30,
			want: counts{models.ICloudUploaded: 10, models.ICloudFromCatalog: 10, models.ICloudUnclear: 10}},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeRemote{songs: songs, failing: test.failing, hidden: test.hidden}
			got, failed := counts{}, 0
			err := fake.remote().Lookup(t.Context(), test.ids, func(found map[string]models.ICloudLookup) error {
				for _, answer := range found {
					if answer.Err != nil {
						failed++
					} else {
						got[answer.Kind]++
					}
				}
				return nil
			})
			if !errors.Is(err, test.err) || !reflect.DeepEqual(got, test.want) || failed != test.failed || fake.requests != test.requests {
				t.Errorf("got %v, %d failed, %v, with %d requests; want %+v", got, failed, err, fake.requests, test)
			}
		})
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
