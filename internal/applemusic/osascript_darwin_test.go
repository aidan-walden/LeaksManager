//go:build darwin

package applemusic

import (
	"strings"
	"testing"
)

// Each value must reach the script as data: neither parsed as an osascript option nor able
// to break out of the script source.
func TestOsascriptPassesHostileArgsAsData(t *testing.T) {
	for _, evil := range []string{
		"He said \"hi\"\nDROP",
		`" & (do shell script "echo pwned") & "`,
		"-e",
		"--",
		"-ereturn 1",
		`back\slash é 日本`,
	} {
		t.Run(evil, func(t *testing.T) {
			const second = `return "pwned"`
			var args argv
			script := "on run argv\nreturn " + args.add(evil) + ` & "|" & ` + args.add(second) + "\nend run"
			got, err := new(Syncer).osascript(t.Context(), script, args)
			if err != nil {
				t.Fatal(err)
			}
			if want := evil + "|" + second; got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

// The track lookup depends on this: a handler for one error number lets the others through.
func TestOnErrorNumberCatchesOnlyThatNumber(t *testing.T) {
	const script = `on run argv
		try
			error "boom" number ((item 1 of argv) as integer)
		on error number -1728
			return "false"
		end try
	end run`
	if got, err := new(Syncer).osascript(t.Context(), script, argv{"-1728"}); err != nil || got != "false" {
		t.Errorf("-1728: got %q, %v; want it caught", got, err)
	}
	if _, err := new(Syncer).osascript(t.Context(), script, argv{"-1712"}); err == nil || !strings.Contains(err.Error(), "-1712") {
		t.Errorf("-1712: got error %v; want it to propagate with its number", err)
	}
}
