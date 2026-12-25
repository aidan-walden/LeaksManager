package audio

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"

	. "leaks-manager/internal/audio/audiotest"
)

// The files in testdata are clipSong, encoded by ffmpeg in mono, which halves the bitrates.
// To make them again, run the tests with MAKE_CLIP=song.wav, and then:
//
//	ffmpeg -i song.wav -b:a 64k mp3-64.mp3
//	ffmpeg -i song.wav -b:a 160k mp3-160.mp3
//	ffmpeg -i mp3-64.mp3 -b:a 160k fake-160.mp3
//	ffmpeg -i song.wav -b:a 96k aac.m4a
//	ffmpeg -i song.wav -c:a libvorbis -q:a 2 vorbis.ogg
//	ffmpeg -i song.wav -b:a 48k opus.opus
//	ffmpeg -i song.wav -t 2 -c:a alac alac.m4a        (and flac.flac, aiff.aiff)
func clipSong() []float32 { return Mix(Beat(1, 10), Voice(1, 9), 0.5) }

func load(t *testing.T, path string) *Track {
	t.Helper()
	track, err := Load(t.Context(), path)
	if err != nil {
		t.Fatalf("%s: %v", filepath.Base(path), err)
	}
	return track
}

func track(t *testing.T, song []float32) *Track {
	t.Helper()
	return load(t, WAV(t, t.TempDir(), "song.wav", song))
}

func compare(t *testing.T, yours, theirs *Track) Comparison {
	t.Helper()
	c, err := Compare(t.Context(), yours, theirs)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func near(a, b float64) bool { return math.Abs(a-b) < 0.15 }

func TestFormats(t *testing.T) {
	t.Parallel()
	if path := os.Getenv("MAKE_CLIP"); path != "" {
		if err := os.Rename(WAV(t, t.TempDir(), "song.wav", clipSong()), path); err != nil {
			t.Fatal(err)
		}
		return
	}
	original := track(t, clipSong())
	for _, name := range []string{"mp3-64.mp3", "mp3-160.mp3", "fake-160.mp3", "aac.m4a", "vorbis.ogg", "opus.opus"} {
		c := compare(t, original, load(t, "testdata/"+name))
		if c.Sameness != Same || math.Abs(c.Offset) > 0.08 || c.MissingStart+c.MissingEnd+c.ExtraStart+c.ExtraEnd != 0 || c.Passages != nil {
			t.Errorf("%s: %+v", name, c)
		}
	}
	for _, name := range []string{"alac.m4a", "flac.flac", "aiff.aiff"} { // 2 seconds
		got := load(t, "testdata/"+name)
		if !near(got.Seconds, 2) {
			t.Errorf("%s: %v seconds", name, got.Seconds)
		}
		for i := range got.low[:15_000] {
			if math.Abs(float64(got.low[i]-original.low[i])) > 1e-3 {
				t.Errorf("%s: sample %d is %v, want %v", name, i, got.low[i], original.low[i])
				break
			}
		}
	}
}

func TestQualityOfRealFiles(t *testing.T) {
	t.Parallel()
	info := func(name, codec string, kbps int) Info {
		return Info{Codec: codec, Kbps: kbps, Channels: 1, Rate: Rate, Cutoff: load(t, "testdata/"+name).Cutoff()}
	}
	low, high := info("mp3-64.mp3", "MP3", 64), info("mp3-160.mp3", "MP3", 160)
	fake, aac := info("fake-160.mp3", "MP3", 160), info("aac.m4a", "AAC", 96)
	wav := Info{Codec: "WAV", Lossless: true, Rate: Rate, Channels: 1, Cutoff: track(t, clipSong()).Cutoff()}
	fakeWAV := wav
	fakeWAV.Cutoff = track(t, Dull(clipSong(), 16_000)).Cutoff()
	for _, test := range []struct {
		name          string
		yours, theirs Info
		want          Quality
	}{
		{"higher bitrate", low, high, QualityBetter},
		{"fake 320", low, fake, QualityFake},
		{"better codec", low, aac, QualityBetter},
		{"lossless", high, wav, QualityBetter},
		{"fake lossless", high, fakeWAV, QualityWorse},
		{"fake lossless for a low bitrate", low, fakeWAV, QualityFake},
		{"yours is the fake", fake, high, QualityBetter},
		{"lower bitrate", high, low, QualityWorse},
		{"the same", high, high, QualitySame},
	} {
		if got := JudgeQuality(test.yours, test.theirs); got != test.want {
			t.Errorf("%s: %v, want %v: %+v, %+v", test.name, got, test.want, test.yours, test.theirs)
		}
	}
}

func TestLength(t *testing.T) {
	t.Parallel()
	song := Mix(Beat(2, 30), Voice(2, 26), 3)
	full := track(t, song)
	for _, test := range []struct {
		name       string
		yours      []float32
		start, end float64
	}{
		{"start", Cut(song, 7, 30), 7, 0},
		{"end", Cut(song, 0, 18), 0, 12},
		{"both", Cut(song, 5.3, 23), 5.3, 7},
		{"nothing", song, 0, 0},
		{"silence instead", append(Silence(5), Cut(song, 7, 30)...), 7, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			yours := track(t, test.yours)
			c := compare(t, yours, full)
			if c.Sameness != Same || !near(c.MissingStart, test.start) || !near(c.MissingEnd, test.end) || c.ExtraStart+c.ExtraEnd != 0 || c.Passages != nil {
				t.Errorf("%+v", c)
			}
			c = compare(t, full, yours) // the candidate is the shorter one
			if c.Sameness != Same || !near(c.ExtraStart, test.start) || !near(c.ExtraEnd, test.end) || c.MissingStart+c.MissingEnd != 0 {
				t.Errorf("the other way round: %+v", c)
			}
		})
	}
	silent := track(t, append(append(Silence(6), song...), Silence(9)...))
	if c := compare(t, full, silent); c.Sameness != Same || c.MissingStart+c.MissingEnd+c.ExtraStart+c.ExtraEnd != 0 {
		t.Errorf("silence counts as music: %+v", c)
	}
	// Without its middle, nothing is missing at the start.
	middle := track(t, append(Cut(song, 0, 12), Cut(song, 17, 30)...))
	if c := compare(t, middle, full); c.MissingStart+c.MissingEnd+c.ExtraStart+c.ExtraEnd != 0 || c.Sameness == Same && c.Passages == nil {
		t.Errorf("a cut in the middle: %+v", c)
	}
	early := track(t, append(Cut(song, 0, 4), Cut(song, 6, 30)...))
	if c := compare(t, early, full); c.MissingStart != 0 || c.Passages == nil && c.Sameness == Same {
		t.Errorf("a cut near the start: %+v", c)
	}
}

func TestOtherRecordings(t *testing.T) {
	t.Parallel()
	beat := Beat(3, 24)
	song := Mix(beat, Voice(3, 24), 0)
	yours := track(t, song)
	for _, test := range []struct {
		name   string
		theirs []float32
		want   Sameness // at most
	}{
		{"another song", Mix(Beat(4, 24), Voice(4, 24), 0), Different},
		{"another take on the same beat", Mix(beat, Voice(5, 24), 0), Unsure},
		{"the beat only", beat, Unsure},
		{"a new verse", Mix(Mix(beat, Cut(Voice(3, 24), 0, 12), 0), Voice(6, 12), 12), Unsure},
		{"faster", Speed(song, 1.03), Different},
		{"a little faster", Speed(song, 1.002), Different},
		{"slower", Speed(song, 0.85), Different},
		{"only noise", Dull(Beat(9, 24), 100), Different},
		{"silence", Silence(24), Different},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if c := compare(t, yours, track(t, test.theirs)); c.Sameness > test.want {
				t.Errorf("%+v", c)
			}
		})
	}
}

func TestTag(t *testing.T) {
	t.Parallel()
	song := Mix(Beat(6, 26), Voice(6, 26), 0)
	clean := track(t, song)
	tagged := track(t, Mix(song, Voice(7, 2.5), 14))
	c := compare(t, tagged, clean)
	if c.Sameness != Same || len(c.Passages) != 1 || !c.Passages[0].InYours || math.Abs(c.Passages[0].At-14) > 1.5 {
		t.Errorf("yours is tagged: %+v", c)
	}
	c = compare(t, clean, tagged)
	if c.Sameness != Same || len(c.Passages) != 1 || !c.Passages[0].InTheirs {
		t.Errorf("theirs is tagged: %+v", c)
	}
}

func TestDamagedFiles(t *testing.T) {
	t.Parallel()
	mp3, err := os.ReadFile("testdata/mp3-64.mp3")
	if err != nil {
		t.Fatal(err)
	}
	m4a, err := os.ReadFile("testdata/aac.m4a")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "file")
	try := func(data []byte) error {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := Load(t.Context(), path)
		return err
	}
	for _, data := range [][]byte{nil, []byte("not a song at all, only text"), []byte("OggS and then nothing of use"), m4a[:200], mp3[:500]} {
		if try(data) == nil {
			t.Errorf("%.10q loads", data)
		}
	}
	// Whatever the damage is, it must end with an error or a track.
	for i := 0; i < len(m4a); i += len(m4a)/12 + 1 {
		broken := append([]byte(nil), m4a...)
		for j := i; j < min(i+64, len(broken)); j++ {
			broken[j] ^= 0xA5
		}
		try(broken)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Load(ctx, "testdata/mp3-64.mp3"); !errors.Is(err, context.Canceled) {
		t.Errorf("a canceled load: %v", err)
	}
}
