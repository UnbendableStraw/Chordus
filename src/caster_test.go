package main

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// tune is made-up music: which parts sound from when to when, in seconds.
type tune []struct {
	part     string
	from, to float64
	level    float64
}

func (u tune) energy(p int, t int64) float64 {
	for _, x := range u {
		if x.part == castParts[p].id && float64(t) >= x.from*10 && float64(t) < x.to*10 {
			return x.level * x.level
		}
	}
	return 0
}

func partNo(t *testing.T, id string) int {
	i := slices.IndexFunc(castParts, func(p part) bool { return p.id == id })
	if i < 0 {
		t.Fatal(id)
	}
	return i
}

// Every stem belongs to exactly one part.
func TestCastParts(t *testing.T) {
	n := map[string]int{}
	for _, p := range castParts {
		for _, x := range p.tracks {
			n[x]++
		}
	}
	for _, s := range liveStems {
		if n[s.id] != 1 {
			t.Errorf("%s is in %d parts", s.id, n[s.id])
		}
		delete(n, s.id)
	}
	if len(n) > 0 {
		t.Errorf("no such stems: %v", n)
	}
}

// The minis go with the music, whatever the length of the blocks it comes in: nobody sits
// idle, whatever plays has a mini, and it is back where it was when it comes again.
func TestDirector(t *testing.T) {
	song := tune{
		{"lead-vocal", 0, 30, 0.2}, {"electric-guitar", 0, 60, 0.1}, {"snare", 0, 60, 0.03}, {"bowed_strings", 0, 0, 0},
		{"lead-vocal", 40, 60, 0.2}, // a break from 30 to 40
		// silence, then another kind of music
		{"piano", 63, 100, 0.05}, {"bowed_strings", 70, 100, 0.05},
	}
	home := map[string][]int{}
	var minis []string
	for i, id := range []string{"lead-vocal", "lead-vocal", "electric-guitar", "snare", "bowed_strings", "piano", "synth", "brass", "organ", "saxophone"} {
		m := fmt.Sprint("m", i)
		minis = append(minis, m)
		home[m] = []int{partNo(t, id)}
	}
	for _, block := range []int64{4, 7, 25, 45, 75} {
		d := newDirector(home)
		plays := map[string][]string{} // tenth by tenth
		moves := 0
		for from := int64(0); from < 1000; from += block {
			to := min(1000, from+block)
			was := map[string][]int{}
			for _, m := range minis {
				was[m] = d.has[m]
			}
			d.listen(from, to, song.energy)
			at := map[string]int64{}
			for _, m := range d.assign(from, to, minis, others{}, false) {
				if moves++; m.at != -1 && (m.at < from || m.at >= to) {
					t.Fatalf("blocks of %d: %+v is not within %d..%d", block, m, from, to)
				}
				at[m.id] = max(from, m.at)
			}
			for _, m := range minis {
				for k := from; k < to; k++ {
					has := d.has[m]
					if a, ok := at[m]; ok && k < a {
						has = was[m]
					}
					s := ""
					for _, p := range has {
						s += castParts[p].id
					}
					plays[m] = append(plays[m], s)
				}
			}
		}
		on := func(part string, tenth int) (n int) {
			for _, m := range minis {
				if plays[m][tenth] == part {
					n++
				}
			}
			return
		}
		sure := castSure + int(block) // with short blocks a stem has to show first that it stays
		for _, c := range []struct {
			tenth, parts int
			ids          string
		}{{2 * sure, 3, "lead-vocal electric-guitar snare"}, {299, 3, "lead-vocal electric-guitar snare"}, {min(395, 300+castPause+int(block)), 2, "electric-guitar snare"},
			{400 + sure, 3, "lead-vocal electric-guitar snare"}, {min(695, 630+sure), 1, "piano"}, {700 + sure, 2, "piano bowed_strings"}, {999, 2, "piano bowed_strings"}} {
			sum := 0
			for _, id := range strings.Fields(c.ids) {
				if n := on(id, c.tenth); n == 0 {
					t.Errorf("blocks of %d, tenth %d: nobody plays %s", block, c.tenth, id)
				} else {
					sum += n
				}
			}
			if sum != len(minis) {
				t.Errorf("blocks of %d, tenth %d: %d of %d minis play what sounds", block, c.tenth, sum, len(minis))
			}
		}
		// The singers go back to singing with the first note, and it is the same ones.
		for _, k := range []int{0, 299, 400, 599} {
			if k == 0 && block < 5 {
				continue
			}
			for _, m := range []string{"m0", "m1"} {
				if plays[m][k] != "lead-vocal" && !(k == 400 && block < 5) {
					t.Errorf("blocks of %d, tenth %d: %s plays %q", block, k, m, plays[m][k])
				}
			}
		}
		if on("lead-vocal", 299) < on("snare", 299) {
			t.Errorf("blocks of %d: more minis on the quiet snare than on the voice", block)
		}
		if plays["m4"][705] != "bowed_strings" || plays["m5"][635] != "piano" {
			t.Errorf("blocks of %d: strings %q and piano %q did not go home", block, plays["m4"][705], plays["m5"][635])
		}
		if moves > 60 {
			t.Errorf("blocks of %d: %d moves", block, moves)
		}
		t.Logf("blocks of %d tenths: %d moves", block, moves)
	}
}

// A stem comes in where it is really heard, not where a trace of it leaks through. When it
// starts softly but alone, that is where it comes in.
func TestDirectorEntry(t *testing.T) {
	for _, c := range []struct {
		song tune
		at   int64
	}{
		{tune{{"electric-guitar", 0, 20, 0.1}, {"lead-vocal", 9, 12, 0.004}, {"lead-vocal", 12, 20, 0.1}}, 120},
		{tune{{"electric-guitar", 0, 8, 0.1}, {"lead-vocal", 9, 12, 0.004}, {"lead-vocal", 12, 20, 0.1}}, 90},
	} {
		d := newDirector(nil)
		for from := int64(0); from < 180; from += 45 {
			d.listen(from, from+45, c.song.energy)
		}
		if got := d.ears[partNo(t, "lead-vocal")].start; got != c.at {
			t.Errorf("the voice comes in at tenth %d, want %d", got, c.at)
		}
	}
}

// With fewer minis than parts, some play two, and none is left out.
func TestDirectorFew(t *testing.T) {
	var song tune
	for i, id := range []string{"lead-vocal", "back-vocal", "electric-guitar", "snare", "synth", "piano", "brass"} {
		song = append(song, struct {
			part     string
			from, to float64
			level    float64
		}{id, float64(i) * 2, 40, 0.1 / float64(i+1)})
	}
	song = append(song, tune{{"organ", 44, 60, 0.1}}...)
	minis := []string{"a", "b", "c"}
	d := newDirector(nil)
	for from := int64(0); from < 600; from += 20 {
		d.listen(from, from+20, song.energy)
		d.assign(from, from+20, minis, others{}, false)
		got := map[int]int{}
		for _, m := range minis {
			if len(d.has[m]) == 0 {
				t.Fatalf("tenth %d: %s has nothing", from, m)
			}
			for _, p := range d.has[m] {
				got[p]++
			}
		}
		for _, p := range d.playing(false) {
			if got[p] == 0 {
				t.Fatalf("tenth %d: nobody plays %s", from, castParts[p].id)
			}
		}
	}
	if s := d.brief(minis); s != "organ 3" {
		t.Errorf("at the end: %s", s)
	}
}

// earRig is a player whose speakers are all there, with made-up stems.
func earRig(t *testing.T, song tune, cast map[string]*Cast) (*Player, func(to int64)) {
	sh, _ := liveShow(filepath.Join(t.TempDir(), "live.json"))
	sh.Cast = cast
	l := newLive(nil)
	l.index = map[string]int{}
	for _, s := range liveStems {
		l.index[s.id] = len(l.ring)
		l.ring = append(l.ring, make([]float32, liveRing))
		l.levels = append(l.levels, make([]float32, levelRing))
	}
	p := &Player{tmp: t.TempDir(), live: l, show: sh, prefs: map[string]*SpeakerPrefs{}, sessions: map[string]*session{}, what: "live"}
	for id := range cast {
		p.sessions[id] = &session{}
	}
	p.newScore()
	// play hands over the stems up to sample to, the way the splitter does.
	play := func(to int64) {
		from := l.end
		for i, k := range castParts {
			s, hz := l.index[k.tracks[0]], float64(200+37*i)
			if k.low {
				hz = 50
			}
			for n := from; n < to; n++ {
				a := math.Sqrt(song.energy(i, n/levelStep)) * math.Sqrt2
				l.ring[s][n%liveRing] = float32(a * math.Sin(2*math.Pi*hz*float64(n)/rate))
			}
			for x := from / levelStep; (x+1)*levelStep <= to; x++ {
				l.levels[s][x%levelRing] = float32(math.Sqrt(song.energy(i, x)))
			}
		}
		p.arrive(from, to)
		l.end = to
	}
	return p, play
}

// The whole way from the stems to what the speakers get: a new song starts on the minis
// that were busy with the last one, and all speakers together play all of it all the time.
func TestByEar(t *testing.T) {
	song := tune{{"bowed_strings", 0, 9, 0.1}, {"bass", 0, 9, 0.05}, {"bass", 10, 20, 0.05}, {"electric-guitar", 10, 20, 0.1}, {"lead-vocal", 13, 20, 0.1}}
	cast := map[string]*Cast{"big": {Kind: "homepod", Tracks: []string{"bass", "kick", "toms", restID}}, "deep": {Kind: "phantom", Tracks: []string{"bass"}},
		"m1": {Kind: "mini", Tracks: []string{"bowed_strings"}}, "m2": {Kind: "mini", Tracks: []string{"bowed_strings"}}, "m3": {Kind: "mini", Tracks: []string{"electric-guitar"}},
		"m4": {Kind: "mini", Tracks: []string{"lead-vocal"}}, "m5": {Kind: "mini", Tracks: []string{"brass"}, Pin: true}}
	p, play := earRig(t, song, cast)
	if err := p.follow(true); err != nil {
		t.Fatal(err)
	}
	const block = 1024
	n := int64(19 * rate / block)
	out := map[string][]float64{}
	fills := map[string]func(int64, []byte) bool{}
	for id := range cast {
		fills[id] = p.liveSource(0)(id, make(chan struct{}))
	}
	at := func(k int64) int64 { return k*block - preRoll } // the sample a block begins with
	next := int64(0)
	for k := int64(0); k < n; k++ {
		if at(k)+block+lfeReach+block+8 >= next {
			next += 4 * rate
			play(min(next, 20*rate))
		}
		for id, fill := range fills {
			b := make([]byte, block*frameBytes)
			if !fill(k*block, b) {
				t.Fatal("ended")
			}
			for i := range block {
				out[id] = append(out[id], float64(int16(uint16(b[i*4])|uint16(b[i*4+1])<<8))/32767)
			}
		}
	}
	loud := func(id string, sec float64) float64 {
		s := 0.0
		for i := int((sec-0.05)*rate) + preRoll; i < int((sec+0.05)*rate)+preRoll; i++ {
			s += out[id][i] * out[id][i]
		}
		return math.Sqrt(s / (0.1 * rate))
	}
	for _, c := range []struct {
		id  string
		sec float64
		yes bool
	}{{"m1", 1, true}, {"m2", 1, true}, {"m3", 1, true}, {"m4", 1, true}, {"m5", 1, false}, // everybody helps the strings
		{"m1", 9.5, false}, {"m3", 10.06, true}, {"m1", 10.06, true}, {"m4", 10.06, true}, // the second song, from its first note
		{"m4", 13.06, true}, {"deep", 5, true}, {"big", 5, true}, {"m5", 15, false}} {
		if v := loud(c.id, c.sec); (v > 0.01) != c.yes {
			t.Errorf("%s at %g s: loudness %.4f, want sound: %v", c.id, c.sec, v, c.yes)
		}
	}
	last := p.score[len(p.score)-1].cast
	if !slices.Contains(last["m4"].Tracks, "lead-vocal") || !slices.Contains(last["m3"].Tracks, "electric-guitar") || last["deep"].LFE != lfeUsual ||
		!slices.Contains(last["deep"].Tracks, restID) || !slices.Contains(last["big"].Tracks, "lead-vocal") || fmt.Sprint(last["m5"].Tracks) != "[brass]" {
		t.Errorf("at the end: m4 %v, m3 %v, phantom %v below %d, big %v, m5 %v", last["m4"].Tracks, last["m3"].Tracks, last["deep"].Tracks, last["deep"].LFE, last["big"].Tracks, last["m5"].Tracks)
	}
	// Added up by weight, every piece is there once, at any moment, moves and all.
	for s := int64(0); s < 19*rate; s += 997 {
		sum := map[string]float64{}
		for id := range cast {
			if last[id].LFE > 0 {
				continue
			}
			w, _ := p.role(id, s)
			for k, v := range w {
				sum[k] += v * v
			}
		}
		for _, x := range liveStems {
			if e := sum[x.id]; e < 0.35 || e > 1.0001 { // halfway through a move the halves add up as sound, not as energy
				t.Fatalf("%.3f s: %s adds up to %g", float64(s)/rate, x.id, e)
			}
		}
	}
	// The page shows the new cast only when it is heard, and what was set by hand stays.
	if p.show.Cast["m1"].Tracks[0] != "bowed_strings" {
		t.Errorf("the page is ahead of the music: %v", p.show.Cast["m1"].Tracks)
	}
	p.run, p.startMS = 1, time.Now().UnixMilli()-18000
	p.show.Cast["m2"].Tracks = []string{"organ"}
	p.show.Cast["m2"].Pin = true
	p.recast("m2")
	go p.stagehand(1)
	time.Sleep(300 * time.Millisecond)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.run++
	if fmt.Sprint(p.show.Cast["m2"].Tracks) != "[organ]" || !slices.Contains(p.show.Cast["m1"].Tracks, "electric-guitar") && !slices.Contains(p.show.Cast["m1"].Tracks, "lead-vocal") {
		t.Errorf("the page shows m1 %v, m2 %v", p.show.Cast["m1"].Tracks, p.show.Cast["m2"].Tracks)
	}
	if fmt.Sprint(p.score[len(p.score)-1].cast["m2"].Tracks) != "[organ]" {
		t.Error("the change by hand did not reach the score")
	}
	// And the own cast is one step away.
	p.ownCast(true)
	if p.show.Follow || p.show.Mine != nil || fmt.Sprint(p.show.Cast["m1"].Tracks, p.show.Cast["m2"].Tracks, p.show.Cast["deep"]) != fmt.Sprint([]string{"bowed_strings"}, []string{"bowed_strings"}, &Cast{Kind: "phantom", Tracks: []string{"bass"}}) {
		t.Errorf("the own cast is not back: %v %v %v", p.show.Cast["m1"].Tracks, p.show.Cast["m2"].Tracks, p.show.Cast["deep"])
	}
}

// When a speaker drops out, another one takes over its part, and it gets work again when
// it is back. A speaker that was set by hand keeps its part all along.
func TestByEarDropOut(t *testing.T) {
	song := tune{{"lead-vocal", 0, 60, 0.1}, {"piano", 0, 60, 0.1}, {"snare", 0, 60, 0.05}, {"kick", 0, 60, 0.1}}
	cast := map[string]*Cast{"big": {Kind: "homepod", Tracks: []string{"bass", "kick", "toms", restID}},
		"m1": {Kind: "mini", Tracks: []string{"lead-vocal"}}, "m2": {Kind: "mini", Tracks: []string{"piano"}}, "m3": {Kind: "mini", Tracks: []string{"synth"}, Pin: true},
		"m4": {Kind: "mini", Tracks: []string{"snare"}}}
	p, play := earRig(t, song, cast)
	p.follow(true)
	now := func() map[string]*Cast { return p.score[len(p.score)-1].cast }
	has := func(id, track string) bool { return slices.Contains(now()[id].Tracks, track) }
	play(4 * rate)
	if !has("m1", "lead-vocal") || !has("m2", "piano") || !has("m4", "snare") || !has("m3", "synth") {
		t.Fatalf("at the start: %v %v %v %v", now()["m1"].Tracks, now()["m2"].Tracks, now()["m3"].Tracks, now()["m4"].Tracks)
	}
	p.sessions["m2"].gone, p.sessions["m3"].gone = true, true
	play(8 * rate)
	if len(now()["m2"].Tracks)+len(now()["m3"].Tracks) != 0 || !has("m1", "piano") && !has("m4", "piano") {
		t.Errorf("without m2: %v %v %v", now()["m1"].Tracks, now()["m2"].Tracks, now()["m4"].Tracks)
	}
	if p.show.Cast["m3"].Tracks[0] != "synth" {
		t.Error("the part set by hand is forgotten")
	}
	p.sessions["m2"], p.sessions["m3"] = &session{}, &session{}
	play(12 * rate)
	if !has("m2", "piano") || !has("m3", "synth") || has("m1", "piano") || has("m4", "piano") {
		t.Errorf("with m2 again: %v %v %v %v", now()["m1"].Tracks, now()["m2"].Tracks, now()["m3"].Tracks, now()["m4"].Tracks)
	}
	// The low sounds go to the minis when the big speaker is gone, and nothing is silent.
	p.sessions["big"].gone = true
	play(16 * rate)
	n := (&Show{Tracks: p.show.Tracks, Cast: now(), Live: true}).sharing()
	if n["kick"] == 0 || n[restID] == 0 {
		t.Errorf("without the big one: %v", n)
	}
}

// A full-size speaker never plays the low end alone: while nobody sings, it joins the
// loudest stem. And what it has, a mini has as well.
func TestFullRange(t *testing.T) {
	song := tune{{"bass", 0, 60, 0.1}, {"lead-vocal", 0, 20, 0.1}, {"back-vocal", 0, 20, 0.02}, {"piano", 0, 60, 0.04}, {"saxophone", 21, 40, 0.1}, {"lead-vocal", 48, 60, 0.1}}
	cast := map[string]*Cast{"big1": {Kind: "homepod2", Tracks: []string{"bass"}}, "big2": {Kind: "homepod", Tracks: []string{"kick", "toms"}}, "deep": {Kind: "phantom", Tracks: []string{restID}, LFE: 150}}
	for i := range 6 {
		cast[fmt.Sprint("m", i)] = &Cast{Kind: "mini", Tracks: []string{}}
	}
	p, play := earRig(t, song, cast)
	p.follow(true)
	for _, c := range []struct {
		sec   int64
		joins string
	}{{4, ""}, {8, ""}, {20, ""}, {32, "saxophone"}, {40, "saxophone"}, {48, "piano"}, {52, ""}} {
		for s := p.front/rate + 4; s <= c.sec; s += 4 {
			play(s * rate)
		}
		now := p.score[len(p.score)-1].cast
		for _, id := range []string{"big1", "big2"} {
			more := ""
			for _, x := range now[id].Tracks {
				if !slices.Contains(lowTracks, x) && !slices.Contains(voiceTracks, x) && x != restID && x != "keys" {
					more += x
				}
			}
			if more != c.joins || !slices.Contains(now[id].Tracks, "lead-vocal") {
				t.Errorf("%d s: %s plays %v, want %q beside its own", c.sec, id, now[id].Tracks, c.joins)
			}
		}
		if d := now["deep"]; fmt.Sprint(d.Tracks, d.LFE) != "[else] 150" {
			t.Errorf("%d s: the Phantom plays %v below %d", c.sec, d.Tracks, d.LFE)
		}
		for _, x := range []string{"lead-vocal", "back-vocal", "piano", "saxophone"} {
			n := 0
			for i := range 6 {
				if slices.Contains(now[fmt.Sprint("m", i)].Tracks, x) {
					n++
				}
			}
			if on := p.dir.ears[partNo(t, x)].on; on != (n > 0) {
				t.Errorf("%d s: %d minis play %s, which sounds: %v", c.sec, n, x, on)
			}
		}
	}
}

// The button deals the minis out once and leaves the others alone.
func TestCastNow(t *testing.T) {
	song := tune{{"saxophone", 0, 30, 0.1}, {"piano", 0, 30, 0.1}, {"kick", 0, 30, 0.1}, {"lead-vocal", 0, 12, 0.1}, {"brass", 24, 30, 0.1}}
	cast := map[string]*Cast{"big": {Kind: "homepod", Tracks: []string{"kick", "vocal"}}, "deep": {Kind: "phantom", Tracks: []string{"bass", restID}, LFE: 150}}
	for i, id := range []string{"lead-vocal", "piano", "synth", restID, "brass", "snare"} {
		cast[fmt.Sprint("m", i)] = &Cast{Kind: "mini", Tracks: []string{id}, Volume: 40 + i}
	}
	p, play := earRig(t, song, cast)
	if p.phase = "playing"; p.castNow() == nil {
		t.Error("there is nothing to cast by yet")
	}
	play(4 * rate)
	play(20 * rate)
	if err := p.castNow(); err != nil {
		t.Fatal(err)
	}
	n := p.show.sharing()
	if n["saxophone"]+n["piano"] != 6 || min(n["saxophone"], n["piano"]) < 2 || n["lead-vocal"] != 0 {
		t.Errorf("after the button: %v", n)
	}
	if fmt.Sprint(p.show.Cast["big"].Tracks) != "[kick vocal else]" || fmt.Sprint(p.show.Cast["deep"].Tracks, p.show.Cast["deep"].LFE) != "[bass else] 150" || p.show.Cast["m1"].Tracks[0] != "piano" || p.show.Cast["m3"].Volume != 43 {
		t.Errorf("after the button: big %v, phantom %v, m1 %v", p.show.Cast["big"].Tracks, p.show.Cast["deep"], p.show.Cast["m1"])
	}
	if last := p.score[len(p.score)-1]; last.at != 20*rate || fmt.Sprint(last.cast["m0"].Tracks) != fmt.Sprint(p.show.Cast["m0"].Tracks) {
		t.Error("the speakers do not know")
	}
	play(28 * rate) // it does not follow
	if n := p.show.sharing(); n["brass"] != 0 {
		t.Errorf("brass came in later: %v", n)
	}
	// Dealt again, the own cast is still the first one.
	p.castNow()
	p.ownCast(true)
	if fmt.Sprint(p.show.Cast["m3"].Tracks, p.show.Cast["big"].Tracks, p.show.Cast["m5"].Tracks) != "[else] [kick vocal] [snare]" || p.show.Mine != nil {
		t.Errorf("the own cast: %v %v %v", p.show.Cast["m3"].Tracks, p.show.Cast["big"].Tracks, p.show.Cast["m5"].Tracks)
	}
}

// Level and mute of a group reach its parts, wherever they play.
func TestGroupLevels(t *testing.T) {
	sh, _ := liveShow(filepath.Join(t.TempDir(), "live.json"))
	sh.Cast = map[string]*Cast{"a": {Tracks: []string{"lead-vocal"}}, "b": {Tracks: []string{"vocal", "piano"}}, "c": {Tracks: []string{restID}}}
	sh.track("vocal").GainDB, sh.track("lead-vocal").GainDB, sh.track("keys").GainDB = -6, -1, 3
	for _, c := range []struct {
		id, piece string
		db        float64
	}{{"a", "lead-vocal", -7}, {"b", "back-vocal", -6}, {"b", "vocal", -6}, {"b", "piano", 3}, {"c", "organ", 3}, {"c", "bass", 0}} {
		if v := sh.weights(c.id)[c.piece]; math.Abs(v-dbGain(c.db)) > 1e-9 {
			t.Errorf("%s plays %s at %g, want %g", c.id, c.piece, v, dbGain(c.db))
		}
	}
	sh.track("vocal").Mute = true
	if w := sh.weights("a"); len(w) != 0 {
		t.Errorf("the voice is muted, and still: %v", w)
	}
}
