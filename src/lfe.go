package main

import "math"

// The LFE filter leaves a speaker only the low end, the way a cinema's LFE channel does
// for the subwoofer: 24 dB per octave above the edge. Such a speaker plays underneath
// the others and takes nothing away from them, so what the filter cuts is not missing.
//
// The filter runs over the sound forwards and then backwards. That way the low end does
// not come later than the same sound on the other speakers.

const (
	lfeReach = 4096 // samples on either side that shape the result, enough down to 30 Hz
	lfeMin   = 30
	lfeMax   = 300
)

// lowEnd filters one speaker's part block by block.
type lowEnd struct {
	hz            int
	at            int64     // where the last block began
	raw, tmp, was []float64 // raw is the part from at-lfeReach on, with as much again behind the block
}

// block puts the low end of the samples from at on into out. fill hands over the part
// itself for any stretch of time. Blocks that follow each other only ask for what is new.
func (f *lowEnd) block(out []float64, at int64, hz int, fill func(dst []float64, at int64)) {
	n, k := len(out)+2*lfeReach, len(out)
	next := len(f.raw) == n && at == f.at+int64(k)
	if next {
		copy(f.raw, f.raw[k:])
		fill(f.raw[n-k:], at+lfeReach)
	} else {
		f.raw, f.tmp, f.was = make([]float64, n), make([]float64, n), make([]float64, k)
		fill(f.raw, at-lfeReach)
	}
	f.pass(out, hz)
	if next && f.hz != hz { // another edge comes in gently
		f.pass(f.was, f.hz)
		glide(out, f.was)
	}
	f.at, f.hz = at, hz
}

func (f *lowEnd) pass(out []float64, hz int) {
	lp := passFilter(float64(hz), rate, false)
	for i, v := range f.raw {
		f.tmp[i] = lp.step(v)
	}
	lp = passFilter(float64(hz), rate, false)
	for i := len(f.tmp) - 1; i >= lfeReach; i-- {
		if v := lp.step(f.tmp[i]); i < lfeReach+len(out) {
			out[i-lfeReach] = v
		}
	}
}

// glide turns from into to over the length of the block.
func glide(to, from []float64) {
	for i := range to {
		x := float64(i) / float64(len(to))
		to[i] = from[i]*(1-x) + to[i]*x
	}
}

// lowPeak is the largest value the low end of a whole part reaches. It works on a
// sixteenth of the samples, which is plenty for what is left below 300 Hz.
func lowPeak(part []float64, hz int) float64 {
	const every = 16
	x := make([]float64, len(part)/every)
	for i := range x {
		for _, v := range part[i*every : (i+1)*every] {
			x[i] += v / every
		}
	}
	peak := 0.0
	lp := passFilter(float64(hz), rate/every, false)
	for i, v := range x {
		x[i] = lp.step(v)
	}
	lp = passFilter(float64(hz), rate/every, false)
	for i := len(x) - 1; i >= 0; i-- {
		peak = max(peak, math.Abs(lp.step(x[i])))
	}
	return peak
}
