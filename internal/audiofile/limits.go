package audiofile

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"

	"leaks-manager/internal/mp4box"
)

// TagLib builds an object for every box, frame, block, comment and value. A download of a few
// megabytes that has nothing else in it takes a lot of time and memory, until the limits in
// internal/metadata stop it. The usual ones are found here first, by counting the parts. It
// doesn't matter if a crafted file gets around that. Songs have a few dozen, and only covers
// are large.
const (
	maxParts     = 20_000
	maxBoxes     = 1_000_000 // Some M4A files have several for every packet of audio.
	maxTextBytes = 1 << 20
	maxTagBytes  = 256 << 20 // with covers
)

var errOverfull = errors.New("the file has far too many tags in it")

// checkParts refuses a file with far too many parts. It doesn't look for other damage.
func checkParts(f io.ReaderAt, size int64, ext string) error {
	c := &partCounter{f: f, size: size}
	switch ext {
	case ".m4a":
		return c.mp4()
	case ".flac":
		return c.flac()
	case ".ogg", ".opus":
		return c.ogg()
	case ".wav", ".aiff":
		return c.riff(ext == ".aiff")
	}
	if err := c.id3(0, size); err != nil {
		return err
	}
	return c.ape()
}

type partCounter struct {
	f           io.ReaderAt
	size        int64
	parts, text int64
}

// add counts a part, and its size unless it is one that TagLib leaves in one piece.
func (c *partCounter) add(text int64) error {
	c.parts++
	c.text += text
	if c.parts > maxParts || c.text > maxTextBytes {
		return errOverfull
	}
	return nil
}

// read returns less than n bytes at the end of the file.
func (c *partCounter) read(offset, n int64) ([]byte, error) {
	if n = min(n, c.size-offset); offset < 0 || n <= 0 {
		return nil, nil
	}
	if n > maxTagBytes {
		return nil, errOverfull
	}
	data := make([]byte, n)
	got, err := c.f.ReadAt(data, offset)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return data[:got], err
}

// --- MP4 ---

// The boxes that TagLib looks into, and how much comes before the boxes in them.
var mp4Containers = map[string]int64{"moov": 0, "udta": 0, "mdia": 0, "meta": 4, "ilst": 0, "stbl": 0,
	"minf": 0, "moof": 0, "traf": 0, "trak": 0, "stsd": 8}

func (c *partCounter) mp4() error {
	r := &mp4box.Reader{R: c.f, Size: c.size, Left: maxBoxes}
	err := c.boxes(r, mp4box.Box{End: c.size}, 0)
	if r.Left < 0 {
		return errOverfull
	}
	if errors.Is(err, errOverfull) {
		return err
	}
	return nil // Other damage is for TagLib to judge.
}

func (c *partCounter) boxes(r *mp4box.Reader, parent mp4box.Box, depth int) error {
	if depth > 32 {
		return errOverfull
	}
	for offset := parent.Start; ; {
		child, err := r.Next(offset, parent.End)
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		skip, container := mp4Containers[child.Kind]
		if parent.Kind == "ilst" { // a tag, which has its values in it
			skip, container = 0, true
			text := child.Size()
			if child.Kind == "covr" {
				text = 0
			}
			if err := c.add(text); err != nil {
				return err
			}
		}
		if container {
			inner := child
			inner.Start += skip
			// Damage in a box doesn't end the search in the ones after it.
			if err := c.boxes(r, inner, depth+1); errors.Is(err, errOverfull) {
				return err
			}
			if child.Kind == "meta" { // QuickTime's has no version in front
				if err := c.boxes(r, child, depth+1); errors.Is(err, errOverfull) {
					return err
				}
			}
		}
		offset = child.End
	}
}

// --- ID3 ---

// id3 checks the tag at offset, if there is one.
func (c *partCounter) id3(offset, end int64) error {
	header, err := c.read(offset, 10)
	if err != nil || len(header) < 10 || string(header[:3]) != "ID3" {
		return err
	}
	version, flags := header[3], header[5]
	size := syncSafe(header[6:])
	tag, err := c.read(offset+10, min(size, end-offset-10))
	if err != nil {
		return err
	}
	if flags&0x80 != 0 && version < 4 {
		tag = bytes.ReplaceAll(tag, []byte{0xFF, 0}, []byte{0xFF})
	}
	at := 0
	if flags&0x40 != 0 && len(tag) >= 4 { // an extended header
		if at = int(syncSafe(tag)); version == 3 {
			at = int(binary.BigEndian.Uint32(tag)) + 4
		}
	}
	return c.frames(tag, at, version, 0)
}

func (c *partCounter) frames(tag []byte, at int, version byte, depth int) error {
	name, head := 4, 10
	if version < 3 {
		name, head = 3, 6
	}
	for at >= 0 && at+head < len(tag) && tag[at] != 0 {
		id := string(tag[at : at+name])
		var size int
		switch {
		case version < 3:
			size = int(tag[at+3])<<16 | int(tag[at+4])<<8 | int(tag[at+5])
		case version == 3:
			size = int(binary.BigEndian.Uint32(tag[at+4:]))
		default:
			size = int(syncSafe(tag[at+4:]))
			// iTunes wrote ordinary numbers, which TagLib recognizes the same way.
			if plain := int(binary.BigEndian.Uint32(tag[at+4:])); size > 127 && !frameAt(tag, at+head+size) && frameAt(tag, at+head+plain) {
				size = plain
			}
		}
		if size <= 0 {
			return nil
		}
		content := tag[at+head : min(at+head+size, len(tag))]
		text := int64(len(content))
		switch id {
		case "APIC", "PIC", "GEOB", "PRIV", "MCDI", "UFID":
			text = 0
		case "CHAP", "CTOC": // They have frames in them, which can be pictures.
			if depth > 8 {
				return errOverfull
			}
			fields := chapterFields(id, content)
			if err := c.frames(content, fields, version, depth+1); err != nil {
				return err
			}
			text = int64(fields)
		}
		if err := c.add(text); err != nil {
			return err
		}
		at += head + size
	}
	return nil
}

// chapterFields returns how much comes before the frames in a chapter or a table of contents.
func chapterFields(id string, content []byte) int {
	at := bytes.IndexByte(content, 0) + 1 // after its name
	if id == "CHAP" {
		at += 16 // when it starts and ends
	} else if at += 2; at <= len(content) { // flags, and how many names follow
		for range content[at-1] {
			at += bytes.IndexByte(content[min(at, len(content)):], 0) + 1
		}
	}
	return min(at, len(content))
}

func frameAt(tag []byte, at int) bool {
	if at < 0 || at+4 > len(tag) {
		return false
	}
	for _, b := range tag[at : at+4] {
		if (b < 'A' || b > 'Z') && (b < '0' || b > '9') {
			return false
		}
	}
	return true
}

// syncSafe reads a number that has 7 bits in each byte, or an ordinary one if it doesn't.
func syncSafe(b []byte) int64 {
	if b[0]|b[1]|b[2]|b[3] >= 0x80 {
		return int64(binary.BigEndian.Uint32(b))
	}
	return int64(b[0])<<21 | int64(b[1])<<14 | int64(b[2])<<7 | int64(b[3])
}

// --- APE, which some MP3 files have at the end ---

func (c *partCounter) ape() error {
	for _, end := range []int64{c.size, c.size - 128} { // in front of an old ID3 tag
		footer, err := c.read(end-32, 32)
		if err != nil {
			return err
		}
		if len(footer) < 32 || string(footer[:8]) != "APETAGEX" {
			continue
		}
		size := int64(binary.LittleEndian.Uint32(footer[12:]))
		tag, err := c.read(max(end-size, 0), size)
		if err != nil {
			return err
		}
		for len(tag) > 8 {
			length, flags := int64(binary.LittleEndian.Uint32(tag)), tag[4]
			key := bytes.IndexByte(tag[8:], 0)
			if key < 0 {
				break
			}
			tag = tag[8+key+1:]
			length = min(length, int64(len(tag)))
			text := length
			if flags&6 == 2 { // binary, like a cover
				text = 0
			}
			if err := c.add(text); err != nil {
				return err
			}
			tag = tag[length:]
		}
	}
	return nil
}

// --- FLAC and Ogg ---

func (c *partCounter) flac() error {
	for offset, last := int64(4), false; !last; {
		header, err := c.read(offset, 4)
		if err != nil {
			return err
		}
		if len(header) < 4 {
			return nil
		}
		if err := c.add(0); err != nil {
			return err
		}
		size := int64(header[1])<<16 | int64(header[2])<<8 | int64(header[3])
		if header[0]&0x7F == 4 {
			comments, err := c.read(offset+4, size)
			if err != nil {
				return err
			}
			if err := c.comments(comments); err != nil {
				return err
			}
		}
		last = header[0]&0x80 != 0
		offset += 4 + size
	}
	return nil
}

// comments counts Vorbis comments. A cover can be one, so their size doesn't matter.
func (c *partCounter) comments(data []byte) error {
	skip := func() bool {
		if len(data) < 4 {
			return false
		}
		size := int64(binary.LittleEndian.Uint32(data)) + 4
		data = data[min(size, int64(len(data))):]
		return true
	}
	if !skip() || len(data) < 4 { // the name of the encoder
		return nil
	}
	count := binary.LittleEndian.Uint32(data)
	data = data[4:]
	for ; count > 0 && skip(); count-- {
		if err := c.add(0); err != nil {
			return err
		}
	}
	return nil
}

func (c *partCounter) ogg() error {
	var packet []byte
	packets := 0
	for offset := int64(0); ; {
		header, err := c.read(offset, 27+255)
		if err != nil {
			return err
		}
		if len(header) < 27 || string(header[:4]) != "OggS" || len(header) < 27+int(header[26]) {
			return nil
		}
		if err := c.add(0); err != nil {
			return err
		}
		segments := header[27 : 27+int(header[26])]
		body := offset + 27 + int64(len(segments))
		for _, size := range segments {
			if packets == 1 { // the comments
				part, err := c.read(body, int64(size))
				if err != nil {
					return err
				}
				if packet = append(packet, part...); len(packet) > maxTagBytes {
					return errOverfull
				}
			}
			body += int64(size)
			if size == 255 {
				continue
			}
			if packets++; packets == 2 {
				for _, magic := range []string{"\x03vorbis", "OpusTags"} {
					if rest, ok := bytes.CutPrefix(packet, []byte(magic)); ok {
						return c.comments(rest)
					}
				}
				return nil
			}
		}
		offset = body
	}
}

// --- WAV and AIFF ---

func (c *partCounter) riff(big bool) error {
	order := binary.ByteOrder(binary.LittleEndian)
	if big {
		order = binary.BigEndian
	}
	for offset := int64(12); ; {
		header, err := c.read(offset, 8)
		if err != nil {
			return err
		}
		if len(header) < 8 {
			return nil
		}
		size := int64(order.Uint32(header[4:]))
		text := int64(0)
		switch string(header[:4]) {
		case "ID3 ", "id3 ":
			if err := c.id3(offset+8, offset+8+size); err != nil {
				return err
			}
		case "LIST": // Only one kind has tags in it.
			if kind, err := c.read(offset+8, 4); err != nil {
				return err
			} else if string(kind) == "INFO" {
				text = min(size, c.size)
			}
		case "NAME", "AUTH", "(c) ", "ANNO", "COMT":
			text = min(size, c.size)
		}
		if err := c.add(text); err != nil {
			return err
		}
		offset += 8 + size + size%2
	}
}
