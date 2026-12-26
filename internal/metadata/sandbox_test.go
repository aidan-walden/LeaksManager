package metadata

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Two crafted files that TagLib builds millions of objects for: one runs out of memory, and the
// other out of time.
func TestLimitsOfTagLib(t *testing.T) {
	song, err := os.ReadFile("../audio/testdata/mp3-64.mp3")
	if err != nil {
		t.Fatal(err)
	}
	const size = 48 << 20
	header := []byte{'I', 'D', '3', 4, 0, 0, size >> 21 & 127, size >> 14 & 127, size >> 7 & 127, size & 127}
	frame := []byte("TXXX\x00\x00\x00\x02\x00\x00\x00a")
	frames := bytes.Join([][]byte{header, bytes.Repeat(frame, size/len(frame)), song}, nil)
	wav := []byte("RIFF\xFF\xFF\xFF\x7FWAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x44\xAC\x00\x00\x88\x58\x01\x00\x02\x00\x10\x00")
	chunks := append(wav, bytes.Repeat([]byte("abcd\x00\x00\x00\x00"), size/8)...)

	for _, test := range []struct {
		name    string
		data    []byte
		limit   time.Duration
		timeout bool
	}{{"frames.mp3", frames, 5 * time.Minute, false}, {"chunks.wav", chunks, time.Second, true}} {
		t.Run(test.name, func(t *testing.T) {
			defer func(limit time.Duration) { readLimit = limit }(readLimit)
			readLimit = test.limit
			path := filepath.Join(t.TempDir(), test.name)
			if err := os.WriteFile(path, test.data, 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Read(path); err == nil || errors.Is(err, context.DeadlineExceeded) != test.timeout {
				t.Error(err)
			}
			// A file that was stopped changes nothing for the next one.
			if _, err := Read("../audio/testdata/mp3-64.mp3"); err != nil {
				t.Error(err)
			}
		})
	}
}
