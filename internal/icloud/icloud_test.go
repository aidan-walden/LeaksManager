package icloud

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	amcore "github.com/SyngUp/amcore-hiro-go"
	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"

	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
)

const testdata = "../metadata/testdata/"

type fakeCloud struct {
	tracks    []cloudlibrary.TrackItem
	uploads   []cloudlibrary.UploadRequest
	edits     []cloudlibrary.TrackEdit
	uploadErr error
	deleted   []uint32
	mode      cloudlibrary.DeleteMode
	lists     int
}

func (f *fakeCloud) ListTracks(context.Context) ([]cloudlibrary.TrackItem, uint32, error) {
	f.lists++
	return f.tracks, 1, nil
}

func (f *fakeCloud) Upload(_ context.Context, req cloudlibrary.UploadRequest) (*cloudlibrary.UploadResult, error) {
	f.uploads = append(f.uploads, req)
	if f.uploadErr != nil {
		return nil, f.uploadErr
	}
	return &cloudlibrary.UploadResult{CloudID: 9, UniversalID: "i.new"}, nil
}

func (f *fakeCloud) EditTracks(_ context.Context, edits []cloudlibrary.TrackEdit) (uint32, error) {
	f.edits = append(f.edits, edits...)
	return 2, nil
}

func (f *fakeCloud) DeleteTracks(_ context.Context, ids []uint32, mode cloudlibrary.DeleteMode) (uint32, error) {
	f.deleted, f.mode = append(f.deleted, ids...), mode
	f.tracks = slices.DeleteFunc(slices.Clone(f.tracks), func(t cloudlibrary.TrackItem) bool { return slices.Contains(ids, t.CloudID) })
	return 3, nil
}

func newSong(file string) Song {
	return Song{Path: testdata + file, Tags: metadata.Tags{
		Title: "Leak", Artist: "A, B", AlbumArtist: "A", Album: "Album", Genre: "Rap", Producers: "P",
		Year: 2020, TrackNumber: 2, TrackTotal: 9, Cover: &metadata.Image{Data: []byte("art")},
	}}
}

func push(t *testing.T, cloud *fakeCloud, song Song) (string, bool, error) {
	t.Helper()
	library, err := OpenLibrary(t.Context(), "a", cloud)
	if err != nil {
		t.Fatal(err)
	}
	track, added, err := library.Push(t.Context(), song)
	return track.ID, added, err
}

func TestPushUploadsNewSongs(t *testing.T) {
	for _, file := range []string{"clip.mp3", "clip.m4a", "clip.flac"} {
		var cloud fakeCloud
		id, added, err := push(t, &cloud, newSong(file))
		if err != nil || id != "i.new" || !added {
			t.Fatalf("%s: %q, %v, %v", file, id, added, err)
		}
		req := cloud.uploads[0]
		if audio, _ := os.ReadFile(testdata + file); !bytes.Equal(req.Audio, audio) {
			t.Errorf("%s: the audio was changed", file)
		}
		if string(req.Artwork) != "art" {
			t.Errorf("%s: artwork = %q", file, req.Artwork)
		}
		m := req.Metadata
		if m.DurationMS < 100 {
			t.Errorf("%s: duration = %d", file, m.DurationMS)
		}
		m.DurationMS = 0
		want := cloudlibrary.UploadMetadata{Title: "Leak", Artist: "A, B", AlbumArtist: "A", Album: "Album",
			Genre: "Rap", Composer: "P", Year: 2020, TrackNumber: 2, TrackCount: 9, Filename: file}
		if file == "clip.mp3" {
			if m.SampleRate < 8000 || m.BitRateKbps < 8 {
				t.Errorf("sample rate = %d, bitrate = %d", m.SampleRate, m.BitRateKbps)
			}
			want.AudioCodec, want.AudioCodecSub, want.SampleRate, want.BitRateKbps = codecMPEG, mpegLayer3, m.SampleRate, m.BitRateKbps
		}
		if m != want {
			t.Errorf("%s: metadata = %+v", file, m)
		}
	}
}

// A list from before the app added or deleted something is too old, however young it is.
func TestRefreshOlder(t *testing.T) {
	for name, test := range map[string]struct {
		change func(*Library) error
		want   int
	}{
		"nothing": {func(*Library) error { return nil }, 0},
		"an edit": {func(l *Library) error {
			_, err := l.CarryOver(t.Context(), models.ICloudNewVersion{OldID: "i.a", TrackID: "i.b", OldTags: models.ICloudTags{Title: "Before"}})
			return err
		}, 0},
		"a song": {func(l *Library) error { _, _, err := l.Push(t.Context(), newSong("clip.mp3")); return err }, 1},
		"a new version": {func(l *Library) error {
			_, err := l.UploadNewVersion(t.Context(), NewVersion{OldID: "i.a", Path: testdata + "clip.mp3"})
			return err
		}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			cloud := fakeCloud{tracks: []cloudlibrary.TrackItem{{CloudID: 1, UniversalID: "i.a", Title: "After"}, {CloudID: 2, UniversalID: "i.b", Title: "Before"}}}
			library, err := OpenLibrary(t.Context(), "a", &cloud)
			if err != nil {
				t.Fatal(err)
			}
			if err := test.change(library); err != nil {
				t.Fatal(err)
			}
			cloud.lists = 0
			if err := library.RefreshOlder(t.Context(), time.Minute); err != nil || cloud.lists != test.want {
				t.Errorf("%d lists instead of %d, %v", cloud.lists, test.want, err)
			}
			if err := library.RefreshOlder(t.Context(), 0); err != nil || cloud.lists != test.want+1 {
				t.Errorf("%d lists in the end, %v", cloud.lists, err)
			}
		})
	}
}

func TestPushRefusesOGG(t *testing.T) {
	var cloud fakeCloud
	if _, _, err := push(t, &cloud, newSong("clip.ogg")); err == nil || !strings.Contains(err.Error(), "OGG") {
		t.Errorf("err = %v", err)
	}
	if cloud.uploads != nil {
		t.Error("the file was uploaded")
	}
}

func TestPushEditsTheSongsOwnTrack(t *testing.T) {
	cloud := fakeCloud{tracks: []cloudlibrary.TrackItem{{CloudID: 1, UniversalID: "i.a"}, {CloudID: 2, UniversalID: "i.b"}}}
	song := newSong("clip.mp3")
	song.ID = "i.b"
	song.Tags.Album, song.Tags.Genre = "", ""
	id, added, err := push(t, &cloud, song)
	if err != nil || id != "i.b" || added || cloud.uploads != nil || len(cloud.edits) != 1 {
		t.Fatalf("%q, %v, %v, %+v", id, added, err, cloud)
	}
	e := cloud.edits[0]
	if e.CloudID != 2 || *e.Title != "Leak" || *e.Year != 2020 {
		t.Errorf("edit = %+v", e)
	}
	if e.Album == nil || *e.Album != "" {
		t.Error("the old album was kept")
	}
	if e.Genre != nil {
		t.Error("an unknown genre was sent")
	}
}

func TestPushSendsOnlyTheEdit(t *testing.T) {
	cloud := fakeCloud{tracks: []cloudlibrary.TrackItem{{CloudID: 2, UniversalID: "i.b", Title: "Old", Artist: "A & B", Year: 1999, TrackCount: 12}}}
	song := newSong("clip.mp3")
	song.ID, song.Known, song.Edit = "i.b", true, &models.ICloudEdit{}
	if _, _, err := push(t, &cloud, song); err != nil || len(cloud.edits) != 0 {
		t.Errorf("nothing changed: %v, %+v", err, cloud.edits)
	}
	song.Edit = &models.ICloudEdit{Title: new("New"), Genre: new(""), Year: new(0)}
	library, err := OpenLibrary(t.Context(), "a", &cloud)
	if err != nil {
		t.Fatal(err)
	}
	track, _, err := library.Push(t.Context(), song)
	want := cloudlibrary.TrackEdit{CloudID: 2, Title: new("New"), Genre: new(""), Year: new(uint16(0))} // cleared, not left out
	if err != nil || !reflect.DeepEqual(cloud.edits, []cloudlibrary.TrackEdit{want}) {
		t.Errorf("edits = %+v, %v", cloud.edits, err)
	}
	if got := (models.ICloudTags{Title: "New", Artist: "A & B"}); track.Tags != got {
		t.Errorf("the track is now %+v", track.Tags)
	}
	// Even if everything is sent, the number of songs in the local album says nothing.
	song.Edit = nil
	if _, _, err := push(t, &cloud, song); err != nil || cloud.edits[1].TrackCount != nil {
		t.Errorf("track count: %+v, %v", cloud.edits, err)
	}
}

func TestPushDoesNotBringBackADeletedSong(t *testing.T) {
	var cloud fakeCloud
	song := newSong("clip.mp3")
	song.ID, song.Known = "i.gone", true
	if _, _, err := push(t, &cloud, song); !errors.Is(err, ErrMissing) || cloud.uploads != nil {
		t.Errorf("err = %v, %d uploads", err, len(cloud.uploads))
	}
}

func TestPushMatchesByNameOnlyForSongsFromTheMusicApp(t *testing.T) {
	duration := uint32(durationMS(testdata + "clip.mp3"))
	same := cloudlibrary.TrackItem{CloudID: 1, UniversalID: "i.a", Title: "Leak", Artist: "A, B", DurationMS: duration}
	longer := same
	longer.DurationMS += 5000
	for _, tt := range []struct {
		name       string
		track      cloudlibrary.TrackItem
		inMusicApp bool
		wantAdded  bool
	}{
		{"from the Music app", same, true, false},
		{"other recording", longer, true, true},
		{"official release", same, false, true},
	} {
		cloud := fakeCloud{tracks: []cloudlibrary.TrackItem{tt.track}}
		song := newSong("clip.mp3")
		song.InMusicApp = tt.inMusicApp
		if _, added, err := push(t, &cloud, song); err != nil || added != tt.wantAdded {
			t.Errorf("%s: added = %v, err = %v", tt.name, added, err)
		}
	}
}

func TestPushUploadsAgainAfterTheTrackWasDeleted(t *testing.T) {
	var cloud fakeCloud
	song := newSong("clip.mp3")
	song.ID = "i.gone"
	if id, added, err := push(t, &cloud, song); err != nil || !added || id != "i.new" {
		t.Errorf("%q, %v, %v", id, added, err)
	}
}

func TestPushKeepsAnUploadThatCouldNotBeReadBack(t *testing.T) {
	cloud := fakeCloud{
		tracks:    []cloudlibrary.TrackItem{{CloudID: 9, UniversalID: "i.late"}},
		uploadErr: &cloudlibrary.PartialUploadError{CloudID: 9, AudioUploaded: true, Err: errors.New("x")},
	}
	if id, added, err := push(t, &cloud, newSong("clip.mp3")); err != nil || !added || id != "i.late" {
		t.Errorf("%q, %v, %v", id, added, err)
	}
	cloud.uploadErr = &cloudlibrary.PartialUploadError{CloudID: 9, Err: errors.New("x")}
	if _, _, err := push(t, &cloud, newSong("clip.mp3")); err == nil {
		t.Error("no error for an upload that failed")
	}
}

func TestSignedOutAccount(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "account")
	account := NewAccount(dir)
	if name, err := account.Username(); name != "" || err != nil {
		t.Errorf("%q, %v", name, err)
	}
	if _, err := account.OpenLibrary(t.Context()); err == nil || err.Error() != "sign in to Apple Music in Settings first" {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("the folder was created without a sign-in")
	}
	if err := account.SubmitCode(t.Context(), "none", "123456"); err == nil || !strings.Contains(err.Error(), "start again") {
		t.Errorf("err = %v", err)
	}
	if err := errors.Join(account.SignOut(), account.Close()); err != nil {
		t.Error(err)
	}
}

func TestFriendlyErrors(t *testing.T) {
	wrapped := errors.Join(errors.New("daap"), amcore.ErrSessionExpired)
	if got := friendly(wrapped); got != ErrExpired {
		t.Errorf("got %v", got)
	}
	if got := friendly(amcore.ErrAuthenticationFailed).Error(); got != "Apple Music: authentication failed" {
		t.Errorf("got %q", got)
	}
}
