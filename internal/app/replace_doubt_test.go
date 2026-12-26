package app

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"

	"leaks-manager/internal/applemusic"
	"leaks-manager/internal/icloud"
	"leaks-manager/internal/icloudsync"
	"leaks-manager/internal/models"
)

// These tests are about replacements that something gets in the way of.

// through sends a push's requests to cloud, and its lookups to reader.
func (a *syncedApp) through(cloud icloud.Cloud, reader icloud.Reader) {
	a.syncer.OpenCloud = func(ctx context.Context) (applemusic.CloudLibrary, error) {
		opened, err := icloud.OpenLibrary(ctx, a.apple.Load().account, cloud)
		if err != nil {
			return nil, err
		}
		opened.ReadWith(reader)
		return opened, nil
	}
}

func (a *syncedApp) exec(query string, args ...any) {
	a.t.Helper()
	conn, _, err := openLibrary()
	if err != nil {
		a.t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(query, args...); err != nil {
		a.t.Fatal(err)
	}
}

// failingApple fails deletions, or changes the list.
type failingApple struct {
	*fakeApple
	deleteErr error
	list      func(tracks []cloudlibrary.TrackItem) []cloudlibrary.TrackItem
}

func (f *failingApple) DeleteTracks(ctx context.Context, ids []uint32, m cloudlibrary.DeleteMode) (uint32, error) {
	if f.deleteErr != nil {
		return 0, f.deleteErr
	}
	return f.fakeApple.DeleteTracks(ctx, ids, m)
}

func (f *failingApple) ListTracks(ctx context.Context) ([]cloudlibrary.TrackItem, uint32, error) {
	tracks, revision, err := f.fakeApple.ListTracks(ctx)
	if f.list != nil {
		tracks = f.list(tracks)
	}
	return tracks, revision, err
}

// lag leaves out the uploads, as Apple's list can for a while.
func (f *failingApple) lag(tracks []cloudlibrary.TrackItem) []cloudlibrary.TrackItem {
	return slices.DeleteFunc(tracks, func(t cloudlibrary.TrackItem) bool { return f.audio[t.CloudID] != nil })
}

func testFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func messages(result models.SyncResult) string {
	var all []string
	for _, r := range result.Results {
		all = append(all, r.ErrorMessage)
	}
	return strings.Join(all, "\n")
}

func contains(t *testing.T, what, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("%s:\n got %q\nwant %q in it", what, got, want)
	}
}

// Then the song gets a track of its own, and the other one keeps the old track.
func TestATrackOfAnotherSongIsNotDeleted(t *testing.T) {
	const share = `UPDATE songs SET icloud_id = ? WHERE id != ?`
	setup := func(t *testing.T) upgradedApp {
		a := newUpgradedApp(t)
		a.addSong("Same song")
		return a
	}
	t.Run("before the upload", func(t *testing.T) {
		a := setup(t)
		a.exec(share, a.old.UniversalID, a.id)
		a.rename("Song", "Renamed")
		check(t, "message", strings.TrimSpace(messages(a.push())), "")
		check(t, "uploads", len(a.fake.uploads), 1)
		check(t, "deleted", len(a.fake.removals), 0)
		check(t, "the song's track", *a.current().ICloudID, "i.a2")
		check(t, "the edit", a.fake.track("i.a2").Title, "Renamed")
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "songs", len(a.songs()), 2)
		check(t, "tracks", len(a.fake.tracks), 2)
		check(t, "to push", len(a.unsynced()), 0)
	})
	t.Run("since the upload", func(t *testing.T) {
		a := setup(t)
		a.exec(`UPDATE songs SET synced = 1 WHERE id != ?`, a.id)
		a.fake.onWrite = func() { a.exec(share, a.old.UniversalID, a.id) }
		check(t, "message", strings.TrimSpace(messages(a.push())), "")
		a.pull()
		a.push()
		a.pull()
		check(t, "uploads", len(a.fake.uploads), 1)
		check(t, "deleted", len(a.fake.removals), 0)
		check(t, "songs", len(a.songs()), 2)
		check(t, "the other song's track", *a.song("Same song").ICloudID, a.old.UniversalID)
	})
}

// Nobody knows the iCloud IDs of songs that only the Music app uploaded.
func TestTwoSongsWithOneName(t *testing.T) {
	for name, tracks := range map[string]int{"two tracks": 2, "one track": 1} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeApple("a")
			a := newSyncedApp(t, fake)
			if err := a.lib.EnableICloudSync(t.Context(), "a", false); err != nil {
				t.Fatal(err)
			}
			for range tracks {
				fake.add(cloudlibrary.TrackItem{Title: "Mine", DurationMS: 216})
			}
			a.addSong("Mine")
			a.addSong("Mine")
			a.exec(`UPDATE songs SET apple_music_id = 'X' || id`)
			if _, err := a.SyncSongsToAppleMusic(t.Context()); err != nil {
				t.Fatal(err)
			}
			songs := a.songs()
			check(t, "one track for both", deref(songs[0].ICloudID) == deref(songs[1].ICloudID), tracks == 1)
			if err := a.lib.ReplaceAudio(t.Context(), songs[0].ID, songs[0].Filepath, betterSong, nil); err != nil {
				t.Fatal(err)
			}
			result, err := a.SyncSongsToAppleMusic(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			check(t, "uploads", len(fake.uploads), 1)
			check(t, "deleted", len(fake.removals), tracks-1)
			check(t, "failures", result.FailureCount, 0)
			check(t, "to push", len(a.unsynced()), 0)
			check(t, "tracks", len(fake.tracks), 2)
			songs = a.songs()
			check(t, "one track for both in the end", *songs[0].ICloudID == *songs[1].ICloudID, false)
		})
	}
}

func TestTheUserDeletesTheNewTrack(t *testing.T) {
	for name, pullFirst := range map[string]bool{"push first": false, "sync to the app first": true} {
		t.Run(name, func(t *testing.T) {
			a := newUpgradedApp(t)
			f := &failingApple{fakeApple: a.fake, deleteErr: errors.New("offline")}
			a.through(f, a.fake)
			contains(t, "first push", failure(t, a.push()), "offline")
			check(t, "tracks", len(a.fake.tracks), 2)
			a.fake.remove(*a.current().ICloudID)
			f.deleteErr = nil
			if pullFirst {
				a.pull()
				check(t, "songs", len(a.songs()), 1)
				check(t, "marked as deleted", a.current().DeletedInAppleMusic, false)
			}
			if !pullFirst {
				contains(t, "message", failure(t, a.push()), "has the old one there")
				a.pull()
			}
			check(t, "songs", len(a.songs()), 1)
			check(t, "the song's track", *a.current().ICloudID, a.old.UniversalID)
			check(t, "deleted", len(a.fake.removals), 0)
			a.push()
			a.replaced("next push", a.old)
			check(t, "uploads", len(a.fake.uploads), 2)
			a.pull()
			check(t, "songs in the end", len(a.songs()), 1)
		})
	}
}

func TestALaggingListCausesNoSecondUpload(t *testing.T) {
	for _, test := range []struct {
		name   string
		err    error
		rename bool
	}{
		{"the answer is lost", errors.New("reset"), false},
		{"the answer is lost, and the user renames the new track", errors.New("reset"), true},
		{"the SDK can't read the track back", &cloudlibrary.PartialUploadError{CloudID: 2, AudioUploaded: true, Err: errors.New("missing")}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			a := newUpgradedApp(t)
			f := &failingApple{fakeApple: a.fake}
			f.list = f.lag
			a.through(f, a.fake)
			a.fake.uploadErr = func(uint32) error { return test.err }
			for range 3 {
				failure(t, a.push())
				check(t, "songs meanwhile", len(a.songs()), 1)
			}
			want := a.old
			if test.rename {
				want.Title = "Song (new)"
				a.fake.edit("i.a2", func(t *cloudlibrary.TrackItem) { t.Title = want.Title })
				a.pull()
			}
			f.list = nil
			check(t, "failures", a.push().FailureCount, 0)
			a.pull()
			check(t, "uploads", len(a.fake.uploads), 1)
			check(t, "tracks", len(a.fake.tracks), 1)
			check(t, "deleted", strings.Join(a.fake.removals, " "), a.old.UniversalID)
			check(t, "title there", a.fake.tracks[0].Title, want.Title)
			check(t, "title here", a.current().Name, want.Title)
			check(t, "songs", len(a.songs()), 1)
		})
	}
	t.Run("the upload turns up after the second one", func(t *testing.T) {
		a := newUpgradedApp(t)
		f := &failingApple{fakeApple: a.fake}
		f.list = f.lag
		a.through(f, a.fake)
		a.fake.uploadErr = func(uint32) error { return errors.New("reset") }
		failure(t, a.push())
		contains(t, "soon after", failure(t, a.push()), "uploads the song again")
		a.later(2 * time.Hour)
		a.fake.uploadErr = nil
		f.list = func(tracks []cloudlibrary.TrackItem) []cloudlibrary.TrackItem {
			return slices.DeleteFunc(tracks, func(t cloudlibrary.TrackItem) bool { return t.CloudID == 2 })
		}
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "uploads", len(a.fake.uploads), 2)
		f.list = nil
		a.pull()
		a.push()
		a.pull()
		check(t, "songs", len(a.songs()), 1)
		check(t, "the song's track", *a.current().ICloudID, "i.a3")
		check(t, "deleted", strings.Join(a.fake.removals, " "), a.old.UniversalID)
	})
	t.Run("the upload turns up before the second one", func(t *testing.T) {
		a := newUpgradedApp(t)
		f := &failingApple{fakeApple: a.fake}
		f.list = f.lag
		a.through(f, a.fake)
		a.fake.uploadErr = func(uint32) error { return errors.New("reset") }
		failure(t, a.push())
		a.later(2 * time.Hour)
		a.fake.set(func() { a.fake.artworkErr = errors.New("offline") }) // so it isn't repeated right away
		contains(t, "later", failure(t, a.push()), "artwork")
		a.fake.set(func() { a.fake.artworkErr = nil })
		f.list = nil
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "uploads", len(a.fake.uploads), 1)
		a.replaced("in the end", a.old)
	})
	t.Run("a new song", func(t *testing.T) {
		fake := newFakeApple("a")
		a := newSyncedApp(t, fake)
		if err := a.lib.EnableICloudSync(t.Context(), "a", false); err != nil { // That would find it earlier.
			t.Fatal(err)
		}
		a.addSong("Mine")
		f := &failingApple{fakeApple: fake}
		f.list = f.lag
		a.through(f, fake)
		fake.uploadErr = func(uint32) error { return errors.New("reset") }
		for range 3 {
			result, err := a.SyncSongsToAppleMusic(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			failure(t, result)
		}
		check(t, "uploads", len(fake.uploads), 1)
		f.list = nil
		if result, err := a.SyncSongsToAppleMusic(t.Context()); err != nil || result.FailureCount > 0 {
			t.Fatalf("%+v, %v", result, err)
		}
		check(t, "uploads in the end", len(fake.uploads), 1)
		check(t, "the song's track", *a.song("Mine").ICloudID, "i.a1")
	})
}

// Whatever holds up a replacement, the song's details still get to Apple, and an undo ends it.
func TestAReplacementThatCannotFinishHoldsUpNothing(t *testing.T) {
	renamed := func(a upgradedApp) {
		a.t.Helper()
		a.rename("Song", "Renamed")
		a.push()
		check(a.t, "title there", a.fake.track(*a.current().ICloudID).Title, "Renamed")
	}
	t.Run("a format that Apple doesn't take", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.push()
		a.upgrade("../audio/testdata/vorbis.ogg")
		check(t, "to push", len(a.unsynced()), 0)
		a.rename("Song", "Renamed")
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "title there", a.fake.track(*a.current().ICloudID).Title, "Renamed")
		check(t, "to push", len(a.unsynced()), 0)
		check(t, "uploads", len(a.fake.uploads), 1)
		a.upgrade(otherSong)
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "uploads after a better file", len(a.fake.uploads), 2)
	})
	t.Run("a track that isn't an upload", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.through(a.fake, catalogReader{a.fake})
		contains(t, "message", failure(t, a.push()), "isn't one that you uploaded")
		renamed(a)
		check(t, "to push", len(a.unsynced()), 0)
		check(t, "failures", a.push().FailureCount, 0) // It isn't asked about again.
		check(t, "uploads", len(a.fake.uploads), 0)
	})
	t.Run("other audio in the new track", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.fake.uploadErr = func(id uint32) error {
			a.fake.audio[id] = []byte("not the audio at all, but something else")
			return nil
		}
		contains(t, "message", failure(t, a.push()), "doesn't sound like")
		renamed(a)
		a.later(2 * time.Hour)
		contains(t, "later", messages(a.push()), "has the old one there")
		check(t, "to push", len(a.unsynced()), 0)
		a.pull()
		check(t, "songs", len(a.songs()), 1)
		check(t, "uploads", len(a.fake.uploads), 1)
		check(t, "deleted", len(a.fake.removals), 0)
	})
	t.Run("other audio in the new track, and undo", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.fake.uploadErr = func(id uint32) error {
			a.fake.audio[id] = []byte("not the audio at all, but something else")
			return nil
		}
		failure(t, a.push())
		a.undo()
		check(t, "to push", len(a.unsynced()), 0)
		renamed(a)
		a.pull()
		check(t, "to push", len(a.unsynced()), 0)
		check(t, "songs", len(a.songs()), 1)
		check(t, "tracks", len(a.fake.tracks), 2)
		check(t, "deleted", len(a.fake.removals), 0)
	})
	t.Run("a similar track that isn't the new version", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.crashAt(&crash{at: 4}) // The upload doesn't arrive.
		a.SyncSongsToAppleMusic(t.Context())
		a.finished()
		a.fake.add(cloudlibrary.TrackItem{Title: "Song", Artist: "Other", DurationMS: 10_000})
		a.crashAt(&crash{})
		renamed(a)
		a.pull()
		check(t, "songs", len(a.songs()), 2)
		a.later(2 * time.Hour)
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "uploads", len(a.fake.uploads), 1)
		check(t, "deleted", strings.Join(a.fake.removals, " "), a.old.UniversalID)
		check(t, "the song's track", *a.current().ICloudID, "i.a3")
	})
}

// The user uploaded the same file, with other details.
func TestAnUploadOfTheUserIsNotTheNewVersion(t *testing.T) {
	a := newUpgradedApp(t)
	a.crashAt(&crash{at: 4})
	a.SyncSongsToAppleMusic(t.Context())
	a.finished()
	own := a.fake.add(cloudlibrary.TrackItem{Title: "Song", Artist: "Uploader", Album: "Leaks", DurationMS: 10_031})
	a.fake.set(func() { a.fake.audio[2] = testFile(t, filepath.Join(a.staticPath, a.current().Filepath)) })
	a.crashAt(&crash{})
	failure(t, a.push())
	a.later(2 * time.Hour)
	check(t, "failures", a.push().FailureCount, 0)
	a.pull()
	check(t, "artist here", a.current().Artist, "Simon, Garfunkel")
	check(t, "the song's track", *a.current().ICloudID, "i.a3")
	check(t, "the user's track", a.fake.track(own).Artist, "Uploader")
	check(t, "deleted", strings.Join(a.fake.removals, " "), a.old.UniversalID)
	check(t, "songs", len(a.songs()), 2)
}

func TestTheNewTrackKeepsArtworkAndRating(t *testing.T) {
	setup := func(t *testing.T, artworkHere bool) upgradedApp {
		fake := newFakeApple("a")
		id := fake.add(cloudlibrary.TrackItem{Title: "Song", Artist: "A", Album: "Album", ArtworkToken: "first", Rating: 80})
		fake.artwork[1] = []byte("theirs")
		fake.audio[1] = testFile(t, "../metadata/testdata/clip.mp3")
		a := upgradedApp{syncedApp: newSyncedApp(t, fake), fake: fake}
		a.id, a.old = a.song("Song").ID, fake.track(id)
		if artworkHere {
			cover := base64.StdEncoding.EncodeToString(testFile(t, "../metadata/testdata/cover.png"))
			if err := a.UploadAlbumArt(t.Context(), a.current().Album.ID, "cover.png", cover); err != nil {
				t.Fatal(err)
			}
			a.push()
		}
		a.upgrade(betterSong)
		return a
	}
	there := func(a upgradedApp) string {
		a.t.Helper()
		if len(a.fake.tracks) != 1 {
			a.t.Fatalf("tracks = %+v", a.fake.tracks)
		}
		return string(a.fake.artwork[a.fake.tracks[0].CloudID])
	}
	t.Run("only iCloud has artwork", func(t *testing.T) {
		a := setup(t, false)
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "artwork", there(a), "theirs")
		check(t, "rating", a.fake.tracks[0].Rating, 80)
	})
	t.Run("the song has artwork here", func(t *testing.T) {
		a := setup(t, true)
		check(t, "failures", a.push().FailureCount, 0)
		if there(a) != string(testFile(t, "../metadata/testdata/cover.png")) {
			t.Error("the new track has other artwork")
		}
	})
	t.Run("the user chose another one in Apple Music", func(t *testing.T) {
		a := setup(t, true)
		a.fake.edit(a.old.UniversalID, func(t *cloudlibrary.TrackItem) { t.ArtworkToken = "second" })
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "artwork", there(a), "theirs")
	})
	t.Run("it can't be read", func(t *testing.T) {
		a := setup(t, false)
		a.fake.set(func() { a.fake.artworkErr = errors.New("offline") })
		contains(t, "message", failure(t, a.push()), "artwork")
		check(t, "uploads", len(a.fake.uploads), 0)
		a.fake.set(func() { a.fake.artworkErr = nil })
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "artwork", there(a), "theirs")
	})
}

// Seed 108040: an edit there that the app stores in its own way comes down before the new track
// is linked. Then it isn't an edit here, even if another one is.
func TestAnAgreedEditIsNotAnEditHere(t *testing.T) {
	a := newUpgradedApp(t)
	a.fake.noAudio = true
	looks := 0
	f := &failingApple{fakeApple: a.fake, list: func(tracks []cloudlibrary.TrackItem) []cloudlibrary.TrackItem {
		if looks++; looks == 2 {
			a.fake.edit(a.old.UniversalID, func(o *cloudlibrary.TrackItem) { o.Artist = "Simon & Paul" })
			return a.fake.tracks
		}
		return tracks
	}}
	a.through(f, a.fake)
	failure(t, a.push())
	a.pull()
	a.fake.set(func() { a.fake.noAudio = false })
	check(t, "failures", a.push().FailureCount, 0)
	a.pull()
	a.rename("Song", "Renamed")
	a.push()
	check(t, "artist there", a.fake.track(*a.current().ICloudID).Artist, "Simon & Paul")
	check(t, "title there", a.fake.track(*a.current().ICloudID).Title, "Renamed")
}

// Seed 730070: an edit of the old track that was carried over once is not carried over again.
func TestAnEditIsCarriedOverOnce(t *testing.T) {
	a := newUpgradedApp(t)
	f := &failingApple{fakeApple: a.fake, deleteErr: errors.New("offline")}
	a.through(f, a.fake)
	a.fake.set(func() {
		a.fake.onWrite = func() {
			a.fake.edit(a.old.UniversalID, func(o *cloudlibrary.TrackItem) { o.Title = "Typo" })
		}
	})
	failure(t, a.push())
	a.pull()
	check(t, "title here", a.current().Name, "Typo")
	a.fake.edit(*a.current().ICloudID, func(o *cloudlibrary.TrackItem) { o.Title = "Song" }) // on the new track
	a.pull()
	f.deleteErr = nil
	a.push()
	a.pull()
	check(t, "title there", a.fake.track(*a.current().ICloudID).Title, "Song")
	check(t, "title here in the end", a.current().Name, "Song")
}

// The later edit only got to the old track, which the user deletes there.
func TestAnEditThatOnlyTheOldTrackHadIsNotLost(t *testing.T) {
	a := newUpgradedApp(t)
	a.fake.set(func() { a.fake.noAudio = true })
	failure(t, a.push())
	a.rename("Song", "Renamed")
	failure(t, a.push())
	check(t, "title of the old track", a.fake.track(a.old.UniversalID).Title, "Renamed")
	a.fake.remove(a.old.UniversalID)
	a.fake.set(func() { a.fake.noAudio = false })
	a.push()
	a.pull()
	a.push()
	check(t, "title here", a.current().Name, "Renamed")
	check(t, "title there", a.fake.track(*a.current().ICloudID).Title, "Renamed")
}

// An edit of the old track comes down, and the user takes it back before it is carried over.
func TestAnEditThatTheUserTookBackStaysAway(t *testing.T) {
	a := newUpgradedApp(t)
	a.fake.set(func() { a.fake.noAudio = true })
	failure(t, a.push())
	for _, title := range []string{"Typo", "Song"} {
		a.fake.edit(a.old.UniversalID, func(o *cloudlibrary.TrackItem) { o.Title = title })
		if title == "Typo" {
			a.pull()
			check(t, "title here meanwhile", a.current().Name, "Typo")
		}
	}
	a.fake.set(func() { a.fake.noAudio = false })
	a.push()
	a.pull()
	a.push()
	check(t, "title here", a.current().Name, "Song")
	check(t, "title there", a.fake.track(*a.current().ICloudID).Title, "Song")
}

// Seed 64239: the user renames the album in Apple Music while one of its songs gets a new track.
func TestAnAlbumRenamedDuringAReplacementStaysOne(t *testing.T) {
	fake := newFakeApple("a")
	for _, title := range []string{"Song", "Other"} {
		fake.add(cloudlibrary.TrackItem{Title: title, Artist: "A", AlbumArtist: "A", Album: "Album"})
	}
	a := upgradedApp{syncedApp: newSyncedApp(t, fake), fake: fake}
	a.id = a.song("Song").ID
	album := a.current().Album.ID
	a.upgrade(betterSong)
	fake.set(func() {
		fake.onWrite = func() {
			a.rename("Song", "Song 2") // so that there is something to push after the upload
			for _, track := range slices.Clone(fake.tracks) {
				fake.edit(track.UniversalID, func(o *cloudlibrary.TrackItem) { o.Album = "Renamed" })
			}
		}
	})
	a.push()
	a.pull()
	a.push()
	for _, song := range a.songs() {
		if song.Album == nil || song.Album.ID != album || song.Album.Name != "Renamed" {
			t.Errorf("%s is in %+v", song.Name, song.Album)
		}
	}
}

// The song has only been in the Music app, which uploaded it. So nobody knows its iCloud ID.
func TestAnUpgradedSongIsStillFoundByItsName(t *testing.T) {
	fake := newFakeApple("a")
	a := newSyncedApp(t, fake)
	if err := a.lib.EnableICloudSync(t.Context(), "a", false); err != nil {
		t.Fatal(err)
	}
	a.addSong("Mine")
	fake.add(cloudlibrary.TrackItem{Title: "Mine", DurationMS: 216})
	a.exec(`UPDATE songs SET apple_music_id = 'X'`)
	a.exec(`UPDATE songs SET synced = 1`)
	song := a.song("Mine")
	if err := a.lib.ReplaceAudio(t.Context(), song.ID, song.Filepath, betterSong, nil); err != nil {
		t.Fatal(err)
	}
	a.save(song, func(in *models.UpdateSongInput) { in.TrackNumber = new(7) })
	for range 2 { // The second one gives the track the new audio.
		result, err := a.SyncSongsToAppleMusic(t.Context())
		if err != nil || result.FailureCount > 0 {
			t.Fatalf("%+v, %v", result, err)
		}
	}
	check(t, "tracks", len(fake.tracks), 1)
	check(t, "track number", fake.tracks[0].TrackNumber, 7)
	check(t, "length", fake.tracks[0].DurationMS/1000, 10)
	check(t, "deleted", strings.Join(fake.removals, " "), "i.a1")
	check(t, "to push", len(a.unsynced()), 0)
}

func TestAnotherAccountGetsTheNewAudioToo(t *testing.T) {
	a := newUpgradedApp(t)
	a.push()
	other := newFakeApple("b")
	other.add(a.old) // with the audio from before the upgrade
	a.icloudSync.Close()
	for len(a.statuses) > 0 {
		<-a.statuses
	}
	a.icloudSync = icloudsync.New(a.icloudSync.Options)
	a.apple.Store(other)
	if err := a.lib.EnableICloudSync(t.Context(), "b", true); err != nil {
		t.Fatal(err)
	}
	a.icloudSync.Start()
	t.Cleanup(a.icloudSync.Close)
	a.finished()
	check(t, "songs", len(a.songs()), 1)
	check(t, "to push", len(a.unsynced()), 1)
	a.push()
	a.pull()
	check(t, "deleted there", strings.Join(other.removals, " "), "i.b1")
	check(t, "tracks there", len(other.tracks), 1)
	check(t, "length there", other.tracks[0].DurationMS/1000, 10)
	check(t, "songs in the end", len(a.songs()), 1)
	check(t, "to push in the end", len(a.unsynced()), 0)
}

func TestTheUserDeletesTheNewTrackWithoutTheSyncToTheApp(t *testing.T) {
	a := newUpgradedApp(t)
	if err := a.lib.EnableICloudSync(t.Context(), "a", false); err != nil {
		t.Fatal(err)
	}
	f := &failingApple{fakeApple: a.fake, deleteErr: errors.New("offline")}
	a.through(f, a.fake)
	push := func() models.SyncResult {
		t.Helper()
		result, err := a.SyncSongsToAppleMusic(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	push()
	a.fake.remove(*a.current().ICloudID)
	f.deleteErr = nil
	contains(t, "message", failure(t, push()), "has the old one there")
	check(t, "the song's track", *a.current().ICloudID, a.old.UniversalID)
	push()
	a.replaced("next push", a.old)
}

// The old files are gone when the user deletes the new track.
func TestTheUserDeletesTheNewTrackAndTheOldFiles(t *testing.T) {
	a := newUpgradedApp(t)
	f := &failingApple{fakeApple: a.fake, deleteErr: errors.New("offline")}
	a.through(f, a.fake)
	failure(t, a.push())
	if err := a.lib.DeleteReplacedFiles(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.fake.remove(*a.current().ICloudID)
	f.deleteErr = nil
	a.push()
	a.pull()
	a.push()
	a.replaced("in the end", a.old)
}

// The first of two uploads of the same file is lost. The second one's track must not be taken
// for it, or the sync to the app would ignore the song from then on.
func TestALostUploadDoesNotTakeAnotherOnesTrack(t *testing.T) {
	a := newUpgradedApp(t)
	a.crashAt(&crash{at: 4})
	a.SyncSongsToAppleMusic(t.Context())
	a.finished()
	a.crashAt(&crash{})
	a.later(2 * time.Hour)
	a.upgrade(betterSong)
	a.fake.set(func() { a.fake.noAudio = true })
	failure(t, a.push())
	failure(t, a.push())
	a.fake.set(func() { a.fake.noAudio = false })
	check(t, "failures", a.push().FailureCount, 0)
	check(t, "uploads", len(a.fake.uploads), 1)
	a.fake.edit(*a.current().ICloudID, func(t *cloudlibrary.TrackItem) { t.Genre = "Rock" })
	a.pull()
	check(t, "genre here", deref(a.current().Genre), "Rock")
}

// The song got one upgrade, went back, and got another one that sounds the same.
func TestAnotherUpgradeThatSoundsTheSameIsNotTheNewVersion(t *testing.T) {
	a := newUpgradedApp(t)
	f := &failingApple{fakeApple: a.fake}
	f.list = f.lag
	a.through(f, a.fake)
	a.fake.uploadErr = func(uint32) error { return errors.New("reset") }
	failure(t, a.push())
	a.undo()
	a.upgrade(otherSong)
	failure(t, a.push())
	f.list = nil
	check(t, "failures", a.push().FailureCount, 0)
	a.pull()
	check(t, "uploads", len(a.fake.uploads), 2)
	check(t, "the song's track", *a.current().ICloudID, "i.a3")
	check(t, "deleted", strings.Join(a.fake.removals, " "), a.old.UniversalID)
	check(t, "songs", len(a.songs()), 1)
}
