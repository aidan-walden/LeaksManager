// Package audio decodes songs and compares two files of the same one: whether they hold the
// same recording, which of them is longer, and which sounds better. It needs no CGO.
//
// Downloads are untrusted, so everything here is limited in time and memory.
package audio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"

	"github.com/Eyevinn/mp4ff/mp4"
	"recursiveai.org/go/oneaudio"

	sdkmp4 "github.com/SyngUp/amcore-hiro-go/mp4"
)

// ErrUnsupported means that the app can't decode a file, which says nothing about its sound.
var ErrUnsupported = errors.New("the app can't decode this audio format")

// decoder gives a file's samples, interleaved, until io.EOF.
type decoder interface {
	Format() oneaudio.Format // only the rate and the channels are used
	Read(dst []float32) (frames int, err error)
}

// open recognizes the file by its content.
func open(f *os.File) (decoder, error) {
	var head [12]byte
	if _, err := io.ReadFull(f, head[:]); err != nil {
		return nil, fmt.Errorf("read the file: %w", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	kind := string(head[:4]) + string(head[8:])
	switch {
	case string(head[4:8]) == "ftyp":
		return openMP4(f)
	case kind == "RIFFWAVE", kind == "RF64WAVE", kind == "FORMAIFF", kind == "FORMAIFC":
		return openPCM(f, head[0] == 'F')
	}
	stream, err := oneaudio.Open(f)
	if errors.Is(err, errors.ErrUnsupported) {
		return nil, ErrUnsupported
	}
	return stream, err
}

// --- WAV and AIFF ---

type pcmDecoder struct {
	r             io.Reader
	format        oneaudio.Format
	order         binary.ByteOrder
	bytes         int // per sample
	float, offset bool
	buf           []byte
}

func openPCM(f *os.File, aiff bool) (decoder, error) {
	d := &pcmDecoder{order: binary.LittleEndian}
	if aiff {
		d.order = binary.BigEndian
	}
	order := d.order // of the chunks: AIFC can hold little-endian samples
	for offset, chunks := int64(12), 0; chunks < 1000; chunks++ {
		var header [8]byte
		if _, err := f.ReadAt(header[:], offset); err != nil {
			break
		}
		size := int64(order.Uint32(header[4:]))
		body := io.NewSectionReader(f, offset+8, size)
		switch string(header[:4]) {
		case "fmt ", "COMM":
			var info [40]byte
			n, _ := io.ReadFull(body, info[:])
			if err := d.configure(info[:n], aiff); err != nil {
				return nil, err
			}
		case "data", "SSND":
			if d.bytes == 0 {
				return nil, ErrUnsupported
			}
			if aiff { // It starts with an offset and a block size.
				body = io.NewSectionReader(f, offset+16, size-8)
			}
			if size == math.MaxUint32 { // RF64, or a stream of unknown length
				body = io.NewSectionReader(f, offset+8, math.MaxInt64-offset-8)
			}
			d.r = body
			return d, nil
		}
		offset += 8 + size + size%2
	}
	return nil, errors.New("the file has no audio in it")
}

func (d *pcmDecoder) configure(info []byte, aiff bool) error {
	if len(info) < 16 {
		return errors.New("the file is damaged")
	}
	var bits int
	if aiff {
		d.format.Channels = int(d.order.Uint16(info))
		bits = int(d.order.Uint16(info[6:]))
		if len(info) < 18 {
			return errors.New("the file is damaged")
		}
		// An 80-bit float.
		exponent := int(d.order.Uint16(info[8:])&0x7FFF) - 16383 - 63
		d.format.SampleRate = int(math.Ldexp(float64(d.order.Uint64(info[10:])), exponent))
		if len(info) >= 22 {
			switch string(info[18:22]) {
			case "NONE", "twos":
			case "sowt":
				d.order = binary.LittleEndian
			case "fl32", "FL32", "fl64", "FL64":
				d.float = true
			default:
				return ErrUnsupported
			}
		}
	} else {
		kind := d.order.Uint16(info)
		if kind == 0xFFFE && len(info) >= 26 {
			kind = d.order.Uint16(info[24:]) // the format proper of an extensible header
		}
		if kind != 1 && kind != 3 {
			return ErrUnsupported
		}
		d.float = kind == 3
		d.format.Channels = int(d.order.Uint16(info[2:]))
		d.format.SampleRate = int(d.order.Uint32(info[4:]))
		bits = int(d.order.Uint16(info[14:]))
		d.offset = bits == 8
	}
	d.bytes = (bits + 7) / 8
	if d.bytes < 1 || d.bytes > 4 && !(d.float && d.bytes == 8) || d.float && d.bytes < 4 {
		return ErrUnsupported
	}
	return nil
}

func (d *pcmDecoder) Format() oneaudio.Format { return d.format }

func (d *pcmDecoder) Read(dst []float32) (int, error) {
	frame := d.bytes * d.format.Channels
	if want := len(dst) / d.format.Channels * frame; cap(d.buf) < want {
		d.buf = make([]byte, want)
	}
	n, err := io.ReadFull(d.r, d.buf[:len(dst)/d.format.Channels*frame])
	if frames := n / frame; frames > 0 {
		for i := range frames * d.format.Channels {
			dst[i] = d.sample(d.buf[i*d.bytes:])
		}
		return frames, nil
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = io.EOF
	}
	return 0, err
}

func (d *pcmDecoder) sample(b []byte) float32 {
	switch {
	case d.float && d.bytes == 8:
		return float32(math.Float64frombits(d.order.Uint64(b)))
	case d.float:
		return math.Float32frombits(d.order.Uint32(b))
	case d.offset:
		return float32(int(b[0])-128) / 128
	}
	var v uint32
	for i := range d.bytes { // the most significant byte first
		at := d.bytes - 1 - i
		if d.order == binary.ByteOrder(binary.BigEndian) {
			at = i
		}
		v = v<<8 | uint32(b[at])
	}
	return float32(int32(v<<(32-8*d.bytes))) / (1 << 31)
}

// --- M4A ---

// packetDecoder decodes an M4A file's packets, which can be AAC or ALAC.
type packetDecoder struct {
	next   func() ([]byte, error)
	aac    oneaudio.Decoder
	alac   *sdkmp4.ALACDecoder
	format oneaudio.Format

	pcm     []float32
	pending []float32 // the part of pcm that wasn't read yet
	last    int       // the length of the last packet's part of pcm
	damaged int       // packets in a row
}

const (
	maxPacketBytes   = 1 << 20
	maxDamagedInARow = 50
)

func openMP4(f *os.File) (decoder, error) {
	file, err := mp4.DecodeFile(f, mp4.WithDecodeMode(mp4.DecModeLazyMdat))
	if err != nil {
		return nil, fmt.Errorf("the file is a damaged MP4 file: %w", err)
	}
	if file.Moov == nil || file.IsFragmented() {
		return nil, ErrUnsupported
	}
	for _, track := range file.Moov.Traks {
		if track.Mdia == nil || track.Mdia.Minf == nil || track.Mdia.Minf.Stbl == nil || track.Mdia.Minf.Stbl.Stsd == nil {
			continue
		}
		table := track.Mdia.Minf.Stbl
		for _, entry := range table.Stsd.Children {
			if sound, ok := entry.(*mp4.AudioSampleEntryBox); ok && table.Stsz != nil {
				d := &packetDecoder{next: packets(f, table)}
				return d, d.configure(sound)
			}
		}
	}
	return nil, errors.New("the file has no audio in it")
}

func (d *packetDecoder) configure(entry *mp4.AudioSampleEntryBox) (err error) {
	switch {
	case entry.Type() == "mp4a" && entry.Esds != nil && entry.Esds.DecConfigDescriptor != nil &&
		entry.Esds.DecConfigDescriptor.DecSpecificInfo != nil:
		d.aac, err = oneaudio.NewDecoder(oneaudio.AAC, entry.Esds.DecConfigDescriptor.DecSpecificInfo.DecConfig)
		if errors.Is(err, errors.ErrUnsupported) {
			return ErrUnsupported
		}
		if err == nil {
			d.format = d.aac.Format()
			d.pcm = make([]float32, d.aac.MaxFrames()*d.format.Channels)
		}
		return err
	case entry.Type() == "alac" && entry.Alac != nil:
		box := entry.Alac
		params := sdkmp4.ALACParams{MaxSamplesPerFrame: box.FrameLength, SampleSize: box.BitDepth, RiceHistoryMult: box.Pb,
			RiceInitialHistory: box.Mb, RiceLimit: box.Kb, Channels: box.NumChannels, SampleRate: box.SampleRate}
		if d.alac, err = sdkmp4.NewALACDecoder(params); err != nil {
			return err
		}
		d.format = oneaudio.Format{SampleRate: int(params.SampleRate), Channels: int(params.Channels)}
		d.pcm = make([]float32, int(params.MaxSamplesPerFrame)*d.format.Channels)
		return nil
	}
	return ErrUnsupported
}

func (d *packetDecoder) Format() oneaudio.Format { return d.format }

func (d *packetDecoder) Read(dst []float32) (int, error) {
	for len(d.pending) == 0 {
		packet, err := d.next()
		if err != nil {
			return 0, err
		}
		if err := d.decode(packet); err != nil {
			// A damaged packet is silence, but a file full of them isn't audio.
			if d.damaged++; d.damaged > maxDamagedInARow {
				return 0, err
			}
			d.pending = d.pcm[:d.last]
			clear(d.pending)
			continue
		}
		d.damaged, d.last = 0, len(d.pending)
	}
	n := copy(dst[:len(dst)/d.format.Channels*d.format.Channels], d.pending)
	d.pending = d.pending[n:]
	return n / d.format.Channels, nil
}

func (d *packetDecoder) decode(packet []byte) error {
	channels := d.format.Channels
	if d.aac != nil {
		frames, err := d.aac.Decode(packet, d.pcm)
		d.pending = d.pcm[:max(frames, 0)*channels]
		return err
	}
	planes, frames, err := d.alac.DecodePacket(packet)
	if err != nil {
		return err
	}
	scale := float32(math.Ldexp(1, 1-int(d.alac.Params().SampleSize)))
	for channel, plane := range planes[:channels] {
		for i, v := range plane[:frames] {
			d.pcm[i*channels+channel] = float32(v) * scale
		}
	}
	d.pending = d.pcm[:frames*channels]
	return nil
}

// packets reads a track's packets one after another.
func packets(f io.ReaderAt, table *mp4.StblBox) func() ([]byte, error) {
	var chunks []mp4.Chunk
	var left uint32 // packets of the current chunk
	var offset uint64
	var buf []byte
	sample, total := uint32(0), table.Stsz.GetNrSamples()
	started := false
	return func() ([]byte, error) {
		if !started {
			started = true
			var err error
			if total == 0 {
				return nil, io.EOF
			}
			if chunks, err = table.GetContainingChunks(1, total); err != nil {
				return nil, err
			}
		}
		for left == 0 {
			if len(chunks) == 0 || sample >= total {
				return nil, io.EOF
			}
			var err error
			if table.Stco != nil {
				offset, err = table.Stco.GetOffset(int(chunks[0].ChunkNr))
			} else {
				offset, err = table.Co64.GetOffset(int(chunks[0].ChunkNr))
			}
			if err != nil {
				return nil, err
			}
			left, chunks = chunks[0].NrSamples, chunks[1:]
		}
		if sample >= total {
			return nil, io.EOF
		}
		sample++
		left--
		size := table.Stsz.GetSampleSize(int(sample))
		if size > maxPacketBytes {
			return nil, errors.New("the file is damaged")
		}
		if cap(buf) < int(size) {
			buf = make([]byte, size)
		}
		_, err := f.ReadAt(buf[:size], int64(offset))
		offset += uint64(size)
		if errors.Is(err, io.EOF) { // cut off
			return nil, io.EOF
		}
		return buf[:size], err
	}
}
