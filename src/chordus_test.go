package main

import (
	"bytes"
	"fmt"
	"image/color"
	"image/jpeg"
	"math"
	"math/rand"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func caraShow() *Show {
	sh := &Show{Cast: map[string]*Cast{}}
	for _, t := range []Track{{ID: "lead", Solo: true}, {ID: "t4", Solo: true}, {ID: "t1", Solo: true}, {ID: "t2", Solo: true}, {ID: "t3", Solo: true},
		{ID: "ch4"}, {ID: "ch3"}, {ID: "ch2"}, {ID: "ch1"}, {ID: "ping", Role: "effect"},
		{ID: "b1", Role: "bass"}, {ID: "b2", Role: "bass"}, {ID: "drum", Role: "bass"}, {ID: "chord", Role: "bass"}} {
		c := t
		sh.Tracks = append(sh.Tracks, &c)
	}
	return sh
}

func TestAutoCast(t *testing.T) {
	for _, minis := range []int{20, 9, 3, 1, 0} {
		sh := caraShow()
		on := []castSpeaker{{"big", "Living Room", "homepod"}, {"danny", "Danny", "phantom"}}
		for i := 1; i <= minis; i++ {
			on = append(on, castSpeaker{fmt.Sprint("m", i), fmt.Sprint("Mini ", i), "mini"})
		}
		sh.autoCast(on)
		n := sh.sharing()
		for _, tr := range sh.Tracks {
			if n[tr.ID] == 0 {
				t.Errorf("%d minis: %s has no speaker", minis, tr.ID)
			}
			if tr.Solo && n[tr.ID] != 1 {
				t.Errorf("%d minis: solo %s is on %d speakers", minis, tr.ID, n[tr.ID])
			}
		}
		for id, c := range sh.Cast {
			if len(c.Tracks) == 0 {
				t.Errorf("%d minis: %s has nothing to do", minis, id)
			}
		}
		if minis == 20 {
			if fmt.Sprint(sh.Cast["m1"].Tracks) != "[lead]" || fmt.Sprint(sh.Cast["danny"].Tracks) != "[b1 drum]" || fmt.Sprint(sh.Cast["big"].Tracks) != "[b2 chord]" {
				t.Errorf("unexpected cast: m1 %v danny %v big %v", sh.Cast["m1"].Tracks, sh.Cast["danny"].Tracks, sh.Cast["big"].Tracks)
			}
			t.Log(n, sh.Cast["m20"].Tracks)
		}
	}
}

func TestZone(t *testing.T) {
	recs := map[string]*svcRecord{}
	for _, l := range []string{
		`_airplay._tcp                                   PTR     Nic\226\128\153s\032Mini\0321._airplay._tcp`,
		`Nic\226\128\153s\032Mini\0321._airplay._tcp                    SRV     0 0 7000 Mini-1.local. ; Replace with unicast FQDN of target host`,
		`Nic\226\128\153s\032Mini\0321._airplay._tcp                    TXT     "deviceid=AA:BB:CC:DD:EE:FF" "features=0x4A7FCA00,0x3C356BD0" "model=AudioAccessory5,1" "osvers=27.2"`,
		`; a comment`, `DATE: ---Fri 25 Dec 2026---`,
	} {
		parseZone(l, "_airplay._tcp", recs)
	}
	r := recs["Nic’s Mini 1"]
	if r == nil || r.port != 7000 || r.host != "Mini-1.local." || r.txt["model"] != "AudioAccessory5,1" || r.txt["deviceid"] != "AA:BB:CC:DD:EE:FF" {
		t.Fatalf("got %+v from %v", r, recs)
	}
}

func TestShareGainAndHeadroom(t *testing.T) {
	a := &Track{ID: "a", pcm: []int16{30000, -30000}}
	b := &Track{ID: "b", pcm: []int16{30000, -30000}}
	sh := &Show{Tracks: []*Track{a, b}, Cast: map[string]*Cast{}, frames: 2}
	for _, x := range sh.Tracks {
		_, x.peaks = levels(x.pcm)
	}
	out := make([]float64, 2)
	sh.mixInto(out, 0, []string{"a"}, map[string]int{"a": 4})
	if out[0] != 15000 {
		t.Errorf("four speakers should each play at half: %v", out)
	}
	if h := sh.headroom([]string{"a", "b"}, nil); math.Abs(h-32000.0/60000) > 1e-9 {
		t.Errorf("headroom %v", h)
	}
}

func TestNaturalOrder(t *testing.T) {
	if !naturalLess("Mini 2", "Mini 10") || naturalLess("Mini 10", "Mini 2") || !naturalLess("Mini 02", "Mini 3") {
		t.Error("order")
	}
}

func TestOldListingStillGoesAirPlay2(t *testing.T) {
	// A HomePod of which only the _raop listing was seen.
	sp := Speaker{ID: "A", Name: "Mini", IP: "127.0.0.1", Port: 7000, RaopName: "A@Mini",
		Raop: map[string]string{"ft": "0x4A7FCA00,0x3C356BD0", "am": "AudioAccessory5,1", "ov": "27.2", "sf": "0x404", "et": "0,3,5"}}
	args := strings.Join(engineArgs(sp, "/tmp/f", 50, 1500, true, modeOwn), " ")
	for _, want := range []string{"features=0x4A7FCA00,0x3C356BD0", "model=AudioAccessory5,1", "osvers=27.2", "--ptp-shared"} {
		if !strings.Contains(args, want) {
			t.Errorf("missing %s in %s", want, args)
		}
	}
	if strings.Contains(args, "--encrypt") {
		t.Error("treated as an old speaker")
	}
	// A speaker that really is AirPlay 1 stays that way.
	old := Speaker{ID: "B", Name: "Old", IP: "127.0.0.1", Port: 5000, RaopName: "B@Old", Raop: map[string]string{"ft": "0x4A7FCA00,0x0", "et": "0,1"}}
	if args := strings.Join(engineArgs(old, "/tmp/f", 50, 1500, true, modeShared), " "); strings.Contains(args, "--txt") || !strings.Contains(args, "--encrypt") {
		t.Errorf("old speaker: %s", args)
	}
}

func TestHomePodsKeepTheirOwnClock(t *testing.T) {
	mini := Speaker{Kind: "mini", Model: "AudioAccessory5,1"}
	danny := Speaker{Kind: "phantom", Model: "Phantom 103 dB"}
	if modeFor(mini, "") != modeOwnLight || modeFor(danny, "") != modeShared || modeFor(mini, modeShared) != modeShared || modeFor(mini, "junk") != modeOwnLight {
		t.Error("wrong mode")
	}
	has := func(m, want string) bool { return strings.Contains(strings.Join(engineEnv(m), "\n"), want) }
	if !has(modeOwn, "CLIAIRPLAY_PTP_FOLLOW=1") || !has(modeOwnLight, "CLIAIRPLAY_PTP_FOLLOW=1") || !has(modeShared, "CLIAIRPLAY_PTP_FOLLOW=0") {
		t.Error("engine not told which clock to use")
	}
	if a := strings.Join(engineArgs(mini, "f", 1, 1500, true, modeOwnLight), " "); !strings.Contains(a, "--codec aac") {
		t.Error(a)
	}
}

func TestClockLines(t *testing.T) {
	s := &session{mode: modeOwn, changed: make(chan struct{})}
	s.line("[STATUS] clock_ready mode=ptp state=cold streak_ms=0 exchanges=0 ready_in_ms=0 ready_at_unix_ms=0")
	if s.inTime() {
		t.Error("in time without a clock")
	}
	s.line("[STATUS] clock_ready mode=ptp state=ready streak_ms=2541 exchanges=22 ready_in_ms=0 ready_at_unix_ms=1798253382893")
	if s.inTime() {
		t.Error("in time too early")
	}
	s.line("[STATUS] clock_ready mode=ptp state=ready streak_ms=5703 exchanges=44 ready_in_ms=0 ready_at_unix_ms=1798253382894")
	if !s.inTime() {
		t.Error("not in time after 5.7 s")
	}
	m := deafLine.FindStringSubmatch("[18:37:58.084] ptp_note_own_grandmaster:1127 [PTP] Receiver 192.168.1.68 probes our clock (streak 40431 ms) but keeps announcing its own grandmaster gm=f434f00a84fe0008: it has not taken our clock")
	if m == nil || m[1] != "192.168.1.68" {
		t.Error("missed a speaker that keeps its own clock")
	}
	if d := wifiDevice("\nHardware Port: Ethernet\nDevice: en4\n\nHardware Port: Wi-Fi\nDevice: en0\nEthernet Address: x\n"); d != "en0" {
		t.Error(d)
	}
}

func TestGlow(t *testing.T) {
	sh := caraShow()
	sh.track("lead").Color, sh.track("b1").Color, sh.track("drum").Color = "#ff5a4a", "#c98f5f", "#9aa3ad"
	for _, tracks := range [][]string{{"lead"}, {"b1", "drum"}} {
		cs := sh.glowColors(tracks)
		if len(cs) != len(tracks) {
			t.Fatal(cs)
		}
		b := glowJPEG(cs)
		if len(b) < 2000 || len(b) > 60000 || b[0] != 0xff || b[1] != 0xd8 || b[len(b)-1] != 0xd9 {
			t.Errorf("bad picture, %d bytes", len(b))
		}
	}
	if c := vivid(sh.glowColors([]string{"lead"})[0]); c.R != 255 || c.G > 60 || c.B > 40 {
		t.Error("washed out red", c)
	}
	sh.Glow = glowOff
	if sh.glowColors([]string{"lead"}) != nil {
		t.Error("glow should be off")
	}
	for os, want := range map[string]bool{"27.2": true, "27.2.1": true, "27.3": true, "27.0": false, "26.5": false, "28.0": true} {
		if (Speaker{Kind: "mini", Model: "AudioAccessory5,1", OS: os}).hasGlow() != want {
			t.Error(os)
		}
	}
	if (Speaker{Kind: "homepod", Model: "AudioAccessory1,1", OS: "27.3.1"}).hasGlow() {
		t.Error("the first HomePod does not glow")
	}
}

func TestLoadedLines(t *testing.T) {
	s := &session{changed: make(chan struct{})}
	s.line("[STATUS] stream kind=buffered-aac")
	s.line("[STATUS] loaded ms=21500 ahead_ms=48000 queued=900 held=1")
	if !s.deep() || s.loaded != 21500 || !s.held {
		t.Error("loading not understood", s.kind, s.loaded, s.held)
	}
}

// Whatever is assigned, all speakers together play the whole mix once.
func TestLiveWeights(t *testing.T) {
	parent := map[string]string{}
	for _, s := range liveStems {
		parent[s.id] = s.parent
	}
	for n := 1; n <= 24; n++ {
		for _, bigs := range []int{0, 1, 2, 3, 6} {
			sh, err := liveShow(filepath.Join(t.TempDir(), "live.json"))
			if err != nil {
				t.Fatal(err)
			}
			var on []castSpeaker
			for i := range n {
				kind := "mini"
				if i < bigs {
					kind = []string{"phantom", "homepod", "mac", "other", "other", "appletv"}[i]
				}
				on = append(on, castSpeaker{fmt.Sprint("s", i), fmt.Sprint("S ", i), kind})
			}
			sh.autoCast(on)
			shared := sh.sharing()
			sum := map[string]float64{}
			for _, s := range on {
				if len(sh.Cast[s.id].Tracks) == 0 {
					t.Errorf("%d speakers, %d big: %s has nothing", n, bigs, s.id)
				}
				for id, w := range sh.weights(s.id, shared) {
					sum[id] += w // amplitudes differ for doubled parts, so count shares below
				}
			}
			if shared[restID] != 1 {
				t.Errorf("%d speakers, %d big: everything else is on %d", n, bigs, shared[restID])
			}
			// With one speaker per part the weights cancel to the plain mix.
			for id, k := range shared {
				if k > 1 {
					c := false
					for _, s := range on {
						if tr := sh.Cast[s.id].Tracks; slices.Contains(tr, id) {
							if c {
								sh.Cast[s.id].Tracks = slices.DeleteFunc(tr, func(x string) bool { return x == id })
							}
							c = true
						}
					}
				}
			}
			sum = map[string]float64{}
			for _, s := range on {
				for id, w := range sh.weights(s.id, sh.sharing()) {
					sum[id] += w
				}
			}
			for id, w := range sum {
				want := 0.0
				if id == "mix" {
					want = 1
				}
				if math.Abs(w-want) > 1e-9 {
					t.Errorf("%d speakers, %d big: %s adds up to %g", n, bigs, id, w)
				}
			}
		}
	}
}

func TestFollow(t *testing.T) {
	var f follow
	r := rand.New(rand.NewSource(1))
	moves := 0
	for i := range 40000 { // about 15 minutes at 30 ppm with a noisy clock
		late := float64(i)*1024*30e-6 + r.NormFloat64()*20
		a, z := f.step(late, true)
		if z-a > 1 || a-z > 1 {
			t.Fatal("jumped")
		}
		if a != z {
			moves++
		}
		if i > 1000 && math.Abs(float64(z)-float64(i)*1024*30e-6) > 25 {
			t.Fatalf("block %d: shift %d, want %.0f", i, z, float64(i)*1024*30e-6)
		}
	}
	if moves > 4000 {
		t.Errorf("%d moves", moves)
	}
}

// The speakers' parts, added up again, are the mix: sample by sample, with levels,
// drift corrections and all.
func TestLiveSourceAddsUp(t *testing.T) {
	sh, _ := liveShow(filepath.Join(t.TempDir(), "live.json"))
	for i, tr := range [][]string{{"vocal", "bass"}, {"kick", "keys"}, {"drums"}, {restID, "lead-vocal"}} {
		sh.Cast[fmt.Sprint(i)] = &Cast{Tracks: tr, Volume: 50}
	}
	l := newLive(nil)
	r := rand.New(rand.NewSource(2))
	l.index = map[string]int{}
	for _, s := range append([]liveStem{{id: "mix"}}, liveStems...) {
		if s.id == restID {
			continue
		}
		l.index[s.id] = len(l.ring)
		row := make([]float32, liveRing)
		for i := range row {
			row[i] = float32(r.NormFloat64() * 0.02)
		}
		l.ring = append(l.ring, row)
	}
	l.end = 400000
	p := &Player{live: l, show: sh, prefs: map[string]*SpeakerPrefs{}, sessions: map[string]*session{}, what: "live",
		startMS: time.Now().UnixMilli()}
	const from = 2.0
	sum := make([]float64, 40*1024)
	for id := range sh.Cast {
		fill := p.liveSource(from)(id, make(chan struct{}))
		b := make([]byte, 1024*frameBytes)
		for n := 0; n < len(sum); n += 1024 {
			if !fill(int64(n), b) {
				t.Fatal("ended")
			}
			for i := range 1024 {
				sum[n+i] += float64(int16(uint16(b[i*4])|uint16(b[i*4+1])<<8)) / 32767
			}
		}
	}
	mix := l.ring[l.index["mix"]]
	for n, v := range sum {
		want := 0.0
		if n >= preRoll {
			want = float64(mix[int(from*rate)+n-preRoll])
		}
		if n >= preRoll && n < preRoll+2048 {
			continue // the first block fades in
		}
		if math.Abs(v-want) > 2e-4 {
			t.Fatalf("sample %d: %g, want %g", n, v, want)
		}
	}
	if l.missed != 0 {
		t.Error("blocks left out")
	}
}

func stereo(b []byte, i int) (l, r int) {
	return int(int16(uint16(b[i*4]) | uint16(b[i*4+1])<<8)), int(int16(uint16(b[i*4+2]) | uint16(b[i*4+3])<<8))
}

func TestFollows(t *testing.T) {
	mini := Speaker{Kind: "mini", Model: "AudioAccessory5,1", OS: "27.3.1"}
	pair, old, two, big := mini, mini, mini, mini
	pair.Paired, old.OS, two.Model, big.Model, big.Kind = true, "27.1", "AudioAccessory11,1", "AudioAccessory1,1", "homepod"
	for i, sp := range []Speaker{mini, pair, old, two, big, {Kind: "phantom", OS: "27.3.1"}} {
		if sp.follows() != (i == 0) {
			t.Errorf("%d: %v", i, sp.follows())
		}
	}
}

// What drives the light never changes the sound: left and right always add up to the
// part itself, loud parts are left alone, and the tones come and go with it.
func TestGlowDrive(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	g := newGlowDrive()
	mix, b := make([]float64, 1024), make([]byte, 1024*frameBytes)
	loudest := func(level, amount float64) (side float64) {
		for n := range 400 {
			for i := range mix {
				mix[i] = level * r.NormFloat64()
			}
			g.write(b, mix, mix, amount)
			var e float64
			for i := range mix {
				l, r := stereo(b, i)
				if l+r != 2*int(clip(mix[i])) {
					t.Fatalf("%d + %d is not twice %g", l, r, mix[i])
				}
				e += float64((l - r) * (l - r))
			}
			if n > 300 {
				side = max(side, math.Sqrt(e/1024)/2)
			}
		}
		return
	}
	if s := loudest(900, 0.55); s < 2000 {
		t.Errorf("a quiet part drives the light with %.0f only", s)
	}
	if s := loudest(900, 0); s != 0 {
		t.Errorf("plain still has %.1f", s)
	}
	if s := loudest(0, 1); s != 0 {
		t.Errorf("silence still has %.1f", s)
	}
	loudest(20000, 1) // clips by itself, and must still add up
}

func TestGlowPalette(t *testing.T) {
	var cs []color.RGBA
	for _, s := range liveStems {
		c, _ := hexColor(s.color)
		cs = append(cs, vivid(c))
	}
	cs = append(cs, color.RGBA{255, 24, 8, 255}, color.RGBA{128, 128, 128, 255})
	for i, c := range cs {
		for _, set := range [][]color.RGBA{{c}, {c, cs[(i+5)%len(cs)]}, {c, cs[(i+3)%len(cs)], cs[(i+9)%len(cs)]}} {
			p := glowPalette(set)
			for _, o := range p[1:] {
				if chroma(o) > 0.8*chroma(p[0]) || max(o.R, o.G, o.B) > 95 {
					t.Errorf("%v: %v outshines the patch %v", set, o, p[0])
				}
			}
			img, err := jpeg.Decode(bytes.NewReader(glowJPEG(set)))
			if err != nil {
				t.Fatal(err)
			}
			for k, want := range p {
				r, g, b, _ := img.At(k*64+32, 100).RGBA()
				for j, d := range [3]int{int(r>>8) - int(want.R), int(g>>8) - int(want.G), int(b>>8) - int(want.B)} {
					if d > 4 || d < -4 {
						t.Errorf("stripe %d channel %d is off by %d", k, j, d)
					}
				}
			}
		}
	}
}

// A speaker counts as clogged only when nothing it could still play is left, data is
// waiting on this Mac, and it does not catch up.
func TestClogged(t *testing.T) {
	s := &session{changed: make(chan struct{})}
	say := func(l string) { s.line("[STATUS] " + l) }
	say("started requested_unix_ms=1 at_unix_ms=1")
	say("loaded ms=9000 ahead_ms=4000 queued=60000 held=0 answer_ms=20")
	if !s.dry.IsZero() || s.clogged() {
		t.Error("4 s ahead is not dry")
	}
	say("loaded ms=9000 ahead_ms=-3000 queued=0 held=0 answer_ms=20")
	if !s.dry.IsZero() {
		t.Error("nothing waits here, so the network is not to blame")
	}
	say("loaded ms=9000 ahead_ms=-500 queued=60000 held=0 answer_ms=3000")
	if s.dry.IsZero() || s.clogged() {
		t.Error("dry, but it may still catch up")
	}
	s.dry = time.Now().Add(-5 * time.Second)
	if !s.clogged() {
		t.Error("5 s dry and further behind")
	}
	say("loaded ms=99000 ahead_ms=4000 queued=9000 held=0 answer_ms=30")
	if !s.dry.IsZero() || s.clogged() {
		t.Error("it caught up")
	}
}

func TestComeback(t *testing.T) {
	c := &comeback{}
	if !c.due() {
		t.Error("the first attempt is due at once")
	}
	for i, want := range []int{6, 12, 24, 30, 30} {
		c.tried()
		if d := time.Until(c.next).Seconds(); d < float64(want)-1 || d > float64(want) || c.due() {
			t.Errorf("attempt %d waits %.1f s, want %d", i, d, want)
		}
	}
	c.next = time.Time{}
	if !c.due() {
		t.Error("it never gives up on the network")
	}
	if c.taken = true; c.due() {
		t.Error("it leaves a speaker alone that something else plays to")
	}
}

func TestNetDiary(t *testing.T) {
	if got := describeWiFi("48 2 3 -54 -92 864\n"); got != "channel 48 (5 GHz, 80 MHz), signal -54 dBm, noise -92 dBm, 864 Mbit/s" {
		t.Error(got)
	}
	for _, bad := range []string{"", "0 0 0 0 0 0", "execution error: TypeError", "undefined undefined undefined undefined undefined undefined"} {
		if got := describeWiFi(bad); got != "" {
			t.Errorf("%q gives %q", bad, got)
		}
	}
	if m := pingTime.FindStringSubmatch("64 bytes from 192.168.1.1: icmp_seq=0 ttl=64 time=3.456 ms"); m == nil || m[1] != "3.456" {
		t.Error("ping", m)
	}
	var d netDiary
	for _, v := range []int{4, 6, 5, 9, 7} {
		d.ping(v)
	}
	if d.mac || d.routerLine() != "router 4 to 9 ms" {
		t.Error(d.mac, d.routerLine())
	}
	for _, v := range []int{-1, 900, -1} {
		d.ping(v)
	}
	if !d.mac || d.routerLine() != "router 7 to 900 ms, 2 of 5 lost" {
		t.Error(d.mac, d.routerLine())
	}
}
