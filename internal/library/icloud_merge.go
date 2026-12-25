package library

import (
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

// fields says which of a song's values something is about, or all of them.
type fields struct {
	title, artist, album, albumArtist, genre, composer, year, trackNumber bool
}

var allFields = fields{true, true, true, true, true, true, true, true}

func differences(a, b models.ICloudTags) fields {
	return fields{a.Title != b.Title, a.Artist != b.Artist, a.Album != b.Album, a.AlbumArtist != b.AlbumArtist,
		a.Genre != b.Genre, a.Composer != b.Composer, a.Year != b.Year, a.TrackNumber != b.TrackNumber}
}

// edit has the values of these fields.
func (f fields) edit(tags models.ICloudTags) *models.ICloudEdit {
	return &models.ICloudEdit{
		Title: pick(f.title, tags.Title), Artist: pick(f.artist, tags.Artist), Album: pick(f.album, tags.Album),
		AlbumArtist: pick(f.albumArtist, tags.AlbumArtist), Genre: pick(f.genre, tags.Genre), Composer: pick(f.composer, tags.Composer),
		Year: pick(f.year, tags.Year), TrackNumber: pick(f.trackNumber, tags.TrackNumber),
	}
}

func pick[T any](wanted bool, value T) *T {
	if !wanted {
		return nil
	}
	return &value
}

// without returns the fields that are in f and not in g.
func (f fields) without(g fields) fields {
	return fields{f.title && !g.title, f.artist && !g.artist, f.album && !g.album, f.albumArtist && !g.albumArtist,
		f.genre && !g.genre, f.composer && !g.composer, f.year && !g.year, f.trackNumber && !g.trackNumber}
}

// songValues are the values that a song has in this app, as a push sends them.
type songValues struct {
	models.ICloudTags
	song        models.SongReadable
	iCloudID    string
	synced      bool
	changeCount int64
	// These values come from other ones, so they can change without the user editing them.
	ownSingle        bool // the album is made up from the title
	albumGenre       bool // the genre is the album's
	artistsFromTrack bool // the album artist is the song's artist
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
	v.Title, v.Artist = song.Name, song.Artist
	v.Year, v.TrackNumber = deref(song.Year), deref(song.TrackNumber)
	if v.Album, err = effectiveAlbumName(ctx, q, *song); err != nil {
		return v, err
	}
	album := deref(song.Album)
	v.ownSingle = album.Name == "" && v.Album != ""
	v.Genre = deref(song.Genre)
	if v.Genre == "" {
		v.Genre = deref(album.Genre)
		v.albumGenre = v.Genre != ""
	}
	if song.Album != nil {
		artists, err := getArtistsForAlbum(ctx, q, album.ID)
		if err != nil {
			return v, err
		}
		names := make([]string, len(artists))
		for i, a := range artists {
			names[i] = a.Name
		}
		v.AlbumArtist = strings.Join(names, ", ")
	}
	if v.AlbumArtist == "" {
		v.AlbumArtist, v.artistsFromTrack = v.Artist, true
	}
	producers := make([]string, len(song.Producers))
	for i, p := range song.Producers {
		producers[i] = p.Name
	}
	v.Composer = strings.Join(producers, ", ")
	return v, nil
}

// changed returns what the user edited here since both sides agreed. A value that follows
// from others only counts if Apple had the earlier one from this app too.
func (v songValues) changed(seen, base models.ICloudTags) fields {
	f := differences(v.ICloudTags, base)
	f.title = f.title && v.Title != ""
	if v.ownSingle {
		f.album = f.album && base.Album != "" && seen.Album == base.Album
	}
	if v.albumGenre {
		f.genre = f.genre && base.Genre != "" && seen.Genre == base.Genre
	}
	if v.artistsFromTrack {
		f.albumArtist = f.albumArtist && base.AlbumArtist == base.Artist && seen.AlbumArtist == base.AlbumArtist
	}
	if seen.AlbumArtist == "" && v.AlbumArtist == v.Artist {
		f.albumArtist = false // Without an album artist, Apple shows the artist.
	}
	return f
}

// icloudLink is a row of icloud_tracks.
type icloudLink struct {
	trackID    string
	tags       models.ICloudTags
	seen, base *models.ICloudTags
	songID     *int64
}

const linkCols = `track_id, tags, seen, base, song_id`

func queryICloudLink(ctx context.Context, q db.Querier, where string, args ...any) (*icloudLink, error) {
	var link icloudLink
	var tags string
	var seen, base *string
	err := q.QueryRowContext(ctx, `SELECT `+linkCols+` FROM icloud_tracks WHERE `+where, args...).
		Scan(&link.trackID, &tags, &seen, &base, &link.songID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal([]byte(tags), &link.tags)
	for _, snapshot := range []struct {
		from *string
		to   **models.ICloudTags
	}{{seen, &link.seen}, {base, &link.base}} {
		if err == nil && snapshot.from != nil {
			err = json.Unmarshal([]byte(*snapshot.from), snapshot.to)
		}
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

func saveBaselines(ctx context.Context, tx *sql.Tx, account, trackID string, seen, base *models.ICloudTags) error {
	seenJSON, err := snapshotJSON(seen)
	if err != nil {
		return err
	}
	baseJSON, err := snapshotJSON(base)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE icloud_tracks SET seen = ?, base = ?, attempts = 0, retry_at = 0, error = NULL
		WHERE account = ? AND track_id = ?`, seenJSON, baseJSON, account, trackID)
	return err
}

func snapshotJSON(tags *models.ICloudTags) (*string, error) {
	if tags == nil {
		return nil, nil
	}
	b, err := json.Marshal(tags)
	return new(string(b)), err
}

// UpdateFromICloud merges the user's edits in Apple Music into the song, field by field. It
// returns whether it changed the song.
//
// A field that was edited on one side only is taken from there, and where both sides were
// edited, this app's value wins. A baseline only moves on for the fields on which both sides
// agree now, so no edit is dropped or applied twice. A song with other edits stays unsynced.
func (l *Library) UpdateFromICloud(ctx context.Context, account, trackID string) (changed bool, err error) {
	var songID int64
	err = db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		changed = false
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
		mine := allFields // Without a baseline, any of them can be an edit.
		if link.base != nil {
			mine = local.changed(seen, *link.base)
		}
		equal := allFields.without(differences(local.ICloudTags, tags))
		mine = mine.without(equal)
		theirs := differences(tags, seen).without(mine).without(equal)

		if changed, err = applyICloudEdits(ctx, tx, local, tags, theirs, mine); err != nil {
			return err
		}
		merged := local
		if changed {
			if merged, err = songValuesOf(ctx, tx, songID); err != nil {
				return err
			}
			if local.synced { // Last, because the sync triggers undo it.
				if err := markSynced(ctx, tx, songID); err != nil {
					return err
				}
			}
		}
		agreed := allFields.without(mine)
		agreed.edit(tags).Apply(&seen)
		base := link.base
		if base != nil {
			agreed.edit(merged.ICloudTags).Apply(base)
		} else if mine == (fields{}) {
			base = &merged.ICloudTags
		}
		return saveBaselines(ctx, tx, account, trackID, &seen, base)
	})
	if err != nil {
		return false, err
	}
	if changed {
		l.WriteSongMetadata(context.WithoutCancel(ctx), songID)
	}
	return changed, nil
}

// applyICloudEdits takes over the fields in theirs from tags. mine has the fields that the
// user edited here.
func applyICloudEdits(ctx context.Context, tx *sql.Tx, local songValues, tags models.ICloudTags, theirs, mine fields) (changed bool, err error) {
	songID := local.song.ID
	set := func(column string, value any) error {
		changed = true
		_, err := tx.ExecContext(ctx, `UPDATE songs SET `+column+` = ? WHERE id = ?`, value, songID)
		return err
	}
	if theirs.title && tags.Title != "" {
		if err := set("name", tags.Title); err != nil {
			return false, err
		}
	}
	if theirs.genre {
		if err := set("genre", positive(&tags.Genre)); err != nil {
			return false, err
		}
	}
	if theirs.year {
		if err := set("year", positive(&tags.Year)); err != nil {
			return false, err
		}
	}
	if theirs.trackNumber {
		if err := set("track_number", positive(&tags.TrackNumber)); err != nil {
			return false, err
		}
	}
	if theirs.artist {
		artistIDs, err := artistIDsByCredit(ctx, tx, tags.Artist)
		if err != nil {
			return false, err
		}
		if err := replaceLinks(ctx, tx, songArtists, songID, artistIDs, now()); err != nil {
			return false, err
		}
		changed = true
	}
	if theirs.composer {
		// Without producers here, the tag may just name composers.
		producerIDs, err := knownProducers(ctx, tx, tags.Composer)
		if err == nil && local.Composer != "" {
			producerIDs, err = findOrCreateProducers(ctx, tx, splitCredit(tags.Composer))
		}
		if err != nil {
			return false, err
		}
		if len(producerIDs) > 0 || local.Composer != "" {
			if err := replaceLinks(ctx, tx, songProducers, songID, producerIDs, now()); err != nil {
				return false, err
			}
			changed = true
		}
	}

	name := tags.Album
	if mine.album {
		name = deref(local.song.Album).Name
	}
	if theirs.album || theirs.albumArtist && name != "" {
		// The album artist can be the user's edit here, or be the same on both sides although
		// it is written differently.
		var albumArtistIDs []int64
		if local.song.Album != nil && !theirs.albumArtist && (mine.albumArtist || tags.AlbumArtist != "") {
			artists, err := getArtistsForAlbum(ctx, tx, local.song.Album.ID)
			if err != nil {
				return false, err
			}
			albumArtistIDs = artistIDsOf(artists)
		}
		if len(albumArtistIDs) == 0 {
			if albumArtistIDs, err = artistIDsByCredit(ctx, tx, tags.AlbumArtist); err != nil {
				return false, err
			}
		}
		if err := moveToICloudAlbum(ctx, tx, songID, name, albumArtistIDs); err != nil {
			return false, err
		}
		changed = true
	}
	return changed, nil
}

// moveToICloudAlbum puts a song in an album, found or created by its name and artists. It
// never changes an existing album, because other songs are in it.
func moveToICloudAlbum(ctx context.Context, tx *sql.Tx, songID int64, name string, artistIDs []int64) error {
	var albumID *int64
	if strings.TrimSpace(name) != "" {
		if len(artistIDs) == 0 {
			// Only the lead artist, or each song with a guest would get an album of its own.
			artists, err := artistsByOwner(ctx, tx, songArtists, []int64{songID})
			if err != nil {
				return err
			}
			artistIDs = artistIDsOf(artists[songID])
			artistIDs = artistIDs[:min(1, len(artistIDs))]
		}
		if len(artistIDs) == 0 {
			unknown, err := findOrCreateArtist(ctx, tx, "Unknown Artist")
			if err != nil {
				return err
			}
			artistIDs = []int64{unknown}
		}
		album, err := resolveOrCreateAlbum(ctx, tx, name, artistIDs, models.AlbumResolutionOpts{InheritArtworkFromSongID: &songID})
		if err != nil {
			return err
		}
		albumID = &album.ID
	}
	_, err := tx.ExecContext(ctx, `UPDATE songs SET album_id = ? WHERE id = ?`, albumID, songID)
	return err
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
func (l *Library) keepCredits(ctx context.Context, songID int64, tags *metadata.Tags) error {
	link, err := queryICloudLink(ctx, l.db, `song_id = ?1 AND track_id = (SELECT icloud_id FROM songs WHERE id = ?1)`, songID)
	if err != nil || link == nil || link.seen == nil || link.base == nil {
		return err
	}
	if tags.Artist == link.base.Artist && link.seen.Artist != "" {
		tags.Artist = link.seen.Artist
	}
	if tags.AlbumArtist == link.base.AlbumArtist && link.seen.AlbumArtist != "" {
		tags.AlbumArtist = link.seen.AlbumArtist
	}
	return nil
}
