package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Live is what this Mac plays right now, taken apart. A helper process listens to the
// Mac, splits the sound on the graphics chip and hands the stems over in blocks. Every
// sample has a number; sample n was heard at origin + n/44100 seconds, and the speakers
// play it `delay` later.
type Live struct {
	helper []string // command line, empty when the splitter is not installed

	mu      sync.Mutex
	changed chan struct{}
	cmd     *exec.Cmd
	in      io.WriteCloser
	stems   []string // pieces that add up to the whole mix
	index   map[string]int
	ring    [][]float32
	end     int64 // stems are in up to this sample
	origin  float64
	st      liveStatus
	err     string
	missed  int64 // blocks that had to be left out because their stems came too late
	log     []string
	levels  [][]float32          // per stem, one value for every tenth of a second, a ring too
	arrive  func(from, to int64) // called when stems are in, before anybody can take them
	tmp     []float32            // room for blend, used with the lock held
}

type liveStatus struct {
	State   string   `json:"state"`             // off, loading, ready, error
	Text    string   `json:"text,omitempty"`    //
	Model   string   `json:"model,omitempty"`   // what does the splitting
	Level   string   `json:"level,omitempty"`   // how thoroughly: best, good or quick
	Need    float64  `json:"need,omitempty"`    // the shortest delay this Mac can keep up with
	Best    float64  `json:"best,omitempty"`    // the shortest one for the best splitting
	StepMS  float64  `json:"stepMs,omitempty"`  // time the chip takes for one step
	Busy    float64  `json:"busy,omitempty"`    // share of the time it is at work
	Latency float64  `json:"latency,omitempty"` // seconds until a sound is taken apart
	Skipped float64  `json:"skipped,omitempty"` // seconds left out because the model fell behind
	Hears   bool     `json:"hears"`             // there is sound coming in
	Hush    bool     `json:"hush,omitempty"`    // an app plays, yet only silence arrives
	Apps    []string `json:"apps,omitempty"`
}

const (
	liveRing    = 1 << 20 // samples kept per stem, 23.8 s
	levelStep   = rate / 10
	levelRing   = 400
	liveGuard   = 700 // ms before its moment that a block has to leave for the speaker
	minLiveWait = 3.0
	maxLiveWait = 20.0
	defLiveWait = 12.0
)

func newLive(helper []string) *Live {
	return &Live{helper: helper, changed: make(chan struct{}), st: liveStatus{State: "off"}}
}

// findHelper looks for the splitter inside the app, then next to it. An app that was
// moved to Applications, or that macOS runs from a hidden place after a download, has
// nothing next to it. The models are too big for the app: when they are not beside the
// splitter they are in the support folder.
func findHelper(exe, support string) []string {
	try := func(live string) []string {
		py, sc := filepath.Join(live, "python", "bin", "python3"), filepath.Join(live, "split", "live.py")
		if !isFile(sc) || !isFile(py) {
			return nil
		}
		cmd := []string{py, "-I", "-B", sc}
		if !isFile(filepath.Join(live, "model", "model.json")) {
			cmd = append(cmd, "--model", filepath.Join(support, "model"))
		}
		return cmd
	}
	dir := filepath.Dir(exe)
	if cmd := try(filepath.Join(filepath.Dir(dir), "Resources", "live")); cmd != nil {
		return cmd
	}
	for range 5 {
		if cmd := try(filepath.Join(dir, "live")); cmd != nil {
			return cmd
		}
		dir = filepath.Dir(dir)
	}
	return nil
}

func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// modelsMissing names the folder the helper expects its models in when they are not there.
func modelsMissing(helper []string) string {
	if i := slices.Index(helper, "--model"); i >= 0 && i+1 < len(helper) && !isFile(filepath.Join(helper[i+1], "model.json")) {
		return helper[i+1]
	}
	return ""
}

func (l *Live) update(f func()) {
	l.mu.Lock()
	f()
	close(l.changed)
	l.changed = make(chan struct{})
	l.mu.Unlock()
}

// start wakes the splitter up, if it sleeps, and returns at once.
func (l *Live) start(delay float64) error {
	l.mu.Lock()
	if l.cmd != nil {
		l.mu.Unlock()
		l.tell(map[string]any{"delay": delay})
		return nil
	}
	if len(l.helper) == 0 {
		l.mu.Unlock()
		return errors.New("the stem splitter is missing from this copy of Chordus")
	}
	if modelsMissing(l.helper) != "" {
		l.mu.Unlock()
		return errors.New("Live needs its stem models first. Press Download the stem models")
	}
	cmd := exec.Command(l.helper[0], append(append([]string{}, l.helper[1:]...), "--delay", fmt.Sprint(delay))...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	se, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		l.mu.Unlock()
		return err
	}
	l.cmd, l.in, l.err, l.missed, l.end = cmd, in, "", 0, 0
	l.st = liveStatus{State: "loading", Text: "Loading the stem models and timing this Mac…"}
	l.mu.Unlock()
	var rd sync.WaitGroup
	rd.Add(2)
	go func() { defer rd.Done(); l.readStems(out) }()
	go func() { defer rd.Done(); l.readStatus(se) }()
	go func() {
		rd.Wait()
		err := cmd.Wait()
		l.update(func() {
			if l.cmd != cmd {
				return
			}
			l.cmd = nil
			if l.st.State != "off" {
				if l.err == "" {
					l.err = fmt.Sprintf("the stem splitter stopped (%v)", err)
				}
				l.st = liveStatus{State: "error", Text: l.err}
			}
		})
	}()
	return nil
}

func (l *Live) tell(m map[string]any) {
	b, _ := json.Marshal(m)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.in != nil {
		l.in.Write(append(b, '\n'))
	}
}

// stop gives the Mac its sound back.
func (l *Live) stop() {
	var cmd *exec.Cmd
	var in io.WriteCloser
	l.update(func() {
		cmd, in = l.cmd, l.in
		l.st, l.in = liveStatus{State: "off"}, nil
	})
	if cmd == nil {
		return
	}
	if in != nil { // nil when somebody else is stopping it already
		in.Close()
	}
	if !l.wait(3*time.Second, nil, func() bool { return l.cmd != cmd }) {
		cmd.Process.Kill()
		l.wait(2*time.Second, nil, func() bool { return l.cmd != cmd })
	}
}

// wait blocks until cond holds, time is up, or stop closes. cond runs under the lock.
func (l *Live) wait(d time.Duration, stop <-chan struct{}, cond func() bool) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		l.mu.Lock()
		ok, ch := cond(), l.changed
		l.mu.Unlock()
		if ok {
			return true
		}
		select {
		case <-ch:
		case <-t.C:
			return false
		case <-stop:
			return false
		}
	}
}

func (l *Live) readStatus(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<16), 1<<20)
	for sc.Scan() {
		s := sc.Text()
		var m struct {
			Hello  []string    `json:"hello"`
			Origin float64     `json:"origin"`
			Error  string      `json:"error"`
			Status *liveStatus `json:"status"`
		}
		if !strings.HasPrefix(s, "{") || json.Unmarshal([]byte(s), &m) != nil {
			log.Print("splitter: " + s)
			l.note(s)
			continue
		}
		if m.Status == nil {
			l.note(s)
		}
		l.update(func() {
			switch {
			case m.Hello != nil:
				l.stems, l.origin, l.index = m.Hello, m.Origin, map[string]int{}
				l.ring, l.levels, l.end = make([][]float32, len(m.Hello)), make([][]float32, len(m.Hello)), 0
				for i, n := range m.Hello {
					l.index[n], l.ring[i], l.levels[i] = i, make([]float32, liveRing), make([]float32, levelRing)
				}
			case m.Error != "":
				l.err = m.Error
			case m.Status != nil && l.st.State != "off":
				l.st = *m.Status
			}
		})
	}
	io.Copy(io.Discard, r)
}

func (l *Live) note(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.log = append(l.log, time.Now().Format("15:04:05.000 ")+s); len(l.log) > 300 {
		l.log = l.log[100:]
	}
}

// readStems takes blocks: "CHOR", first sample number, stems, samples per stem, then
// the stems one after the other as 32-bit floats.
func (l *Live) readStems(r io.Reader) {
	br := bufio.NewReaderSize(r, 1<<20)
	var h [20]byte
	var raw []byte
	for {
		if _, err := io.ReadFull(br, h[:]); err != nil || string(h[:4]) != "CHOR" {
			break
		}
		le := binary.LittleEndian
		at, k, n := int64(le.Uint64(h[4:])), int(le.Uint32(h[12:])), int(le.Uint32(h[16:]))
		if k > 256 || n > liveRing/2 {
			break
		}
		if len(raw) < k*n*4 {
			raw = make([]byte, k*n*4)
		}
		if _, err := io.ReadFull(br, raw[:k*n*4]); err != nil {
			break
		}
		l.mu.Lock()
		from, end := l.end, max(l.end, at+int64(n))
		if k == len(l.ring) {
			for i := from; i < at; i++ { // a hole: the model fell behind here
				for s := range l.ring {
					l.ring[s][i%liveRing] = 0
				}
			}
			for s := range l.ring {
				row, ring := raw[s*n*4:], l.ring[s]
				for i := 0; i < n; i++ {
					ring[(at+int64(i))%liveRing] = math.Float32frombits(le.Uint32(row[i*4:]))
				}
			}
			for t := from / levelStep; (t+1)*levelStep <= end; t++ {
				for s := range l.ring {
					var sum float64
					for i := t * levelStep; i < (t+1)*levelStep; i += 3 {
						v := float64(l.ring[s][i%liveRing])
						sum += v * v
					}
					l.levels[s][t%levelRing] = float32(math.Sqrt(sum / (levelStep / 3)))
				}
			}
		}
		ok := k == len(l.ring)
		l.mu.Unlock()
		if !ok {
			continue
		}
		if l.arrive != nil {
			l.arrive(from, end)
		}
		l.update(func() { l.end = end })
	}
	io.Copy(io.Discard, r)
}

// ---- who gets what ----------------------------------------------------------

type liveStem struct{ id, parent, name, color, role, desc string }

const restID = "else"

// The stems Chordus offers. A stem with a parent is part of that parent's sound.
var liveStems = []liveStem{
	{"vocal", "", "Vocals", "#ff6b5b", "voice", "Every voice, minus lead and backing when they have a speaker of their own."},
	{"lead-vocal", "vocal", "Lead vocal", "#ff4b3a", "voice", ""},
	{"back-vocal", "vocal", "Backing vocals", "#ff9d8a", "voice", ""},
	{"drums", "", "Drums", "#f2b84b", "voice", "The whole kit, minus the parts that have a speaker of their own."},
	{"kick", "drums", "Kick", "#d98a1f", "bass", ""},
	{"snare", "drums", "Snare", "#f7cf6e", "voice", ""},
	{"hh", "drums", "Hi-hat", "#fbe3a2", "voice", ""},
	{"toms", "drums", "Toms", "#c9762b", "bass", ""},
	{"percussion", "", "Percussion", "#c8a165", "voice", "Shakers, congas, tambourine."},
	{"bass", "", "Bass", "#4a7fd6", "bass", "Bass guitar, double bass and synth bass."},
	{"guitar", "", "Guitars", "#6fcf97", "voice", "All guitars, minus the ones that have a speaker of their own."},
	{"electric-guitar", "guitar", "Electric guitar", "#3fb37a", "voice", ""},
	{"acoustic-guitar", "guitar", "Acoustic guitar", "#a5dfb4", "voice", ""},
	{"keys", "", "Keys", "#8f7bea", "voice", "Everything with keys, minus the parts that have a speaker of their own."},
	{"piano", "keys", "Piano", "#b5a6f5", "voice", ""},
	{"organ", "keys", "Organ", "#6f58d6", "voice", ""},
	{"synth", "", "Synth", "#d67bd6", "voice", "What is clearly synthetic and not bass or keys."},
	{"bowed_strings", "", "Strings", "#e08fb0", "voice", "Violins, cellos and the like."},
	{"brass", "", "Brass", "#e8c14f", "voice", ""},
	{"saxophone", "", "Saxophone", "#d9a24f", "voice", ""},
	{"woodwind", "", "Woodwinds", "#7fc8c8", "voice", ""},
	{restID, "", "Everything else", "#a9adb2", "effect", "Whatever has no speaker of its own, so that nothing gets lost."},
}

func liveShow(file string) (*Show, error) {
	sh := &Show{Name: "Live", Live: true, Cast: map[string]*Cast{}, dir: filepath.Dir(file), file: file}
	if b, err := os.ReadFile(file); err == nil {
		if err := json.Unmarshal(b, sh); err != nil {
			return nil, fmt.Errorf("live.json: %w", err)
		}
	}
	sh.Live = true
	if sh.Cast == nil {
		sh.Cast = map[string]*Cast{}
	}
	if sh.Delay < minLiveWait || sh.Delay > maxLiveWait {
		sh.Delay = defLiveWait
	}
	old := map[string]*Track{}
	for _, t := range sh.Tracks {
		old[t.ID] = t
	}
	sh.Tracks = nil
	for _, s := range liveStems {
		t := &Track{ID: s.id, Name: s.name, Desc: s.desc, Color: s.color, Role: s.role, Parent: s.parent}
		if t.Desc == "" && s.parent != "" {
			for _, p := range liveStems {
				if p.id == s.parent {
					t.Desc = "Part of " + p.name + "."
				}
			}
		}
		if o := old[s.id]; o != nil {
			t.GainDB, t.Mute = o.GainDB, o.Mute
		}
		sh.Tracks = append(sh.Tracks, t)
	}
	return sh, nil
}

// The splitter hands over pieces that add up to the whole mix and never overlap: every
// part on its own, what is left of a stem beside its parts, and what is left of the mix.
//
// stands lists the pieces a stem stands for: itself, those of its parts that no speaker
// has, and for Everything else all the stems no speaker has. So nothing plays twice and
// nothing gets lost, whatever is assigned. A muted stem is nowhere.
//
// The level and the mute of a group count for its parts too, wherever they play.
func (sh *Show) stands(t *Track, has func(id string) bool) []*Track {
	out := []*Track{t}
	free := func(parent string) {
		for _, k := range sh.Tracks {
			if k.Parent == parent && !k.Mute && !has(k.ID) {
				out = append(out, k)
			}
		}
	}
	if t.ID != restID {
		free(t.ID)
		return out
	}
	for _, k := range sh.Tracks {
		if k.Parent == "" && k.ID != restID && !k.Mute && !has(k.ID) {
			out = append(out, k)
			free(k.ID)
		}
	}
	return out
}

func (sh *Show) muted(t *Track) bool {
	up := sh.track(t.Parent)
	return t.Mute || up != nil && up.Mute
}

func (sh *Show) gain(t *Track) float64 {
	if up := sh.track(t.Parent); up != nil {
		return dbGain(t.GainDB + up.GainDB)
	}
	return dbGain(t.GainDB)
}

// weights says how much of every piece one speaker gets.
func (sh *Show) weights(id string) map[string]float64 {
	w := map[string]float64{}
	c := sh.Cast[id]
	if c == nil {
		return w
	}
	mine, all := sh.sharingFor(id), sh.sharing()
	has := func(t string) bool { return all[t] > 0 }
	if c.LFE > 0 { // underneath the others: only what it plays already is not added again
		has = func(t string) bool { return slices.Contains(c.Tracks, t) }
	}
	for _, t := range c.Tracks {
		tr := sh.track(t)
		if tr == nil || sh.muted(tr) {
			continue
		}
		g := 1.0
		if n := mine[t]; n > 1 {
			g /= math.Sqrt(float64(n))
		}
		if t == restID {
			g *= dbGain(tr.GainDB)
		}
		for _, k := range sh.stands(tr, has) {
			if k.ID == restID {
				w[k.ID] += g
			} else {
				w[k.ID] += g * sh.gain(k)
			}
		}
	}
	return w
}

// liveSource feeds each speaker its stems from `from` seconds on the live timeline.
// Assignments, levels and mutes are read as the audio goes out.
func (p *Player) liveSource(from float64) source {
	at := int64(math.Round(from * rate))
	return func(id string, stop <-chan struct{}) func(int64, []byte) bool {
		l, shift := p.live, int64(preRoll)+p.trimFrames(id)
		var f follow
		var old map[string]float64
		mix, ahead := make([]float64, 1024), make([]float64, 1024)
		light := p.drive(id)
		turn := newTurns(int(p.seats.Add(1)))
		gain, open := 1.0, false
		var low lowEnd // for speakers with the LFE filter
		lfe, was := -1, make([]float64, 1024)
		return func(n int64, b []byte) bool {
			p.mu.Lock()
			sh, s := p.show, p.sessions[id]
			due, react, on := float64(p.startMS), 0.0, sh != nil && sh.Live && len(p.score) > 0
			if on {
				react = sh.reaction()
			}
			p.mu.Unlock()
			if !on {
				return false
			}
			c := at + n - shift
			for i := range mix {
				mix[i] = 0
			}
			if n+1024 <= shift { // nothing before the start, for the quickest possible one
				for i := range b {
					b[i] = 0
				}
				return true
			}
			late, ok := 0.0, false
			if s != nil {
				late, ok = s.lateness()
			}
			hurried := f.far
			a, z := f.step(late*rate/1e6, ok)
			if f.far && !hurried {
				how := "easing"
				if a-z > followFast {
					how = "putting"
				}
				log.Printf("%s is %.0f ms off; %s it back into step", s.sp.Name, math.Abs(late/1000-float64(a)*1000/rate), how)
			}
			need := c + 1024 + max(a, z) + 2
			if lfe > 0 {
				need += lfeReach
			}
			leave := time.UnixMilli(int64(due + float64(c)*1000/rate - liveGuard))
			// Who plays what in these stems may only be decided when they are here.
			asked := time.Now()
			have := l.wait(time.Until(leave), stop, func() bool { return l.end >= need+1024 })
			if have {
				now := time.Now()
				pause(turn.next(now, leave.Sub(now)+liveGuard*time.Millisecond, now.Sub(asked) > 20*time.Millisecond), stop)
			}
			w, hz := p.role(id, c+1024)
			if hz > 0 && lfe <= 0 {
				need += lfeReach
				have = l.wait(time.Until(leave), stop, func() bool { return l.end >= need+1024 })
			}
			select {
			case <-stop:
				return false
			default:
			}
			if lfe < 0 {
				lfe = hz
			}
			// What comes too late is left out, softly; the timeline never moves.
			l.mu.Lock()
			some := l.end >= need
			if some {
				// part is this speaker's sound with the filter at hz, its weights going from
				// one set to the other over the length of a block.
				part := func(out []float64, hz int, from, to map[string]float64) {
					if hz == 0 {
						l.blend(out, c, a, z, from, to)
						return
					}
					low.block(out, c, hz, func(dst []float64, at int64) {
						clear(dst)
						if len(dst) == len(out) {
							l.blend(dst, at, a, z, from, to)
						} else {
							l.blend(dst, at, a, a, to, to)
						}
					})
				}
				if (hz > 0) == (lfe > 0) {
					part(mix, hz, old, w)
				} else { // the filter comes in, or goes, over the length of this block
					clear(was)
					part(was, lfe, old, old)
					low = lowEnd{}
					part(mix, hz, w, w)
					glide(mix, was)
				}
				lfe = hz
				if light != nil { // as far ahead as the splitter is
					clear(ahead)
					l.blend(ahead, c+min(glowLead, l.end-need), a, z, old, w)
				}
			} else {
				l.missed++
			}
			l.mu.Unlock()
			old = w
			for i := range mix {
				x := float64(i) / 1024
				if !open {
					mix[i] *= x
				}
				if !have {
					mix[i] *= 1 - x
				}
			}
			open = have
			// Never louder than the format allows: down at once, up again within a second.
			top := 0.0
			for _, v := range mix {
				top = max(top, math.Abs(v))
			}
			g := min(1, gain+0.03)
			if top*g > 0.98 {
				g = 0.98 / top
			}
			for i, v := range mix {
				if n+int64(i) < shift {
					v = 0
				}
				k := gain + (g-gain)*min(1, float64(i)/256)
				mix[i] = v * k * 32767
				ahead[i] *= k * 32767
				if light == nil {
					put(b, i, clip(mix[i]))
				}
			}
			if light != nil {
				if !some {
					clear(ahead)
				}
				light.write(b, mix, ahead, react)
			}
			gain = g
			return true
		}
	}
}

// blend adds up the weighted stems from sample c on. Weights glide from old to new, and
// the shift from a to z, over the block. Call with the lock held.
func (l *Live) blend(out []float64, c, a, z int64, old, w map[string]float64) {
	if old == nil {
		old = w
	}
	first, more := min(a, z), max(a-z, z-a) // moving from a to z takes in a few samples more
	if n := len(out) + int(more) + 1; len(l.tmp) < n {
		l.tmp = make([]float32, n)
	}
	v := l.tmp[:len(out)+int(more)+1]
	add := func(id string, from, to float64) {
		i, ok := l.index[id]
		if !ok || (from == 0 && to == 0) {
			return
		}
		l.piece(v, i, c+first)
		if a == z && from == to { // nearly always
			for k := range out {
				out[k] += float64(v[k]) * from
			}
			return
		}
		for k := range out {
			x := float64(k) / float64(len(out))
			u := float64(v[k])
			if more > followFast { // a jump: from one place to the other
				u = float64(v[k+int(a-first)])*(1-x) + float64(v[k+int(z-first)])*x
			} else if a != z { // read a little faster or slower, between the samples
				at := float64(k) + float64(a-first) + float64(z-a)*x
				n := int(at)
				p := at - float64(n)
				u = float64(v[n])*(1-p) + float64(v[n+1])*p
			}
			out[k] += u * (from + (to-from)*x)
		}
	}
	for id, g := range w {
		add(id, old[id], g)
	}
	for id, g := range old {
		if _, ok := w[id]; !ok {
			add(id, g, 0)
		}
	}
}

// piece copies stem i from sample n on, silence where there is nothing (any more, or yet).
// Call with the lock held.
func (l *Live) piece(dst []float32, i int, n int64) {
	clear(dst)
	from, to := max(n, 0, l.end-liveRing+1), min(n+int64(len(dst)), l.end)
	for from < to {
		m := copy(dst[from-n:to-n], l.ring[i][from%liveRing:])
		from += int64(m)
	}
}

// trackLevels returns every track's loudness for tenths first..first+n of the live
// timeline, the way it is played: with the parts no other speaker has.
func (l *Live) trackLevels(sh *Show, first, n int64) map[string][]float32 {
	shared := sh.sharing()
	has := func(t string) bool { return shared[t] > 0 }
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string][]float32{}
	last := l.end/levelStep - 1
	for _, t := range sh.Tracks {
		var in [][]float32
		for _, k := range sh.stands(t, has) {
			if i, ok := l.index[k.ID]; ok {
				in = append(in, l.levels[i])
			}
		}
		if in == nil {
			continue
		}
		row := make([]float32, 0, n)
		for k := first; k < first+n && k <= last; k++ {
			e := 0.0
			if k >= 0 && k > last-levelRing {
				for _, v := range in { // energies, close enough for a meter
					e += float64(v[k%levelRing]) * float64(v[k%levelRing])
				}
			}
			row = append(row, float32(math.Round(math.Sqrt(e)*2000)/2000))
		}
		out[t.ID] = row
	}
	return out
}

func (l *Live) status() (liveStatus, int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.st, l.missed
}

// ---- playing ----------------------------------------------------------------

// playLive connects whatever is missing and lets every speaker join the live timeline.
func (p *Player) playLive(run int) {
	ids := p.members()
	if len(ids) == 0 {
		p.setPhase("idle", "Give at least one speaker a stem first, or press Auto-cast.")
		return
	}
	p.mu.Lock()
	p.what, p.from = "live", 0
	delay := p.show.Delay
	p.newScore()
	p.mu.Unlock()
	p.setPhase("connecting", fmt.Sprintf("Connecting to %d speakers…", len(ids)))
	if err := p.live.start(delay); err != nil { // it loads while the speakers connect
		p.setPhase("idle", "Could not start: "+err.Error()+".")
		return
	}
	ss, _ := p.connect(run, ids, usual)
	p.releaseOthers(ids)
	quit := func(msg string) {
		p.live.stop()
		p.parkAll()
		if msg != "" {
			log.Print(msg)
			p.setPhase("idle", msg)
		} else {
			p.settle()
		}
	}
	if p.stale(run) {
		quit("")
		return
	}
	if len(ss) == 0 {
		quit("No speaker is ready to play.")
		return
	}
	for end := time.Now().Add(90 * time.Second); ; {
		st, _ := p.live.status()
		if st.State == "ready" {
			break
		}
		if st.State == "error" || st.State == "off" || time.Now().After(end) {
			if st.Text == "" {
				st.Text = "it took too long to load"
			}
			quit("The stem splitter did not start: " + strings.TrimSuffix(st.Text, ".") + ".")
			return
		}
		p.setPhase("starting", st.Text)
		time.Sleep(100 * time.Millisecond)
		if p.stale(run) {
			quit("")
			return
		}
	}
	// A slower Mac needs more time than was asked for.
	st, _ := p.live.status()
	if need := math.Ceil(2*st.Need) / 2; need > delay && need <= maxLiveWait {
		log.Printf("this Mac needs %.1f s to split, so the delay goes from %g to %g s", st.Need, delay, need)
		delay = need
		p.mu.Lock()
		if p.show != nil && p.show.Live {
			p.show.Delay = delay
			p.show.save()
		}
		p.mu.Unlock()
		p.live.tell(map[string]any{"delay": delay})
	}
	p.live.mu.Lock()
	origin := p.live.origin
	p.live.mu.Unlock()
	p.mu.Lock()
	p.startMS = int64(origin + delay*1000)
	p.mu.Unlock()
	p.setPhase("starting", "Lining up the speakers…")
	forever := time.Now().Add(1000 * time.Hour)
	var wg sync.WaitGroup
	for _, s := range ss {
		wg.Add(1)
		go func() { defer wg.Done(); p.updateMeta(s); p.join(run, s, forever) }()
	}
	wg.Wait()
	if p.stale(run) {
		quit("")
		return
	}
	// Whoever did not make it is brought in by watch, even if that is everybody.
	p.setPhase("playing", "")
	go p.watch(run, forever)
	go p.stagehand(run)
	go p.diary.watch(func() bool { return p.stale(run) }, p.howSpeakersDo)
	go p.guardLive(run)
}

// guardLive starts over when the splitter dies, a few times at most.
func (p *Player) guardLive(run int) {
	for !p.stale(run) {
		time.Sleep(500 * time.Millisecond)
		if st, _ := p.live.status(); st.State != "error" || p.stale(run) {
			continue
		}
		p.mu.Lock()
		again := time.Since(p.lastCrash) > 2*time.Minute
		p.lastCrash = time.Now()
		p.mu.Unlock()
		if again {
			log.Print("the splitter stopped; starting over")
			p.Play(0)
			return
		}
		st, _ := p.live.status()
		p.Stop()
		p.setPhase("idle", "The stem splitter keeps stopping: "+strings.TrimSuffix(st.Text, ".")+". The Connection log has the details.")
		return
	}
}

// liveCast hands the stems out: low sounds to the big speakers, one part per mini, and
// voices doubled when there are minis to spare.
func (sh *Show) liveCast(on []castSpeaker) {
	big, small := splitSpeakers(on)
	if len(on) == 0 {
		return
	}
	if len(big) > 3 { // the rest take parts like the minis do
		big, small = big[:3], append(append([]castSpeaker{}, big[3:]...), small...)
	}
	give := map[string][]string{}
	deal := func(to []castSpeaker, parts ...[]string) {
		for i, p := range parts {
			id := to[i%len(to)].id
			give[id] = append(give[id], p...)
		}
	}
	rest := []string{restID}
	switch len(big) {
	case 0:
	case 1:
		deal(big, append([]string{"bass", "kick"}, restID))
		rest = nil
	case 2:
		deal(big, []string{"bass"}, []string{"kick", "toms", restID})
		rest = nil
	default:
		deal(big, []string{"bass"}, []string{"kick", "toms"}, []string{restID})
		rest = nil
	}
	low := []string{"bass"}
	if len(big) > 0 {
		low = nil
	}
	var parts [][]string
	switch m := len(small); {
	case m == 0:
		deal(big[len(big)-1:], []string{"vocal", "drums", "guitar", "keys", "synth", "bowed_strings"})
	case m < 6:
		parts = [][]string{{"vocal"}, {"guitar"}, {"drums"}, {"keys", "synth"}, {"bowed_strings", "brass", "saxophone", "woodwind"}}
	case m < 10:
		parts = [][]string{{"lead-vocal"}, {"back-vocal"}, {"guitar"}, {"drums", "percussion"}, {"keys"}, {"synth"},
			{"bowed_strings"}, {"brass", "saxophone", "woodwind"}}
	default:
		parts = [][]string{{"lead-vocal"}, {"back-vocal"}, {"electric-guitar"}, {"acoustic-guitar", "guitar"}, {"snare"},
			{"hh", "drums"}, {"piano", "keys"}, {"synth"}, {"bowed_strings"}, {"brass", "saxophone"}, {"percussion"}, {"organ", "woodwind"}}
	}
	for _, x := range [][]string{low, rest} {
		if len(x) > 0 && len(small) > 0 {
			parts = append(parts, x)
		}
	}
	if len(small) > 0 {
		deal(small, parts...)
		more := []string{"back-vocal", "lead-vocal", "synth", "back-vocal", "bowed_strings", "electric-guitar", "back-vocal", "lead-vocal"}
		for i := len(parts); i < len(small); i++ {
			give[small[i].id] = []string{more[(i-len(parts))%len(more)]}
		}
	}
	sh.setCast(on, give)
}
