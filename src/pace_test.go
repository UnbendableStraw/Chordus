package main

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// syncClock is the engine's estimate of a speaker's clock (ap2_ptp_offset.c), in seconds:
// readings can only be too low, by as long as they were on their way.
type syncClock struct {
	valid                   bool
	at, peak                float64
	last, lowSince, highOne time.Time
	low, high               float64
	big, hold               float64
}

func (o *syncClock) fold(v float64, now time.Time) {
	gap := now.Sub(o.last).Seconds()
	if !o.valid || gap > o.hold || gap > 2 && o.at-v > o.big {
		*o = syncClock{valid: true, at: v, peak: v, last: now, big: o.big, hold: o.hold}
		return
	}
	o.last = now
	below := o.at - v
	if !o.highOne.IsZero() && now.Sub(o.highOne) >= 2*time.Second {
		o.highOne = time.Time{}
	}
	switch {
	case v-o.peak > 0.001:
		if o.highOne.IsZero() {
			o.highOne, o.high = now, v
		} else {
			o.at = min(v, o.high)
			o.peak, o.highOne = o.at, time.Time{}
		}
	case below <= 0:
		o.at, o.peak = v, max(o.peak, v)
	default:
		o.at -= min(below, gap*100e-6)
	}
	if below < 0.02 {
		o.lowSince = time.Time{}
	} else if o.lowSince.IsZero() {
		o.lowSince, o.low = now, v
	} else {
		o.low = max(o.low, v)
		need := o.hold
		if o.at-o.low > o.big {
			need = 2
		}
		if now.Sub(o.lowSince).Seconds() >= need {
			o.at, o.peak, o.lowSince = o.low, o.low, time.Time{}
		}
	}
}

// house is a Wi-Fi with many speakers on it. While it has more to carry than it can,
// answers and clock readings wait in the queue as they did in the two tests on real
// speakers: half a second for most of them, up to three for a few.
type house struct {
	mu     sync.Mutex
	r      *rand.Rand
	room   float64 // bytes per second for all of them
	pods   []*pod
	stalls []time.Duration // after the start; nothing gets through for three seconds
	misty  float64         // how late the best clock readings are at first, in seconds, and after a rush
	clears float64         // how many seconds it takes until that is mostly over
	start  time.Time
	ready  time.Duration // so long before Play the speakers were told to get ready
}

type pod struct {
	h      *house
	s      *session
	queue  float64 // bytes on the Mac that wait for the network
	frames int64   // taken from the app
	clock  syncClock
	worst  float64 // how long its packets wait when the network is full
	delay  float64
	haze   float64 // what stays of that for a while
	mist   float64
	deaf   bool // its clock is not heard until the song is being loaded
	kind   string

	held     bool
	starting int64
	wrong    float64 // how much too early it plays, by its misread clock
	anchored bool
	sounds   time.Time
	dry      int
	heard    []int64 // the piece of the song in every block, -1: silence
	said     time.Time
	saidMS   float64
}

const podRate = 32000 // bytes per second of sound

func (h *house) tick(dt float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	waiting := 0.0
	for _, p := range h.pods {
		waiting += p.queue
	}
	busy, room := waiting > 0.4*h.room, h.room*dt // four tenths of a second behind
	for _, at := range h.stalls {
		if d := now.Sub(h.start) - at; !h.start.IsZero() && d >= 0 && d < 3*time.Second {
			room, busy = 0, true
			for _, p := range h.pods {
				p.delay = max(p.delay, d.Seconds())
			}
		}
	}
	for left := h.pods; room > 1 && len(left) > 0; {
		each, more := room/float64(len(left)), left[:0:0]
		for _, p := range left {
			sent := min(each, p.queue)
			p.queue, room = p.queue-sent, room-sent
			if p.queue > 0 {
				more = append(more, p)
			}
		}
		left = more
	}
	for _, p := range h.pods {
		if busy {
			p.delay += (p.worst - p.delay) * dt
			p.haze += max(0, p.mist-p.haze) * dt / 2
		} else {
			p.delay -= p.delay * dt / 0.7
			p.haze -= p.haze * dt / h.clears
		}
		if p.deaf = p.deaf && p.frames == 0; !p.deaf && h.r.Float64() < 8*dt && !(busy && h.r.Float64() < 0.3) {
			p.clock.fold(-p.delay-p.haze-0.001-0.012*h.r.ExpFloat64(), now)
		}
		if p.anchored && now.After(p.sounds) {
			if got := float64(p.frames)/rate - p.queue/podRate; got < now.Sub(p.sounds).Seconds() {
				p.dry++
			}
		}
	}
}

func (p *pod) listen(r io.Reader, done chan struct{}) {
	var at int64
	hold := false
	for sc := bufio.NewScanner(r); sc.Scan(); {
		k, v, _ := strings.Cut(sc.Text(), "=")
		switch k {
		case "START_UNIX_MS":
			at, _ = strconv.ParseInt(v, 10, 64)
		case "HOLD":
			hold = true
		case "ACTION":
			if v != "START" && v != "RELEASE" {
				continue
			}
			p.h.mu.Lock()
			wait := time.Duration(p.delay * float64(time.Second))
			if hold {
				p.held = true
			} else {
				p.held, p.anchored, p.wrong, p.sounds = false, true, -p.clock.at, time.UnixMilli(at)
				if p.h.start.IsZero() {
					p.h.start = p.sounds
				}
			}
			hold = false
			p.h.mu.Unlock()
			time.Sleep(min(wait, 3*time.Second))
			p.s.line(fmt.Sprintf("[STATUS] started requested_unix_ms=%d at_unix_ms=%d", at, at))
		}
	}
}

func (p *pod) play(r io.Reader, unit float64) {
	b := make([]byte, 1024*frameBytes)
	for {
		p.h.mu.Lock()
		full := p.queue > 64000
		p.h.mu.Unlock()
		if full {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if _, err := io.ReadFull(r, b); err != nil {
			return
		}
		l, _ := stereo(b, 512)
		piece := int64(-1)
		if l != 0 {
			piece = int64(math.Round((float64(l)/unit+16384)*8)) - 512
		}
		p.h.mu.Lock()
		first := p.frames == 0
		p.frames += 1024
		p.queue += 1024 * podRate / rate
		p.heard = append(p.heard, piece)
		p.h.mu.Unlock()
		if first {
			p.s.line("[STATUS] audio buffered_ms=23")
		}
	}
}

func (p *pod) report() {
	p.h.mu.Lock()
	taken := float64(p.frames)/rate - p.queue/podRate
	ahead, extra := taken+30, ""
	if p.anchored {
		ahead = taken - time.Since(p.sounds).Seconds()
		if !p.held {
			extra = fmt.Sprintf(" late_us=%.0f", (-p.wrong-p.clock.at)*1e6)
		}
	}
	// The engine only speaks up when this has changed, or after two seconds.
	ms := math.Round(max(0, taken*1000))
	if ms == p.saidMS && time.Since(p.said) <= 2*time.Second {
		p.h.mu.Unlock()
		return
	}
	p.said, p.saidMS = time.Now(), ms
	l := fmt.Sprintf("[STATUS] loaded ms=%.0f ahead_ms=%.0f queued=%.0f held=%d answer_ms=%.0f%s", max(0, taken*1000), ahead*1000, p.queue,
		map[bool]int{true: 1}[p.held], 20+100*p.h.r.Float64()+1000*min(3, p.delay), extra)
	p.h.mu.Unlock()
	p.s.line(l)
}

// playHouse plays a show on n speakers in a simulated house. It returns the speakers, how
// long the start took, and for each speaker how many ms too early it was heard, block by
// block. The song is a slow ramp, so that every sample tells where in the song it is.
func playHouse(t *testing.T, seed int64, n int, seconds float64, h *house, big, hold float64) (pods []*pod, took time.Duration, off [][]float64) {
	synctest.Test(t, func(t *testing.T) {
		var said []float64
		h.r = rand.New(rand.NewSource(seed))
		sh := &Show{Cast: map[string]*Cast{}, frames: int64(seconds * rate)}
		p := &Player{prefs: map[string]*SpeakerPrefs{}, sessions: map[string]*session{}, failed: map[string]string{}, lastLog: map[string]string{},
			starting: map[string]bool{}, what: "show", show: sh, tmp: t.TempDir()}
		ramp := make([]int16, sh.frames)
		for i := range ramp {
			ramp[i] = int16(i>>3&32767 - 16384)
		}
		var ss []*session
		done := make(chan struct{})
		for i := range n {
			id := fmt.Sprint("pod", i)
			tr := &Track{ID: id, pcm: ramp}
			_, tr.peaks = levels(ramp)
			sh.Tracks = append(sh.Tracks, tr)
			sh.Cast[id] = &Cast{Tracks: []string{id}}
			in, sound := net.Pipe()
			ctl, orders := net.Pipe()
			s := &session{sp: Speaker{ID: id, Name: id}, mode: modeOwnLight, changed: make(chan struct{}), in: in, ctl: ctl}
			q := &pod{h: h, s: s, worst: 0.5 * math.Exp(0.9*h.r.NormFloat64()), mist: h.misty * (0.3 + 0.7*h.r.Float64()), deaf: i%7 == 3, clock: syncClock{big: big, hold: hold}}
			q.haze, q.worst = q.mist, min(3, q.worst)
			if i%5 == 0 {
				q.worst = 2 + h.r.Float64()
			}
			h.pods, ss = append(h.pods, q), append(ss, s)
			p.sessions[id] = s
			s.line("[STATUS] stream kind=buffered-aac")
			s.line("[STATUS] connected")
			go q.listen(orders, done)
			go q.play(sound, sh.headroom([]string{id}, nil, 0))
			go func() {
				for i := 0; ; i++ {
					select {
					case <-done:
						return
					case <-time.After(250 * time.Millisecond):
						q.report()
					}
				}
			}()
		}
		go func() {
			for {
				select {
				case <-done:
					return
				case <-time.After(20 * time.Millisecond):
					h.tick(0.02)
				}
			}
		}()
		time.Sleep(6 * time.Second)
		for _, s := range ss {
			s.line("[STATUS] clock_ready mode=ptp state=ready streak_ms=6000 exchanges=48 ready_in_ms=0 ready_at_unix_ms=1")
		}
		run := p.begin()
		if h.ready > 0 {
			p.preload(run, 0)
			time.Sleep(h.ready)
		}
		began := time.Now()
		at, err := p.launch(ss, false, run, p.showFeed(0))
		if err != nil {
			t.Fatal(err)
		}
		p.mu.Lock()
		p.startMS = at + preRoll*1000/rate
		p.mu.Unlock()
		took = time.UnixMilli(at).Sub(began)
		time.Sleep(time.Until(time.UnixMilli(at)) + 100*time.Second)
		for i, q := range h.pods { // what the diary says has to be true
			q.s.mu.Lock()
			ms, ok := q.s.astray(time.Now())
			q.s.mu.Unlock()
			h.mu.Lock()
			said = append(said, ms+q.clock.at*1000) // as far as its clock can be read
			h.mu.Unlock()
			if !ok {
				t.Errorf("speaker %d: nothing known", i)
			}
		}
		time.Sleep(time.Duration((seconds - 100) * float64(time.Second)))
		for _, s := range ss {
			s.stopFeed()
			s.in.Close()
			s.ctl.Close()
		}
		close(done)
		synctest.Wait()
		for i, q := range h.pods {
			var ms []float64
			for k, piece := range q.heard {
				want := int64(k)*1024 - preRoll
				if want < 0 || want > sh.frames-3*rate {
					continue
				}
				if edge := want & (1<<18 - 1); piece < 0 || edge < 4096 || edge > 1<<18-4096 { // the ramp starts anew
					ms = append(ms, math.NaN())
					continue
				}
				d := (piece - want) % (1 << 18)
				if d > 1<<17 {
					d -= 1 << 18
				} else if d < -1<<17 {
					d += 1 << 18
				}
				ms = append(ms, q.wrong*1000+float64(d)*1000/rate)
			}
			off = append(off, ms)
			if v := ms[100*rate/1024]; math.Abs(v+said[i]) > 4 { // off counts what is early
				t.Errorf("speaker %d is %.1f ms early, but the diary says %.1f behind", i, v, said[i])
			}
		}
		pods = h.pods
	})
	return
}

func TestShowKeepsInStep(t *testing.T) {
	seeds, look := 1, os.Getenv("LOOK") != ""
	if v, _ := strconv.Atoi(os.Getenv("SEEDS")); v > 0 {
		seeds = v
	}
	big := 5.0
	if v, err := strconv.ParseFloat(os.Getenv("BIG"), 64); err == nil {
		big = v
	}
	often := []time.Duration{3 * time.Second, 40 * time.Second, 90 * time.Second}
	for i, h := range []*house{
		{room: 1.2e6, misty: 0.03, clears: 8, stalls: often}, // as fast as the two shows on real speakers loaded
		{room: 2.2e6, misty: 0.06, clears: 8, stalls: often},
		{room: 1.2e6, misty: 0.06, clears: 20, stalls: often},
		{room: 1.2e6, misty: 0.06, clears: 20, stalls: []time.Duration{-3500 * time.Millisecond, 15 * time.Second, 18 * time.Second}},
		{room: 1.2e6, misty: 0.06, clears: 8, stalls: often, ready: 20 * time.Second},
		{room: 1.2e6, misty: 0.06, clears: 8, stalls: often, ready: 3 * time.Minute},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			for seed := range int64(seeds) {
				h := &house{room: h.room, misty: h.misty, clears: h.clears, stalls: h.stalls, ready: h.ready}
				pods, took, off := playHouse(t, seed, 20, 159, h, big, 60)
				apart := func(from, to float64) (most float64) { // the two speakers furthest apart at any time
					for k := int(from * rate / 1024); k < int(to*rate/1024); k++ {
						lo, hi := math.Inf(1), math.Inf(-1)
						for _, v := range off {
							if k < len(v) && !math.IsNaN(v[k]) {
								lo, hi = min(lo, v[k]), max(hi, v[k])
							}
						}
						most = max(most, hi-lo)
					}
					return
				}
				dry := 0
				for _, p := range pods {
					dry += p.dry
				}
				a, b, c := apart(0, 20), apart(20, 60), apart(60, 155)
				t.Logf("%.1f MB/s, mist %.0f ms for %.0f s, ready %v before: first sound after %.0f s; furthest apart %.0f ms, after 20 s %.0f ms, after 60 s %.0f ms; ran dry %d times",
					h.room/1e6, h.misty*1000, h.clears, h.ready, took.Seconds(), a, b, c, dry)
				if !look && (a > 60 || c > 25 || dry > 0) {
					t.Error("out of step")
				}
			}
		})
	}
}
