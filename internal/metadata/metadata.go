// Package metadata reads and writes tags in audio files. It knows nothing about the
// database: internal/library decides which tags a song should carry.
package metadata

import (
	"cmp"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.senan.xyz/taglib"

	"leaks-manager/internal/models"
)

var errNotAudio = errors.New("not a readable audio file")

type Image struct {
	Data     []byte
	MimeType string
}

// Tags is what Write puts in a file. A zero field leaves the file's existing tag alone,
// because that tag may be the only copy of the value.
type Tags struct {
	Title       string
	Artist      string
	AlbumArtist string
	Album       string
	Genre       string
	Producers   string // TCOM in ID3, ©wrt in MP4, PRODUCER in Vorbis comments
	Year        int
	TrackNumber int
	TrackTotal  int
	Cover       *Image

	// ClearAlbumTags makes a zero Album, Genre, TrackNumber, TrackTotal or Cover remove
	// the file's tag instead. It is for a song whose album was deleted.
	ClearAlbumTags bool
}

// Read extracts tags and duration from an audio file. A missing value is nil.
func Read(fullPath string) (meta models.ExtractedMetadata, err error) {
	defer recoverTagLib(&err)

	ext, err := audioExt(fullPath)
	if err != nil {
		return meta, err
	}
	if !strings.EqualFold(ext, filepath.Ext(fullPath)) {
		// TagLib picks the format by extension, so read a copy that has the right one.
		tmp, err := os.CreateTemp("", "leaks-manager-*"+ext)
		if err != nil {
			return meta, err
		}
		defer os.Remove(tmp.Name())
		_, err = copyInto(tmp, fullPath)
		if err := errors.Join(err, tmp.Close()); err != nil {
			return meta, err
		}
		fullPath = tmp.Name()
	}
	props, err := readProperties(fullPath)
	if err != nil {
		return meta, err
	}
	tags, err := taglib.ReadTags(fullPath)
	if err != nil {
		return meta, err
	}

	meta.Title = optional(first(tags, taglib.Title))
	meta.Artist = optional(first(tags, taglib.Artist))
	meta.Album = optional(first(tags, taglib.Album))
	meta.Genre = optional(first(tags, taglib.Genre))
	meta.Year = optional(yearOf(first(tags, taglib.Date)))
	number, _, _ := strings.Cut(first(tags, taglib.TrackNumber), "/")
	if n, err := strconv.Atoi(strings.TrimSpace(number)); err == nil && n > 0 {
		meta.TrackNumber = &n
	}
	meta.Duration = optional(props.Length.Seconds())

	if len(props.Images) > 0 {
		data, err := taglib.ReadImage(fullPath)
		if err != nil {
			return models.ExtractedMetadata{}, err
		}
		if len(data) > 0 {
			meta.Artwork = &models.ArtworkData{
				Data:     base64.StdEncoding.EncodeToString(data),
				MimeType: imageMIME(data, props.Images[0].MIMEType),
			}
		}
	}
	return meta, nil
}

// CanWrite reports whether Write supports a file, going by its name.
func CanWrite(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp3", ".m4a", ".mp4", ".m4b", ".m4p", ".flac", ".ogg", ".oga":
		return true
	}
	return false
}

// Write merges tags into the file without re-encoding the audio. It replaces the file
// atomically: on failure the original is unchanged and no temporary file is left behind.
func Write(fullPath string, tags Tags) (err error) {
	ext := filepath.Ext(fullPath)
	if !CanWrite(fullPath) {
		return fmt.Errorf("writing support for %s not yet implemented", ext)
	}

	// TagLib picks the format by extension, so the copy gets the one that fits its content.
	ext, err = audioExt(fullPath)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(fullPath), ".tmp-*"+ext)
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // fails harmlessly once the file is renamed
	defer tmp.Close()

	mode, err := copyInto(tmp, fullPath)
	if err != nil {
		return err
	}
	if err := checkSpace(tmp, tags); err != nil {
		return err
	}
	if err := edit(tmp.Name(), tags); err != nil {
		return err
	}
	// The mode comes last because the original may be read-only.
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	// Windows can't rename an open file.
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), fullPath)
}

// audioExt returns the extension that matches the file's content. Downloads are often
// misnamed, such as an M4A called .mp3. It keeps the file's own extension when that fits or
// the content isn't recognised.
func audioExt(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var head [8]byte
	if _, err := io.ReadFull(f, head[:]); err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", err
	}

	ext := filepath.Ext(path)
	fits := func(exts ...string) string {
		if slices.Contains(exts, strings.ToLower(ext)) {
			return ext
		}
		return exts[0]
	}
	switch {
	case string(head[:4]) == "fLaC":
		return fits(".flac"), nil
	case string(head[:4]) == "OggS":
		return fits(".ogg", ".oga", ".opus"), nil
	case string(head[4:]) == "ftyp":
		return fits(".m4a", ".mp4", ".m4b", ".m4p"), nil
	case string(head[:3]) == "ID3":
		return fits(".mp3", ".flac", ".aac", ".wav", ".aiff", ".aif"), nil // ID3 can precede any of these
	}
	return ext, nil
}

func copyInto(dst *os.File, srcPath string) (os.FileMode, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return 0, err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return 0, err
	}
	_, err = io.Copy(dst, src)
	return info.Mode().Perm(), err
}

// checkSpace fails when the disk can't take the edited file. TagLib ignores short writes, so
// a full disk would otherwise replace the original with a truncated file. It fills the space
// and gives it back, because there is no portable way to ask for the free space.
func checkSpace(f *os.File, tags Tags) error {
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	headroom := 1 << 20 // text and padding
	if tags.Cover != nil {
		headroom += 2 * len(tags.Cover.Data) // base64 in Ogg
	}
	if _, err := f.Write(make([]byte, headroom)); err != nil {
		return err
	}
	return f.Truncate(size)
}

// edit applies tags to the file in place.
func edit(path string, tags Tags) (err error) {
	defer recoverTagLib(&err)

	props, err := readProperties(path)
	if err != nil {
		return err
	}
	existing, err := taglib.ReadTags(path)
	if err != nil {
		return err
	}
	edits, err := tagEdits(props.Format, existing, tags)
	if err != nil {
		return err
	}
	if len(edits) > 0 {
		if err := taglib.WriteTags(path, edits, 0); err != nil {
			return err
		}
	}
	return editCover(path, props.Images, tags)
}

// tagEdits returns the properties to change, where an empty value removes one. It leaves
// out those that already match, because any TagLib property write also normalizes
// unrelated tags.
func tagEdits(format string, existing map[string][]string, tags Tags) (map[string][]string, error) {
	// TagLib maps COMPOSER to TCOM and ©wrt. Its PRODUCER would be TIPL in ID3 and a
	// freeform atom in MP4.
	producerKey := taglib.Composer
	switch format {
	case "mpeg", "mp4":
	case "flac", "ogg":
		producerKey = taglib.Producer
	default:
		return nil, errNotAudio
	}

	edits := map[string][]string{}
	put := func(key, value string) {
		if old := existing[key]; len(old) > 1 || first(existing, key) != value {
			edits[key] = []string{value}
		}
	}
	set := func(key, value string, clearable bool) {
		if value != "" || clearable && tags.ClearAlbumTags {
			// The library uses vertical tabs to separate values and NUL to end them.
			put(key, strings.NewReplacer("\v", " ", "\x00", " ").Replace(value))
		}
	}
	set(taglib.Title, tags.Title, false)
	set(taglib.Artist, tags.Artist, false)
	set(taglib.AlbumArtist, tags.AlbumArtist, false)
	set(taglib.Album, tags.Album, true)
	set(taglib.Genre, tags.Genre, true)
	set(producerKey, tags.Producers, false)
	// A full date in the same year says more than the year does.
	if tags.Year > 0 && tags.Year != yearOf(first(existing, taglib.Date)) {
		put(taglib.Date, fmt.Sprintf("%04d", tags.Year))
	}

	if tags.TrackNumber > 0 || tags.TrackTotal > 0 || tags.ClearAlbumTags {
		const trackTotal, totalTracks = "TRACKTOTAL", "TOTALTRACKS"
		number, total, _ := strings.Cut(first(existing, taglib.TrackNumber), "/")
		total = cmp.Or(first(existing, trackTotal), first(existing, totalTracks), total)
		if tags.TrackNumber > 0 {
			number = strconv.Itoa(tags.TrackNumber)
		} else if tags.ClearAlbumTags {
			number = ""
		}
		if tags.TrackTotal > 0 {
			total = strconv.Itoa(tags.TrackTotal)
		} else if tags.ClearAlbumTags {
			total = ""
		}
		// ID3 and MP4 keep both halves in one field. TagLib drops an ID3 field with no
		// number when it saves, so there a lone total stays in TRACKTOTAL (a TXXX frame).
		if total != "" && (format == "mp4" || format == "mpeg" && number != "") {
			number = cmp.Or(number, "0") + "/" + total
			total = ""
		}
		put(taglib.TrackNumber, number)
		put(trackTotal, total)
		put(totalTracks, "")
	}
	return edits, nil
}

const frontCover = "Front Cover"

func editCover(path string, images []taglib.ImageDesc, tags Tags) error {
	covers := coverIndexes(images)

	if tags.Cover == nil || len(tags.Cover.Data) == 0 {
		if !tags.ClearAlbumTags {
			return nil
		}
		// Backwards, so that a removal doesn't shift the indexes still to come.
		for _, i := range slices.Backward(covers) {
			if err := taglib.WriteImageOptions(path, nil, i, "", "", ""); err != nil {
				return err
			}
		}
		return nil
	}

	index := 0
	if len(covers) > 0 {
		index = covers[0]
	} else if len(images) > 0 {
		// Readers take the first image as the artwork, so the cover goes there and the
		// image it displaces moves to the end.
		data, err := taglib.ReadImage(path)
		if err != nil {
			return err
		}
		old := images[0]
		if err := taglib.WriteImageOptions(path, data, len(images), old.Type, old.Description, old.MIMEType); err != nil {
			return err
		}
	}
	cover := tags.Cover
	return taglib.WriteImageOptions(path, cover.Data, index, frontCover, "", imageMIME(cover.Data, cover.MimeType))
}

// coverIndexes finds the images that serve as the cover: the front covers, or without any,
// those of no particular type. MP4 images have no type, and many taggers write "Other".
func coverIndexes(images []taglib.ImageDesc) []int {
	var front, untyped []int
	for i, image := range images {
		switch image.Type {
		case frontCover:
			front = append(front, i)
		case "", "Other":
			untyped = append(untyped, i)
		}
	}
	if len(front) > 0 {
		return front
	}
	return untyped
}

// readProperties fails for a file without audio. TagLib accepts any content in an .mp3, and
// its frame search can mistake other data for a zero-length ADTS stream. A zero length alone
// is not an error: fragmented MP4 files have one.
func readProperties(path string) (taglib.Properties, error) {
	props, err := taglib.ReadProperties(path)
	if err != nil {
		return props, err
	}
	if props.Length == 0 && (props.SampleRate == 0 || props.Format == "aac") {
		return props, errNotAudio
	}
	return props, nil
}

// recoverTagLib turns a panic into an error. The library panics when the WASM module returns
// a bad pointer or runs out of memory, and one bad file must not end the app.
func recoverTagLib(err *error) {
	if r := recover(); r != nil {
		*err = fmt.Errorf("taglib: %v", r)
	}
}

// imageMIME prefers the type the data shows, because declared types are often wrong.
func imageMIME(data []byte, declared string) string {
	if mime := http.DetectContentType(data); strings.HasPrefix(mime, "image/") {
		return mime
	}
	return declared
}

func first(tags map[string][]string, key string) string {
	if values := tags[key]; len(values) > 0 {
		return values[0]
	}
	return ""
}

func yearOf(date string) int {
	year, err := strconv.Atoi(date[:min(4, len(date))])
	if err != nil {
		return 0
	}
	return max(year, 0)
}

func optional[T comparable](value T) *T {
	var zero T
	if value == zero {
		return nil
	}
	return &value
}

// Properties describes how a file is encoded.
type Properties struct {
	Codec      string // such as "MP3", or "" if unknown
	Lossless   bool
	Kbps       int
	Channels   int
	SampleRate int // Hz
	Seconds    float64
}

// ReadProperties reads how a file is encoded, without decoding it. The file must have the
// extension that fits its content.
func ReadProperties(fullPath string) (p Properties, err error) {
	defer recoverTagLib(&err)
	props, err := readProperties(fullPath)
	if err != nil {
		return p, err
	}
	p = Properties{Kbps: int(props.BitRate), Channels: int(props.Channels), SampleRate: int(props.SampleRate), Seconds: props.Length.Seconds()}
	switch cmp.Or(props.InnerCodec, props.Format) {
	case "mpeg":
		p.Codec = "MP3"
	case "aac":
		p.Codec = "AAC"
	case "alac":
		p.Codec, p.Lossless = "ALAC", true
	case "flac":
		p.Codec, p.Lossless = "FLAC", true
	case "wav", "pcm": // TagLib says pcm for AIFF too.
		p.Codec, p.Lossless = "WAV", true
		if strings.EqualFold(filepath.Ext(fullPath), ".aiff") {
			p.Codec = "AIFF"
		}
	case "vorbis":
		p.Codec = "Vorbis"
	case "opus":
		p.Codec = "Opus"
	}
	return p, nil
}
