package main

import (
	"errors"
	"fmt"
	"log"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	preRoll  = rate / 2 // half a second of silence ahead of every start, room for trims either way
	maxTrim  = 450      // ms
	coldLead = 3500 * time.Millisecond
)

// SpeakerPrefs belong to the speaker itself, whatever the show.
type SpeakerPrefs struct {
	TrimMS float64 `json:"trimMs"`
	Name   string  `json:"name,omitempty"`
	Mode   string  `json:"mode,omitempty"` // empty: Chordus decides
	// Where it stands in the room, from 0 to 1: left to right and top to bottom. Nil: not placed.
	X *float64 `json:"x,omitempty"`
	Y *float64 `json:"y,omitempty"`
}

// Player runs the group: one session per speaker, all started on the same instant.
type Player struct {
	engine, tmp string
	disc        *Discovery
	clock       *clockDaemon

	mu        sync.Mutex
	show      *Show
	prefs     map[string]*SpeakerPrefs
	savePrefs func()
	sessions  map[string]*session
	starting  map[string]bool
	failed    map[string]string
	lastLog   map[string]string // what the engine said when a speaker failed
	tryMode   string            // set while a sound test runs
	phase     string            // idle, connecting, ready, starting, playing
	what      string            // show, sync, identify, tone
	message   string
	startMS   int64 // when the first sample after the pre-roll is heard
	from      float64
	latencyMS int
	run       int // bumped by every play or stop; stale work checks it
	op        sync.Mutex
	live      *Live
	score     []*turn   // live: who plays what, and from when on
	front     int64     // live: the sample up to which stems are handed out
	dir       *director // live: casts by what plays
	castLog   []string
	lastCrash time.Time
	diary     netDiary
	seats     atomic.Int64 // feeds so far, so that each gets its own turn
	rush      rush
}

func (p *Player) setPhase(phase, msg string) {
	p.mu.Lock()
	p.phase, p.message = phase, msg
	p.mu.Unlock()
}

func friendlyError(code, text string) string {
	switch code {
	case "auth_required", "auth_failed", "pairing_refused":
		return "This speaker refused the connection. In the Home app: Home Settings > Speakers & TV > allow Anyone on the Same Network, with no password."
	case "connect_failed":
		if text != "" {
			return "Could not connect. " + text
		}
		return "Could not connect."
	case "taken":
		return text
	}
	if text != "" {
		return text
	}
	return "It hung up while connecting. Press Get speakers ready to try again."
}

// modeOf is how this speaker is kept in time. Call with the lock held.
func (p *Player) modeOf(sp Speaker) string {
	if p.tryMode != "" {
		return p.tryMode
	}
	if pr := p.prefs[sp.ID]; pr != nil {
		return modeFor(sp, pr.Mode)
	}
	return modeFor(sp, "")
}

// pref returns the speaker's own settings, making them when needed. Call with the lock held.
func (p *Player) pref(sp Speaker) *SpeakerPrefs {
	pr := p.prefs[sp.ID]
	if pr == nil {
		pr = &SpeakerPrefs{}
		p.prefs[sp.ID] = pr
	}
	if sp.Name != "" {
		pr.Name = sp.Name
	}
	return pr
}

// deaf notes a speaker that hears our clock but keeps its own: it plays silence.
// The next start follows its clock instead.
func (p *Player) deaf(ip string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, s := range p.sessions {
		if s.sp.IP != ip || s.mode != modeShared || p.tryMode != "" {
			continue
		}
		s.update(func() { s.deaf = true })
		if pr := p.pref(s.sp); pr.Mode == "" {
			pr.Mode = modeOwn
			if p.savePrefs != nil {
				p.savePrefs()
			}
		}
	}
}

// members lists the speakers that have something to play in the current show.
func (p *Player) members() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var ids []string
	if p.show != nil {
		for id, c := range p.show.Cast {
			if len(c.Tracks) > 0 || p.show.Live && p.show.Follow {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func (p *Player) volumeOf(id string) int {
	if p.show != nil {
		if c := p.show.Cast[id]; c != nil {
			if c.Mute {
				return 0
			}
			return max(0, min(100, c.Volume))
		}
	}
	return 40
}

// sendVolume tells a speaker its volume of this moment. Several may be under way at once
// when a slider moves; whichever comes last still sends the newest value.
func (p *Player) sendVolume(s *session) {
	s.volMu.Lock()
	defer s.volMu.Unlock()
	p.mu.Lock()
	v := p.volumeOf(s.sp.ID)
	p.mu.Unlock()
	s.setVolume(v)
}

// knock says how hard connect tries.
type knock int

const (
	usual  knock = iota // passes over speakers that failed before while others are there
	firmly              // tries those too
	again               // tries once and not for long: there will be another attempt
)

// connect brings up the listed speakers that are not connected yet and waits for them.
func (p *Player) connect(run int, ids []string, how knock) (ready []*session, cold bool) {
	shared := p.clock.start(p.engine)
	// A speaker that already failed must not slow down every retake: with others
	// connected, only "Get speakers ready" knocks on its door again.
	p.mu.Lock()
	warm := false
	for _, s := range p.sessions {
		warm = warm || s.alive()
	}
	p.mu.Unlock()
	type res struct {
		s     *session
		fresh bool
	}
	ch := make(chan res)
	for i, id := range ids {
		go func(i int, id string) {
			p.mu.Lock()
			s, vol, lat := p.sessions[id], p.volumeOf(id), p.latencyMS
			skip := s == nil && warm && how == usual && p.failed[id] != ""
			p.mu.Unlock()
			sp, ok := p.disc.get(id)
			p.mu.Lock()
			mode := p.modeOf(sp)
			p.mu.Unlock()
			if s != nil && s.alive() {
				if !ok || s.mode == mode {
					ch <- res{s, false}
					return
				}
				s.close() // it needs another kind of connection now
			} else if s != nil { // it ended by itself: keep what it said about that
				p.mu.Lock()
				p.keepLog(s, "connection ended")
				p.mu.Unlock()
			}
			if skip {
				ch <- res{nil, false}
				return
			}
			if !ok {
				p.fail(id, "Not found on the network.")
				ch <- res{nil, false}
				return
			}
			time.Sleep(time.Duration(i) * 60 * time.Millisecond) // do not knock on every door at once
			p.mu.Lock()
			p.starting[id] = true
			delete(p.failed, id)
			p.mu.Unlock()
			var why string
			tries, patience := 2, 75*time.Second
			if how == again {
				tries, patience = 1, 20*time.Second
			}
			for range tries {
				s, why = p.open(run, sp, vol, lat, shared, mode, patience)
				if s != nil || p.stale(run) {
					break
				}
				log.Printf("%s: %s", sp.Name, why)
				time.Sleep(700 * time.Millisecond)
			}
			p.mu.Lock()
			delete(p.starting, id)
			if s != nil {
				p.sessions[id] = s
			} else if why != "" {
				p.failed[id] = why
			}
			p.mu.Unlock()
			if s == nil {
				ch <- res{nil, false}
				return
			}
			ch <- res{s, true}
		}(i, id)
	}
	for range ids {
		if r := <-ch; r.s != nil {
			ready = append(ready, r.s)
			cold = cold || r.fresh
		}
	}
	return
}

// open makes one attempt to connect a speaker. On bad Wi-Fi a HomePod can need ten
// seconds and more. Without a session, why says what happened, or is empty when
// somebody pressed Stop.
func (p *Player) open(run int, sp Speaker, vol, lat int, shared bool, mode string, patience time.Duration) (*session, string) {
	p.mu.Lock()
	sig, meta := p.nowPlaying(sp.ID)
	p.mu.Unlock()
	s, err := openSession(p.engine, p.tmp, sp, vol, lat, shared, mode, sig, meta, nil)
	if err != nil {
		return nil, err.Error()
	}
	s.mu.Lock()
	s.follows = func() bool { return p.clock.follows(sp.IP) }
	s.mu.Unlock()
	for end := time.Now().Add(patience); time.Now().Before(end) && s.alive() && !p.stale(run); {
		if s.wait(300*time.Millisecond, func() bool { return s.up }) {
			return s, ""
		}
	}
	s.mu.Lock()
	gone, code, text := s.gone, s.errCode, s.errText
	out := strings.Join(s.log, "\n")
	s.mu.Unlock()
	go s.close()
	if p.stale(run) {
		return nil, ""
	}
	p.mu.Lock()
	p.lastLog[sp.ID] = fmt.Sprintf("%s (%s, %s), failed attempt", sp.Name, sp.KindName, sp.IP) + "\n" + out
	p.mu.Unlock()
	if !gone && code == "" {
		return nil, "It did not finish connecting. The Wi-Fi is too slow there right now, or it is installing an update."
	}
	return nil, friendlyError(code, text)
}

func (p *Player) fail(id, msg string) {
	p.mu.Lock()
	p.failed[id] = msg
	p.mu.Unlock()
}

// source writes one speaker's audio: frame n counts from the start of the feed.
type source func(id string, stop <-chan struct{}) func(n int64, b []byte) bool

// part binds a source to one speaker.
func (src source) part(id string) func(<-chan struct{}) func(int64, []byte) bool {
	return func(stop <-chan struct{}) func(int64, []byte) bool { return src(id, stop) }
}

// feed is what a group plays: the source, how long it is, and what tells one
// speaker's part from another, so a part that is loaded already is not sent twice.
type feed struct {
	src  source
	ms   int64
	from float64
	part func(id string) string // nil: never reuse
}

const (
	loadGoal  = int64(headStart/time.Millisecond) - 1000 // ms every speaker should hold before the group starts
	loadFloor = 5000                                     // enough when a speaker takes no more
)

// prepare gives one session its part and, where the speaker can hold it, starts
// loading. A part that is loaded already stays.
func (p *Player) prepare(run int, s *session, f feed) string {
	id, part := s.sp.ID, ""
	if f.part != nil {
		part = f.part(id)
	}
	p.updateMeta(s)
	s.mu.Lock()
	same, used := part != "" && s.held && s.loadSig == part && s.loadFrom == f.from, s.used
	s.mu.Unlock()
	if same {
		return ""
	}
	if used && !s.flush() {
		return "The speaker stopped answering."
	}
	s.feed(f.src.part(id))
	s.update(func() { s.loadSig, s.loadFrom = part, f.from })
	if !s.wait(10*time.Second, func() bool { return s.audio }) {
		return "The speaker did not take the audio."
	}
	if s.deep() {
		if err := s.hold(); err != nil {
			return "The speaker did not take the song: " + err.Error()
		}
	}
	return ""
}

// updateMeta tells a speaker its part and glow colours when they changed.
func (p *Player) updateMeta(s *session) {
	p.mu.Lock()
	sig, lines := p.nowPlaying(s.sp.ID)
	p.mu.Unlock()
	s.mu.Lock()
	news := s.metaSig != sig
	s.metaSig = sig
	s.mu.Unlock()
	if news {
		s.command(lines...)
	}
}

// load waits until every speaker holds enough of its part to ride out bad Wi-Fi.
func (p *Player) load(run int, live []*session, total int64) []*session {
	goal := min(loadGoal, total-500)
	began := time.Now()
	for {
		var short []*session
		slow := false
		for _, s := range live {
			if !s.deep() {
				continue
			}
			s.mu.Lock()
			full := s.loaded >= min(loadFloor, goal) && time.Since(s.grewAt) > 1500*time.Millisecond
			if s.loaded < goal && !full && !s.gone {
				short = append(short, s)
				slow = slow || s.loaded < min(loadFloor, goal)
			}
			s.mu.Unlock()
		}
		took := time.Since(began)
		if len(short) == 0 || p.stale(run) || took > 60*time.Second || (took > 15*time.Second && !slow) {
			break
		}
		if took > 700*time.Millisecond {
			p.setPhase("starting", fmt.Sprintf("Loading the song into the speakers: %d of %d are ready.", len(live)-len(short), len(live)))
		}
		time.Sleep(100 * time.Millisecond)
	}
	var out []*session
	for _, s := range live {
		s.mu.Lock()
		empty := strings.HasPrefix(s.kind, "buffered") && s.loaded < min(1500, goal)
		s.mu.Unlock()
		if empty && !p.stale(run) {
			p.drop(s, "The song does not get through to it. The Wi-Fi is too slow there right now.")
			continue
		}
		out = append(out, s)
	}
	return out
}

// launch gets every session its part and starts them all on one instant.
// It returns when the sound begins to be scheduled, or with an error.
func (p *Player) launch(ss []*session, cold bool, run int, f feed) (int64, error) {
	for _, s := range ss {
		s.update(func() { s.starting = true })
		defer s.update(func() { s.starting = false })
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var live []*session
	for _, s := range ss {
		wg.Add(1)
		go func(s *session) {
			defer wg.Done()
			if why := p.prepare(run, s, f); why != "" {
				if !p.stale(run) {
					p.drop(s, why)
				}
				return
			}
			if !p.tune(run, s) {
				if !p.stale(run) {
					p.drop(s, "Its clock never reached this Mac, so it would stay silent. Try No sound? on this speaker.")
				}
				return
			}
			mu.Lock()
			live = append(live, s)
			mu.Unlock()
		}(s)
	}
	wg.Wait()
	if !p.stale(run) {
		live = p.load(run, live, f.ms)
		if f.part != nil {
			p.calm(run, live)
		}
	}
	if p.stale(run) {
		return 0, errStopped
	}
	if len(live) == 0 {
		return 0, fmt.Errorf("no speaker is ready to play")
	}
	// Room for the start message to reach the slowest speaker.
	lead := 1500 * time.Millisecond
	var slowest int64
	for _, s := range live {
		s.mu.Lock()
		slowest = max(slowest, s.answerMS)
		s.mu.Unlock()
	}
	lead += time.Duration(min(4000, 2*slowest)) * time.Millisecond
	target := time.Now().Add(lead).UnixMilli()
	for _, s := range live {
		if s.deep() {
			continue
		}
		s.mu.Lock()
		if s.clock == "probing" || s.clock == "ready" {
			target = max(target, s.readyAt+700)
		}
		target = max(target, time.Now().UnixMilli()+s.warmLead+800, s.head+300)
		if cold {
			target = max(target, time.Now().Add(coldLead).UnixMilli())
		}
		s.mu.Unlock()
	}
	for round := 0; round < 4; round++ {
		if p.stale(run) {
			return 0, errStopped
		}
		got := make([]int64, len(live))
		errs := make([]error, len(live))
		for i, s := range live {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if s.deep() {
					got[i], errs[i] = s.release(target)
				} else {
					got[i], errs[i] = s.start(target)
				}
			}()
		}
		wg.Wait()
		worst := target
		var keep []*session
		for i, s := range live {
			if errs[i] != nil {
				p.drop(s, "Did not start: "+errs[i].Error())
				continue
			}
			keep = append(keep, s)
		}
		// A few speakers that got the message too late do not hold up the others: they
		// are silenced, and watch brings them in a moment later. The same goes for any
		// number of them once the others are about to sound, because a speaker cannot
		// take back what it has played.
		var late []*session
		for i, s := range live {
			if errs[i] == nil && got[i] > target+2 {
				worst = max(worst, got[i])
				late = append(late, s)
			}
		}
		sounding := time.Until(time.UnixMilli(target)) < time.Second
		deep := slices.ContainsFunc(keep, func(s *session) bool { return s.deep() })
		if len(late) > 0 && len(late) < len(keep) && deep && (sounding || f.part != nil && len(late)*4 <= len(live)) {
			var wg sync.WaitGroup
			for _, s := range late {
				log.Printf("%s got the start too late and joins in a moment", s.sp.Name)
				wg.Add(1)
				go func() {
					defer wg.Done()
					s.flush()
					s.update(func() { s.rejoin = true })
				}()
			}
			wg.Wait()
			return target, nil
		}
		live = keep
		if len(live) == 0 {
			return 0, fmt.Errorf("no speaker started")
		}
		if worst <= target+2 {
			if p.stale(run) {
				return 0, errStopped
			}
			return target, nil
		}
		log.Printf("a speaker needs %d ms more; moving the whole group", worst-target)
		target = max(worst, time.Now().Add(lead).UnixMilli()) + 300
	}
	return 0, fmt.Errorf("the speakers did not agree on a start time. Try again")
}

// tune waits until a speaker's clock and ours are lined up well enough to start.
func (p *Player) tune(run int, s *session) bool {
	limit := 9 * time.Second
	if ownClock(s.mode) {
		limit = 25 * time.Second
	}
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if s.inTime() {
			return true
		}
		if !s.alive() || p.stale(run) {
			return false
		}
	}
	// A speaker on our clock may still play without ever measuring it.
	return !ownClock(s.mode)
}

var errStopped = fmt.Errorf("stopped")

func (p *Player) stale(run int) bool { p.mu.Lock(); defer p.mu.Unlock(); return p.run != run }

func (p *Player) drop(s *session, why string) {
	p.mu.Lock()
	if p.sessions[s.sp.ID] == s {
		delete(p.sessions, s.sp.ID)
	}
	p.failed[s.sp.ID] = why
	p.keepLog(s, "dropped")
	p.mu.Unlock()
	log.Printf("%s: %s", s.sp.Name, why)
	go s.close()
}

func (p *Player) begin() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.run++
	p.startMS = 0
	return p.run
}

func (p *Player) trimFrames(id string) int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pr := p.prefs[id]; pr != nil {
		return int64(max(-maxTrim, min(maxTrim, pr.TrimMS)) * rate / 1000)
	}
	return 0
}

func put(b []byte, i int, v int16) {
	b[i*4], b[i*4+1] = byte(v), byte(uint16(v)>>8)
	b[i*4+2], b[i*4+3] = b[i*4], b[i*4+1]
}

// sourceAt is what plays now, from `at` seconds on its timeline.
func (p *Player) sourceAt(at float64) source {
	p.mu.Lock()
	live := p.what == "live"
	p.mu.Unlock()
	if live {
		return p.liveSource(at)
	}
	return p.showSource(at)
}

// drive makes a speaker's light follow its part, where that works.
func (p *Player) drive(id string) *glowDrive {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s := p.sessions[id]; s != nil && s.sp.follows() {
		return newGlowDrive()
	}
	return nil
}

// showSource plays each speaker's tracks from `from` seconds. Levels, mutes and
// assignments are read as the audio goes out, so changes reach a playing show.
func (p *Player) showSource(from float64) source {
	at := int64(from * rate)
	return func(id string, stop <-chan struct{}) func(int64, []byte) bool {
		p.mu.Lock()
		sh, s := p.show, p.sessions[id]
		p.mu.Unlock()
		mix, ahead := make([]float64, 1024), make([]float64, 1024)
		var tmp []float64
		var f follow
		turn := newPace(int(p.seats.Add(1)))
		light := p.drive(id)
		shift := int64(preRoll) + p.trimFrames(id)
		var room float64
		var roomFor string
		var low lowEnd
		return func(n int64, b []byte) bool {
			var a, z int64
			if s != nil {
				var on bool
				if a, z, on = p.pacing(s, n, turn, &f, stop); !on {
					return false
				}
			}
			p.mu.Lock()
			var ids []string
			lfe := 0
			if c := sh.Cast[id]; c != nil {
				ids, lfe = append(ids, c.Tracks...), c.LFE
			}
			shared := sh.sharingFor(id)
			key := fmt.Sprint(ids, lfe)
			for _, t := range ids {
				if tr := sh.track(t); tr != nil {
					key += fmt.Sprint(tr.GainDB, tr.Mute, shared[t])
				}
			}
			if key != roomFor {
				p.mu.Unlock()
				r := sh.headroom(ids, shared, lfe)
				p.mu.Lock()
				if roomFor == "" {
					room = r
				}
				room, roomFor = min(r, 1), key
			}
			// Nothing before the chosen start: what falls there stays silent.
			more := at+n-shift+a < sh.frames
			read := func(dst []float64, at int64) { sh.mixInto(dst, at, ids, shared) }
			if lfe > 0 {
				low.block(mix, at+n-shift, lfe, func(dst []float64, at int64) {
					if len(dst) == len(mix) {
						slide(dst, at, a, z, &tmp, read)
					} else {
						read(dst, at+a)
					}
				})
			} else {
				slide(mix, at+n-shift, a, z, &tmp, read)
			}
			if light != nil {
				read(ahead, at+n-shift+a+glowLead)
			}
			react := sh.reaction()
			p.mu.Unlock()
			for i := range mix {
				if n+int64(i) < shift {
					mix[i] = 0
				}
				if n+int64(i)+glowLead < shift {
					ahead[i] = 0
				}
				mix[i] *= room
				ahead[i] *= room
				if light == nil {
					put(b, i, clip(mix[i]))
				}
			}
			if light != nil {
				light.write(b, mix, ahead, react)
			}
			return more || at+n-shift < sh.frames+3*rate
		}
	}
}

// partSig describes what one speaker plays, apart from its volume. Empty without a part.
func (p *Player) partSig(id string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.show == nil || p.show.Live || p.show.Cast[id] == nil || len(p.show.Cast[id].Tracks) == 0 {
		return "" // live audio is mixed as it goes out, so there is nothing to compare
	}
	n := p.show.sharingFor(id)
	sig := p.show.dir
	if hz := p.show.Cast[id].LFE; hz > 0 {
		sig += fmt.Sprint("|below ", hz)
	}
	for _, t := range p.show.Cast[id].Tracks {
		if tr := p.show.track(t); tr != nil {
			sig += fmt.Sprintf("|%s %g %v %d", t, tr.GainDB, tr.Mute, n[t])
		}
	}
	if pr := p.prefs[id]; pr != nil {
		sig += fmt.Sprint("|", pr.TrimMS)
	}
	if s := p.sessions[id]; s != nil && s.sp.follows() {
		sig += fmt.Sprint("|", p.show.reaction())
	}
	return sig
}

func (p *Player) showFeed(from float64) feed {
	p.mu.Lock()
	defer p.mu.Unlock()
	return feed{p.showSource(from), int64((float64(p.show.frames)/rate-from)*1000) + 500, from, p.partSig}
}

// preload puts the show into the speakers ahead of time, so the next Play from the
// same place starts at once.
func (p *Player) preload(run int, from float64) {
	p.mu.Lock()
	var ss []*session
	for _, s := range p.sessions {
		if s.alive() && p.show != nil && p.show.Cast[s.sp.ID] != nil && len(p.show.Cast[s.sp.ID].Tracks) > 0 {
			ss = append(ss, s)
		}
	}
	ok := p.show != nil && !p.show.Live
	p.mu.Unlock()
	if !ok {
		return
	}
	f := p.showFeed(from)
	var wg sync.WaitGroup
	for _, s := range ss {
		if s.deep() && !p.stale(run) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if why := p.prepare(run, s, f); why != "" && !p.stale(run) {
					p.drop(s, why)
				}
			}()
		}
	}
	wg.Wait()
}

// Play connects whatever is missing and starts the show at `from` seconds.
func (p *Player) Play(from float64) {
	run := p.begin()
	p.op.Lock()
	defer p.op.Unlock()
	if p.stale(run) {
		return
	}
	p.mu.Lock()
	live := p.show != nil && p.show.Live
	p.mu.Unlock()
	if live {
		p.playLive(run)
		return
	}
	p.live.stop()
	ids := p.members()
	if len(ids) == 0 {
		p.setPhase("idle", "Give at least one speaker a track first.")
		return
	}
	p.mu.Lock()
	p.what, p.from = "show", from
	frames := p.show.frames
	p.mu.Unlock()
	p.setPhase("connecting", fmt.Sprintf("Connecting to %d speakers…", len(ids)))
	ss, cold := p.connect(run, ids, usual)
	p.releaseOthers(ids)
	if p.stale(run) {
		p.settle()
		return
	}
	p.setPhase("starting", "Lining up the speakers…")
	t, err := p.launch(ss, cold, run, p.showFeed(from))
	if err != nil {
		p.afterFailure(err)
		return
	}
	p.mu.Lock()
	p.startMS = t + preRoll*1000/rate
	p.phase, p.message = "playing", ""
	end := time.UnixMilli(p.startMS).Add(time.Duration((float64(frames)/rate - from) * float64(time.Second)))
	p.mu.Unlock()
	go p.watch(run, end)
	go p.diary.watch(func() bool { return p.stale(run) || time.Now().After(end) }, p.howSpeakersDo)
	go func() {
		time.Sleep(time.Until(end) + 1500*time.Millisecond)
		p.op.Lock()
		defer p.op.Unlock()
		if !p.stale(run) {
			p.parkAll()
			p.setPhase("ready", "")
			p.preload(run, from)
		}
	}()
}

// comeback paces the attempts to bring one speaker in again.
type comeback struct {
	tries int
	next  time.Time
	taken bool // something else plays to it, so it is not ours to take back forever
}

func (c *comeback) due() bool {
	return !time.Now().Before(c.next) && !(c.taken && c.tries >= 4)
}

func (c *comeback) tried() {
	c.tries++
	c.next = time.Now().Add(time.Duration(min(30, 3<<min(c.tries, 4))) * time.Second)
}

// watch looks after a playing show. Speakers that drop out or run dry come in again where
// the others are by then, and so do speakers whose part was changed: they hold the song
// already, so a new level or track has to be sent anew.
func (p *Player) watch(run int, end time.Time) {
	back := map[string]*comeback{}
	changed := map[string]string{}
	var knocking []string // those being brought in now
	var done chan struct{}
	room := 4 // how many may knock at once
	for time.Now().Before(end.Add(-6*time.Second)) && !p.stale(run) {
		time.Sleep(400 * time.Millisecond)
		if done != nil {
			select {
			case <-done:
				done = nil
				well := 0
				for _, id := range knocking {
					if back[id] != nil {
						back[id].tried()
					}
					p.mu.Lock()
					if s := p.sessions[id]; s != nil && s.alive() {
						well++
					}
					p.mu.Unlock()
				}
				if well < len(knocking) {
					room = 2
				} else if well > 0 {
					room = min(32, room*2)
				}
				knocking = nil
			default:
			}
		}
		var lost []string
		var redo []*session
		quiet, well, tight := 0, 0, 0
		on := map[string]bool{}
		members := p.members()
		for _, id := range members {
			on[id] = true
			p.mu.Lock()
			s := p.sessions[id]
			_, known := p.disc.get(id)
			p.mu.Unlock()
			if s != nil && s.clogged() {
				p.unclog(s)
				s, room = nil, 2
			}
			if s == nil || !s.alive() {
				if known {
					quiet++
				}
				c := back[id]
				if c == nil {
					c = &comeback{}
					back[id] = c
				}
				if s != nil {
					s.mu.Lock()
					c.taken = s.errCode == "taken"
					s.mu.Unlock()
				}
				if known && c.due() && time.Until(end) > 12*time.Second {
					lost = append(lost, id)
				}
				continue
			}
			if c := back[id]; c != nil && c.tries > 0 && time.Since(c.next) > time.Minute {
				delete(back, id) // it has been well for a while
			}
			part := p.partSig(id)
			if part == "" {
				p.updateMeta(s) // live: a new part glows in its own colours at once
			}
			s.mu.Lock()
			missed := s.rejoin
			differs := part != "" && s.loadSig != part && strings.HasPrefix(s.kind, "buffered")
			switch {
			case !s.dry.IsZero():
				quiet++
				tight++
			case s.started != 0 && s.queued > 16<<10 && s.reserve() < 1500:
				tight++
			default:
				well++
			}
			s.mu.Unlock()
			switch {
			case missed:
				redo = append(redo, s)
				delete(changed, id)
			case !differs:
				delete(changed, id)
			case changed[id] == part: // settled for a moment, not a slider on the move
				redo = append(redo, s)
				delete(changed, id)
			default:
				changed[id] = part
			}
		}
		p.sayQuiet(run, quiet, len(members))
		if done != nil {
			continue
		}
		p.mu.Lock()
		var idle []*session
		for id, s := range p.sessions {
			s.mu.Lock()
			if !on[id] && !s.gone && s.used {
				idle = append(idle, s)
			}
			s.mu.Unlock()
		}
		p.mu.Unlock()
		if tight*3 > well {
			lost = nil // the network has its hands full with those that are there
		}
		// Those that failed least go first.
		sort.SliceStable(lost, func(i, j int) bool { return back[lost[i]].tries < back[lost[j]].tries })
		lost = lost[:min(len(lost), room)]
		if len(lost)+len(redo)+len(idle) == 0 {
			continue
		}
		knocking, done = lost, make(chan struct{})
		go func(lost []string, done chan struct{}) {
			defer close(done)
			p.op.Lock()
			defer p.op.Unlock()
			if p.stale(run) {
				return
			}
			var wg sync.WaitGroup
			for _, s := range idle {
				wg.Add(1)
				go func() { defer wg.Done(); s.park() }()
			}
			for _, s := range redo {
				wg.Add(1)
				go func() { defer wg.Done(); p.updateMeta(s); p.join(run, s, end) }()
			}
			if len(lost) > 0 {
				ss, _ := p.connect(run, lost, again)
				for _, s := range ss {
					wg.Add(1)
					go func() { defer wg.Done(); p.join(run, s, end) }()
				}
			}
			wg.Wait()
		}(lost, done)
	}
}

// unclog lets go of a speaker the network cannot keep fed. It gets a new connection
// without the backlog.
func (p *Player) unclog(s *session) {
	s.mu.Lock()
	log.Printf("%s ran dry: the network is %.0f s behind, %d KB still waiting, last answer after %d ms", s.sp.Name, -float64(s.reserve())/1000, s.queued>>10, s.answerMS)
	s.mu.Unlock()
	p.mu.Lock()
	if p.sessions[s.sp.ID] == s {
		delete(p.sessions, s.sp.ID)
	}
	p.failed[s.sp.ID] = "The network could not keep up. It comes back by itself."
	p.keepLog(s, "ran dry")
	p.mu.Unlock()
	s.abort()
}

// keepLog keeps what the engine said about a speaker. p.mu is held.
func (p *Player) keepLog(s *session, why string) {
	s.mu.Lock()
	p.lastLog[s.sp.ID] = fmt.Sprintf("%s (%s, %s), %s", s.sp.Name, s.sp.KindName, s.sp.IP, why) + "\n" + strings.Join(s.log, "\n")
	s.mu.Unlock()
}

const quietNote = "The network cannot keep up"

// sayQuiet tells on the page when several speakers are quiet at once.
func (p *Player) sayQuiet(run, quiet, of int) {
	msg := ""
	if quiet >= 3 || quiet*3 >= of && quiet > 1 || quiet == of && of > 0 {
		msg = fmt.Sprintf("%s: %d of %d speakers are quiet. They come back by themselves.", quietNote, quiet, of)
		if p.diary.macIsSlow() {
			msg += " The slow part is between this Mac and the router."
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.run == run && p.phase == "playing" && (msg != "" || strings.HasPrefix(p.message, quietNote)) {
		p.message = msg
	}
}

// howSpeakersDo is the speakers' line for the network diary.
func (p *Player) howSpeakersDo() string {
	ids := p.members()
	p.mu.Lock()
	defer p.mu.Unlock()
	type one struct {
		name string
		ms   int64
	}
	var all []one
	var off []string // in shows: how far each one is out of step
	quiet := 0
	for _, id := range ids {
		s := p.sessions[id]
		if s == nil {
			quiet++
			continue
		}
		s.mu.Lock()
		if s.gone || !s.dry.IsZero() {
			quiet++
		}
		all = append(all, one{s.sp.Name, s.answerMS})
		if ms, ok := s.astray(time.Now()); ok && p.what == "show" {
			off = append(off, fmt.Sprintf("%s %.0f", s.sp.Name, ms))
		}
		s.mu.Unlock()
	}
	if len(all) == 0 {
		return "no speaker connected"
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ms > all[j].ms })
	out := fmt.Sprintf("speakers answer in %d ms (median), slowest", all[len(all)/2].ms)
	for i, o := range all[:min(3, len(all))] {
		if i > 0 {
			out += ","
		}
		out += fmt.Sprintf(" %s %d", o.name, o.ms)
	}
	if quiet > 0 {
		out += fmt.Sprintf("; %d of %d quiet", quiet, len(ids))
	}
	if len(off) > 0 {
		out += "; ms behind: " + strings.Join(off, ", ")
	}
	return out
}

// join starts one speaker in the middle of the show, in step with the rest.
func (p *Player) join(run int, s *session, end time.Time) {
	if !p.tune(run, s) {
		if !p.stale(run) {
			p.drop(s, "It dropped out and its clock did not come back.")
		}
		return
	}
	lead := 2500 * time.Millisecond
	if s.deep() { // time to load a few seconds before it sounds
		s.mu.Lock()
		lead = time.Duration(3000+min(5000, 3*s.answerMS)) * time.Millisecond
		s.mu.Unlock()
	}
	s.update(func() { s.starting = true })
	defer s.update(func() { s.starting = false })
	for range 3 {
		s.mu.Lock()
		used := s.used
		s.mu.Unlock()
		if used && !s.flush() {
			break
		}
		target := time.Now().Add(lead).UnixMilli()
		p.mu.Lock()
		at := p.from + float64(target+preRoll*1000/rate-p.startMS)/1000
		p.mu.Unlock()
		if p.stale(run) || time.UnixMilli(target).After(end) {
			break
		}
		part := p.partSig(s.sp.ID)
		s.feed(p.sourceAt(at).part(s.sp.ID))
		s.update(func() { s.loadSig, s.loadFrom, s.rejoin = part, at, false })
		if !s.wait(4*time.Second, func() bool { return s.audio }) {
			break
		}
		got, err := s.start(target)
		if err != nil {
			break
		}
		if got <= target+2 {
			if p.stale(run) {
				break
			}
			log.Printf("%s joins at %.1f s", s.sp.Name, at)
			return
		}
		lead += time.Duration(got-target)*time.Millisecond + time.Second
	}
	if p.stale(run) {
		s.park()
		return
	}
	p.drop(s, "It dropped out and could not join again.")
}

func (p *Player) afterFailure(err error) {
	if err == errStopped {
		p.settle()
		return
	}
	log.Print(err)
	p.parkAll()
	p.setPhase("idle", "Could not start: "+err.Error()+".")
}

// settle sets the resting phase after an interrupted run.
func (p *Player) settle() {
	p.parkAll()
	p.mu.Lock()
	n := len(p.sessions)
	p.mu.Unlock()
	if n > 0 {
		p.setPhase("ready", "")
	} else {
		p.setPhase("idle", "")
	}
}

// releaseOthers disconnects speakers that are no longer part of the show.
func (p *Player) releaseOthers(ids []string) {
	keep := map[string]bool{}
	for _, id := range ids {
		keep[id] = true
	}
	p.mu.Lock()
	var out []*session
	for id, s := range p.sessions {
		if !keep[id] {
			out = append(out, s)
			delete(p.sessions, id)
		}
	}
	p.mu.Unlock()
	for _, s := range out {
		go s.close()
	}
}

func (p *Player) parkAll() {
	p.mu.Lock()
	ss := make([]*session, 0, len(p.sessions))
	for _, s := range p.sessions {
		ss = append(ss, s)
	}
	p.mu.Unlock()
	var wg sync.WaitGroup
	for _, s := range ss {
		s.mu.Lock()
		busy := s.used && !s.gone && !s.held // what is only loaded makes no sound
		stuck := busy && !s.dry.IsZero()
		s.mu.Unlock()
		if stuck {
			p.unclog(s)
			continue
		}
		if !busy {
			continue
		}
		wg.Add(1)
		go func() { defer wg.Done(); s.park() }()
	}
	wg.Wait()
}

// Connect readies the speakers without playing, so the next Play starts quickly.
func (p *Player) Connect() {
	run := p.begin()
	p.op.Lock()
	defer p.op.Unlock()
	if p.stale(run) {
		return
	}
	p.live.stop()
	ids := p.members()
	if len(ids) == 0 {
		p.setPhase("idle", "Give at least one speaker a track first.")
		return
	}
	p.setPhase("connecting", fmt.Sprintf("Connecting to %d speakers…", len(ids)))
	p.connect(run, ids, firmly)
	p.releaseOthers(ids)
	p.settle()
	p.mu.Lock()
	from := p.from
	p.mu.Unlock()
	p.preload(run, from)
}

// Stop silences everything and keeps the connections for the next take.
func (p *Player) Stop() {
	run := p.begin()
	// Silence first: this does not wait for a start that is still being arranged.
	p.parkAll()
	p.op.Lock()
	defer p.op.Unlock()
	p.live.stop()
	p.settle()
	p.mu.Lock()
	from, show := p.from, p.what == "show"
	p.mu.Unlock()
	if show {
		p.preload(run, from)
	}
}

// Release lets every speaker go.
func (p *Player) Release() {
	p.begin()
	p.op.Lock()
	defer p.op.Unlock()
	p.closeAll()
	p.setPhase("idle", "")
}

func (p *Player) closeAll() {
	p.live.stop()
	p.mu.Lock()
	ss := p.sessions
	p.sessions = map[string]*session{}
	p.mu.Unlock()
	var wg sync.WaitGroup
	for _, s := range ss {
		wg.Add(1)
		go func() { defer wg.Done(); s.close() }()
	}
	wg.Wait()
	p.clock.stop()
}

// SyncCheck plays the same clicks on every speaker of the show, once a second. With
// lights it makes no sound, and the minis glow up every two seconds instead.
func (p *Player) SyncCheck(lights bool) {
	run := p.begin()
	p.op.Lock()
	defer p.op.Unlock()
	if p.stale(run) {
		return
	}
	p.live.stop()
	ids := p.members()
	if len(ids) == 0 {
		p.setPhase("idle", "Give at least one speaker a track first.")
		return
	}
	p.mu.Lock()
	p.what = "sync"
	if lights {
		p.what = "lights"
	}
	p.mu.Unlock()
	p.setPhase("connecting", fmt.Sprintf("Connecting to %d speakers…", len(ids)))
	ss, cold := p.connect(run, ids, usual)
	if p.stale(run) {
		p.settle()
		return
	}
	if lights {
		p.mu.Lock()
		off := p.show != nil && p.show.Glow == glowOff
		p.mu.Unlock()
		if off || !slices.ContainsFunc(ss, func(s *session) bool { return s.sp.follows() }) {
			p.settle()
			p.mu.Lock()
			p.message = "The light check needs a HomePod mini with software 27.2 or newer, outside a stereo pair."
			if off {
				p.message = "Glow is off. Choose a colour in the Glow menu first."
			}
			p.mu.Unlock()
			return
		}
	}
	click := clickPCM()
	const total = 20 * rate
	t, err := p.launch(ss, cold, run, feed{ms: total*1000/rate + 500, src: func(id string, _ <-chan struct{}) func(int64, []byte) bool {
		shift := int64(preRoll) + p.trimFrames(id)
		light, silence := p.drive(id), make([]float64, 1024)
		return func(n int64, b []byte) bool {
			if lights && light != nil {
				up := 0.0
				if k := n - shift; k >= 0 && k < total && k%(2*rate) < rate*7/10 {
					up = 1
				}
				light.tones(b, 0, silence, 0.4*up, 0.09*up)
				return n < total+4*rate
			}
			for i := 0; i < len(b)/4; i++ {
				k := n + int64(i) - shift
				var v int16
				if k >= 0 && k < total && !lights {
					if m := k % rate; m < int64(len(click)) {
						v = click[m]
					}
				}
				put(b, i, v)
			}
			return n < total+4*rate
		}
	}})
	if err != nil {
		p.afterFailure(err)
		return
	}
	p.mu.Lock()
	p.startMS, p.phase, p.message = t+500, "playing", "Clicking once a second on every speaker."
	if lights {
		p.message = "Every HomePod mini should light up every two seconds, without a sound."
	}
	p.mu.Unlock()
	go p.finishAfter(run, time.UnixMilli(t).Add(21500*time.Millisecond))
}

func (p *Player) finishAfter(run int, end time.Time) {
	time.Sleep(time.Until(end))
	p.op.Lock()
	defer p.op.Unlock()
	if !p.stale(run) {
		p.settle()
	}
}

// Identify makes one speaker say its own name.
func (p *Player) Identify(id string) {
	p.callOne(p.begin(), id, "identify", func(name string) ([]int16, string) {
		return append(chimePCM(), p.speak(name)...), name + " is speaking."
	})
}

// Tone plays the test tone on one speaker. It never interrupts music: only another tone.
func (p *Player) Tone(id string) error {
	run, err := p.claimTone()
	if err != nil {
		return err
	}
	go func() {
		p.callOne(run, id, "tone", func(name string) ([]int16, string) {
			return tonePCM(), name + " plays the test tone."
		})
		p.mu.Lock()
		if p.run == run && p.what == "tone" {
			p.what = ""
		}
		p.mu.Unlock()
	}()
	return nil
}

// claimTone begins a run for a test tone, unless something else is going on. Looking and
// beginning happen under one lock, so a start in between is not cut off.
func (p *Player) claimTone() (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.phase != "idle" && p.phase != "ready" && p.what != "tone" {
		return 0, errors.New("Something is playing. Press Stop first, then click a speaker for its test tone.")
	}
	p.run++
	p.startMS, p.what = 0, "tone"
	return p.run, nil
}

// callOne plays one short sound on one speaker and lets go of it if the show does not need it.
func (p *Player) callOne(run int, id, what string, sound func(name string) (pcm []int16, msg string)) {
	p.op.Lock()
	defer p.op.Unlock()
	if p.stale(run) {
		return
	}
	p.live.stop()
	sp, ok := p.disc.get(id)
	if !ok {
		p.fail(id, "Not found on the network.")
		return
	}
	p.mu.Lock()
	p.what = what
	p.mu.Unlock()
	p.setPhase("connecting", "Calling "+sp.Name+"…")
	pcm, msg := sound(sp.Name)
	if err := p.sayOne(run, sp, pcm, msg); err != nil {
		p.afterFailure(err)
		return
	}
	p.mu.Lock()
	s := p.sessions[id]
	inShow := p.show != nil && p.show.Cast[id] != nil && len(p.show.Cast[id].Tracks) > 0
	if !inShow {
		delete(p.sessions, id)
	}
	p.mu.Unlock()
	if !inShow && s != nil {
		s.close()
	}
	p.settle()
}

// sayOne plays a short sound on one speaker and returns when it is over.
func (p *Player) sayOne(run int, sp Speaker, pcm []int16, msg string) error {
	ss, cold := p.connect(run, []string{sp.ID}, firmly)
	if p.stale(run) {
		return errStopped
	}
	if len(ss) == 0 {
		p.mu.Lock()
		defer p.mu.Unlock()
		return fmt.Errorf("%s did not connect", sp.Name)
	}
	t, err := p.launch(ss, cold, run, feed{ms: int64(len(pcm)) * 1000 / rate, src: func(string, <-chan struct{}) func(int64, []byte) bool {
		return func(n int64, b []byte) bool {
			for i := 0; i < len(b)/4; i++ {
				var v int16
				if k := n + int64(i) - preRoll; k >= 0 && k < int64(len(pcm)) {
					v = pcm[k]
				}
				put(b, i, v)
			}
			return n < int64(len(pcm))+3*rate
		}
	}})
	if err != nil {
		return err
	}
	p.setPhase("playing", msg)
	end := time.UnixMilli(t).Add(time.Duration(len(pcm)+preRoll) * time.Second / rate).Add(400 * time.Millisecond)
	for time.Now().Before(end) && !p.stale(run) {
		time.Sleep(50 * time.Millisecond)
	}
	return nil
}

// SoundTest calls one speaker in every way Chordus knows. Each attempt beeps and
// says its number, so whoever listens can tell which ones make a sound.
func (p *Player) SoundTest(id string) {
	run := p.begin()
	p.op.Lock()
	defer p.op.Unlock()
	if p.stale(run) {
		return
	}
	p.live.stop()
	sp, ok := p.disc.get(id)
	if !ok {
		p.fail(id, "Not found on the network.")
		return
	}
	hang := func() {
		p.mu.Lock()
		s := p.sessions[id]
		delete(p.sessions, id)
		if s != nil && p.tryMode != "" {
			s.mu.Lock()
			p.lastLog["test "+s.mode] = fmt.Sprintf("Sound test of %s (%s), %s", sp.Name, sp.IP, s.mode) + "\n" + strings.Join(s.log, "\n")
			s.mu.Unlock()
		}
		p.mu.Unlock()
		if s != nil {
			s.close()
		}
	}
	p.mu.Lock()
	p.what = "test"
	p.mu.Unlock()
	defer func() {
		hang()
		p.mu.Lock()
		p.tryMode = ""
		delete(p.failed, id)
		p.mu.Unlock()
		p.settle()
	}()
	words := []string{"one", "two", "three", "four"}
	for i, m := range testModes {
		hang()
		p.mu.Lock()
		p.tryMode = m
		p.mu.Unlock()
		p.setPhase("connecting", fmt.Sprintf("Sound test: %s, connecting for number %d of %d…", sp.Name, i+1, len(testModes)))
		pcm := append(countPCM(i+1), p.speak("Number "+words[i])...)
		err := p.sayOne(run, sp, pcm, fmt.Sprintf("Sound test: %s should be saying number %d of %d now.", sp.Name, i+1, len(testModes)))
		if p.stale(run) {
			return
		}
		if err != nil {
			log.Printf("sound test %s, %s: %v", sp.Name, m, err)
		}
	}
}

// SetMode keeps the way of playing that was heard, for this speaker or for every HomePod.
func (p *Player) SetMode(id, mode string, all bool) {
	list := []Speaker{}
	if sp, ok := p.disc.get(id); ok {
		list = append(list, sp)
		if all && sp.isHomePod() {
			for _, o := range p.disc.list() {
				if o.isHomePod() && o.ID != id {
					list = append(list, o)
				}
			}
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, sp := range list {
		m := mode
		if modeFor(sp, "") == mode {
			m = "" // what Chordus does anyway
		}
		p.pref(sp).Mode = m
	}
	if p.savePrefs != nil {
		p.savePrefs()
	}
}

func (p *Player) speak(text string) []int16 {
	if runtime.GOOS != "darwin" {
		return nil
	}
	f := filepath.Join(p.tmp, "say.wav")
	if exec.Command("/usr/bin/say", "-o", f, "--file-format=WAVE", "--data-format=LEI16@44100", text).Run() != nil {
		return nil
	}
	pcm, err := readWAV(f)
	if err != nil {
		return nil
	}
	return pcm
}
