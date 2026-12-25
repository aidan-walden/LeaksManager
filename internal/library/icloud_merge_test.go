package library

import (
	"database/sql"
	"os"
	"strconv"
	"testing"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
)

// Every value of a song that both sides have, with two edits of it.
var mergeFields = []struct{ name, mine, theirs string }{
	{"title", "My Title", "Their Title"},
	{"artist", "Me", "Them"},
	{"album", "My Album", "Their Album"},
	{"albumArtist", "Me", "Them"},
	{"genre", "Mine", "Theirs"},
	{"composer", "Me", "Them"},
	{"year", "2001", "2002"},
	{"trackNumber", "11", "12"},
}

func tagText(tags models.ICloudTags, field string) string {
	number := func(n int) string {
		if n == 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	return map[string]string{"title": tags.Title, "artist": tags.Artist, "album": tags.Album, "albumArtist": tags.AlbumArtist,
		"genre": tags.Genre, "composer": tags.Composer, "year": number(tags.Year), "trackNumber": number(tags.TrackNumber)}[field]
}

func setTag(tags *models.ICloudTags, field, value string) {
	number, _ := strconv.Atoi(value)
	switch field {
	case "year":
		tags.Year = number
	case "trackNumber":
		tags.TrackNumber = number
	default:
		*map[string]*string{"title": &tags.Title, "artist": &tags.Artist, "album": &tags.Album, "albumArtist": &tags.AlbumArtist,
			"genre": &tags.Genre, "composer": &tags.Composer}[field] = value
	}
}

// setHere is the user's edit in the app.
func (f fixture) setHere(songID int64, field, value string) {
	f.t.Helper()
	noErr(f.t, db.InTx(f.ctx, f.db, func(tx *sql.Tx) error {
		column := map[string]string{"title": "name", "genre": "genre", "year": "year", "trackNumber": "track_number"}[field]
		if column != "" {
			_, err := tx.ExecContext(f.ctx, `UPDATE songs SET `+column+` = NULLIF(?, '') WHERE id = ?`, value, songID)
			return err
		}
		if field == "composer" {
			ids, err := findOrCreateProducers(f.ctx, tx, splitCredit(value))
			if err != nil {
				return err
			}
			return replaceLinks(f.ctx, tx, songProducers, songID, ids, 0)
		}
		ids, err := artistIDsByCredit(f.ctx, tx, value)
		if err != nil {
			return err
		}
		switch field {
		case "artist":
			return replaceLinks(f.ctx, tx, songArtists, songID, ids, 0)
		case "albumArtist":
			return replaceLinks(f.ctx, tx, albumArtists, *f.readable(songID).AlbumID, ids, 0)
		}
		if ids, err = artistIDsByCredit(f.ctx, tx, icloudSong.AlbumArtist); err != nil {
			return err
		}
		return moveToICloudAlbum(f.ctx, tx, songID, value, ids)
	}))
}

func (f fixture) here(songID int64) models.ICloudTags {
	f.t.Helper()
	values, err := songValuesOf(f.ctx, f.db, songID)
	noErr(f.t, err)
	return values.ICloudTags
}

func fieldsOf(edit models.ICloudEdit) (names []string) {
	for name, sent := range map[string]bool{"title": edit.Title != nil, "artist": edit.Artist != nil, "album": edit.Album != nil,
		"albumArtist": edit.AlbumArtist != nil, "genre": edit.Genre != nil, "composer": edit.Composer != nil,
		"year": edit.Year != nil, "trackNumber": edit.TrackNumber != nil} {
		if sent {
			names = append(names, name)
		}
	}
	return names
}

// TestMerge edits one field here, in Apple Music, or both, once in a song that is otherwise
// synced and once in one with another edit that isn't pushed.
func TestMerge(t *testing.T) {
	const keep = "-"
	for _, field := range mergeFields {
		for _, tc := range []struct {
			name, mine, theirs, want string
			sent                     bool
		}{
			{"nothing", keep, keep, keep, false},
			{"mine", field.mine, keep, field.mine, true},
			{"theirs", keep, field.theirs, field.theirs, false},
			{"both", field.mine, field.theirs, field.mine, true},
			{"both the same", field.mine, field.mine, field.mine, false},
			{"mine cleared", "", keep, "", true},
			{"theirs cleared", keep, "", "", false},
			{"mine cleared, theirs edited", "", field.theirs, "", true},
			{"mine edited, theirs cleared", field.mine, "", field.mine, true},
			{"both cleared", "", "", "", false},
		} {
			if field.name == "title" && (tc.mine == "" || tc.theirs == "") {
				continue // A song always has a title, and an entry without one is incomplete.
			}
			if field.name == "albumArtist" && (tc.mine == "" || tc.theirs == "") {
				continue // Then it is the song's artist: see TestDerivedValuesAreNotEdits.
			}
			for _, other := range []bool{false, true} {
				name := field.name + "/" + tc.name
				if other {
					name += "/with another edit"
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					f := newFixture(t)
					f.producer("Producer")
					track := remoteTrack(1, func(tags *models.ICloudTags) { tags.Composer = "Producer" })
					id := f.importTracks(track)[0]
					before := f.here(id)

					otherField := "year"
					if field.name == "year" {
						otherField = "genre"
					}
					if other {
						f.setHere(id, otherField, "1234")
					}
					if tc.mine != keep {
						f.setHere(id, field.name, tc.mine)
					}
					if tc.theirs != keep {
						setTag(&track.Tags, field.name, tc.theirs)
					}
					want := before
					if tc.want != keep {
						setTag(&want, field.name, tc.want)
					}
					if other {
						setTag(&want, otherField, "1234")
					}

					changed := f.edit(track)
					equal(t, "changed", changed, tc.mine == keep && tc.theirs != keep)
					equal(t, "song", f.here(id), want)
					equal(t, "unsynced", len(f.unsynced()) == 1, other || tc.mine != keep)
					equal(t, "changed again", f.edit(track), false)

					// A push sends just what is left, and then both sides are equal.
					push, err := f.PrepareICloudPush(f.ctx, testAccount, id)
					noErr(t, err)
					sent := map[string]bool{}
					for _, name := range fieldsOf(*push.Edit) {
						sent[name] = true
					}
					equal(t, "sent", sent[field.name], tc.sent)
					equal(t, "sent the other edit", sent[otherField], other)
					push.Edit.Apply(&track.Tags)
					equal(t, "track", track.Tags, want)
					noErr(t, f.MarkSongUploaded(f.ctx, testAccount, id, track, push))
					equal(t, "unsynced after the push", f.unsynced(), []int64{})
					equal(t, "the push comes back as an edit", f.edit(track), false)
					push, err = f.PrepareICloudPush(f.ctx, testAccount, id)
					noErr(t, err)
					equal(t, "left to push", *push.Edit, models.ICloudEdit{})
					equal(t, "song after all", f.here(id), want)
				})
			}
		}
	}
}

// Some values follow from others. They must not reach Apple Music just because the user
// edited something else.
func TestDerivedValuesAreNotEdits(t *testing.T) {
	for name, tc := range map[string]struct {
		track func(*models.ICloudTags)
		edit  func(f fixture, id int64)
		want  models.ICloudEdit
	}{
		"credit that the app writes differently": {
			func(tags *models.ICloudTags) { tags.Artist, tags.AlbumArtist = "A & B feat. C", "A & B" },
			func(f fixture, id int64) { f.setHere(id, "title", "New") },
			models.ICloudEdit{Title: ptr("New")},
		},
		"no album artist": {
			func(tags *models.ICloudTags) { tags.AlbumArtist = "" },
			func(f fixture, id int64) { f.setHere(id, "title", "New") },
			models.ICloudEdit{Title: ptr("New")},
		},
		"no album, with singles turned on": {
			func(tags *models.ICloudTags) { tags.Album, tags.AlbumArtist = "", "" },
			func(f fixture, id int64) {
				_, err := f.UpdateSettings(f.ctx, models.UpdateSettingsInput{AutomaticallyMakeSingles: ptr(true)})
				noErr(f.t, err)
				f.setHere(id, "title", "New")
				f.setHere(id, "artist", "Someone")
			},
			models.ICloudEdit{Title: ptr("New"), Artist: ptr("Someone")},
		},
		"genre of the album": {
			func(tags *models.ICloudTags) { tags.Genre = "" },
			func(f fixture, id int64) {
				f.exec(`UPDATE albums SET genre = 'Jazz'`)
				f.setHere(id, "year", "1999")
			},
			models.ICloudEdit{Year: ptr(1999)},
		},
		"album removed": {
			func(tags *models.ICloudTags) { tags.Artist = "A, B"; tags.AlbumArtist = "A" },
			func(f fixture, id int64) { f.setHere(id, "album", "") },
			models.ICloudEdit{Album: ptr("")},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			track := remoteTrack(1, tc.track)
			id := f.importTracks(track)[0]
			tc.edit(f, id)
			push, err := f.PrepareICloudPush(f.ctx, testAccount, id)
			noErr(t, err)
			equal(t, "edit", *push.Edit, tc.want)
		})
	}
}

// The form sends all of a song's values, so most of them are no edits.
func TestSavingTheFormMovesNoSongToAnotherAlbum(t *testing.T) {
	f := newFixture(t)
	id := f.importTracks(remoteTrack(1, func(tags *models.ICloudTags) { tags.Artist, tags.AlbumArtist = "A feat. B", "A" }))[0]
	song := f.readable(id)
	in := models.UpdateSongInput{ID: id, Name: ptr("New"), AlbumName: &song.Album.Name, TrackNumber: song.TrackNumber, ArtistIDs: artistIDsOf(song.Artists)}
	f.update(in)
	equal(t, "album after a new title", f.readable(id).Album.ID, song.Album.ID)
	in.ArtistIDs = append(in.ArtistIDs, f.artist("C"))
	f.update(in)
	equal(t, "album after another guest", f.readable(id).Album.ID, song.Album.ID)
	in.ArtistIDs = []int64{f.artist("D")}
	f.update(in)
	equal(t, "another artist has another album", f.readable(id).Album.ID != song.Album.ID, true)
}

func TestTheFileKeepsApplesCredit(t *testing.T) {
	f := newFixture(t)
	id := f.importTracks(remoteTrack(1, func(tags *models.ICloudTags) {
		tags.Artist, tags.AlbumArtist = "Simon & Garfunkel", "Simon & Garfunkel"
	}))[0]
	equal(t, "artist in the file", *f.fileTags(id).Artist, "Simon & Garfunkel")
	f.setHere(id, "artist", "Simon")
	noErr(t, f.WriteSongTags(f.ctx, id))
	equal(t, "artist after an edit", *f.fileTags(id).Artist, "Simon")
	tags, _, err := f.SongTags(f.ctx, id)
	noErr(t, err)
	noErr(t, f.keepCredits(f.ctx, id, &tags))
	equal(t, "album artist after an edit of the artist", tags.AlbumArtist, "Simon & Garfunkel")
}

// Nobody knows which values of a song from before the sync Apple has, so all are sent.
func TestASongWithoutABaseline(t *testing.T) {
	f := newFixture(t)
	song := f.song(models.CreateSongInput{Name: "Mine", ArtistIDs: []int64{f.artist("Artist")}, Filepath: "uploads/songs/a.mp3"})
	noErr(t, os.WriteFile(f.staticPath+"/uploads/songs/a.mp3", testdata(t, "app-tagged.mp3"), 0o644))
	f.exec(`UPDATE songs SET icloud_id = 'i.1' WHERE id = ?`, song)
	push, err := f.PrepareICloudPush(f.ctx, testAccount, song)
	noErr(t, err)
	equal(t, "before the sync", push, models.ICloudPush{ID: "i.1", Values: f.here(song), ChangeCount: f.readable(song).ChangeCount})

	track := remoteTrack(1, nil)
	f.saveFull(track)
	noErr(t, f.LinkICloudSongs(f.ctx, testAccount))
	equal(t, "changed", f.edit(track), false)
	push, err = f.PrepareICloudPush(f.ctx, testAccount, song)
	noErr(t, err)
	equal(t, "after linking", push.Edit == nil && push.Known, true)
	noErr(t, f.MarkSongUploaded(f.ctx, testAccount, song, track, push))
	f.setHere(song, "year", "1999")
	push, err = f.PrepareICloudPush(f.ctx, testAccount, song)
	noErr(t, err)
	equal(t, "after a push", *push.Edit, models.ICloudEdit{Year: ptr(1999)})
}
