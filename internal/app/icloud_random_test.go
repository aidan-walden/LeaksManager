package app

import (
	"context"
	"encoding/base64"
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
	"testing"

	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"

	"leaks-manager/internal/applemusic"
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
}

var errNoAnswer = errors.New("no answer")

func (a *unreliableApple) EditTracks(ctx context.Context, edits []cloudlibrary.TrackEdit) (uint32, error) {
	if a.failure() != "" {
		return 0, errNoAnswer
	}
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
	return result, err
}

func (a *unreliableApple) DeleteTracks(ctx context.Context, ids []uint32, mode cloudlibrary.DeleteMode) (uint32, error) {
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
	apple    *unreliableApple
	calm     bool // no failures
	next     int
	accounts int
	log      []string
	before   map[int64]map[string]string // the values at the last moment that all was synced
	// The last edit of a field since then.
	here, there  map[fieldKey]string
	albums       map[int64]models.Album // what a song's album has that Apple doesn't know, while that has to stay
	artistIDs    map[string]int64
	producerIDs  map[string]int64
	added        int             // songs that the user added here
	swaps        int             // how often a song got other audio
	orphans      int             // tracks that may stay without a song, because it was deleted during a replacement
	ownSongs     map[int64]bool  // the same
	deletedHere  map[string]bool // by track
	deletedThere map[int64]bool  // whether the song has to stay here
	gone         map[int64]bool  // deleted there, and still here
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

func (r *randomRun) pick() (models.SongReadable, bool) {
	songs := r.songs()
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
		r.note("%sthere: %s of song %d becomes %q", when, field.name, song.ID, value)
		r.there[fieldKey{song.ID, field.name}] = value
		r.apple.edit(*song.ICloudID, func(t *cloudlibrary.TrackItem) { field.there(t, value) })
		if field.name == "albumArtist" || field.name == "album" && !strings.HasPrefix(value, "New album") {
			delete(r.albums, song.ID) // It can move to an album that is here already.
		}
	}
}

func (r *randomRun) step() {
	switch n := r.IntN(112); {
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
		title := r.value("title")
		r.note("new here: %s", title)
		r.addSong(title)
		song := r.song(title)
		r.save(song, func(in *models.UpdateSongInput) { in.ArtistIDs = r.artists("Artist 0") })
		r.added++
		r.ownSongs[song.ID] = true
	case n < 97:
		title := r.value("title")
		r.note("new there: %s", title)
		r.apple.add(cloudlibrary.TrackItem{Title: title, Artist: r.value("artist"), Album: r.value("album"), Genre: r.value("genre")})
	case n < 98 && r.IntN(3) > 0:
		// One at a time, because many at once are a suspicion.
		if song, ok := r.pick(); ok && song.ICloudID != nil && len(r.deletedThere) == 0 && r.apple.track(*song.ICloudID).CloudID != 0 {
			if r.hasNewVersion(song.ID) { // The song is still there, with its new track.
				r.note("old version of song %d deleted there", song.ID)
				r.before[song.ID] = nil
				for _, field := range randomFields {
					delete(r.there, fieldKey{song.ID, field.name})
				}
			} else {
				r.note("song %d deleted there", song.ID)
				open, err := r.lib.ICloudReplacements(r.t.Context(), r.apple.account, song.ID)
				r.must(err)
				if len(open) > 0 && open[0].State == models.ReplacementLinked {
					r.orphans++ // The old version was still to be deleted, and stays without the new one.
				}
				r.deletedThere[song.ID] = r.ownSongs[song.ID] || slices.Contains(r.edits(), song.ID)
			}
			r.apple.remove(*song.ICloudID)
		}
	case n < 98:
		if song, ok := r.pick(); ok && song.ICloudID != nil {
			r.note("song %d deleted here", song.ID)
			r.deletedHere[*song.ICloudID] = true
			if open, err := r.lib.ICloudReplacements(r.t.Context(), r.apple.account, song.ID); err != nil || len(open) > 0 {
				r.must(err)
				r.orphans += len(open)
			}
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

// hasNewVersion reports whether a replacement was interrupted after its upload arrived.
func (r *randomRun) hasNewVersion(songID int64) bool {
	open, err := r.lib.ICloudReplacements(r.t.Context(), r.apple.account, songID)
	r.must(err)
	return slices.ContainsFunc(open, func(o models.ICloudReplacement) bool {
		return (o.State == models.ReplacementUploading || o.State == models.ReplacementUploaded) &&
			slices.ContainsFunc(r.apple.tracks, func(t cloudlibrary.TrackItem) bool {
				return t.Title == o.Title && t.UniversalID != o.OldID && !slices.Contains(o.Before, t.CloudID)
			})
	})
}

// swap gives a song other audio, or the audio from before.
func (r *randomRun) swap(when string) {
	song, ok := r.pick()
	if !ok {
		return
	}
	r.swaps++
	if r.IntN(3) == 0 {
		if err := r.lib.UndoReplaceAudio(context.Background(), song.ID); err == nil {
			r.note("%sundo of the audio of song %d", when, song.ID)
			if r.deletedThere[song.ID] && !r.ownSongs[song.ID] && !slices.Contains(r.edits(), song.ID) {
				r.deletedThere[song.ID] = false // Nothing is left that Apple doesn't have.
			}
			return
		}
	}
	file := []string{betterSong, otherSong, "../audio/testdata/mp3-64.mp3"}[r.IntN(3)]
	r.note("%ssong %d gets the audio of %s", when, song.ID, file)
	r.must(r.lib.ReplaceAudio(context.Background(), song.ID, song.Filepath, file, nil))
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
	defer func() { r.calm = false }()
	problem := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	for range 2 {
		r.must(r.lib.EnableICloudSync(r.t.Context(), "a", true)) // makes everything due
		r.pull()
		r.push()
	}
	r.pull()
	edits := len(r.apple.edits)
	r.push()
	if len(r.apple.edits) != edits {
		problem("it never stops pushing")
	}
	if n := len(r.unsynced()); n != 0 {
		problem("%d songs stay unsynced", n)
	}
	songs := r.shown()
	byTrack := map[string]int64{}
	for id, song := range songs {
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
		if byTrack[track.UniversalID] == 0 && !r.deletedHere[track.UniversalID] {
			if r.orphans--; r.orphans < 0 {
				problem("track %q isn't here", track.Title)
			}
			r.deletedHere[track.UniversalID] = true
		}
	}
	if len(r.apple.uploads) > r.added+r.swaps {
		problem("%d uploads of %d songs with %d swaps", len(r.apple.uploads), r.added, r.swaps)
	}
	clear(r.deletedThere)
	clear(r.here)
	clear(r.there)
	clear(r.before)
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
		if there == "" && song.Genre == nil && (!editedHere || editedThere) {
			return nil // It is that of the album here, which the song only came into.
		}
	}
	if got != there {
		problem("%q here, %q there", got, there)
	}
	switch {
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
		if !r.deletedHere[track.UniversalID] {
			other.add(track)
		}
	}
	r.signIn(&unreliableApple{fakeApple: other, failure: func() string { return "" }})
	r.must(r.lib.EnableICloudSync(r.t.Context(), other.account, true))
	r.pull()
	r.push()
	if n := len(other.edits) + len(other.uploads) + len(other.downloads); n != 0 || len(r.songs()) != songs {
		problems = append(problems, fmt.Sprintf("the same songs in another account: %d edits, uploads and downloads, and %d songs instead of %d",
			n, len(r.songs()), songs))
	}
	r.signIn(home)
	r.pull()
	return problems
}

func (r *randomRun) signIn(apple *unreliableApple) {
	r.icloudSync.Close()
	r.forgetStatuses()
	r.apple = apple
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
	r := &randomRun{Rand: rand.New(rand.NewPCG(seed, 0)), calm: true,
		before: map[int64]map[string]string{}, here: map[fieldKey]string{}, there: map[fieldKey]string{}, albums: map[int64]models.Album{},
		artistIDs: map[string]int64{}, producerIDs: map[string]int64{}, ownSongs: map[int64]bool{},
		deletedHere: map[string]bool{}, deletedThere: map[int64]bool{}, gone: map[int64]bool{}}
	fake := newFakeApple("a")
	for i := range 5 {
		// Songs that share an album, and songs without one, are where most of the rules are.
		fake.add(cloudlibrary.TrackItem{Title: fmt.Sprintf("Song %d", i), Artist: r.value("artist"), Album: []string{"", "Album 1", "Album 1"}[r.IntN(3)],
			TrackNumber: uint16(i), AlbumArtist: []string{"", "Artist 1", "Various"}[r.IntN(3)], Genre: r.value("genre"), Year: 2000, Composer: "Unknown"})
	}
	r.syncedApp = newSyncedApp(t, fake)
	r.signIn(&unreliableApple{fakeApple: fake, failure: func() string {
		if r.calm {
			return ""
		}
		return []string{"request", "answer", "", "", "", "", "", ""}[r.IntN(8)]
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
// checks that both sides are equal and no edit is lost. A failure names its seed. Run more of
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
				}
				if problems = r.settle(); len(problems) == 0 && r.IntN(4) == 0 {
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
