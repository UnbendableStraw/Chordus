package main

import (
	"math"
	"time"
)

// The splitter hands over several seconds of stems at a time, and every speaker wants its
// part of them. Sent at once, that is a burst that fills the Wi-Fi, and clocks and answers
// have to queue behind it. So the speakers take turns: each one gets half a second of sound
// at a time, which still fills whole packets, and that twice as fast as it is played. What a
// speaker holds never falls by it, apart from the wait for its first turn.

const (
	evenBlocks = 22                                         // blocks of 1024 samples per turn, half a second
	evenEvery  = evenBlocks * 1024 * time.Second / rate / 2 // from one turn to the next
	evenFrom   = 4 * time.Second                            // with less than this in hand, a speaker does not wait
	evenOwed   = 16 * evenEvery                             // at most so much of what it missed is made up for
	evenAgain  = evenFrom + 2*evenEvery                     // until it has this much; a wait must not take it below evenFrom
)

// turns says when one speaker may be sent its next blocks.
type turns struct {
	seat time.Duration // where in the round this speaker comes
	last time.Time     // its latest turn
	left int           // blocks that still belong to it
	low  bool          // it is filling up, without waiting
}

// newTurns gives the nth speaker a place in the round. However many there are, the places
// are spread well: every new one falls into one of the widest gaps.
func newTurns(n int) *turns {
	_, f := math.Modf(float64(n) * 0.6180339887498949)
	return &turns{seat: time.Duration(f * float64(evenEvery))}
}

// next returns how long the next block has to wait. slack is the time left until it is
// heard. fresh says that its stems have only just come, and that the speaker had been sent
// everything before them.
func (t *turns) next(now time.Time, slack time.Duration, fresh bool) time.Duration {
	if t.low = slack < evenFrom || t.low && slack < evenAgain; t.low {
		t.left, t.last = 0, time.Time{}
		return 0
	}
	if t.left > 0 && !fresh {
		t.left--
		return 0
	}
	t.left = evenBlocks - 1
	if fresh || t.last.IsZero() { // the speaker's first turn from now on
		into := (time.Duration(now.UnixNano()) - t.seat) % evenEvery
		t.last = now.Add((evenEvery - into) % evenEvery)
	} else {
		// One turn follows the other. A slow connection, or one that stood still, can take
		// longer than that for its blocks. What it missed is owed to it, or it would never
		// fill up again.
		t.last = t.last.Add(evenEvery)
		if over := now.Sub(t.last) - evenOwed; over > 0 {
			t.last = t.last.Add((over + evenEvery - 1) / evenEvery * evenEvery)
		}
	}
	return max(0, t.last.Sub(now))
}

// pause waits, unless stop closes first.
func pause(d time.Duration, stop <-chan struct{}) {
	if d <= 0 {
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-stop:
	}
}
