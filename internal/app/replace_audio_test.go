package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"

	"leaks-manager/internal/icloud"
	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
)

// These tests are about tracks in iCloud that don't have the audio that the app expects.

// strangeSong sounds like none of the other files in testdata.
const strangeSong = "../audio/testdata/other-64.mp3"

func (a *syncedApp) withoutSyncToApp() {
	a.t.Helper()
	if err := a.lib.EnableICloudSync(a.t.Context(), a.apple.Load().account, false); err != nil {
		a.t.Fatal(err)
	}
}

// pushOnly is a push without the sync to the app after it.
func (a *syncedApp) pushOnly() models.SyncResult {
	a.t.Helper()
	result, err := a.SyncSongsToAppleMusic(a.t.Context())
	if err != nil {
		a.t.Fatal(err)
	}
	return result
}

// kept checks that nothing happened to the tracks, that the user isn't told again, and that the
// song's details still get there.
func (a upgradedApp) kept(tracks int) {
	a.t.Helper()
	check(a.t, "uploads", len(a.fake.uploads), 0)
	check(a.t, "deleted", len(a.fake.removals), 0)
	check(a.t, "tracks", len(a.fake.tracks), tracks)
	check(a.t, "later failures", a.pushOnly().FailureCount, 0)
	check(a.t, "to push", len(a.unsynced()), 0)
	a.save(a.current(), func(in *models.UpdateSongInput) { in.TrackNumber = new(9) })
	check(a.t, "failures of an edit", a.pushOnly().FailureCount, 0)
	check(a.t, "the edit", a.fake.track(*a.current().ICloudID).TrackNumber, 9)
	check(a.t, "uploads in the end", len(a.fake.uploads), 0)
}

// The app only knows the names of songs that the Music app uploaded.
func TestATrackWithOtherAudioIsKept(t *testing.T) {
	// named returns an app with a song that is in the Music app, and a track of that name.
	named := func(t *testing.T) upgradedApp {
		fake := newFakeApple("a")
		a := upgradedApp{syncedApp: newSyncedApp(t, fake), fake: fake}
		a.withoutSyncToApp()
		a.addSong("Mine")
		a.exec(`UPDATE songs SET apple_music_id = 'X'`)
		fake.add(cloudlibrary.TrackItem{Title: "Mine", DurationMS: 1500})
		fake.audio[1] = testFile(t, strangeSong)
		a.id = a.song("Mine").ID
		return a
	}
	const message = "has other audio than the song had here"
	// The song's first file is too short to compare by its sound.
	const unknown = "no earlier file of this song"
	t.Run("found before the upgrade", func(t *testing.T) {
		a := named(t)
		check(t, "failures", a.pushOnly().FailureCount, 0)
		check(t, "the song's track", *a.current().ICloudID, "i.a1")
		a.upgrade(betterSong)
		contains(t, "message", failure(t, a.pushOnly()), unknown)
		a.kept(1)
	})
	// The user undid the upgrade because that was another song, and has that one in iCloud too.
	t.Run("the audio of an upgrade that was undone", func(t *testing.T) {
		a := named(t)
		a.fake.set(func() { a.fake.audio[1] = testFile(t, betterSong) })
		check(t, "failures", a.pushOnly().FailureCount, 0)
		a.upgrade(betterSong)
		a.undo()
		a.upgrade(strangeSong)
		contains(t, "message", failure(t, a.pushOnly()), unknown)
		a.kept(1)
	})
	t.Run("the audio of an upgrade that another one replaced", func(t *testing.T) {
		a := named(t)
		a.fake.set(func() { a.fake.audio[1] = testFile(t, betterSong) })
		check(t, "failures", a.pushOnly().FailureCount, 0)
		a.upgrade(betterSong)
		a.upgrade(strangeSong)
		contains(t, "message", failure(t, a.pushOnly()), unknown)
		a.kept(1)
	})
	// The first push finds the track, and the second one listens to it.
	t.Run("the audio of an upgrade that was in iCloud", func(t *testing.T) {
		a := named(t)
		a.fake.set(func() { a.fake.audio[1] = testFile(t, betterSong) })
		a.upgrade(betterSong)
		check(t, "failures", a.pushOnly().FailureCount, 0)
		check(t, "failures", a.pushOnly().FailureCount, 0)
		a.upgrade(strangeSong)
		check(t, "failures of the replacement", a.pushOnly().FailureCount, 0)
		check(t, "the song's track", *a.current().ICloudID, "i.a2")
		check(t, "deleted", strings.Join(a.fake.removals, " "), "i.a1")
	})
	t.Run("found after the upgrade", func(t *testing.T) {
		a := named(t)
		a.exec(`UPDATE songs SET synced = 1`)
		a.upgrade(betterSong)
		a.save(a.current(), func(in *models.UpdateSongInput) { in.TrackNumber = new(7) })
		contains(t, "message", messages(a.pushOnly())+messages(a.pushOnly()), unknown)
		a.kept(1)
	})
	t.Run("found by the sync to the app", func(t *testing.T) {
		a := named(t)
		a.exec(`UPDATE songs SET synced = 1`)
		a.upgrade(betterSong)
		if err := a.lib.EnableICloudSync(t.Context(), "a", true); err != nil {
			t.Fatal(err)
		}
		a.pull()
		a.pull()
		check(t, "the song's track", *a.current().ICloudID, "i.a1")
		contains(t, "message", failure(t, a.push()), unknown)
		a.withoutSyncToApp()
		a.kept(1)
		check(t, "songs", len(a.songs()), 1)
	})
	t.Run("a known ID", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.exec(`UPDATE replaced_files SET in_icloud = 1`)
		a.upgrade(otherSong)
		a.fake.set(func() { a.fake.audio[1] = testFile(t, strangeSong) })
		contains(t, "message", failure(t, a.push()), message)
		a.withoutSyncToApp()
		a.kept(1)
	})
	t.Run("two songs with one name and length have each other's track", func(t *testing.T) {
		a := named(t)
		a.addSong("Mine")
		one, two := testFile(t, betterSong), testFile(t, strangeSong)
		for i, song := range a.songs() {
			if err := os.WriteFile(filepath.Join(a.staticPath, song.Filepath), [][]byte{one, two}[i], 0o644); err != nil {
				t.Fatal(err)
			}
		}
		a.exec(`UPDATE songs SET apple_music_id = 'X' || id, duration = 10.031`)
		a.fake.edit("i.a1", func(o *cloudlibrary.TrackItem) { o.DurationMS = 10031 })
		a.fake.add(cloudlibrary.TrackItem{Title: "Mine", DurationMS: 10031})
		a.fake.audio[1], a.fake.audio[2] = two, one
		check(t, "failures", a.pushOnly().FailureCount, 0)
		check(t, "the first song's track", *a.songs()[0].ICloudID, "i.a1")
		for _, song := range a.songs() {
			if err := a.lib.ReplaceAudio(t.Context(), song.ID, song.Filepath, "../metadata/testdata/clip.m4a", nil); err != nil {
				t.Fatal(err)
			}
		}
		result := a.pushOnly()
		check(t, "failures after the upgrades", result.FailureCount, 2)
		contains(t, "message", result.Results[0].ErrorMessage, message)
		contains(t, "other message", result.Results[1].ErrorMessage, message)
		a.kept(2)
	})
	// The track is another one by the time that the old one is to be deleted.
	t.Run("since the upload", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.fake.onWrite = func() { a.fake.set(func() { a.fake.audio[1] = testFile(t, strangeSong) }) }
		contains(t, "message", failure(t, a.push()), icloud.ErrInDoubt.Error())
		a.pull()
		a.push()
		check(t, "uploads", len(a.fake.uploads), 1)
		check(t, "deleted", len(a.fake.removals), 0)
		check(t, "the song's track", *a.current().ICloudID, "i.a2")
		check(t, "songs", len(a.songs()), 1)
		check(t, "to push", len(a.unsynced()), 0)
	})
	t.Run("a file that isn't audio", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.fake.set(func() { a.fake.audio[1] = []byte("something else entirely") })
		contains(t, "message", failure(t, a.push()), message)
		a.withoutSyncToApp()
		a.kept(1)
	})
	// Somebody gave iCloud the song's better file already.
	t.Run("the audio that the song has now", func(t *testing.T) {
		for name, theirs := range map[string]string{"same file": otherSong, "converted": "../audio/testdata/mp3-64.mp3"} {
			t.Run(name, func(t *testing.T) {
				a := newUpgradedApp(t)
				if name == "converted" { // Otherwise it sounds like the earlier one too.
					a.undo()
					a.exec(`DELETE FROM earlier_audio`)
					a.upgrade(strangeSong)
					a.exec(`UPDATE replaced_files SET in_icloud = 1`)
				}
				a.upgrade(otherSong)
				a.fake.set(func() { a.fake.audio[1] = testFile(t, theirs) })
				check(t, "failures", a.push().FailureCount, 0)
				a.withoutSyncToApp()
				a.kept(1)
			})
		}
	})
}

// Files that Apple converted can only be compared by their sound, and others by a hash too.
func TestTheEarlierFileIsGone(t *testing.T) {
	setup := func(t *testing.T, theirs string) upgradedApp {
		a := newUpgradedApp(t)
		a.upgrade(otherSong)
		a.push()
		check(t, "uploads", len(a.fake.uploads), 1)
		a.fake.set(func() { a.fake.uploads, a.fake.removals = nil, nil; a.fake.audio[2] = testFile(t, theirs) })
		a.upgrade("../metadata/testdata/clip.m4a")
		if err := a.lib.DeleteReplacedFiles(t.Context()); err != nil {
			t.Fatal(err)
		}
		return a
	}
	t.Run("the hash is enough", func(t *testing.T) {
		a := setup(t, otherSong)
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "uploads", len(a.fake.uploads), 1)
		check(t, "deleted", strings.Join(a.fake.removals, " "), "i.a2")
	})
	t.Run("other tags don't matter", func(t *testing.T) {
		a := setup(t, otherSong)
		path := filepath.Join(t.TempDir(), "a.m4a")
		if err := os.WriteFile(path, a.fake.audio[2], 0o644); err != nil {
			t.Fatal(err)
		}
		if err := metadata.Write(path, metadata.Tags{Title: "Another title"}); err != nil {
			t.Fatal(err)
		}
		a.fake.set(func() { a.fake.audio[2] = testFile(t, path) })
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "deleted", strings.Join(a.fake.removals, " "), "i.a2")
	})
	t.Run("a conversion can't be compared", func(t *testing.T) {
		a := setup(t, "../audio/testdata/mp3-64.mp3")
		contains(t, "message", failure(t, a.push()), "no earlier file of this song")
		a.withoutSyncToApp()
		a.kept(1)
	})
}

// failingReader has trouble with downloads.
type failingReader struct {
	*fakeApple
	err error
}

func (r *failingReader) Download(ctx context.Context, id string, dst io.Writer) (string, error) {
	if r.err != nil {
		return "", r.err
	}
	return r.fakeApple.Download(ctx, id, dst)
}

func TestTheOldTrackCannotBeFetched(t *testing.T) {
	setup := func(t *testing.T, err error) (upgradedApp, *failingReader) {
		a := newUpgradedApp(t)
		reader := &failingReader{a.fake, err}
		a.through(a.fake, reader)
		return a, reader
	}
	t.Run("for a while", func(t *testing.T) {
		a, reader := setup(t, errors.New("offline"))
		for range 2 {
			contains(t, "message", failure(t, a.push()), "couldn't be checked")
		}
		check(t, "uploads", len(a.fake.uploads), 0)
		reader.err = nil
		a.push()
		a.replaced("later", a.old)
	})
	t.Run("no file", func(t *testing.T) {
		a, _ := setup(t, icloud.ErrNoUpload)
		for range 2 {
			contains(t, "message", failure(t, a.push()), "no file for the old version yet")
		}
		a.later(2 * time.Hour)
		contains(t, "later", failure(t, a.push()), "both are kept")
		a.withoutSyncToApp()
		a.kept(1)
	})
	t.Run("no file for a while", func(t *testing.T) {
		a, reader := setup(t, icloud.ErrNoUpload)
		failure(t, a.push())
		reader.err = nil
		a.later(2 * time.Hour)
		a.push()
		a.replaced("later", a.old)
	})
	t.Run("before the deletion", func(t *testing.T) {
		a, reader := setup(t, nil)
		f := &failingApple{fakeApple: a.fake, deleteErr: errors.New("offline")}
		a.through(f, reader)
		failure(t, a.push())
		f.deleteErr, reader.err = nil, errors.New("offline")
		contains(t, "message", failure(t, a.push()), "wasn't deleted yet")
		check(t, "deleted", len(a.fake.removals), 0)
		reader.err = nil
		a.push()
		a.replaced("later", a.old)
	})
}

// Two songs can be linked to one track by their name. Each upgrade then needs a track.
func TestSongsThatShareATrackGetTheirOwn(t *testing.T) {
	fake := newFakeApple("a")
	a := newSyncedApp(t, fake)
	a.withoutSyncToApp()
	fake.add(cloudlibrary.TrackItem{Title: "Mine", DurationMS: 216})
	a.addSong("Mine")
	a.addSong("Mine")
	a.exec(`UPDATE songs SET apple_music_id = 'X' || id`)
	a.pushOnly()
	for i, file := range []string{betterSong, "../metadata/testdata/clip.m4a"} {
		song := a.songs()[i]
		check(t, "track before", *song.ICloudID, "i.a1")
		if err := a.lib.ReplaceAudio(t.Context(), song.ID, song.Filepath, file, nil); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		check(t, "failures", a.pushOnly().FailureCount, 0)
	}
	check(t, "to push", len(a.unsynced()), 0)
	check(t, "uploads", len(fake.uploads), 2)
	// The last one that had it replaced it.
	check(t, "deleted", strings.Join(fake.removals, " "), "i.a1")
	songs := a.songs()
	check(t, "one track", *songs[0].ICloudID == *songs[1].ICloudID, false)
	for _, song := range songs {
		if there := fake.audio[fake.track(*song.ICloudID).CloudID]; !slices.Equal(there, testFile(t, filepath.Join(a.staticPath, song.Filepath))) {
			t.Errorf("song %d has another one's audio", song.ID)
		}
	}
}

// listener runs something after the app listened to the old track for the second time.
type listener struct {
	*fakeApple
	old   string
	then  func()
	heard int
}

func (l *listener) Download(ctx context.Context, id string, dst io.Writer) (string, error) {
	url, err := l.fakeApple.Download(ctx, id, dst)
	if id == l.old {
		if l.heard++; l.heard == 2 {
			l.then()
		}
	}
	return url, err
}

func TestATrackIsSharedAtTheLastMoment(t *testing.T) {
	a := newUpgradedApp(t)
	a.addSong("Same song")
	a.exec(`UPDATE songs SET synced = 1 WHERE id != ?`, a.id)
	a.through(a.fake, &listener{fakeApple: a.fake, old: a.old.UniversalID, then: func() {
		a.exec(`UPDATE songs SET icloud_id = ? WHERE id != ?`, a.old.UniversalID, a.id)
	}})
	check(t, "failures", a.push().FailureCount, 0)
	check(t, "uploads", len(a.fake.uploads), 1)
	check(t, "deleted", len(a.fake.removals), 0)
	check(t, "the other song's track", *a.song("Same song").ICloudID, a.old.UniversalID)
}

// The shared track belongs to another song, and has its audio.
func TestAWronglySharedTrackIsLeftAlone(t *testing.T) {
	a := newUpgradedApp(t)
	a.addSong("Same song")
	a.exec(`UPDATE songs SET icloud_id = ? WHERE id != ?`, a.old.UniversalID, a.id)
	a.fake.set(func() { a.fake.audio[1] = testFile(t, strangeSong) })
	check(t, "failures", a.push().FailureCount, 0)
	check(t, "the song's track", *a.current().ICloudID, "i.a2")
	check(t, "the other song's track", *a.song("Same song").ICloudID, a.old.UniversalID)
	check(t, "deleted", len(a.fake.removals), 0)
}

// The song that shares the track gets other audio too, while the first one is replaced.
func TestBothSongsOfATrackAreUpgraded(t *testing.T) {
	a := newUpgradedApp(t)
	a.withoutSyncToApp()
	a.addSong("Same song")
	other := a.song("Same song")
	a.exec(`UPDATE songs SET synced = 1 WHERE id != ?`, a.id)
	a.fake.onWrite = func() {
		a.exec(`UPDATE songs SET icloud_id = ? WHERE id != ?`, a.old.UniversalID, a.id)
		if err := a.lib.ReplaceAudio(context.Background(), other.ID, other.Filepath, strangeSong, nil); err != nil {
			t.Error(err)
		}
	}
	for range 3 {
		check(t, "failures", a.pushOnly().FailureCount, 0)
	}
	now := a.byID(other.ID)
	if there := a.fake.audio[a.fake.track(*now.ICloudID).CloudID]; !slices.Equal(there, testFile(t, filepath.Join(a.staticPath, now.Filepath))) {
		t.Error("iCloud has the other song's earlier audio")
	}
	check(t, "tracks", len(a.fake.tracks), 2)
	check(t, "to push", len(a.unsynced()), 0)
}

func (a *syncedApp) byID(id int64) models.SongReadable {
	a.t.Helper()
	song, err := a.lib.GetSongReadable(a.t.Context(), id)
	if err != nil || song == nil {
		a.t.Fatalf("song %d is gone: %v", id, err)
	}
	return *song
}

// The uploads of two songs with one name are lost, and only that of the second one arrived.
func TestLostUploadsWithOneNameAreToldApart(t *testing.T) {
	fake := newFakeApple("a")
	a := newSyncedApp(t, fake)
	a.withoutSyncToApp()
	l := &lostRequests{&failingApple{fakeApple: fake}, errors.New("timeout")}
	l.list = l.lag
	a.through(l, fake)
	for i, file := range []string{betterSong, strangeSong} {
		a.addSong("Mine")
		if err := os.WriteFile(filepath.Join(a.staticPath, a.byID(int64(i+1)).Filepath), testFile(t, file), 0o644); err != nil {
			t.Fatal(err)
		}
		a.exec(`UPDATE songs SET duration = 10`)
		if i == 1 {
			l.err, fake.uploadErr = nil, func(uint32) error { return errors.New("reset") }
		}
		a.pushOnly()
	}
	check(t, "tracks", len(fake.tracks), 1)
	l.list, fake.uploadErr = nil, nil
	contains(t, "messages", messages(a.pushOnly()), "has other audio than the song had here")
	a.syncer.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	for range 2 {
		check(t, "failures", a.pushOnly().FailureCount, 0)
	}
	second := fake.track(*a.byID(2).ICloudID)
	if !slices.Equal(fake.audio[second.CloudID], testFile(t, filepath.Join(a.staticPath, a.byID(2).Filepath))) {
		t.Error("the second song has the wrong track")
	}
	check(t, "deleted", len(fake.removals), 0)
}

// The new version of a song isn't linked yet when the push gets to another one with its name.
func TestANewVersionIsNotTakenForAnotherSong(t *testing.T) {
	fake := newFakeApple("a")
	a := newSyncedApp(t, fake)
	a.withoutSyncToApp()
	fake.add(cloudlibrary.TrackItem{Title: "Mine", DurationMS: 216})
	a.addSong("Mine")
	a.exec(`UPDATE songs SET apple_music_id = 'X'`)
	a.pushOnly()
	if err := a.lib.ReplaceAudio(t.Context(), 1, a.byID(1).Filepath, betterSong, nil); err != nil {
		t.Fatal(err)
	}
	a.addSong("Mine")
	if err := os.WriteFile(filepath.Join(a.staticPath, a.byID(2).Filepath), testFile(t, strangeSong), 0o644); err != nil {
		t.Fatal(err)
	}
	a.exec(`UPDATE songs SET apple_music_id = 'Y', duration = 10 WHERE id = 2`)
	fake.noAudio = true
	check(t, "failures", a.pushOnly().FailureCount, 1)
	fake.noAudio = false
	check(t, "later failures", a.pushOnly().FailureCount, 0)
	for id := int64(1); id < 3; id++ {
		if there := fake.audio[fake.track(*a.byID(id).ICloudID).CloudID]; !slices.Equal(there, testFile(t, filepath.Join(a.staticPath, a.byID(id).Filepath))) {
			t.Errorf("song %d has another one's audio", id)
		}
	}
	check(t, "tracks", len(fake.tracks), 2)
}

// Apple's answer to the deletion of the old track is lost, and then the push gets to another song
// with that name.
func TestADeletedTrackIsNotGivenToAnotherSong(t *testing.T) {
	fake := newFakeApple("a")
	a := newSyncedApp(t, fake)
	a.withoutSyncToApp()
	fake.add(cloudlibrary.TrackItem{Title: "Mine", DurationMS: 216})
	a.addSong("Mine")
	a.exec(`UPDATE songs SET apple_music_id = 'X'`)
	a.pushOnly()
	if err := a.lib.ReplaceAudio(t.Context(), 1, a.byID(1).Filepath, betterSong, nil); err != nil {
		t.Fatal(err)
	}
	a.addSong("Mine")
	a.exec(`UPDATE songs SET apple_music_id = 'Y' WHERE id = 2`)
	f := &lostDeletion{fake}
	a.through(f, fake)
	a.pushOnly()
	a.through(fake, fake)
	check(t, "failures", a.pushOnly().FailureCount, 0)
	check(t, "tracks", len(fake.tracks), 2)
	for id := int64(1); id < 3; id++ {
		if fake.track(deref(a.byID(id).ICloudID)).CloudID == 0 {
			t.Errorf("song %d has no track", id)
		}
	}
}

type lostDeletion struct{ *fakeApple }

func (l *lostDeletion) DeleteTracks(ctx context.Context, ids []uint32, mode cloudlibrary.DeleteMode) (uint32, error) {
	l.fakeApple.DeleteTracks(ctx, ids, mode)
	return 0, errors.New("reset")
}

// Without an upgrade, only copies of one song share a track.
func TestTwoRecordingsWithOneNameGetTwoTracks(t *testing.T) {
	for name, file := range map[string]string{"another recording": strangeSong, "a copy": betterSong} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeApple("a")
			a := newSyncedApp(t, fake)
			a.withoutSyncToApp()
			for i, file := range []string{betterSong, file} {
				a.addSong("Mine")
				path := filepath.Join(a.staticPath, a.byID(int64(i+1)).Filepath)
				if err := os.WriteFile(path, testFile(t, file), 0o644); err != nil {
					t.Fatal(err)
				}
				a.exec(`UPDATE songs SET apple_music_id = 'X' || id, duration = 10`)
				check(t, "failures", a.pushOnly().FailureCount, 0)
			}
			songs := a.songs()
			check(t, "one track", *songs[0].ICloudID == *songs[1].ICloudID, file == betterSong)
			check(t, "tracks", len(fake.tracks) == 1, file == betterSong)
		})
	}
}

func TestAnUndoSaysThatICloudMayHaveBoth(t *testing.T) {
	a := newUpgradedApp(t)
	undo := func() bool {
		t.Helper()
		two, err := a.UndoUpgrade(t.Context(), a.id)
		if err != nil {
			t.Fatal(err)
		}
		return two
	}
	check(t, "before the sync", undo(), false)
	a.upgrade(betterSong)
	a.fake.set(func() { a.fake.noAudio = true })
	contains(t, "message", failure(t, a.push()), "isn't done")
	check(t, "between two syncs", undo(), true)
	a.fake.set(func() { a.fake.noAudio = false })
	a.push()
	check(t, "deleted", len(a.fake.removals), 0)
	a.upgrade(otherSong)
	check(t, "failures", a.push().FailureCount, 0)
	check(t, "after a complete one", undo(), false)
}

// A song that is uploaded for the first time after an upgrade has that audio in iCloud.
func TestTheAudioOfTheFirstUploadIsReplaced(t *testing.T) {
	fake := newFakeApple("a")
	a := upgradedApp{syncedApp: newSyncedApp(t, fake), fake: fake}
	a.addSong("Mine")
	a.id = a.song("Mine").ID
	a.upgrade(betterSong)
	check(t, "failures", a.push().FailureCount, 0)
	a.upgrade(strangeSong)
	check(t, "failures of the replacement", a.push().FailureCount, 0)
	check(t, "the song's track", *a.current().ICloudID, "i.a2")
	check(t, "deleted", strings.Join(fake.removals, " "), "i.a1")
}

// A track has one replacement, which was for the first song.
func TestTheOtherSongOfATrackIsNotForgotten(t *testing.T) {
	for name, change := range map[string]func(a upgradedApp){
		"undo":     func(a upgradedApp) { a.undo() },
		"deletion": func(a upgradedApp) { a.must(a.DeleteSong(a.t.Context(), a.id)) },
	} {
		t.Run(name, func(t *testing.T) {
			a := newUpgradedApp(t)
			a.withoutSyncToApp()
			a.addSong("Same song")
			other := a.song("Same song")
			a.exec(`UPDATE songs SET synced = 1, icloud_id = ?`, a.old.UniversalID)
			a.must(a.lib.ReplaceAudio(t.Context(), other.ID, other.Filepath, strangeSong, nil))
			change(a)
			a.pushOnly()
			a.pushOnly()
			now := a.byID(other.ID)
			if there := a.fake.audio[a.fake.track(*now.ICloudID).CloudID]; !slices.Equal(there, testFile(t, filepath.Join(a.staticPath, now.Filepath))) {
				t.Error("iCloud has the other song's earlier audio")
			}
		})
	}
}

func (a *syncedApp) must(err error) {
	a.t.Helper()
	if err != nil {
		a.t.Fatal(err)
	}
}

// Both uploads arrived, but Apple lists the second one first. So each song gets the other's track.
func TestCrossedUploadsAreBothNoticed(t *testing.T) {
	fake := newFakeApple("a")
	a := newSyncedApp(t, fake)
	a.withoutSyncToApp()
	l := &lostRequests{&failingApple{fakeApple: fake}, nil}
	l.list = l.lag
	a.through(l, fake)
	for i, file := range []string{betterSong, strangeSong} {
		a.addSong("Mine")
		a.must(os.WriteFile(filepath.Join(a.staticPath, a.byID(int64(i+1)).Filepath), testFile(t, file), 0o644))
	}
	a.exec(`UPDATE songs SET duration = 10`)
	fake.uploadErr = func(uint32) error { return errors.New("reset") }
	check(t, "failures", a.pushOnly().FailureCount, 2)
	fake.uploadErr = nil
	l.list = func(tracks []cloudlibrary.TrackItem) []cloudlibrary.TrackItem {
		return slices.DeleteFunc(tracks, func(track cloudlibrary.TrackItem) bool { return track.CloudID == 1 })
	}
	const message = "has other audio than the song had here"
	contains(t, "first song", messages(a.pushOnly()), message)
	l.list = nil
	contains(t, "second song", messages(a.pushOnly()), message)
	check(t, "uploads", len(fake.uploads), 2)
	check(t, "deleted", len(fake.removals), 0)
}
