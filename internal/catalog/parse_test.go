package catalog

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %+v\nwant %+v", what, got, want)
	}
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func parseFixture(t *testing.T) tab {
	t.Helper()
	parsed, err := parseTab(bytes.NewReader(fixture(t, "tab.html")))
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

// link is a link of the fixture.
func link(n int) string { return fmt.Sprintf("https://pillows.su/f/%032x", n) }

func TestParseWorkbook(t *testing.T) {
	book, err := parseWorkbook(fixture(t, "workbook.html"))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "title", book.title, "Updated Nova Quill & Friends Tracker")
	equal(t, "tabs", book.tabs[:2], []workbookTab{{"111", "💿 Unreleased"}, {"222", `Best Of & "More"`}})
	equal(t, "tab count", len(book.tabs), 3)

	if _, err := parseWorkbook([]byte("<title>Sign in</title>")); err == nil {
		t.Error("no error for a page without sheets")
	}
}

func TestGuessArtist(t *testing.T) {
	for title, want := range map[string]string{
		"Updated Nova Quill Tracker":             "Nova Quill",
		"Nova Quill Tracker (Outdated)":          "Nova Quill",
		"The Weeknd Tracker":                     "The Weeknd",
		"💿 Nova Quill Unreleased Discography ++": "Nova Quill",
		"Nova Quill - Leaked Songs Spreadsheet":  "Nova Quill",
		"Tracker":                                "",
	} {
		equal(t, title, guessArtist(title), want)
	}
}

func TestParseTabAlbums(t *testing.T) {
	parsed := parseFixture(t)
	if !parsed.HasSongs || len(parsed.Albums) != 2 {
		t.Fatalf("albums = %+v", parsed.Albums)
	}
	equal(t, "album", parsed.Albums[0], album{
		Key: "glassharborv1", Name: "Glass Harbor [V1]", AltNames: []string{"GH1", "The Harbor Tape", "Harbor (Deluxe)"},
		With: []string{"Rook Alder"}, ExecProducers: []string{"Mira Voss", "Tam"}, Year: 2016, Label: "Paper Lantern & Co",
		Description: "Glass Harbor is an invented album, described at some length for this test.",
		Timeline:    "(January 19, 2014) (First show)\n(May ??, 2016) (Glass Harbor releases)",
		imageURL:    "https://docs.google.com/sheets-images-rt/glass=w130-h136",
	})
	equal(t, "second album", []any{parsed.Albums[1].Name, parsed.Albums[1].With, parsed.Albums[1].Year},
		[]any{"Süper Tidal", []string{"Rook Alder"}, 0})
	equal(t, "album artists", parsed.Albums[0].artists("Nova Quill"), []string{"Nova Quill", "Rook Alder"})
}

func TestParseTabSongs(t *testing.T) {
	songs := parseFixture(t).Songs
	if len(songs) != 7 {
		t.Fatalf("%d songs: %+v", len(songs), songs)
	}
	boats := songs[0]
	equal(t, "song", boats, song{
		Key: boats.Key, Title: "Paper Boats [V2]", Features: []string{"Sol Reyes", "Ines K"}, Producers: []string{"Mira Voss", "Tam"},
		Engineers: []string{"Odd Per"}, AltTitles: []string{"Boats", "Paper (Boats)"}, Markers: []string{"⭐", "Unfinished"},
		AlbumKey: "glassharborv1", Section: "Surfaced Throwaways", Notes: "OG Filename: boats.mp3\nA throwaway.",
		Length: "5:16", Recorded: "??? ??, 2014", Surfaced: "Dec 29, 2022", Year: 2014, Type: "Throwaway",
		Availability: "OG File", Quality: "Lossless", Links: []string{link(1), "https://imgur.gg/f/AbCd123"},
	})
	equal(t, "artists", boats.artists("Nova Quill"), []string{"Nova Quill", "Sol Reyes", "Ines K"})

	tide := songs[1]
	equal(t, "other artist's song", []any{tide.Title, tide.Producers, tide.Length, tide.Year, tide.Links},
		[]any{"Low Tide (Remix)", []string(nil), "", 0, []string{link(2), link(3)}})
	equal(t, "other artist's song's artists", tide.artists("Nova Quill"), []string{"Rook Alder", "The Pines", "Nova Quill"})

	equal(t, "unknown title", songs[2].Title, "")
	if songs[2].Key == songs[3].Key {
		t.Error("two unnamed songs have the same key")
	}
	equal(t, "a title in brackets is no credit", []any{songs[4].Title, songs[4].AltTitles, songs[4].Features, songs[4].Links},
		[]any{"Lost Reel", []string{"With The Lights"}, []string(nil), []string(nil)})

	undertow := songs[5]
	equal(t, "credits on the title's line", []any{undertow.Title, undertow.Producers},
		[]any{"Undertow (Interlude)", []string{`"Hart & Sons"`, "Tam", "Bex"}})
	equal(t, "only web links stay", undertow.Links, []string{"https://mega.nz/file/abc#key"})
	equal(t, "section", undertow.Section, "Snippets")
	equal(t, "album spelled without accents", undertow.AlbumKey, "supertidal")
	equal(t, "misspelled album", songs[6].AlbumKey, "supertidal")
	equal(t, "bracket that never closes", songs[6].Producers, []string{"Tam"})
}

func TestSongKeysSurviveEdits(t *testing.T) {
	before := parseFixture(t).Songs[0].Key
	edited := strings.NewReplacer("⭐ Paper Boats*", "🏆 Paper boats", "Sol Reyes &amp; Ines K", "Sol Reyes",
		"Surfaced Throwaways", "Throwaways", "5:16", "5:17").Replace(string(fixture(t, "tab.html")))
	parsed, err := parseTab(strings.NewReader(edited))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "key", parsed.Songs[0].Key, before)
}

// row makes a table row. Cells that start with a tag stay as they are.
func row(cells ...string) string {
	return "<tr><th>1</th><td>" + strings.Join(cells, "</td><td>") + "</td></tr>"
}

func TestColumnsAreFoundByMeaning(t *testing.T) {
	page := "<table>" + row("Some banner") + row("Quality", "Link(s)", "Producer(s)", "Song Name", "Artist(s)", "Available Length", "Leak Date", "Album", "File Date") +
		row("CDQ", "https://pillows.su/f/abcdefabcdef", "Tam, Bex", "Low Tide", "Rook Alder", "Full", "2020", "Harbor", "May 2019") + "</table>"
	parsed, err := parseTab(strings.NewReader(page))
	if err != nil || len(parsed.Songs) != 1 {
		t.Fatalf("%+v, %v", parsed, err)
	}
	s := parsed.Songs[0]
	equal(t, "song", s, song{Key: s.Key, Title: "Low Tide", Leads: []string{"Rook Alder"}, Producers: []string{"Tam", "Bex"},
		AlbumKey: "harbor", Quality: "CDQ", Availability: "Full", Recorded: "May 2019", Surfaced: "2020", Year: 2019,
		Links: []string{"https://pillows.su/f/abcdefabcdef"}})
}

func TestArtistColumnWins(t *testing.T) {
	for _, c := range []struct {
		artist, name string
		want         song
	}{
		{"Rook Alder", "Runaway - Live", song{Title: "Runaway - Live", Leads: []string{"Rook Alder"}}},
		{"Rook Alder", "Rook Alder - Low Tide", song{Title: "Low Tide", Leads: []string{"Rook Alder"}}},
		{"Rook Alder & Bex", "rook alder - Low Tide - Live", song{Title: "Low Tide - Live", Leads: []string{"Rook Alder", "Bex"}}},
		{"Rook Alder", "??? - Low Tide", song{Title: "Low Tide", Leads: []string{"Rook Alder"}}},
		{"???", "Low Tide", song{Title: "Low Tide", LeadUnknown: true}},
		{"???", "Rook Alder - Low Tide", song{Title: "Low Tide", Leads: []string{"Rook Alder"}}},
		{"", "Low Tide", song{Title: "Low Tide"}},
		{"", "Rook Alder - Low Tide", song{Title: "Low Tide", Leads: []string{"Rook Alder"}}},
	} {
		parsed, err := parseTab(strings.NewReader("<table>" + row("Artist", "Name", "Quality", "Links") +
			row(c.artist, c.name, "CDQ", link(1)) + "</table>"))
		if err != nil || len(parsed.Songs) != 1 {
			t.Fatalf("%+v, %v", parsed, err)
		}
		s := parsed.Songs[0]
		equal(t, c.artist+" / "+c.name, song{Title: s.Title, Leads: s.Leads, LeadUnknown: s.LeadUnknown}, c.want)
	}
	equal(t, "unknown lead", song{LeadUnknown: true, Features: []string{"Bex"}}.artists("Nova Quill"), []string(nil))
}

func TestRepeatedMarkers(t *testing.T) {
	equal(t, "markers", parseSongName("⭐⭐ Foo\n[Demo] [Demo]", "").markers, []string{"⭐", "Demo"})
}

func TestTabsWithoutSongs(t *testing.T) {
	for _, header := range [][]string{
		{"Era", "Name", "Notes", "Art Type", "Image", "Links"},
		{"Era", "Name", "Price", "Server Link"},
		{"anything"}, {""},
	} {
		parsed, err := parseTab(strings.NewReader("<table>" + row(header...) + row("Harbor", "Cover", "x", "y", "z", "https://a.example/b") + "</table>"))
		if err != nil || parsed.HasSongs || len(parsed.Songs) != 0 {
			t.Errorf("%v: %+v, %v", header, parsed, err)
		}
	}
}

func TestHostileSpansStaySmall(t *testing.T) {
	page := `<table><tr><td colspan="999999999" rowspan="999999999">a</td><td>b</td></tr><tr><td>c</td></tr></table>`
	grid, err := readGrid(strings.NewReader(page))
	if err != nil || len(grid) != 2 || len(grid[0]) > maxColumns {
		t.Errorf("%d rows, %v", len(grid), err)
	}
}

// heapOf returns how much memory the result of build holds on to.
func heapOf[T any](build func() T) (T, uint64) {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	result := build()
	runtime.GC()
	runtime.ReadMemStats(&after)
	return result, max(after.HeapAlloc, before.HeapAlloc) - before.HeapAlloc
}

func TestHostileGridStaysSmall(t *testing.T) {
	wide := "<table>" + strings.Repeat(`<tr><td colspan="200">a</td></tr>`, 49_000) + "</table>"
	grid, size := heapOf(func() [][]cell {
		grid, err := readGrid(strings.NewReader(wide))
		if err != nil {
			t.Fatal(err)
		}
		return grid
	})
	if len(grid) != 49_000 || size > 40<<20 {
		t.Errorf("%d rows take %d MB", len(grid), size>>20)
	}

	// Content in the last column needs the cells before it, so the total has a limit.
	far := "<table>" + strings.Repeat(`<tr><td colspan="199"></td><td>b</td></tr>`, 49_000) + "</table>"
	if _, err := readGrid(strings.NewReader(far)); !errors.Is(err, errTooLarge) {
		t.Errorf("err = %v", err)
	}
}

func TestHostileNamesAreQuick(t *testing.T) {
	long := strings.Repeat("ab", 24_500)
	start := time.Now()
	for range 2_000 {
		if isTypo(long, long[1:]) {
			t.Fatal("long names count as a typo")
		}
	}
	page := "<table>" + row("Era", "Name", "Quality", "Links")
	for _, name := range []string{long, long[1:], strings.Repeat("a, ", 16_000), strings.Repeat("⭐ ", 12_000) + "x", strings.Repeat("(\n", 16_000)} {
		page += row(name, name, "CDQ", link(1))
	}
	if _, err := parseTab(strings.NewReader(page + "</table>")); err != nil {
		t.Fatal(err)
	}
	// It takes milliseconds. Quadratic work on these names takes several seconds.
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("took %s", took)
	}
	if !isTypo("supertidal", "supertidl") || isTypo("harbor1", "harbor2") || isTypo("harbor", "harborlong") {
		t.Error("isTypo is wrong about short names")
	}
}

func TestSplitNames(t *testing.T) {
	for in, want := range map[string][]string{
		"A, B & C":            {"A", "B", "C"},
		"A, B, & C":           {"A", "B", "C"},
		"Tyler, The Creator":  {"Tyler, The Creator"},
		"A & a & ???":         {"A"},
		"???":                 nil,
		"N/A":                 nil,
		"":                    nil,
		`"A & B", C`:          {`"A & B"`, "C"},
		"Hall&Oates":          {"Hall&Oates"},
		"Akachi(?) & unknown": {"Akachi"},
	} {
		equal(t, in, splitNames(in), want)
	}
}

func TestUnwrapLink(t *testing.T) {
	for in, want := range map[string]string{
		"https://www.google.com/url?q=https://a.example/x%3Fv%3D1&sa=D": "https://a.example/x?v=1",
		"https://a.example/x":                       "https://a.example/x",
		"https://www.google.com/url?q=javascript:x": "",
		"file:///etc/passwd":                        "",
		"https://user:pass@a.example/":              "",
		"//a.example/x":                             "",
	} {
		equal(t, in, unwrapLink(in), want)
	}
}
