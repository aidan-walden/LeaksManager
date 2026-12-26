package audio

import (
	"context"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"

	. "leaks-manager/internal/audio/audiotest"
)

// The files in testdata are clipSong, encoded by ffmpeg in mono, which halves the bitrates.
// Only other-64.mp3 is another song.
// To make them again, run the tests with MAKE_CLIP=song.wav, and then:
//
//	ffmpeg -i song.wav -b:a 64k mp3-64.mp3
//	ffmpeg -i song.wav -b:a 160k mp3-160.mp3
//	ffmpeg -i mp3-64.mp3 -b:a 160k fake-160.mp3
//	ffmpeg -i song.wav -b:a 32k low.opus && ffmpeg -i low.opus -ar 44100 -b:a 160k opus-160.mp3
//	ffmpeg -i song.wav -b:a 96k aac.m4a
//	ffmpeg -i song.wav -c:a libvorbis -q:a 2 vorbis.ogg
//	ffmpeg -i song.wav -b:a 48k opus.opus
//	ffmpeg -i song.wav -t 2 -c:a alac alac.m4a        (and flac.flac, aiff.aiff)
func clipSong() []float32 {
	return Mix(Scale(Mix(Beat(1, 10), Voice(1, 9), 0.5), 0.7), Bass(1, 10), 0)
}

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

// decode returns a file's samples, as they were before WAV turned them down.
func decode(t *testing.T, path string) (song []float32) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d, err := open(f)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]float32, 8192)
	for {
		n, err := d.Read(buf)
		song = append(song, buf[:n]...)
		if errors.Is(err, io.EOF) {
			return Scale(song, 1/0.6)
		} else if err != nil {
			t.Fatal(err)
		}
	}
}

func TestQualityOfRealFiles(t *testing.T) {
	t.Parallel()
	type file struct {
		info  Info
		track *Track
	}
	of := func(codec string, kbps int, track *Track) file {
		return file{Info{Codec: codec, Kbps: kbps, Lossless: kbps == 0, Channels: 1, Rate: Rate, Cutoff: track.Cutoff()}, track}
	}
	clip := func(name, codec string, kbps int) file { return of(codec, kbps, load(t, "testdata/"+name)) }
	low, high := clip("mp3-64.mp3", "MP3", 64), clip("mp3-160.mp3", "MP3", 160)
	fake, opus, aac := clip("fake-160.mp3", "MP3", 160), clip("opus-160.mp3", "MP3", 160), clip("aac.m4a", "AAC", 96)
	wav := of("WAV", 0, track(t, clipSong()))
	decoded := decode(t, "testdata/mp3-64.mp3")
	// Clipping fills the treble again, so that the file doesn't look like a copy.
	louder := func(times float32) file { return of("WAV", 0, track(t, Clip(decoded, times))) }
	dull := of("MP3", 64, track(t, Dull(clipSong(), 5000)))
	dullHigh := of("MP3", 160, dull.track)
	dullHigh.track = track(t, Mix(Dull(clipSong(), 5000), Scale(Dull(Beat(8, 10), 5000), 0.003), 0))
	for _, test := range []struct {
		name          string
		yours, theirs file
		want          []Quality
	}{
		{"higher bitrate", low, high, []Quality{QualityBetter}},
		{"lossless", low, wav, []Quality{QualityBetter}},
		{"made from yours", low, fake, []Quality{QualityCopy}},
		{"made from yours, lossless", low, of("WAV", 0, track(t, decoded)), []Quality{QualityCopy, QualityDull}},
		{"made from yours, and twice as loud", low, louder(2), []Quality{QualityCopy}},
		{"made from yours, and 4 times as loud", low, louder(4), []Quality{QualityUnclear, QualityDull}},
		{"made from yours, and 8 times as loud", low, louder(8), []Quality{QualityUnclear, QualityDull}},
		{"made from Opus at a low bitrate", low, opus, []Quality{QualityUnclear}},
		{"a small gap", low, aac, []Quality{QualityUnclear, QualityBetter}},
		{"lossless for a good file", high, wav, []Quality{QualityUnclear}},
		{"fake lossless for a good file", high, of("WAV", 0, low.track), []Quality{QualityDull}},
		{"yours is the fake", fake, high, []Quality{QualityClearer}},
		{"more treble at a lower bitrate", fake, clip("mp3-160.mp3", "MP3", 64), []Quality{QualityMixed}},
		{"a dull song", dull, dullHigh, []Quality{QualityDull}},
		{"lower bitrate", high, low, []Quality{QualityWorse}},
		{"the same", high, high, []Quality{QualitySame}},
	} {
		d := compare(t, test.yours.track, test.theirs.track).Detail
		if got := JudgeQuality(test.yours.info, test.theirs.info, d); !slices.Contains(test.want, got) {
			t.Errorf("%s: %v, want %v: %+v, %+v, %+v", test.name, got, test.want, test.yours.info, test.theirs.info, d)
		}
	}
}

func TestMonoNeedsHalfTheBitrate(t *testing.T) {
	t.Parallel()
	mp3 := func(kbps, channels int, mono bool) Info {
		return Info{Codec: "MP3", Kbps: kbps, Channels: channels, Mono: mono}
	}
	for _, test := range []struct {
		name          string
		yours, theirs Info
		higher        bool
	}{
		{"both are mono", mp3(64, 1, true), mp3(160, 1, true), true},
		{"the same in both channels", mp3(128, 2, true), mp3(160, 1, true), true},
		{"mono for stereo", mp3(128, 2, false), mp3(96, 1, true), false},
		{"stereo for mono", mp3(96, 1, true), mp3(128, 2, false), false},
	} {
		if got := Higher(test.theirs, test.yours); got != test.higher {
			t.Errorf("%s: %v", test.name, got)
		}
	}
}

func TestStereo(t *testing.T) {
	t.Parallel()
	middle, side := Mix(Beat(12, 14), Voice(12, 14), 0), Scale(Beat(13, 14), 0.4)
	minus := func(a []float32) []float32 { return Scale(a, -1) }
	stereo := func(left, right []float32) *Track {
		return load(t, StereoWAV(t, t.TempDir(), "song.wav", left, right))
	}
	left, right := Mix(middle, side, 0), Mix(middle, minus(side), 0)
	yours := stereo(left, right)
	for _, test := range []struct {
		name   string
		theirs *Track
		want   Stereo
	}{
		{"the same", yours, StereoSame},
		{"one channel", track(t, middle), StereoLost},
		{"both the same", stereo(middle, middle), StereoLost},
		{"left only", stereo(left, Silence(14)), StereoLost},
		{"wider", stereo(Mix(left, side, 0), Mix(right, minus(side), 0)), StereoOther},
	} {
		if c := compare(t, yours, test.theirs); c.Sameness != Same || c.Detail.Stereo != test.want {
			t.Errorf("%s: %+v", test.name, c)
		}
	}
	if c := compare(t, track(t, middle), yours); c.Detail.Stereo != StereoGained || !c.Detail.YoursMono {
		t.Errorf("yours is mono: %+v", c.Detail)
	}
}

// What changed can be only on the sides, and only in a part of the song.
func TestOtherSides(t *testing.T) {
	t.Parallel()
	middle, side := Mix(Beat(12, 24), Voice(12, 24), 0), Scale(Beat(13, 24), 0.4)
	stereo := func(middle, side []float32, volume float32) *Track {
		return load(t, StereoWAV(t, t.TempDir(), "song.wav", Scale(Mix(middle, side, 0), volume), Scale(Mix(middle, Scale(side, -1), 0), volume)))
	}
	yours := stereo(middle, side, 1)
	info := Info{Codec: "MP3", Kbps: 320, Channels: 2, Rate: Rate}
	for _, test := range []struct {
		name   string
		theirs *Track
		want   bool
	}{
		{"quieter", stereo(middle, side, 0.5), false},
		{"upside down", stereo(middle, side, -1), false},
		{"something else on the sides", stereo(middle, Scale(Beat(14, 24), 0.4), 1), true},
		{"new vocals on the sides, for a while", stereo(middle, Mix(side, Scale(Voice(14, 5), 0.4), 8), 1), true},
		{"nothing on the sides, for a while", stereo(middle, append(append(Cut(side, 0, 10), Silence(3)...), Cut(side, 13, 24)...), 1), true},
		{"narrower", stereo(middle, Scale(side, 0.8), 1), true},
		{"swapped", stereo(middle, Scale(side, -1), 1), true},
	} {
		c := compare(t, yours, test.theirs)
		if c.Sameness != Same || c.Detail.Stereo != StereoSame || c.Detail.OtherSides(info, info) != test.want {
			t.Errorf("%s: %+v", test.name, c)
		}
	}
}

// The end of a song can be much wider than the rest, which is no difference if yours lacks it.
func TestSidesOfACutSong(t *testing.T) {
	t.Parallel()
	middle, side := Mix(Beat(12, 24), Voice(12, 24), 0), Scale(Beat(13, 24), 0.1)
	side = append(side[:16*Rate:16*Rate], Scale(side[16*Rate:], 9)...)
	stereo := func(seconds int) *Track {
		a, b := Cut(middle, 0, float64(seconds)), Cut(side, 0, float64(seconds))
		return load(t, StereoWAV(t, t.TempDir(), "song.wav", Scale(Mix(a, b, 0), 0.5), Scale(Mix(a, Scale(b, -1), 0), 0.5)))
	}
	info := Info{Codec: "MP3", Kbps: 320, Channels: 2, Rate: Rate}
	c := compare(t, stereo(16), stereo(24))
	if c.Sameness != Same || c.MissingEnd < 7 || c.Detail.Stereo != StereoSame || c.Detail.OtherSides(info, info) {
		t.Errorf("%+v", c)
	}
}

func TestOtherMixes(t *testing.T) {
	t.Parallel()
	beat, bass, voice, hats := Beat(1, 10), Bass(1, 10), Voice(1, 9), Hats(1, 10)
	mix := func(ofBass, ofVoice, ofHats float32) []float32 {
		return Scale(Mix(Mix(Mix(beat, Scale(bass, 1.4*ofBass), 0), Scale(voice, ofVoice), 0.5), Scale(hats, ofHats), 0), 0.7)
	}
	song := mix(1, 1, 1)
	yours := track(t, song)
	info := Info{Codec: "MP3", Kbps: 128, Channels: 2, Rate: Rate}
	distorted := make([]float32, len(song))
	for i, v := range song {
		distorted[i] = float32(math.Tanh(3*float64(v))) / 2
	}
	for name, theirs := range map[string][]float32{
		"no hi-hats":     mix(1, 1, 0),
		"other hi-hats":  Mix(mix(1, 1, 0), Scale(Hats(2, 10), 0.7), 0),
		"no bass":        mix(0, 1, 1),
		"other bass":     Mix(mix(0, 1, 1), Bass(2, 10), 0),
		"louder bass":    mix(2, 1, 1),
		"louder vocals":  mix(1, 2, 1),
		"quieter vocals": mix(1, 0.5, 1),
		"an echo":        Echo(song),
		"distortion":     distorted,
		"less treble":    Mix(Scale(song, 0.5), Dull(Scale(song, 0.5), 3000), 0),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if c := compare(t, yours, track(t, theirs)); c.Sameness == Same && !c.Detail.OtherMix(info, info) {
				t.Errorf("%+v", c)
			}
		})
	}
	// The encoders and the volume are no other mix.
	clip := track(t, clipSong())
	for _, name := range []string{"mp3-64.mp3", "mp3-160.mp3", "aac.m4a", "vorbis.ogg", "opus.opus"} {
		if c := compare(t, clip, load(t, "testdata/"+name)); c.Sameness != Same || c.Detail.OtherMix(info, info) {
			t.Errorf("%s: %+v", name, c)
		}
	}
	if c := compare(t, yours, track(t, Scale(song, 0.4))); c.Detail.OtherMix(info, info) {
		t.Errorf("quieter: %+v", c)
	}
}

// Only a file that stops in the middle of the sound lacks something for sure.
func TestAbruptEnds(t *testing.T) {
	t.Parallel()
	song := Mix(Beat(15, 24), Voice(15, 24), 0)
	full := track(t, song)
	c := compare(t, track(t, Cut(song, 5.5, 19.4)), full)
	if !c.CutOff || !near(c.MissingStart, 5.5) || !near(c.MissingEnd, 4.6) {
		t.Errorf("cut off: %+v", c)
	}
	faded := append([]float32(nil), song...)
	for i := range Rate * 2 {
		faded[i] *= float32(i) / Rate / 2
		faded[len(faded)-1-i] *= float32(i) / Rate / 2
	}
	whole := append(append(Silence(0.3), faded...), Silence(0.3)...)
	with := append(append(Voice(16, 4), whole...), Beat(17, 20)...)
	c = compare(t, track(t, whole), track(t, with))
	if c.Sameness != Same || c.CutOff || c.MissingStart < 3 || c.MissingEnd < 15 {
		t.Errorf("talk before it and another song after it: %+v", c)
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

func TestPassages(t *testing.T) {
	t.Parallel()
	song := Mix(Beat(6, 26), Voice(6, 26), 0)
	clean := track(t, song)
	with := func(change func(song []float32) []float32) *Track {
		return track(t, change(append([]float32(nil), song...)))
	}
	silent := func(at, length float64) func([]float32) []float32 {
		return func(song []float32) []float32 {
			clear(song[int(at*Rate):int((at+length)*Rate)])
			return song
		}
	}
	one := func(name string, c Comparison, at float64, want Passage) {
		t.Helper()
		if c.Sameness != Same || len(c.Passages) != 1 || math.Abs(c.Passages[0].At-at) > 1.5 {
			t.Errorf("%s: %+v", name, c)
			return
		}
		if got := c.Passages[0]; got.InYours != want.InYours || got.InTheirs != want.InTheirs || got.GapInYours != want.GapInYours || got.GapInTheirs != want.GapInTheirs {
			t.Errorf("%s: %+v", name, got)
		}
	}
	tagged := with(func(song []float32) []float32 { return Mix(song, Voice(7, 2.5), 14) })
	one("yours is tagged", compare(t, tagged, clean), 14, Passage{InYours: true})
	one("theirs is tagged", compare(t, clean, tagged), 14, Passage{InTheirs: true})
	censored := with(silent(10, 0.4))
	one("a word is missing in theirs", compare(t, clean, censored), 10, Passage{GapInTheirs: true})
	one("a word is missing in yours", compare(t, censored, clean), 10, Passage{GapInYours: true})
	// Another line in the place of one isn't on top of anything.
	other := with(func(song []float32) []float32 {
		line := Mix(Beat(6, 26), Voice(18, 3), 11)
		return append(append(Cut(song, 0, 11), Cut(line, 11, 14)...), Cut(song, 14, 26)...)
	})
	for name, c := range map[string]Comparison{"another line in theirs": compare(t, clean, other), "another line in yours": compare(t, other, clean)} {
		if len(c.Passages) == 0 && c.Sameness == Same || slices.ContainsFunc(c.Passages, func(p Passage) bool { return p.InYours || p.InTheirs }) {
			t.Errorf("%s: %+v", name, c)
		}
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

func TestHashOnlyKnowsTheAudio(t *testing.T) {
	t.Parallel()
	hash := func(path string) string {
		t.Helper()
		h, err := Hash(t.Context(), path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return h
	}
	seen := map[string]string{}
	for _, name := range []string{"mp3-64.mp3", "mp3-160.mp3", "fake-160.mp3", "aac.m4a", "vorbis.ogg", "opus.opus", "other-64.mp3"} {
		h := hash("testdata/" + name)
		if seen[h] != "" {
			t.Errorf("%s and %s have one hash", name, seen[h])
		}
		seen[h] = name
	}
	if hash("testdata/flac.flac") != hash("testdata/alac.m4a") {
		t.Error("the same samples have two hashes")
	}
	data, err := os.ReadFile("testdata/mp3-64.mp3")
	if err != nil {
		t.Fatal(err)
	}
	// An ID3v1 tag, after the audio.
	tagged := filepath.Join(t.TempDir(), "a.mp3")
	if err := os.WriteFile(tagged, append(data, append([]byte("TAGAnother title"), make([]byte, 112)...)...), 0o644); err != nil {
		t.Fatal(err)
	}
	if hash(tagged) != hash("testdata/mp3-64.mp3") {
		t.Error("a tag changes the hash")
	}
	hash("../metadata/testdata/clip.mp3") // too short to compare
	if h, err := Hash(t.Context(), "../metadata/testdata/cover.png"); err == nil {
		t.Errorf("an image has the hash %s", h)
	}
}
