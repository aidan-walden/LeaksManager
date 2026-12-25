package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"

	"github.com/Eyevinn/mp4ff/mp4"

	"leaks-manager/internal/mp4box"
)

// The limits of an MP4 file's index. Only the few boxes that are needed are read, and only the
// description of the sound goes to a parser that builds objects.
const (
	maxBoxes            = 20_000
	maxTableBytes       = 16 << 20 // days of sound
	maxDescriptionBytes = 64 << 10
)

type boxReader struct{ mp4box.Reader }

// read returns a box's content after its version and flags.
func (b *boxReader) read(from mp4box.Box, limit int64) ([]byte, error) {
	size := from.Size()
	if size < 4 || size > limit {
		return nil, mp4box.ErrDamaged
	}
	content := make([]byte, size)
	if _, err := b.R.ReadAt(content, from.Start); err != nil {
		return nil, err
	}
	return content[4:], nil
}

// soundTrack finds the first track with sound: what describes it, and its packets.
func soundTrack(r io.ReaderAt, size int64) (*mp4.AudioSampleEntryBox, *packetTable, error) {
	b := &boxReader{mp4box.Reader{R: r, Size: size, Left: maxBoxes}}
	// A file that was cut off still has a usable index in front of the sound.
	top, err := b.Find(mp4box.Box{End: size})
	moov, ok := top["moov"]
	if !ok {
		if err == nil {
			err = ErrUnsupported
		}
		return nil, nil, err
	}
	if _, fragmented := top["moof"]; fragmented {
		return nil, nil, ErrUnsupported
	}
	for offset := moov.Start; ; {
		track, err := b.Next(offset, moov.End)
		if errors.Is(err, io.EOF) {
			return nil, nil, errors.New("the file has no audio in it")
		} else if err != nil {
			return nil, nil, err
		}
		offset = track.End
		if track.Kind == "mvex" {
			return nil, nil, ErrUnsupported // fragments
		}
		if track.Kind != "trak" {
			continue
		}
		inner := map[string]mp4box.Box{"": track}
		found := true
		for _, kind := range []string{"", "mdia", "minf", "stbl"} {
			parent, ok := inner[kind]
			if found = ok; !found {
				break
			}
			if inner, err = b.Find(parent); err != nil {
				return nil, nil, err
			}
		}
		if !found {
			continue
		}
		entry, err := b.soundEntry(inner["stsd"])
		if err != nil {
			return nil, nil, err
		}
		if entry == nil {
			continue // a cover video, or chapters
		}
		table, err := b.packetTable(inner)
		return entry, table, err
	}
}

// soundEntry decodes a track's description, and returns nil if that isn't of sound.
func (b *boxReader) soundEntry(stsd mp4box.Box) (*mp4.AudioSampleEntryBox, error) {
	if stsd.Kind == "" || stsd.Size() < 16 {
		return nil, nil
	}
	first, err := b.Next(stsd.Start+8, stsd.End)
	if err != nil || first.Kind != "mp4a" && first.Kind != "alac" {
		return nil, nil
	}
	start := stsd.Start + 8
	if first.End-start > maxDescriptionBytes {
		return nil, mp4box.ErrDamaged
	}
	content := make([]byte, first.End-start)
	if _, err := b.R.ReadAt(content, start); err != nil {
		return nil, err
	}
	decoded, err := mp4.DecodeBox(0, bytes.NewReader(content))
	if err != nil {
		return nil, mp4box.ErrDamaged
	}
	entry, _ := decoded.(*mp4.AudioSampleEntryBox)
	return entry, nil
}

// packetTable says where a track's packets are.
type packetTable struct {
	r       io.ReaderAt
	total   uint32
	uniform uint32 // the size of all packets, or 0
	sizes   []byte // 4 bytes for each packet, if they differ
	runs    []byte // of chunks with equally many packets: 3 numbers of 4 bytes for each
	chunks  []byte // offsets
	width   int    // of an offset

	packet, chunk uint32 // how many were begun
	left          uint32 // packets of the current chunk
	offset        int64
	buf           []byte
}

func (b *boxReader) packetTable(boxes map[string]mp4box.Box) (*packetTable, error) {
	t := &packetTable{r: b.R, width: 4}
	stsz, err := b.read(boxes["stsz"], maxTableBytes)
	if err != nil {
		return nil, err
	}
	if len(stsz) < 8 {
		return nil, mp4box.ErrDamaged
	}
	t.uniform, t.total, t.sizes = binary.BigEndian.Uint32(stsz), binary.BigEndian.Uint32(stsz[4:]), stsz[8:]
	if t.uniform == 0 {
		t.total = min(t.total, uint32(len(t.sizes)/4))
	}
	if t.runs, err = b.read(boxes["stsc"], maxTableBytes); err != nil {
		return nil, err
	}
	offsets, ok := boxes["stco"]
	if !ok {
		offsets, t.width = boxes["co64"], 8
	}
	if t.chunks, err = b.read(offsets, maxTableBytes); err != nil {
		return nil, err
	}
	if len(t.runs) < 4 || len(t.chunks) < 4 {
		return nil, mp4box.ErrDamaged
	}
	t.runs, t.chunks = t.runs[4:], t.chunks[4:] // without the counts: the length says it
	return t, nil
}

// nextChunk moves on to the next chunk that has packets.
func (t *packetTable) nextChunk() error {
	for t.left == 0 {
		at := int(t.chunk) * t.width
		if at+t.width > len(t.chunks) || len(t.runs) < 12 {
			return io.EOF
		}
		if t.width == 4 {
			t.offset = int64(binary.BigEndian.Uint32(t.chunks[at:]))
		} else {
			t.offset = int64(binary.BigEndian.Uint64(t.chunks[at:]))
		}
		t.chunk++
		for len(t.runs) >= 24 && binary.BigEndian.Uint32(t.runs[12:]) <= t.chunk {
			t.runs = t.runs[12:]
		}
		t.left = binary.BigEndian.Uint32(t.runs[4:])
	}
	return nil
}

// Next reads the next packet, which stays valid until the one after it.
func (t *packetTable) Next() ([]byte, error) {
	if t.packet >= t.total {
		return nil, io.EOF
	}
	if err := t.nextChunk(); err != nil {
		return nil, err
	}
	size := t.uniform
	if size == 0 {
		size = binary.BigEndian.Uint32(t.sizes[4*t.packet:])
	}
	t.packet++
	t.left--
	if size > maxPacketBytes || t.offset < 0 {
		return nil, mp4box.ErrDamaged
	}
	if cap(t.buf) < int(size) {
		t.buf = make([]byte, size)
	}
	_, err := t.r.ReadAt(t.buf[:size], t.offset)
	t.offset += int64(size)
	if errors.Is(err, io.EOF) { // cut off
		return nil, io.EOF
	}
	return t.buf[:size], err
}
