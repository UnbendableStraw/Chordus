package main

import (
	"log"
	"maps"
	"math"
	"slices"
	"sync"
	"time"
)

// A show is loaded far ahead, so that Wi-Fi trouble does not reach the ears. But twenty
// speakers loading as fast as they can fill the network for a minute, and the clock packets
// wait in the same queue: up to seconds. A start named then is off by as much, differently
// for every speaker, and what is loaded already can no longer be put right. So a start waits
// until the network is quiet, each speaker is sent only a few seconds before it, and the
// rest follows in small turns once the speaker is known to be in step.

const (
	headStart  = 12 * time.Second                       // what a speaker holds at the start, and until it is in step
	paceFloor  = 6 * time.Second                        // with less than this in hand, a speaker does not wait
	paceSettle = 20 * time.Second                       // so long after the start its clock readings are trusted
	paceGiveUp = time.Minute                            // after this it is loaded even if they never are
	paceTurn   = evenBlocks * 1024 * time.Second / rate // sound per turn
	calmAnswer = 250                                    // ms; a speaker that answers this fast has a quiet connection
	busyAnswer = 500                                    // ms; from here on a speaker is sent no more than it plays
	crowdedAt  = 12 << 10                               // bytes for one speaker that wait on this Mac
	rushEvery  = 500 * time.Millisecond
	calmFor    = 4 * time.Second  // how long the network has to be quiet before a start
	calmLimit  = 15 * time.Second // a network that never gets quiet does not hold up the show for longer
)

// pace says when a speaker may be sent more of a show.
type pace struct {
	next   time.Time // its next turn
	left   int       // blocks that still belong to this one
	seat   time.Duration
	seated bool
}

func newPace(n int) *pace {
	_, f := math.Modf(float64(n) * 0.6180339887498949)
	return &pace{seat: time.Duration(f * float64(paceTurn))}
}

// rush is how fast the speakers are loaded while a show plays, as a multiple of how fast
// they play. It is the same for all of them, because they share the Wi-Fi: it goes up
// slowly while there is room, and down at once when they begin to queue.
type rush struct {
	mu     sync.Mutex
	at     time.Time
	times  float64
	resume time.Time
}

func (r *rush) now(t time.Time, crowded func() bool) float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if gap := t.Sub(r.at); gap > 10*time.Second {
		r.times = 1 // another show, or the first turn of this one
	} else if gap < rushEvery {
		return r.times
	}
	r.at = t
	if crowded() {
		r.times, r.resume = max(1, r.times-0.25), t.Add(5*time.Second)
	} else if t.After(r.resume) {
		r.times = min(2, r.times+0.05)
	}
	return r.times
}

// crowded tells whether the speakers that play answer slowly, or whether what they were
// sent last still waits on this Mac.
func (p *Player) crowded() bool {
	p.mu.Lock()
	ss := slices.Collect(maps.Values(p.sessions))
	p.mu.Unlock()
	n, slow, full := 0, 0, 0
	for _, s := range ss {
		s.mu.Lock()
		if s.isDeep() && !s.gone && s.sounds != 0 {
			n++
			if s.answerMS > calmAnswer {
				slow++
			}
			if s.queued > crowdedAt {
				full++
			}
		}
		s.mu.Unlock()
	}
	return slow*2 > n || full*4 > n
}

// speed is how fast one speaker is loaded: running is how long it has been playing, off
// how far it is out of step, or may be, in samples, times what the network allows.
func speed(running time.Duration, off float64, known bool, answerMS int64, times float64) float64 {
	switch {
	case running < paceSettle, running < paceGiveUp && (!known || off > followFar):
		return 0 // no more than headStart in hand
	case known && off > followFar, answerMS > busyAnswer:
		return 1
	}
	return times
}

// wait returns how long the next block has to wait. slack is the time left until it is
// heard, times is the answer of speed.
func (p *pace) wait(now time.Time, slack time.Duration, times float64) time.Duration {
	if slack < paceFloor {
		p.left, p.next, p.seated = 0, time.Time{}, false
		return 0
	}
	if p.left > 0 {
		p.left--
		return 0
	}
	if !p.seated { // the speakers do not all take their turns at once
		p.seated, p.next = true, now.Add(p.seat)
	}
	hold := p.next.Sub(now)
	if times == 0 {
		hold = max(hold, slack+paceTurn-headStart-p.seat)
	}
	if hold > 0 {
		return hold
	}
	if times == 0 {
		p.next, times = now, 2
	}
	p.left = evenBlocks - 1
	// Turns that a slow connection missed are not made up for all at once.
	if p.next = p.next.Add(time.Duration(float64(paceTurn) / times)); p.next.Before(now.Add(-2 * paceTurn)) {
		p.next = now.Add(-2 * paceTurn)
	}
	return 0
}

// pacing holds back block n of a show until the speaker may have it, and tells the shift
// that keeps it in step. It answers false when the feed has to end.
func (p *Player) pacing(s *session, n int64, pc *pace, f *follow, stop <-chan struct{}) (a, z int64, ok bool) {
	for {
		select {
		case <-stop:
			return f.shift, f.shift, false
		default:
		}
		s.mu.Lock()
		deep, sounds, starting, answer := s.isDeep(), s.sounds, s.starting, s.answerMS
		late, spread, known := s.late.lately(time.Now())
		s.mu.Unlock()
		if !deep {
			return f.shift, f.shift, true // the engine sends it as it is played
		}
		late, spread = late*rate/1e6, spread*rate/1e6
		if sounds == 0 {
			if !starting || time.Duration(n)*time.Second/rate < headStart {
				return f.shift, f.shift, true
			}
			pause(50*time.Millisecond, stop)
			continue
		}
		now := time.Now()
		begun := time.UnixMilli(sounds)
		slack := begun.Add(time.Duration(n) * time.Second / rate).Sub(now)
		if d := pc.wait(now, slack, speed(now.Sub(begun), max(math.Abs(late-float64(f.shift)), spread), known, answer, p.rush.now(now, p.crowded))); d > 0 {
			pause(min(d, 100*time.Millisecond), stop)
			continue
		}
		hurried := f.far
		a, z = f.step(late, known)
		if f.far && !hurried {
			how := "easing"
			if a-z > followFast {
				how = "putting"
			}
			log.Printf("%s is %.0f ms off; %s it back into step", s.sp.Name, math.Abs(late-float64(a))*1000/rate, how)
		}
		if a != z {
			s.mu.Lock()
			s.steps = append(s.steps, step{n, z})
			s.mu.Unlock()
		}
		return a, z, true
	}
}

// step is a change of a speaker's shift, from one block of its feed on.
type step struct{ from, shift int64 }

// astray is how many ms the speaker is out of step in what is heard right now, behind if
// above zero. Call with the lock held.
func (s *session) astray(now time.Time) (float64, bool) {
	late, _, ok := s.late.lately(now)
	if !ok || s.sounds == 0 {
		return 0, false
	}
	at, shift := now.Sub(time.UnixMilli(s.sounds)).Milliseconds()*rate/1000, int64(0)
	for _, c := range s.steps {
		if c.from > at {
			break
		}
		shift = c.shift
	}
	return late/1000 - float64(shift)*1000/rate, true
}

// slide reads a block from sample c on while its shift goes from a to z. read fills dst
// from the given sample on.
func slide(out []float64, c, a, z int64, tmp *[]float64, read func(dst []float64, at int64)) {
	if a == z {
		read(out, c+a)
		return
	}
	first, more := min(a, z), max(a-z, z-a)
	n := len(out) + int(more) + 1
	if len(*tmp) < n {
		*tmp = make([]float64, n)
	}
	v := (*tmp)[:n]
	read(v, c+first)
	for k := range out {
		x := float64(k) / float64(len(out))
		if more > followFast { // a jump: from one place to the other
			out[k] = v[k+int(a-first)]*(1-x) + v[k+int(z-first)]*x
			continue
		}
		at := float64(k) + float64(a-first) + float64(z-a)*x // a little faster or slower
		i := int(at)
		out[k] = v[i]*(1-at+float64(i)) + v[i+1]*(at-float64(i))
	}
}

// quiet tells whether the speaker has had nothing to load for a while and answers quickly.
// Call with the lock held.
func (s *session) quiet(now time.Time) bool {
	return now.Sub(s.grewAt) >= calmFor && s.loadedAt.Sub(s.grewAt) >= calmFor/2 && s.answerMS <= calmAnswer
}

// calm waits until the network is quiet, so that the speakers' clocks can be read well
// enough to name a start. One speaker in ten may stay slow.
func (p *Player) calm(run int, live []*session) {
	for began := time.Now(); time.Since(began) < calmLimit && !p.stale(run); time.Sleep(100 * time.Millisecond) {
		deep, busy := 0, 0
		for _, s := range live {
			s.mu.Lock()
			if s.isDeep() && !s.gone {
				deep++
				if !s.quiet(time.Now()) {
					busy++
				}
			}
			s.mu.Unlock()
		}
		if busy*10 <= deep {
			return
		}
		p.setPhase("starting", "Lining up the speakers…")
	}
}
