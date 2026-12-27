// Chordus plays the separate tracks of a song on separate AirPlay speakers,
// all starting on the same instant.
package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

//go:embed ui
var uiFS embed.FS

const version = "1.8.3"

// liveKey is what the page calls the show that has no song.
const liveKey = "*live*"

type app struct {
	*Player
	root     string // folder with one folder per show
	readOnly bool
	net      netCheck
	models   *modelStore
	history  ring
	lastPoll atomic.Int64
	bye      atomic.Int64
	quit     chan struct{}
	quitOnce sync.Once
}

// ring keeps the latest messages of Chordus itself for the connection log.
type ring struct {
	mu sync.Mutex
	b  []byte
}

func (r *ring) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.b = append(r.b, p...); len(r.b) > 40000 {
		r.b = append([]byte(nil), r.b[len(r.b)-30000:]...)
	}
	return len(p), nil
}

func (r *ring) String() string { r.mu.Lock(); defer r.mu.Unlock(); return string(r.b) }

// takeOver asks an older Chordus on the same port to quit and waits for the port.
func takeOver(url string, port int) net.Listener {
	http.Post(url+"api/quit", "application/json", strings.NewReader("{}"))
	for range 60 {
		time.Sleep(250 * time.Millisecond)
		if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			return ln
		}
	}
	return nil
}

// supportDir holds what Chordus keeps for itself, such as the stem models.
func supportDir() string {
	if dir, err := os.UserConfigDir(); err == nil { // Library/Application Support on a Mac
		return filepath.Join(dir, "Chordus")
	}
	return ""
}

// older tells whether version a, like "1.7", came before version b.
func older(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(as), len(bs)) {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}

func findShows(exe string) string {
	// Next to the app or the program itself, else in Music.
	dir := filepath.Dir(exe)
	for range 5 {
		if st, err := os.Stat(filepath.Join(dir, "shows")); err == nil && st.IsDir() {
			return filepath.Join(dir, "shows")
		}
		dir = filepath.Dir(dir)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Music", "Chordus")
}

func openBrowser(url string) {
	if runtime.GOOS == "darwin" {
		exec.Command("/usr/bin/open", url).Run()
	} else {
		fmt.Println("Open", url)
	}
}

// fatal reports a problem that stops Chordus from starting, in a dialog when it
// was opened from the Finder and nobody sees the log.
func fatal(format string, v ...any) {
	msg := fmt.Sprintf(format, v...)
	if st, err := os.Stderr.Stat(); runtime.GOOS == "darwin" && (err != nil || st.Mode()&os.ModeCharDevice == 0) {
		q := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(msg)
		exec.Command("/usr/bin/osascript", "-e", `display alert "Chordus could not start" message "`+q+`"`).Run()
	}
	log.Fatal(msg)
}

func main() {
	exe, _ := os.Executable()
	exe, _ = filepath.EvalSymlinks(exe)
	port := flag.Int("port", 7420, "port of the control page")
	shows := flag.String("shows", "", "folder that holds the shows")
	engine := flag.String("engine", filepath.Join(filepath.Dir(exe), "cliairplay"), "path of the cliairplay engine")
	helper := flag.String("splitter", "", "command that splits live sound, for testing")
	noOpen := flag.Bool("no-open", false, "do not open the control page, and keep running without one")
	flag.Parse()
	url := fmt.Sprintf("http://127.0.0.1:%d/", *port)

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		if r, e := http.Get(url + "api/hello"); e == nil {
			b, _ := io.ReadAll(r.Body)
			if strings.HasPrefix(string(b), "chordus") {
				if older(strings.TrimSpace(strings.TrimPrefix(string(b), "chordus")), version) {
					ln = takeOver(url, *port)
				}
				if ln == nil {
					openBrowser(url) // the same or a newer one runs already: just show it
					return
				}
			}
		}
	}
	if ln == nil {
		fatal("Port %d is taken by another program. Start Chordus with -port and another number.", *port)
	}
	if *shows == "" {
		*shows = findShows(exe)
	}
	os.MkdirAll(*shows, 0o755)
	if _, err := os.Stat(*engine); err != nil {
		fatal("The AirPlay engine is missing: %s", *engine)
	}
	tmp, err := os.MkdirTemp("", "chordus")
	if err != nil {
		fatal("%v", err)
	}
	defer os.RemoveAll(tmp)
	if runtime.GOOS == "darwin" {
		// Keep the Mac awake for as long as Chordus runs.
		exec.Command("/usr/bin/caffeinate", "-i", "-s", "-w", strconv.Itoa(os.Getpid())).Start()
	}

	split := findHelper(exe, supportDir())
	if *helper != "" {
		split = strings.Fields(*helper)
	}
	a := &app{root: *shows, quit: make(chan struct{})}
	a.Player = &Player{engine: *engine, tmp: tmp, disc: newDiscovery(), clock: &clockDaemon{},
		prefs: map[string]*SpeakerPrefs{}, sessions: map[string]*session{}, starting: map[string]bool{},
		failed: map[string]string{}, lastLog: map[string]string{}, phase: "idle", latencyMS: 1500, live: newLive(split)}
	a.live.arrive = a.Player.arrive
	a.models = newModelStore(split, modelsURL)
	log.SetOutput(io.MultiWriter(os.Stderr, &a.history))
	a.savePrefs = a.savePrefsLocked
	a.clock.onDeaf = func(ip string) { go a.deaf(ip) }
	if b, err := os.ReadFile(filepath.Join(a.root, "speakers.json")); err == nil {
		json.Unmarshal(b, &a.prefs)
	}
	if names := a.showNames(); len(names) > 0 {
		if err := a.openShow(names[0]); err != nil {
			log.Print(err)
			a.message = "Could not open " + names[0] + ": " + err.Error()
		}
	}
	srv := &http.Server{Handler: a.routes(*port)}
	go srv.Serve(ln)
	log.Printf("Chordus %s is running at %s", version, url)
	log.Printf("Shows are in %s", a.root)
	go func() {
		for i := 0; ; i++ {
			a.disc.scan()
			a.mu.Lock()
			quiet := a.phase == "idle" || a.phase == "ready"
			a.mu.Unlock()
			if quiet && i%3 == 0 {
				a.net.run(a.disc.list())
			}
			time.Sleep(20 * time.Second)
		}
	}()
	if !*noOpen {
		openBrowser(url)
		go a.quitWhenUnused()
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	select {
	case <-sig:
	case <-a.quit:
	}
	log.Print("Letting the speakers go…")
	a.begin()
	a.closeAll()
}

// quitWhenUnused ends Chordus shortly after its page is closed, unless speakers are held.
func (a *app) quitWhenUnused() {
	a.lastPoll.Store(time.Now().Add(30 * time.Second).Unix())
	for range time.Tick(2 * time.Second) {
		a.mu.Lock()
		phase, held := a.phase, len(a.sessions) > 0
		a.mu.Unlock()
		idle := time.Now().Unix() - a.lastPoll.Load()
		if limit := idleLimit(phase, held, a.bye.Load() > a.lastPoll.Load()-1); limit > 0 && idle > limit {
			a.quitOnce.Do(func() { close(a.quit) })
			return
		}
	}
}

// idleLimit is how many seconds Chordus stays without a page, 0 meaning for good: closing
// the page must not end the music.
func idleLimit(phase string, held, bye bool) int64 {
	switch {
	case phase == "playing":
		return 0
	case held || phase == "connecting" || phase == "starting":
		return 1800
	case bye:
		return 8
	}
	return 300
}

func (a *app) showNames() []string {
	es, _ := os.ReadDir(a.root)
	var out []string
	for _, e := range es {
		if e.IsDir() {
			if _, err := os.Stat(filepath.Join(a.root, e.Name(), "show.json")); err == nil {
				out = append(out, e.Name())
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return naturalLess(out[i], out[j]) })
	return out
}

func (a *app) openShow(name string) error {
	if name == liveKey {
		sh, err := liveShow(filepath.Join(a.root, "live.json"))
		if err != nil {
			return err
		}
		a.mu.Lock()
		a.show, a.message, a.score, a.dir = sh, "", nil, nil
		a.mu.Unlock()
		return nil
	}
	for _, n := range a.showNames() {
		if n == name {
			sh, err := loadShow(filepath.Join(a.root, name))
			if err != nil {
				return err
			}
			a.mu.Lock()
			a.show, a.message, a.score, a.dir = sh, "", nil, nil
			a.mu.Unlock()
			return nil
		}
	}
	return errors.New("no such show")
}

// saved writes the show to disk. Call with the lock held.
func (a *app) saved() error {
	if a.show == nil {
		return nil
	}
	return a.show.save()
}

func (a *app) savePrefsLocked() {
	if b, err := json.MarshalIndent(a.prefs, "", "  "); err == nil {
		// Through a second file, so that a crash halfway leaves the old one whole.
		tmp := filepath.Join(a.root, ".speakers.json.tmp")
		if err = os.WriteFile(tmp, append(b, '\n'), 0o644); err == nil {
			err = os.Rename(tmp, filepath.Join(a.root, "speakers.json"))
		}
		if err != nil {
			log.Printf("could not save the speakers' settings: %v", err)
		}
	}
}

// ---- HTTP -------------------------------------------------------------------

type speakerView struct {
	Speaker
	State  string  `json:"state"` // off, connecting, ready, error
	Error  string  `json:"error,omitempty"`
	Timing string  `json:"timing,omitempty"`
	Gaps   int     `json:"gaps,omitempty"`
	TrimMS float64 `json:"trimMs"`
	Mode   string  `json:"mode"`
	Chosen bool    `json:"chosen,omitempty"` // the mode was picked, not worked out
	Tuning bool    `json:"tuning,omitempty"` // connected, clocks still lining up
	Kind2  string  `json:"stream,omitempty"`
	Loaded float64 `json:"loaded,omitempty"` // seconds the speaker holds while it waits
	Ahead  float64 `json:"ahead,omitempty"`  // seconds it holds beyond what sounds now
	Glows  bool    `json:"glows,omitempty"`  // has Sound Glow (HomePod software 27.2, not the first HomePod)

	// Where it stands in the room.
	X *float64 `json:"x,omitempty"`
	Y *float64 `json:"y,omitempty"`
}

func (a *app) state(withShow bool) map[string]any {
	list := a.disc.list()
	clockOK, clockErr := a.clock.state()
	netMS, wifi := a.net.get()
	a.mu.Lock()
	defer a.mu.Unlock()
	seen := map[string]bool{}
	var out []speakerView
	add := func(sp Speaker) {
		seen[sp.ID] = true
		v := speakerView{Speaker: sp, State: "off", Error: a.failed[sp.ID]}
		v.Mode, v.Glows = modeFor(sp, ""), sp.hasGlow()
		if pr := a.prefs[sp.ID]; pr != nil {
			v.TrimMS, v.Mode, v.Chosen = pr.TrimMS, modeFor(sp, pr.Mode), pr.Mode != ""
			v.X, v.Y = pr.X, pr.Y
		}
		if a.starting[sp.ID] {
			v.State = "connecting"
		} else if s := a.sessions[sp.ID]; s != nil {
			v.Tuning = !s.inTime()
			s.mu.Lock()
			v.State, v.Timing, v.Gaps, v.Kind2 = "ready", s.timing, s.gaps, s.kind
			if s.held {
				v.Loaded = float64(s.loaded/1000) + 1
			} else if s.loaded > 0 {
				v.Ahead = math.Round(float64(s.ahead-time.Since(s.loadedAt).Milliseconds()) / 1000)
			}
			if s.gone {
				v.State, v.Error = "error", friendlyError(s.errCode, s.errText)
			} else if s.deaf {
				v.State, v.Error = "error", "It keeps its own clock, so it was silent. Chordus follows that clock from the next start: press Stop, then Play."
			} else if s.clock == "stalled" {
				v.State, v.Error = "error", "Connected, but it does not follow the shared clock, so it would stay silent. A firewall may be blocking UDP 319 and 320."
			} else if s.proto == "raop" && (sp.Kind == "mini" || sp.Kind == "homepod") {
				v.State, v.Error = "error", "Connected the old way (AirPlay 1), which recent HomePods play as silence. Press Let speakers go, Search, then try again."
			}
			s.mu.Unlock()
		} else if v.Error != "" {
			v.State = "error"
		}
		out = append(out, v)
	}
	for _, sp := range list {
		add(sp)
	}
	if a.show != nil {
		for id, c := range a.show.Cast {
			if !seen[id] {
				add(Speaker{ID: id, Name: c.Name, Kind: c.Kind, KindName: "Not on the network now"})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return naturalLess(out[i].Name, out[j].Name) })
	m := map[string]any{"version": version, "speakers": out, "phase": a.phase, "what": a.what, "message": a.message,
		"startMs": a.startMS, "from": a.from, "nowMs": time.Now().UnixMilli(), "clock": clockOK, "clockError": clockErr,
		"netMs": netMS, "wifi": wifi, "scanning": a.disc.isScanning(), "shows": a.showNames(), "showsDir": a.root, "latencyMs": a.latencyMS, "mac": runtime.GOOS == "darwin"}
	if a.models != nil {
		if st := a.models.state(); st != nil {
			m["models"] = st
		}
	}
	if a.show != nil {
		m["show"] = a.show.Name
		m["glow"] = a.show.Glow
		m["showDir"] = filepath.Base(a.show.dir)
		if a.show.Live {
			st, missed := a.live.status()
			m["showDir"] = liveKey
			m["live"] = map[string]any{"status": st, "missed": missed, "delay": a.show.Delay}
		}
		m["seconds"] = float64(a.show.frames) / rate
		// A copy: the answer is written after the lock is gone, while the cast may change.
		m["cast"], m["follow"], m["mine"] = copyCast(a.show.Cast), a.show.Follow, a.show.Mine != nil
		var ts []Track
		for _, t := range a.show.Tracks {
			c := *t
			if !withShow {
				c.Levels = nil
			}
			ts = append(ts, c)
		}
		m["tracks"] = ts
	}
	return m
}

// meters adds the live levels the page has not seen yet, up to what is split already.
func (a *app) meters(m map[string]any, seen int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.show == nil || !a.show.Live || a.what != "live" || a.startMS == 0 {
		return
	}
	heard := (time.Now().UnixMilli() - a.startMS) / 100
	first := max(0, seen, heard-300)
	m["meters"] = map[string]any{"first": first, "rows": a.live.trackLevels(a.show, first, 400)}
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// writeLog puts together the connection log.
func (a *app) writeLog(w *bytes.Buffer) {
	fmt.Fprintf(w, "== Chordus %s ==\n%s\n", version, a.history.String())
	if ms, wifi := a.net.get(); ms > 0 {
		fmt.Fprintf(w, "Speakers answer in %d ms (median). This Mac is on Wi-Fi: %v\n\n", ms, wifi)
	}
	if t := a.diary.text(); t != "" {
		fmt.Fprintf(w, "== network ==\n%s\n\n", t)
	}
	a.live.mu.Lock()
	if len(a.live.log) > 0 {
		b, _ := json.Marshal(a.live.st)
		fmt.Fprintf(w, "== live ==\n%s\n%s\nblocks left out: %d\n\n", strings.Join(a.live.log, "\n"), b, a.live.missed)
	}
	a.live.mu.Unlock()
	a.clock.mu.Lock()
	fmt.Fprintf(w, "== clock ==\n%s\n", strings.Join(a.clock.log, "\n"))
	a.clock.mu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.castLog) > 0 {
		fmt.Fprintf(w, "\n== minis, cast by what plays ==\n%s\n", strings.Join(a.castLog, "\n"))
	}
	for _, s := range a.sessions {
		s.mu.Lock()
		fmt.Fprintf(w, "\n== %s (%s, %s, mode %s) ==\n%s\n", s.sp.Name, s.sp.KindName, s.sp.IP, s.mode, strings.Join(s.log, "\n"))
		s.mu.Unlock()
	}
	for _, l := range a.lastLog {
		h, body, _ := strings.Cut(l, "\n")
		fmt.Fprintf(w, "\n== %s ==\n%s\n", h, body)
	}
}

func (a *app) routes(port int) http.Handler {
	mux := http.NewServeMux()
	page, _ := uiFS.ReadFile("ui/index.html")
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(page)
	})
	mux.HandleFunc("GET /api/hello", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "chordus "+version) })
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		a.lastPoll.Store(time.Now().Unix())
		m := a.state(r.FormValue("full") == "1")
		if seen, err := strconv.ParseInt(r.FormValue("lv"), 10, 64); err == nil {
			a.meters(m, seen)
		}
		reply(w, m)
	})
	mux.HandleFunc("GET /api/log", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		// Written only once it is complete and every lock is gone: a page that reads
		// slowly would otherwise hold up the sound of all speakers.
		var b bytes.Buffer
		a.writeLog(&b)
		w.Write(b.Bytes())
	})
	mux.HandleFunc("GET /api/preview.wav", a.preview)
	post := func(path string, f func(r *http.Request, in map[string]any) error) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			in := map[string]any{}
			json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in)
			if err := f(r, in); err != nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(400)
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			reply(w, map[string]bool{"ok": true})
		})
	}
	str := func(in map[string]any, k string) string { s, _ := in[k].(string); return s }
	num := func(in map[string]any, k string) (float64, bool) { f, ok := in[k].(float64); return f, ok }

	post("/api/play", func(_ *http.Request, in map[string]any) error {
		from, _ := num(in, "from")
		go a.Play(max(0, from))
		return nil
	})
	post("/api/connect", func(*http.Request, map[string]any) error { go a.Connect(); return nil })
	post("/api/stop", func(*http.Request, map[string]any) error { go a.Stop(); return nil })
	post("/api/release", func(*http.Request, map[string]any) error { go a.Release(); return nil })
	post("/api/sync", func(_ *http.Request, in map[string]any) error { go a.SyncCheck(in["lights"] == true); return nil })
	post("/api/identify", func(_ *http.Request, in map[string]any) error { go a.Identify(str(in, "id")); return nil })
	post("/api/tone", func(_ *http.Request, in map[string]any) error { return a.Tone(str(in, "id")) })
	post("/api/place", func(_ *http.Request, in map[string]any) error {
		id := str(in, "id")
		if id == "" {
			return errors.New("no such speaker")
		}
		sp, _ := a.disc.get(id)
		sp.ID = id
		x, okX := num(in, "x")
		y, okY := num(in, "y")
		a.mu.Lock()
		defer a.mu.Unlock()
		pr := a.pref(sp)
		pr.X, pr.Y = nil, nil // without a place it leaves the room
		if okX && okY {
			x, y = max(0, min(1, x)), max(0, min(1, y))
			pr.X, pr.Y = &x, &y
		}
		a.savePrefsLocked()
		return nil
	})
	post("/api/glow", func(_ *http.Request, in map[string]any) error {
		g := str(in, "glow")
		if !slices.Contains([]string{glowVoices, glowStrong, glowPlain, glowEye, glowOff}, g) {
			return errors.New("no such glow")
		}
		a.mu.Lock()
		if a.show == nil {
			a.mu.Unlock()
			return errors.New("open a show first")
		}
		a.show.Glow = g
		err := a.saved()
		ss := make([]*session, 0, len(a.sessions))
		for _, s := range a.sessions {
			ss = append(ss, s)
		}
		a.mu.Unlock()
		for _, s := range ss {
			go a.updateMeta(s)
		}
		return err
	})
	post("/api/delay", func(_ *http.Request, in map[string]any) error {
		d, _ := num(in, "delay")
		a.mu.Lock()
		if a.show == nil || !a.show.Live {
			a.mu.Unlock()
			return errors.New("open Live first")
		}
		d = math.Round(2*max(minLiveWait, min(maxLiveWait, d))) / 2
		news := a.show.Delay != d
		a.show.Delay = d
		err := a.saved()
		on := a.what == "live" && (a.phase == "playing" || a.phase == "starting" || a.phase == "connecting")
		a.mu.Unlock()
		if news && on {
			go a.Play(0) // every speaker joins again at the new distance
		}
		return err
	})
	post("/api/soundtest", func(_ *http.Request, in map[string]any) error { go a.SoundTest(str(in, "id")); return nil })
	post("/api/mode", func(_ *http.Request, in map[string]any) error {
		m := str(in, "mode")
		if m != "" && !slices.Contains(testModes, m) {
			return errors.New("no such way of playing")
		}
		all, _ := in["all"].(bool)
		a.SetMode(str(in, "id"), m, all)
		return nil
	})
	post("/api/scan", func(*http.Request, map[string]any) error { go a.disc.scan(); return nil })
	post("/api/bye", func(*http.Request, map[string]any) error { a.bye.Store(time.Now().Unix()); return nil })
	post("/api/quit", func(*http.Request, map[string]any) error {
		time.AfterFunc(300*time.Millisecond, func() { a.quitOnce.Do(func() { close(a.quit) }) })
		return nil
	})
	post("/api/models", func(*http.Request, map[string]any) error { return a.models.start() })
	post("/api/clock-admin", func(*http.Request, map[string]any) error { return a.clock.startAsAdmin(a.engine, a.tmp) })
	post("/api/open", func(_ *http.Request, in map[string]any) error {
		a.Release()
		return a.openShow(str(in, "show"))
	})
	post("/api/speaker/add", func(_ *http.Request, in map[string]any) error {
		host, p, err := net.SplitHostPort(str(in, "address"))
		if err != nil {
			host, p = str(in, "address"), "7000"
		}
		n, _ := strconv.Atoi(p)
		ip := net.ParseIP(strings.TrimSpace(host))
		if ip == nil || ip.To4() == nil || n <= 0 {
			return errors.New("enter an address like 192.168.1.40")
		}
		a.disc.addManual(ip.String(), n, str(in, "name"))
		return nil
	})
	post("/api/speaker", func(_ *http.Request, in map[string]any) error {
		id := str(in, "id")
		sp, _ := a.disc.get(id)
		a.mu.Lock()
		defer a.mu.Unlock()
		if t, ok := num(in, "trimMs"); ok {
			sp.ID = id
			a.pref(sp).TrimMS = max(-maxTrim, min(maxTrim, t))
			a.savePrefsLocked()
		}
		if a.show == nil {
			return errors.New("open a show first")
		}
		c := a.show.Cast[id]
		if c == nil {
			c = &Cast{Volume: 50, Tracks: []string{}}
			a.show.Cast[id] = c
		}
		if sp.Name != "" {
			c.Name, c.Kind = sp.Name, sp.Kind
		}
		if v, ok := num(in, "volume"); ok {
			c.Volume = int(max(0, min(100, v)))
		}
		was := *c
		if m, ok := in["mute"].(bool); ok {
			c.Mute = m
		}
		if hz, ok := num(in, "lfe"); ok {
			c.LFE = 0
			if hz > 0 {
				c.LFE = int(max(lfeMin, min(lfeMax, hz)))
			}
		}
		if ts, ok := in["tracks"].([]any); ok {
			c.Tracks = []string{}
			for _, t := range ts {
				if s, ok := t.(string); ok && a.show.track(s) != nil {
					c.Tracks = append(c.Tracks, s)
				}
			}
		}
		// While Chordus casts by ear, what is set by hand stays.
		if a.show.Follow && (!slices.Equal(was.Tracks, c.Tracks) || (was.LFE > 0) != (c.LFE > 0)) {
			c.Pin = true
		}
		if pin, ok := in["pin"].(bool); ok {
			c.Pin = pin
		}
		if on, ok := in["on"].(bool); ok && !on {
			delete(a.show.Cast, id)
		}
		if a.show.Cast[id] == nil || was.Mute != c.Mute || was.LFE != c.LFE || !slices.Equal(was.Tracks, c.Tracks) {
			a.recast(id)
		}
		if s := a.sessions[id]; s != nil {
			go a.sendVolume(s)
		}
		return a.saved()
	})
	post("/api/volumes", func(_ *http.Request, in map[string]any) error {
		d, _ := num(in, "delta")
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.show == nil {
			return nil
		}
		for id, c := range a.show.Cast {
			c.Volume = int(max(0, min(100, float64(c.Volume)+d)))
			if s := a.sessions[id]; s != nil {
				go a.sendVolume(s)
			}
		}
		return a.saved()
	})
	post("/api/track", func(_ *http.Request, in map[string]any) error {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.show == nil {
			return errors.New("open a show first")
		}
		t := a.show.track(str(in, "id"))
		if t == nil {
			return errors.New("no such track")
		}
		if g, ok := num(in, "gainDb"); ok {
			t.GainDB = max(-30, min(18, g))
		}
		if m, ok := in["mute"].(bool); ok {
			t.Mute = m
		}
		a.show.rev++
		if n := strings.TrimSpace(str(in, "name")); n != "" {
			t.Name = n
		}
		if r := str(in, "role"); r == "voice" || r == "bass" || r == "effect" {
			t.Role = r
		}
		return a.saved()
	})
	post("/api/castnow", func(*http.Request, map[string]any) error {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.show == nil || !a.show.Live {
			return errors.New("open Live first")
		}
		if err := a.castNow(); err != nil {
			return err
		}
		return a.saved()
	})
	post("/api/follow", func(_ *http.Request, in map[string]any) error {
		a.mu.Lock()
		defer a.mu.Unlock()
		if err := a.follow(in["on"] == true); err != nil {
			return err
		}
		return a.saved()
	})
	post("/api/owncast", func(_ *http.Request, in map[string]any) error {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.ownCast(in["back"] == true)
		return a.saved()
	})
	post("/api/autocast", func(_ *http.Request, in map[string]any) error {
		ids, _ := in["ids"].([]any)
		var on []castSpeaker
		for _, v := range ids {
			if id, ok := v.(string); ok {
				if sp, ok := a.disc.get(id); ok {
					on = append(on, castSpeaker{id, sp.Name, sp.Kind})
				}
			}
		}
		if len(on) == 0 {
			return errors.New("put at least one speaker on stage first")
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.show == nil {
			return errors.New("open a show first")
		}
		a.show.keepMine()
		a.show.autoCast(on)
		a.show.sameAsMine()
		a.recast()
		return a.saved()
	})
	mux.HandleFunc("POST /api/import", func(w http.ResponseWriter, r *http.Request) {
		fail := func(err error) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		}
		mr, err := r.MultipartReader()
		if err != nil {
			fail(err)
			return
		}
		sh, err := importShow(a.root, r.URL.Query().Get("name"), func() (*upload, error) {
			for {
				part, err := mr.NextPart()
				if err == io.EOF {
					return nil, nil
				}
				if err != nil {
					return nil, err
				}
				if part.FileName() != "" {
					return &upload{part.FileName(), part}, nil
				}
			}
		})
		if err != nil {
			fail(err)
			return
		}
		a.Release()
		a.mu.Lock()
		a.show = sh
		a.mu.Unlock()
		reply(w, map[string]string{"show": filepath.Base(sh.dir)})
	})

	// Only this Mac's own page may talk to Chordus.
	okHosts := map[string]bool{fmt.Sprintf("127.0.0.1:%d", port): true, fmt.Sprintf("localhost:%d", port): true}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !okHosts[r.Host] {
			http.Error(w, "not here", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && !okHosts[strings.TrimPrefix(o, "http://")] {
			http.Error(w, "not here", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// preview mixes chosen tracks for listening on the Mac itself, with byte ranges
// so the page can seek.
func (a *app) preview(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	sh := a.show
	a.mu.Unlock()
	if sh == nil {
		http.NotFound(w, r)
		return
	}
	var ids []string
	if q := r.FormValue("tracks"); q != "" {
		ids = strings.Split(q, ",")
	} else {
		for _, t := range sh.Tracks {
			ids = append(ids, t.ID)
		}
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "", time.Time{}, &mixReader{sh: sh, ids: ids, head: wavHeader(sh.frames, 1), room: sh.headroom(ids, nil, 0)})
}

type mixReader struct {
	sh   *Show
	ids  []string
	head []byte
	room float64
	pos  int64
}

func (m *mixReader) size() int64 { return 44 + m.sh.frames*2 }

func (m *mixReader) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		off += m.pos
	case io.SeekEnd:
		off += m.size()
	}
	if off < 0 {
		return 0, errors.New("bad seek")
	}
	m.pos = off
	return off, nil
}

func (m *mixReader) Read(b []byte) (int, error) {
	if m.pos >= m.size() {
		return 0, io.EOF
	}
	if m.pos < 44 {
		n := copy(b, m.head[m.pos:])
		m.pos += int64(n)
		return n, nil
	}
	off := m.pos - 44
	first := off / 2
	cnt := min(int64(len(b))/2+1, 16384, m.sh.frames-first)
	buf := make([]float64, cnt)
	m.sh.mixInto(buf, first, m.ids, nil)
	raw := make([]byte, cnt*2)
	for i, v := range buf {
		s := uint16(clip(v * m.room))
		raw[i*2], raw[i*2+1] = byte(s), byte(s>>8)
	}
	n := copy(b, raw[off&1:])
	m.pos += int64(n)
	return n, nil
}
