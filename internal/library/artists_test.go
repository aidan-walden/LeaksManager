package library

import (
	"testing"

	"leaks-manager/internal/models"
)

func TestParseArtists(t *testing.T) {
	for in, want := range map[string][]string{
		"Kanye West feat. Jay-Z & Rihanna": {"Kanye West", "Jay-Z", "Rihanna"},
		"A, B & C; D":                      {"A", "B", "C", "D"},
		"A ft. B":                          {"A", "B"},
		"A ft B":                           {"A", "B"},
		"A featuring B":                    {"A", "B"},
		"A feat B":                         {"A", "B"},
		"A FEAT. B":                        {"A", "B"},
		"A\u00a0feat.\u00a0B":              {"A", "B"},
		"Daft Punk":                        {"Daft Punk"},
		"Drake, Drake & Future":            {"Drake", "Future"},
		"Drake, drake":                     {"Drake", "drake"},
		" , A,, ":                          {"A"},
		"":                                 {},
		"   ":                              {},
	} {
		equal(t, "parseArtists("+in+")", parseArtists(in), want)
	}
}

func TestCreateAndFindArtist(t *testing.T) {
	f := newFixture(t)
	created, err := f.CreateArtist(f.ctx, models.CreateArtistInput{Name: "Élan", CareerStartYear: ptr(1999)})
	noErr(t, err)
	f.artist("ÉLAN") // the older artist wins

	found, err := findArtistByName(f.ctx, f.db, "éLAN")
	noErr(t, err)
	equal(t, "found", found, &created)

	missing, err := findArtistByName(f.ctx, f.db, "Nobody")
	noErr(t, err)
	equal(t, "missing", missing, (*models.Artist)(nil))
}

func TestNullTimestampsReadAsZero(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO artists (id, name) VALUES (1, 'Old')`)
	f.exec(`INSERT INTO albums (id, name) VALUES (1, 'Old')`)
	f.exec(`INSERT INTO songs (id, name, album_id, filepath) VALUES (1, 'Old', 1, 'x.mp3')`)
	f.exec(`INSERT INTO producers (id, name) VALUES (1, 'Old')`)
	f.exec(`INSERT INTO producer_aliases (id, producer_id, alias) VALUES (1, 1, 'O')`)
	f.exec(`INSERT INTO settings (id) VALUES (1)`)

	data, err := f.GetInitialData(f.ctx)
	noErr(t, err)
	equal(t, "artist", data.Artists[0], models.Artist{ID: 1, Name: "Old"})
	equal(t, "album", *data.Songs[0].Album, models.Album{ID: 1, Name: "Old"})
	equal(t, "song", data.Songs[0].Song, models.Song{ID: 1, Name: "Old", AlbumID: ptr(int64(1)), Filepath: "x.mp3"})
	equal(t, "producer", data.Producers[0].Producer, models.Producer{ID: 1, Name: "Old"})
	equal(t, "alias time", data.Producers[0].Aliases[0].CreatedAt, int64(0))
	equal(t, "settings time", data.Settings.UpdatedAt, int64(0))

	updated, err := f.UpdateProducerWithAliases(f.ctx, models.UpdateProducerInput{ID: 1, Name: "New"})
	noErr(t, err)
	equal(t, "updated producer time", updated.CreatedAt, int64(0))
}
