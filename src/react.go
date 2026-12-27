package main

import (
	"math"
	"strings"
)

// Sound Glow follows bass, middle, treble and overall loudness, each above a threshold
// made for whole songs, so a single quiet voice barely moves it. A HomePod mini measures
// them on the left channel, but plays left and right added together. Whatever is on the
// left and upside down on the right drives the light and cancels out before the speaker.
// Chordus puts two tones there that follow the pod's own part.

// The pod also levels out loudness, before it adds up the channels, and takes the treble
// tone for part of the music. So the tones are no stronger than they need to be: with them
// a single voice moves the light about as much as a whole song does.

// reaction is how strong a show wants the tones, 0..1.
func (sh *Show) reaction() float64 {
	switch sh.Glow {
	case glowOff, glowPlain:
		return 0
	case glowStrong:
		return 1
	}
	return 0.55
}

const (
	glowLead  = rate / 10 // the pod smooths what it measures, so its light runs late
	glowRange = 18.0      // dB from dark to full, below the part's own loud moments
	glowFloor = -38.0     // dB: a part that never gets louder counts as almost silent
	glowTop   = 32000     // left and right stay below this
)

// follows reports whether the tones work here. They need a speaker that adds up both
// channels, which a mini in a stereo pair does not do. The mini 2 has not been looked at.
func (sp Speaker) follows() bool {
	mini := strings.HasPrefix(sp.Model, "AudioAccessory5,") || strings.HasPrefix(sp.Model, "AudioAccessorySingle5,")
	return mini && sp.hasGlow() && !sp.Paired
}

// glowDrive makes the tones for one speaker, block by block.
type glowDrive struct {
	ref, slow float64 // dB: the loudest lately, and the last second or so
	x         float64 // how far the light should be up, 0..2
	low, high float64 // tone amplitudes now, 0..1
	pl, ph    float64 // tone phases

	bass, mid, top biquad // what the part has of its own
}

type biquad struct{ b0, b1, b2, a1, a2, x1, x2, y1, y2 float64 }

func (f *biquad) step(x float64) float64 {
	y := f.b0*x + f.b1*f.x1 + f.b2*f.x2 - f.a1*f.y1 - f.a2*f.y2
	f.x2, f.x1, f.y2, f.y1 = f.x1, x, f.y1, y
	return y
}

// passFilter is a second-order low-pass, or high-pass, with the edge at hz, for sound
// with that many samples per second.
func passFilter(hz, samples float64, high bool) biquad {
	s, c := math.Sincos(2 * math.Pi * hz / samples)
	a := s / math.Sqrt2
	n := 1 + a
	k := (1 - c) / 2 / n
	m := 2 * k
	if high {
		k = (1 + c) / 2 / n
		m = -2 * k
	}
	return biquad{b0: k, b1: m, b2: k, a1: -2 * c / n, a2: (1 - a) / n}
}

// bandFilter keeps an octave around hz.
func bandFilter(hz float64) biquad {
	w := 2 * math.Pi * hz / rate
	s, c := math.Sincos(w)
	a := s * math.Sinh(math.Ln2/2*w/s)
	return biquad{b0: a / (1 + a), b2: -a / (1 + a), a1: -2 * c / (1 + a), a2: (1 - a) / (1 + a)}
}

func newGlowDrive() *glowDrive {
	return &glowDrive{ref: glowFloor, slow: glowFloor - glowRange,
		bass: passFilter(180, rate, false), mid: bandFilter(800), top: passFilter(3500, rate, true)}
}

// write puts a mono block (in 16-bit units) out as left and right. ahead is the same
// part glowLead samples later. Left plus right is always exactly twice the block.
func (g *glowDrive) write(b []byte, mix, ahead []float64, amount float64) {
	const half = 512
	const dt = float64(half) / rate
	for h := 0; h+half <= len(mix); h += half {
		var e, lo, mi, hi float64
		for _, v := range ahead[h : h+half] {
			v /= 32768
			l, m, t := g.bass.step(v), g.mid.step(v), g.top.step(v)
			e, lo, mi, hi = e+v*v, lo+l*l, mi+m*m, hi+t*t
		}
		db := 10 * math.Log10(e/half+1e-12)
		g.ref = max(glowFloor, db, g.ref-0.4*dt)
		db = max(db, g.ref-glowRange-6)
		// Loudness against the part's own loud moments, and more for what stands out from
		// the last second: beats and syllables, not just presence.
		lev := max(0, 1+(db-g.ref)/glowRange)
		hit := max(-0.5, min(1, (db-g.slow)/9))
		g.slow += (db - g.slow) * dt / 0.8
		x := 0.25 + 0.5*hit
		if hit > 0 {
			x = 0.25 + 1.8*hit
		}
		if amount == 0 {
			x = 0
		}
		// Short hits linger, or the pod would smooth them away.
		g.x = max(lev*x, g.x*math.Exp(-dt/0.12))
		if g.x < 1e-3 {
			g.x = 0
		}
		// Up to the pod's threshold at once, then in step with the part. What the part has
		// of its own counts too. Treble makes the patch of light larger. Bass makes it
		// brighter and moves it, but so does the middle, and both together push it off
		// the edge.
		more := func(want, own float64) float64 { return math.Sqrt(max(0, want*want-2*own/half)) }
		low := more(min(0.1, 2*g.x)+0.35*g.x, lo) * max(0, 1-math.Sqrt(2*mi/half)/0.2)
		g.tones(b, h, mix[h:h+half], min(low, 0.6), more(min(0.025, 0.06*g.x)+0.055*amount*g.x, hi))
	}
}

// tones writes mix from sample at on, with the tones gliding to low and high.
func (g *glowDrive) tones(b []byte, at int, mix []float64, low, high float64) {
	// Both sines are turned on from sample to sample, and begin anew from their phase with
	// every block, so nothing adds up.
	const stepL, stepH = 2 * math.Pi * 20 / rate, 2 * math.Pi * 14000 / rate
	sl, cl := math.Sincos(g.pl)
	sh, ch := math.Sincos(g.ph)
	for i, v := range mix {
		k := float64(i) / float64(len(mix))
		s := (g.low+(low-g.low)*k)*sl + (g.high+(high-g.high)*k)*sh
		sl, cl = sl*turnL.cos+cl*turnL.sin, cl*turnL.cos-sl*turnL.sin
		sh, ch = sh*turnH.cos+ch*turnH.sin, ch*turnH.cos-sh*turnH.sin
		m := clip(v)
		room := max(0, glowTop-math.Abs(float64(m)))
		d := clip(max(-room, min(room, s*32768)))
		putLR(b, at+i, m+d, m-d)
	}
	g.pl = math.Mod(g.pl+stepL*float64(len(mix)), 2*math.Pi)
	g.ph = math.Mod(g.ph+stepH*float64(len(mix)), 2*math.Pi)
	g.low, g.high = low, high
}

type turned struct{ sin, cos float64 }

func turnBy(hz float64) turned { s, c := math.Sincos(2 * math.Pi * hz / rate); return turned{s, c} }

var turnL, turnH = turnBy(20), turnBy(14000)

func putLR(b []byte, i int, l, r int16) {
	b[i*4], b[i*4+1] = byte(l), byte(uint16(l)>>8)
	b[i*4+2], b[i*4+3] = byte(r), byte(uint16(r)>>8)
}
