package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Track is one stem of a show.
type Track struct {
	ID     string    `json:"id"`
	Name   string    `json:"name"`
	Desc   string    `json:"desc,omitempty"`
	File   string    `json:"file"`
	Color  string    `json:"color,omitempty"`
	Role   string    `json:"role,omitempty"`   // voice, bass or effect: guides auto-cast
	Solo   bool      `json:"solo,omitempty"`   // auto-cast keeps it on a single speaker
	GainDB float64   `json:"gainDb"`           // per-track level
	Mute   bool      `json:"mute,omitempty"`   //
	Parent string    `json:"parent,omitempty"` // live stems: the stem this one is part of
	Levels []float32 `json:"levels,omitempty"` // 0..1 every tenth of a second, filled on load

	pcm   []int16
	peaks []float64 // largest sample in every tenth of a second
}

// Cast is what one speaker does in a show.
type Cast struct {
	Tracks []string `json:"tracks"`
	Volume int      `json:"volume"`
	Mute   bool     `json:"mute,omitempty"`
	LFE    int      `json:"lfe,omitempty"`  // Hz: plays only what is below this, underneath the others
	Pin    bool     `json:"pin,omitempty"`  // stays as it is while the others are cast by ear
	Name   string   `json:"name,omitempty"` // last seen name, for speakers that are offline
	Kind   string   `json:"kind,omitempty"`
}

// Show is a song split into tracks plus who sings what.
type Show struct {
	Name   string           `json:"name"`
	Tracks []*Track         `json:"tracks"`
	Cast   map[string]*Cast `json:"cast"`
	Glow   string           `json:"glow,omitempty"`   // Sound Glow: empty for voice colours, "eye", "off"
	Live   bool             `json:"live,omitempty"`   // no song: the stems of what this Mac plays
	Delay  float64          `json:"delay,omitempty"`  // live: seconds the speakers are behind
	Follow bool             `json:"follow,omitempty"` // live: keep casting by what plays
	Mine   map[string]*Cast `json:"mine,omitempty"`   // the cast made by hand, while Chordus has put its own in place

	file string // where it is saved, when that is not show.json in dir
	rev  int    // counts changes of levels and mutes

	dir    string
	frames int64
}

func loadShow(dir string) (*Show, error) {
	b, err := os.ReadFile(filepath.Join(dir, "show.json"))
	if err != nil {
		return nil, err
	}
	sh := &Show{dir: dir}
	if err := json.Unmarshal(b, sh); err != nil {
		return nil, fmt.Errorf("show.json: %w", err)
	}
	if sh.Cast == nil {
		sh.Cast = map[string]*Cast{}
	}
	var top float64
	for _, t := range sh.Tracks {
		if t.pcm, err = readWAV(filepath.Join(dir, t.File)); err != nil {
			return nil, fmt.Errorf("%s: %w", t.File, err)
		}
		sh.frames = max(sh.frames, int64(len(t.pcm)))
		t.Levels, t.peaks = levels(t.pcm)
		for _, v := range t.Levels {
			top = max(top, float64(v))
		}
	}
	if top > 0 {
		for _, t := range sh.Tracks {
			for i := range t.Levels {
				t.Levels[i] = float32(math.Round(float64(t.Levels[i])/top*1000) / 1000)
			}
		}
	}
	return sh, nil
}

func (sh *Show) save() error {
	c := *sh
	c.Tracks = make([]*Track, len(sh.Tracks))
	for i, t := range sh.Tracks {
		tc := *t
		tc.Levels, tc.pcm, tc.peaks = nil, nil, nil
		c.Tracks[i] = &tc
	}
	b, err := json.MarshalIndent(&c, "", "  ")
	if err != nil {
		return err
	}
	file := sh.file
	if file == "" {
		file = filepath.Join(sh.dir, "show.json")
	}
	tmp := filepath.Join(sh.dir, "."+filepath.Base(file)+".tmp")
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

func (sh *Show) track(id string) *Track {
	for _, t := range sh.Tracks {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func levels(p []int16) (rms []float32, peaks []float64) {
	const step = rate / 10
	for i := 0; i < len(p); i += step {
		var sum, top float64
		seg := p[i:min(i+step, len(p))]
		for _, v := range seg {
			f := float64(v) / 32768
			sum += f * f
			top = max(top, math.Abs(float64(v)))
		}
		rms = append(rms, float32(math.Sqrt(sum/float64(len(seg)))))
		peaks = append(peaks, top)
	}
	return
}

// readWAV loads 16, 24 or 32-bit WAV at 44.1 kHz as mono.
func readWAV(path string) ([]int16, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, errors.New("not a WAV file")
	}
	le := binary.LittleEndian
	var format, ch, bits int
	var sr int
	for p := 12; p+8 <= len(b); {
		id, n := string(b[p:p+4]), int(le.Uint32(b[p+4:]))
		d := b[p+8:]
		if n < 0 || n > len(d) {
			n = len(d)
		}
		d = d[:n]
		switch id {
		case "fmt ":
			if n < 16 {
				return nil, errors.New("bad WAV header")
			}
			format, ch, sr, bits = int(le.Uint16(d)), int(le.Uint16(d[2:])), int(le.Uint32(d[4:])), int(le.Uint16(d[14:]))
			if format == 0xFFFE && n >= 26 {
				format = int(le.Uint16(d[24:]))
			}
		case "data":
			if ch == 0 {
				return nil, errors.New("bad WAV header")
			}
			if sr != rate {
				return nil, fmt.Errorf("is %d Hz, needs 44100", sr)
			}
			sz := bits / 8
			var get func([]byte) float64
			switch {
			case format == 1 && bits == 16:
				get = func(x []byte) float64 { return float64(int16(le.Uint16(x))) }
			case format == 1 && bits == 24:
				get = func(x []byte) float64 {
					return float64(int32(uint32(x[0])<<8|uint32(x[1])<<16|uint32(x[2])<<24)) / 65536
				}
			case format == 1 && bits == 32:
				get = func(x []byte) float64 { return float64(int32(le.Uint32(x))) / 65536 }
			case format == 3 && bits == 32:
				get = func(x []byte) float64 { return float64(math.Float32frombits(le.Uint32(x))) * 32768 }
			default:
				return nil, fmt.Errorf("unsupported WAV format (%d, %d-bit)", format, bits)
			}
			fr := sz * ch
			out := make([]int16, len(d)/fr)
			for i := range out {
				var s float64
				for c := 0; c < ch; c++ {
					s += get(d[i*fr+c*sz:])
				}
				out[i] = clip(s / float64(ch))
			}
			return out, nil
		}
		p += 8 + n + n&1
	}
	return nil, errors.New("no audio in WAV file")
}

func clip(f float64) int16 {
	return int16(math.Round(math.Max(-32768, math.Min(32767, f))))
}

func wavHeader(frames int64, ch int) []byte {
	h := make([]byte, 44)
	le := binary.LittleEndian
	n := uint32(frames * int64(ch) * 2)
	copy(h, "RIFF")
	le.PutUint32(h[4:], 36+n)
	copy(h[8:], "WAVEfmt ")
	le.PutUint32(h[16:], 16)
	le.PutUint16(h[20:], 1)
	le.PutUint16(h[22:], uint16(ch))
	le.PutUint32(h[24:], rate)
	le.PutUint32(h[28:], uint32(rate*ch*2))
	le.PutUint16(h[32:], uint16(ch*2))
	le.PutUint16(h[34:], 16)
	copy(h[36:], "data")
	le.PutUint32(h[40:], n)
	return h
}

func dbGain(db float64) float64 { return math.Pow(10, db/20) }

// mixInto adds the named tracks from frame `from` into out (mono, sample units).
// It reports whether any track still had audio at that point.
// A track shared by n speakers is turned down on each, so that the song keeps its
// balance however many speakers sing a part.
func (sh *Show) mixInto(out []float64, from int64, ids []string, shared map[string]int) bool {
	for i := range out {
		out[i] = 0
	}
	for _, id := range ids {
		t := sh.track(id)
		if t == nil || t.Mute {
			continue
		}
		g := dbGain(t.GainDB)
		if n := shared[id]; n > 1 {
			g /= math.Sqrt(float64(n))
		}
		for i := range out {
			if n := from + int64(i); n >= 0 && n < int64(len(t.pcm)) {
				out[i] += float64(t.pcm[n]) * g
			}
		}
	}
	return from < sh.frames
}

// sharing counts how many speakers carry each track. Speakers with the LFE filter do not
// count: they play underneath, and the others go on as if they were not there.
func (sh *Show) sharing() map[string]int { return sh.count(false) }

// sharingFor is what one speaker's own level goes by: the voices for a voice, and for a
// speaker with the LFE filter the others that have one too.
func (sh *Show) sharingFor(id string) map[string]int {
	c := sh.Cast[id]
	return sh.count(c != nil && c.LFE > 0)
}

func (sh *Show) count(low bool) map[string]int {
	n := map[string]int{}
	for _, c := range sh.Cast {
		if c.Mute || (c.LFE > 0) != low {
			continue
		}
		for _, t := range c.Tracks {
			n[t]++
		}
	}
	return n
}

// headroom is the gain (never above 1) that keeps a speaker's own mix from clipping.
// It adds up the tracks' peaks tenth by tenth of a second, so it is instant and never
// too optimistic. With the LFE filter on, only the low end counts.
func (sh *Show) headroom(ids []string, shared map[string]int, lfe int) float64 {
	if lfe > 0 {
		part := make([]float64, sh.frames)
		sh.mixInto(part, 0, ids, shared)
		if peak := lowPeak(part, lfe); peak > 32000 {
			return 32000 / peak
		}
		return 1
	}
	var sum []float64
	for _, id := range ids {
		t := sh.track(id)
		if t == nil || t.Mute {
			continue
		}
		g := dbGain(t.GainDB)
		if n := shared[id]; n > 1 {
			g /= math.Sqrt(float64(n))
		}
		for len(sum) < len(t.peaks) {
			sum = append(sum, 0)
		}
		for i, v := range t.peaks {
			sum[i] += v * g
		}
	}
	var peak float64
	for _, v := range sum {
		peak = max(peak, v)
	}
	if peak > 32000 {
		return 32000 / peak
	}
	return 1
}

// ---- importing stems --------------------------------------------------------

var unsafeName = regexp.MustCompile(`[^\p{L}\p{N} ._()-]+`)

func safeName(s string) string {
	s = strings.Trim(unsafeName.ReplaceAllString(s, " "), " .")
	if len(s) > 80 {
		s = s[:80]
	}
	if s == "" {
		s = "Untitled"
	}
	return s
}

// convert turns any audio file into the 44.1 kHz mono WAV a show uses.
func convert(in, out string) error {
	if _, err := os.Stat("/usr/bin/afconvert"); err == nil {
		var b []byte
		// Stereo is kept here and folded to mono on load, whatever afconvert can mix.
		for _, extra := range [][]string{nil, {"-c", "2"}} {
			args := append([]string{"-f", "WAVE", "-d", "LEI16@44100"}, extra...)
			if b, err = exec.Command("/usr/bin/afconvert", append(args, in, out)...).CombinedOutput(); err == nil {
				return nil
			}
		}
		if _, e := exec.LookPath("ffmpeg"); e != nil {
			return fmt.Errorf("could not read it: %s", strings.TrimSpace(string(b)))
		}
	}
	b, err := exec.Command("ffmpeg", "-v", "error", "-y", "-i", in, "-vn", "-ac", "1", "-ar", "44100", "-c:a", "pcm_s16le", out).CombinedOutput()
	if err != nil {
		return fmt.Errorf("could not read it: %s", strings.TrimSpace(string(b)))
	}
	return nil
}

var palette = []string{"#e4572e", "#f3a712", "#a8c256", "#29a19c", "#3f7cac", "#7a5ccf", "#c9529c", "#8d6e63"}

type upload struct {
	name string
	r    io.Reader
}

// importShow makes a new show out of dropped audio files, one track each.
func importShow(root, name string, next func() (*upload, error)) (*Show, error) {
	name = safeName(name)
	dir := filepath.Join(root, name)
	for i := 2; ; i++ {
		if _, err := os.Stat(dir); err != nil {
			break
		}
		dir = filepath.Join(root, fmt.Sprintf("%s %d", name, i))
	}
	stems := filepath.Join(dir, "stems")
	if err := os.MkdirAll(stems, 0o755); err != nil {
		return nil, err
	}
	sh := &Show{Name: filepath.Base(dir), Cast: map[string]*Cast{}, dir: dir}
	used := map[string]bool{}
	for {
		u, err := next()
		if err != nil {
			return nil, err
		}
		if u == nil {
			break
		}
		base := safeName(strings.TrimSuffix(filepath.Base(u.name), filepath.Ext(u.name)))
		for i, b := 2, base; used[strings.ToLower(base)]; i++ {
			base = fmt.Sprintf("%s %d", b, i)
		}
		used[strings.ToLower(base)] = true
		tmp, err := os.CreateTemp("", "chordus-*"+filepath.Ext(u.name))
		if err != nil {
			return nil, err
		}
		_, err = io.Copy(tmp, u.r)
		tmp.Close()
		if err == nil {
			err = convert(tmp.Name(), filepath.Join(stems, base+".wav"))
		}
		os.Remove(tmp.Name())
		if err != nil {
			return nil, fmt.Errorf("%s: %w", u.name, err)
		}
		role := "voice"
		if l := strings.ToLower(base); strings.Contains(l, "bass") || strings.Contains(l, "drum") || strings.Contains(l, "sub") {
			role = "bass"
		}
		sh.Tracks = append(sh.Tracks, &Track{ID: fmt.Sprintf("t%02d", len(sh.Tracks)+1), Name: base,
			File: "stems/" + base + ".wav", Role: role})
	}
	if len(sh.Tracks) == 0 {
		return nil, errors.New("no audio files were given")
	}
	sort.SliceStable(sh.Tracks, func(i, j int) bool { return sh.Tracks[i].Name < sh.Tracks[j].Name })
	for i, t := range sh.Tracks {
		t.Color = palette[i%len(palette)]
	}
	if err := sh.save(); err != nil {
		return nil, err
	}
	return loadShow(dir)
}

// ---- auto-cast --------------------------------------------------------------

type castSpeaker struct{ id, name, kind string }

// splitSpeakers sorts the speakers into big ones, biggest first, and minis.
func splitSpeakers(on []castSpeaker) (big, small []castSpeaker) {
	rank := map[string]int{"phantom": 0, "other": 1, "homepod": 2, "appletv": 3, "mac": 4, "mini": 9}
	for _, s := range on {
		if s.kind == "mini" {
			small = append(small, s)
		} else {
			big = append(big, s)
		}
	}
	natural := func(x []castSpeaker) {
		sort.SliceStable(x, func(i, j int) bool {
			if a, b := rank[x[i].kind], rank[x[j].kind]; a != b {
				return a < b
			}
			return naturalLess(x[i].name, x[j].name)
		})
	}
	natural(big)
	natural(small)
	return
}

// autoCast hands the tracks out: basses to the big speakers, voices to the minis.
// Solo tracks stay on one speaker; with speakers to spare, the ensemble doubles up.
func (sh *Show) autoCast(on []castSpeaker) {
	var low, full []castSpeaker
	for _, s := range on {
		if c := sh.Cast[s.id]; c != nil && c.LFE > 0 {
			low = append(low, s)
		} else {
			full = append(full, s)
		}
	}
	if len(full) == 0 {
		full, low = low, nil
	}
	if sh.Live {
		sh.liveCast(full)
	} else {
		sh.showCast(full)
	}
	// Speakers with the LFE filter come on top of that, with the low end of the whole song.
	var under []string
	for _, t := range sh.Tracks {
		if sh.Live && t.ID == restID || t.Role == "bass" && !sh.Live {
			under = append(under, t.ID)
		}
	}
	if under == nil {
		for _, t := range sh.Tracks {
			under = append(under, t.ID)
		}
	}
	give := map[string][]string{}
	for _, s := range low {
		give[s.id] = slices.Clone(under)
	}
	sh.setCast(low, give)
}

func (sh *Show) showCast(on []castSpeaker) {
	big, small := splitSpeakers(on)
	var bass, voice, effect []*Track
	for _, t := range sh.Tracks {
		switch t.Role {
		case "bass":
			bass = append(bass, t)
		case "effect":
			effect = append(effect, t)
		default:
			voice = append(voice, t)
		}
	}
	give := map[string][]string{}
	deal := func(ts []*Track, to []castSpeaker) {
		for i, t := range ts {
			id := to[i%len(to)].id
			give[id] = append(give[id], t.ID)
		}
	}
	if len(big) == 0 {
		big = small
	}
	if len(small) == 0 {
		small = big
	}
	if len(on) == 0 {
		return
	}
	deal(bass, big)
	deal(voice, small)
	var again []*Track
	for _, t := range voice {
		if !t.Solo {
			again = append(again, t)
		}
	}
	if len(again) > 0 {
		k := 0
		for _, s := range small {
			if len(give[s.id]) == 0 {
				give[s.id] = []string{again[k%len(again)].ID}
				k++
			}
		}
	}
	// Effects ride along with an ensemble voice, from the last speaker backwards,
	// so no speaker sits silent for most of the song.
	solo := map[string]bool{}
	for _, t := range sh.Tracks {
		solo[t.ID] = t.Solo
	}
	at := len(small) - 1
	for _, t := range effect {
		pick := small[len(small)-1].id
		for k := at; k >= 0; k-- {
			if g := give[small[k].id]; len(g) == 0 || !solo[g[0]] {
				pick, at = small[k].id, k-1
				break
			}
		}
		give[pick] = append(give[pick], t.ID)
	}
	sh.setCast(on, give)
}

func (sh *Show) setCast(on []castSpeaker, give map[string][]string) {
	for _, s := range on {
		c := sh.Cast[s.id]
		if c == nil {
			c = &Cast{Volume: 50}
			sh.Cast[s.id] = c
		}
		c.Tracks, c.Name, c.Kind = give[s.id], s.name, s.kind
		if c.Tracks == nil {
			c.Tracks = []string{}
		}
	}
}

var digits = regexp.MustCompile(`\d+|\D+`)

func naturalLess(a, b string) bool {
	x, y := digits.FindAllString(strings.ToLower(a), -1), digits.FindAllString(strings.ToLower(b), -1)
	for i := 0; i < len(x) && i < len(y); i++ {
		if x[i] == y[i] {
			continue
		}
		if x[i][0] <= '9' && y[i][0] <= '9' && x[i][0] >= '0' && y[i][0] >= '0' {
			p, q := strings.TrimLeft(x[i], "0"), strings.TrimLeft(y[i], "0")
			if len(p) != len(q) {
				return len(p) < len(q)
			}
			if p != q {
				return p < q
			}
			continue
		}
		return x[i] < y[i]
	}
	return len(x) < len(y)
}
