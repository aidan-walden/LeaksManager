// Package audiofile checks and names songs that come from outside the app.
package audiofile

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"leaks-manager/internal/metadata"
)

// ErrWebPage means that a host sent a page instead of the file.
var ErrWebPage = errors.New("the file is a web page, not a song")

// Format is what a file's content shows it to be.
type Format struct {
	Ext string
	// CanTag is false for formats that metadata.Write doesn't support.
	CanTag bool
}

// sniff identifies a file by its content, because names and types from a host prove
// nothing. It fails for anything that isn't a song.
func sniff(f io.ReadSeeker) (Format, error) {
	head := make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return Format{}, fmt.Errorf("read the file: %w", err)
	}
	head = head[:n]
	at := func(i int, magic string) bool {
		return len(head) >= i+len(magic) && string(head[i:i+len(magic)]) == magic
	}

	switch {
	case at(0, "fLaC"):
		return Format{".flac", true}, nil
	case at(0, "OggS"):
		// The first page holds the codec's header.
		if bytes.Contains(head, []byte("\x01vorbis")) {
			return Format{".ogg", true}, nil
		}
		if bytes.Contains(head, []byte("OpusHead")) {
			return Format{".opus", false}, nil
		}
		return Format{}, errors.New("the file is an Ogg file without Vorbis or Opus audio")
	case at(4, "ftyp"):
		if at(8, "M4A") || at(8, "M4B") {
			return Format{".m4a", true}, nil
		}
		video, err := hasVideoTrack(f)
		if err != nil {
			return Format{}, err
		}
		if video {
			return Format{}, errors.New("the file is a video, not a song")
		}
		return Format{".m4a", true}, nil
	case at(0, "RIFF") && at(8, "WAVE"), at(0, "RF64") && at(8, "WAVE"):
		return Format{".wav", false}, nil
	case at(0, "FORM") && (at(8, "AIFF") || at(8, "AIFC")):
		return Format{".aiff", false}, nil
	case at(0, "ID3"), len(head) >= 2 && head[0] == 0xFF && head[1]&0xE0 == 0xE0 && head[1]&0x06 != 0:
		return Format{".mp3", true}, nil // layer bits of zero would be AAC
	case at(0, "PK\x03\x04"), at(0, "Rar!"), at(0, "7z\xBC\xAF"):
		return Format{}, errors.New("the file is an archive, not a single song")
	case at(0, "\x1A\x45\xDF\xA3"):
		return Format{}, errors.New("the file is a video, not a song")
	case strings.HasPrefix(http.DetectContentType(head), "text/html"):
		return Format{}, ErrWebPage
	}
	return Format{}, errors.New("the file isn't in a supported audio format")
}

// hasVideoTrack looks for a video handler in the MP4 file's index.
func hasVideoTrack(f io.ReadSeeker) (bool, error) {
	const maxIndex = 64 << 20
	offset := int64(0)
	for range 10_000 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return false, err
		}
		var header [16]byte
		if _, err := io.ReadFull(f, header[:8]); err != nil {
			break // the end of the file
		}
		size, headerSize := int64(binary.BigEndian.Uint32(header[:4])), int64(8)
		if size == 1 {
			if _, err := io.ReadFull(f, header[8:]); err != nil {
				break
			}
			size, headerSize = int64(binary.BigEndian.Uint64(header[8:])), 16
		}
		if string(header[4:8]) == "moov" {
			index, err := io.ReadAll(io.LimitReader(f, min(max(size-headerSize, 0), maxIndex)))
			if err != nil {
				return false, err
			}
			// A handler box is its name, 8 bytes of version and padding, then the type.
			for rest := index; ; {
				i := bytes.Index(rest, []byte("hdlr"))
				if i < 0 || len(rest) < i+16 {
					return false, nil
				}
				if string(rest[i+12:i+16]) == "vide" {
					return true, nil
				}
				rest = rest[i+4:]
			}
		}
		if size < headerSize || offset+size < offset {
			break // the last box, or a broken one
		}
		offset += size
	}
	return false, errors.New("the file is a damaged MP4 file")
}

// Check makes sure that the file at path is a song that can be imported. It renames the
// file to have the extension that fits its content, which TagLib needs, and returns the new
// path.
func Check(path string) (Format, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return Format{}, path, err
	}
	format, err := sniff(f)
	if err := errors.Join(err, f.Close()); err != nil {
		return format, path, err
	}
	named := path + format.Ext
	if err := os.Rename(path, named); err != nil {
		return format, path, err
	}
	if _, err := metadata.Read(named); err != nil {
		return format, named, errors.New("the file is damaged or has no audio in it")
	}
	return format, named, nil
}

var extension = regexp.MustCompile(`\.[A-Za-z0-9]{2,5}$`)

// SafeName makes a host's file name fit for every platform's file system, with the
// extension that the content calls for. The rest of the name stays, because producers are
// matched from it.
func SafeName(name, ext string) string {
	name = extension.ReplaceAllString(name, "")
	name = strings.Map(func(r rune) rune {
		switch {
		case strings.ContainsRune(`/\:*?"<>|`, r):
			return '_'
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == utf8.RuneError:
			return -1
		}
		return r
	}, name)
	for len(name) > 150 { // most file systems take 255 bytes, and storage adds a prefix
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	name = strings.Trim(name, " .")
	if name == "" {
		name = "song"
	}
	return name + ext
}
