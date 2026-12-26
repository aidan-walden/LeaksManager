package audiofile

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sample(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("../audio/testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func check(t *testing.T, data []byte) error {
	t.Helper()
	path := filepath.Join(t.TempDir(), "download-1")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, _, err := Check(path)
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("the check took %v", took)
	}
	return err
}

func atom(name string, body ...[]byte) []byte {
	content := bytes.Join(body, nil)
	return append(append(binary.BigEndian.AppendUint32(nil, uint32(8+len(content))), name...), content...)
}

func id3(version byte, frames []byte) []byte {
	n := len(frames)
	return append([]byte{'I', 'D', '3', version, 0, 0, byte(n >> 21 & 127), byte(n >> 14 & 127), byte(n >> 7 & 127), byte(n & 127)}, frames...)
}

func frame(id string, content []byte) []byte {
	n := len(content)
	return append(append([]byte(id), byte(n>>21&127), byte(n>>14&127), byte(n>>7&127), byte(n&127), 0, 0), content...)
}

func block(kind byte, content []byte) []byte {
	n := len(content)
	return append([]byte{kind, byte(n >> 16), byte(n >> 8), byte(n)}, content...)
}

func comments(values ...[]byte) []byte {
	out := binary.LittleEndian.AppendUint32(make([]byte, 4), uint32(len(values)))
	for _, v := range values {
		out = append(binary.LittleEndian.AppendUint32(out, uint32(len(v))), v...)
	}
	return out
}

// page is an Ogg page. TagLib doesn't look at the checksum.
func page(number uint32, packet []byte, more bool) []byte {
	out := append([]byte("OggS\x00\x00"), make([]byte, 12)...)
	out = binary.LittleEndian.AppendUint32(out, number)
	out = append(out, 0, 0, 0, 0)
	var segments []byte
	for left := len(packet); left >= 0; left -= 255 {
		if left == 0 && more {
			break
		}
		segments = append(segments, byte(min(left, 255)))
	}
	return append(append(append(out, byte(len(segments))), segments...), packet...)
}

func ape(items []byte) []byte {
	footer := binary.LittleEndian.AppendUint32([]byte("APETAGEX"), 2000)
	footer = binary.LittleEndian.AppendUint32(footer, uint32(len(items)+32))
	footer = binary.LittleEndian.AppendUint32(footer, 10)
	return append(append(items, footer...), make([]byte, 12)...)
}

// flacWith puts blocks after the one that describes the sound.
func flacWith(data, blocks []byte) []byte {
	return bytes.Join([][]byte{data[:4+4+34], blocks, data[4+4+34:]}, nil)
}

// A crafted file of a few megabytes made TagLib take minutes and gigabytes.
func TestCheckRefusesFilesWithTooManyParts(t *testing.T) {
	const size = 8 << 20
	tiny := func(b []byte) []byte { return bytes.Repeat(b, size/len(b)) }
	mp3, m4a, flac, vorbis, aiff := sample(t, "mp3-64.mp3"), sample(t, "aac.m4a"), sample(t, "flac.flac"), sample(t, "vorbis.ogg"), sample(t, "aiff.aiff")
	free := tiny(atom("free"))
	ftyp := atom("ftyp", []byte("M4A \x00\x00\x00\x00M4A "))
	values := make([][]byte, 1<<20)
	for i := range values {
		values[i] = []byte("a=b")
	}
	var pages []byte
	first := vorbis[:27+1+30]
	for i := range uint32(200_000) {
		pages = append(pages, page(i+1, make([]byte, 255), true)...)
	}
	wav := append([]byte("RIFF\xFF\xFF\xFF\x7FWAVE"), riffChunk("fmt ", make([]byte, 16))...)

	for name, data := range map[string][]byte{
		"boxes in moov":       append(append(ftyp, atom("moov", free)...), m4a...),
		"boxes in front":      append(append(ftyp, free...), m4a...),
		"boxes in a tag":      bytes.Join([][]byte{ftyp, atom("moov", atom("udta", atom("meta", make([]byte, 4), atom("ilst", atom("\xa9nam", tiny(atom("data"))))))), m4a}, nil),
		"boxes in QuickTime":  bytes.Join([][]byte{ftyp, atom("moov", atom("meta", atom("ilst", free))), m4a}, nil),
		"nested boxes":        bytes.Join([][]byte{ftyp, nested(100), m4a}, nil),
		"ID3 frames":          append(id3(4, tiny(frame("TXXX", []byte("\x00a")))), mp3...),
		"private ID3 frames":  append(id3(4, tiny(frame("PRIV", []byte("a")))), mp3...),
		"values in a frame":   append(id3(4, frame("TPE1", tiny([]byte("a\x00")))), mp3...),
		"old ID3 frames":      append(id3(2, tiny([]byte("TT2\x00\x00\x02\x00a"))), mp3...),
		"iTunes' frame sizes": append(id3(4, append([]byte("APIC\x00\x00\x01\x00\x00\x00"+strings.Repeat("a", 256)), tiny(frame("TXXX", []byte("\x00a")))...)), mp3...),
		"APE items":           append(mp3, ape(tiny([]byte("\x01\x00\x00\x00\x00\x00\x00\x00ab\x00c")))...),
		"APE before ID3v1":    append(append(mp3, ape(tiny([]byte("\x01\x00\x00\x00\x00\x00\x00\x00ab\x00c")))...), append([]byte("TAG"), make([]byte, 125)...)...),
		"FLAC blocks":         flacWith(flac, tiny(block(2, []byte("abcd")))),
		"FLAC comments":       flacWith(flac, block(4, comments(values...))),
		"Ogg comments":        append(first[:len(first):len(first)], oggPages(append([]byte("\x03vorbis"), comments(values...)...))...),
		"Ogg pages":           append(first[:len(first):len(first)], pages...),
		"WAV chunks":          append(wav, tiny([]byte("abcd\x00\x00\x00\x00"))...),
		"ID3 in a WAV":        append(wav, riffChunk("id3 ", id3(4, tiny(frame("TXXX", []byte("\x00a")))))...),
		"AIFF chunks":         append(aiff[:12:12], append(tiny([]byte("abcd\x00\x00\x00\x00")), aiff[12:]...)...),
	} {
		t.Run(name, func(t *testing.T) {
			if err := check(t, data); !errors.Is(err, errOverfull) {
				t.Errorf("the check of %d bytes gave %v", len(data), err)
			}
		})
	}
}

func nested(depth int) []byte {
	out := atom("free")
	for range depth {
		out = atom("moov", out)
	}
	return out
}

func riffChunk(name string, content []byte) []byte {
	return append(binary.LittleEndian.AppendUint32([]byte(name), uint32(len(content))), content...)
}

func oggPages(packet []byte) (out []byte) {
	const most = 255 * 255
	for i := uint32(1); ; i++ {
		if len(packet) < most {
			return append(out, page(i, packet, false)...)
		}
		out = append(out, page(i, packet[:most], true)...)
		packet = packet[most:]
	}
}

// plainFrame has a size that uses all bits, as before ID3v2.4.
func plainFrame(id string, content []byte) []byte {
	return append(append(binary.BigEndian.AppendUint32([]byte(id), uint32(len(content))), 0, 0), content...)
}

func TestCheckAllowsManyParts(t *testing.T) {
	picture := append([]byte("\x00image/jpeg\x00\x03\x00"), make([]byte, 300<<10)...)
	contents := []byte("toc\x00\x03\x08")
	var chapters []byte
	for i := range 8 {
		name := []byte{'c', byte('0' + i), 0}
		contents = append(contents, name...)
		chapters = append(chapters, plainFrame("CHAP", bytes.Join([][]byte{name, make([]byte, 16), plainFrame("TIT2", []byte("\x00Chapter")), plainFrame("APIC", picture)}, nil))...)
	}
	contents = append(contents, append(plainFrame("TIT2", []byte("\x00Contents")), plainFrame("APIC", append(picture, make([]byte, 1<<20)...))...)...)
	fragment := append(atom("moof", atom("mfhd", make([]byte, 8)), atom("traf", atom("tfhd", make([]byte, 8)), atom("tfdt", make([]byte, 8)), atom("trun", make([]byte, 8)))), atom("mdat", make([]byte, 4))...)
	wav := append([]byte("RIFF\xFF\xFF\xFF\x7FWAVE"), riffChunk("fmt ", []byte("\x01\x00\x01\x00\x44\xAC\x00\x00\x88\x58\x01\x00\x02\x00\x10\x00"))...)
	m4a := sample(t, "aac.m4a")
	for name, data := range map[string][]byte{
		"chapters with pictures":       append(id3(3, append(plainFrame("CTOC", contents), chapters...)), sample(t, "mp3-64.mp3")...),
		"a fragment for every packet":  append(m4a, bytes.Repeat(fragment, 15_000)...),
		"the same, by another brand":   append(append(append(m4a[:8:8], "isom"...), m4a[12:]...), bytes.Repeat(fragment, 15_000)...),
		"labels of an editor in a WAV": bytes.Join([][]byte{wav, riffChunk("LIST", append([]byte("adtl"), make([]byte, 2<<20)...)), riffChunk("data", make([]byte, 88_200))}, nil),
	} {
		t.Run(name, func(t *testing.T) {
			if err := check(t, data); err != nil {
				t.Error(err)
			}
		})
	}
	tiny := bytes.Repeat(plainFrame("TXXX", []byte("\x00a")), 200_000)
	crafted := append(id3(3, plainFrame("CHAP", append(append([]byte("a\x00"), make([]byte, 16)...), tiny...))), sample(t, "mp3-64.mp3")...)
	if err := check(t, crafted); !errors.Is(err, errOverfull) {
		t.Errorf("a chapter with too many parts gave %v", err)
	}
}

func TestCheckAllowsLargeCovers(t *testing.T) {
	cover := bytes.Repeat([]byte("cover..."), 4<<20/8)
	picture := append([]byte("\x00image/jpeg\x00\x03\x00"), cover...)
	mp3, flac, vorbis := sample(t, "mp3-64.mp3"), sample(t, "flac.flac"), sample(t, "vorbis.ogg")
	first := vorbis[: 27+1+30 : 27+1+30]
	lyrics := []byte("\x00" + strings.Repeat("la la la\n", 10_000))
	for name, data := range map[string][]byte{
		"plain MP3": mp3, "plain FLAC": flac, "plain Vorbis": vorbis,
		"plain Opus": sample(t, "opus.opus"), "plain AAC": sample(t, "aac.m4a"), "plain ALAC": sample(t, "alac.m4a"), "plain AIFF": sample(t, "aiff.aiff"),
		"MP3":    append(id3(4, append(frame("APIC", picture), frame("USLT", lyrics)...)), mp3...),
		"FLAC":   flacWith(flac, block(6, make([]byte, 4<<20))),
		"Vorbis": append(append(first, oggPages(append([]byte("\x03vorbis"), comments(append([]byte("METADATA_BLOCK_PICTURE="), cover...), []byte("TITLE=x"))...))...), vorbis[27+1+30:]...),
		"M4A":    append(sample(t, "aac.m4a"), atom("free", atom("covr", cover))...),
	} {
		t.Run(name, func(t *testing.T) {
			if err := check(t, data); err != nil {
				t.Error(err)
			}
		})
	}
}
