package main

import (
	"math"
	"slices"
	"time"
)

// drift works out how far a speaker is behind from what the engine reports a few times a
// second. A single report is not to be trusted: it is read off clock packets that cross the
// same Wi-Fi as the sound, and one that had to wait makes the speaker look up to 30 ms later
// than it is. Waiting only ever errs that way, so the lower reports of the last minute are
// the true ones. The crystals themselves move by less than a millisecond in that time.
type drift struct {
	at   []time.Time
	late []float64 // microseconds
	low  float64   // the answer, worked out when a report comes in: it is asked for far more often
}

const (
	driftSpan  = time.Minute
	driftLeast = 8 // reports before it says anything
	driftShare = 0.35

	driftLately = 15 * time.Second
	latelyLeast = 5 // the engine reports every two seconds once everything is loaded
)

func (d *drift) add(t time.Time, us float64) {
	d.at, d.late = append(d.at, t), append(d.late, us)
	old := 0
	for old < len(d.at) && t.Sub(d.at[old]) > driftSpan {
		old++
	}
	d.at, d.late = d.at[old:], d.late[old:]
	v := slices.Clone(d.late)
	slices.Sort(v)
	d.low = v[int(driftShare*float64(len(v)))]
}

// now answers in microseconds, and whether that is worth acting on: the last report has to
// be recent, and there have to be enough of them.
func (d *drift) now(t time.Time) (float64, bool) {
	n := len(d.late)
	if n < driftLeast || t.Sub(d.at[n-1]) > 6*time.Second {
		return 0, false
	}
	return d.low, true
}

// lately is for a show, where nobody can wait a minute: what is loaded cannot be put right
// any more. It looks at the last seconds only, while the network calms down and the
// readings get better, and tells how far they still differ.
func (d *drift) lately(t time.Time) (us, spread float64, ok bool) {
	n := len(d.late)
	from := n
	for from > 0 && t.Sub(d.at[from-1]) <= driftLately {
		from--
	}
	if n-from < latelyLeast || t.Sub(d.at[n-1]) > 6*time.Second {
		return 0, 0, false
	}
	v := slices.Clone(d.late[from:])
	slices.Sort(v)
	low := v[len(v)/5]
	if v[len(v)/2]-low > followJump*1e6/rate {
		return 0, 0, false // they are of two minds, and a wrong jump would be heard
	}
	return low, v[len(v)*4/5] - low, true
}

// follow keeps one speaker in step with the wall clock: its own crystal runs a little fast
// or slow, and on bad Wi-Fi it can start some 30 ms off. late is how far it is behind, in
// samples; the answer is the shift to use now. It moves by one sample per block, which
// nobody hears. A speaker that is far off moves by three until it is back in step, about
// 3 ms per second. That is a twentieth of a semitone, less of a bother than the echo.
//
// After a drop-out a speaker can start 100 ms early, and that would take half a minute. So
// from followJump on it goes there in one block, fading from the old place to the new one.
// Not when it seems late: a few reports that were held up look just like that.
type follow struct {
	shift int64
	far   bool
}

const (
	followRest = 4                 // samples it may be off without being moved
	followFar  = 3.0 * rate / 1000 // from here on it hurries
	followFast = 3
	followJump = 40.0 * rate / 1000
)

func (f *follow) step(late float64, ok bool) (from, to int64) {
	from = f.shift
	if !ok {
		return from, from
	}
	d := late - float64(f.shift)
	if math.Abs(d) <= followRest {
		f.far = false
		return from, from
	}
	if d < -followJump {
		f.shift, f.far = int64(math.Round(late)), true
		return from, f.shift
	}
	f.far = f.far || math.Abs(d) > followFar
	by := 1.0
	if f.far {
		by = min(followFast, math.Floor(math.Abs(d)))
	}
	f.shift += int64(math.Copysign(by, d))
	return from, f.shift
}
