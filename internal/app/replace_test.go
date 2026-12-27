package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"

	"leaks-manager/internal/applemusic"
	. "leaks-manager/internal/audio/audiotest"
	"leaks-manager/internal/icloud"
	"leaks-manager/internal/library"
	"leaks-manager/internal/models"
)

const (
	betterSong = "../audio/testdata/mp3-160.mp3"
	otherSong  = "../audio/testdata/aac.m4a"
)

var errCrash = errors.New("crash")

// crash ends a push at its n-th call to Apple or to the database, and fails every call after
// it, as if the app was gone.
type crash struct {
	at    int
	after bool // the call still happens, and only its answer is lost
	calls int
	dead  bool
}

func (c *crash) do(call func() error) error {
	if c.calls++; c.dead {
		return errCrash
	}
	if c.calls == c.at {
		c.dead = true
		if c.after {
			call()
		}
		return errCrash
	}
	return call()
}

type crashingApple struct {
	*fakeApple
	*crash
}

func (a crashingApple) ListTracks(ctx context.Context) (tracks []cloudlibrary.TrackItem, revision uint32, err error) {
	err = a.do(func() error { tracks, revision, err = a.fakeApple.ListTracks(ctx); return err })
	return tracks, revision, err
}

func (a crashingApple) Upload(ctx context.Context, req cloudlibrary.UploadRequest) (result *cloudlibrary.UploadResult, err error) {
	err = a.do(func() error { result, err = a.fakeApple.Upload(ctx, req); return err })
	return result, err
}

func (a crashingApple) DeleteTracks(ctx context.Context, ids []uint32, mode cloudlibrary.DeleteMode) (revision uint32, err error) {
	err = a.do(func() error { revision, err = a.fakeApple.DeleteTracks(ctx, ids, mode); return err })
	return revision, err
}

type crashingLibrary struct {
	*library.Library
	*crash
}

func (l crashingLibrary) SaveICloudReplacement(ctx context.Context, r models.ICloudReplacement) error {
	return l.do(func() error { return l.Library.SaveICloudReplacement(ctx, r) })
}

func (l crashingLibrary) StartICloudVersion(ctx context.Context, account string, r *models.ICloudReplacement) error {
	return l.do(func() error { return l.Library.StartICloudVersion(ctx, account, r) })
}

func (l crashingLibrary) LinkICloudReplacement(ctx context.Context, account string, songID int64, r models.ICloudReplacement, track models.ICloudTrack, oldGone bool) error {
	return l.do(func() error { return l.Library.LinkICloudReplacement(ctx, account, songID, r, track, oldGone) })
}

func (l crashingLibrary) FinishICloudReplacement(ctx context.Context, r models.ICloudReplacement) error {
	return l.do(func() error { return l.Library.FinishICloudReplacement(ctx, r) })
}

// upgradedApp has a song from iCloud that got a better file here.
type upgradedApp struct {
	*syncedApp
	fake *fakeApple
	old  cloudlibrary.TrackItem
	id   int64 // of the song
}

func newUpgradedApp(t *testing.T) upgradedApp {
	t.Helper()
	fake := newFakeApple("a")
	id := fake.add(cloudlibrary.TrackItem{Title: "Song", Artist: "Simon & Garfunkel", Album: "Album", AlbumArtist: "Simon & Garfunkel",
		Genre: "Folk", Composer: "Someone", Comment: "mine", Year: 1970, TrackNumber: 3, TrackCount: 11, DiscNumber: 1, DiscCount: 2})
	a := upgradedApp{syncedApp: newSyncedApp(t, fake), fake: fake}
	a.old, a.id = fake.track(id), a.song("Song").ID
	a.upgrade(betterSong)
	return a
}

func (a upgradedApp) upgrade(file string) {
	a.t.Helper()
	if err := a.lib.ReplaceAudio(a.t.Context(), a.id, a.current().Filepath, file, nil); err != nil {
		a.t.Fatal(err)
	}
}

// later sets the clock of the push, from now on.
func (a upgradedApp) later(d time.Duration) {
	a.syncer.Now = func() time.Time { return time.Now().Add(d) }
}

func (a upgradedApp) undo() {
	a.t.Helper()
	if err := a.lib.UndoReplaceAudio(a.t.Context(), a.id); err != nil {
		a.t.Fatal(err)
	}
}

func (a upgradedApp) current() models.SongReadable {
	a.t.Helper()
	song, err := a.lib.GetSongReadable(a.t.Context(), a.id)
	if err != nil || song == nil {
		a.t.Fatalf("the song is gone: %v", err)
	}
	return *song
}

func (a upgradedApp) crashAt(c *crash) {
	a.syncer.Library = crashingLibrary{a.lib, c}
	a.syncer.OpenCloud = func(ctx context.Context) (applemusic.CloudLibrary, error) {
		opened, err := icloud.OpenLibrary(ctx, a.fake.account, crashingApple{a.fake, c})
		if err != nil {
			return nil, err
		}
		opened.ReadWith(a.fake)
		return opened, nil
	}
}

// replaced checks that iCloud has the song's audio in a single track, with want's details.
func (a upgradedApp) replaced(name string, want cloudlibrary.TrackItem) {
	a.t.Helper()
	song := a.current()
	audio, err := os.ReadFile(filepath.Join(a.staticPath, song.Filepath))
	if err != nil {
		a.t.Fatal(err)
	}
	if len(a.fake.tracks) != 1 || song.ICloudID == nil || a.fake.tracks[0].UniversalID != *song.ICloudID {
		a.t.Fatalf("%s: song %v, tracks %+v", name, *song.ICloudID, a.fake.tracks)
	}
	got := a.fake.tracks[0]
	if !slices.Equal(a.fake.audio[got.CloudID], audio) {
		a.t.Errorf("%s: iCloud has other audio", name)
	}
	want.CloudID, want.UniversalID, want.DurationMS = got.CloudID, got.UniversalID, got.DurationMS
	check(a.t, name+": details in iCloud", got, want)
	check(a.t, name+": songs here", len(a.songs()), 1)
	check(a.t, name+": left to push", len(a.unsynced()), 0)
	left, err := a.lib.ICloudReplacements(a.t.Context(), "a", a.id)
	if err != nil || len(left) != 0 {
		a.t.Errorf("%s: left to replace: %+v, %v", name, left, err)
	}
}

func TestAnUpgradeReplacesTheTrack(t *testing.T) {
	a := newUpgradedApp(t)
	a.pull() // An upgrade changes nothing in iCloud by itself.
	check(t, "tracks before the push", len(a.fake.tracks), 1)
	check(t, "to push", len(a.unsynced()), 1)
	result := a.push()
	check(t, "updated", result.UpdatedCount, 1)
	a.replaced("push", a.old)
	check(t, "deleted", strings.Join(a.fake.removals, " "), a.old.UniversalID)
	a.pull()
	a.push()
	a.replaced("later", a.old)
	check(t, "uploads", len(a.fake.uploads), 1)

	a.undo()
	check(t, "to push after an undo", len(a.unsynced()), 1)
	a.push()
	a.replaced("undo", a.old)
	check(t, "uploads after an undo", len(a.fake.uploads), 2)
	check(t, "deleted after an undo", len(a.fake.removals), 2)
}

// Apple takes no WAV, so the song gets ALAC, and that is what goes to iCloud.
func TestAnUpgradeToWAVReplacesTheTrack(t *testing.T) {
	a := newUpgradedApp(t)
	song := Mix(Scale(Mix(Beat(1, 10), Voice(1, 9), 0.5), 0.7), Bass(1, 10), 0)
	a.upgrade(WAV(t, t.TempDir(), "new.wav", song))
	check(t, "the song's file", filepath.Ext(a.current().Filepath), ".m4a")
	result := a.push()
	check(t, "failures", result.FailureCount, 0)
	a.replaced("push", a.old)
	check(t, "deleted", strings.Join(a.fake.removals, " "), a.old.UniversalID)
	check(t, "uploads", len(a.fake.uploads), 1)
	check(t, "the uploaded file", filepath.Ext(a.fake.uploads[0].Filename), ".m4a")
	a.pull()
	a.push()
	a.replaced("later", a.old)
	check(t, "uploads later", len(a.fake.uploads), 1)
}

func TestUndoBeforeTheSyncLeavesICloudAlone(t *testing.T) {
	a := newUpgradedApp(t)
	a.upgrade(otherSong)
	a.undo()
	a.undo()
	check(t, "to push", len(a.unsynced()), 0)
	a.push()
	check(t, "uploads", len(a.fake.uploads), 0)
	check(t, "track", a.fake.tracks[0], a.old)
}

// A push that crashes at any step goes on later, whether or not a down-sync comes between.
func TestReplacementSurvivesACrash(t *testing.T) {
	for _, mode := range []struct {
		name       string
		syncToApp  bool
		lostAnswer bool
	}{{"with the sync to the app", true, false}, {"without it", false, false}, {"with a lost answer", true, true}} {
		t.Run(mode.name, func(t *testing.T) {
			for at := 1; ; at++ {
				finished := false
				t.Run(fmt.Sprint(at), func(t *testing.T) {
					a := newUpgradedApp(t)
					push := a.push
					if !mode.syncToApp {
						if err := a.lib.EnableICloudSync(t.Context(), "a", false); err != nil {
							t.Fatal(err)
						}
						push = func() models.SyncResult {
							result, err := a.SyncSongsToAppleMusic(t.Context())
							if err != nil && !errors.Is(err, errCrash) {
								t.Log(err)
							}
							return result
						}
					}
					c := &crash{at: at, after: mode.lostAnswer}
					a.crashAt(c)
					if _, err := a.SyncSongsToAppleMusic(t.Context()); err == nil && !c.dead {
						finished = true
					}
					if len(a.fake.tracks) == 0 {
						t.Fatal("iCloud has no version of the song")
					}
					if mode.syncToApp {
						a.finished()
						a.pull()
						a.pull()
					}
					if len(a.songs()) != 1 || a.current().DeletedInAppleMusic {
						t.Fatalf("after the crash: %+v", a.songs())
					}
					a.crashAt(&crash{})
					a.later(2 * time.Hour) // An upload that nobody answered to could still turn up before.
					push()
					push()
					a.replaced("later", a.old)
					check(t, "uploads", len(a.fake.uploads), 1)
					check(t, "deleted", strings.Join(a.fake.removals, " "), a.old.UniversalID)
				})
				if finished || t.Failed() {
					if at < 8 {
						t.Errorf("only %d steps", at)
					}
					return
				}
			}
		})
	}
}

func failure(t *testing.T, result models.SyncResult) string {
	t.Helper()
	if len(result.Results) != 1 || result.FailureCount != 1 {
		t.Fatalf("results = %+v", result)
	}
	return result.Results[0].ErrorMessage
}

func TestDoubtKeepsTheOldTrack(t *testing.T) {
	t.Run("a failed upload", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.fake.uploadErr = func(id uint32) error {
			a.fake.tracks = a.fake.tracks[:1] // The SDK cleans up.
			return &cloudlibrary.PartialUploadError{CloudID: id, CleanedUp: true, Err: errors.New("offline")}
		}
		if got := failure(t, a.push()); !strings.Contains(got, "offline") {
			t.Error(got)
		}
		check(t, "deleted", len(a.fake.removals), 0)
		a.fake.uploadErr = nil
		a.push()
		a.replaced("retry", a.old)
	})
	t.Run("a track without audio is left behind", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.fake.uploadErr = func(id uint32) error {
			delete(a.fake.audio, id)
			return &cloudlibrary.PartialUploadError{CloudID: id, Err: errors.New("offline"), CleanupErr: errors.New("offline")}
		}
		failure(t, a.push())
		a.fake.uploadErr = nil
		a.push()
		check(t, "uploads", len(a.fake.uploads), 2)
		check(t, "deleted", strings.Join(a.fake.removals, " "), a.old.UniversalID) // and nothing else
		check(t, "the song's track", *a.current().ICloudID, "i.a3")
		a.pull()
		check(t, "songs", len(a.songs()), 1)
	})
	t.Run("the answer to a complete upload is lost", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.fake.uploadErr = func(id uint32) error {
			return &cloudlibrary.PartialUploadError{CloudID: id, AudioUploaded: true, Err: errors.New("offline")}
		}
		a.push()
		a.replaced("push", a.old)
	})
	t.Run("Apple isn't done", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.fake.noAudio = true
		if got := failure(t, a.push()); !strings.Contains(got, "isn't done") {
			t.Error(got)
		}
		failure(t, a.push())
		check(t, "uploads", len(a.fake.uploads), 1)
		check(t, "deleted", len(a.fake.removals), 0)
		check(t, "songs", len(a.songs()), 1)
		a.fake.set(func() { a.fake.noAudio = false })
		a.push()
		a.replaced("later", a.old)
	})
	t.Run("the new track has other audio", func(t *testing.T) {
		a := newUpgradedApp(t)
		other, err := os.ReadFile("../audio/testdata/alac.m4a") // the first 2 seconds
		if err != nil {
			t.Fatal(err)
		}
		a.fake.uploadErr = func(id uint32) error { a.fake.audio[id] = other; return nil }
		failure(t, a.push())
		failure(t, a.push())
		check(t, "uploads", len(a.fake.uploads), 1)
		check(t, "deleted", len(a.fake.removals), 0)
		check(t, "the song's track", *a.current().ICloudID, a.old.UniversalID)
	})
	t.Run("Apple converts the new track", func(t *testing.T) {
		a := newUpgradedApp(t)
		converted, err := os.ReadFile(otherSong)
		if err != nil {
			t.Fatal(err)
		}
		a.fake.uploadErr = func(id uint32) error { a.fake.audio[id] = converted; return nil }
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "deleted", len(a.fake.removals), 1)
	})
	t.Run("the old track isn't listed", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.fake.remove(a.old.UniversalID)
		a.fake.insert(a.old) // the same song under another ID, which the app must not touch
		if got := failure(t, a.push()); !strings.Contains(got, "doesn't list the old version") {
			t.Error(got)
		}
		check(t, "uploads", len(a.fake.uploads), 0)
		check(t, "deleted", len(a.fake.removals), 0)
	})
	t.Run("the user deleted the old track there", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.fake.remove(a.old.UniversalID)
		a.pull()
		check(t, "deleted in Apple Music", a.current().DeletedInAppleMusic, true)
		check(t, "to push", len(a.unsynced()), 0)
	})
	t.Run("the old track is from the catalog", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.syncer.OpenCloud = func(ctx context.Context) (applemusic.CloudLibrary, error) {
			opened, err := icloud.OpenLibrary(ctx, "a", a.fake)
			opened.ReadWith(catalogReader{a.fake})
			return opened, err
		}
		failure(t, a.push())
		check(t, "uploads", len(a.fake.uploads), 0)
		check(t, "deleted", len(a.fake.removals), 0)
		check(t, "to push", len(a.unsynced()), 0)
	})
	t.Run("another song could be the upload too", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.crashAt(&crash{at: 4, after: true}) // the upload
		a.SyncSongsToAppleMusic(t.Context())
		a.finished()
		a.fake.add(cloudlibrary.TrackItem{Title: "Song", DurationMS: 10_000})
		a.crashAt(&crash{})
		check(t, "failures", a.push().FailureCount, 0)
		a.pull()
		check(t, "uploads", len(a.fake.uploads), 1)
		check(t, "deleted", strings.Join(a.fake.removals, " "), a.old.UniversalID)
		check(t, "the song's track", *a.current().ICloudID, "i.a2")
		check(t, "songs", len(a.songs()), 2)
	})
}

type catalogReader struct{ *fakeApple }

func (r catalogReader) Lookup(_ context.Context, ids []string, report func(map[string]models.ICloudLookup) error) error {
	return report(map[string]models.ICloudLookup{ids[0]: {Kind: models.ICloudFromCatalog}})
}

func TestEditsDuringAReplacement(t *testing.T) {
	// Both sides edit the song before the push, and the user edits it here again meanwhile.
	a := newUpgradedApp(t)
	a.fake.edit(a.old.UniversalID, func(t *cloudlibrary.TrackItem) { t.Genre = "Pop" })
	a.rename("Song", "One")
	a.fake.onWrite = func() { a.rename("One", "Two") }
	a.push()
	want := a.old
	want.Genre, want.Title = "Pop", "One"
	got := a.fake.tracks[0]
	want.CloudID, want.UniversalID, want.DurationMS = got.CloudID, got.UniversalID, got.DurationMS
	if len(a.fake.tracks) > 1 || got.Title != "One" && got.Title != "Two" {
		t.Fatalf("tracks = %+v", a.fake.tracks)
	}
	a.push()
	want.Title = "Two"
	a.replaced("the later edit", want)
	check(t, "uploads", len(a.fake.uploads), 1)
	check(t, "genre here", *a.current().Genre, "Pop")
}

func TestChangesOfMindDuringAReplacement(t *testing.T) {
	for name, change := range map[string]func(a upgradedApp){
		"another upgrade": func(a upgradedApp) { a.upgrade(otherSong) },
	} {
		t.Run(name, func(t *testing.T) {
			a := newUpgradedApp(t)
			a.fake.onWrite = func() { change(a) }
			a.push()
			a.push()
			a.replaced(name, a.old)
			check(t, "uploads", len(a.fake.uploads), 2)
			check(t, "deleted", len(a.fake.removals), 2)
		})
	}
	t.Run("undo", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.fake.onWrite = func() { a.undo() }
		if got := failure(t, a.push()); !strings.Contains(got, "has both now") {
			t.Error(got)
		}
		a.push()
		a.pull()
		check(t, "uploads", len(a.fake.uploads), 1)
		check(t, "deleted", len(a.fake.removals), 0)
		check(t, "the song's track", *a.current().ICloudID, a.old.UniversalID)
		check(t, "to push", len(a.unsynced()), 0)
		check(t, "songs", len(a.songs()), 1)
	})
	t.Run("the song is deleted", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.fake.onWrite = func() {
			if err := a.DeleteSong(context.Background(), a.id); err != nil {
				t.Error(err)
			}
		}
		a.push()
		a.pull()
		a.push()
		a.pull()
		check(t, "songs", len(a.songs()), 0)
		check(t, "deleted in iCloud", len(a.fake.removals), 0)
	})
}

func TestReplacementWithoutTheSyncToTheApp(t *testing.T) {
	fake := newFakeApple("a")
	a := newSyncedApp(t, fake)
	if err := a.lib.EnableICloudSync(t.Context(), "a", false); err != nil {
		t.Fatal(err)
	}
	a.addSong("Mine")
	push := func() {
		t.Helper()
		if result, err := a.SyncSongsToAppleMusic(t.Context()); err != nil || result.FailureCount > 0 {
			t.Fatalf("%+v, %v", result, err)
		}
	}
	push()
	u := upgradedApp{a, fake, fake.tracks[0], a.song("Mine").ID}
	fake.edit(u.old.UniversalID, func(t *cloudlibrary.TrackItem) { t.Genre = "Pop" })
	u.old = fake.tracks[0]
	u.upgrade(betterSong)
	push()
	u.replaced("push", u.old)

	// Apple doesn't take OGG, so iCloud keeps what it has.
	u.upgrade("../audio/testdata/vorbis.ogg")
	check(t, "to push", len(a.unsynced()), 0)
}

func TestALateEditOfTheOldTrackGoesToTheNewOne(t *testing.T) {
	a := newUpgradedApp(t)
	want := a.old
	want.Genre, want.Artist = "Rock", "Garfunkel & Simon"
	a.fake.set(func() {
		a.fake.onWrite = func() {
			a.fake.edit(a.old.UniversalID, func(o *cloudlibrary.TrackItem) { o.Genre, o.Artist = want.Genre, want.Artist })
		}
	})
	a.crashAt(&crash{at: 7}) // Whatever step that is, the next push has to know about the edit.
	a.SyncSongsToAppleMusic(t.Context())
	a.finished()
	a.crashAt(&crash{})
	a.push()
	a.pull()
	a.push()
	track := a.fake.track(*a.current().ICloudID)
	check(t, "genre", track.Genre, want.Genre)
	check(t, "artist", track.Artist, want.Artist)
	check(t, "genre here", deref(a.current().Genre), want.Genre)
	check(t, "tracks", len(a.fake.tracks), 1)
}

func TestTagsEditedDuringAReplacement(t *testing.T) {
	a := newUpgradedApp(t)
	a.undo()
	a.push()
	// This file is too short to compare, so only its bytes can tell that it arrived.
	a.upgrade("../metadata/testdata/clip.m4a")
	a.fake.set(func() { a.fake.onWrite = func() { a.rename("Song", "Song 2") } })
	check(t, "failures", a.push().FailureCount, 0)
	a.push()
	check(t, "tracks", len(a.fake.tracks), 1)
	check(t, "title", a.fake.tracks[0].Title, "Song 2")
	check(t, "deleted", len(a.fake.removals), 1)
}

// The song's first upload has the audio from before the upgrade.
func TestUpgradeDuringTheFirstUpload(t *testing.T) {
	for name, lost := range map[string]bool{"answered": false, "answer lost": true} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeApple("a")
			a := upgradedApp{syncedApp: newSyncedApp(t, fake), fake: fake}
			a.addSong("Mine")
			a.id = a.song("Mine").ID
			if lost {
				a.syncer.OpenCloud = func(ctx context.Context) (applemusic.CloudLibrary, error) {
					return icloud.OpenLibrary(ctx, "a", lostAnswers{fake})
				}
			}
			fake.set(func() { fake.onWrite = func() { a.upgrade(betterSong) } })
			a.push()
			a.crashAt(&crash{})
			a.push()
			a.push()
			check(t, "songs", len(a.songs()), 1)
			check(t, "uploads", len(fake.uploads), 2)
			check(t, "tracks", len(fake.tracks), 1)
			check(t, "length", fake.tracks[0].DurationMS/1000, 10)
			check(t, "unsynced", len(a.unsynced()), 0)
		})
	}
}

func TestReplacementWaitsForItsAccount(t *testing.T) {
	a := newUpgradedApp(t)
	home := a.syncer.OpenCloud
	other := newFakeApple("b")
	other.add(a.old)
	a.syncer.OpenCloud = func(ctx context.Context) (applemusic.CloudLibrary, error) {
		return icloud.OpenLibrary(ctx, "b", other)
	}
	a.push()
	check(t, "touched in the other account", len(other.uploads)+len(other.removals), 0)
	if err := a.lib.MarkICloudSynced(t.Context(), "b"); err != nil { // a sync from there
		t.Fatal(err)
	}
	check(t, "unsynced there", len(a.unsynced()), 0)
	a.syncer.OpenCloud = home
	a.pull()
	check(t, "unsynced at home", len(a.unsynced()), 1)
	a.push()
	a.replaced("back home", a.old)
}

// The first edit comes down before the new track is linked, and the second one after that. The
// app writes the first one differently, which must not make it an edit here.
func TestTwoLateEditsOfTheOldTrack(t *testing.T) {
	a := newUpgradedApp(t)
	a.fake.set(func() { a.fake.noAudio = true })
	failure(t, a.push())
	for _, artist := range []string{"Simon & Paul", "Garfunkel"} {
		a.pull()
		a.fake.edit(a.old.UniversalID, func(o *cloudlibrary.TrackItem) { o.Artist = artist })
	}
	a.fake.set(func() { a.fake.noAudio = false })
	a.push()
	a.pull()
	a.push()
	check(t, "artist here", a.current().Artist, "Garfunkel")
	check(t, "artist there", a.fake.track(*a.current().ICloudID).Artist, "Garfunkel")
	check(t, "tracks", len(a.fake.tracks), 1)
}
