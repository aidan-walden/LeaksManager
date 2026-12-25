package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func atom(name string, body ...[]byte) []byte {
	content := bytes.Join(body, nil)
	return append(append(binary.BigEndian.AppendUint32(nil, uint32(8+len(content))), name...), content...)
}

func numbers(values ...uint32) (out []byte) {
	for _, v := range values {
		out = binary.BigEndian.AppendUint32(out, v)
	}
	return out
}

// alacFile is an ALAC file whose chunks all point to the same packet. more goes into moov, and
// into the sample table.
func alacFile(chunks int, packet, more []byte) []byte {
	cookie := append(numbers(4096), 0, 16, 40, 10, 14, 1, 0, 255)
	cookie = append(cookie, numbers(0, 0, 44100)...)
	entry := atom("alac", make([]byte, 6), []byte{0, 1}, make([]byte, 8), []byte{0, 1, 0, 16, 0, 0, 0, 0}, numbers(44100<<16), atom("alac", numbers(0), cookie))
	ftyp := atom("ftyp", []byte("M4A \x00\x00\x00\x00M4A "))
	offsets := bytes.Repeat(numbers(uint32(len(ftyp)+8)), chunks)
	table := atom("stbl", more, atom("stsd", numbers(0, 1), entry), atom("stsc", numbers(0, 1, 1, 1, 1)),
		atom("stsz", numbers(0, uint32(len(packet)), uint32(chunks))), atom("stco", numbers(0, uint32(chunks)), offsets))
	return bytes.Join([][]byte{ftyp, atom("mdat", packet), atom("moov", more, atom("trak", atom("mdia", atom("minf", table))))}, nil)
}

// silentPacket is an ALAC packet with uncompressed samples of 0, for one channel.
func silentPacket(samples uint32) []byte {
	bits := "000" + "0000" + "000000000000" + "1" + "00" + "1" + fmt.Sprintf("%032b", samples) + strings.Repeat("0", 16*int(samples)) + "111"
	var packet []byte
	for part := range slices.Chunk([]byte(bits), 8) {
		b := byte(0)
		for i, bit := range part {
			b |= (bit - '0') << (7 - i)
		}
		packet = append(packet, b)
	}
	return packet
}

// A crafted file of a few megabytes took gigabytes to read, and that couldn't be canceled.
func TestCraftedMP4Files(t *testing.T) {
	const size = 8 << 20
	free := bytes.Repeat(atom("free"), size/8)
	empty := silentPacket(0)
	path := filepath.Join(t.TempDir(), "song.m4a")
	for name, data := range map[string][]byte{
		"boxes in the index":     alacFile(1, empty, free),
		"boxes in front":         append(append(atom("ftyp", []byte("M4A \x00\x00\x00\x00")), free...), alacFile(1, empty, nil)...),
		"packets without sound":  alacFile(size/4-100, empty, nil),
		"an index of 40 MB":      alacFile(10<<20, empty, nil),
		"a description too long": bytes.Replace(alacFile(1, empty, nil), []byte("stsd"), []byte("stsz"), 1),
	} {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		_, err := Load(t.Context(), path)
		took := time.Since(start)
		runtime.ReadMemStats(&after)
		if used := (after.TotalAlloc - before.TotalAlloc) >> 20; err == nil || took > 5*time.Second || used > 100 {
			t.Errorf("%s: %v after %v and %d MB", name, err, took, used)
		}
	}

	// A small file with hours of sound ends when it is canceled.
	if err := os.WriteFile(path, alacFile(2<<20, silentPacket(4096), nil), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := Load(ctx, path); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 3*time.Second {
		t.Errorf("%v after %v", err, time.Since(start))
	}
}

func TestMP4PacketTable(t *testing.T) {
	data := []byte("0123456789abcdefghij")
	table := packetTable{r: bytes.NewReader(data), total: 6, width: 4,
		sizes:  numbers(1, 2, 3, 1, 1, 1),
		runs:   numbers(1, 2, 1, 2, 1, 1), // two packets in the first chunk, then one in each
		chunks: numbers(10, 0, 5, 19, 100),
	}
	for _, want := range []string{"a", "bc", "012", "5", "j"} {
		packet, err := table.Next()
		if err != nil || string(packet) != want {
			t.Errorf("%q, %v, want %q", packet, err, want)
		}
	}
	if _, err := table.Next(); err == nil {
		t.Error("a packet beyond the end")
	}
	if track, err := Load(t.Context(), "testdata/alac.m4a"); err != nil || !near(track.Seconds, 2) {
		t.Errorf("%v", err)
	}
	if !errors.Is(func() error { _, err := openMP4File(t, atom("ftyp"), atom("moov"), atom("moof")); return err }(), ErrUnsupported) {
		t.Error("fragments")
	}
}

func openMP4File(t *testing.T, boxes ...[]byte) (decoder, error) {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "a.m4a"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(bytes.Join(boxes, nil)); err != nil {
		t.Fatal(err)
	}
	return openMP4(f)
}
