package main

import (
	"bufio"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	rate       = 44100
	frameBytes = 4 // 16-bit stereo, what the engine reads
)

var errGone = errors.New("the speaker connection ended")

// pipe is this end of a pipe to the engine.
type pipe interface {
	io.WriteCloser
	SetWriteDeadline(time.Time) error
}

// session is one running cliairplay process: one speaker, one audio feed.
type session struct {
	sp   Speaker
	mode string
	cmd  *exec.Cmd
	in   pipe // audio, engine's stdin
	ctl  pipe // commands
	fifo string

	mu       sync.Mutex
	changed  chan struct{} // closed and replaced on every state change
	up       bool
	audio    bool
	clock    string // cold, probing, ready, stalled
	clockNTP bool
	readyAt  int64
	clockAt  time.Time // since when the two clocks have been talking
	probes   int64
	follows  func() bool // whether its own clock is being read
	deaf     bool        // it hears our clock but keeps its own
	started  int64
	startErr string
	flushed  bool
	flushEr  bool
	head     int64
	warmLead int64
	gone     bool
	errCode  string
	errText  string
	timing   string
	proto    string
	gaps     int
	kind     string    // realtime, buffered-aac, buffered-alac, legacy
	loaded   int64     // ms of audio the speaker holds since the start of the feed
	ahead    int64     // how far that reaches past now, once started
	queued   int64     // bytes of it that still wait on this Mac for the network
	dry      time.Time // since when the speaker has had nothing left to play
	grewAt   time.Time
	loadedAt time.Time
	steadyAt time.Time
	answerMS int64  // how long the speaker took to answer lately
	held     bool   // loaded and waiting for a start time
	loadSig  string // what was loaded
	loadFrom float64
	metaSig  string
	rejoin   bool // it missed the start and has to come in later
	used     bool // something was fed since the last flush
	log      []string

	late     drift  // how far it is behind the wall clock by its own clock, while it plays
	steps    []step // the shifts of what it was sent, while a show plays
	sounds   int64  // when the feed's first sample is heard, once that is settled
	starting bool   // a start is being arranged, so the network has to stay quiet

	volMu    sync.Mutex // one volume at a time, in order
	feedMu   sync.Mutex
	feedStop chan struct{}
	feedDone chan struct{}
}

func localIPFor(ip string) string {
	c, err := net.Dial("udp4", net.JoinHostPort(ip, "9"))
	if err != nil {
		return ""
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String()
}

func stableID(parts ...string) uint64 {
	h := fnv.New64a()
	for _, p := range parts {
		io.WriteString(h, p)
	}
	return h.Sum64()
}

// How a speaker is kept in time. A HomePod outside a stereo pair keeps its own clock
// and plays silence for a sender that insists on another one, so Chordus reads the
// pod's clock and tells it when to start in the pod's own time. Other speakers
// take the clock Chordus runs.
const (
	modeOwn      = "own"       // follow the speaker's clock, lossless and live, 1.5 s ahead
	modeOwnLight = "own-light" // the same clock, with the song loaded into the speaker (256 kbit/s)
	modeShared   = "shared"    // the speaker follows our clock
	modeNTP      = "ntp"       // the older, looser clock
)

var testModes = []string{modeOwnLight, modeOwn, modeShared, modeNTP}

func (sp Speaker) isHomePod() bool {
	return sp.Kind == "mini" || sp.Kind == "homepod" || strings.HasPrefix(sp.Model, "AudioAccessory")
}

// hasGlow: Sound Glow came with HomePod software 27.2, on everything but the first HomePod.
func (sp Speaker) hasGlow() bool {
	if !sp.isHomePod() || strings.HasPrefix(sp.Model, "AudioAccessory1,") {
		return false
	}
	major, rest, _ := strings.Cut(sp.OS, ".")
	minor, _, _ := strings.Cut(rest, ".")
	a, _ := strconv.Atoi(major)
	b, _ := strconv.Atoi(minor)
	return a > 27 || a == 27 && b >= 2
}

func modeFor(sp Speaker, pref string) string {
	for _, m := range testModes {
		if pref == m {
			return m
		}
	}
	if sp.isHomePod() {
		return modeOwnLight
	}
	return modeShared
}

func ownClock(mode string) bool { return mode == modeOwn || mode == modeOwnLight }

func engineEnv(mode string) []string {
	var env []string
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "CLIAIRPLAY_PTP_FOLLOW=") {
			env = append(env, v)
		}
	}
	follow := "0"
	if ownClock(mode) {
		follow = "1"
	}
	return append(env, "CLIAIRPLAY_PTP_FOLLOW="+follow)
}

// engineArgs builds the cliairplay command line the way Music Assistant does it,
// which is the usage its authors test against HomePods.
func engineArgs(sp Speaker, fifo string, volume, latencyMS int, sharedClock bool, mode string) []string {
	id := stableID("chordus", sp.ID)
	proto := "auto"
	air := sp.airplayTXT()
	if air != nil && sp.Raop == nil {
		proto = "airplay2"
	}
	a := []string{"--protocol", proto,
		"--dacp", fmt.Sprintf("%016X", id),
		"--activeremote", strconv.FormatUint(id&0xFFFFFFFF, 10),
		"--client-name", "Chordus",
		"--cmdpipe", fifo,
		"--samplerate", strconv.Itoa(rate), "--bitdepth", "16", "--channels", "2",
		"--volume", strconv.Itoa(volume),
		"--port", strconv.Itoa(sp.Port),
		"--name", sp.Name,
	}
	if sp.Host != "" {
		a = append(a, "--hostname", strings.TrimSuffix(sp.Host, "."))
	}
	if sp.Raop != nil {
		a = append(a, "--udn", sp.RaopName)
		for _, k := range []string{"et", "am", "pk", "pw", "cn"} {
			if v := sp.Raop[k]; v != "" {
				a = append(a, "--"+k, v)
			}
		}
		if v := sp.Raop["md"]; v != "" || air == nil {
			a = append(a, "--md", v)
		}
		if air == nil && strings.Contains(sp.Raop["et"], "1") {
			a = append(a, "--encrypt")
		}
	}
	var txt []string
	for k, v := range air {
		if !strings.ContainsAny(k+v, " \t\r\n") {
			txt = append(txt, k+"="+v)
		}
	}
	if air != nil && air["features"] == "" && air["ft"] == "" && sp.Raop["ft"] != "" {
		txt = append(txt, "ft="+sp.Raop["ft"])
	}
	if len(txt) > 0 {
		a = append(a, "--txt", strings.Join(txt, " "))
	}
	if latencyMS > 0 {
		a = append(a, "--latency", strconv.Itoa(latencyMS))
	}
	if sharedClock {
		a = append(a, "--ptp-shared")
	}
	// Load as much of the song as the speaker takes, and be patient with slow answers.
	a = append(a, "--ahead", "3600000")
	switch mode {
	case modeOwnLight:
		a = append(a, "--codec", "aac")
	case modeNTP:
		a = append(a, "--timing", "ntp")
	}
	if ip := localIPFor(sp.IP); ip != "" {
		a = append(a, "--if", ip)
	}
	return append(a, sp.IP)
}

func openSession(engine, tmp string, sp Speaker, volume, latencyMS int, sharedClock bool, mode, metaSig string, meta []string, onChange func()) (*session, error) {
	s := &session{sp: sp, mode: mode, changed: make(chan struct{}), clock: "cold"}
	s.fifo = filepath.Join(tmp, fmt.Sprintf("%016x-%d", stableID(sp.ID), time.Now().UnixNano()))
	if err := syscall.Mkfifo(s.fifo, 0o600); err != nil {
		return nil, err
	}
	var err error
	// Read-write, so opening never waits for the other end.
	if s.ctl, err = os.OpenFile(s.fifo, os.O_RDWR, 0); err != nil {
		return nil, err
	}
	r, w, err := os.Pipe()
	if err != nil {
		s.ctl.Close()
		return nil, err
	}
	s.in = w
	s.cmd = exec.Command(engine, engineArgs(sp, s.fifo, volume, latencyMS, sharedClock, mode)...)
	s.cmd.Env = engineEnv(mode)
	s.cmd.Stdin = r
	// Their own process group: Ctrl-C in Terminal reaches Chordus, which then
	// lets every speaker go properly.
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	so, _ := s.cmd.StdoutPipe()
	se, _ := s.cmd.StderrPipe()
	if err := s.cmd.Start(); err != nil {
		r.Close()
		w.Close()
		s.ctl.Close()
		os.Remove(s.fifo)
		return nil, err
	}
	r.Close()
	var rd sync.WaitGroup
	for _, p := range []io.Reader{so, se} {
		rd.Add(1)
		go func(p io.Reader) {
			defer rd.Done()
			sc := bufio.NewScanner(p)
			sc.Buffer(make([]byte, 1<<16), 1<<20)
			for sc.Scan() {
				s.line(sc.Text())
				if onChange != nil {
					onChange()
				}
			}
		}(p)
	}
	go func() {
		rd.Wait()
		s.cmd.Wait()
		s.update(func() { s.gone = true; s.up = false })
		s.in.Close()
		s.ctl.Close()
		os.Remove(s.fifo)
		if onChange != nil {
			onChange()
		}
	}()
	// Name what plays and send the glow colours. No transport buttons: a tap on one
	// HomePod must not pause one voice of the choir.
	s.metaSig = metaSig
	s.command(meta...)
	return s, nil
}

func oneLine(s string) string { return strings.NewReplacer("\n", " ", "\r", " ").Replace(s) }

func (s *session) update(f func()) {
	s.mu.Lock()
	f()
	close(s.changed)
	s.changed = make(chan struct{})
	s.mu.Unlock()
}

// wait blocks until cond holds (checked under the lock), the engine exits, or time is up.
func (s *session) wait(d time.Duration, cond func() bool) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		s.mu.Lock()
		ok, gone, ch := cond(), s.gone, s.changed
		s.mu.Unlock()
		if ok {
			return true
		}
		if gone {
			return false
		}
		select {
		case <-ch:
		case <-t.C:
			return false
		}
	}
}

var kv = regexp.MustCompile(`([a-z_]+)=("[^"]*"|\S+)`)

func (s *session) line(l string) {
	s.update(func() {
		// Progress lines come many times a second, and in Live the input pauses between two
		// pieces of music. One in twenty seconds tells the story, and leaves room for the rest.
		if steady := strings.Contains(l, "[STATUS] loaded ") || strings.Contains(l, "[STATUS] playing ") ||
			strings.Contains(l, "PCM input "); !steady || time.Since(s.steadyAt) > 20*time.Second {
			s.log = append(s.log, time.Now().Format("15:04:05.000 ")+l)
			if steady {
				s.steadyAt = time.Now()
			}
		}
		if len(s.log) > 400 {
			s.log = s.log[len(s.log)-300:]
		}
		i := strings.Index(l, "[STATUS] ")
		if i < 0 {
			return
		}
		body := l[i+9:]
		word, _, _ := strings.Cut(body, " ")
		v := map[string]string{}
		for _, m := range kv.FindAllStringSubmatch(body, -1) {
			v[m[1]] = strings.Trim(m[2], `"`)
		}
		num := func(k string) int64 { n, _ := strconv.ParseInt(v[k], 10, 64); return n }
		switch word {
		case "route":
			s.proto, s.timing = v["protocol"], v["timing"]
		case "latency":
			s.warmLead = num("warm_lead_ms")
		case "connected":
			s.up = true
		case "clock_ready":
			s.clock, s.readyAt, s.clockNTP = v["state"], num("ready_at_unix_ms"), v["mode"] == "ntp"
			if s.clockNTP {
				s.timing = "ntp"
			}
			s.probes = num("exchanges")
			if s.clock == "probing" || s.clock == "ready" {
				if since := time.Now().Add(-time.Duration(num("streak_ms")) * time.Millisecond); s.clockAt.IsZero() || since.Before(s.clockAt) {
					s.clockAt = since
				}
			} else {
				s.clockAt = time.Time{}
			}
		case "stream":
			s.kind = v["kind"]
		case "loaded":
			if n := num("ms"); n != s.loaded {
				s.grewAt = time.Now()
			}
			s.loadedAt, s.answerMS = time.Now(), num("answer_ms")
			s.loaded, s.ahead, s.held, s.queued = num("ms"), num("ahead_ms"), v["held"] == "1", num("queued")
			if s.started == 0 || s.held || s.reserve() > 0 || s.queued < 16<<10 {
				s.dry = time.Time{}
			} else if s.dry.IsZero() {
				s.dry = time.Now()
			}
			if v["late_us"] != "" {
				s.late.add(time.Now(), float64(num("late_us")))
			}
		case "audio":
			s.audio = true
		case "started":
			s.started = num("at_unix_ms")
		case "flushed":
			s.flushed, s.head = true, num("head_unix_ms")
		case "REANCHOR":
			s.gaps++
		case "receiver_closed":
			s.errCode, s.errText = "taken", "The speaker ended the connection. Something else may have started playing to it."
		case "error":
			switch v["code"] {
			case "start_failed":
				s.startErr = v["detail"]
			case "flush_failed":
				s.flushEr = true
			case "auth_required", "auth_failed", "pairing_refused", "connect_failed":
				s.errCode, s.errText = v["code"], v["detail"]
			}
		}
	})
}

// inTime reports whether the clocks have been talking long enough to hit a commanded
// instant. A followed clock gets better with every packet that crosses the Wi-Fi
// quickly; a Phantom turns a start down until it has watched ours for about 4.5 s.
func (s *session) inTime() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.clockNTP || s.mode == modeNTP {
		return true
	}
	if s.clockAt.IsZero() {
		return false
	}
	need := 5500 * time.Millisecond
	if ownClock(s.mode) && s.probes == 0 && (s.follows == nil || !s.follows()) {
		return false // nothing heard from its clock, only guessed
	}
	if ownClock(s.mode) {
		need = 4 * time.Second
	} else if s.probes == 0 {
		need = time.Second // it only listens, so there is nothing to watch
	}
	return time.Since(s.clockAt) >= need
}

func (s *session) command(lines ...string) error {
	s.mu.Lock()
	gone := s.gone
	s.mu.Unlock()
	if gone || s.ctl == nil {
		return errGone
	}
	s.ctl.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, err := io.WriteString(s.ctl, strings.Join(lines, "\n")+"\n")
	return err
}

// reserve is how many ms of sound have reached the speaker beyond what plays now. What
// waits on this Mac does not count.
func (s *session) reserve() int64 { return s.ahead - s.queued*8/220 }

// clogged reports whether the network has let the speaker run dry and is not catching up.
// What is on its way then is too late to be heard, and only keeps the network busy.
func (s *session) clogged() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dry.IsZero() || s.gone {
		return false
	}
	d := time.Since(s.dry)
	return d > 4*time.Second && s.reserve() < -2000 || d > 12*time.Second
}

// lateness tells how many microseconds the speaker has fallen behind since its start.
func (s *session) lateness() (float64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.late.now(time.Now())
}

// feed starts writing audio. The source gets a channel that closes when the feed has
// to end, and answers with fill: it writes frames starting at frame n into b and
// returns false once there is nothing left.
func (s *session) feed(src func(stop <-chan struct{}) func(n int64, b []byte) bool) {
	s.stopFeed()
	s.feedMu.Lock()
	defer s.feedMu.Unlock()
	stop, done := make(chan struct{}), make(chan struct{})
	s.feedStop, s.feedDone = stop, done
	s.update(func() {
		s.used, s.loaded, s.ahead, s.held, s.late, s.dry, s.queued = true, 0, 0, false, drift{}, time.Time{}, 0
		s.sounds, s.steps = 0, nil
	})
	s.in.SetWriteDeadline(time.Time{})
	fill := src(stop)
	go func() {
		defer close(done)
		buf := make([]byte, 1024*frameBytes)
		for n := int64(0); ; n += 1024 {
			select {
			case <-stop:
				return
			default:
			}
			if !fill(n, buf) {
				return
			}
			if _, err := s.in.Write(buf); err != nil {
				return
			}
		}
	}()
}

func (s *session) stopFeed() {
	s.feedMu.Lock()
	defer s.feedMu.Unlock()
	if s.feedStop == nil {
		return
	}
	close(s.feedStop)
	s.in.SetWriteDeadline(time.Now()) // wakes a write that waits for room
	<-s.feedDone
	s.feedStop, s.feedDone = nil, nil
}

// flush empties everything queued for the speaker while keeping the connection.
func (s *session) flush() bool {
	s.stopFeed()
	return s.empty("ACTION=FLUSH")
}

func (s *session) empty(cmds ...string) bool {
	s.update(func() {
		s.flushed, s.flushEr, s.audio, s.head = false, false, false, 0
		s.loaded, s.ahead, s.held, s.loadSig, s.rejoin, s.dry = 0, 0, false, "", false, time.Time{}
	})
	if s.command(cmds...) != nil {
		return false
	}
	ok := s.wait(12*time.Second, func() bool { return s.flushed || s.flushEr }) && !s.flushEr
	if ok {
		s.update(func() { s.used = false })
	}
	return ok
}

// park silences the speaker and holds the connection for the next take.
func (s *session) park() {
	s.stopFeed()
	s.empty("ACTION=FLUSH", "STANDBY_TIMEOUT_MS=7200000", "ACTION=STANDBY")
}

// deep tells whether the speaker takes the song far ahead of playback.
func (s *session) deep() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.isDeep()
}

func (s *session) isDeep() bool { return strings.HasPrefix(s.kind, "buffered") }

// hold starts loading the feed into the speaker without playing it.
func (s *session) hold() error {
	_, err := s.begin("HOLD=1", fmt.Sprintf("START_UNIX_MS=%d", time.Now().UnixMilli()+30000), "ACTION=START")
	return err
}

// release plays what hold loaded, its first sample audible at atMS.
func (s *session) release(atMS int64) (int64, error) {
	return s.sound(s.begin(fmt.Sprintf("START_UNIX_MS=%d", atMS), "ACTION=RELEASE"))
}

func (s *session) start(atMS int64) (int64, error) {
	return s.sound(s.begin(fmt.Sprintf("START_UNIX_MS=%d", atMS), "ACTION=START"))
}

// sound notes when the speaker starts to be heard.
func (s *session) sound(atMS int64, err error) (int64, error) {
	if err == nil {
		s.update(func() { s.sounds = atMS })
	}
	return atMS, err
}

func (s *session) begin(cmds ...string) (int64, error) {
	s.update(func() { s.started, s.startErr = 0, "" })
	if err := s.command(cmds...); err != nil {
		return 0, err
	}
	s.wait(10*time.Second, func() bool { return s.started != 0 || s.startErr != "" })
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started == 0 {
		if s.startErr != "" {
			return 0, errors.New(s.startErr)
		}
		if s.gone {
			return 0, errGone
		}
		return 0, errors.New("the speaker did not confirm the start")
	}
	return s.started, nil
}

func (s *session) setVolume(v int) { s.command("VOLUME=" + strconv.Itoa(v)) }

func (s *session) close() {
	s.stopFeed()
	s.command("ACTION=STOP")
	if !s.wait(2500*time.Millisecond, func() bool { return s.gone }) {
		s.mu.Lock()
		gone := s.gone
		s.mu.Unlock()
		if !gone {
			s.cmd.Process.Kill()
		}
	}
}

// abort ends the connection at once, together with everything still on its way.
func (s *session) abort() {
	s.cmd.Process.Kill()
	s.stopFeed()
}

func (s *session) alive() bool { s.mu.Lock(); defer s.mu.Unlock(); return !s.gone }
