package audio

import (
	"math"
	"math/cmplx"
	"slices"
)

// Stereo says how the sides of two files compare.
type Stereo int

const (
	StereoSame Stereo = iota
	// StereoLost means that theirs is mono, or only on one side, and yours isn't.
	StereoLost
	// StereoGained is the same the other way round.
	StereoGained
	// StereoOther means that the sides are much louder or quieter, or lean to one side.
	StereoOther
)

// Detail is what tells two mixes of a recording apart, and a good copy from a bad one.
// The limits in OtherMix and JudgeQuality come from 18 songs of different genres, encoded
// with different encoders and bitrates, and from the same songs with something changed.
type Detail struct {
	// Weakest is the similarity in the seconds that match worst, and Bass the same below
	// 200 Hz. Bass is 1 if there is none.
	Weakest, Bass float64
	// Treble is the similarity from 4 to 8 and from 8 to 12 kHz. It is 0 if there is none.
	Treble [2]float64
	// Balance is how differently the volume of the bands changed, in dB: an equalizer, or
	// louder vocals. Wobble is how much that changes during the song.
	Balance, Wobble, TrebleBalance, TrebleWobble float64
	Stereo                                       Stereo
	// Sides is what only one of the channels has, if there is enough of it to be heard.
	Sides Sides
	// Mono means that a file has nothing on the sides.
	YoursMono, TheirsMono bool
	// Edge is how much quieter theirs gets where the treble of yours ends, in dB. An encoder
	// that made yours leaves an edge, and a copy of yours has it too.
	Edge float64
}

// Sides compares what is on the left or on the right only, such as doubled vocals. Encoders
// save a lot there, so OtherSides has its own limits.
type Sides struct {
	Weakest float64 // like that of Detail, or 1 if the sides are too quiet to tell
	Width   float64 // how much louder the sides of theirs are next to its middle, in dB
	Swapped bool    // left is right
	// Jumps is how often one file is suddenly much louder on the sides, and Longest how many
	// seconds that lasts at most.
	Jumps   int
	Longest float64
}

// clockwork turns a time in yours into the same moment in theirs, in seconds.
type clockwork struct{ offset, drift float64 }

func (c clockwork) theirs(at float64) float64 { return at*(1+c.drift) + c.offset }

// lowest is the share of the seconds that may be worse than the weakest one. A change is often
// only in a part of the song, so the usual second would hide it.
const lowest = 0.05

// detail looks closely at what both files play between two times of yours.
func (m *matcher) detail(inside []segment, sync clockwork, from, to float64) (d Detail) {
	var weakest, bass []float64
	for _, s := range inside {
		weakest = append(weakest, s.similarity)
		if s.bass >= 0 {
			bass = append(bass, s.bass)
		}
	}
	d.Weakest, d.Bass, d.Sides.Weakest = percentile(weakest, lowest), 1, 1
	if len(bass)*4 > len(inside) {
		d.Bass = percentile(bass, 0.1)
	}
	d.Treble = m.trebleMatch(sync, from, to)
	m.levels(&d, sync, from, to)
	m.sides(&d, sync, from, to)
	d.Edge = m.theirs.edge(m.yours.step())
	return d
}

// trebleMatch returns how alike the treble of both is, at the usual moment. Two encoders
// leave out different things, so it also says how much is left of the original.
func (m *matcher) trebleMatch(sync clockwork, from, to float64) (match [2]float64) {
	const (
		size  = 4096 // about half a second
		half  = size * 45 / 100
		parts = 4 // of each half
	)
	f := newFFT(size)
	x, y := make([]complex128, size), make([]complex128, size)
	a, b := m.yours.treble, m.theirs.treble
	quietA, quietB := loudTreble(a)*1e-4, loudTreble(b)*1e-4
	var all [2][]float64
	for at := int(from * trebleRate); at+size <= min(int(to*trebleRate), len(a)); at += size {
		start := sync.theirs(float64(at)/trebleRate) * trebleRate
		whole := int(math.Floor(start))
		if whole < 0 || whole+size > len(b) {
			continue
		}
		powerA, powerB := 0.0, 0.0
		for i := range x {
			u, v := complex128(a[at+i]), complex128(b[whole+i])
			powerA += real(u)*real(u) + imag(u)*imag(u)
			powerB += real(v)*real(v) + imag(v)*imag(v)
			x[i], y[i] = u*complex(f.window[i], 0), v*complex(f.window[i], 0)
		}
		if powerA <= quietA*size && powerB <= quietB*size {
			continue
		}
		f.transform(x)
		f.transform(y)
		for side := range all {
			total := 0.0
			for part := range parts {
				first := -half + half*(side*parts+part)/parts
				var both complex128
				ofX, ofY := 0.0, 0.0
				for i := first; i < first+half/parts; i++ {
					u, v := x[(i+size)%size], y[(i+size)%size]
					both += cmplx.Conj(u) * v * cmplx.Rect(1, 2*math.Pi*float64(i)*(start-float64(whole))/size)
					ofX += real(u)*real(u) + imag(u)*imag(u)
					ofY += real(v)*real(v) + imag(v)*imag(v)
				}
				if ofX > 0 && ofY > 0 {
					total += cmplx.Abs(both) / math.Sqrt(ofX*ofY)
				}
			}
			all[side] = append(all[side], total/parts)
		}
	}
	for side := range all {
		match[side] = percentile(all[side], 0.5)
	}
	return match
}

func loudTreble(all []complex64) float64 {
	var powers []float64
	for block := range slices.Chunk(all, trebleRate/10) {
		sum := 0.0
		for _, v := range block {
			sum += float64(real(v)*real(v) + imag(v)*imag(v))
		}
		powers = append(powers, sum/float64(len(block)))
	}
	return percentile(powers, 0.9)
}

// power returns that of a band at some time, or 0 outside of the song.
func (t *Track) power(at float64, band int) float64 {
	at /= frameTime
	i := int(math.Floor(at))
	if i < 0 || i+1 >= len(t.frames) {
		return 0
	}
	part := at - float64(i)
	return float64(t.frames[i][band])*(1-part) + float64(t.frames[i+1][band])*part
}

// levels compares how loud the bands are, half a second at a time.
func (m *matcher) levels(d *Detail, sync clockwork, from, to float64) {
	const (
		calm  = 20 // frames, half a second
		quiet = 30 // dB below the loud parts
	)
	// Fading in and out, or a drum at the edge would count in one file and not in the other.
	var weight [calm]float64
	for i := range weight {
		weight[i] = (0.5 - 0.5*math.Cos(2*math.Pi*(float64(i)+0.5)/calm)) * 2 / calm
	}
	var usual, wobble [len(levelBands)]float64
	var heard [len(levelBands)]bool
	loudest := math.Inf(-1)
	var tops [len(levelBands)]float64
	for b := range levelBands {
		var yours, theirs []float64
		for at := from; at+calm*frameTime <= to; at += calm / 2 * frameTime {
			u, v := 0.0, 0.0
			for i := range calm {
				t := at + float64(i)*frameTime
				u += weight[i] * m.yours.power(t, b)
				v += weight[i] * m.theirs.power(sync.theirs(t), b)
			}
			yours, theirs = append(yours, decibels(u)), append(theirs, decibels(v))
		}
		topYours, topTheirs := percentile(slices.Clone(yours), 0.9), percentile(slices.Clone(theirs), 0.9)
		tops[b] = topYours
		loudest = max(loudest, topYours)
		var changes []float64
		for i := range yours {
			if yours[i] > topYours-quiet || theirs[i] > topTheirs-quiet {
				changes = append(changes, max(theirs[i], topTheirs-quiet-10)-max(yours[i], topYours-quiet-10))
			}
		}
		if len(changes) == 0 {
			continue
		}
		usual[b] = percentile(changes, 0.5)
		for i := range changes {
			changes[i] = math.Abs(changes[i] - usual[b])
		}
		wobble[b] = percentile(changes, 0.9)
	}
	for b := range heard {
		heard[b] = tops[b] > loudest-50
	}
	const treble = len(levelBands) - 1
	low, high := math.Inf(1), math.Inf(-1)
	for b := range treble {
		if heard[b] {
			low, high = min(low, usual[b]), max(high, usual[b])
			d.Wobble = max(d.Wobble, wobble[b])
		}
	}
	if high < low {
		return
	}
	d.Balance = high - low
	if heard[treble] {
		d.TrebleBalance = max(usual[treble]-high, low-usual[treble], 0)
		d.TrebleWobble = wobble[treble]
	}
}

// width returns the power of what isn't the same on both sides, next to that of the rest,
// in dB, between two moments. lean is 1 or -1 if everything comes from one side.
func (t *Track) width(from, to float64) (width, lean float64) {
	mm, ms, ss := 1e-12, 0.0, 0.0
	for i := max(int(from*lowRate), 0); i < min(int(to*lowRate), len(t.low), len(t.side)); i++ {
		m, s := float64(t.low[i]), float64(t.side[i])
		mm, ms, ss = mm+m*m, ms+m*s, ss+s*s
	}
	return decibels(max(ss-ms*ms/mm, 0) / mm), ms / mm
}

const (
	monoWidth = -45 // dB. Less than that isn't heard.
	oneSided  = 0.7
)

func (m *matcher) sides(d *Detail, sync clockwork, from, to float64) {
	// Only where both play: what one of them has on top can be wider or narrower.
	yours, leanYours := m.yours.width(from, to)
	theirs, leanTheirs := m.theirs.width(sync.theirs(from), sync.theirs(to))
	d.YoursMono, d.TheirsMono = yours < monoWidth, theirs < monoWidth
	switch {
	case !d.YoursMono && theirs < yours-10, math.Abs(leanTheirs) > oneSided && math.Abs(leanYours) < oneSided:
		d.Stereo = StereoLost
	case !d.TheirsMono && yours < theirs-10, math.Abs(leanYours) > oneSided && math.Abs(leanTheirs) < oneSided:
		d.Stereo = StereoGained
	case d.YoursMono && d.TheirsMono:
	case math.Abs(yours-theirs) > 3, math.Abs(leanYours-leanTheirs) > 0.3:
		d.Stereo = StereoOther
	case min(yours, theirs) > -30:
		d.Sides = m.compareSides(sync, from, to)
		d.Sides.Width = theirs - yours
	}
}

// compareSides does for the sides what judge and explain do for the middle.
func (m *matcher) compareSides(sync clockwork, from, to float64) (s Sides) {
	only := &matcher{yours: &Track{low: m.yours.side, frames: m.yours.sideFrames}, theirs: &Track{low: m.theirs.side, frames: m.theirs.sideFrames},
		fft: m.fft, u: m.u, c: m.c, x: m.x,
		quietYours: max(silence(m.yours.side), m.quietYours*10), quietTheirs: max(silence(m.theirs.side), m.quietTheirs*10)}
	const quiet = 1e-3 // next to the middle
	var all []float64
	swapped := 0
	for at := int(from * lowRate); at+segmentSize <= min(int(to*lowRate), len(m.yours.side)); at += segmentSize {
		start := int(sync.theirs(float64(at)/lowRate) * lowRate)
		if start < 0 || start+segmentSize > len(m.theirs.side) {
			continue
		}
		a, b := m.yours.side[at:at+segmentSize], m.theirs.side[start:start+segmentSize]
		middleA, middleB := m.yours.low[at:at+segmentSize], m.theirs.low[start:start+segmentSize]
		if power(a) < max(only.quietYours, power(middleA)*quiet) && power(b) < max(only.quietTheirs, power(middleB)*quiet) {
			continue
		}
		side := only.segment(a, b)
		all = append(all, side.similarity)
		// If both are upside down, nobody hears it.
		if side.inverted != m.segment(middleA, middleB).inverted {
			swapped++
		}
	}
	s.Weakest = 1
	if len(all) > 4 {
		s.Weakest, s.Swapped = percentile(all, lowest), swapped*2 > len(all)
	}
	line := only.loudnessLine(sync, from, to)
	for _, jump := range line.jumps() {
		s.Jumps, s.Longest = s.Jumps+1, max(s.Longest, jump.Length)
	}
	return s
}

// loudnessLine is how loud both files are where the voices are, at every frame of the time
// that they share.
type loudnessLine struct {
	from                float64
	yours, theirs       []float64 // dB
	topYours, topTheirs float64   // of the loud parts
	usual               float64   // how much louder theirs is
}

const lineSteps = 5 // frames that each level covers

func (m *matcher) loudnessLine(sync clockwork, from, to float64) (l loudnessLine) {
	level := func(t *Track, at float64) float64 {
		sum := 0.0
		for i := range lineSteps {
			for band := 1; band < len(levelBands)-1; band++ {
				sum += t.power(at+float64(i-lineSteps/2)*frameTime, band)
			}
		}
		return decibels(sum / lineSteps)
	}
	l.from = from + lineSteps/2*frameTime
	for at := l.from; at+lineSteps/2*frameTime < to; at += frameTime {
		l.yours, l.theirs = append(l.yours, level(m.yours, at)), append(l.theirs, level(m.theirs, sync.theirs(at)))
	}
	l.topYours, l.topTheirs = percentile(slices.Clone(l.yours), 0.9), percentile(slices.Clone(l.theirs), 0.9)
	var changes []float64
	for i := range l.yours {
		if l.heard(i) {
			changes = append(changes, l.change(i))
		}
	}
	l.usual = percentile(changes, 0.5)
	return l
}

func (l *loudnessLine) heard(i int) bool {
	return l.yours[i] > l.topYours-25 || l.theirs[i] > l.topTheirs-25
}

func (l *loudnessLine) change(i int) float64 {
	return max(l.theirs[i], l.topTheirs-40) - max(l.yours[i], l.topYours-40)
}

// jumps finds the moments at which one file is suddenly much louder than the other, such as
// a word that was cut out.
func (l *loudnessLine) jumps() (found []Passage) {
	const jump = 6 // dB
	sign := func(i int) int {
		switch c := l.change(i) - l.usual; {
		case !l.heard(i):
		case c < -jump:
			return -1
		case c > jump:
			return 1
		}
		return 0
	}
	for i := 0; i < len(l.yours); {
		start, kind := i, sign(i)
		for i < len(l.yours) && sign(i) == kind {
			i++
		}
		if kind != 0 && i-start >= lineSteps {
			found = append(found, Passage{At: l.from + float64(start)*frameTime, Length: float64(i-start) * frameTime})
		}
	}
	return found
}

// rise returns how much louder both files are in a passage than right before and after it.
func (l *loudnessLine) rise(p Passage) (yours, theirs float64) {
	from, to := int((p.At-l.from)/frameTime), int((p.At+p.Length-l.from)/frameTime)+1
	const around = int(2 / frameTime)
	mean := func(levels []float64, ranges ...[2]int) float64 {
		sum, n := 0.0, 0.0
		for _, r := range ranges {
			for _, v := range levels[min(max(r[0], 0), len(levels)):min(max(r[1], 0), len(levels))] {
				sum, n = sum+math.Pow(10, v/10), n+1
			}
		}
		return decibels(sum / max(n, 1))
	}
	diff := func(levels []float64) float64 {
		return mean(levels, [2]int{from, to}) - mean(levels, [2]int{from - around, from - lineSteps}, [2]int{to + lineSteps, to + around})
	}
	return diff(l.yours), diff(l.theirs)
}

// cutOff reports whether yours ends in the middle of the sound of theirs, instead of where the
// song does. At the start that would prove nothing: many songs begin at full volume, and then
// what comes before it can be talk.
func (m *matcher) cutOff(sync clockwork, end float64) bool {
	loud := func(low []float32, at float64) bool {
		from := max(int(at*lowRate), 0)
		to := min(from+lowRate/10, len(low))
		return from < to && power(low[from:to]) > silence(low)*1e3 // 20 dB below the loud parts
	}
	// Two moments on each side, because a beat has gaps.
	both := func(low []float32, at, step float64) bool { return loud(low, at) || loud(low, at+step) }
	return end > float64(len(m.yours.low))/lowRate-0.15 && both(m.yours.low, end-0.12, -0.1) && both(m.theirs.low, sync.theirs(end)+0.05, 0.15)
}
