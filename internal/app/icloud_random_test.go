package app

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"

	"leaks-manager/internal/applemusic"
	"leaks-manager/internal/audio"
	"leaks-manager/internal/icloud"
	"leaks-manager/internal/icloudsync"
	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
)

var (
	randomSeed  = flag.Uint64("icloud.seed", 1, "the first seed of TestRandomSync")
	randomSeeds = flag.Uint64("icloud.seeds", 20, "how many seeds TestRandomSync runs")
)

// unreliableApple loses requests, or only the answers to uploads. The lost answer to an edit is a
// known limit: if the user undoes the edit before the next sync, it comes back.
type unreliableApple struct {
	*fakeApple
	failure func() string // "", "request" or "answer"
	onList  func()        // runs once, after a pull got its list

	onDelete func(cloudIDs []uint32)  // before each deletion
	sending  []cloudlibrary.TrackEdit // on their way to Apple
	answered map[string]bool          // the tracks whose upload got an answer
}

// overtaken reports whether the app is just sending this field of a track. An edit of the user that
// Apple gets a moment earlier is overwritten then, and nobody can notice that.
func (a *unreliableApple) overtaken(id string, field randomField) bool {
	cloudID := a.track(id).CloudID
	return slices.ContainsFunc(a.sending, func(e cloudlibrary.TrackEdit) bool {
		return e.CloudID == cloudID && map[string]bool{"title": e.Title != nil, "artist": e.Artist != nil, "album": e.Album != nil,
			"track": e.TrackNumber != nil, "composer": e.Composer != nil, "genre": e.Genre != nil, "year": e.Year != nil,
			"albumArtist": e.AlbumArtist != nil}[field.name]
	})
}

var errNoAnswer = errors.New("no answer")

func (a *unreliableApple) EditTracks(ctx context.Context, edits []cloudlibrary.TrackEdit) (uint32, error) {
	if a.failure() != "" {
		return 0, errNoAnswer
	}
	a.sending = edits
	defer func() { a.sending = nil }()
	return a.fakeApple.EditTracks(ctx, edits)
}

func (a *unreliableApple) Upload(ctx context.Context, req cloudlibrary.UploadRequest) (*cloudlibrary.UploadResult, error) {
	failure := a.failure()
	if failure == "request" {
		return nil, errNoAnswer
	}
	result, err := a.fakeApple.Upload(ctx, req)
	if failure == "answer" {
		return nil, errNoAnswer
	}
	if err == nil {
		a.answered[result.UniversalID] = true
	}
	return result, err
}

func (a *unreliableApple) DeleteTracks(ctx context.Context, ids []uint32, mode cloudlibrary.DeleteMode) (uint32, error) {
	a.onDelete(ids)
	failure := a.failure()
	if failure == "request" {
		return 0, errNoAnswer
	}
	revision, err := a.fakeApple.DeleteTracks(ctx, ids, mode)
	if failure == "answer" {
		return 0, errNoAnswer
	}
	return revision, err
}

func (a *unreliableApple) Changes(ctx context.Context, since uint32) (models.ICloudChanges, error) {
	if a.failure() != "" {
		return models.ICloudChanges{}, errNoAnswer
	}
	changes, err := a.fakeApple.Changes(ctx, since)
	if run := a.onList; run != nil {
		a.onList = nil
		run()
	}
	return changes, err
}

func (a *unreliableApple) Download(ctx context.Context, id string, dst io.Writer) (string, error) {
	if a.failure() != "" {
		return "", errNoAnswer
	}
	return a.fakeApple.Download(ctx, id, dst)
}

// randomField is a field that both sides can edit.
type randomField struct {
	name string
	// here fills in the song form, which lacks some fields. there changes the track.
	here  func(r *randomRun, in *models.UpdateSongInput, value string)
	there func(t *cloudlibrary.TrackItem, value string)
	read  func(t cloudlibrary.TrackItem) string
}

func number(value string) (n uint16) { fmt.Sscan(value, &n); return n }

func digits(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprint(n)
}

var randomFields = []randomField{
	{"title", func(r *randomRun, in *models.UpdateSongInput, v string) { in.Name = &v },
		func(t *cloudlibrary.TrackItem, v string) { t.Title = v }, func(t cloudlibrary.TrackItem) string { return t.Title }},
	{"artist", func(r *randomRun, in *models.UpdateSongInput, v string) { in.ArtistIDs = r.artists(v) },
		func(t *cloudlibrary.TrackItem, v string) { t.Artist = v }, func(t cloudlibrary.TrackItem) string { return t.Artist }},
	{"album", func(r *randomRun, in *models.UpdateSongInput, v string) { in.AlbumName = &v },
		func(t *cloudlibrary.TrackItem, v string) { t.Album = v }, func(t cloudlibrary.TrackItem) string { return t.Album }},
	{"track", func(r *randomRun, in *models.UpdateSongInput, v string) { in.TrackNumber = new(int(number(v))) },
		func(t *cloudlibrary.TrackItem, v string) { t.TrackNumber = number(v) }, func(t cloudlibrary.TrackItem) string { return digits(int(t.TrackNumber)) }},
	{"composer", func(r *randomRun, in *models.UpdateSongInput, v string) { in.ProducerIDs = r.producers(v) },
		func(t *cloudlibrary.TrackItem, v string) { t.Composer = v }, func(t cloudlibrary.TrackItem) string { return t.Composer }},
	{"genre", nil, func(t *cloudlibrary.TrackItem, v string) { t.Genre = v }, func(t cloudlibrary.TrackItem) string { return t.Genre }},
	{"year", nil, func(t *cloudlibrary.TrackItem, v string) { t.Year = number(v) }, func(t cloudlibrary.TrackItem) string { return digits(int(t.Year)) }},
	{"albumArtist", nil, func(t *cloudlibrary.TrackItem, v string) { t.AlbumArtist = v }, func(t cloudlibrary.TrackItem) string { return t.AlbumArtist }},
}

type fieldKey struct {
	songID int64
	field  string
}

// shownSong is a song as the app shows it.
type shownSong struct {
	models.SongReadable
	values map[string]string // by the names of randomFields
}

type randomRun struct {
	*syncedApp
	*rand.Rand
	apple     *unreliableApple
	calm      bool // no failures
	replaces  bool // Most steps are about songs that got other audio.
	strangers bool // Most steps are about strange songs.
	next      int
	accounts  int
	log       []string
	told      map[string]bool             // the tracks that were kept once, which the user was told then
	forgotten map[int64]bool              // songs with edits that can be lost or not
	before    map[int64]map[string]string // the values at the last moment that all was synced
	// The last edit of a field since then.
	here, there  map[fieldKey]string
	albums       map[int64]models.Album // what a song's album has that Apple doesn't know, while that has to stay
	artistIDs    map[string]int64
	producerIDs  map[string]int64
	added        int             // songs that the user added here
	swaps        int             // how often a song got other audio, or lost the new track that had it
	strays       map[string]bool // the hashes of files whose track may stay without a song, because the user changed their mind
	clock        time.Duration
	present      map[int64]bool     // the songs after the last step
	removed      map[int64]bool     // the songs that the user deleted here
	arrived      int                // songs that were new in iCloud since the last settle
	editedNew    map[int64]fieldKey // the edits of new versions that aren't confirmed
	broken       []string           // rules that were broken in between
	ownSongs     map[int64]bool     // the songs that the user added here
	deletedHere  map[string]bool    // by track
	deletedThere map[int64]bool     // whether the song has to stay here
	gone         map[int64]bool     // deleted there, and still here

	// Songs whose tracks can have any audio, see addStrangers. Their details aren't checked.
	strange       map[int64]bool
	strangeTracks map[string]bool
	unseen        map[int64]bool            // strange songs that nothing was pushed of yet
	original      map[int64]string          // the audio that a strange song came with
	had           map[int64]map[string]bool // all the audio that a song ever had here
	untold        map[int64]string          // the latest audio of a song, if it is new and no push began since. It never was the song's in iCloud.
	hashes        map[string]string         // from the hash of a file to that of its audio

	// For the rule that a track that was only found by its name is never replaced because of its sound.
	seen      map[int64]bool  // songs
	importOf  map[string]bool // the tracks that the sync made a song from
	uploadsOf map[string]bool // unreliableApple.answered of all accounts
}

func (r *randomRun) note(format string, args ...any) {
	r.log = append(r.log, fmt.Sprintf(format, args...))
}

func (r *randomRun) must(err error) {
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *randomRun) artists(credit string) (ids []int64) {
	for _, name := range strings.Split(credit, " & ") {
		if r.artistIDs[name] == 0 {
			for _, a := range r.data().Artists {
				r.artistIDs[a.Name] = a.ID
			}
		}
		if r.artistIDs[name] == 0 {
			r.artistIDs[name] = r.artist(name)
		}
		ids = append(ids, r.artistIDs[name])
	}
	return ids
}

func (r *randomRun) producers(name string) []int64 {
	if name == "" {
		return []int64{}
	}
	return []int64{r.producerIDs[name]}
}

func (r *randomRun) data() models.InitialData {
	data, err := r.GetInitialData(context.Background())
	r.must(err)
	return data
}

// value makes up an edit. Few albums and artists, so that songs share them.
func (r *randomRun) value(field string) string {
	r.next++
	switch field {
	case "title":
		return fmt.Sprintf("Title %d", r.next)
	case "track", "year":
		return digits(r.IntN(4) * (1000 + r.next))
	case "artist":
		return []string{fmt.Sprintf("Artist %d", r.IntN(4)), fmt.Sprintf("Artist %d & Guest %d", r.IntN(4), r.IntN(3))}[r.IntN(2)]
	case "albumArtist":
		return fmt.Sprintf("Artist %d", r.IntN(4))
	case "composer":
		return []string{"", fmt.Sprintf("Producer %d", r.IntN(8))}[min(1, r.IntN(4))]
	case "genre":
		return []string{"", fmt.Sprintf("Genre %d", r.next)}[min(1, r.IntN(4))]
	}
	return []string{"", fmt.Sprintf("Album %d", r.IntN(4)), fmt.Sprintf("New album %d", r.next)}[min(r.IntN(6), 2)]
}

func (r *randomRun) pick() (models.SongReadable, bool) { return r.pickOne(false) }

func (r *randomRun) pickOne(strange bool) (models.SongReadable, bool) {
	songs := slices.DeleteFunc(r.songs(), func(s models.SongReadable) bool { return r.isStrange(s) != strange })
	if len(songs) == 0 {
		return models.SongReadable{}, false
	}
	return songs[r.IntN(len(songs))], true
}

// edited runs an edit in the app, and notes everything that the user sees change.
func (r *randomRun) edited(edit func()) {
	before := r.shown()
	edit()
	unsynced := r.edits()
	for id, song := range r.shown() {
		for field, value := range song.values {
			if old, ok := before[id]; ok && old.values[field] != value {
				r.here[fieldKey{id, field}] = value
			}
		}
		if _, deleted := r.deletedThere[id]; deleted && slices.Contains(unsynced, id) {
			r.deletedThere[id] = true // An edit that Apple can't have.
		}
		if _, known := r.albums[id]; known {
			if song.Album == nil || before[id].Album == nil || song.Album.ID != before[id].Album.ID {
				delete(r.albums, id)
			} else {
				r.albums[id] = *song.Album
			}
		}
	}
}

func (r *randomRun) editHere(when string) {
	song, ok := r.pick()
	if !ok {
		return
	}
	if song.Album != nil && r.IntN(3) == 0 {
		r.editAlbumHere(when, *song.Album)
		return
	}
	r.editSongHere(when, song)
}

// editSongHere saves the song form. The song can have changed since it was opened.
func (r *randomRun) editSongHere(when string, opened models.SongReadable) {
	field := randomFields[[]int{0, 1, 2, 2, 2, 3, 4}[r.IntN(7)]]
	if field.name == "track" && opened.Album == nil {
		return // The form doesn't let you.
	}
	value := r.value(field.name)
	r.note("%shere: %s of song %d becomes %q", when, field.name, opened.ID, value)
	r.edited(func() { r.save(opened, func(in *models.UpdateSongInput) { field.here(r, in, value) }) })
}

func (r *randomRun) editAlbumHere(when string, album models.Album) {
	r.next++
	for key, name := range r.there {
		if key.field == "album" && name == album.Name {
			delete(r.albums, key.songID) // It may be on its way to this album, and then has its values.
		}
	}
	in := models.UpdateAlbumInput{ID: album.ID}
	switch r.IntN(4) {
	case 0:
		in.Name = new(fmt.Sprintf("Renamed album %d", r.next))
		r.note("%shere: album %q becomes %q", when, album.Name, *in.Name)
	case 1:
		in.Genre = new(r.value("genre"))
		r.note("%shere: genre of album %q becomes %q", when, album.Name, *in.Genre)
	case 2:
		in.Year = new(int(number(r.value("year"))))
		r.note("%shere: year of album %q becomes %d", when, album.Name, *in.Year)
	default:
		r.note("%shere: artwork for album %q", when, album.Name)
		r.edited(func() { r.must(r.UploadAlbumArt(context.Background(), album.ID, "cover.png", r.cover())) })
		return
	}
	r.edited(func() { r.must(r.UpdateAlbum(context.Background(), in)) })
}

func (r *randomRun) cover() string {
	data, err := os.ReadFile("../metadata/testdata/cover.png")
	r.must(err)
	return base64.StdEncoding.EncodeToString(data)
}

func (r *randomRun) editThere(when string) {
	song, ok := r.pick()
	if !ok || song.ICloudID == nil || r.apple.track(*song.ICloudID).CloudID == 0 {
		return
	}
	songs := []models.SongReadable{song}
	field := randomFields[[]int{0, 1, 2, 2, 2, 3, 4, 5, 6, 7}[r.IntN(10)]]
	if song.Album != nil && r.IntN(5) == 0 { // a whole album at once
		field, songs = randomFields[2], nil
		for _, other := range r.songs() {
			if other.Album != nil && other.Album.ID == song.Album.ID && other.ICloudID != nil && r.apple.track(*other.ICloudID).CloudID != 0 {
				songs = append(songs, other)
			}
		}
	}
	value := r.value(field.name)
	for _, song := range songs {
		if r.editedNew[song.ID] == (fieldKey{song.ID, field.name}) {
			continue // The edit of the new track wins.
		}
		if r.apple.overtaken(*song.ICloudID, field) {
			continue
		}
		r.note("%sthere: %s of song %d becomes %q", when, field.name, song.ID, value)
		r.there[fieldKey{song.ID, field.name}] = value
		r.apple.edit(*song.ICloudID, func(t *cloudlibrary.TrackItem) { field.there(t, value) })
		if field.name == "albumArtist" || field.name == "album" && !strings.HasPrefix(value, "New album") {
			delete(r.albums, song.ID) // It can move to an album that is here already.
		}
	}
}

func (r *randomRun) step() {
	if r.strangers && r.IntN(3) > 0 {
		switch r.IntN(5) {
		case 0:
			r.addStrangers()
		case 3:
			r.convert()
		case 1, 2:
			if song, ok := r.pickOne(true); ok && r.IntN(5) > 0 {
				r.swapSong("", song)
			} else if ok {
				r.note("strange song %d is renamed", song.ID)
				r.next++
				r.save(song, func(in *models.UpdateSongInput) { in.Name = new(fmt.Sprintf("Strange title %d", r.next)) })
			}
		default:
			r.note("push")
			r.push()
		}
		return
	}
	n := r.IntN(124)
	if r.replaces && r.IntN(3) > 0 {
		n = []int{100, 71, 71, 71, 112, 112, 112, 33, 0, 58, 120}[r.IntN(11)]
	}
	switch {
	case n >= 120:
		r.wait()
	case n >= 112:
		r.touchVersions()
	case n >= 100:
		r.swap("")
	case n < 33:
		r.editHere("")
	case n < 58:
		r.editThere("")
	case n < 68:
		r.note("pull")
		if r.IntN(3) == 0 {
			r.apple.onList = func() { r.editThere("during the pull, ") }
		}
		r.pull()
	case n < 71:
		if song, ok := r.pick(); ok {
			r.note("pull while the form of song %d is open", song.ID)
			r.editThere("")
			r.pull()
			if _, ok := r.shown()[song.ID]; ok {
				r.editSongHere("", song)
			}
		}
	case n < 84:
		if r.IntN(2) == 0 {
			r.apple.set(func() {
				r.apple.onWrite = func() {
					r.editHere("during the push, ")
					r.editThere("during the push, ")
					if r.IntN(4) == 0 {
						r.swap("during the push, ")
					}
				}
			})
		}
		r.note("push")
		r.push()
	case n < 87:
		r.note("restart")
		r.restart()
	case n < 89:
		on := r.IntN(2) == 0
		r.note("singles: %v", on)
		_, err := r.UpdateSettings(r.t.Context(), models.UpdateSettingsInput{AutomaticallyMakeSingles: &on})
		r.must(err)
	case n < 91:
		r.note("push with the sync off")
		r.must(r.lib.EnableICloudSync(r.t.Context(), "a", false))
		r.forgetStatuses()
		clear(r.untold)
		r.seeImports()
		_, err := r.SyncSongsToAppleMusic(r.t.Context())
		r.must(err)
		for status := range r.statuses { // Otherwise two runs follow, and pull waits for only one.
			if status.State == models.ICloudSyncOff {
				break
			}
		}
		r.must(r.lib.EnableICloudSync(r.t.Context(), "a", true))
		r.pull()
	case n < 94:
		title, artist := r.value("title"), "Artist 0"
		if twin, ok := r.pick(); ok && r.IntN(3) == 0 {
			title, artist = twin.Name, strings.ReplaceAll(twin.Artist, ", ", " & ")
		}
		r.note("new here: %s by %s", title, artist)
		before := r.shown()
		r.addSong(title)
		for id, song := range r.shown() {
			if _, ok := before[id]; !ok {
				r.save(song.SongReadable, func(in *models.UpdateSongInput) { in.ArtistIDs = r.artists(artist) })
				r.ownSongs[id] = true
			}
		}
		r.added++
	case n < 97:
		title := r.value("title")
		r.note("new there: %s", title)
		r.arrived++
		r.apple.add(cloudlibrary.TrackItem{Title: title, Artist: r.value("artist"), Album: r.value("album"), Genre: r.value("genre")})
	case n < 98 && r.IntN(3) > 0:
		// One at a time, because many at once are a suspicion.
		if song, ok := r.pick(); ok && song.ICloudID != nil && len(r.deletedThere) == 0 && r.apple.track(*song.ICloudID).CloudID != 0 {
			r.deleteThere(song)
		}
	case n < 98:
		if song, ok := r.pick(); ok && song.ICloudID != nil {
			r.note("song %d deleted here", song.ID)
			r.deletedHere[*song.ICloudID] = true
			r.abandon(song.ID, r.open(song.ID))
			for _, o := range r.open(song.ID) {
				r.deletedHere[o.OldID] = true
			}
			r.removed[song.ID] = true
			delete(r.before, song.ID)
			delete(r.deletedThere, song.ID)
			delete(r.albums, song.ID)
			r.must(r.DeleteSong(r.t.Context(), song.ID))
		}
	default:
		// Apple's answer with the whole library lacks a song.
		if song, ok := r.pick(); ok && song.ICloudID != nil {
			r.note("song %d omitted", song.ID)
			r.apple.set(func() { r.apple.allOnly, r.apple.omitted[*song.ICloudID] = true, true; r.apple.revision++ })
			r.pull()
			r.apple.set(func() { r.apple.allOnly = false; clear(r.apple.omitted) })
		}
	}
}

// edits are the songs that Apple doesn't have as they are here. If only the old version is left
// to delete, it does.
func (r *randomRun) edits() []int64 {
	conn, _, err := openLibrary()
	r.must(err)
	defer conn.Close()
	return slices.DeleteFunc(r.unsynced(), func(id int64) bool {
		open, err := r.lib.ICloudReplacements(context.Background(), r.apple.account, id)
		r.must(err)
		var synced bool
		r.must(conn.QueryRow(`SELECT synced = 1 FROM songs WHERE id = ?`, id).Scan(&synced))
		return synced && !slices.ContainsFunc(open, func(o models.ICloudReplacement) bool { return o.State != models.ReplacementLinked })
	})
}

func (r *randomRun) open(songID int64) []models.ICloudReplacement {
	open, err := r.lib.ICloudReplacements(context.Background(), r.apple.account, songID)
	r.must(err)
	return open
}

// newTrack returns the track of a replacement that was interrupted after its upload arrived.
func (r *randomRun) newTrack(songID int64) string {
	for _, o := range r.open(songID) {
		if o.State != models.ReplacementUploading && o.State != models.ReplacementUploaded {
			continue
		}
		for _, track := range r.apple.tracks {
			if track.UniversalID != o.OldID && hash(r.apple.audio[track.CloudID]) == o.Version.Hash && !slices.Contains(o.Version.Before, track.CloudID) {
				return track.UniversalID
			}
		}
	}
	return ""
}

// oldTrack returns the track that is still to be deleted, because the song has a new one.
func (r *randomRun) oldTrack(songID int64) string {
	for _, o := range r.open(songID) {
		if o.State == models.ReplacementLinked && r.apple.track(o.OldID).CloudID != 0 {
			return o.OldID
		}
	}
	return ""
}

func hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// abandon notes that a new version that is on its way may stay in iCloud without a song.
func (r *randomRun) abandon(songID int64, open []models.ICloudReplacement) {
	for _, o := range open {
		if o.Version != nil && o.State != models.ReplacementLinked {
			r.strays[o.Version.Hash] = true
			delete(r.there, r.editedNew[songID])
			if r.apple.track(o.OldID).CloudID == 0 {
				r.deletedThere[songID] = true // Only the new version was left.
			}
		}
	}
}

// forget is for a song whose track the user deleted while there was another one. An edit of that
// can be lost.
func (r *randomRun) forget(songID int64) {
	r.forgotten[songID] = true
	r.before[songID] = nil
	for _, field := range randomFields {
		key := fieldKey{songID, field.name}
		if _, there := r.there[key]; there {
			delete(r.there, key)
			delete(r.here, key) // It can have been the earlier one.
		}
	}
}

// wait makes uploads that got no answer count as lost. Apple's list is up to date by then.
func (r *randomRun) wait() {
	r.apple.set(func() {
		for id := range r.apple.hidden {
			r.apple.reveal(id)
		}
	})
	r.clock += 2 * time.Hour
	r.note("two hours later")
}

// deleteThere deletes the song's track in Apple Music.
func (r *randomRun) deleteThere(song models.SongReadable) {
	switch old := r.oldTrack(song.ID); {
	case r.newTrack(song.ID) != "": // The song is still there, with its new track.
		r.note("old version of song %d deleted there", song.ID)
		r.forget(song.ID)
	case old != "": // It gets the old one back.
		r.note("new version of song %d deleted there", song.ID)
		r.swaps++
		r.forget(song.ID)
	default:
		r.note("song %d deleted there", song.ID)
		r.deletedThere[song.ID] = r.ownSongs[song.ID] || slices.Contains(r.edits(), song.ID)
	}
	r.apple.remove(*song.ICloudID)
}

// touchVersions does something with a track that a replacement is busy with, while there are two.
func (r *randomRun) touchVersions() {
	for _, song := range r.songs() {
		if r.apple.track(deref(song.ICloudID)).CloudID == 0 || r.isStrange(song) {
			continue
		}
		if id := r.newTrack(song.ID); id != "" {
			switch r.IntN(4) {
			case 0:
				r.note("unconfirmed version of song %d deleted there", song.ID)
				r.swaps++
				delete(r.there, r.editedNew[song.ID])
				r.apple.remove(id)
			case 1:
				r.deleteThere(song)
			default:
				// If most of the details are edited, it can't be told from an upload of the user.
				if _, edited := r.there[r.editedNew[song.ID]]; !edited {
					r.editedNew[song.ID] = r.editTrackThere(song, id, "unconfirmed")
				}
			}
			return
		}
		if id := r.oldTrack(song.ID); id != "" {
			if r.IntN(4) == 0 {
				r.deleteThere(song)
			} else {
				r.editTrackThere(song, id, "old")
			}
			return
		}
	}
}

// editTrackThere edits the one of a song's two tracks that the song doesn't have. Only a field that
// nobody else touches has a clear result.
func (r *randomRun) editTrackThere(song models.SongReadable, id, which string) (edited fieldKey) {
	field := randomFields[r.IntN(len(randomFields))]
	key, value := fieldKey{song.ID, field.name}, r.value(field.name)
	_, here := r.here[key]
	_, there := r.there[key]
	if here || there || field.name == "album" || field.name == "albumArtist" || field.read(r.apple.track(id)) != field.read(r.apple.track(*song.ICloudID)) {
		return edited
	}
	r.note("there: %s of the %s version of song %d becomes %q", field.name, which, song.ID, value)
	r.there[key] = value
	r.apple.edit(id, func(t *cloudlibrary.TrackItem) { field.there(t, value) })
	return key
}

// checkDeletion runs before the app deletes a track.
func (r *randomRun) checkDeletion(cloudIDs []uint32) {
	conn, _, err := openLibrary()
	r.must(err)
	defer conn.Close()
	for _, cloudID := range cloudIDs {
		i := slices.IndexFunc(r.apple.tracks, func(t cloudlibrary.TrackItem) bool { return t.CloudID == cloudID })
		if i < 0 {
			continue
		}
		id := r.apple.tracks[i].UniversalID
		var used bool
		r.must(conn.QueryRow(`SELECT EXISTS (SELECT 1 FROM songs WHERE icloud_id = ?1 UNION ALL SELECT 1 FROM icloud_tracks WHERE track_id = ?1 AND song_id IS NOT NULL)`, id).Scan(&used))
		if used {
			r.broken = append(r.broken, "deleted track "+id+", which a song has")
		}
		var songID int64
		var state, songTrack string
		if err := conn.QueryRow(`SELECT r.song_id, r.state, s.icloud_id FROM icloud_replacements r JOIN songs s ON s.id = r.song_id WHERE r.old_track_id = ?`, id).Scan(&songID, &state, &songTrack); err != nil {
			r.broken = append(r.broken, "deleted track "+id+" without a replacement")
		} else if !r.hadRecording(songID, r.audioThere(r.apple.tracks[i])) {
			r.broken = append(r.broken, fmt.Sprintf("deleted track %s, whose audio song %d never had", id, songID))
		} else if !r.had[songID][r.audioThere(r.apple.tracks[i])] && !r.importOf[id] && !r.uploadsOf[id] {
			r.broken = append(r.broken, fmt.Sprintf("deleted track %s, which only sounds like song %d and was found by its name", id, songID))
		} else if state != "linked" || !slices.Contains(r.apple.downloads, songTrack) || r.apple.track(songTrack).CloudID == 0 {
			r.broken = append(r.broken, fmt.Sprintf("deleted track %s of a replacement that is %s, with the unverified track %s", id, state, songTrack))
		}
	}
}

// checkSongs runs after each step.
func (r *randomRun) checkSongs() {
	now := map[int64]bool{}
	for _, song := range r.songs() {
		now[song.ID] = true
	}
	for id := range r.present {
		stays, deleted := r.deletedThere[id]
		if !now[id] && !r.removed[id] && (!deleted || stays) {
			r.broken = append(r.broken, fmt.Sprintf("song %d disappeared after %q", id, r.log[len(r.log)-1:]))
		}
	}
	r.present = now
}

// swap gives a song other audio, or the audio from before.
func (r *randomRun) swap(when string) {
	if song, ok := r.pick(); ok {
		r.swapSong(when, song)
	}
}

// seeImports notes the songs that the sync made since the last push. Only a push links them to others.
func (r *randomRun) seeImports() {
	for _, song := range r.songs() {
		if !r.seen[song.ID] && !r.ownSongs[song.ID] && song.ICloudID != nil {
			r.importOf[*song.ICloudID] = true
		}
		r.seen[song.ID] = true
	}
}

func (r *randomRun) push() models.SyncResult {
	clear(r.untold)
	r.seeImports()
	defer clear(r.untold) // Another swap can have come in between.
	result := r.syncedApp.push()
	conn, _, err := openLibrary()
	r.must(err)
	defer conn.Close()
	rows, err := conn.Query(`SELECT old_track_id FROM icloud_replacements WHERE state = 'kept'`)
	r.must(err)
	defer rows.Close()
	for rows.Next() {
		var id string
		r.must(rows.Scan(&id))
		r.told[id] = true
	}
	r.must(rows.Err())
	return result
}

func (r *randomRun) swapSong(when string, song models.SongReadable) {
	r.swaps++
	r.hear(song.ID, song.Filepath)
	defer func() {
		if now, err := r.lib.GetSongReadable(context.Background(), song.ID); err == nil && now != nil {
			r.hear(song.ID, now.Filepath)
		}
	}()
	if r.IntN(3) == 0 {
		open := r.open(song.ID)
		if err := r.lib.UndoReplaceAudio(context.Background(), song.ID); err == nil {
			still := r.open(song.ID)
			r.abandon(song.ID, slices.DeleteFunc(open, func(o models.ICloudReplacement) bool {
				return slices.ContainsFunc(still, func(s models.ICloudReplacement) bool { return s.OldID == o.OldID && s.Version != nil })
			}))
			r.note("%sundo of the audio of song %d", when, song.ID)
			delete(r.had[song.ID], r.untold[song.ID])
			delete(r.untold, song.ID)
			if r.deletedThere[song.ID] && !r.ownSongs[song.ID] && !slices.Contains(r.edits(), song.ID) {
				r.deletedThere[song.ID] = false // Nothing is left that Apple doesn't have.
			}
			return
		}
	}
	file := []string{betterSong, otherSong, "../audio/testdata/mp3-64.mp3", strangeSong}[r.IntN(4)]
	r.note("%ssong %d gets the audio of %s", when, song.ID, file)
	delete(r.had[song.ID], r.untold[song.ID])
	delete(r.untold, song.ID)
	if now := r.audioHash(testFile(r.t, file)); !r.had[song.ID][now] {
		r.untold[song.ID] = now
	}
	r.must(r.lib.ReplaceAudio(context.Background(), song.ID, song.Filepath, file, nil))
}

// convert is Apple giving the track of a strange song another encode of the same recording.
func (r *randomRun) convert() {
	song, ok := r.pickOne(true)
	if !ok || song.ICloudID == nil {
		return
	}
	track := r.apple.track(*song.ICloudID)
	if track.CloudID == 0 || r.recording(r.audioThere(track)) != "a" {
		return
	}
	for _, file := range []string{betterSong, convertedSong, otherSong} {
		data := testFile(r.t, file)
		if h := r.audioHash(data); r.had[song.ID][h] || h == r.audioThere(track) {
			continue
		}
		r.note("Apple converts track %s of strange song %d to %s", track.UniversalID, song.ID, file)
		r.apple.set(func() { r.apple.audio[track.CloudID] = data })
		return
	}
}

func (r *randomRun) hear(songID int64, relPath string) {
	if r.had[songID] == nil {
		r.had[songID] = map[string]bool{}
	}
	r.had[songID][r.audioHash(testFile(r.t, filepath.Join(r.staticPath, relPath)))] = true
}

func (r *randomRun) audioHash(data []byte) string {
	key := hash(data)
	if r.hashes[key] == "" {
		path := filepath.Join(r.t.TempDir(), "audio")
		r.must(os.WriteFile(path, data, 0o644))
		h, err := audio.Hash(context.Background(), path)
		r.must(err)
		r.hashes[key] = h
	}
	return r.hashes[key]
}

// recording returns the same for all encodes of a recording. They sound the same.
func (r *randomRun) recording(audioHash string) string {
	for _, file := range []string{betterSong, otherSong, "../audio/testdata/mp3-64.mp3"} {
		if audioHash == r.audioHash(testFile(r.t, file)) {
			return "a"
		}
	}
	return audioHash
}

func (r *randomRun) hadRecording(songID int64, audioHash string) bool {
	for h := range r.had[songID] {
		if r.recording(h) == r.recording(audioHash) {
			return true
		}
	}
	return false
}

// audioThere is the audioHash of a track.
func (r *randomRun) audioThere(track cloudlibrary.TrackItem) string {
	data, ok := r.apple.audio[track.CloudID]
	if !ok {
		data = testFile(r.t, "../metadata/testdata/clip.mp3")
	}
	return r.audioHash(data)
}

func (r *randomRun) isStrange(song models.SongReadable) bool {
	if song.ICloudID != nil && r.strangeTracks[*song.ICloudID] {
		r.strange[song.ID] = true
	}
	return r.strange[song.ID]
}

// addStrangers adds songs that only the Music app uploaded, so nobody knows their tracks, and
// tracks of that name. Any of them can have any audio, there can be more or less of the one than
// of the other, and a song can have the ID of a wrong track.
func (r *randomRun) addStrangers() {
	r.next++
	title, artist := fmt.Sprintf("Strange %d", r.next), fmt.Sprintf("Artist %d", r.IntN(4))
	files := []struct {
		path    string
		seconds float64
	}{{"../metadata/testdata/clip.mp3", 0.2}, {betterSong, 10.031}, {strangeSong, 10}, {"../audio/testdata/mp3-64.mp3", 10.031}}
	songs, tracks := 1+r.IntN(3), r.IntN(4)
	var ids []string
	for range tracks {
		file := files[r.IntN(len(files))]
		r.apple.set(func() {
			id := r.apple.insert(cloudlibrary.TrackItem{Title: title, Artist: artist, DurationMS: uint32(file.seconds * 1000)})
			r.apple.audio[r.apple.nextID] = testFile(r.t, file.path)
			ids, r.strangeTracks[id] = append(ids, id), true
		})
		r.note("there: strange track %s %q with the audio of %s", ids[len(ids)-1], title, file.path)
	}
	r.arrived += tracks
	for range songs {
		before := r.shown()
		r.addSong(title)
		r.added++
		for id, song := range r.shown() {
			if _, ok := before[id]; ok {
				continue
			}
			file := files[r.IntN(len(files))]
			r.must(os.WriteFile(filepath.Join(r.staticPath, song.Filepath), testFile(r.t, file.path), 0o644))
			r.save(song.SongReadable, func(in *models.UpdateSongInput) { in.ArtistIDs = r.artists(artist) })
			r.exec(`UPDATE songs SET apple_music_id = 'X' || id, duration = ? WHERE id = ?`, file.seconds, id)
			known := ""
			if tracks > 0 && r.IntN(3) == 0 {
				known = ids[r.IntN(tracks)]
				r.exec(`UPDATE songs SET icloud_id = ? WHERE id = ?`, known, id)
			}
			synced := r.IntN(2)
			r.exec(`UPDATE songs SET synced = ? WHERE id = ?`, synced, id)
			r.hear(id, song.Filepath)
			r.ownSongs[id], r.strange[id], r.unseen[id] = true, true, synced == 1
			r.original[id] = r.audioHash(testFile(r.t, file.path))
			r.note("here: strange song %d %q with the audio of %s, synced %d, track %q", id, title, file.path, synced, known)
		}
	}
}

// checkStranger checks a strange song after a sync: it has a track with its audio, unless that
// was never the audio that the song had. Then the app has to know that, and leaves the track alone.
func (r *randomRun) checkStranger(song models.SongReadable) (problems []string) {
	if song.ICloudID == nil && r.unseen[song.ID] {
		return nil // The Music app has it, and nothing changed that iCloud would have to know.
	}
	r.unseen[song.ID] = false
	if song.ICloudID == nil {
		return []string{fmt.Sprintf("strange song %d has no track", song.ID)}
	}
	track := r.apple.track(*song.ICloudID)
	if track.CloudID == 0 {
		return []string{fmt.Sprintf("the track of strange song %d is gone", song.ID)}
	}
	here, there := r.audioHash(testFile(r.t, filepath.Join(r.staticPath, song.Filepath))), r.audioThere(track)
	// A song that never got other audio, or has its first one again, isn't compared with a track
	// that somebody else uploaded.
	if here == there || r.original[song.ID] == here && r.strangeTracks[track.UniversalID] ||
		!r.had[song.ID][there] && r.recording(here) == r.recording(there) {
		return nil
	}
	conn, _, err := openLibrary()
	r.must(err)
	defer conn.Close()
	var kept bool
	r.must(conn.QueryRow(`SELECT EXISTS (SELECT 1 FROM icloud_replacements WHERE old_track_id = ? AND state = 'kept')`, track.UniversalID).Scan(&kept))
	switch {
	case r.strangeTracks[track.UniversalID] && there != r.original[song.ID] && r.recording(here) == r.recording(there):
		// It is this song, in another quality that it only had here for a while.
	case kept && r.strangeTracks[track.UniversalID] && there != r.original[song.ID]:
		// The user's own track, which has the audio of an upgrade. If the app didn't get to listen to
		// it before the next change, it can't know that the song is meant.
	case r.had[song.ID][there]:
		problems = append(problems, fmt.Sprintf("strange song %d still has a track with its earlier audio, kept %v", song.ID, kept))
	case !kept && !r.told[track.UniversalID]: // It can have been about another song that has this track.
		problems = append(problems, fmt.Sprintf("strange song %d has a track with other audio, which nobody noticed", song.ID))
	}
	return problems
}

// sound tells the test's files apart, whatever their tags say.
func (r *randomRun) sound(path string) string {
	p, err := metadata.ReadProperties(path)
	r.must(err)
	return fmt.Sprint(p.Codec, p.Kbps, " ", p.Seconds)
}

func (r *randomRun) soundThere(track cloudlibrary.TrackItem) string {
	data, ok := r.apple.audio[track.CloudID]
	if !ok {
		return r.sound("../metadata/testdata/clip.mp3")
	}
	ext := ".mp3"
	if string(data[4:8]) == "ftyp" {
		ext = ".m4a"
	}
	path := filepath.Join(r.t.TempDir(), "a"+ext)
	r.must(os.WriteFile(path, data, 0o644))
	return r.sound(path)
}

func (r *randomRun) forgetStatuses() {
	for len(r.statuses) > 0 {
		<-r.statuses
	}
}

func (r *randomRun) restart() {
	r.icloudSync.Close()
	r.forgetStatuses()
	r.icloudSync = icloudsync.New(r.icloudSync.Options)
	r.icloudSync.Start()
	r.finished()
}

func (r *randomRun) shown() map[int64]shownSong {
	credits := map[int64]string{}
	for _, album := range r.data().Albums {
		names := make([]string, len(album.Artists))
		for i, artist := range album.Artists {
			names[i] = artist.Name
		}
		credits[album.ID] = strings.Join(names, ", ")
	}
	shown := map[int64]shownSong{}
	for _, song := range r.songs() {
		producers := make([]string, len(song.Producers))
		for i, p := range song.Producers {
			producers[i] = p.Name
		}
		values := map[string]string{"title": song.Name, "artist": song.Artist, "composer": strings.Join(producers, ", "),
			"album": "", "albumArtist": "", "genre": "", "year": "", "track": ""}
		if song.Album != nil {
			values["album"], values["albumArtist"] = song.Album.Name, credits[song.Album.ID]
			if song.Album.Genre != nil {
				values["genre"] = *song.Album.Genre
			}
		}
		if song.Genre != nil {
			values["genre"] = *song.Genre
		}
		if song.Year != nil {
			values["year"] = digits(*song.Year)
		}
		if song.TrackNumber != nil {
			values["track"] = digits(*song.TrackNumber)
		}
		shown[song.ID] = shownSong{song, values}
	}
	return shown
}

func credit(s string) string { return strings.ReplaceAll(s, " & ", ", ") }

// lost doesn't mind a value that an album got from another one that it took over.
func lost[T comparable](got, want *T) bool { return want != nil && (got == nil || *got != *want) }

func isSingle(album string) bool { return strings.HasSuffix(album, " - Single") }

// settle syncs without failures, and checks that nothing is lost, doubled or different.
func (r *randomRun) settle() (problems []string) {
	r.calm, r.apple.onList = true, nil
	r.apple.set(func() { r.apple.onWrite = nil })
	r.wait()
	defer func() { r.calm = false }()
	problem := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	for range 2 {
		r.must(r.lib.EnableICloudSync(r.t.Context(), "a", true)) // makes everything due
		r.pull()
		r.push()
	}
	r.pull()
	// Each push gives one of the songs that share a track its own.
	for range 3 {
		if r.push().FailureCount == 0 {
			break
		}
	}
	edits := len(r.apple.edits)
	if failures := r.push().FailureCount; failures > 0 {
		problem("%d failures that don't end", failures)
	}
	if len(r.apple.edits) != edits {
		problem("it never stops pushing")
	}
	if n := len(r.unsynced()); n != 0 {
		problem("%d songs stay unsynced", n)
	}
	songs := r.shown()
	byTrack := map[string]int64{}
	for id, song := range songs {
		if r.isStrange(song.SongReadable) {
			problems = append(problems, r.checkStranger(song.SongReadable)...)
			byTrack[deref(song.ICloudID)] = id
			continue
		}
		if _, deleted := r.deletedThere[id]; deleted || r.gone[id] {
			r.gone[id] = true
			if !song.DeletedInAppleMusic {
				problem("song %d isn't marked as deleted", id)
			}
			continue
		}
		if song.ICloudID == nil {
			problem("song %d has no track", id)
			continue
		}
		if byTrack[*song.ICloudID] != 0 {
			problem("songs %d and %d are the same track", byTrack[*song.ICloudID], id)
		}
		byTrack[*song.ICloudID] = id
		if r.deletedHere[*song.ICloudID] {
			problem("song %d came back", id)
		}
		track := r.apple.track(*song.ICloudID)
		if here, there := r.sound(filepath.Join(r.staticPath, song.Filepath)), r.soundThere(track); here != there {
			problem("audio of song %d: %s here, %s there", id, here, there)
		}
		for _, field := range randomFields {
			for _, p := range r.compare(song, track, field) {
				problem("%s of song %d: %s", field.name, id, p)
			}
		}
		if want, ok := r.albums[id]; ok && song.Album != nil && (lost(song.Album.Year, want.Year) || lost(song.Album.ArtworkPath, want.ArtworkPath)) {
			problem("album of song %d: %+v lost the year or the artwork of %+v", id, *song.Album, want)
		}
	}
	for id := range r.before {
		if stays, deleted := r.deletedThere[id]; songs[id].ID == 0 && (!deleted || stays) {
			problem("song %d is gone", id)
		}
	}
	for _, track := range r.apple.tracks {
		if byTrack[track.UniversalID] == 0 && !r.strangeTracks[track.UniversalID] && !r.deletedHere[track.UniversalID] && !r.strays[hash(r.apple.audio[track.CloudID])] {
			problem("track %s %q isn't here", track.UniversalID, track.Title)
		}
	}
	created := 0
	for id := range songs {
		if _, known := r.before[id]; !known && !r.ownSongs[id] {
			created++
		}
	}
	if created > r.arrived {
		problem("%d songs came from iCloud instead of %d", created, r.arrived)
	}
	r.arrived = 0
	problems, r.broken = append(problems, r.broken...), nil
	if len(r.apple.uploads) > r.added+r.swaps {
		problem("%d uploads of %d songs with %d swaps", len(r.apple.uploads), r.added, r.swaps)
	}
	r.present = map[int64]bool{}
	for id := range songs {
		r.present[id] = true
	}
	clear(r.editedNew)
	clear(r.deletedThere)
	clear(r.here)
	clear(r.there)
	clear(r.before)
	clear(r.forgotten)
	clear(r.albums)
	for id, song := range songs {
		r.before[id] = song.values
		if song.Album != nil {
			r.albums[id] = *song.Album
		}
	}
	return problems
}

func deref[T any](p *T) (v T) {
	if p != nil {
		v = *p
	}
	return v
}

// compare checks a field: both sides have to be equal, and to have the last edit.
func (r *randomRun) compare(song shownSong, track cloudlibrary.TrackItem, field randomField) (problems []string) {
	problem := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	key := fieldKey{song.ID, field.name}
	got, there := credit(song.values[field.name]), credit(field.read(track))
	mine, editedHere := r.here[key]
	theirs, editedThere := r.there[key]
	_, albumEdited := r.there[fieldKey{song.ID, "album"}]
	_, artistEdited := r.there[fieldKey{song.ID, "artist"}]
	artistEdited = artistEdited || r.forgotten[song.ID]
	_, artistEditedHere := r.here[fieldKey{song.ID, "artist"}]
	old, known := r.before[song.ID][field.name]
	mine, theirs, old = credit(mine), credit(theirs), credit(old)

	// The app can't show everything that Apple has, and makes some values up.
	noAlbum := song.values["album"] == ""
	switch field.name {
	case "composer":
		if got == "" {
			return nil // It can name people that aren't producers here.
		}
	case "album":
		if noAlbum && isSingle(there) {
			return nil
		}
	case "albumArtist":
		if noAlbum || there == "" && (!editedHere || editedThere || albumEdited || artistEdited || artistEditedHere || got == credit(song.Artist)) {
			return nil // Apple shows the artist then.
		}
	case "genre":
		if there == "" && song.Genre == nil && (!editedHere || editedThere || mine == "") {
			return nil // It is that of the album here, which the song only came into.
		}
	}
	if got != there {
		problem("%q here, %q there", got, there)
	}
	switch {
	case field.name == "albumArtist" && editedHere && mine == "":
		// The song left its album, and if it is in another one, this follows from the others.
	case field.name == "genre" && editedHere && mine == "" && song.Genre == nil:
		// A song can't be without a genre in an album that has one.
	case editedHere && editedThere:
		if got != mine && got != theirs {
			problem("%q, which is neither %q nor %q", got, mine, theirs)
		}
	case field.name == "albumArtist" && (albumEdited || artistEdited || artistEditedHere):
		// It follows from the others.
	case editedHere && got != mine:
		problem("%q, but the edit here was %q", got, mine)
	case editedThere && got != theirs:
		problem("%q, but the edit there was %q", got, theirs)
	case !editedHere && !editedThere && known && got != old:
		problem("%q, but nobody edited %q", got, old)
	}
	return problems
}

// visitAnotherAccount signs in to an account that has the same songs, and comes back.
func (r *randomRun) visitAnotherAccount() (problems []string) {
	r.accounts++
	home, songs := r.apple, len(r.songs())
	other := newFakeApple(fmt.Sprintf("other%d-", r.accounts))
	for _, track := range home.tracks {
		if stray := r.strays[hash(home.audio[track.CloudID])]; !stray && !r.deletedHere[track.UniversalID] {
			if other.add(track); home.audio[track.CloudID] != nil {
				other.audio[other.nextID] = home.audio[track.CloudID]
			}
		}
	}
	r.signIn(&unreliableApple{fakeApple: other, failure: func() string { return "" }})
	// Nobody knows which audio the songs have there, if their upgrades didn't change the length.
	upgraded := 0
	conn, _, err := openLibrary()
	r.must(err)
	r.must(conn.QueryRow(`SELECT COUNT(DISTINCT song_id) FROM earlier_audio`).Scan(&upgraded))
	conn.Close()
	r.must(r.lib.EnableICloudSync(r.t.Context(), other.account, true))
	r.pull()
	r.push()
	if len(other.uploads) > upgraded || upgraded == 0 && len(other.edits)+len(other.downloads) != 0 || len(r.songs()) != songs {
		problems = append(problems, fmt.Sprintf("the same songs in another account: %d edits, %d uploads and %d downloads, and %d songs instead of %d",
			len(other.edits), len(other.uploads), len(other.downloads), len(r.songs()), songs))
	}
	r.signIn(home)
	r.pull()
	return problems
}

func (r *randomRun) signIn(apple *unreliableApple) {
	r.icloudSync.Close()
	r.forgetStatuses()
	r.apple = apple
	apple.onDelete, apple.answered = r.checkDeletion, r.uploadsOf
	r.syncedApp.apple.Store(apple.fakeApple)
	options := r.icloudSync.Options
	options.Open = func() (icloudsync.Remote, error) { return apple, nil }
	r.icloudSync = icloudsync.New(options)
	r.syncer.OpenCloud = func(ctx context.Context) (applemusic.CloudLibrary, error) {
		library, err := icloud.OpenLibrary(ctx, apple.account, apple)
		if err == nil {
			library.ReadWith(apple)
		}
		return library, err
	}
	r.must(r.lib.EnableICloudSync(r.t.Context(), apple.account, true))
	r.icloudSync.Start()
	r.finished()
}

func newRandomRun(t *testing.T, seed uint64) *randomRun {
	r := &randomRun{Rand: rand.New(rand.NewPCG(seed, 0)), calm: true, replaces: seed%2 == 0,
		before: map[int64]map[string]string{}, told: map[string]bool{}, forgotten: map[int64]bool{}, here: map[fieldKey]string{}, there: map[fieldKey]string{}, albums: map[int64]models.Album{},
		artistIDs: map[string]int64{}, producerIDs: map[string]int64{}, ownSongs: map[int64]bool{},
		strays: map[string]bool{}, editedNew: map[int64]fieldKey{}, removed: map[int64]bool{},
		deletedHere: map[string]bool{}, deletedThere: map[int64]bool{}, gone: map[int64]bool{}, strangers: seed%5 == 0,
		strange: map[int64]bool{}, unseen: map[int64]bool{}, strangeTracks: map[string]bool{}, original: map[int64]string{}, had: map[int64]map[string]bool{}, untold: map[int64]string{}, hashes: map[string]string{},
		seen: map[int64]bool{}, importOf: map[string]bool{}, uploadsOf: map[string]bool{}}
	fake := newFakeApple("a")
	for i := range 5 {
		// Songs that share an album, and songs without one, are where most of the rules are.
		fake.add(cloudlibrary.TrackItem{Title: fmt.Sprintf("Song %d", i), Artist: r.value("artist"), Album: []string{"", "Album 1", "Album 1"}[r.IntN(3)],
			TrackNumber: uint16(i), AlbumArtist: []string{"", "Artist 1", "Various"}[r.IntN(3)], Genre: r.value("genre"), Year: 2000, Composer: "Unknown"})
	}
	r.syncedApp = newSyncedApp(t, fake)
	r.arrived = len(fake.tracks)
	r.syncer.Now = func() time.Time { return time.Now().Add(r.clock) }
	// Apple gets its own numbers, because the sync downloads several songs at once.
	var mu sync.Mutex
	numbers := rand.New(rand.NewPCG(seed, 1))
	intN := func(n int) int {
		mu.Lock()
		defer mu.Unlock()
		return numbers.IntN(n)
	}
	fake.lag = func() int {
		if r.calm {
			return 0
		}
		return max(0, intN(8)-3)
	}
	r.signIn(&unreliableApple{fakeApple: fake, failure: func() string {
		if r.calm {
			return ""
		}
		return []string{"request", "answer", "", "", "", "", "", ""}[intN(8)]
	}})
	t.Cleanup(func() { r.icloudSync.Close() })
	for i := range 8 {
		name := fmt.Sprintf("Producer %d", i)
		p, err := r.CreateProducerWithAliases(t.Context(), models.CreateProducerInput{Name: name})
		r.must(err)
		r.producerIDs[name] = p.ID
	}
	return r
}

// TestRandomSync edits songs on both sides at random, with failures and restarts, and then
// checks that both sides are equal and no edit is lost. It never lets the app delete a track with
// audio that the song didn't have, or one that only sounds like it and was found by its name. A failure names its seed. Run more of
// them after a change to the sync:
//
//	go test ./internal/app -run TestRandomSync -icloud.seed 1000 -icloud.seeds 300
func TestRandomSync(t *testing.T) {
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	defer slog.SetDefault(logger)
	for seed := *randomSeed; seed < *randomSeed+*randomSeeds; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			r := newRandomRun(t, seed)
			problems := r.settle()
			for round := 0; round < 6 && len(problems) == 0; round++ {
				r.calm, r.log = false, nil
				for range 1 + r.IntN(10) {
					r.step()
					r.checkSongs()
				}
				if problems = r.settle(); len(problems) == 0 && r.IntN(4) == 0 && len(r.strange) == 0 {
					r.note("another account")
					problems = r.visitAnotherAccount()
				}
			}
			if len(problems) > 0 {
				t.Errorf("%s\n--\n%s", strings.Join(problems, "\n"), strings.Join(r.log, "\n"))
			}
		})
	}
}
