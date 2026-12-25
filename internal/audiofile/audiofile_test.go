package audiofile

import (
	"strings"
	"testing"
)

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"Song (feat. Tam).mp3":   "Song (feat. Tam).flac",
		"../../etc/passwd":       ".._.._etc_passwd.flac"[2:],
		`C:\x\con?.wav`:          "C__x_con_.flac",
		"a\x00b\u202egnp.mp3":    "abgnp.flac",
		" . ":                    "song.flac",
		"":                       "song.flac",
		strings.Repeat("é", 200): strings.Repeat("é", 75) + ".flac",
	} {
		if got := SafeName(in, ".flac"); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
}
