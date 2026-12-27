package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"

	. "leaks-manager/internal/audio/audiotest"
	"leaks-manager/internal/icloud"
)

// These tests are about how certain the app is that a track is the song's, and that a new version
// is complete.

// convertedSong is another encode of betterSong, as if Apple had made it.
const convertedSong = "../audio/testdata/mp3-64.mp3"

// mixed is the song in betterSong, with its vocals at another volume.
func mixed(t *testing.T, vocals float32) []byte {
	song := Mix(Scale(Mix(Beat(1, 10), Scale(Voice(1, 9), vocals), 0.5), 0.7), Bass(1, 10), 0)
	return testFile(t, WAV(t, t.TempDir(), "mix.wav", song))
}

func (a upgradedApp) audioThere(cloudID uint32, data []byte) {
	a.fake.set(func() { a.fake.audio[cloudID] = data })
}

const onlyByName = "in Apple Music by its name"

// The app tells two mixes of a song apart, but not every time. So for a track that it only found by
// its name, the sound is not enough.
func TestATrackFoundByItsNameNeedsTheSameAudio(t *testing.T) {
	// named returns an app with a song that has betterSong and the track that was found by its name.
	named := func(t *testing.T, songs int, audio ...[]byte) upgradedApp {
		fake := newFakeApple("a")
		a := upgradedApp{syncedApp: newSyncedApp(t, fake), fake: fake}
		a.withoutSyncToApp()
		for range songs {
			a.addSong("Mine")
		}
		for _, song := range a.songs() {
			a.must(os.WriteFile(filepath.Join(a.staticPath, song.Filepath), testFile(t, betterSong), 0o644))
		}
		a.exec(`UPDATE songs SET apple_music_id = 'X' || id, duration = 10.031`)
		for i, data := range audio {
			fake.add(cloudlibrary.TrackItem{Title: "Mine", DurationMS: 10_031})
			a.audioThere(uint32(i+1), data)
		}
		a.id = a.songs()[0].ID
		check(t, "failures", a.pushOnly().FailureCount, 0)
		check(t, "the song's track", *a.current().ICloudID, "i.a1")
		return a
	}
	t.Run("the same file", func(t *testing.T) {
		a := named(t, 1, testFile(t, betterSong))
		a.upgrade(strangeSong)
		check(t, "failures", a.pushOnly().FailureCount, 0)
		check(t, "deleted", strings.Join(a.fake.removals, " "), "i.a1")
	})
	t.Run("it only sounds the same", func(t *testing.T) {
		a := named(t, 1, testFile(t, convertedSong))
		a.upgrade(strangeSong)
		contains(t, "message", failure(t, a.pushOnly()), onlyByName)
		a.kept(1)
	})
	// The vocals are a little louder, which is less than what the comparison can hear.
	t.Run("a mix that nobody can tell apart", func(t *testing.T) {
		a := named(t, 1, mixed(t, 1.03))
		a.upgrade(strangeSong)
		contains(t, "message", failure(t, a.pushOnly()), onlyByName)
		a.kept(1)
	})
	t.Run("another mix", func(t *testing.T) {
		a := named(t, 1, mixed(t, 1.6))
		a.upgrade(strangeSong)
		contains(t, "message", failure(t, a.pushOnly()), "has other audio")
		a.kept(1)
	})
	t.Run("two songs have each other's", func(t *testing.T) {
		a := named(t, 2, mixed(t, 1.03), testFile(t, betterSong))
		a.upgrade(strangeSong)
		contains(t, "message", failure(t, a.pushOnly()), onlyByName)
		a.kept(2)
	})
	t.Run("the user replaces it by hand", func(t *testing.T) {
		a := named(t, 1, testFile(t, convertedSong))
		a.must(a.lib.EnableICloudSync(t.Context(), "a", true))
		a.pull()
		a.upgrade(strangeSong)
		contains(t, "message", failure(t, a.push()), onlyByName)
		a.fake.remove("i.a1")
		a.pull()
		check(t, "deleted there", a.current().DeletedInAppleMusic, true)
		a.must(a.UploadSongAgain(t.Context(), a.id))
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "the song's track", *a.current().ICloudID, "i.a2")
		check(t, "to push", len(a.unsynced()), 0)
		check(t, "songs", len(a.songs()), 1)
	})
}

// The app knows these tracks by the ID that Apple gave it. So it is enough if they sound like the song.
func TestACertainTrackCanBeConverted(t *testing.T) {
	uploaded := func(t *testing.T) upgradedApp {
		fake := newFakeApple("a")
		a := upgradedApp{syncedApp: newSyncedApp(t, fake), fake: fake}
		a.addSong("Mine")
		a.id = a.song("Mine").ID
		a.must(a.lib.ReplaceAudio(t.Context(), a.id, a.current().Filepath, betterSong, nil))
		return a
	}
	replaced := func(a upgradedApp, old string) {
		a.t.Helper()
		check(a.t, "failures", a.push().FailureCount, 0)
		check(a.t, "deleted", strings.Join(a.fake.removals, " "), old)
	}
	kept := func(a upgradedApp, message string) {
		a.t.Helper()
		contains(a.t, "message", failure(a.t, a.push()), message)
		check(a.t, "deleted", len(a.fake.removals), 0)
		check(a.t, "failures later", a.push().FailureCount, 0)
	}
	t.Run("an upload", func(t *testing.T) {
		a := uploaded(t)
		a.push()
		a.audioThere(1, testFile(t, convertedSong))
		a.upgrade(strangeSong)
		replaced(a, "i.a1")
	})
	t.Run("an upload that has another mix by now", func(t *testing.T) {
		a := uploaded(t)
		a.push()
		a.audioThere(1, mixed(t, 1.6))
		a.upgrade(strangeSong)
		kept(a, "has other audio")
	})
	t.Run("an upload from before the app noted that", func(t *testing.T) {
		a := uploaded(t)
		a.push()
		a.exec(`DELETE FROM icloud_own_tracks`)
		a.audioThere(1, testFile(t, convertedSong))
		a.upgrade(strangeSong)
		kept(a, onlyByName)
	})
	t.Run("an upload without an answer, which is found by its name", func(t *testing.T) {
		a := uploaded(t)
		a.fake.uploadErr = func(uint32) error { return errors.New("reset") }
		a.push()
		a.fake.uploadErr = nil
		a.push()
		check(t, "the song's track", *a.current().ICloudID, "i.a1")
		a.audioThere(1, testFile(t, convertedSong))
		a.upgrade(strangeSong)
		kept(a, onlyByName)
	})
	t.Run("a song from iCloud", func(t *testing.T) {
		fake := newFakeApple("a")
		fake.add(cloudlibrary.TrackItem{Title: "Song", DurationMS: 10_031})
		fake.audio[1] = testFile(t, betterSong)
		a := upgradedApp{syncedApp: newSyncedApp(t, fake), fake: fake}
		a.id = a.song("Song").ID
		a.audioThere(1, testFile(t, convertedSong))
		a.upgrade(strangeSong)
		replaced(a, "i.a1")
	})
	t.Run("a new version", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.push()
		a.audioThere(2, testFile(t, convertedSong))
		a.upgrade(strangeSong)
		replaced(a, "i.a1 i.a2")
	})
	t.Run("a new version that was found by its details", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.fake.uploadErr = func(id uint32) error {
			a.fake.audio[id] = testFile(t, convertedSong)
			return errors.New("reset")
		}
		a.push()
		a.fake.uploadErr = nil
		replaced(a, "i.a1")
		a.upgrade(strangeSong)
		contains(t, "message", failure(t, a.push()), onlyByName)
		check(t, "deleted", len(a.fake.removals), 1)
	})
	t.Run("the user deletes the new track", func(t *testing.T) {
		a := uploaded(t)
		a.push()
		a.audioThere(1, testFile(t, convertedSong))
		a.upgrade(strangeSong)
		f := &failingApple{fakeApple: a.fake, deleteErr: errors.New("offline")}
		a.through(f, a.fake)
		contains(t, "message", failure(t, a.push()), "offline")
		a.fake.remove("i.a2")
		a.pull()
		check(t, "the song's track", *a.current().ICloudID, "i.a1")
		a.through(a.fake, a.fake)
		replaced(a, "i.a1")
	})
}

type lostRequest struct{ *fakeApple }

func (lostRequest) Upload(context.Context, cloudlibrary.UploadRequest) (*cloudlibrary.UploadResult, error) {
	return nil, errors.New("reset")
}

// Without the file that was sent, the length says nothing about a track.
func TestTheFileThatWasSentIsGone(t *testing.T) {
	// lost returns an app with an upload that got no answer, and then another upgrade.
	lost := func(t *testing.T, cloud func(*fakeApple) icloud.Cloud) (upgradedApp, string) {
		a := newUpgradedApp(t)
		a.withoutSyncToApp()
		a.through(cloud(a.fake), a.fake)
		failure(t, a.pushOnly())
		a.through(a.fake, a.fake)
		sent := a.current().Filepath
		a.upgrade(strangeSong)
		return a, sent
	}
	request := func(f *fakeApple) icloud.Cloud { return lostRequest{f} }
	remove := func(a upgradedApp, sent string) {
		a.t.Helper()
		full, err := a.lib.SongFile(a.t.Context(), sent)
		a.must(errors.Join(err, os.Remove(full)))
	}
	t.Run("the app keeps it", func(t *testing.T) {
		a, sent := lost(t, request)
		a.must(a.lib.DeleteReplacedFiles(t.Context()))
		full, err := a.lib.SongFile(t.Context(), sent)
		if err != nil || full == "" {
			t.Errorf("the file is gone: %v", err)
		}
		files, err := a.lib.ReplacedFiles(t.Context())
		if err != nil || files.Files != 0 {
			t.Errorf("files that can be deleted: %+v, %v", files, err)
		}
	})
	t.Run("a track of the user has the same details and length", func(t *testing.T) {
		a, sent := lost(t, request)
		remove(a, sent)
		theirs := a.old
		theirs.UniversalID, theirs.CloudID, theirs.DurationMS = "", 0, 10_031
		own := a.fake.add(theirs)
		a.audioThere(2, testFile(t, "../metadata/testdata/clip.mp3"))
		for range 2 {
			a.pushOnly()
			a.later(2 * time.Hour)
		}
		check(t, "the user's track", a.fake.track(own).CloudID, 2)
		check(t, "the song's track", *a.current().ICloudID, "i.a3")
		check(t, "deleted", strings.Join(a.fake.removals, " "), a.old.UniversalID)
	})
	broken := func(t *testing.T, there []byte) upgradedApp {
		a := newUpgradedApp(t)
		a.fake.noAudio = true
		failure(t, a.push())
		sent := a.current().Filepath
		a.fake.set(func() { a.fake.noAudio = false; a.fake.audio[2] = there })
		a.upgrade(strangeSong)
		remove(a, sent)
		return a
	}
	t.Run("Apple only changed the tags", func(t *testing.T) {
		data := testFile(t, betterSong)
		a := broken(t, append(data[:len(data):len(data)], append([]byte("TAG"), make([]byte, 125)...)...))
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "deleted", strings.Join(a.fake.removals, " "), "i.a1 i.a2")
	})
	t.Run("Apple converted it", func(t *testing.T) {
		a := broken(t, testFile(t, convertedSong))
		result := messages(a.push())
		contains(t, "message", result, "isn't here any more")
		a.later(2 * time.Hour)
		result = messages(a.push())
		contains(t, "later", result, "isn't here any more")
		if strings.Contains(result, "sound") || strings.Contains(result, "something else") {
			t.Errorf("the app claims to have compared it: %s", result)
		}
		check(t, "deleted", len(a.fake.removals), 0)
	})
}

// A new version that lacks a part never replaces the old one.
func TestADamagedNewVersionKeepsTheOldOne(t *testing.T) {
	song := Mix(Scale(Mix(Beat(1, 10), Voice(1, 9), 0.5), 0.7), Bass(1, 10), 0)
	for name, there := range map[string][]float32{
		"a hole":         append(append(Cut(song, 0, 5), Silence(1)...), Cut(song, 6, 10)...),
		"another ending": append(Cut(song, 0, 8), Beat(9, 2)...),
		"no ending":      append(Cut(song, 0, 9), Silence(1)...),
	} {
		t.Run(name, func(t *testing.T) {
			a := newUpgradedApp(t)
			a.fake.uploadErr = func(id uint32) error {
				a.fake.audio[id] = testFile(t, WAV(t, t.TempDir(), "there.wav", there))
				return nil
			}
			contains(t, "message", failure(t, a.push()), "doesn't sound like")
			check(t, "deleted", len(a.fake.removals), 0)
			check(t, "the song's track", *a.current().ICloudID, a.old.UniversalID)
		})
	}
}

// A song of a few seconds can still be recognized after Apple converted it.
func TestAShortSongIsReplaced(t *testing.T) {
	a := newUpgradedApp(t)
	a.upgrade("../audio/testdata/flac.flac")
	a.fake.uploadErr = func(id uint32) error {
		song := Mix(Scale(Mix(Beat(1, 10), Voice(1, 9), 0.5), 0.7), Bass(1, 10), 0)
		a.fake.audio[id] = testFile(t, WAV(t, t.TempDir(), "there.wav", Scale(Cut(song, 0, 2), 0.9)))
		return nil
	}
	check(t, "failures", a.push().FailureCount, 0)
	check(t, "deleted", strings.Join(a.fake.removals, " "), a.old.UniversalID)
}

// Apple's whole list can be long. But the one right before a deletion is always new.
func TestAReplacementDoesNotLoadTheListTooOften(t *testing.T) {
	fake := newFakeApple("a")
	addSongs(fake, 5)
	a := newSyncedApp(t, fake)
	a.withoutSyncToApp()
	var calls []string
	f := &listCounter{fake, &calls}
	a.through(f, fake)
	for _, song := range a.songs() {
		a.must(a.lib.ReplaceAudio(t.Context(), song.ID, song.Filepath, betterSong, nil))
	}
	check(t, "failures", a.pushOnly().FailureCount, 0)
	check(t, "calls", strings.Join(calls, " "), "list"+strings.Repeat(" upload list list delete list", 5))
}

type listCounter struct {
	*fakeApple
	calls *[]string
}

func (l *listCounter) note(call string) { *l.calls = append(*l.calls, call) }

func (l *listCounter) ListTracks(ctx context.Context) ([]cloudlibrary.TrackItem, uint32, error) {
	l.note("list")
	return l.fakeApple.ListTracks(ctx)
}

func (l *listCounter) Upload(ctx context.Context, r cloudlibrary.UploadRequest) (*cloudlibrary.UploadResult, error) {
	l.note("upload")
	return l.fakeApple.Upload(ctx, r)
}

func (l *listCounter) DeleteTracks(ctx context.Context, ids []uint32, m cloudlibrary.DeleteMode) (uint32, error) {
	l.note("delete")
	return l.fakeApple.DeleteTracks(ctx, ids, m)
}

// This is a known limit, which the README and the app mention: only the app with the upgrade knows
// that the two tracks are one song.
func TestAnotherComputerGetsANewSong(t *testing.T) {
	a := newUpgradedApp(t)
	b := newSyncedApp(t, a.fake)
	before := b.song("Song").ID
	check(t, "failures", a.push().FailureCount, 0)
	b.pull()
	check(t, "songs", strings.Join(b.names(), ", "), "Song")
	check(t, "the same song", b.song("Song").ID == before, false)
	check(t, "its track", *b.song("Song").ICloudID, "i.a2")
}

// Apple takes an upload for the track that it should replace if both say the same. So the new version
// has another title until it is linked.
func TestAppleDoesNotTakeAnUpgradeForTheOldTrack(t *testing.T) {
	t.Run("another title", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.fake.reuse = func(there cloudlibrary.TrackItem, m cloudlibrary.UploadMetadata) bool { return there.Title == m.Title }
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "deleted", strings.Join(a.fake.removals, " "), a.old.UniversalID)
		check(t, "title there", a.fake.track(*a.current().ICloudID).Title, "Song")
		a.pull()
		check(t, "title here", a.current().Name, "Song")
		check(t, "songs", len(a.songs()), 1)
		check(t, "to push", len(a.unsynced()), 0)
	})
	t.Run("Apple does it anyway", func(t *testing.T) {
		a := newUpgradedApp(t)
		a.fake.reuse = func(cloudlibrary.TrackItem, cloudlibrary.UploadMetadata) bool { return true }
		contains(t, "message", failure(t, a.push()), "the old version stays there")
		a.rename("Song", "Renamed")
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "title there", a.fake.track(a.old.UniversalID).Title, "Renamed")
		check(t, "uploads", len(a.fake.uploads), 1)
		check(t, "deleted", len(a.fake.removals), 0)
	})
}

// A development build counted an upgrade as done although Apple still had the old audio.
func TestUpgradesThatAppleIgnoredAreRepeated(t *testing.T) {
	script, err := os.ReadFile("../db/migrations/000011_listen_again.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	a := newUpgradedApp(t)
	a.exec(`DELETE FROM icloud_replacements`)
	a.exec(`UPDATE replaced_files SET in_icloud = 1`)
	a.push()
	check(t, "uploads before", len(a.fake.uploads), 0)
	for range 2 { // The second time, Apple has the right audio.
		a.exec(string(script))
		check(t, "failures", a.push().FailureCount, 0)
		check(t, "uploads", len(a.fake.uploads), 1)
		check(t, "deleted", strings.Join(a.fake.removals, " "), a.old.UniversalID)
		check(t, "to push", len(a.unsynced()), 0)
	}
}
