package main

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
)

// Casting by ear. While Live plays, the stems are split some seconds before the speakers
// play them. So Chordus knows which stem is about to come in and which one has gone quiet,
// and moves the minis along: a stem that comes in has its minis from the first note on, and
// minis whose stem pauses for a while join one that plays.
//
// Big speakers stay where they are. The full-size ones play full range: whatever needs real
// bass, the voices and Everything else, or the loudest stem while no voice is there. One
// with the LFE filter keeps the low end of the whole song.

// part is what a mini plays at a time: a stem, with what is left of its group beside it.
type part struct {
	id     string
	tracks []string
	low    bool // too deep for a mini
	hits   bool // short sounds: there is less of them than an ear makes of it
}

var castParts = []part{
	{id: "lead-vocal", tracks: []string{"lead-vocal", "vocal"}},
	{id: "back-vocal", tracks: []string{"back-vocal"}},
	{id: "electric-guitar", tracks: []string{"electric-guitar"}},
	{id: "acoustic-guitar", tracks: []string{"acoustic-guitar", "guitar"}},
	{id: "piano", tracks: []string{"piano", "keys"}},
	{id: "synth", tracks: []string{"synth"}},
	{id: "snare", tracks: []string{"snare"}, hits: true},
	{id: "hh", tracks: []string{"hh", "drums"}, hits: true},
	{id: "percussion", tracks: []string{"percussion"}, hits: true},
	{id: "bowed_strings", tracks: []string{"bowed_strings"}},
	{id: "brass", tracks: []string{"brass"}},
	{id: "saxophone", tracks: []string{"saxophone"}},
	{id: "woodwind", tracks: []string{"woodwind"}},
	{id: "organ", tracks: []string{"organ"}},
	{id: restID, tracks: []string{restID}},
	{id: "bass", tracks: []string{"bass"}, low: true},
	{id: "kick", tracks: []string{"kick"}, low: true, hits: true},
	{id: "toms", tracks: []string{"toms"}, low: true, hits: true},
}

var (
	lowTracks   = []string{"bass", "kick", "toms"}
	voiceTracks = []string{"vocal", "lead-vocal", "back-vocal"}
	lfeTracks   = []string{"bass", "kick", restID} // with the filter: the low end of all there is
)

const lfeUsual = 120 // Hz, for a Phantom that has no filter set yet

// partOf finds the part a track belongs to.
func partOf(track string) int {
	return slices.IndexFunc(castParts, func(p part) bool { return slices.Contains(p.tracks, track) })
}

const (
	castPause = 50   // tenths of a second a stem may be silent before its minis go elsewhere
	castTurn  = 20   // tenths that are enough when half of the minis are silent
	castGap   = 4    // tenths of silence that separate two pieces of music
	castSpan  = 200  // tenths that count for how loud the music is
	castWin   = 40   // tenths that decide whether a stem is there
	castFaint = 1e-3 // a tenth this far below the music is silence for a stem (-30 dB)
	castClear = 1e-2 // a stem gets minis from this share of the music on (-20 dB)
	castWeak  = 4e-3 // and loses them below this one (-24 dB)
	castHits  = 0.2  // of both, for short sounds
	castEven  = 30   // tenths between two minis that move only to even things out
	castSure  = 15   // tenths a stem counts as new
	castThin  = 0.1  // of the music: less than this is not enough to fill a room (-10 dB)
)

// ear is what a director knows about one part.
type ear struct {
	on    bool
	start int64   // the tenth it came in
	last  int64   // the last tenth it sounded
	heard int     // tenths it has sounded since it came in
	loud  float64 // its share of the music lately
}

// director decides which part every mini plays. It is told the loudness of every part,
// tenth by tenth, and keeps moves few: a mini only leaves a part that plays when another
// one needs it, and it goes back to where it played before when it can.
type director struct {
	ears  []ear
	has   map[string][]int         // what every mini plays now
	when  map[string]map[int]int64 // the tenth it last played a part
	home  map[string][]int         // its parts in the cast made by hand
	cut   int64                    // the tenth the present piece of music began
	still int64                    // tenths of silence up to now
	ref   float64                  // how loud the music is
	even  int64                    // up to this tenth, minis were evened out
	help  int                      // the part the full-size speakers join in, or -1
}

func newDirector(home map[string][]int) *director {
	return &director{ears: make([]ear, len(castParts)), has: map[string][]int{}, when: map[string]map[int]int64{}, home: home, help: -1}
}

// restart begins a new timeline. Who played what stays known.
func (d *director) restart() {
	d.ears = make([]ear, len(castParts))
	d.cut, d.still, d.ref, d.even = 0, 0, 0, 0
	for _, w := range d.when {
		for p := range w {
			w[p] = 0
		}
	}
}

// listen takes in the tenths from up to to. energy is how loud a part is in one of them.
// Tenths before from may be asked for again.
func (d *director) listen(from, to int64, energy func(part int, t int64) float64) {
	all := func(t int64) (e float64) {
		for p := range castParts {
			e += energy(p, t)
		}
		return
	}
	silent := func(e float64) bool { return e < max(1e-6, d.ref*3e-5) }
	for t := from; t < to; t++ {
		if silent(all(t)) {
			d.still++
			continue
		}
		if d.still >= castGap || t == 0 {
			d.cut, d.ref = t, 0
		}
		d.still = 0
	}
	sum, n := 0.0, 0
	for t := max(d.cut, to-castSpan, 0); t < to; t++ {
		if e := all(t); !silent(e) {
			sum += e
			n++
		}
	}
	if n == 0 {
		return // silence: everybody stays where they are
	}
	d.ref = sum / float64(n)
	for p := range d.ears {
		k := &d.ears[p]
		win, long := max(d.cut, to-castWin, 0), max(d.cut, to-2*castWin, 0)
		wait := max(d.cut, to-castPause, 0)
		sounds, peak := 0, 0.0
		near, mid, far := 0.0, 0.0, 0.0
		for t := long; t < to; t++ {
			e := energy(p, t)
			far += e
			if t >= wait {
				mid += e
			}
			if t >= win {
				near += e
			}
			if e < d.ref*castFaint {
				continue
			}
			if t >= win {
				sounds++
			}
			if t >= from {
				k.last, peak = t, max(peak, e)
				if k.on {
					k.heard++
				}
			}
		}
		k.loud = far / float64(to-long) / d.ref
		least := d.ref
		if castParts[p].hits {
			least *= castHits
		}
		switch {
		case !k.on && peak > 0 && sounds >= 3 && near/float64(to-win) >= least*castClear:
			// It comes in where it is more than a trace of itself, or a good part of the music.
			k.on, k.start, k.heard = true, -1, 0
			for t := max(from, d.cut); t < to; t++ {
				if e := energy(p, t); e < d.ref*castFaint || e < peak*0.02 && e < all(t)*0.1 {
					continue
				}
				if k.start < 0 {
					k.start = t
				}
				k.heard++
			}
		case k.on && (k.last < d.cut || to-k.last >= castPause || to-wait >= castPause && mid/castPause < least*castWeak):
			k.on = false
		}
	}
}

// move is a mini that changes over. at is the tenth it has to be ready by, because its new
// part comes in or its old one ends, or -1 if it can go at once.
type move struct {
	id string
	at int64
}

// playing lists the parts the minis share, the loudest first. What is too deep for them
// only counts while nothing else plays, or when there is nobody else to play it.
func (d *director) playing(deep bool) []int {
	var out, low []int
	for p, k := range d.ears {
		if k.on && (deep || !castParts[p].low) {
			out = append(out, p)
		} else if k.on {
			low = append(low, p)
		}
	}
	if len(out) == 0 {
		out = low
	}
	sort.SliceStable(out, func(i, j int) bool { return d.ears[out[i]].loud > d.ears[out[j]].loud })
	return out
}

// shares says how many of n speakers every part should have: one each, and the rest by how
// loud they sound to an ear.
func (d *director) shares(on []int, n int) map[int]int {
	out, frac := map[int]int{}, map[int]float64{}
	sum := 0.0
	for _, p := range on {
		sum += math.Pow(d.ears[p].loud+1e-6, 0.3)
	}
	left := n
	for _, p := range on {
		x := 1 + float64(max(0, n-len(on)))*math.Pow(d.ears[p].loud+1e-6, 0.3)/sum
		out[p] = int(x)
		frac[p] = x - math.Floor(x)
		left -= out[p]
	}
	order := slices.Clone(on)
	sort.SliceStable(order, func(i, j int) bool { return frac[order[i]] > frac[order[j]] })
	for _, p := range order[:max(0, min(left, len(order)))] {
		out[p]++
	}
	return out
}

// join names the stem that the full-size speakers play beside their own, or -1. They have
// the bass, the voices and Everything else. While there is little of the last two, they take
// the loudest stem as well, so that they never play the low end alone.
func (d *director) join() int {
	mids, top := 0.0, -1
	for _, p := range d.playing(false) { // the loudest first
		if k := castParts[p]; k.id == restID || slices.Contains(voiceTracks, k.id) {
			mids += d.ears[p].loud
		} else if top < 0 && !k.low {
			top = p
		}
	}
	switch {
	case top < 0 || mids > 2*castThin || mids > castThin && d.help < 0:
		d.help = -1
	case d.help < 0 || !d.ears[d.help].on || d.ears[top].loud > 4*d.ears[d.help].loud:
		d.help = top
	}
	return d.help
}

// others are the speakers that keep their parts while the minis move.
type others struct {
	held   map[int]int  // how many of them play a part
	enough map[int]bool // parts that need no mini then
}

// assign hands the minis out for the tenths from up to to, which listen has heard. It
// returns who changes over.
func (d *director) assign(from, to int64, minis []string, rest others, deep bool) []move {
	// When half of the minis fall silent together, the music has turned: a break, or a new
	// song without a gap. Then nobody waits.
	quiet := func(p int) bool { return !d.ears[p].on || to-d.ears[p].last >= castTurn }
	n := 0
	for _, id := range minis {
		if len(d.has[id]) > 0 && !slices.ContainsFunc(d.has[id], func(p int) bool { return !quiet(p) }) {
			n++
		}
	}
	if n*2 >= len(minis) {
		for p := range d.ears {
			if quiet(p) {
				d.ears[p].on = false
			}
		}
	}
	on := d.playing(deep)
	if len(on) == 0 || len(minis) == 0 {
		return nil
	}
	is := map[int]bool{}
	for _, p := range on {
		is[p] = true
	}
	n = len(minis)
	for _, p := range on {
		n += rest.held[p]
	}
	least := func(p int) int {
		if rest.enough[p] {
			return 0
		}
		return 1
	}
	share := d.shares(on, n) // how many minis every part should have
	for _, p := range on {
		share[p] = max(share[p]-rest.held[p], least(p))
		if castParts[p].id == restID && rest.enough[p] && d.ears[p].loud < castThin {
			share[p] = 0 // a big speaker has it, and it is nothing much
		}
	}
	count := map[int]int{}
	was := map[string][]int{}
	for _, id := range minis {
		was[id] = d.has[id]
		var keep []int
		for _, p := range d.has[id] {
			if is[p] {
				keep = append(keep, p)
				count[p]++
			}
		}
		d.has[id] = keep
	}
	at := map[string]int64{}
	// Whoever plays two parts lets go of one that has somebody else now.
	for _, id := range minis {
		for i := len(d.has[id]) - 1; i >= 0 && len(d.has[id]) > 1; i-- {
			if q := d.has[id][i]; count[q] > least(q) {
				d.has[id] = slices.Delete(slices.Clone(d.has[id]), i, i+1)
				count[q]--
				at[id] = -1
			}
		}
	}
	came := map[int]int{}
	give := func(id string, p int) {
		for _, q := range d.has[id] {
			count[q]--
		}
		d.has[id] = []int{p}
		count[p]++
		came[p]++
		// The first two are there when the new stem comes in. The others may play what they
		// have to the end.
		at[id] = -1
		if s := d.ears[p].start; s >= from {
			at[id] = s
		}
		if at[id] < 0 || came[p] > 2 {
			for _, q := range was[id] {
				if k := d.ears[q]; !k.on && k.last >= from {
					at[id] = max(at[id], min(k.last+1, to-1))
				}
			}
		}
	}
	// spare says whether a mini can leave: so many have to stay with what it plays.
	spare := func(id string, stay int) bool {
		for _, q := range d.has[id] {
			if count[q] <= max(stay, least(q)) {
				return false
			}
		}
		return true
	}
	fits := func(id string, p int) int {
		s := 0
		if i := slices.Index(d.home[id], p); i >= 0 {
			s += 1000 - 10*i
		}
		if t, ok := d.when[id][p]; ok {
			s += 500 - int(min(400, (to-t)/10))
		}
		if len(d.has[id]) == 0 {
			s += 100
		} else if q := d.has[id][0]; slices.Contains(d.home[id], q) {
			s -= 200
		}
		return s
	}
	best := func(p int, ok func(id string) bool) string {
		pick, top := "", math.MinInt
		for _, id := range minis {
			if slices.Contains(d.has[id], p) || !ok(id) {
				continue
			}
			if s := fits(id, p); s > top {
				pick, top = id, s
			}
		}
		return pick
	}
	for _, p := range on {
		k := d.ears[p]
		// A stem that comes in gets two minis at once, and more if they are at home there.
		want := min(1, share[p])
		if k.start >= from-castSure && k.heard >= 5 {
			want = 0
			for _, id := range minis {
				if slices.Contains(d.home[id], p) {
					want++
				}
			}
			want = min(max(want, 2), share[p])
		}
		for count[p] < want {
			id := best(p, func(id string) bool {
				if len(d.has[id]) == 0 {
					return true
				}
				q := d.has[id][0]
				if count[p] == 0 || slices.Contains(d.home[id], p) {
					return spare(id, 0)
				}
				return spare(id, share[q])
			})
			if id == "" {
				break
			}
			give(id, p)
		}
		if count[p] == 0 && share[p] > 0 { // more parts than minis: one mini plays two
			id, lightest := "", math.Inf(1)
			for _, m := range minis {
				load := 0.0
				for _, q := range d.has[m] {
					load += math.Pow(d.ears[q].loud, 0.3)
				}
				if load -= 0.01 * float64(fits(m, p)) / 1000; load < lightest {
					id, lightest = m, load
				}
			}
			d.has[id] = append(d.has[id], p)
			count[p]++
			at[id] = -1
		}
	}
	// Whoever is free now helps where most are missing.
	lack := func() (int, int) {
		pick, most := -1, math.MinInt
		for _, p := range on {
			if m := share[p] - count[p]; m > most {
				pick, most = p, m
			}
		}
		return pick, most
	}
	idle := func(id string) bool { return len(d.has[id]) == 0 }
	for slices.ContainsFunc(minis, idle) {
		// Minis that play two parts hand one over first.
		if i := slices.IndexFunc(minis, func(id string) bool { return len(d.has[id]) > 1 }); i >= 0 {
			m := minis[i]
			q := d.has[m][len(d.has[m])-1]
			d.has[m] = d.has[m][:len(d.has[m])-1]
			count[q]--
			at[m] = -1
			give(best(q, idle), q)
			continue
		}
		p, _ := lack()
		give(best(p, idle), p)
	}
	// After that, one at a time goes where it is clearly needed, or home.
	for d.even = max(d.even, from-castEven); d.even+castEven <= to; d.even += castEven {
		id, p := "", -1
		for _, q := range on {
			short := share[q] - count[q]
			if short < 1 || p >= 0 && short <= share[p]-count[p] {
				continue
			}
			if m := best(q, func(m string) bool {
				if len(d.has[m]) != 1 {
					return false
				}
				over := count[d.has[m][0]] - share[d.has[m][0]]
				return over >= 1 && (short+over >= 3 || slices.Contains(d.home[m], q))
			}); m != "" {
				id, p = m, q
			}
		}
		if id == "" {
			break
		}
		give(id, p)
	}
	var out []move
	for _, id := range minis {
		for _, p := range d.has[id] {
			if d.when[id] == nil {
				d.when[id] = map[int]int64{}
			}
			d.when[id][p] = to
		}
		if t, ok := at[id]; ok && !slices.Equal(was[id], d.has[id]) {
			out = append(out, move{id, t})
		}
	}
	return out
}

// tracksOf lists the tracks of some parts.
func tracksOf(parts []int) []string {
	out := []string{}
	for _, p := range parts {
		out = append(out, castParts[p].tracks...)
	}
	return out
}

// homes turns a cast into the parts every speaker has in it, in its order.
func homes(cast map[string]*Cast) map[string][]int {
	out := map[string][]int{}
	for id, c := range cast {
		for _, t := range c.Tracks {
			if p := partOf(t); p >= 0 && !slices.Contains(out[id], p) {
				out[id] = append(out[id], p)
			}
		}
	}
	return out
}

// brief describes for the log how many minis play what.
func (d *director) brief(minis []string) string {
	n := map[int]int{}
	for _, id := range minis {
		for _, p := range d.has[id] {
			n[p]++
		}
	}
	var out []string
	for p := range castParts {
		if n[p] > 0 {
			out = append(out, fmt.Sprintf("%s %d", castParts[p].id, n[p]))
		}
	}
	return strings.Join(out, ", ")
}
