package app

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"

	"leaks-manager/internal/applemusic"
	"leaks-manager/internal/icloud"
	"leaks-manager/internal/icloudsync"
	"leaks-manager/internal/models"
)

// fakeApple is an iCloud Music Library that both directions of the sync use. It keeps what a
// push sends, and lists it to the next pull.
type fakeApple struct {
	mu       sync.Mutex
	account  string
	revision uint32
	nextID   uint32
	tracks   []cloudlibrary.TrackItem
	changed  map[uint32]uint32 // CloudID to revision
	deleted  map[uint32]uint32

	edits     []cloudlibrary.TrackEdit
	uploads   []cloudlibrary.UploadMetadata
	downloads []string

	listErr   error            // of the list that a push needs
	lookupErr map[string]error // by ID
	omitted   map[string]bool  // left out of a full list by mistake
	allOnly   bool             // answers with the whole library
	onWrite   func()           // runs once, while a push is on its way

	audio     map[uint32][]byte // what was uploaded, by CloudID
	artwork   map[uint32][]byte
	removals  []string              // IDs that the app deleted
	uploadErr func(id uint32) error // after the track is there
	reuse     bool                  // Apple takes an upload for the track with the same title
	noAudio   bool                  // Apple isn't done with the uploads

	artworkErr error
	lag        func() int     // how many looks an upload takes to show up in the lists
	hidden     map[uint32]int // the looks that are left
}

func newFakeApple(account string) *fakeApple {
	return &fakeApple{account: account, revision: 1, changed: map[uint32]uint32{}, deleted: map[uint32]uint32{},
		lookupErr: map[string]error{}, omitted: map[string]bool{}, audio: map[uint32][]byte{}, artwork: map[uint32][]byte{}, hidden: map[uint32]int{}}
}

func (a *fakeApple) add(track cloudlibrary.TrackItem) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.insert(track)
}

func (a *fakeApple) insert(track cloudlibrary.TrackItem) string {
	a.nextID++
	a.revision++
	track.CloudID = a.nextID
	track.UniversalID = fmt.Sprintf("i.%s%d", a.account, a.nextID)
	if track.DurationMS == 0 {
		track.DurationMS = 100
	}
	a.tracks = append(a.tracks, track)
	a.changed[track.CloudID] = a.revision
	return track.UniversalID
}

// edit is the user's edit in Apple Music.
func (a *fakeApple) edit(id string, change func(*cloudlibrary.TrackItem)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.tracks {
		if a.tracks[i].UniversalID == id {
			a.revision++
			change(&a.tracks[i])
			a.changed[a.tracks[i].CloudID] = a.revision
		}
	}
}

func (a *fakeApple) remove(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tracks = slices.DeleteFunc(a.tracks, func(t cloudlibrary.TrackItem) bool {
		if t.UniversalID == id {
			a.revision++
			a.deleted[t.CloudID] = a.revision
		}
		return t.UniversalID == id
	})
}

func (a *fakeApple) track(id string) cloudlibrary.TrackItem {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range a.tracks {
		if t.UniversalID == id {
			return t
		}
	}
	return cloudlibrary.TrackItem{}
}

func (a *fakeApple) set(change func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	change()
}

// What a push uses.

func (a *fakeApple) ListTracks(context.Context) ([]cloudlibrary.TrackItem, uint32, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.look(), a.revision, a.listErr
}

// look returns the tracks that Apple lists by now.
func (a *fakeApple) look() []cloudlibrary.TrackItem {
	for id, looks := range a.hidden {
		if a.hidden[id]--; looks == 0 {
			a.reveal(id)
		}
	}
	return slices.DeleteFunc(slices.Clone(a.tracks), func(t cloudlibrary.TrackItem) bool { _, hidden := a.hidden[t.CloudID]; return hidden })
}

func (a *fakeApple) reveal(id uint32) {
	delete(a.hidden, id)
	a.revision++
	a.changed[id] = a.revision
}

func (a *fakeApple) write() {
	a.mu.Lock()
	run := a.onWrite
	a.onWrite = nil
	a.mu.Unlock()
	if run != nil {
		run()
	}
}

func (a *fakeApple) Upload(_ context.Context, req cloudlibrary.UploadRequest) (*cloudlibrary.UploadResult, error) {
	a.write()
	a.mu.Lock()
	defer a.mu.Unlock()
	m := req.Metadata
	a.uploads = append(a.uploads, m)
	if i := slices.IndexFunc(a.tracks, func(t cloudlibrary.TrackItem) bool { return t.Title == m.Title }); a.reuse && i >= 0 {
		id := a.tracks[i].CloudID
		a.audio[id] = req.Audio
		if a.uploadErr != nil {
			if err := a.uploadErr(id); err != nil {
				return nil, err
			}
		}
		return &cloudlibrary.UploadResult{CloudID: id, UniversalID: a.tracks[i].UniversalID}, nil
	}
	id := a.insert(cloudlibrary.TrackItem{Title: m.Title, Artist: m.Artist, Album: m.Album, AlbumArtist: m.AlbumArtist,
		Genre: m.Genre, Composer: m.Composer, Year: uint16(m.Year), TrackNumber: uint16(m.TrackNumber), TrackCount: uint16(m.TrackCount),
		DiscNumber: uint16(m.DiscNumber), DiscCount: uint16(m.DiscCount), Compilation: m.Compilation, Comment: m.Comment, DurationMS: uint32(m.DurationMS)})
	a.audio[a.nextID], a.artwork[a.nextID] = req.Audio, req.Artwork
	if a.lag != nil {
		a.hidden[a.nextID] = a.lag()
	}
	if a.uploadErr != nil {
		if err := a.uploadErr(a.nextID); err != nil {
			return nil, err
		}
	}
	return &cloudlibrary.UploadResult{CloudID: a.nextID, UniversalID: id}, nil
}

func (a *fakeApple) EditTracks(_ context.Context, edits []cloudlibrary.TrackEdit) (uint32, error) {
	a.write()
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range edits {
		a.edits = append(a.edits, e)
		for i := range a.tracks {
			t := &a.tracks[i]
			if t.CloudID != e.CloudID {
				continue
			}
			patch(&t.Title, e.Title)
			patch(&t.Artist, e.Artist)
			patch(&t.Album, e.Album)
			patch(&t.AlbumArtist, e.AlbumArtist)
			patch(&t.Genre, e.Genre)
			patch(&t.Composer, e.Composer)
			patch(&t.Year, e.Year)
			patch(&t.TrackNumber, e.TrackNumber)
			patch(&t.TrackCount, e.TrackCount)
			patch(&t.Rating, e.Rating)
			a.revision++
			a.changed[t.CloudID] = a.revision
		}
	}
	return a.revision, nil
}

func (a *fakeApple) DeleteTracks(_ context.Context, cloudIDs []uint32, _ cloudlibrary.DeleteMode) (uint32, error) {
	for _, cloudID := range cloudIDs {
		a.mu.Lock()
		i := slices.IndexFunc(a.tracks, func(t cloudlibrary.TrackItem) bool { return t.CloudID == cloudID })
		if i < 0 {
			a.mu.Unlock()
			return 0, errors.New("item: 404")
		}
		id := a.tracks[i].UniversalID
		a.removals = append(a.removals, id)
		a.mu.Unlock()
		a.remove(id)
	}
	return a.revision, nil
}

func patch[T any](field *T, value *T) {
	if value != nil {
		*field = *value
	}
}

// What a pull uses.

func (a *fakeApple) Account() string { return a.account }

func (a *fakeApple) Revision(context.Context) (uint32, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.revision, nil
}

// ListTracksDelta goes through icloud.Remote in the real app, and through Changes here.
func (a *fakeApple) Changes(_ context.Context, since uint32) (models.ICloudChanges, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delta := cloudlibrary.TrackDelta{Revision: a.revision, IsDelta: since != 0 && !a.allOnly}
	listed := a.look()
	delta.Revision = a.revision
	for _, t := range listed {
		if delta.IsDelta && a.changed[t.CloudID] > since || !delta.IsDelta && !a.omitted[t.UniversalID] {
			delta.Tracks = append(delta.Tracks, t)
		}
	}
	for id, revision := range a.deleted {
		if delta.IsDelta && revision > since {
			delta.DeletedIDs = append(delta.DeletedIDs, id)
		}
	}
	return icloud.ToChanges(delta), nil
}

func (a *fakeApple) Lookup(_ context.Context, ids []string, report func(map[string]models.ICloudLookup) error) error {
	found := map[string]models.ICloudLookup{}
	a.mu.Lock()
	for _, id := range ids {
		found[id] = models.ICloudLookup{Kind: models.ICloudNotFound}
		if slices.ContainsFunc(a.tracks, func(t cloudlibrary.TrackItem) bool { return t.UniversalID == id }) {
			found[id] = models.ICloudLookup{Kind: models.ICloudUploaded}
		}
		if err := a.lookupErr[id]; err != nil {
			found[id] = models.ICloudLookup{Err: err}
		}
	}
	a.mu.Unlock()
	return report(found)
}

func (a *fakeApple) Download(_ context.Context, id string, dst io.Writer) (string, error) {
	cloudID := a.track(id).CloudID
	a.mu.Lock()
	a.downloads = append(a.downloads, id)
	song, uploaded := a.audio[cloudID]
	_, fromApp := a.artwork[cloudID]
	noAudio := fromApp && (a.noAudio || !uploaded)
	a.mu.Unlock()
	var err error
	switch {
	case noAudio:
		return "", icloud.ErrNoUpload
	case !uploaded:
		song, err = os.ReadFile("../metadata/testdata/clip.mp3")
	}
	if err == nil {
		_, err = dst.Write(song)
	}
	return "", err
}

func (a *fakeApple) Artwork(context.Context, string) ([]byte, error) { return nil, errors.New("none") }

func (a *fakeApple) TrackArtwork(_ context.Context, id string) ([]byte, error) {
	cloudID := a.track(id).CloudID
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.artwork[cloudID], a.artworkErr
}

// syncedApp is the app with both directions of the sync turned on.
type syncedApp struct {
	*Service
	t        *testing.T
	apple    atomic.Pointer[fakeApple] // of the account that is signed in
	statuses chan models.ICloudSyncStatus
}

func newSyncedApp(t *testing.T, apple *fakeApple) *syncedApp {
	t.Helper()
	a := &syncedApp{Service: newTestService(t), t: t, statuses: make(chan models.ICloudSyncStatus, 10_000)}
	a.apple.Store(apple)
	method := models.UnofficialSDK
	if _, err := a.UpdateSettings(t.Context(), models.UpdateSettingsInput{AppleMusicMethod: &method, ImportToAppleMusic: new(true)}); err != nil {
		t.Fatal(err)
	}
	a.icloudSync.Account = func() (string, error) { return a.apple.Load().account, nil }
	a.icloudSync.Open = func() (icloudsync.Remote, error) { return a.apple.Load(), nil }
	a.icloudSync.Report = func(status models.ICloudSyncStatus) { a.statuses <- status }
	a.syncer.OpenCloud = func(ctx context.Context) (applemusic.CloudLibrary, error) {
		apple := a.apple.Load()
		library, err := icloud.OpenLibrary(ctx, apple.account, apple)
		if err != nil {
			return nil, err
		}
		library.ReadWith(apple)
		return library, nil
	}
	a.syncer.ConfirmDelay = time.Millisecond
	if err := a.lib.EnableICloudSync(t.Context(), apple.account, true); err != nil {
		t.Fatal(err)
	}
	a.icloudSync.Start()
	t.Cleanup(a.icloudSync.Close)
	a.finished()
	return a
}

// finished waits for the end of a run.
func (a *syncedApp) finished() models.ICloudSyncStatus {
	a.t.Helper()
	started := false
	for {
		select {
		case status := <-a.statuses:
			switch status.State {
			case models.ICloudSyncChecking:
				started = true
			case models.ICloudSyncIdle, models.ICloudSyncFailed:
				if started {
					return status
				}
			}
		case <-time.After(20 * time.Second):
			a.t.Fatal("the sync doesn't finish")
		}
	}
}

func (a *syncedApp) pull() models.ICloudSyncStatus {
	a.t.Helper()
	a.icloudSync.Reset(a.t.Context())
	return a.finished()
}

func (a *syncedApp) push() models.SyncResult {
	a.t.Helper()
	result, err := a.SyncSongsToAppleMusic(a.t.Context())
	if err != nil {
		a.t.Fatal(err)
	}
	a.finished() // It goes on after the push.
	return result
}

func (a *syncedApp) songs() []models.SongReadable {
	a.t.Helper()
	songs, err := a.GetSongsReadable(a.t.Context(), 100, 0)
	if err != nil {
		a.t.Fatal(err)
	}
	slices.SortFunc(songs, func(x, y models.SongReadable) int { return strings.Compare(x.Name, y.Name) })
	return songs
}

func (a *syncedApp) song(name string) models.SongReadable {
	a.t.Helper()
	for _, song := range a.songs() {
		if song.Name == name {
			return song
		}
	}
	a.t.Fatalf("no song %q in %+v", name, a.songs())
	return models.SongReadable{}
}

func (a *syncedApp) names() (names []string) {
	a.t.Helper()
	for _, song := range a.songs() {
		names = append(names, song.Name)
	}
	return names
}

// save sends what the song form sends: only what the user changed.
func (a *syncedApp) save(song models.SongReadable, change func(*models.UpdateSongInput)) {
	a.t.Helper()
	in := models.UpdateSongInput{ID: song.ID}
	change(&in)
	if _, err := a.UpdateSong(context.Background(), in); err != nil {
		a.t.Error(err)
	}
}

func (a *syncedApp) rename(from, to string) {
	a.t.Helper()
	a.save(a.song(from), func(in *models.UpdateSongInput) { in.Name = &to })
}

// addSong imports a file as the user does.
func (a *syncedApp) addSong(name string) {
	a.t.Helper()
	data, err := os.ReadFile("../metadata/testdata/clip.mp3")
	if err != nil {
		a.t.Fatal(err)
	}
	drafts, err := a.lib.UploadAndExtractMetadata(a.t.Context(),
		[]models.FileUpload{{Filename: name + ".mp3", Base64Data: base64.StdEncoding.EncodeToString(data)}}, nil)
	if err != nil {
		a.t.Fatal(err)
	}
	drafts.FilesData[0].Metadata.Title = &name
	if _, err := a.lib.CreateSongsWithMetadata(a.t.Context(), models.CreateSongsWithMetadataInput{FilesData: drafts.FilesData}); err != nil {
		a.t.Fatal(err)
	}
}

func (a *syncedApp) unsynced() []int64 {
	a.t.Helper()
	ids, err := a.lib.UnsyncedSongIDs(a.t.Context())
	if err != nil {
		a.t.Fatal(err)
	}
	return ids
}

func check[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s:\n got %+v\nwant %+v", what, got, want)
	}
}

func TestEditsOnBothSidesMeet(t *testing.T) {
	apple := newFakeApple("a")
	september := cloudlibrary.TrackItem{Title: "September", Artist: "Earth, Wind & Fire feat. The Emotions", Album: "Best Of",
		Genre: "Funk", Year: 1978, TrackNumber: 5, TrackCount: 12}
	boxer := cloudlibrary.TrackItem{Title: "The Boxer", Artist: "Simon & Garfunkel", AlbumArtist: "Simon & Garfunkel", Album: "Bridge", TrackNumber: 2, TrackCount: 11}
	first, second := apple.add(september), apple.add(boxer)
	a := newSyncedApp(t, apple)

	a.rename("September", "September (Live)")
	a.rename("The Boxer", "Boxer")
	apple.edit(first, func(t *cloudlibrary.TrackItem) { t.Genre = "Disco" }) // The app hasn't seen this yet.
	want1, want2 := apple.track(first), apple.track(second)
	want1.Title, want2.Title = "September (Live)", "Boxer"

	result := a.push()
	check(t, "updated", result.UpdatedCount, 2)
	check(t, "first track", apple.track(first), want1)
	check(t, "second track", apple.track(second), want2)
	check(t, "genre here", *a.song("September (Live)").Genre, "Disco")
	check(t, "left to push", len(a.unsynced()), 0)

	a.pull()
	edits := len(apple.edits)
	a.push()
	check(t, "edits of a second push", len(apple.edits), edits)
	check(t, "first track after all", apple.track(first), want1)

	// Clearing a field is an edit too.
	a.save(a.song("Boxer"), func(in *models.UpdateSongInput) { in.TrackNumber, in.AlbumName = new(0), new("") })
	a.push()
	want2.Album, want2.TrackNumber = "", 0
	check(t, "cleared", apple.track(second), want2)
	check(t, "uploads", len(apple.uploads), 0)
	check(t, "downloads", len(apple.downloads), 2)
}

func TestAnEditDuringAPushIsPushedLater(t *testing.T) {
	apple := newFakeApple("a")
	id := apple.add(cloudlibrary.TrackItem{Title: "Song", Artist: "Artist"})
	a := newSyncedApp(t, apple)
	a.rename("Song", "One")
	apple.onWrite = func() { a.rename("One", "Two") }
	a.push()
	check(t, "sent", apple.track(id).Title, "One")
	if !slices.Contains(a.unsynced(), a.song("Two").ID) {
		t.Fatal("the second edit is lost")
	}
	a.push()
	check(t, "sent later", apple.track(id).Title, "Two")

	// The same during an upload, whose link is the pull's first news of the song.
	a.addSong("Mine")
	apple.onWrite = func() { a.rename("Mine", "Mine 2") }
	a.push()
	a.pull()
	a.push()
	uploaded := a.song("Mine 2")
	check(t, "uploads", len(apple.uploads), 1)
	check(t, "title after an upload", apple.track(*uploaded.ICloudID).Title, "Mine 2")
	check(t, "songs", len(a.songs()), 2)
}

// The name of a song without an album is also in its single's name. The user can give the song
// an album in Apple Music while the push is busy with the other songs.
func TestAPushDoesNotReplaceAnAlbumWithAMadeUpOne(t *testing.T) {
	for _, singles := range []bool{true, false} {
		for _, syncToApp := range []bool{true, false} {
			t.Run(fmt.Sprint("singles ", singles, ", sync to the app ", syncToApp), func(t *testing.T) {
				apple := newFakeApple("a")
				a := newSyncedApp(t, apple)
				makeSingles := func(on bool) {
					if _, err := a.UpdateSettings(t.Context(), models.UpdateSettingsInput{AutomaticallyMakeSingles: &on}); err != nil {
						t.Fatal(err)
					}
				}
				makeSingles(true)
				a.addSong("One")
				a.addSong("Two")
				a.push()
				makeSingles(singles)
				a.rename("One", "One b")
				a.rename("Two", "Two b")
				if !syncToApp {
					if err := a.lib.EnableICloudSync(t.Context(), "a", false); err != nil {
						t.Fatal(err)
					}
				}
				two := *a.song("Two b").ICloudID
				apple.onWrite = func() { apple.edit(two, func(t *cloudlibrary.TrackItem) { t.Album = "Real album" }) }
				if _, err := a.SyncSongsToAppleMusic(t.Context()); err != nil {
					t.Fatal(err)
				}
				check(t, "album there", apple.track(two).Album, "Real album")
				check(t, "title there", apple.track(two).Title, "Two b")
				want := ""
				if singles {
					want = "One b - Single"
				}
				check(t, "album of the other song", apple.track(*a.song("One b").ICloudID).Album, want)
			})
		}
	}
}

func TestAFailedListStopsThePush(t *testing.T) {
	apple := newFakeApple("a")
	apple.add(cloudlibrary.TrackItem{Title: "Song", Artist: "Artist"})
	a := newSyncedApp(t, apple)
	a.rename("Song", "Mine")
	apple.set(func() { apple.listErr = errors.New("no answer") })
	if _, err := a.SyncSongsToAppleMusic(t.Context()); err == nil {
		t.Error("the push reports no error")
	}
	check(t, "edits", len(apple.edits), 0)
	check(t, "still to push", len(a.unsynced()), 1)
}

func addSongs(apple *fakeApple, n int) (ids []string) {
	for i := range n {
		ids = append(ids, apple.add(cloudlibrary.TrackItem{Title: fmt.Sprintf("Song %02d", i), Artist: "Artist", Album: "Album"}))
	}
	return ids
}

func TestAShortListRemovesNothing(t *testing.T) {
	apple := newFakeApple("a")
	ids := addSongs(apple, 10)
	a := newSyncedApp(t, apple)
	apple.set(func() {
		apple.allOnly = true
		apple.omitted[ids[0]], apple.omitted[ids[1]] = true, true
		apple.lookupErr[ids[1]] = errors.New("no answer")
		apple.revision++
	})
	status := a.pull()
	check(t, "songs", len(a.songs()), 10)
	check(t, "state", status.State, models.ICloudSyncIdle)

	// Without a doubt, they go.
	apple.remove(ids[0])
	apple.remove(ids[1])
	apple.set(func() { clear(apple.lookupErr) })
	a.pull()
	check(t, "songs after a real deletion", len(a.songs()), 9)
	apple.set(func() { apple.allOnly = false })
	apple.remove(ids[2])
	a.pull()
	check(t, "songs after a deletion that Apple lists", len(a.songs()), 8)
}

func TestOneFailedLookupHoldsUpNothing(t *testing.T) {
	apple := newFakeApple("a")
	ids := addSongs(apple, 4)
	apple.lookupErr[ids[0]] = errors.New("no answer")
	a := newSyncedApp(t, apple)
	check(t, "songs", strings.Join(a.names(), ","), "Song 01,Song 02,Song 03")
}

func TestATrackWithoutAnIDArrivesLater(t *testing.T) {
	apple := newFakeApple("a")
	addSongs(apple, 2)
	apple.tracks[1].UniversalID = ""
	a := newSyncedApp(t, apple)
	check(t, "songs", len(a.songs()), 1)
	apple.set(func() { apple.tracks[1].UniversalID = "i.late" })           // without a new revision
	if err := a.lib.EnableICloudSync(t.Context(), "a", true); err != nil { // makes everything due
		t.Fatal(err)
	}
	a.pull()
	check(t, "songs later", len(a.songs()), 2)
}

func TestTheSameSongsUnderNewIDs(t *testing.T) {
	apple := newFakeApple("a")
	apple.add(cloudlibrary.TrackItem{Title: "The Boxer", Artist: "Simon & Garfunkel"})
	ids := append([]string{"i.a1"}, addSongs(apple, 5)...)
	a := newSyncedApp(t, apple)
	check(t, "downloads", len(apple.downloads), 6)

	// Another account with the same songs.
	other := newFakeApple("b")
	other.add(cloudlibrary.TrackItem{Title: "The Boxer", Artist: "Simon & Garfunkel"})
	otherIDs := append([]string{"i.b1"}, addSongs(other, 5)...)
	a.apple.Store(other)
	if err := a.lib.EnableICloudSync(t.Context(), "b", true); err != nil {
		t.Fatal(err)
	}
	a.pull()
	check(t, "songs", len(a.songs()), 6)
	check(t, "downloads from the other account", len(other.downloads), 0)
	a.rename("Song 03", "Song B")
	a.push()
	check(t, "title in the other account", other.track(otherIDs[4]).Title, "Song B")
	check(t, "title in the first account", apple.track(ids[4]).Title, "Song 03")

	// Back in the first one, every song still has its own track.
	a.apple.Store(apple)
	a.pull()
	check(t, "songs", len(a.songs()), 6)
	a.rename("Song 02", "Song A")
	a.push()
	check(t, "title in the first account", apple.track(ids[3]).Title, "Song A")
	check(t, "title in the other account", other.track(otherIDs[3]).Title, "Song 02")

	// The user deletes everything and uploads it again.
	for _, id := range ids {
		apple.remove(id)
	}
	apple.add(cloudlibrary.TrackItem{Title: "The Boxer", Artist: "Simon & Garfunkel"})
	for _, title := range []string{"Song 00", "Song 01", "Song A", "Song B", "Song 04"} {
		apple.add(cloudlibrary.TrackItem{Title: title, Artist: "Artist", Album: "Album"})
	}
	a.pull()
	check(t, "songs", len(a.songs()), 6)
	check(t, "downloads", len(apple.downloads), 6)
	check(t, "uploads", len(apple.uploads)+len(other.uploads), 0)
}

func TestASongDeletedInAppleMusicIsNotUploadedAgain(t *testing.T) {
	apple := newFakeApple("a")
	apple.add(cloudlibrary.TrackItem{Title: "Other", Artist: "Someone"})
	a := newSyncedApp(t, apple)
	a.addSong("Mine")
	a.push()
	id := *a.song("Mine").ICloudID
	a.pull()
	apple.remove(id)
	a.pull()
	check(t, "deleted in Apple Music", a.song("Mine").DeletedInAppleMusic, true)

	a.rename("Mine", "Mine too")
	check(t, "unsynced", len(a.unsynced()), 0)
	a.push()
	check(t, "uploads", len(apple.uploads), 1)

	if err := a.UploadSongAgain(t.Context(), a.song("Mine too").ID); err != nil {
		t.Fatal(err)
	}
	check(t, "marked after the user asked", a.song("Mine too").DeletedInAppleMusic, false)
	a.push()
	a.pull()
	check(t, "uploads after the user asked", len(apple.uploads), 2)
	check(t, "songs", len(a.songs()), 2)

	// A push can be the first to find out.
	a.rename("Mine too", "Mine again")
	apple.remove(*a.song("Mine again").ICloudID)
	check(t, "failures", a.push().FailureCount, 1)
	check(t, "uploads after the push", len(apple.uploads), 2)
	check(t, "deleted in Apple Music", a.song("Mine again").DeletedInAppleMusic, true)
}

// The song form is open while the sync changes the song.
func TestAFormThatWasOpenDuringAPull(t *testing.T) {
	apple := newFakeApple("a")
	id := apple.add(cloudlibrary.TrackItem{Title: "Song", Artist: "Artist", Album: "Album", TrackNumber: 1})
	a := newSyncedApp(t, apple)
	opened := a.song("Song")
	apple.edit(id, func(t *cloudlibrary.TrackItem) { t.Artist, t.Album, t.TrackNumber = "Better Artist", "Better Album", 7 })
	a.pull()
	a.save(opened, func(in *models.UpdateSongInput) { in.Name = new("New title") })
	a.push()
	got := apple.track(id)
	check(t, "title", got.Title, "New title")
	check(t, "artist", got.Artist, "Better Artist")
	check(t, "album", got.Album, "Better Album")
	check(t, "track number", got.TrackNumber, 7)
}

// lostAnswers uploads songs, but never says so.
type lostAnswers struct{ *fakeApple }

func (a lostAnswers) Upload(ctx context.Context, req cloudlibrary.UploadRequest) (*cloudlibrary.UploadResult, error) {
	if _, err := a.fakeApple.Upload(ctx, req); err != nil {
		return nil, err
	}
	return nil, errors.New("connection reset")
}

func TestAnUploadWithoutAnAnswerIsNotRepeated(t *testing.T) {
	for name, enabled := range map[string]bool{"sync on": true, "sync off": false} {
		t.Run(name, func(t *testing.T) {
			apple := newFakeApple("a")
			a := newSyncedApp(t, apple)
			account := "a"
			if !enabled {
				account = "never synced"
			}
			open := func(cloud icloud.Cloud) {
				a.syncer.OpenCloud = func(ctx context.Context) (applemusic.CloudLibrary, error) {
					return icloud.OpenLibrary(ctx, account, cloud)
				}
			}
			a.addSong("Mine")
			apple.account = account
			open(lostAnswers{apple})
			if _, err := a.SyncSongsToAppleMusic(t.Context()); err != nil {
				t.Fatal(err)
			}
			check(t, "songs", len(a.songs()), 1)
			a.save(a.song("Mine"), func(in *models.UpdateSongInput) { in.Name, in.TrackNumber = new("Mine 2"), new(4) })
			open(apple)
			if _, err := a.SyncSongsToAppleMusic(t.Context()); err != nil {
				t.Fatal(err)
			}
			check(t, "uploads", len(apple.uploads), 1)
			check(t, "title", apple.tracks[0].Title, "Mine 2")
			check(t, "track number", apple.tracks[0].TrackNumber, 4)
			check(t, "songs after all", len(a.songs()), 1)
			check(t, "unsynced", len(a.unsynced()), 0)
		})
	}
}

// The file has no track number without an album, but Apple gets it.
func TestTheTrackNumberOfASongWithoutAnAlbum(t *testing.T) {
	apple := newFakeApple("a")
	a := newSyncedApp(t, apple)
	a.addSong("Mine")
	a.save(a.song("Mine"), func(in *models.UpdateSongInput) { in.TrackNumber = new(5) })
	a.push()
	a.save(a.song("Mine"), func(in *models.UpdateSongInput) {
		in.AlbumName, in.ArtistIDs = new("Album"), []int64{a.artist("Artist")}
	})
	a.push()
	check(t, "album", apple.tracks[0].Album, "Album")
	check(t, "track number", apple.tracks[0].TrackNumber, 5)
	check(t, "unsynced", len(a.unsynced()), 0)
}

func (a *syncedApp) artist(name string) int64 {
	a.t.Helper()
	artist, err := a.CreateArtist(a.t.Context(), models.CreateArtistInput{Name: name})
	if err != nil {
		a.t.Fatal(err)
	}
	return artist.ID
}

func TestDeletedInAppleMusicBeforeTheSyncWasOn(t *testing.T) {
	a := newSyncedApp(t, newFakeApple("a"))
	a.addSong("Mine")
	other := newFakeApple("b") // never had the sync on
	a.apple.Store(other)
	if _, err := a.SyncSongsToAppleMusic(t.Context()); err != nil {
		t.Fatal(err)
	}
	for status := range a.statuses { // Otherwise the pull below could take this run for its own.
		if status.State == models.ICloudSyncOff {
			break
		}
	}
	other.remove(*a.song("Mine").ICloudID)
	other.add(cloudlibrary.TrackItem{Title: "Else", Artist: "X"})
	if err := a.lib.EnableICloudSync(t.Context(), "b", true); err != nil {
		t.Fatal(err)
	}
	a.pull()
	a.rename("Mine", "Mine 2")
	a.push()
	check(t, "uploads", len(other.uploads), 1)
	check(t, "deleted in Apple Music", a.song("Mine 2").DeletedInAppleMusic, true)
}
