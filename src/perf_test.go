package main

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"
)

// bigRig is a live player with a full house: 19 minis whose light follows, two HomePods
// and a Phantom with the LFE filter.
func bigRig(tb testing.TB) *Player {
	sh, _ := liveShow(tb.TempDir() + "/live.json")
	on := []castSpeaker{{"big1", "Big 1", "homepod"}, {"big2", "Big 2", "homepod"}, {"phantom", "Phantom", "phantom"}}
	ss := map[string]*session{}
	for _, s := range on {
		ss[s.id] = &session{sp: Speaker{ID: s.id, Kind: s.kind}}
	}
	for i := range 19 {
		id := fmt.Sprint("m", i)
		on = append(on, castSpeaker{id, fmt.Sprint("Mini ", i), "mini"})
		ss[id] = &session{sp: Speaker{ID: id, Kind: "mini", Model: "AudioAccessory5,1", OS: "27.2"}}
	}
	sh.liveCast(on)
	sh.Cast["phantom"].LFE = 120
	l := newLive(nil)
	r := rand.New(rand.NewSource(2))
	l.index = map[string]int{}
	for _, s := range liveStems {
		l.index[s.id] = len(l.ring)
		row := make([]float32, liveRing)
		for i := range row {
			row[i] = float32(r.NormFloat64() * 0.02)
		}
		l.ring, l.levels = append(l.ring, row), append(l.levels, make([]float32, levelRing))
	}
	l.end = 900000
	p := &Player{live: l, show: sh, prefs: map[string]*SpeakerPrefs{}, sessions: ss, what: "live", startMS: time.Now().UnixMilli() - 3600000} // long ago, so nobody waits for a turn
	p.newScore()
	return p
}

// One second of sound for the full house, everything Chordus does to it before the engines.
func BenchmarkFullHouseSecond(b *testing.B) {
	p := bigRig(b)
	r := rand.New(rand.NewSource(4))
	var fills []func(int64, []byte) bool
	for id := range p.show.Cast {
		fills = append(fills, p.liveSource(0)(id, make(chan struct{})))
	}
	buf := make([]byte, 1024*frameBytes)
	n, played, began := int64(0), 0, time.Now()
	block := func() {
		played++
		for _, s := range p.sessions { // news from the speaker about every 11 blocks
			if n/1024%11 == 0 {
				s.late.add(began.Add(time.Duration(played)*time.Second*1024/rate), float64(played)/4+r.NormFloat64()*300)
			}
		}
		if n > 700000 { // stay inside the ring
			n = 300 * 1024
		}
		for _, f := range fills {
			if !f(n, buf) {
				b.Fatal("ended")
			}
		}
		n += 1024
	}
	for range 260 {
		block()
	}
	b.ResetTimer()
	for range b.N {
		for range 43 {
			block()
		}
	}
	b.ReportMetric(float64(b.Elapsed().Milliseconds())/float64(b.N)/10, "%core")
	_ = math.Pi
}

func BenchmarkTones(b *testing.B) {
	g, buf, mix := newGlowDrive(), make([]byte, 1024*frameBytes), make([]float64, 1024)
	for i := range mix {
		mix[i] = 3000 * math.Sin(float64(i)/9)
	}
	for range b.N {
		g.write(buf, mix, mix, 0.55)
	}
}

// What follows is the plain way of doing two things that run for every sample. The quick
// ways have to give the same.

func (l *Live) plainBlend(out []float64, c, a, z int64, old, w map[string]float64) {
	if old == nil {
		old = w
	}
	oldest := l.end - liveRing + 1
	for id, i := range l.index {
		from, to := old[id], w[id]
		at := func(n int64) float64 {
			if n < 0 || n < oldest || n >= l.end {
				return 0
			}
			return float64(l.ring[i][n%liveRing])
		}
		for k := range out {
			x := float64(k) / float64(len(out))
			off := float64(z-a) * x // where between the samples it reads, moving from a to z
			i := math.Floor(off)
			n := c + int64(k) + a + int64(i)
			v := at(n)*(1-(off-i)) + at(n+1)*(off-i)
			out[k] += v * (from + (to-from)*x)
		}
	}
}

func TestBlend(t *testing.T) {
	l := bigRig(t).live
	r := rand.New(rand.NewSource(6))
	for _, end := range []int64{900000, liveRing + 300, 5*liveRing + 77} {
		l.end = end
		for n := range 400 {
			size := []int{1024, 1024 + 2*lfeReach}[n%2]
			c := end - r.Int63n(liveRing+4096) + 1500 // past both ends of what is there
			if n%10 == 0 {
				c = -r.Int63n(3000)
			}
			a := r.Int63n(5) - 2
			z := a + r.Int63n(2*followFast+1) - followFast
			old, w := map[string]float64{"vocal": 1, "bass": r.Float64()}, map[string]float64{"vocal": 1, "kick": r.Float64()}
			switch n % 3 {
			case 0:
				old = nil
			case 1:
				old = w
			}
			got, want := make([]float64, size), make([]float64, size)
			l.blend(got, c, a, z, old, w)
			l.plainBlend(want, c, a, z, old, w)
			for i := range got {
				if math.Abs(got[i]-want[i]) > 1e-12 {
					t.Fatalf("end %d, from %d, sample %d: %g, want %g", end, c, i, got[i], want[i])
				}
			}
		}
	}
}

func TestTones(t *testing.T) {
	g, r := newGlowDrive(), rand.New(rand.NewSource(7))
	low, high, pl, ph := 0.0, 0.0, 0.0, 0.0
	mix, b := make([]float64, 512), make([]byte, 512*frameBytes)
	off := 0
	for range 26000 { // five minutes
		for i := range mix {
			mix[i] = 4000 * r.NormFloat64()
		}
		lo, hi := 0.6*r.Float64(), 0.08*r.Float64()
		g.tones(b, 0, mix, lo, hi)
		for i, v := range mix {
			k := float64(i) / 512
			s := (low+(lo-low)*k)*math.Sin(pl) + (high+(hi-high)*k)*math.Sin(ph)
			pl = math.Mod(pl+2*math.Pi*20/rate, 2*math.Pi)
			ph = math.Mod(ph+2*math.Pi*14000/rate, 2*math.Pi)
			m := clip(v)
			room := max(0, glowTop-math.Abs(float64(m)))
			d := int(clip(max(-room, min(room, s*32768))))
			l, r := stereo(b, i)
			if l+r != 2*int(m) {
				t.Fatal("the tones do not cancel out")
			}
			if e := (l - r) - 2*d; e < -2 || e > 2 {
				t.Fatalf("tone %d, want %d", (l-r)/2, d)
			} else if e != 0 {
				off++
			}
		}
		low, high = lo, hi
	}
	t.Logf("%d of %d samples differ by one step", off, 26000*512)
}
