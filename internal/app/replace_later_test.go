package app

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"

	"leaks-manager/internal/icloud"
)

// These tests are about uploads that didn't arrive, or that turn up later.

// lostRequests fails uploads that never get to Apple.
type lostRequests struct {
	*failingApple
	err error
}

func (l *lostRequests) Upload(ctx context.Context, req cloudlibrary.UploadRequest) (*cloudlibrary.UploadResult, error) {
	if l.err != nil {
		return nil, l.err
	}
	return l.failingApple.Upload(ctx, req)
}

func newLostRequests(t *testing.T, err error) (*syncedApp, *lostRequests) {
	t.Helper()
	fake := newFakeApple("a")
	a := newSyncedApp(t, fake)
	l := &lostRequests{&failingApple{fakeApple: fake}, err}
	a.through(l, fake)
	return a, l
}

func TestAnUploadThatNeverBeganIsRepeatedAtOnce(t *testing.T) {
	t.Run("certain", func(t *testing.T) {
		a, apple := newLostRequests(t, &icloud.UploadFailure{Err: context.DeadlineExceeded})
		a.addSong("Mine")
		failure(t, a.push())
		apple.err = nil
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "uploads", len(apple.uploads), 1)
	})
	t.Run("uncertain", func(t *testing.T) {
		a, apple := newLostRequests(t, context.DeadlineExceeded)
		a.addSong("Mine")
		failure(t, a.push())
		apple.err = nil
		contains(t, "message", failure(t, a.push()), "Sync again in an hour")
		check(t, "uploads", len(apple.uploads), 0)
		a.syncer.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "uploads", len(apple.uploads), 1)
	})
	t.Run("a new version", func(t *testing.T) {
		a := newUpgradedApp(t)
		l := &lostRequests{&failingApple{fakeApple: a.fake}, &icloud.UploadFailure{Err: context.DeadlineExceeded}}
		a.through(l, a.fake)
		failure(t, a.push())
		l.err = nil
		a.push()
		a.replaced("at once", a.old)
	})
}

// The push begins with a list that lacks an earlier upload, and takes so long that this
// counts as lost by the time that it gets to the song.
func TestAnUploadIsNotRepeatedBecauseOfAnOldList(t *testing.T) {
	fake := newFakeApple("a")
	a := newSyncedApp(t, fake)
	a.withoutSyncToApp()
	a.addSong("Mine")
	f := &failingApple{fakeApple: fake}
	f.list = f.lag
	a.through(f, fake)
	fake.uploadErr = func(uint32) error { return errors.New("reset") }
	check(t, "failures", a.pushOnly().FailureCount, 1)
	fake.uploadErr = nil
	looks := 0
	f.list = func(tracks []cloudlibrary.TrackItem) []cloudlibrary.TrackItem {
		if looks++; looks == 1 {
			return f.lag(tracks)
		}
		return tracks
	}
	a.syncer.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	check(t, "later failures", a.pushOnly().FailureCount, 0)
	check(t, "uploads", len(fake.uploads), 1)
	check(t, "the song's track", *a.song("Mine").ICloudID, "i.a1")
	check(t, "to push", len(a.unsynced()), 0)
}

// A similar upload that the app gave up on hides the track from the search for this one.
func TestAnUploadIsFoundNextToOneThatWasGivenUp(t *testing.T) {
	a := newUpgradedApp(t)
	a.withoutSyncToApp()
	a.crashAt(&crash{at: 4}) // The new version doesn't arrive.
	if _, err := a.SyncSongsToAppleMusic(t.Context()); err != nil {
		t.Log(err)
	}
	a.crashAt(&crash{})
	a.undo()
	a.addSong("Mine")
	mine := a.song("Mine")
	if err := os.WriteFile(filepath.Join(a.staticPath, mine.Filepath), testFile(t, strangeSong), 0o644); err != nil {
		t.Fatal(err)
	}
	a.exec(`UPDATE songs SET duration = 10 WHERE id = ?`, mine.ID)
	a.exec(`INSERT INTO song_artists (song_id, artist_id, "order") SELECT ?, artist_id, "order" FROM song_artists WHERE song_id = ?`, mine.ID, a.id)
	a.fake.uploadErr = func(uint32) error { return errors.New("reset") }
	check(t, "failures", a.pushOnly().FailureCount, 1)
	check(t, "uploads", len(a.fake.uploads), 1)
	a.fake.uploadErr = nil
	a.later(2 * time.Hour)
	check(t, "later failures", a.pushOnly().FailureCount, 0)
	check(t, "uploads in the end", len(a.fake.uploads), 1)
	check(t, "the song's track", *a.song("Mine").ICloudID, "i.a2")
}

// The app gave up on an upload that never arrived, and then the user uploads something similar.
func TestAGivenUpVersionDoesNotHideOtherSongs(t *testing.T) {
	a := newUpgradedApp(t)
	a.crashAt(&crash{at: 4})
	a.SyncSongsToAppleMusic(t.Context())
	a.finished()
	a.crashAt(&crash{})
	a.undo()
	check(t, "to push", len(a.unsynced()), 0) // So nothing but the sync to the app can find out.
	a.fake.add(cloudlibrary.TrackItem{Title: "Another one", Artist: "Simon & Garfunkel", DurationMS: 11_000})
	a.fake.set(func() { a.fake.audio[2] = testFile(t, strangeSong) })
	a.pull()
	check(t, "songs", strings.Join(a.names(), ", "), "Another one, Song")
}

// The upload that the app gave up on does arrive.
func TestAGivenUpVersionNeverBecomesASong(t *testing.T) {
	a := newUpgradedApp(t)
	f := &failingApple{fakeApple: a.fake}
	f.list = f.lag
	a.through(f, a.fake)
	a.fake.uploadErr = func(uint32) error { return errors.New("reset") }
	failure(t, a.push())
	a.undo()
	for range 3 {
		a.pull()
		check(t, "songs", len(a.songs()), 1)
	}
	check(t, "tracks", len(a.fake.tracks), 2)
	check(t, "deleted", len(a.fake.removals), 0)
}

// The first upload is lost, and the song gets its track from the second one. Much later, the user
// deletes that and uploads the same song in Apple Music.
func TestAnOldLostUploadDoesNotHideTheUsersOwn(t *testing.T) {
	a, apple := newLostRequests(t, errors.New("timeout"))
	a.addSong("Mine")
	failure(t, a.push())
	apple.err = nil
	a.syncer.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	check(t, "failures", a.push().FailureCount, 0)
	a.exec(`UPDATE icloud_uploads SET started_at = started_at - 200 * 86400`)
	apple.remove(*a.song("Mine").ICloudID)
	a.pull()
	check(t, "deleted", a.song("Mine").DeletedInAppleMusic, true)
	id := apple.add(cloudlibrary.TrackItem{Title: "Mine", DurationMS: 216})
	a.pull()
	check(t, "deleted in the end", a.song("Mine").DeletedInAppleMusic, false)
	check(t, "the song's track", deref(a.song("Mine").ICloudID), id)
	check(t, "songs", len(a.songs()), 1)
}

// An app from before the upgrades didn't note which artwork a track had. So the user can have
// chosen another one since.
func TestArtworkFromBeforeTheUpdateIsKept(t *testing.T) {
	for _, updated := range []bool{false, true} {
		fake := newFakeApple("a")
		id := fake.add(cloudlibrary.TrackItem{Title: "Song", Artist: "A", Album: "Album", ArtworkToken: "first"})
		fake.artwork[1] = []byte("theirs")
		fake.audio[1] = testFile(t, "../metadata/testdata/clip.mp3")
		a := upgradedApp{syncedApp: newSyncedApp(t, fake), fake: fake}
		a.id = a.song("Song").ID
		cover := testFile(t, "../metadata/testdata/cover.png")
		if err := a.UploadAlbumArt(t.Context(), a.current().Album.ID, "cover.png", base64.StdEncoding.EncodeToString(cover)); err != nil {
			t.Fatal(err)
		}
		a.push()
		want := string(cover)
		if updated {
			want = "theirs"
			for _, direction := range []string{"down", "up"} {
				a.exec(string(testFile(t, "../db/migrations/000010_upgrades."+direction+".sql")))
			}
			a.pull()
			fake.edit(id, func(o *cloudlibrary.TrackItem) { o.Genre = "Pop" })
			a.pull()
		}
		a.upgrade(betterSong)
		check(t, "failures", a.push().FailureCount, 0)
		if got := string(fake.artwork[fake.tracks[0].CloudID]); got != want {
			t.Errorf("updated %v: the new track has the wrong artwork", updated)
		}
	}
}

// The answer to an upload got lost, and the user edits the track before the next push. A song in a
// leaks library often has just a name and an artist.
func TestANewVersionWithFewDetailsIsFoundAfterAnEdit(t *testing.T) {
	fake := newFakeApple("a")
	id := fake.add(cloudlibrary.TrackItem{Title: "Song", Artist: "Simon"})
	a := upgradedApp{syncedApp: newSyncedApp(t, fake), fake: fake}
	a.old, a.id = fake.track(id), a.song("Song").ID
	a.upgrade(betterSong)
	fake.uploadErr = func(uint32) error { return errors.New("reset") }
	failure(t, a.push())
	fake.uploadErr = nil
	fake.edit("i.a2", func(track *cloudlibrary.TrackItem) { track.Title = "Real name" })
	a.push()
	a.later(2 * time.Hour)
	a.push()
	a.pull()
	check(t, "uploads", len(fake.uploads), 1)
	check(t, "songs", len(a.songs()), 1)
	check(t, "title", a.current().Name, "Real name")
	check(t, "the song's track", *a.current().ICloudID, "i.a2")
	check(t, "deleted", strings.Join(fake.removals, " "), id)
}
