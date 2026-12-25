package library

import (
	"database/sql"
	"os"
	"slices"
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
		return setAlbum(f, tx, songID, value, ids)
	}))
}

func (f fixture) here(songID int64) models.ICloudTags {
	f.t.Helper()
	values, err := songValuesOf(f.ctx, f.db, songID)
	noErr(f.t, err)
	return values.ICloudTags
}

func sentFields(edit models.ICloudEdit) (names []string) {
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
					for _, name := range sentFields(*push.Edit) {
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
// edited something else, but they do if the user edited what they come from.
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
				noErr(f.t, f.UpdateAlbum(f.ctx, models.UpdateAlbumInput{ID: *f.readable(id).AlbumID, Genre: ptr("Jazz"), Year: ptr(2001)}))
				f.setHere(id, "trackNumber", "9")
			},
			models.ICloudEdit{Genre: ptr("Jazz"), TrackNumber: ptr(9)},
		},
		"album removed": {
			func(tags *models.ICloudTags) { tags.Artist = "A, B"; tags.AlbumArtist = "A" },
			func(f fixture, id int64) { f.setHere(id, "album", "") },
			models.ICloudEdit{Album: ptr(""), AlbumArtist: ptr("A, B")},
		},
		"album artist that is the artist": {
			func(tags *models.ICloudTags) { tags.Album, tags.AlbumArtist = "", "Artist" },
			func(f fixture, id int64) { f.setHere(id, "artist", "Someone") },
			models.ICloudEdit{Artist: ptr("Someone"), AlbumArtist: ptr("Someone")},
		},
		"album artist that isn't the artist": {
			func(tags *models.ICloudTags) { tags.Album, tags.AlbumArtist = "", "Various" },
			func(f fixture, id int64) { f.setHere(id, "artist", "Someone") },
			models.ICloudEdit{Artist: ptr("Someone")},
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

func TestSavingTheFormMovesNoSongToAnotherAlbum(t *testing.T) {
	f := newFixture(t)
	id := f.importTracks(remoteTrack(1, func(tags *models.ICloudTags) { tags.Artist, tags.AlbumArtist = "A feat. B", "A" }))[0]
	song := f.readable(id)
	f.update(models.UpdateSongInput{ID: id, Name: ptr("New"), AlbumName: &song.Album.Name})
	equal(t, "album after a new title", f.readable(id).Album.ID, song.Album.ID)
	f.update(models.UpdateSongInput{ID: id, ArtistIDs: append(artistIDsOf(song.Artists), f.artist("C"))})
	equal(t, "album after another guest", f.readable(id).Album.ID, song.Album.ID)
	f.update(models.UpdateSongInput{ID: id, ArtistIDs: []int64{f.artist("D")}})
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
	values, err := songValuesOf(f.ctx, f.db, id)
	noErr(t, err)
	noErr(t, keepCredits(f.ctx, f.db, values, &tags))
	equal(t, "album artist after an edit of the artist", tags.AlbumArtist, "Simon & Garfunkel")
}

// Nobody knows which values of a song from before the sync Apple has, except for the equal ones.
func TestASongWithoutABaseline(t *testing.T) {
	f := newFixture(t)
	album := f.album("Album", f.artist("Artist"))
	song := f.song(models.CreateSongInput{Name: "Mine", ArtistIDs: []int64{f.artist("Artist")}, AlbumID: &album, Genre: ptr("Rap"), Year: ptr(1999)})
	f.exec(`UPDATE songs SET icloud_id = 'i.1' WHERE id = ?`, song)
	push, err := f.PrepareICloudPush(f.ctx, testAccount, song)
	noErr(t, err)
	equal(t, "before the sync", push, models.ICloudPush{ID: "i.1", Values: f.here(song), Base: *allFields.edit(f.here(song)),
		ChangeCount: f.readable(song).ChangeCount, File: f.readable(song).Filepath})

	track := remoteTrack(1, nil)
	f.saveFull(track)
	noErr(t, f.LinkICloudSongs(f.ctx, testAccount))
	equal(t, "changed", f.edit(track), false)
	track.Tags.Genre, track.Tags.Year = "Disco", 2002
	equal(t, "changed by an edit there", f.edit(track), true)
	equal(t, "genre, which was equal", *f.readable(song).Genre, "Disco")
	equal(t, "sent", f.push(&track, song), models.ICloudEdit{Title: ptr("Mine"), Year: ptr(1999)})
	f.setHere(song, "year", "2000")
	equal(t, "sent later", f.push(&track, song), models.ICloudEdit{Year: ptr(2000)})
}

// push does what a sync does with a song that Apple has. It returns what was sent.
func (f fixture) push(track *models.ICloudTrack, songID int64) models.ICloudEdit {
	f.t.Helper()
	push, err := f.PrepareICloudPush(f.ctx, testAccount, songID)
	noErr(f.t, err)
	push.Edit.Apply(&track.Tags)
	noErr(f.t, f.MarkSongUploaded(f.ctx, testAccount, songID, *track, push))
	equal(f.t, "unsynced after a push", slices.Contains(f.unsynced(), songID), false)
	return *push.Edit
}

// A value that the app made up is no value of the song, so a later one of its own is an edit.
func TestAnAlbumOfItsOwnReachesApple(t *testing.T) {
	f := newFixture(t)
	various := remoteTrack(1, func(tags *models.ICloudTags) { tags.AlbumArtist = "Various" })
	loose := remoteTrack(2, func(tags *models.ICloudTags) { tags.Album, tags.AlbumArtist = "", "Various" })
	ids := f.importTracks(various, loose)
	f.update(models.UpdateSongInput{ID: ids[0], AlbumName: ptr("")})
	f.push(&various, ids[0])
	for i, track := range []*models.ICloudTrack{&various, &loose} {
		f.update(models.UpdateSongInput{ID: ids[i], AlbumName: ptr("Solo")})
		f.push(track, ids[i])
		equal(t, "track", track.Tags, f.here(ids[i]))
		equal(t, "album artist", track.Tags.AlbumArtist, "Artist")
		equal(t, "sent again", f.push(track, ids[i]), models.ICloudEdit{})
	}
}

func TestTheSinglesSettingIsNoEdit(t *testing.T) {
	f := newFixture(t)
	f.makeSingles(true)
	track := remoteTrack(1, func(tags *models.ICloudTags) { tags.Album = "" })
	id := f.importTracks(track)[0]
	f.makeSingles(false)
	track.Tags.Album = "Their Album"
	equal(t, "changed", f.edit(track), true)
	equal(t, "album here", f.here(id).Album, "Their Album")
	f.setHere(id, "title", "New")
	equal(t, "sent", f.push(&track, id), models.ICloudEdit{Title: ptr("New")})
}

func TestARemovedAlbumBecomesASingle(t *testing.T) {
	f := newFixture(t)
	f.makeSingles(true)
	f.album("Album", f.artist("Artist"))
	track := remoteTrack(1, func(tags *models.ICloudTags) { tags.Album = "ALBUM" }) // the same one, but for the case
	id := f.importTracks(track)[0]
	f.update(models.UpdateSongInput{ID: id, AlbumName: ptr("")})
	equal(t, "sent", f.push(&track, id), models.ICloudEdit{Album: ptr("Song 1 - Single")})
	f.setHere(id, "title", "New")
	equal(t, "sent with a new title", f.push(&track, id), models.ICloudEdit{Title: ptr("New"), Album: ptr("New - Single")})
	// An edit of the album artist there doesn't make the single an album here.
	track.Tags.AlbumArtist = "Various"
	f.edit(track)
	equal(t, "album", f.readable(id).Album, (*models.Album)(nil))
}

func TestAlbumGenreIsPushed(t *testing.T) {
	f := newFixture(t)
	track := remoteTrack(1, func(tags *models.ICloudTags) { tags.Genre = "" })
	id := f.importTracks(track)[0]
	album := *f.readable(id).AlbumID
	for _, genre := range []string{"Jazz", "Blues", ""} {
		noErr(t, f.UpdateAlbum(f.ctx, models.UpdateAlbumInput{ID: album, Genre: &genre, Year: ptr(1999)}))
		equal(t, "sent", f.push(&track, id), models.ICloudEdit{Genre: &genre})
	}

	// A song that comes into such an album isn't edited by that.
	noErr(t, f.UpdateAlbum(f.ctx, models.UpdateAlbumInput{ID: album, Genre: ptr("Soul")}))
	f.push(&track, id)
	other := remoteTrack(2, func(tags *models.ICloudTags) { tags.Genre = "" })
	otherID := f.importTracks(track, other)[1]
	equal(t, "genre of a new song", f.here(otherID).Genre, "Soul")
	equal(t, "unsynced", f.unsynced(), []int64{})
	f.setHere(otherID, "title", "New")
	equal(t, "sent", f.push(&other, otherID), models.ICloudEdit{Title: ptr("New")})
}

func TestAlbumEditedInAppleMusic(t *testing.T) {
	setup := func(t *testing.T) (f fixture, tracks []models.ICloudTrack, ids []int64, album models.Album) {
		f = newFixture(t)
		for n := range 3 {
			tracks = append(tracks, remoteTrack(n+1, func(tags *models.ICloudTags) { tags.Genre = "" }))
		}
		ids = f.importTracks(tracks...)
		noErr(t, os.WriteFile(f.staticPath+"/uploads/artwork/x.png", testdata(t, "cover.png"), 0o644))
		f.exec(`UPDATE songs SET artwork_path = NULL`)
		f.exec(`UPDATE albums SET artwork_path = 'uploads/artwork/x.png', genre = 'Jazz', year = 1999`)
		f.markAllSynced()
		for i := range tracks {
			f.push(&tracks[i], ids[i])
		}
		return f, tracks, ids, *f.readable(ids[0]).Album
	}
	albums := func(f fixture) int { return f.int(`SELECT COUNT(*) FROM albums`) }

	t.Run("all of it", func(t *testing.T) {
		f, tracks, ids, album := setup(t)
		f.setHere(ids[2], "title", "Mine")
		for i := range tracks {
			tracks[i].Tags.Album, tracks[i].Tags.AlbumArtist = "Renamed", "Simon & Garfunkel"
		}
		noErr(t, f.save(testAccount, models.ICloudChanges{Tracks: tracks}))
		changed, err := f.UpdateFromICloud(f.ctx, testAccount, tracks[0].ID)
		noErr(t, err)
		equal(t, "changed", changed, true)
		album.Name = "Renamed"
		for i, id := range ids {
			got := *f.readable(id).Album
			got.UpdatedAt = album.UpdatedAt
			equal(t, "album", got, album)
			equal(t, "album artist", f.here(id).AlbumArtist, "Simon, Garfunkel")
			equal(t, "changed by the others", f.edit(tracks[i]), false)
			equal(t, "album in the file", *f.fileTags(id).Album, "Renamed")
		}
		equal(t, "unsynced", f.unsynced(), ids[2:])
		equal(t, "sent", f.push(&tracks[2], ids[2]), models.ICloudEdit{Title: ptr("Mine")})
		equal(t, "albums", albums(f), 1)
	})

	t.Run("one song after the other", func(t *testing.T) {
		f, tracks, ids, album := setup(t)
		for i := range tracks {
			tracks[i].Tags.Album = "Renamed"
			equal(t, "changed", f.edit(tracks[i]), true)
			got := *f.readable(ids[i]).Album
			equal(t, "genre, year and artwork", []any{got.Genre, got.Year, got.ArtworkPath}, []any{album.Genre, album.Year, album.ArtworkPath})
			equal(t, "albums", albums(f), []int{2, 2, 1}[i])
		}
		equal(t, "unsynced", f.unsynced(), []int64{})
	})

	// A list that lacked the last song split the album, and the user completed its old half.
	t.Run("an album completed after most songs left it", func(t *testing.T) {
		f, tracks, ids, _ := setup(t)
		f.exec(`UPDATE albums SET artwork_path = NULL, genre = NULL, year = NULL`)
		for i := range tracks {
			f.push(&tracks[i], ids[i])
		}
		for i := range tracks[:2] {
			tracks[i].Tags.Album = "Renamed"
			f.edit(tracks[i])
		}
		album := *f.readable(ids[2]).Album
		f.exec(`UPDATE albums SET artwork_path = 'uploads/artwork/x.png', genre = 'Jazz', year = 1999 WHERE id = ?`, album.ID)
		f.push(&tracks[2], ids[2])
		tracks[2].Tags.Album = "Renamed"
		f.edit(tracks[2])
		for i, id := range ids {
			got := f.readable(id).Album
			equal(t, "artwork and year", []any{got.ArtworkPath, got.Year}, []any{ptr("uploads/artwork/x.png"), ptr(1999)})
			equal(t, "artwork in the file", f.fileTags(id).Artwork != nil, true)
			equal(t, "sent", f.push(&tracks[i], id), models.ICloudEdit{})
		}
		equal(t, "genre of a song without one", f.here(ids[0]).Genre, "")
		equal(t, "unsynced", f.unsynced(), []int64{})
		equal(t, "albums", albums(f), 1)
	})

	t.Run("to one with another genre", func(t *testing.T) {
		f, tracks, ids, _ := setup(t)
		other := f.album("Other", f.readable(ids[0]).Artists[0].ID)
		f.exec(`UPDATE albums SET genre = 'Blues' WHERE id = ?`, other)
		tracks[0].Tags.Album = "Other"
		f.edit(tracks[0])
		equal(t, "genre", f.here(ids[0]).Genre, "Jazz")
		equal(t, "unsynced", f.unsynced(), []int64{})
		equal(t, "sent", f.push(&tracks[0], ids[0]), models.ICloudEdit{})
	})

	t.Run("an album of the user stays", func(t *testing.T) {
		f, tracks, ids, _ := setup(t)
		f.exec(`DELETE FROM icloud_albums`)
		f.album("Renamed", f.readable(ids[0]).Artists[0].ID)
		for i := range tracks {
			tracks[i].Tags.Album = "Renamed"
			f.edit(tracks[i])
		}
		equal(t, "songs", f.int(`SELECT COUNT(*) FROM songs WHERE album_id = ?`, *f.readable(ids[0]).AlbumID), 3)
		equal(t, "albums", albums(f), 2)
	})

	t.Run("back to the name that the others still have there", func(t *testing.T) {
		f, tracks, ids, _ := setup(t)
		f.exec(`UPDATE albums SET name = 'Mine'`)
		f.push(&tracks[0], ids[0]) // The others aren't pushed yet.
		tracks[0].Tags.Album = "Album"
		f.edit(tracks[0])
		equal(t, "the edited song's album", f.readable(ids[0]).Album.Name, "Album")
		equal(t, "the others' album", f.readable(ids[1]).Album.Name, "Mine")
		equal(t, "unsynced", f.unsynced(), ids[1:])
		equal(t, "sent", f.push(&tracks[1], ids[1]), models.ICloudEdit{Album: ptr("Mine")})
	})

	t.Run("a song that isn't in Apple Music", func(t *testing.T) {
		f, tracks, ids, album := setup(t)
		mine := f.song(models.CreateSongInput{Name: "Mine", AlbumID: &album.ID})
		for i := range tracks {
			tracks[i].Tags.Album = "Renamed"
		}
		noErr(t, f.save(testAccount, models.ICloudChanges{Tracks: tracks}))
		f.edit(tracks[0])
		equal(t, "my song's album", f.readable(mine).Album.Name, "Album")
		equal(t, "the other's", f.readable(ids[0]).Album.Name, "Renamed")
	})
}

// setAlbum puts a song in an album by its name and artists.
func setAlbum(f fixture, tx *sql.Tx, songID int64, name string, artistIDs []int64) error {
	album, err := resolveOrCreateAlbum(f.ctx, tx, name, artistIDs, models.AlbumResolutionOpts{})
	if err != nil {
		return err
	}
	var albumID *int64
	if album != nil {
		albumID = &album.ID
	}
	_, err = tx.ExecContext(f.ctx, `UPDATE songs SET album_id = ? WHERE id = ?`, albumID, songID)
	return err
}
