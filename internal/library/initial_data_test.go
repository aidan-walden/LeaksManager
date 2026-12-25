package library

import (
	"encoding/json"
	"strings"
	"testing"

	"leaks-manager/internal/models"
)

func TestInitialDataSerialisesEmptySlices(t *testing.T) {
	f := newFixture(t)
	check := func(fragments ...string) {
		t.Helper()
		data, err := f.GetInitialData(f.ctx)
		noErr(t, err)
		b, err := json.Marshal(data)
		noErr(t, err)
		for _, fragment := range fragments {
			if !strings.Contains(string(b), fragment) {
				t.Errorf("%s not in %s", fragment, b)
			}
		}
	}
	check(`"songs":[]`, `"albums":[]`, `"artists":[]`, `"producers":[]`, `"songsPerPage":25`)

	f.song(models.CreateSongInput{Name: "Bare"})
	f.producer("Bare", models.AliasInput{Name: "B"})
	f.exec(`INSERT INTO albums (name) VALUES ('Bare')`)
	check(`"artists":[],"producers":[],"album":null`, `"artistIds":[]`, `"artists":[],"songCount":0`)
}

// SQLite doesn't enforce column types, and one odd value must not lock the user out.
func TestInitialDataSurvivesValuesOfTheWrongType(t *testing.T) {
	f := newFixture(t)
	f.album("Album", f.artist("A"))
	f.producer("P")
	f.song(models.CreateSongInput{Name: "Track"})
	f.exec(`UPDATE songs SET track_number = 3.5, year = '', duration = '', created_at = 1.5`)
	f.exec(`UPDATE albums SET year = 'soon', created_at = ''`)
	f.exec(`UPDATE artists SET career_start_year = 1999.5, updated_at = ''`)
	f.exec(`UPDATE producers SET created_at = 'x'`)
	data, err := f.GetInitialData(f.ctx)
	noErr(t, err)
	equal(t, "track number", data.Songs[0].TrackNumber, ptr(3))
}

func TestInitialDataLimitsSongsToOnePage(t *testing.T) {
	f := newFixture(t)
	for range songsPerPage + 1 {
		f.song(models.CreateSongInput{Name: "Track"})
	}
	data, err := f.GetInitialData(f.ctx)
	noErr(t, err)
	equal(t, "songs", len(data.Songs), songsPerPage)
	equal(t, "count", data.SongsCount, songsPerPage+1)
}

// With a single connection, a query that starts while another's rows are open deadlocks
// until the fixture's context times out.
func TestNoCallNeedsASecondConnection(t *testing.T) {
	f := newFixture(t)
	f.db.SetMaxOpenConns(1)
	artist := f.artist("A")
	producer := f.producer("P", models.AliasInput{Name: "PP", ArtistIDs: []int64{artist}})
	album := f.album("Album", artist)
	for _, name := range []string{"1", "2"} {
		id := f.song(models.CreateSongInput{Name: name, ArtistIDs: []int64{artist}, ProducerIDs: []int64{producer}, AlbumID: &album})
		f.update(models.UpdateSongInput{ID: id, AlbumName: ptr("New"), ArtistIDs: []int64{artist}})
	}
	_, err := matchProducersFromFilename(f.ctx, f.db, "PP.mp3", []int64{artist})
	noErr(t, err)
	_, err = f.UpdateSettings(f.ctx, models.UpdateSettingsInput{})
	noErr(t, err)
	_, err = f.GetInitialData(f.ctx)
	noErr(t, err)
	noErr(t, f.DeleteSong(f.ctx, 1))
}
