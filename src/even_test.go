package main

import (
	"math"
	"testing"
	"time"
)

// A full house over five minutes, on a clock of its own: stems come every few seconds, and
// each speaker is sent its blocks as soon as it may.
func TestTurns(t *testing.T) {
	const speakers, minutes = 22, 5
	block := 1024 * time.Second / rate
	for _, k := range []struct{ delay, hop, back float64 }{{15, 4.4, 5.2}, {20, 5.3, 5.2}, {12, 4.0, 5.2}, {15, 0.65, 0.7}} {
		began := time.Unix(1798355426, 123456789)
		sec := func(s float64) time.Time { return began.Add(time.Duration(s * float64(time.Second))) }
		bins := make([]int, minutes*60*4)
		low, plain := math.Inf(1), math.Inf(1)
		for i := range speakers {
			q := newTurns(i + 1)
			now := began
			for n := 0; ; n++ {
				at := time.Duration(n) * block
				step := math.Floor(at.Seconds()/k.hop) + 1 // the step that brings this block
				ready := sec(step*k.hop + k.back)
				heard := began.Add(at + time.Duration(k.delay*float64(time.Second)))
				if ready.After(sec(minutes * 60)) {
					break
				}
				fresh := now.Before(ready)
				if fresh {
					now = ready
				}
				now = now.Add(q.next(now, heard.Sub(now), fresh))
				if b := int(now.Sub(began).Seconds() * 4); b < len(bins) {
					bins[b]++
				}
				low, plain = min(low, heard.Sub(now).Seconds()), min(plain, heard.Sub(ready).Seconds())
			}
		}
		top, sum := 0, 0
		for _, v := range bins[80 : len(bins)-40] {
			top, sum = max(top, v), sum+v
		}
		mean := float64(sum) / float64(len(bins)-120)
		t.Logf("delay %g s, a step every %g s: busiest quarter second %.1f times the mean, one burst would be %.1f; least in hand %.2f s, was %.2f s",
			k.delay, k.hop, float64(top)/mean, 4*k.hop, low, plain)
		if low < plain-evenEvery.Seconds()-0.01 {
			t.Errorf("delay %g s: only %.2f s in hand, %.2f s without turns", k.delay, low, plain)
		}
		if plain > evenFrom.Seconds() && float64(top) > 2.7*mean {
			t.Errorf("delay %g s: %.1f times the mean in a quarter second", k.delay, float64(top)/mean)
		}
	}
}

// A real feed keeps the pace, does not wait when time is short, and ends at once.
func TestLiveTurns(t *testing.T) {
	feed := func(early time.Duration, blocks int) time.Duration {
		p := liveRig(t)
		p.newScore()
		p.startMS = time.Now().Add(early).UnixMilli()
		began := time.Now()
		hear(t, p.liveSource(0)("0", make(chan struct{})), blocks, nil)
		if p.live.missed != 0 {
			t.Error("blocks left out")
		}
		return time.Since(began)
	}
	want := 4 * evenEvery // five turns, and up to one more for the first
	if d := feed(8*time.Second, 5*evenBlocks); d < want-50*time.Millisecond || d > want+evenEvery+300*time.Millisecond {
		t.Errorf("five turns took %v", d)
	}
	if d := feed(500*time.Millisecond, 3*evenBlocks); d > 300*time.Millisecond {
		t.Errorf("late blocks took %v", d)
	}
	p := liveRig(t)
	p.newScore()
	p.startMS = time.Now().Add(9 * time.Second).UnixMilli()
	stop, done := make(chan struct{}), make(chan struct{})
	fill, b := p.liveSource(0)("0", stop), make([]byte, 1024*frameBytes)
	go func() {
		defer close(done)
		for n := int64(0); fill(n*1024, b); n++ {
		}
	}()
	time.Sleep(400 * time.Millisecond)
	close(stop)
	select {
	case <-done:
	case <-time.After(100 * time.Millisecond):
		t.Error("the feed did not end at once")
	}
}

// A speaker that has run low has to fill up again. It once stayed at evenFrom for good: the
// wait for its turn took it below that, and there it lost the rest of the turn.
func TestTurnsFillUp(t *testing.T) {
	block := 1024 * time.Second / rate
	for seat := range 22 {
		for _, start := range []time.Duration{time.Second, 3900 * time.Millisecond, evenFrom, 4300 * time.Millisecond} {
			q, began := newTurns(seat+1), time.Unix(1798355426, 123456789)
			now, heard := began, began.Add(start)
			for now.Sub(began) < 15*time.Second { // all stems are there already
				now = now.Add(q.next(now, heard.Sub(now), false) + time.Millisecond) // a block takes a moment to make
				heard = heard.Add(block)
			}
			if has := heard.Sub(now); has < 12*time.Second {
				t.Errorf("seat %d, from %v: only %v in hand after 15 s", seat+1, start, has)
			}
		}
	}
}

// A speaker on a slow connection, or on one that stands still now and then, keeps what the
// connection gives it, up to twice playing speed. It once lost every other turn.
func TestTurnsSlowSpeaker(t *testing.T) {
	block := 1024 * time.Second / rate
	for _, k := range []struct{ takes, still float64 }{{1.1, 0}, {1.3, 0}, {1.5, 0}, {1.8, 0}, {1.98, 0}, {2.5, 0}, {20, 0}, {4, 0.5}, {4, 1}, {1.8, 0.5}} {
		// Every two seconds the connection stands still for so many of them.
		could, worst := min(2, k.takes*(1-k.still/2)), time.Hour
		for seat := range 22 {
			q, began := newTurns(seat+1), time.Unix(1798355426, 123456789)
			now, heard := began, began.Add(5*time.Second)
			for now.Sub(began) < 20*time.Second {
				now = now.Add(q.next(now, heard.Sub(now), false))
				if in := math.Mod(now.Sub(began).Seconds(), 2); in < k.still {
					now = now.Add(time.Duration((k.still - in) * float64(time.Second)))
				}
				now, heard = now.Add(time.Duration(float64(block)/k.takes)), heard.Add(block)
			}
			worst = min(worst, heard.Sub(now))
		}
		has, want := worst.Seconds(), 5+20*(could-1)
		t.Logf("takes %.2fx, still %g of 2 s: %.1f s in hand after 20 s, %.1f possible", k.takes, k.still, has, want)
		if has < want-1.5 {
			t.Errorf("takes %.2fx, still %g of 2 s: only %.1f s in hand", k.takes, k.still, has)
		}
	}
}
