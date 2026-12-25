package library

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"leaks-manager/internal/db"
	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
)

// fields says which of a song's values something is about.
type fields uint8

const (
	titleField fields = 1 << iota
	artistField
	albumField
	albumArtistField
	genreField
	composerField
	yearField
	trackNumberField

	allFields fields = 1<<iota - 1
)

func (f fields) has(field fields) bool { return f&field != 0 }

func (f *fields) set(field fields, on bool) {
	*f &^= field
	if on {
		*f |= field
	}
}

func differences(a, b models.ICloudTags) (f fields) {
	f.set(titleField, a.Title != b.Title)
	f.set(artistField, a.Artist != b.Artist)
	f.set(albumField, a.Album != b.Album)
	f.set(albumArtistField, a.AlbumArtist != b.AlbumArtist)
	f.set(genreField, a.Genre != b.Genre)
	f.set(composerField, a.Composer != b.Composer)
	f.set(yearField, a.Year != b.Year)
	f.set(trackNumberField, a.TrackNumber != b.TrackNumber)
	return f
}

// fieldsOf returns the fields that e has a value for.
func fieldsOf(e models.ICloudEdit) (f fields) {
	f.set(titleField, e.Title != nil)
	f.set(artistField, e.Artist != nil)
	f.set(albumField, e.Album != nil)
	f.set(albumArtistField, e.AlbumArtist != nil)
	f.set(genreField, e.Genre != nil)
	f.set(composerField, e.Composer != nil)
	f.set(yearField, e.Year != nil)
	f.set(trackNumberField, e.TrackNumber != nil)
	return f
}

// copyTo puts the values of these fields in e, and leaves the others alone.
func (f fields) copyTo(e *models.ICloudEdit, tags models.ICloudTags) {
	copyIf(f.has(titleField), &e.Title, tags.Title)
	copyIf(f.has(artistField), &e.Artist, tags.Artist)
	copyIf(f.has(albumField), &e.Album, tags.Album)
	copyIf(f.has(albumArtistField), &e.AlbumArtist, tags.AlbumArtist)
	copyIf(f.has(genreField), &e.Genre, tags.Genre)
	copyIf(f.has(composerField), &e.Composer, tags.Composer)
	copyIf(f.has(yearField), &e.Year, tags.Year)
	copyIf(f.has(trackNumberField), &e.TrackNumber, tags.TrackNumber)
}

func copyIf[T any](wanted bool, to **T, value T) {
	if wanted {
		*to = &value
	}
}

// edit has the values of these fields.
func (f fields) edit(tags models.ICloudTags) *models.ICloudEdit {
	var e models.ICloudEdit
	f.copyTo(&e, tags)
	return &e
}

// songValues are the values that a song has in this app, as a push sends them.
type songValues struct {
	models.ICloudTags
	// own is what the song itself says. It is blank where the app fills a gap: with the artist
	// for the album artist, and with a single for the album. Only own can be the user's edit.
	own         models.ICloudTags
	song        models.SongReadable
	iCloudID    string
	synced      bool
	changeCount int64
}

func songValuesOf(ctx context.Context, q db.Querier, songID int64) (v songValues, err error) {
	song, err := getSongReadable(ctx, q, songID)
	if err != nil {
		return v, err
	}
	if song == nil {
		return v, fmt.Errorf("song %d not found", songID)
	}
	v = songValues{song: *song, iCloudID: deref(song.ICloudID), changeCount: song.ChangeCount}
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(synced, 0) = 1 FROM songs WHERE id = ?`, songID).Scan(&v.synced); err != nil {
		return v, err
	}
	album := deref(song.Album)
	v.own = models.ICloudTags{Title: song.Name, Artist: song.Artist, Album: album.Name, Genre: cmp.Or(deref(song.Genre), deref(album.Genre)),
		Year: deref(song.Year), TrackNumber: deref(song.TrackNumber)}
	if song.Album != nil {
		artists, err := getArtistsForAlbum(ctx, q, album.ID)
		if err != nil {
			return v, err
		}
		names := make([]string, len(artists))
		for i, a := range artists {
			names[i] = a.Name
		}
		v.own.AlbumArtist = strings.Join(names, ", ")
	}
	producers := make([]string, len(song.Producers))
	for i, p := range song.Producers {
		producers[i] = p.Name
	}
	v.own.Composer = strings.Join(producers, ", ")

	v.ICloudTags = v.own
	v.AlbumArtist = cmp.Or(v.AlbumArtist, v.Artist)
	if v.Album, err = effectiveAlbumName(ctx, q, *song); err != nil {
		return v, err
	}
	return v, nil
}

// changed returns what the user edited here since both sides agreed. A field that base lacks
// can be an edit, so it counts as one. If it is blank that is too little to clear it in Apple
// Music, except for the album: a song without one probably left it.
func (v songValues) changed(seen models.ICloudTags, base models.ICloudEdit) fields {
	agreed := v.own
	base.Apply(&agreed)
	unknown := allFields &^ fieldsOf(base) & (differences(v.own, models.ICloudTags{}) | albumField)
	f := differences(v.own, agreed) | unknown
	if v.Title == "" {
		f &^= titleField
	}
	if v.AlbumArtist == v.Artist && (seen.AlbumArtist == "" || seen.AlbumArtist == seen.Artist && !f.has(artistField)) {
		f &^= albumArtistField // It is the artist on both sides. Without one, Apple shows the artist.
	}
	return f & differences(v.ICloudTags, seen)
}

// followers returns the made-up values that a push has to update because of these edits. That
// is only right if Apple's value is made up the same way: another one is the user's.
func (v songValues) followers(edited fields, seen models.ICloudTags) (f fields) {
	f.set(albumArtistField, edited.has(artistField) && v.own.AlbumArtist == "" && seen.AlbumArtist == seen.Artist)
	f.set(albumField, edited.has(titleField) && v.own.Album == "" && seen.Album == singleName(seen.Title))
	return f & differences(v.ICloudTags, seen)
}

// icloudLink is a row of icloud_tracks.
type icloudLink struct {
	trackID string
	tags    models.ICloudTags
	seen    *models.ICloudTags
	base    models.ICloudEdit
	songID  *int64
	listed  bool
}

func queryICloudLink(ctx context.Context, q db.Querier, where string, args ...any) (*icloudLink, error) {
	var link icloudLink
	var tags string
	var seen, base *string
	err := q.QueryRowContext(ctx, `SELECT track_id, tags, seen, base, song_id, presence = 'listed' FROM icloud_tracks WHERE `+where, args...).
		Scan(&link.trackID, &tags, &seen, &base, &link.songID, &link.listed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal([]byte(tags), &link.tags)
	if err == nil && seen != nil {
		err = json.Unmarshal([]byte(*seen), &link.seen)
	}
	if err == nil && base != nil {
		err = json.Unmarshal([]byte(*base), &link.base)
	}
	return &link, err
}

func icloudLinkOf(ctx context.Context, q db.Querier, account, trackID string) (*icloudLink, error) {
	return queryICloudLink(ctx, q, `account = ? AND track_id = ?`, account, trackID)
}

// findICloudLink returns the song's track in the account, or nil.
func findICloudLink(ctx context.Context, q db.Querier, account string, songID int64) (*icloudLink, error) {
	return queryICloudLink(ctx, q, `account = ? AND song_id = ? ORDER BY presence = 'gone', rowid DESC LIMIT 1`, account, songID)
}

func saveBaselines(ctx context.Context, tx *sql.Tx, account, trackID string, seen models.ICloudTags, base models.ICloudEdit) error {
	seenJSON, err := json.Marshal(seen)
	if err != nil {
		return err
	}
	baseJSON, err := json.Marshal(base)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE icloud_tracks SET seen = ?, base = ?, attempts = 0, retry_at = 0, error = NULL
		WHERE account = ? AND track_id = ?`, string(seenJSON), string(baseJSON), account, trackID)
	return err
}

// UpdateFromICloud merges the user's edits in Apple Music into the song, field by field. It
// returns whether it changed the song.
//
// A field that was edited on one side only is taken from there, and where both sides were
// edited, this app's value wins. A baseline only moves on for the fields on which both sides
// agree now, so no edit is dropped or applied twice. A song with other edits stays unsynced.
//
// Known limit: if the answer to a pushed edit is lost, and the user undoes the edit here before
// the next sync, Apple's copy of it looks like an edit there and comes back.
func (l *Library) UpdateFromICloud(ctx context.Context, account, trackID string) (changed bool, err error) {
	var songID int64
	var renamed []int64
	err = db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		link, err := icloudLinkOf(ctx, tx, account, trackID)
		if err != nil || link == nil || link.songID == nil || link.seen == nil {
			return err
		}
		songID = *link.songID
		local, err := songValuesOf(ctx, tx, songID)
		if err != nil {
			return err
		}
		tags, seen := link.tags, *link.seen
		open := differences(local.ICloudTags, tags) // on the others, both sides are equal
		mine := local.changed(seen, link.base) & open
		theirs := differences(tags, seen) & open &^ mine

		if changed, renamed, err = applyICloudEdits(ctx, tx, account, local, tags, theirs, mine); err != nil {
			return err
		}
		merged := local
		if changed {
			if merged, err = songValuesOf(ctx, tx, songID); err != nil {
				return err
			}
			// The song can have had the genre of the album that it left. It keeps that if Apple
			// has a genre too, or will get this one.
			if !theirs.has(genreField) && (mine.has(genreField) || tags.Genre != "") && merged.own.Genre != local.own.Genre {
				if _, err := tx.ExecContext(ctx, `UPDATE songs SET genre = ? WHERE id = ?`, positive(&local.own.Genre), songID); err != nil {
					return err
				}
				if merged, err = songValuesOf(ctx, tx, songID); err != nil {
					return err
				}
			}
			if local.synced { // Last, because the sync triggers undo it.
				if err := markSynced(ctx, tx, songID); err != nil {
					return err
				}
			}
		}
		agreed := allFields &^ mine
		agreed.edit(tags).Apply(&seen)
		agreed.copyTo(&link.base, merged.own)
		return saveBaselines(ctx, tx, account, trackID, seen, link.base)
	})
	if err != nil {
		return false, err
	}
	if changed {
		for _, id := range append(renamed, songID) {
			l.WriteSongMetadata(context.WithoutCancel(ctx), id)
		}
	}
	return changed, nil
}

// applyICloudEdits takes over the fields in theirs from tags. mine has the fields that the
// user edited here. If it changed an album itself, it returns the other songs in it.
//
// Known limit: albums and artists are found by name without regard to case, so an edit in Apple
// Music that only changes the case of one doesn't come down.
func applyICloudEdits(ctx context.Context, tx *sql.Tx, account string, local songValues, tags models.ICloudTags, theirs, mine fields) (changed bool, renamed []int64, err error) {
	songID := local.song.ID
	for _, column := range []struct {
		field fields
		name  string
		value any
	}{
		{titleField, "name", positive(&tags.Title)},
		{genreField, "genre", positive(&tags.Genre)},
		{yearField, "year", positive(&tags.Year)},
		{trackNumberField, "track_number", positive(&tags.TrackNumber)},
	} {
		if !theirs.has(column.field) || column.field == titleField && tags.Title == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE songs SET `+column.name+` = ? WHERE id = ?`, column.value, songID); err != nil {
			return false, nil, err
		}
		changed = true
	}
	if theirs.has(artistField) {
		artistIDs, err := artistIDsByCredit(ctx, tx, tags.Artist)
		if err != nil {
			return false, nil, err
		}
		if err := replaceLinks(ctx, tx, songArtists, songID, artistIDs, now()); err != nil {
			return false, nil, err
		}
		changed = true
	}
	if theirs.has(composerField) {
		// Without producers here, the tag may just name composers.
		producerIDs, err := knownProducers(ctx, tx, tags.Composer)
		if err == nil && local.Composer != "" {
			producerIDs, err = findOrCreateProducers(ctx, tx, splitCredit(tags.Composer))
		}
		if err != nil {
			return false, nil, err
		}
		if len(producerIDs) > 0 || local.Composer != "" {
			if err := replaceLinks(ctx, tx, songProducers, songID, producerIDs, now()); err != nil {
				return false, nil, err
			}
			changed = true
		}
	}

	name := local.own.Album
	if theirs.has(albumField) {
		name = tags.Album
	}
	if theirs.has(albumField) || theirs.has(albumArtistField) && name != "" {
		// The album artist can be the user's edit here, or be the same on both sides although
		// it is written differently.
		var albumArtistIDs []int64
		if local.song.Album != nil && !theirs.has(albumArtistField) && (mine.has(albumArtistField) || tags.AlbumArtist != "") {
			artists, err := getArtistsForAlbum(ctx, tx, local.song.Album.ID)
			if err != nil {
				return false, nil, err
			}
			albumArtistIDs = artistIDsOf(artists)
		}
		if len(albumArtistIDs) == 0 {
			if albumArtistIDs, err = artistIDsByCredit(ctx, tx, tags.AlbumArtist); err != nil {
				return false, nil, err
			}
		}
		if renamed, err = moveToICloudAlbum(ctx, tx, account, local.song, name, albumArtistIDs, theirs); err != nil {
			return false, nil, err
		}
		changed = true
	}
	return changed, renamed, nil
}

// moveToICloudAlbum puts a song in an album, found or created by its name and artists. An
// album that the user edited in Apple Music for all of its songs at once is changed itself, and
// then moveToICloudAlbum returns the other songs in it. Otherwise it stays as it is, because
// other songs are in it. It also returns the other songs of an album that got something from
// the song's earlier one. edited has the fields that the user edited, for a song that was here.
func moveToICloudAlbum(ctx context.Context, tx *sql.Tx, account string, song models.SongReadable, name string, artistIDs []int64, edited fields) (renamed []int64, err error) {
	var albumID *int64
	name = strings.TrimSpace(name)
	if name != "" {
		if len(artistIDs) == 0 {
			// Only the lead artist, or each song with a guest would get an album of its own.
			artists, err := artistsByOwner(ctx, tx, songArtists, []int64{song.ID})
			if err != nil {
				return nil, err
			}
			artistIDs = artistIDsOf(artists[song.ID])
			artistIDs = artistIDs[:min(1, len(artistIDs))]
		}
		if len(artistIDs) == 0 {
			unknown, err := findOrCreateArtist(ctx, tx, "Unknown Artist")
			if err != nil {
				return nil, err
			}
			artistIDs = []int64{unknown}
		}
		album, err := findAlbum(ctx, tx, name, artistIDs)
		if err != nil {
			return nil, err
		}
		if album == nil && song.Album != nil {
			others, whole, err := editedAsAWhole(ctx, tx, account, song, edited)
			if err != nil {
				return nil, err
			}
			if whole {
				return editICloudAlbum(ctx, tx, account, song.Album.ID, name, artistIDs, others, edited)
			}
		}
		if album == nil {
			// It is the same album to the user, so what Apple doesn't have comes along.
			from := deref(song.Album)
			created, err := insertAlbum(ctx, tx, models.Album{Name: name, Genre: from.Genre, Year: from.Year,
				ArtworkPath: cmp.Or(from.ArtworkPath, song.ArtworkPath)}, artistIDs)
			if err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO icloud_albums (album_id) VALUES (?)`, created.ID); err != nil {
				return nil, err
			}
			album = &created
		} else if song.Album != nil && song.Album.ID != album.ID {
			// The other songs can have moved here before the user completed the earlier album, which
			// is about to disappear.
			if renamed, err = completeICloudAlbum(ctx, tx, album.ID, *song.Album, song.ID); err != nil {
				return nil, err
			}
		}
		albumID = &album.ID
	}
	if _, err := tx.ExecContext(ctx, `UPDATE songs SET album_id = ? WHERE id = ?`, albumID, song.ID); err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM albums WHERE id = ? AND id IN (SELECT album_id FROM icloud_albums)
		AND NOT EXISTS (SELECT 1 FROM songs WHERE album_id = albums.id)`, song.AlbumID)
	return renamed, err
}

// completeICloudAlbum gives an album that the sync created what it lacks and from has, if lastSong
// is the only one left in that. It returns the songs in the album if anything changed, which
// isn't an edit of theirs. So the genre only comes along if they all have one.
func completeICloudAlbum(ctx context.Context, tx *sql.Tx, albumID int64, from models.Album, lastSong int64) (songIDs []int64, err error) {
	type song struct {
		id     int64
		synced bool
	}
	songs, err := queryAll(ctx, tx, func(s *song) []any { return []any{&s.id, &s.synced} },
		`SELECT id, COALESCE(synced, 0) = 1 FROM songs WHERE album_id = ? ORDER BY id`, albumID)
	if err != nil {
		return nil, err
	}
	changed, err := queryFirst(ctx, tx, idDest, `UPDATE albums SET year = COALESCE(year, ?2), artwork_path = COALESCE(artwork_path, ?3),
			genre = COALESCE(genre, CASE WHEN NOT EXISTS (SELECT 1 FROM songs WHERE album_id = ?1 AND COALESCE(genre, '') = '') THEN ?4 END),
			updated_at = ?5
		WHERE id = ?1 AND id IN (SELECT album_id FROM icloud_albums) AND ?6 IN (SELECT album_id FROM icloud_albums)
			AND NOT EXISTS (SELECT 1 FROM songs WHERE album_id = ?6 AND id != ?7) AND (year IS NULL AND ?2 IS NOT NULL
			OR artwork_path IS NULL AND ?3 IS NOT NULL OR genre IS NULL AND ?4 IS NOT NULL)
		RETURNING id`, albumID, from.Year, from.ArtworkPath, from.Genre, now(), from.ID, lastSong)
	if err != nil || changed == nil {
		return nil, err
	}
	for _, s := range songs {
		if s.synced {
			if err := markSynced(ctx, tx, s.id); err != nil {
				return nil, err
			}
		}
		songIDs = append(songIDs, s.id)
	}
	return songIDs, nil
}

// editedAsAWhole reports whether all songs of the song's album have the same new album name and
// artist in Apple Music, and returns the other ones. It isn't so if one of them has an edit of
// these here that Apple doesn't have yet.
func editedAsAWhole(ctx context.Context, tx *sql.Tx, account string, song models.SongReadable, edited fields) (others []icloudLink, whole bool, err error) {
	link, err := findICloudLink(ctx, tx, account, song.ID)
	if err != nil || link == nil || edited.has(albumArtistField) && link.tags.AlbumArtist == "" {
		return nil, false, err // Without an album artist, each song has its own.
	}
	ids, err := queryAll(ctx, tx, idDest, `SELECT id FROM songs WHERE album_id = ? AND id != ? ORDER BY id`, song.Album.ID, song.ID)
	if err != nil {
		return nil, false, err
	}
	for _, id := range ids {
		other, err := findICloudLink(ctx, tx, account, id)
		if err != nil || other == nil || other.seen == nil || !other.listed ||
			differences(other.tags, link.tags)&edited&(albumField|albumArtistField) != 0 {
			return nil, false, err
		}
		values, err := songValuesOf(ctx, tx, id)
		if err != nil || values.changed(*other.seen, other.base)&edited&(albumField|albumArtistField) != 0 {
			return nil, false, err
		}
		others = append(others, *other)
	}
	return others, true, nil
}

// editICloudAlbum makes the user's edit of an album in Apple Music. others are its songs, except
// for the one that is being merged. Both sides then agree on the album of all of them.
func editICloudAlbum(ctx context.Context, tx *sql.Tx, account string, albumID int64, name string, artistIDs []int64, others []icloudLink, edited fields) (songIDs []int64, err error) {
	synced := map[int64]bool{}
	for _, link := range others {
		values, err := songValuesOf(ctx, tx, *link.songID)
		if err != nil {
			return nil, err
		}
		synced[*link.songID] = values.synced
	}
	ts := now()
	if edited.has(albumField) {
		if _, err := tx.ExecContext(ctx, `UPDATE albums SET name = ?, updated_at = ? WHERE id = ?`, name, ts, albumID); err != nil {
			return nil, err
		}
	}
	if edited.has(albumArtistField) {
		if err := replaceLinks(ctx, tx, albumArtists, albumID, artistIDs, ts); err != nil {
			return nil, err
		}
	}
	for _, link := range others {
		id, agreed := *link.songID, edited&(albumField|albumArtistField)
		values, err := songValuesOf(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		agreed.edit(link.tags).Apply(link.seen)
		agreed.copyTo(&link.base, values.own)
		if err := saveBaselines(ctx, tx, account, link.trackID, *link.seen, link.base); err != nil {
			return nil, err
		}
		if synced[id] {
			if err := markSynced(ctx, tx, id); err != nil {
				return nil, err
			}
		}
		songIDs = append(songIDs, id)
	}
	return songIDs, nil
}

// markSynced comes last in a transaction, because the sync triggers undo it.
func markSynced(ctx context.Context, tx *sql.Tx, songID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE songs SET synced = 1, updated_at = ? WHERE id = ?`, now(), songID)
	return err
}

// artistIDsByCredit finds or creates the artists that a credit names. A credit that is the
// name of a known artist is one artist, such as "Tyler, The Creator".
func artistIDsByCredit(ctx context.Context, tx *sql.Tx, credit string) ([]int64, error) {
	names := parseArtists(credit)
	if whole := strings.TrimSpace(credit); len(names) > 1 {
		artist, err := findArtistByName(ctx, tx, whole)
		if err != nil {
			return nil, err
		}
		if artist != nil {
			return []int64{artist.ID}, nil
		}
	}
	ids := []int64{}
	for _, name := range names {
		id, err := findOrCreateArtist(ctx, tx, name)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func splitCredit(credit string) []string {
	var names []string
	for name := range strings.SplitSeq(credit, ",") {
		if name = strings.TrimSpace(name); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// knownProducers returns the producers that a composer tag names, or none if the library
// doesn't know all of them: an incomplete list would later replace the tag in Apple Music.
func knownProducers(ctx context.Context, tx *sql.Tx, composer string) ([]int64, error) {
	names := splitCredit(composer)
	for _, name := range names {
		found, err := queryFirst(ctx, tx, idDest, `SELECT id FROM producers WHERE LOWER(name) = LOWER(?)`, name)
		if err != nil || found == nil {
			return nil, err
		}
	}
	return findOrCreateProducers(ctx, tx, names)
}

// keepCredits replaces the credits that the user didn't edit with how Apple Music writes
// them. The app only knows a list of artists, and would turn "A & B" into "A, B".
func keepCredits(ctx context.Context, q db.Querier, values songValues, tags *metadata.Tags) error {
	link, err := queryICloudLink(ctx, q, `song_id = ? AND track_id = ?`, values.song.ID, values.iCloudID)
	if err != nil || link == nil || link.seen == nil {
		return err
	}
	edited := values.changed(*link.seen, link.base)
	edited |= values.followers(edited, *link.seen)
	if !edited.has(artistField) && link.seen.Artist != "" {
		tags.Artist = link.seen.Artist
	}
	if !edited.has(albumArtistField) && link.seen.AlbumArtist != "" {
		tags.AlbumArtist = link.seen.AlbumArtist
	}
	return nil
}
