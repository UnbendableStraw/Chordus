package main

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

// What the Wi-Fi did to the clock reports on the evening of 26 December 2026: most are
// right within a millisecond or two, one in four is late by up to 25 ms, in clusters.
func badWiFi(r *rand.Rand, slow *bool) float64 {
	if r.Float64() < 0.1 {
		*slow = r.Float64() < 0.25
	}
	if *slow {
		return 3000 + r.Float64()*22000
	}
	return r.NormFloat64() * 1000
}

// A speaker that starts 30 ms off is back in step soon, and stays there although a quarter
// of the reports are wrong. Audio is mixed in bursts of 4.3 s, as the splitter delivers it.
func TestDriftOnBadWiFi(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	var f follow
	var d drift
	slow := false
	t0 := time.Now()
	in := -1.0
	for burst := range 200 {
		for i := range 185 {
			sec := float64(burst)*4.3 + float64(i)/185
			now := t0.Add(time.Duration(sec * float64(time.Second)))
			true_ := 30000 + sec*15 // 15 ppm
			if i%46 == 0 {
				d.add(now, true_+badWiFi(r, &slow))
			}
			late, ok := d.now(now)
			from, to := f.step(late*rate/1e6, ok)
			if math.Abs(float64(to-from)) > followFast {
				t.Fatal("jumped")
			}
			off := math.Abs(float64(to)*1e6/rate - true_)
			if in < 0 && off < 3000 {
				in = sec
			}
			if sec > 90 && off > 3000 {
				t.Fatalf("%.1f ms off after %.0f s", off/1000, sec)
			}
		}
	}
	if in < 0 || in > 30 {
		t.Errorf("in step after %.0f s", in)
	}
}

func TestDriftKeepsStill(t *testing.T) {
	var d drift
	now := time.Now()
	for i := range driftLeast {
		if _, ok := d.now(now); ok {
			t.Fatalf("sure of itself after %d reports", i)
		}
		d.add(now, 100)
	}
	if v, ok := d.now(now); !ok || v != 100 {
		t.Error(v, ok)
	}
	if _, ok := d.now(now.Add(10 * time.Second)); ok {
		t.Error("goes by an old report")
	}
}

// Moving by several samples in a block reads the music faster or slower, without a step.
func TestBlendGlides(t *testing.T) {
	l := newLive(nil)
	row := make([]float32, liveRing)
	const w = 2 * math.Pi * 1000 / rate
	for i := range row {
		row[i] = float32(math.Sin(w * float64(i)))
	}
	l.index, l.ring, l.end = map[string]int{"x": 0}, [][]float32{row}, 100000
	one := map[string]float64{"x": 1}
	var out []float64
	at := int64(0)
	for k, by := range []int64{0, 3, 3, -3, -1, 1, 0} {
		b := make([]float64, 1024)
		l.blend(b, 50000+int64(k)*1024, at, at+by, one, one)
		at += by
		out = append(out, b...)
	}
	for i := 1; i+1 < len(out); i++ { // a sine bends by w*w of itself, a click by far more
		if bend := math.Abs(out[i-1] - 2*out[i] + out[i+1]); bend > 0.03 {
			t.Fatalf("a click of %.3f at %d", bend, i)
		}
	}
}

// After a drop-out a speaker may start 100 ms early. That is put right at once, but reports
// that were held up for as long must not throw one off that is in step.
func TestDriftJump(t *testing.T) {
	var f follow
	if _, to := f.step(-0.1*rate, true); to != -rate/10 {
		t.Errorf("moved to %d", to)
	}
	f = follow{}
	if from, to := f.step(0.3*rate, true); to-from != followFast {
		t.Errorf("moved by %d", to-from)
	}
}

// A jump fades over: no click, and afterwards the sound comes from the new place.
func TestBlendJumps(t *testing.T) {
	l := newLive(nil)
	row := make([]float32, liveRing)
	const w = 2 * math.Pi * 300 / rate
	for i := range row {
		row[i] = float32(math.Sin(w * float64(i)))
	}
	l.index, l.ring, l.end = map[string]int{"x": 0}, [][]float32{row}, 100000
	one := map[string]float64{"x": 1}
	for _, by := range []int64{-4400, 4400} {
		var out []float64
		for k, m := range [][2]int64{{0, 0}, {0, by}, {by, by}} {
			b := make([]float64, 1024)
			l.blend(b, 50000+int64(k)*1024, m[0], m[1], one, one)
			out = append(out, b...)
		}
		for i := 1; i+1 < len(out); i++ {
			if bend := math.Abs(out[i-1] - 2*out[i] + out[i+1]); bend > 0.01 {
				t.Fatalf("a click of %.3f at %d", bend, i)
			}
		}
		if d := math.Abs(out[2500] - float64(row[52500+by])); d > 1e-6 {
			t.Errorf("not at the new place: %g", d)
		}
	}
}

// In a show a few odd readings must not move a speaker, even right after the start. When
// it really is far off, that shows within some seconds.
func TestLatelyOdd(t *testing.T) {
	t0 := time.Unix(1000, 0)
	var d drift
	i := 0
	add := func(n int, ms float64) {
		for range n {
			i++
			d.add(t0.Add(time.Duration(i)*time.Second/2), ms*1000)
		}
	}
	look := func() (float64, bool) {
		us, _, ok := d.lately(t0.Add(time.Duration(i) * time.Second / 2))
		return us / 1000, ok
	}
	add(latelyLeast-1, -20)
	if _, ok := look(); ok {
		t.Error("too few readings to go by")
	}
	add(1, 300)
	if ms, ok := look(); !ok || ms != -20 {
		t.Error("one late reading of five:", ms, ok)
	}
	d, i = drift{}, 0
	add(3, -20)
	add(2, -400)
	if ms, ok := look(); ok {
		t.Error("two early readings of five were believed:", ms)
	}
	d, i = drift{}, 0
	add(30, 0)
	add(17, -110)
	if ms, ok := look(); !ok || ms != -110 {
		t.Error("a speaker that is really off:", ms, ok)
	}
}
