package icloud

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/SyngUp/amcore-hiro-go/account"
	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"
)

// uploadStore answers the requests of an upload up to a step, at which it fails.
type uploadStore struct {
	fail  string // the end of a URL
	err   error  // instead of an answer
	reply string // the answer
	asked []string
}

func (s *uploadStore) Profile() *account.DeviceProfile {
	return &account.DeviceProfile{StoreGUID: "guid"}
}
func (s *uploadStore) ServerNow() time.Time { return time.Unix(1, 0) }
func (s *uploadStore) LoadBag(context.Context) (map[string]any, error) {
	return map[string]any{}, s.at("bag")
}
func (s *uploadStore) EnsureSAP(context.Context) (*account.SAPSession, error) {
	return nil, s.at("sap")
}

func (s *uploadStore) at(step string) error {
	if strings.HasSuffix(step, s.fail) {
		return s.err
	}
	return nil
}

func dmap(tags ...any) (out []byte) {
	for i := 0; i < len(tags); i += 2 {
		value, ok := tags[i+1].([]byte)
		if !ok {
			value = binary.BigEndian.AppendUint32(nil, uint32(tags[i+1].(int)))
		}
		out = append(out, tags[i].(string)...)
		out = append(binary.BigEndian.AppendUint32(out, uint32(len(value))), value...)
	}
	return out
}

func (s *uploadStore) Request(_ context.Context, _ *account.StoreSession, _, url string, _ map[string]string, _ []byte) (int, http.Header, []byte, error) {
	if err := s.at(url); err != nil {
		return 0, nil, nil, err
	}
	if strings.HasSuffix(url, "/login") {
		return 200, http.Header{}, dmap("mlog", dmap("mstt", 200, "mlid", 1)), nil
	}
	return 200, http.Header{}, dmap("mupd", dmap("mstt", 200, "musr", 1)), nil
}

func (s *uploadStore) RequestWithOptions(_ context.Context, _ *account.StoreSession, _, url string, _ map[string]string, _ []byte, _ account.RequestOptions) (int, http.Header, []byte, error) {
	s.asked = append(s.asked, url)
	reply := `<key>status</key><integer>0</integer>`
	switch {
	case strings.HasSuffix(url, s.fail) && s.err != nil:
		return 0, nil, nil, s.err
	case strings.HasSuffix(url, s.fail):
		reply = s.reply
	case strings.HasSuffix(url, "requestCloudLibraryUpdate"):
		reply += `<key>update-id</key><string>1</string><key>url</key><string>https://p1.itunes.apple.com/updateLibrary</string>`
	case !strings.Contains(url, "UCGovernor") && !strings.HasSuffix(url, "updateLibrary"):
		reply = `<key>cloud-info</key><dict><key>cuid</key><string>c</string><key>troveid</key><string>t</string></dict>`
	}
	return 200, http.Header{}, []byte(`<?xml version="1.0"?><plist version="1.0"><dict>` + reply + `</dict></plist>`), nil
}

// Only an upload that Apple has certainly not heard of, or that it refused, may be repeated at
// once. This uses the SDK's own client, because its errors don't say how far it got.
func TestWhetherAnUploadCertainlyFailed(t *testing.T) {
	const refused = `<key>status</key><integer>4002</integer>`
	noHost := &net.DNSError{Err: "no such host", Name: "p1.itunes.apple.com", IsNotFound: true}
	for _, test := range []struct {
		name string
		uploadStore
		certain bool
	}{
		{"no session", uploadStore{fail: "sap", err: context.DeadlineExceeded}, true},
		{"no address", uploadStore{fail: "bag", err: context.DeadlineExceeded}, true},
		{"no revision", uploadStore{fail: "/update", err: errors.New("reset")}, true},
		{"no permission", uploadStore{fail: "requestCloudLibraryUpdate", err: context.DeadlineExceeded}, true},
		{"permission refused", uploadStore{fail: "requestCloudLibraryUpdate", reply: refused}, true},
		{"announcement lost", uploadStore{fail: "updateLibrary", err: context.DeadlineExceeded}, false},
		{"announcement can't be sent", uploadStore{fail: "updateLibrary", err: noHost}, false},
		{"announcement refused", uploadStore{fail: "updateLibrary", reply: refused}, true},
		{"strange answer", uploadStore{fail: "updateLibrary", reply: ""}, false},
		{"no result", uploadStore{fail: "checkCloudUpdateStatus", err: noHost}, false},
		{"result refused", uploadStore{fail: "checkCloudUpdateStatus", reply: refused}, true},
		{"never a result", uploadStore{fail: "nothing"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			cloud, err := newWatchedCloud(&test.uploadStore, &account.StoreSession{Storefront: "143441-1,31", Cookies: &account.CookieJar{}},
				cloudlibrary.WithSleepFunc(func(context.Context, time.Duration) error { return nil }))
			if err != nil {
				t.Fatal(err)
			}
			_, err = cloud.Upload(t.Context(), cloudlibrary.UploadRequest{Audio: []byte("audio"), Metadata: cloudlibrary.UploadMetadata{Title: "Song"}})
			if err == nil {
				t.Fatal("no error")
			}
			t.Log(err, len(test.asked))
			if _, certain := errors.AsType[*UploadFailure](uploadError(err)); certain != test.certain {
				t.Errorf("certain = %v: %v", certain, err)
			}
		})
	}
}

// reusingStore answers an announcement with the number 7, and then fails.
type reusingStore struct {
	uploadStore
	courier         string // the answer to what to do next, or "" for an error
	deleted, edited int
}

func (s *reusingStore) Request(ctx context.Context, session *account.StoreSession, method, url string, headers map[string]string, body []byte) (int, http.Header, []byte, error) {
	if strings.HasSuffix(url, "/edit") {
		if strings.HasPrefix(string(body), "mebr") {
			s.deleted++
		} else {
			s.edited++
		}
		return 200, http.Header{}, dmap("mebp", dmap("mstt", 200, "musr", 2, "mlcl", dmap("mlit", dmap("miid", 7, "mstt", 200)))), nil
	}
	return s.uploadStore.Request(ctx, session, method, url, headers, body)
}

func (s *reusingStore) RequestWithOptions(ctx context.Context, session *account.StoreSession, method, url string, headers map[string]string, body []byte, o account.RequestOptions) (int, http.Header, []byte, error) {
	reply := ""
	switch {
	case strings.HasSuffix(url, "checkCloudUpdateStatus"):
		reply = `<key>session-id</key><string>1</string><key>download-requests-url</key><string>https://p1.itunes.apple.com/courier</string><key>additional-fields-url</key><string>https://p1.itunes.apple.com/fields</string>`
	case strings.HasSuffix(url, "/fields"):
		reply = `<key>tracks</key><array><dict><key>cloud-id</key><integer>7</integer></dict></array>`
	case strings.HasSuffix(url, "/courier") && s.courier != "":
		reply = s.courier
	case strings.HasSuffix(url, "/courier"):
		return 0, nil, nil, errors.New("reset")
	default:
		return s.uploadStore.RequestWithOptions(ctx, session, method, url, headers, body, o)
	}
	return 200, http.Header{}, []byte(`<?xml version="1.0"?><plist version="1.0"><dict><key>status</key><integer>0</integer>` + reply + `</dict></plist>`), nil
}

// The SDK cleans up after a failed upload. But if Apple took the song for a track that was there
// before, that would delete the user's song.
func TestAFailedUploadDeletesNoEarlierTrack(t *testing.T) {
	for name, test := range map[string]struct {
		listed          uint32
		readOnly        bool
		deleted, edited int
	}{"there before": {7, false, 0, 1}, "left over": {8, false, 1, 1}, "must not change": {7, true, 0, 0}, "a new one": {8, true, 1, 1}} {
		t.Run(name, func(t *testing.T) {
			store := &reusingStore{uploadStore: uploadStore{fail: "nothing"}}
			cloud, err := newWatchedCloud(store, &account.StoreSession{Storefront: "143441-1,31", Cookies: &account.CookieJar{}},
				cloudlibrary.WithSleepFunc(func(context.Context, time.Duration) error { return nil }))
			if err != nil {
				t.Fatal(err)
			}
			l := &Library{tracks: []cloudlibrary.TrackItem{{CloudID: test.listed}}}
			_, err = cloud.Upload(l.keepListed(t.Context(), test.readOnly), cloudlibrary.UploadRequest{Audio: []byte("audio"), Metadata: cloudlibrary.UploadMetadata{Title: "Song"}})
			failure, ok := errors.AsType[*UploadFailure](uploadError(err))
			if !ok || failure.CloudID != 0 || store.deleted != test.deleted || store.edited != test.edited || errors.Is(failure, ErrReused) != (test.edited == 0) {
				t.Errorf("%v (%+v), deleted %d, edited %d", err, failure, store.deleted, store.edited)
			}
		})
	}
}

// Apple lists an MP3 as AAC if it asked for that and got the MP3, and an iPhone doesn't play it then.
func TestAnMP3IsNeverSentAsAAC(t *testing.T) {
	store := &reusingStore{uploadStore: uploadStore{fail: "nothing"}, courier: `<key>payload</key><array><dict><key>cloud-id</key><integer>7</integer>
		<key>actions</key><array><dict><key>action</key><string>prepare-track</string><key>assets</key><dict><key>audio</key><dict>
		<key>upload-type</key><string>transcode</string><key>codec</key><string>aac</string><key>bit-rate</key><integer>256</integer>
		</dict></dict></dict></array></dict></array>`}
	cloud, err := newWatchedCloud(store, &account.StoreSession{Storefront: "143441-1,31", Cookies: &account.CookieJar{}},
		cloudlibrary.WithSleepFunc(func(context.Context, time.Duration) error { return nil }))
	if err != nil {
		t.Fatal(err)
	}
	req, err := newUpload(newSong("clip.mp3"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = cloud.Upload((&Library{}).keepListed(t.Context(), true), req)
	failure, ok := errors.AsType[*UploadFailure](uploadError(err))
	if !ok || !errors.Is(failure, ErrFormat) || failure.CloudID != 0 || store.deleted != 1 {
		t.Errorf("%v (%+v), deleted %d", err, failure, store.deleted)
	}
}
