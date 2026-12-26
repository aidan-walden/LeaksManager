package audio

import (
	"cmp"
	"context"
	"math"
	"math/cmplx"
	"slices"
)

const (
	hop         = 256 // of the features, 32 ms
	featureSize = 1024
	features    = 12

	segmentSize = 8192 // about a second
	segmentHop  = segmentSize / 2
	maxOffsets  = 8 // guesses to look at closely
)

// Sameness says whether two files hold the same recording.
type Sameness int

const (
	Different Sameness = iota
	// Unsure means that they play the same thing at the same time and still don't sound the
	// same: an edit, another mix, or one recorded with a microphone.
	Unsure
	Same
)

// Passage is a short part that only sounds different in one place of the same recording.
type Passage struct {
	At, Length float64 // seconds, in yours
	// InYours means that something is on top of the music in yours, such as a tag, and
	// InTheirs the same for theirs. Neither means that the parts just differ.
	InYours, InTheirs bool
	// GapInYours means that yours gets much quieter there, and theirs doesn't.
	GapInYours, GapInTheirs bool
}

// Comparison describes a file, theirs, next to the one the user has, yours.
type Comparison struct {
	Sameness Sameness
	// OtherSpeed is true if one of them plays faster. Then they are Different.
	OtherSpeed bool
	// Offset is how many seconds into theirs yours starts. It can be negative.
	Offset float64
	// How many seconds of music the one has before the start or after the end of the other's.
	// Silence doesn't count. All four are 0 if the files begin and end together, or if it
	// isn't certain that they are the same recording up to that point.
	MissingStart, MissingEnd float64 // from yours
	ExtraStart, ExtraEnd     float64 // from theirs
	// CutOff means that yours stops in the middle of the sound. If not, what is missing at the
	// end may never have been a part of the song. Nothing tells that for the start.
	CutOff bool
	// Where the music begins and ends, each on the clock of its own file.
	YoursFrom, YoursTo, TheirsFrom, TheirsTo float64
	Passages                                 []Passage
	// Similarity is that of the typical second, and Matching the share of seconds that match.
	Similarity, Matching float64
	Detail               Detail // only for the Same
}

const (
	// Encoding the same recording again leaves a similarity of 0.95 or more, even at 64 kbps.
	sameSegment = 0.9
	// minGap is the shortest missing part worth a word, in seconds. Encoders add less.
	minGap = 0.3
	// maxDrift is the largest difference in speed that two copies have by themselves.
	maxDrift = 1e-4
	// Longer differences are another version, not a tag.
	maxPassage      = 20.0 // seconds
	maxPassageShare = 0.15
	// edge is how close to the start or the end a passage has to be to cover it, in seconds.
	edge = 3.0
)

// Compare lines up two files and says how they differ.
func Compare(ctx context.Context, yours, theirs *Track) (Comparison, error) {
	m := newMatcher(yours, theirs)
	var offset int
	best, second := 0.0, 0.0
	for _, guess := range m.offsets() {
		all, err := m.segments(ctx, guess, 6)
		if err != nil {
			return Comparison{}, err
		}
		score := 0.0
		for _, s := range all {
			if s.similarity > 0.5 {
				score += s.similarity
			}
		}
		// The same place can come up twice, as neighbours.
		if near := math.Abs(float64(guess-offset)) < lowRate/2; score > best {
			if !near {
				second = best
			}
			best, offset = score, guess
		} else if !near {
			second = max(second, score)
		}
	}
	all, err := m.segments(ctx, offset, 1)
	if err != nil || len(all) == 0 {
		return Comparison{}, err
	}
	c := m.judge(all, offset)
	// Music that repeats itself fits in several places, and then nobody knows what is missing.
	if c.Sameness == Same && second > best*0.95 {
		c.Sameness = Unsure
		c.MissingStart, c.MissingEnd, c.ExtraStart, c.ExtraEnd = 0, 0, 0, 0
	}
	return c, nil
}

func (m *matcher) judge(all []segment, offset int) (c Comparison) {
	var matched []segment
	for _, s := range all {
		if s.similarity >= sameSegment {
			matched = append(matched, s)
		}
	}
	base, drift := line(matched)
	fits := func(s segment) bool { return math.Abs(s.lag-base-drift*float64(s.at)) < 3 }
	c.OtherSpeed = len(matched) >= 10 && math.Abs(drift) > maxDrift
	lag := base
	if len(matched) < 10 {
		lag = median(all, func(s segment) float64 { return s.lag })
	}
	start := float64(offset) + lag // of yours, in theirs
	c.Offset = start / lowRate

	// Where the music is, on the clock of yours.
	yourStart, yourEnd := audible(m.yours.low, m.quietYours)
	theirStart, theirEnd := audible(m.theirs.low, m.quietTheirs)
	c.YoursFrom, c.YoursTo, c.TheirsFrom, c.TheirsTo = yourStart, yourEnd, theirStart, theirEnd
	theirStart, theirEnd = theirStart-c.Offset, theirEnd-c.Offset
	gap := func(seconds float64) float64 {
		if seconds < minGap {
			return 0
		}
		return seconds
	}
	c.MissingStart, c.ExtraStart = gap(yourStart-theirStart), gap(theirStart-yourStart)
	c.MissingEnd, c.ExtraEnd = gap(theirEnd-yourEnd), gap(yourEnd-theirEnd)

	// What is outside of both is missing, not different.
	first, last := max(yourStart, theirStart), min(yourEnd, theirEnd)
	inside := all[:0:0]
	for _, s := range all {
		if at := float64(s.at) / lowRate; at >= first-0.1 && at+float64(segmentSize)/lowRate <= last+0.1 {
			inside = append(inside, s)
		}
	}
	if len(inside) == 0 {
		return c
	}
	c.Similarity = median(inside, func(s segment) float64 { return s.similarity })
	gainYours := median(matched, func(s segment) float64 { return s.gainYours })
	gainTheirs := median(matched, func(s segment) float64 { return s.gainTheirs })
	matching, longest, total := 0, 0.0, 0.0
	for i := 0; i < len(inside); {
		if s := inside[i]; s.similarity >= sameSegment && fits(s) {
			matching++
			i++
			continue
		}
		from := i
		for i < len(inside) && (inside[i].similarity < sameSegment || !fits(inside[i])) {
			i++
		}
		run := inside[from:i]
		// The segments overlap by half, so a run is longer than what is different in it.
		length := max(float64(run[len(run)-1].at-run[0].at)/lowRate, 0.5)
		longest, total = max(longest, length), total+length
		contained := func(gain func(segment) float64, usual float64) bool {
			return usual > 0 && math.Abs(median(run, gain)/usual-1) < 0.15
		}
		inYours := contained(func(s segment) float64 { return s.gainYours }, gainYours)
		inTheirs := contained(func(s segment) float64 { return s.gainTheirs }, gainTheirs)
		c.Passages = append(c.Passages, Passage{At: float64(run[0].at+segmentHop) / lowRate, Length: length,
			InYours: inYours && !inTheirs, InTheirs: inTheirs && !inYours})
	}
	c.Matching = float64(matching) / float64(len(inside))
	overlap := last - first
	// An edit near the start or the end moves everything beyond it. That isn't missing music.
	moved := func(near func(Passage) bool) bool {
		return slices.ContainsFunc(c.Passages, func(p Passage) bool { return !p.InYours && !p.InTheirs && near(p) })
	}
	if moved(func(p Passage) bool { return p.At < first+edge }) {
		c.MissingStart, c.ExtraStart = 0, 0
	}
	if moved(func(p Passage) bool { return p.At+p.Length > last-edge }) {
		c.MissingEnd, c.ExtraEnd = 0, 0
	}
	switch {
	case c.OtherSpeed:
		c.Sameness = Different
	case (overlap >= shortSong || m.short) && longest <= maxPassage && total <= overlap*maxPassageShare:
		c.Sameness = Same
	case c.Matching >= 0.3, c.Similarity >= 0.6 && steady(inside):
		c.Sameness = Unsure
	}
	if c.Sameness != Same {
		c.MissingStart, c.MissingEnd, c.ExtraStart, c.ExtraEnd = 0, 0, 0, 0
		return c
	}
	sync := clockwork{c.Offset, drift}
	c.CutOff = m.cutOff(sync, yourEnd)
	c.Detail = m.detail(inside, sync, first, last)
	c.explain(m.loudnessLine(sync, first, last))
	return c
}

// minTag is the shortest passage that can be a tag, in seconds. A segment that only touches
// it counts too, so about half a second of that isn't really a part of it.
const minTag = 1.5

// explain finds the short differences that a whole second hides, and says what they are.
func (c *Comparison) explain(line loudnessLine) {
	for _, jump := range line.jumps() {
		i := slices.IndexFunc(c.Passages, func(p Passage) bool {
			return jump.At < p.At+p.Length+0.5 && jump.At+jump.Length > p.At-0.5
		})
		if i < 0 {
			c.Passages = append(c.Passages, jump)
		} else if c.Passages[i].Length < minTag { // The jump says more exactly where it is.
			c.Passages[i].At, c.Passages[i].Length = jump.At, jump.Length
		}
	}
	slices.SortFunc(c.Passages, func(a, b Passage) int { return cmp.Compare(a.At, b.At) })
	for i := range c.Passages {
		p := &c.Passages[i]
		yours, theirs := line.rise(*p)
		// A tag makes the one file louder, and changes nothing in the other. A word that was
		// cut out does it the other way round.
		p.InYours = p.InYours && p.Length >= minTag && yours > 1.5 && theirs > -1.5
		p.InTheirs = p.InTheirs && p.Length >= minTag && theirs > 1.5 && yours > -1.5
		p.GapInYours = !p.InTheirs && yours < theirs-3 && yours < -3
		p.GapInTheirs = !p.InYours && theirs < yours-3 && theirs < -3
	}
}

// steady reports whether the files run side by side, which chance doesn't do.
func steady(all []segment) bool {
	lag := median(all, func(s segment) float64 { return s.lag })
	near := 0
	for _, s := range all {
		if math.Abs(s.lag-lag) < 8 {
			near++
		}
	}
	return near*10 >= len(all)*8
}

// audible returns where the music begins and ends, in seconds.
func audible(low []float32, quiet float64) (start, end float64) {
	const block = lowRate / 20
	first, last := -1, 0
	for i := 0; i+block <= len(low); i += block {
		if power(low[i:i+block]) >= quiet {
			if first < 0 {
				first = i
			}
			last = i + block
		}
	}
	return float64(max(first, 0)) / lowRate, float64(last) / lowRate
}

// line fits a straight line through the lags, so that a few wrong ones don't matter.
func line(all []segment) (base, slope float64) {
	if len(all) < 10 {
		return median(all, func(s segment) float64 { return s.lag }), 0
	}
	half := len(all) / 2
	var slopes []segment
	for i := range half {
		a, b := all[i], all[i+half]
		slopes = append(slopes, segment{lag: (b.lag - a.lag) / float64(b.at-a.at)})
	}
	slope = median(slopes, func(s segment) float64 { return s.lag })
	return median(all, func(s segment) float64 { return s.lag - slope*float64(s.at) }), slope
}

func median(all []segment, value func(segment) float64) float64 {
	if len(all) == 0 {
		return 0
	}
	values := make([]float64, len(all))
	for i, s := range all {
		values[i] = value(s)
	}
	slices.Sort(values)
	return values[len(values)/2]
}

// segment is about one second in which both files play.
type segment struct {
	at         int     // where it starts in yours, in samples
	lag        float64 // on top of the offset, in samples
	similarity float64 // 1 if both sound the same
	gainYours  float64 // how much of theirs is in yours
	gainTheirs float64 // how much of yours is in theirs
	bass       float64 // the similarity below bands, or -1 without any sound there
	inverted   bool    // One is the other upside down.
}

type matcher struct {
	yours, theirs           *Track
	quietYours, quietTheirs float64 // the power below which a file is silent
	short                   bool    // A song of a few seconds is enough, because it is known where it begins.
	fft                     *fft
	u, c, x                 []complex128
}

func newMatcher(yours, theirs *Track) *matcher {
	return &matcher{yours: yours, theirs: theirs, quietYours: silence(yours.low), quietTheirs: silence(theirs.low),
		fft: newFFT(segmentSize), u: make([]complex128, segmentSize), c: make([]complex128, segmentSize), x: make([]complex128, segmentSize)}
}

// silence returns the average power that counts as silence: far below the loud parts.
func silence(low []float32) float64 {
	var powers []float64
	for block := range slices.Chunk(low, lowRate/10) {
		powers = append(powers, power(block))
	}
	slices.Sort(powers)
	return max(powers[len(powers)*9/10]*1e-5, 1e-9) // 50 dB below, or -90 dB
}

func power(block []float32) float64 {
	sum := 0.0
	for _, v := range block {
		sum += float64(v) * float64(v)
	}
	return sum / float64(max(len(block), 1))
}

// loudness follows the energy in several bands. Only its changes count, so that neither the
// volume nor an equalizer matters.
func loudness(low []float32) [features][]float64 {
	f := newFFT(featureSize)
	work := make([]complex128, featureSize)
	frames := max(len(low)-featureSize, 0)/hop + 1
	var out [features][]float64
	for b := range out {
		out[b] = make([]float64, frames)
	}
	var last [features]float64
	for frame := range frames {
		clear(work)
		for i, v := range low[min(frame*hop, len(low)):min(frame*hop+featureSize, len(low))] {
			work[i] = complex(float64(v)*f.window[i], 0)
		}
		f.transform(work)
		for b := range out {
			// Bands of equal width on a logarithmic scale, from 100 to 3600 Hz.
			from := int(100 * math.Pow(36, float64(b)/features) * featureSize / lowRate)
			to := max(int(100*math.Pow(36, float64(b+1)/features)*featureSize/lowRate), from+1)
			sum := 1e-4
			for _, v := range work[from:to] {
				sum += real(v)*real(v) + imag(v)*imag(v)
			}
			level := math.Log(sum)
			if frame > 0 {
				out[b][frame] = max(-3, min(level-last[b], 3))
			}
			last[b] = level
		}
	}
	return out
}

// offsets guesses how far theirs is behind yours, in samples, the best guess first.
func (m *matcher) offsets() []int {
	a, b := loudness(m.yours.low), loudness(m.theirs.low)
	n, k := len(a[0]), len(b[0])
	size := 1
	for size < n+k {
		size *= 2
	}
	f := newFFT(size)
	sum, x, y := make([]complex128, size), make([]complex128, size), make([]complex128, size)
	for band := range features {
		clear(x)
		clear(y)
		for i, v := range a[band] {
			x[i] = complex(v, 0)
		}
		for i, v := range b[band] {
			y[i] = complex(v, 0)
		}
		f.transform(x)
		f.transform(y)
		for i := range sum {
			sum[i] += cmplx.Conj(x[i]) * y[i]
		}
	}
	f.inverse(sum)
	score := func(offset int) float64 { return real(sum[(offset+size)%size]) }

	minOverlap := min(n, k) / 3
	var best []int
	for offset := minOverlap - n; offset <= k-minOverlap; offset++ {
		if s := score(offset); s > score(offset-1) && s >= score(offset+1) {
			best = append(best, offset)
		}
	}
	slices.SortFunc(best, func(a, b int) int { return cmp.Compare(score(b), score(a)) })
	best = best[:min(len(best), maxOffsets)]
	for i := range best {
		best[i] *= hop
	}
	return best
}

// segments compares the files where they overlap, at every step-th segment.
func (m *matcher) segments(ctx context.Context, offset, step int) (all []segment, err error) {
	for at := max(0, -offset); at+segmentSize <= len(m.yours.low) && at+offset+segmentSize <= len(m.theirs.low); at += segmentHop * step {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		yours, theirs := m.yours.low[at:at+segmentSize], m.theirs.low[at+offset:at+offset+segmentSize]
		if power(yours) < m.quietYours && power(theirs) < m.quietTheirs {
			continue
		}
		s := m.segment(yours, theirs)
		s.at = at
		all = append(all, s)
	}
	return all, nil
}

// bands are the ranges that must all be similar. A beat alone would only fill the lowest.
var bands = [...]struct{ from, to int }{{200, 600}, {600, 1200}, {1200, 2200}, {2200, 3500}}

func bin(hz int) int { return hz * segmentSize / lowRate }

func (m *matcher) segment(yours, theirs []float32) (s segment) {
	// Two real signals fit in one transform.
	for i := range yours {
		m.x[i] = complex(float64(yours[i])*m.fft.window[i], float64(theirs[i])*m.fft.window[i])
	}
	m.fft.transform(m.x)
	for i := range m.u {
		a, b := m.x[i], cmplx.Conj(m.x[(segmentSize-i)%segmentSize])
		m.u[i], m.c[i] = (a+b)/2, (a-b)/2i
	}

	// Where the two line up best. Every frequency counts, not only the loud ones.
	clear(m.x)
	for i := bin(150); i < bin(3500); i++ {
		x := m.u[i] * cmplx.Conj(m.c[i])
		if size := cmplx.Abs(x); size > 0 {
			m.x[i] = x / complex(math.Pow(size, 0.6), 0)
		}
	}
	m.fft.inverse(m.x)
	at := func(lag int) float64 { return real(m.x[(lag+segmentSize)%segmentSize]) }
	best := 0
	for lag := -segmentSize / 8; lag <= segmentSize/8; lag++ {
		if math.Abs(at(lag)) > math.Abs(at(best)) {
			best = lag
		}
	}
	before, peak, after := at(best-1), at(best), at(best+1)
	fraction := 0.0
	if curve := before - 2*peak + after; curve != 0 {
		fraction = max(-0.5, min(0.5*(before-after)/curve, 0.5))
	}
	// at(lag) peaks where yours is behind theirs by lag.
	delay := float64(best) + fraction
	s.lag = -delay

	total, both, ofYours, ofTheirs := 0.0, 0.0, 0.0, 0.0
	counted := 0.0
	sumOf := func(from, to int) (sum [3]float64) {
		for i := bin(from); i < bin(to); i++ {
			turn := cmplx.Rect(1, 2*math.Pi*float64(i)*delay/segmentSize)
			sum[0] += real(m.u[i] * cmplx.Conj(m.c[i]) * turn)
			sum[1] += real(m.u[i])*real(m.u[i]) + imag(m.u[i])*imag(m.u[i])
			sum[2] += real(m.c[i])*real(m.c[i]) + imag(m.c[i])*imag(m.c[i])
		}
		return sum
	}
	var sums [len(bands)][3]float64
	for b, band := range bands {
		sums[b] = sumOf(band.from, band.to)
		ofYours += sums[b][1]
		ofTheirs += sums[b][2]
	}
	s.bass = -1
	if sum := sumOf(40, bands[0].from); sum[1] > ofYours*1e-2 || sum[2] > ofTheirs*1e-2 {
		s.bass = math.Abs(sum[0]) / math.Sqrt(max(sum[1]*sum[2], 1e-20))
	}
	for _, sum := range sums {
		both += sum[0]
		// A band without sound says nothing.
		if sum[1] < ofYours*1e-4 && sum[2] < ofTheirs*1e-4 {
			continue
		}
		counted++
		if sum[1] > 0 && sum[2] > 0 {
			total += math.Abs(sum[0]) / math.Sqrt(sum[1]*sum[2])
		}
	}
	s.inverted = both < 0
	if counted > 0 {
		s.similarity = total / counted
	}
	if ofYours > 0 && ofTheirs > 0 {
		s.gainYours, s.gainTheirs = math.Abs(both)/ofTheirs, math.Abs(both)/ofYours
	}
	return s
}
