package library

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"leaks-manager/internal/audio"
	"leaks-manager/internal/db"
	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

var (
	// ErrSongChanged means that a song doesn't have the file any more that it was compared with.
	ErrSongChanged = errors.New("the song's file changed in the meantime: check it again")
	// ErrNoOldFile means that an upgrade can't be undone.
	ErrNoOldFile = errors.New("the old file is gone, so this upgrade can't be undone")
)

// UpgradePartPrefix starts the names of copies in uploads/catalog that a crash can leave.
const UpgradePartPrefix = "upgrade-part-"

var uploadPrefix = regexp.MustCompile(`^\d+-[0-9a-f]{12}-`)

// ReplaceAudio gives a song another audio file and changes nothing else about it. newFile is
// a full path, whose extension fits the content; the file itself stays. oldPath is the stored
// path of the file that the song must still have. The song gets WAV and AIFF as ALAC, which
// sounds the same, takes all tags, and can be uploaded to iCloud.
//
// The new file is complete, with the song's tags, before the database points to it, and the
// old one only moves after that. So the song has a playable file at any moment.
func (l *Library) ReplaceAudio(ctx context.Context, songID int64, oldPath, newFile string, origin *CatalogOrigin) (err error) {
	lock := l.songFileLock(songID)
	lock.Lock()
	defer lock.Unlock()

	tags, oldFull, err := l.fileTags(ctx, songID)
	if err != nil {
		return err
	}
	part, err := copyForUpgrade(ctx, l.staticPath, newFile)
	if err != nil {
		return err
	}
	defer os.Remove(part) // fails harmlessly once it is moved
	before, err := metadata.Read(part)
	if err != nil {
		return err
	}
	if metadata.CanWrite(part) {
		if err := metadata.Transfer(part, oldFull, tags); err != nil {
			return fmt.Errorf("write the song's tags: %w", err)
		}
	}
	after, err := metadata.Read(part)
	if err != nil || math.Abs(deref(after.Duration)-deref(before.Duration)) > 0.5 {
		return errors.Join(errors.New("the new file was damaged while its tags were written"), err)
	}
	name := strings.TrimSuffix(uploadPrefix.ReplaceAllString(path.Base(oldPath), ""), path.Ext(oldPath)) + filepath.Ext(part)
	newPath, err := storage.Adopt(l.staticPath, storage.Songs, name, part)
	if err != nil {
		return err
	}

	heard := audioHash(ctx, oldFull)
	var replacedID int64
	var inMusicApp bool
	err = db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		song, err := audioOf(ctx, tx, songID)
		if err != nil {
			return err
		}
		if song.path != oldPath {
			return ErrSongChanged
		}
		inMusicApp = song.inMusicApp
		earlier, err := originOf(ctx, tx, songID)
		if err != nil {
			return err
		}
		var earlierJSON *string
		if earlier != nil {
			data, err := json.Marshal(earlier)
			if err != nil {
				return err
			}
			earlierJSON = new(string(data))
		}
		replacedID, err = insert(ctx, tx, `INSERT INTO replaced_files (song_id, path, new_path, duration, origin, replaced_at) VALUES (?, ?, ?, ?, ?, ?)`,
			songID, oldPath, newPath, song.duration, earlierJSON, now())
		if err != nil {
			return err
		}
		return setAudio(ctx, tx, songID, song, heard, newPath, after.Duration, cmp.Or(origin, earlier))
	})
	if err != nil {
		storage.CleanupFiles(l.staticPath, []string{newPath})
		return err
	}
	// The Music app may play the song from the old place.
	if !inMusicApp {
		if err := storage.MoveToReplaced(l.staticPath, oldPath, replacedID); err != nil {
			slog.WarnContext(ctx, "move a replaced file", "song", songID, "err", err)
		}
	}
	return nil
}

// audioHash returns "" for a file that can't be decoded. Then only its sound can be compared.
func audioHash(ctx context.Context, fullPath string) string {
	hash, err := audio.Hash(ctx, fullPath)
	if err != nil {
		slog.WarnContext(ctx, "identify the audio of a song", "err", err)
	}
	return hash
}

func copyForUpgrade(ctx context.Context, staticPath, from string) (string, error) {
	switch strings.ToLower(filepath.Ext(from)) {
	case ".wav", ".aif", ".aiff", ".aifc":
		part, err := writePart(staticPath, ".m4a", func(dst *os.File) error { return audio.WriteALAC(ctx, dst, from) })
		if !errors.Is(err, audio.ErrUnsupported) { // Surround sound stays as it is.
			return part, err
		}
	}
	src, err := os.Open(from)
	if err != nil {
		return "", err
	}
	defer src.Close()
	return writePart(staticPath, filepath.Ext(from), func(dst *os.File) error {
		_, err := io.Copy(dst, src)
		return err
	})
}

func writePart(staticPath, ext string, write func(dst *os.File) error) (string, error) {
	dst, err := os.CreateTemp(filepath.Join(staticPath, storage.UploadsRoot, string(storage.Catalog)), UpgradePartPrefix+"*"+ext)
	if err != nil {
		return "", err
	}
	if err := errors.Join(write(dst), dst.Chmod(0o644), dst.Sync(), dst.Close()); err != nil {
		os.Remove(dst.Name())
		return "", err
	}
	return dst.Name(), nil
}

type songAudio struct {
	path       string
	duration   *float64
	inMusicApp bool
}

func audioOf(ctx context.Context, q db.Querier, songID int64) (audio songAudio, err error) {
	err = q.QueryRowContext(ctx, `SELECT filepath, CAST(duration AS REAL), COALESCE(apple_music_id, '') != '' FROM songs WHERE id = ?`, songID).
		Scan(&audio.path, &audio.duration, &audio.inMusicApp)
	if errors.Is(err, sql.ErrNoRows) {
		err = fmt.Errorf("song %d not found", songID)
	}
	return audio, err
}

// setAudio also notes the audio that the song had, whose audioHash is heard, unless that is from an
// upgrade that iCloud never got. It writes none of the
// columns that the sync triggers watch: the song's values are still the same in Apple Music.
func setAudio(ctx context.Context, tx *sql.Tx, songID int64, before songAudio, heard, newPath string, duration *float64, origin *CatalogOrigin) error {
	if _, err := tx.ExecContext(ctx, `UPDATE songs SET filepath = ?, duration = ?, updated_at = ? WHERE id = ?`, newPath, duration, now(), songID); err != nil {
		return err
	}
	if err := saveOrigin(ctx, tx, songID, origin); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO earlier_audio (song_id, path, duration, hash) SELECT ?1, ?2, ?3, ?4
		WHERE NOT EXISTS (SELECT 1 FROM replaced_files WHERE song_id = ?1 AND new_path = ?2 AND NOT in_icloud)`,
		songID, before.path, before.duration, heard)
	if err != nil {
		return err
	}
	return wantICloudReplacement(ctx, tx, songID, before.path, newPath, int(math.Round(deref(before.duration)*1000)))
}

// AudioInICloud notes that iCloud may have a file as this song from now on.
func (l *Library) AudioInICloud(ctx context.Context, songID int64, relPath string) error {
	return audioInICloud(ctx, l.db, songID, relPath)
}

func audioInICloud(ctx context.Context, q db.Querier, songID int64, relPath string) error {
	_, err := q.ExecContext(ctx, `UPDATE replaced_files SET in_icloud = 1 WHERE song_id = ? AND new_path = ?`, songID, relPath)
	return err
}

type replacedFile struct {
	id               int64
	songID           *int64
	path, newPath    string
	duration         *float64
	origin           *string
	replacedAt       int64
	title, artist    string
	current, inMusic bool
	sent             bool // to iCloud, and nobody knows yet what became of it
}

func replacedFiles(ctx context.Context, q db.Querier, where string, args ...any) ([]replacedFile, error) {
	return queryAll(ctx, q, func(r *replacedFile) []any {
		return []any{&r.id, &r.songID, &r.path, &r.newPath, &r.duration, &r.origin, &r.replacedAt, &r.title, &r.artist, &r.current, &r.inMusic, &r.sent}
	}, `SELECT r.id, r.song_id, r.path, r.new_path, r.duration, r.origin, r.replaced_at, COALESCE(s.name, ''),
			COALESCE((SELECT group_concat(a.name, ', ' ORDER BY sa."order", a.id)
				FROM song_artists sa JOIN artists a ON a.id = sa.artist_id WHERE sa.song_id = s.id), ''),
			COALESCE(s.filepath = r.new_path, 0), COALESCE(s.apple_music_id, '') != '',
			r.path IN (SELECT data ->> '$.File' FROM icloud_new_versions)
		FROM replaced_files r LEFT JOIN songs s ON s.id = r.song_id WHERE r.deleted = 0 AND `+where+` ORDER BY r.id DESC`, args...)
}

// UndoReplaceAudio gives a song the file back that it had before its last upgrade.
func (l *Library) UndoReplaceAudio(ctx context.Context, songID int64) error {
	lock := l.songFileLock(songID)
	lock.Lock()
	err := l.undoReplaceAudio(ctx, songID)
	lock.Unlock()
	if err != nil {
		return err
	}
	// The details can be newer than the old file. A format without tags has none to update.
	if song, err := audioOf(ctx, l.db, songID); err == nil && metadata.CanWrite(song.path) {
		l.WriteSongMetadata(context.WithoutCancel(ctx), songID)
	}
	return nil
}

// UndoLeavesTwoTracks reports whether a new version of the song is on its way to iCloud, or there
// already, that an undo now makes useless. Nobody deletes it there.
func (l *Library) UndoLeavesTwoTracks(ctx context.Context, songID int64) (two bool, err error) {
	err = l.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM icloud_replacements WHERE song_id = ?1 AND state IN ('uploading', 'uploaded')
		AND had_file = (SELECT path FROM replaced_files WHERE song_id = ?1 ORDER BY id DESC LIMIT 1))`, songID).Scan(&two)
	return two, err
}

func (l *Library) undoReplaceAudio(ctx context.Context, songID int64) error {
	files, err := replacedFiles(ctx, l.db, `r.song_id = ?`, songID)
	if err != nil {
		return err
	}
	if len(files) == 0 || !files[0].current {
		return ErrNoOldFile
	}
	old := files[0]
	found := storage.FindReplaced(l.staticPath, old.path, old.id)
	if found == "" {
		return ErrNoOldFile
	}
	target, err := storage.UploadsFilePath(l.staticPath, old.path)
	if err != nil {
		return err
	}
	if found != target {
		if err := os.Rename(found, target); err != nil {
			return err
		}
	}
	var heard string
	if current, err := storage.UploadsFilePath(l.staticPath, old.newPath); err == nil {
		heard = audioHash(ctx, current)
	}
	var origin *CatalogOrigin
	if old.origin != nil {
		if err := json.Unmarshal([]byte(*old.origin), &origin); err != nil {
			return err
		}
	}
	err = db.InTx(ctx, l.db, func(tx *sql.Tx) error {
		song, err := audioOf(ctx, tx, songID)
		if err != nil {
			return err
		}
		if song.path != old.newPath {
			return ErrSongChanged
		}
		if err := setAudio(ctx, tx, songID, song, heard, old.path, old.duration, origin); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM replaced_files WHERE id = ?`, old.id)
		return err
	})
	if err != nil {
		return err
	}
	if !old.inMusic {
		l.dropUnusedFile(ctx, old.newPath)
	}
	return nil
}

// dropUnusedFile deletes an uploaded file unless a song has it, can get it back, or iCloud
// has it or is about to.
func (l *Library) dropUnusedFile(ctx context.Context, relPath string) {
	var used bool
	err := l.db.QueryRowContext(ctx, `SELECT ?1 = '' OR EXISTS (SELECT 1 FROM songs WHERE LTRIM(filepath, '/') = LTRIM(?1, '/'))
		OR EXISTS (SELECT 1 FROM replaced_files WHERE path = ?1 AND deleted = 0)
		OR EXISTS (SELECT 1 FROM icloud_new_versions WHERE data ->> '$.File' = ?1)
		OR EXISTS (SELECT 1 FROM icloud_replacements WHERE had_file = ?1 AND song_id IS NOT NULL)`, relPath).Scan(&used)
	if err == nil && !used {
		storage.CleanupFiles(l.staticPath, []string{relPath})
	}
}

// FinishUpgrades moves the old files that a crash, or a player that had them open, left
// where the songs were.
func (l *Library) FinishUpgrades(ctx context.Context) error {
	files, err := replacedFiles(ctx, l.db, `NOT EXISTS (SELECT 1 FROM songs WHERE filepath = r.path)`)
	if err != nil {
		return err
	}
	for _, file := range files {
		original, err := storage.UploadsFilePath(l.staticPath, file.path)
		if err != nil || file.inMusic || storage.FindReplaced(l.staticPath, file.path, file.id) != original {
			continue
		}
		if err := storage.MoveToReplaced(l.staticPath, file.path, file.id); err != nil {
			slog.WarnContext(ctx, "move a replaced file", "id", file.id, "err", err)
		}
	}
	return nil
}

// ReplacedFiles lists the old files that are still there, the newest first.
func (l *Library) ReplacedFiles(ctx context.Context) (models.ReplacedFiles, error) {
	result := models.ReplacedFiles{Songs: []models.ReplacedSong{}}
	files, err := replacedFiles(ctx, l.db, `1`)
	if err != nil {
		return result, err
	}
	for _, file := range files {
		info, err := os.Stat(storage.FindReplaced(l.staticPath, file.path, file.id))
		if err != nil {
			continue
		}
		switch {
		case file.inMusic:
			result.InMusicApp++
		case !file.sent:
			result.Files++
			result.Bytes += info.Size()
		}
		if file.current {
			result.Songs = append(result.Songs, models.ReplacedSong{SongID: *file.songID, Title: file.title, Artist: file.artist, ReplacedAt: file.replacedAt})
		}
	}
	return result, nil
}

// DeleteReplacedFiles deletes the old files, after which those upgrades can't be undone. It
// keeps the files that the Music app may play from their old place, and those that a push still
// has to compare with an upload.
func (l *Library) DeleteReplacedFiles(ctx context.Context) error {
	files, err := replacedFiles(ctx, l.db, `NOT EXISTS (SELECT 1 FROM songs WHERE filepath = r.path)`)
	if err != nil {
		return err
	}
	for _, file := range files {
		if file.inMusic || file.sent {
			continue
		}
		if err := l.deleteReplacedFile(ctx, file); err != nil {
			return err
		}
	}
	return nil
}

func (l *Library) deleteReplacedFile(ctx context.Context, file replacedFile) error {
	if file.songID != nil { // An undo may be moving it.
		lock := l.songFileLock(*file.songID)
		lock.Lock()
		defer lock.Unlock()
		still, err := replacedFiles(ctx, l.db, `r.id = ?`, file.id)
		if err != nil || len(still) == 0 || still[0].sent {
			return err
		}
	}
	if found := storage.FindReplaced(l.staticPath, file.path, file.id); found != "" {
		if err := os.Remove(found); err != nil {
			return err
		}
	}
	_, err := l.db.ExecContext(ctx, `UPDATE replaced_files SET deleted = 1 WHERE id = ?`, file.id)
	return err
}

// UpgradeSong is what a check for better versions needs to know about a song.
type UpgradeSong struct {
	ID            int64
	Title         string
	Artists       []string
	Album         string // or ""
	Path          string // stored
	Seconds       float64
	ArtworkPath   *string
	Origin        *CatalogOrigin
	InICloud      bool // with a known track
	MaybeInICloud bool // Apple has the song, but nobody knows as which track
	InMusicApp    bool
}

// UpgradeSongs returns the given songs, or all of them if there are none.
func (l *Library) UpgradeSongs(ctx context.Context, songIDs ...int64) ([]UpgradeSong, error) {
	ids, err := idList(nonNil(songIDs))
	if err != nil {
		return nil, err
	}
	songs, err := querySongsReadable(ctx, l.db, `WHERE json_array_length(?1) = 0 OR id IN (SELECT value FROM json_each(?1)) ORDER BY id`, ids)
	if err != nil {
		return nil, err
	}
	type state struct {
		id                    int64
		origin                CatalogOrigin
		inICloud, synced, sdk bool
	}
	states, err := queryAll(ctx, l.db, func(s *state) []any {
		return []any{&s.id, &s.origin.SpreadsheetID, &s.origin.SongKey, &s.origin.URL, &s.origin.Quality, &s.origin.Availability, &s.origin.Length,
			&s.inICloud, &s.synced, &s.sdk}
	}, `SELECT songs.id, COALESCE(spreadsheet_id, ''), COALESCE(song_key, ''), COALESCE(url, ''), COALESCE(quality, ''), COALESCE(availability, ''),
			COALESCE(length, ''), NOT (`+deletedInAppleMusic+`) AND (COALESCE(icloud_id, '') != ''
				OR EXISTS (SELECT 1 FROM icloud_tracks WHERE song_id = songs.id AND presence != 'gone')),
			COALESCE(synced, 0) = 1, COALESCE((SELECT apple_music_method FROM settings), '') = 'sdk'
		FROM songs LEFT JOIN catalog_downloads d ON d.song_id = songs.id`)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]state, len(states))
	for _, s := range states {
		byID[s.id] = s
	}
	all := make([]UpgradeSong, len(songs))
	for i, s := range songs {
		state := byID[s.ID]
		inMusicApp := deref(s.AppleMusicID) != ""
		all[i] = UpgradeSong{ID: s.ID, Title: s.Name, Path: s.Filepath, Seconds: deref(s.Duration), InMusicApp: inMusicApp, InICloud: state.inICloud,
			MaybeInICloud: !state.inICloud && !s.DeletedInAppleMusic && state.sdk && (state.synced || inMusicApp)}
		for _, a := range s.Artists {
			all[i].Artists = append(all[i].Artists, a.Name)
		}
		if s.Album != nil {
			all[i].Album = s.Album.Name
		}
		all[i].ArtworkPath = positive(s.ArtworkPath)
		if all[i].ArtworkPath == nil && s.Album != nil {
			all[i].ArtworkPath = positive(s.Album.ArtworkPath)
		}
		if state.origin.URL != "" {
			all[i].Origin = &state.origin
		}
	}
	return all, nil
}
