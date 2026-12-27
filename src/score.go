package main

import (
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"sort"
	"time"
)

// The score says who plays what at which moment of the live music. Speakers are fed as far
// ahead as the splitter has got, so a new cast can only begin where nothing is mixed yet.
// In return it can begin at an exact sample, on all speakers at once.

// turn is a new cast from sample at on. The speakers glide over within so many samples.
type turn struct {
	at, over int64
	cast     map[string]*Cast
	heard    bool            // the page and the lights show it
	byHand   map[string]bool // changed on the page since, which counts there

	w   map[string]map[string]float64 // what every speaker gets, once it was asked for
	rev int                           // of the show's levels, for which that is right
}

// weights says how much of every piece a speaker gets in this turn. The answer is shared:
// nobody may change it.
func (t *turn) weights(sh *Show, id string) map[string]float64 {
	if t.w == nil || t.rev != sh.rev {
		t.w, t.rev = map[string]map[string]float64{}, sh.rev
	}
	w, ok := t.w[id]
	if !ok {
		w = (&Show{Tracks: sh.Tracks, Cast: t.cast, Live: true}).weights(id)
		t.w[id] = w
	}
	return w
}

func copyCast(c map[string]*Cast) map[string]*Cast {
	out := make(map[string]*Cast, len(c))
	for id, v := range c {
		k := *v
		out[id] = &k // tracks are replaced as a whole, never changed in place
	}
	return out
}

// newScore begins a live run with the cast on the page. Call with the lock held.
func (p *Player) newScore() {
	p.score, p.front = []*turn{{cast: copyCast(p.show.Cast), heard: true}}, 0
	if p.dir != nil {
		p.dir.restart()
	}
}

// role is how much of every piece a speaker plays at sample t, and its LFE filter.
func (p *Player) role(id string, t int64) (map[string]float64, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.show == nil || len(p.score) == 0 {
		return nil, 0
	}
	var w map[string]float64
	hz, first := 0, 0 // the last turn that is complete by then
	for i, k := range p.score {
		if k.at+k.over <= t {
			first = i
		}
	}
	for i := first; i < len(p.score) && (i == first || p.score[i].at <= t); i++ {
		k := p.score[i]
		if c := k.cast[id]; c != nil {
			hz = c.LFE
		} else {
			hz = 0
		}
		to := k.weights(p.show, id)
		if i == first {
			w = to
			continue
		}
		x := min(1, float64(t-k.at)/float64(k.over))
		mix := make(map[string]float64, len(w)+len(to))
		for piece, v := range w {
			mix[piece] = v * (1 - x)
		}
		for piece, v := range to {
			mix[piece] += v * x
		}
		w = mix
	}
	return w, hz
}

// recast puts what was changed on the page into the score: the named speakers, or all.
// Call with the lock held.
func (p *Player) recast(ids ...string) {
	if len(p.score) == 0 || p.show == nil || !p.show.Live {
		return
	}
	last := p.score[len(p.score)-1]
	cast := copyCast(last.cast)
	if len(ids) == 0 {
		cast = copyCast(p.show.Cast)
		ids = slices.Collect(maps.Keys(cast))
	}
	for _, id := range ids {
		if c := p.show.Cast[id]; c != nil {
			k := *c
			cast[id] = &k
		} else {
			delete(cast, id)
		}
		for _, t := range p.score {
			if !t.heard {
				if t.byHand == nil {
					t.byHand = map[string]bool{}
				}
				t.byHand[id] = true
			}
		}
	}
	p.score = append(p.score, &turn{at: max(p.front, last.at), over: 1024, cast: cast, heard: true})
}

// stage sorts the speakers for casting by ear: minis move, big ones stay.
type stage struct {
	minis, full, low []string
	pinned, away     []string
	others
	deep bool // no big speaker is there for the low sounds
}

func (p *Player) setStage(alive func(id string) bool) stage {
	st := stage{others: others{map[int]int{}, map[int]bool{}}}
	var on []castSpeaker
	for id, c := range p.show.Cast {
		if !alive(id) || c.Mute {
			st.away = append(st.away, id)
			continue
		}
		if c.Pin {
			if st.pinned = append(st.pinned, id); c.LFE == 0 {
				st.hold(c.Tracks, true)
			}
			continue
		}
		on = append(on, castSpeaker{id, c.Name, c.Kind})
	}
	big, small := splitSpeakers(on)
	var phantoms []string
	for _, s := range big {
		switch {
		case p.show.Cast[s.id].LFE > 0:
			st.low = append(st.low, s.id)
		case s.kind == "phantom":
			phantoms = append(phantoms, s.id)
		default:
			st.full = append(st.full, s.id)
		}
	}
	for _, s := range small {
		if p.show.Cast[s.id].LFE > 0 {
			st.low = append(st.low, s.id)
		} else {
			st.minis = append(st.minis, s.id)
		}
	}
	if len(st.full) == 0 { // a Phantom can do all of it when nobody else is that big
		st.full = phantoms
	} else {
		st.low = append(st.low, phantoms...)
	}
	if len(st.minis) == 0 && len(st.full) > 1 { // then the big ones move, all but one
		st.minis, st.full = st.full[1:], st.full[:1]
	}
	st.deep = len(st.full) == 0
	return st
}

// hold counts a speaker that keeps these tracks. A stem that a big speaker has still wants
// a mini, unless it was pinned there, but Everything else does not.
func (st *stage) hold(tracks []string, pinned bool) {
	for i, k := range castParts {
		if slices.Contains(tracks, k.tracks[0]) {
			st.held[i]++
			st.enough[i] = st.enough[i] || pinned || k.id == restID
		}
	}
}

// anchors are the tracks of the speakers that stay where they are.
func (sh *Show) anchors(st stage) map[string][]string {
	out := map[string][]string{}
	mine := func(id string) *Cast {
		if c := sh.Mine[id]; c != nil {
			return c
		}
		return &Cast{}
	}
	// Bass, kick and toms the way the owner shared them out, if none of them is missing.
	deep := map[string][]string{}
	got := map[string]bool{}
	for _, id := range st.full {
		for _, t := range lowTracks {
			if slices.Contains(mine(id).Tracks, t) {
				deep[id] = append(deep[id], t)
				got[t] = true
			}
		}
	}
	if len(got) < len(lowTracks) {
		for i, id := range st.full {
			switch {
			case len(st.full) == 1:
				deep[id] = lowTracks
			case i%2 == 0:
				deep[id] = []string{"bass"}
			default:
				deep[id] = []string{"kick", "toms"}
			}
		}
	}
	for _, id := range st.full {
		out[id] = slices.Concat(deep[id], voiceTracks, []string{restID})
	}
	for _, id := range st.low {
		out[id] = lfeTracks
		if c := mine(id); c.LFE > 0 && (slices.Contains(c.Tracks, "bass") || slices.Contains(c.Tracks, restID)) {
			out[id] = c.Tracks
		}
	}
	return out
}

// keepMine remembers the cast made by hand before Chordus puts its own in place.
func (sh *Show) keepMine() {
	if sh.Mine != nil {
		return
	}
	for id, c := range sh.Cast {
		if len(c.Tracks) == 0 {
			continue
		}
		if sh.Mine == nil {
			sh.Mine = map[string]*Cast{}
		}
		sh.Mine[id] = &Cast{Tracks: slices.Clone(c.Tracks), LFE: c.LFE, Name: c.Name, Kind: c.Kind}
	}
}

// sameAsMine lets go of the remembered cast when it is the one in place.
func (sh *Show) sameAsMine() {
	for id, c := range sh.Cast {
		o := sh.Mine[id]
		if o == nil {
			o = &Cast{}
		}
		if !slices.Equal(c.Tracks, o.Tracks) || len(o.Tracks) > 0 && c.LFE != o.LFE {
			return
		}
	}
	sh.Mine = nil
}

// loudness gives the director every part's energy per tenth of a second, the way it is
// played. Call with both locks held.
func (p *Player) loudness() func(part int, t int64) float64 {
	type row struct {
		v []float32
		g float64
	}
	rows := make([][]row, len(castParts))
	for i, k := range castParts {
		for _, id := range k.tracks {
			t := p.show.track(id)
			if s, ok := p.live.index[id]; ok && t != nil && !p.show.muted(t) {
				g := p.show.gain(t)
				rows[i] = append(rows[i], row{p.live.levels[s], g * g})
			}
		}
	}
	return func(part int, t int64) (e float64) {
		if t < 0 {
			return 0
		}
		for _, r := range rows[part] {
			v := float64(r.v[t%levelRing])
			e += v * v * r.g
		}
		return
	}
}

const (
	castEarly = rate * 7 / 20 // a mini leaves this long before its new stem comes in
	castGlide = rate * 3 / 10
	castJoin  = rate / 2 // and glides into one that plays already
)

// arrive looks at stems that nobody has mixed yet and casts for them.
func (p *Player) arrive(from, to int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	sh := p.show
	if sh == nil || !sh.Live || len(p.score) == 0 {
		return
	}
	p.front = to
	// What has been played is of no use any more.
	past := (time.Now().UnixMilli()-p.startMS)*rate/1000 - 3*rate
	for p.startMS > 0 && len(p.score) > 1 && p.score[0].heard && p.score[1].at+p.score[1].over < past {
		p.score = p.score[1:]
	}
	a, z := from/levelStep, to/levelStep
	if !sh.Follow || a == z {
		return
	}
	p.byEar(from, a, z)
}

// byEar lets the director hand out the tenths a..z, the first of which nobody has mixed
// from sample from on. Call with the lock held.
func (p *Player) byEar(from, a, z int64) {
	sh := p.show
	if p.dir == nil {
		own := sh.Mine
		if own == nil {
			own = sh.Cast
		}
		p.dir = newDirector(homes(own))
	}
	d := p.dir
	st := p.setStage(func(id string) bool { s := p.sessions[id]; return s != nil && s.alive() })
	base := sh.anchors(st)
	if a < z {
		p.live.mu.Lock()
		d.listen(a, z, p.loudness())
		p.live.mu.Unlock()
	}
	help := d.join()
	for _, id := range st.full {
		if help >= 0 {
			base[id] = append(slices.Clone(base[id]), castParts[help].tracks...)
		}
		st.hold(base[id], false)
	}
	moves := d.assign(a, z, st.minis, st.others, st.deep)

	// Who changes when, in samples.
	last := p.score[len(p.score)-1]
	type change struct {
		id       string
		at, over int64
		tracks   []string
		lfe      int
	}
	var all []change
	add := func(id string, at, over int64, tracks []string, lfe int) {
		if c := last.cast[id]; c == nil || !slices.Equal(c.Tracks, tracks) || c.LFE != lfe {
			all = append(all, change{id, at, over, tracks, lfe})
		}
	}
	for id, tracks := range base {
		lfe := 0
		if slices.Contains(st.low, id) {
			if lfe = sh.Cast[id].LFE; lfe == 0 {
				lfe = lfeUsual
			}
		}
		add(id, from, castJoin, tracks, lfe)
	}
	for _, id := range st.pinned {
		add(id, from, castJoin, sh.Cast[id].Tracks, sh.Cast[id].LFE)
	}
	for _, id := range st.away { // others play its part until it is back
		add(id, from, castGlide, []string{}, sh.Cast[id].LFE)
	}
	when := map[string]int64{}
	for _, m := range moves {
		when[m.id] = m.at
	}
	for i, id := range st.minis {
		tracks := tracksOf(d.has[id])
		if c := last.cast[id]; len(tracks) == 0 && c != nil { // nothing plays yet
			tracks = c.Tracks
		}
		if len(st.full) == 0 && i == 0 && !slices.Contains(tracks, restID) {
			tracks = append(slices.Clone(tracks), restID) // somebody has to
		}
		at, over := from, int64(castJoin)
		if t, ok := when[id]; ok && t >= 0 {
			at = max(from, t*levelStep-castEarly)
			over = max(1024, min(castGlide, t*levelStep-castEarly+castGlide-at))
		}
		add(id, at, over, tracks, 0)
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].at < all[j].at })
	cast := last.cast
	for i, c := range all {
		if i == 0 || c.at != all[i-1].at || c.over != all[i-1].over {
			cast = copyCast(cast)
			p.score = append(p.score, &turn{at: max(c.at, last.at), over: c.over, cast: cast})
		}
		k := Cast{Name: c.id}
		if o := sh.Cast[c.id]; o != nil {
			k = *o
		}
		k.Tracks, k.LFE = c.tracks, c.lfe
		cast[c.id] = &k
	}
	if len(all) > 0 {
		p.castLog = append(p.castLog, fmt.Sprintf("%s at %.1f s, %d change: %s", time.Now().Format("15:04:05"), float64(from)/rate, len(all), d.brief(st.minis)))
		p.castLog = p.castLog[max(0, len(p.castLog)-100):]
	}
}

// castNow deals the minis out once, by what has been playing for the last moments. The big
// speakers stay as they are, but one of them has to have Everything else.
func (p *Player) castNow() error {
	const lately = 200
	z := p.front / levelStep
	if len(p.score) == 0 || p.what != "live" || p.phase != "playing" || z < 10 {
		return errors.New("nothing plays yet. Press Go live and play something first")
	}
	sh := p.show
	if sh.Follow && p.dir != nil {
		clear(p.dir.has)
		p.byEar(p.front, z, z)
		return nil
	}
	d := newDirector(homes(sh.Cast))
	if sh.Mine != nil {
		d.home = homes(sh.Mine)
	}
	st := p.setStage(func(id string) bool { s := p.sessions[id]; return s != nil && s.alive() })
	p.live.mu.Lock()
	for t := max(0, z-lately); t < z; t += 10 { // the way it would have listened all along
		d.listen(t, min(t+10, z), p.loudness())
	}
	p.live.mu.Unlock()
	for _, id := range st.full {
		st.hold(sh.Cast[id].Tracks, false)
	}
	d.assign(z, z, st.minis, st.others, st.deep)
	if d.brief(st.minis) == "" {
		return errors.New("nothing plays right now, so there is nothing to cast by")
	}
	sh.keepMine()
	rest := false
	for id, c := range sh.Cast {
		rest = rest || !slices.Contains(st.minis, id) && c.LFE == 0 && !c.Mute && slices.Contains(c.Tracks, restID)
	}
	for _, id := range st.minis {
		sh.Cast[id].Tracks = tracksOf(d.has[id])
		for _, t := range sh.Cast[id].Tracks {
			rest = rest || t == restID
		}
	}
	if keeper := append(slices.Clone(st.full), st.minis...); !rest && len(keeper) > 0 {
		c := sh.Cast[keeper[0]]
		c.Tracks = append(slices.Clone(c.Tracks), restID)
	}
	p.recast()
	return nil
}

// follow turns casting by ear on or off. Off, everybody stays where they are.
func (p *Player) follow(on bool) error {
	sh := p.show
	if sh == nil || !sh.Live {
		return errors.New("open Live first")
	}
	if sh.Follow == on {
		return nil
	}
	sh.Follow, p.dir = on, nil
	if on {
		sh.keepMine()
		return nil
	}
	for id, c := range sh.Cast { // a speaker that was away gets its own part back
		if o := sh.Mine[id]; len(c.Tracks) == 0 && o != nil {
			c.Tracks = o.Tracks
			p.recast(id)
		}
	}
	sh.sameAsMine()
	return nil
}

// ownCast puts the cast made by hand back in place, or lets go of it.
func (p *Player) ownCast(back bool) {
	sh := p.show
	if sh == nil || sh.Mine == nil {
		return
	}
	if back {
		for id, c := range sh.Cast {
			c.Tracks = []string{}
			if o := sh.Mine[id]; o != nil {
				c.Tracks, c.LFE = o.Tracks, o.LFE
			}
		}
		sh.Follow, p.dir = false, nil
		p.recast()
	}
	sh.Mine = nil
}

// stagehand shows on the page, and by the lights, what was cast by ear at the moment it
// is heard.
func (p *Player) stagehand(run int) {
	saved, news := time.Now(), false
	for !p.stale(run) {
		time.Sleep(50 * time.Millisecond)
		var relight []*session
		p.mu.Lock()
		now := (time.Now().UnixMilli() + 250 - p.startMS) * rate / 1000
		for _, t := range p.score {
			if t.heard || p.startMS == 0 || t.at+t.over/2 > now {
				continue
			}
			t.heard = true
			for id, c := range t.cast {
				k := p.show.Cast[id]
				if k == nil || k.Pin || t.byHand[id] || slices.Equal(k.Tracks, c.Tracks) && k.LFE == c.LFE {
					continue
				}
				k.Tracks, k.LFE, news = c.Tracks, c.LFE, true
				if s := p.sessions[id]; s != nil {
					relight = append(relight, s)
				}
			}
		}
		if news && time.Since(saved) > 15*time.Second {
			saved, news = time.Now(), false
			if err := p.show.save(); err != nil {
				log.Print(err)
			}
		}
		p.mu.Unlock()
		for _, s := range relight {
			go p.updateMeta(s)
		}
	}
	if news {
		p.mu.Lock()
		if p.show != nil && p.show.Live {
			p.show.save()
		}
		p.mu.Unlock()
	}
}
