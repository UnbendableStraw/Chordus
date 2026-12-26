package main

import (
	"bufio"
	"context"
	"net"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// Speaker is one AirPlay receiver as found on the network.
type Speaker struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Model    string            `json:"model"`
	Kind     string            `json:"kind"` // mini, homepod, appletv, other
	KindName string            `json:"kindName"`
	Host     string            `json:"host"`
	IP       string            `json:"ip"`
	Port     int               `json:"port"`
	OS       string            `json:"os"`
	Paired   bool              `json:"paired"` // half of a HomePod stereo pair
	Manual   bool              `json:"manual"`
	Seen     time.Time         `json:"-"`
	Online   bool              `json:"online"`
	Airplay  map[string]string `json:"-"`
	Raop     map[string]string `json:"-"`
	RaopName string            `json:"-"`
	RaopPort int               `json:"-"`
}

type svcRecord struct {
	instance string // label as shown to people
	host     string
	port     int
	txt      map[string]string
	ip       string
}

// Discovery keeps the list of speakers up to date.
type Discovery struct {
	mu       sync.Mutex
	speakers map[string]*Speaker
	scanning bool
	lastErr  string
}

func newDiscovery() *Discovery { return &Discovery{speakers: map[string]*Speaker{}} }

func (d *Discovery) list() []Speaker {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]Speaker, 0, len(d.speakers))
	for _, s := range d.speakers {
		c := *s
		c.Online = c.Manual || time.Since(c.Seen) < 90*time.Second
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

func (d *Discovery) get(id string) (Speaker, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s, ok := d.speakers[id]
	if !ok {
		return Speaker{}, false
	}
	return *s, true
}

func (d *Discovery) isScanning() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.scanning }

// scan runs one discovery round. It asks twice over: with our own one-shot mDNS
// query, and on a Mac through the system's dns-sd, which sees whatever Finder sees.
func (d *Discovery) scan() {
	d.mu.Lock()
	if d.scanning {
		d.mu.Unlock()
		return
	}
	d.scanning = true
	d.mu.Unlock()
	defer func() { d.mu.Lock(); d.scanning = false; d.mu.Unlock() }()

	var wg sync.WaitGroup
	for _, svc := range []string{"_airplay._tcp", "_raop._tcp"} {
		if runtime.GOOS == "darwin" {
			wg.Add(1)
			go func() { defer wg.Done(); d.scanDNSSD(svc) }()
		}
	}
	wg.Add(1)
	go func() { defer wg.Done(); d.scanMDNS([]string{"_airplay._tcp", "_raop._tcp"}) }()
	wg.Wait()
	// A speaker seen only through its older listing has most likely just not
	// answered for the newer one yet.
	if d.halfSeen() {
		d.scanMDNS([]string{"_airplay._tcp"})
	}
}

func (d *Discovery) halfSeen() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, s := range d.speakers {
		if s.Airplay == nil && s.airplay2() {
			return true
		}
	}
	return false
}

// airplay2 tells from the older _raop listing whether the speaker also speaks AirPlay 2
// (feature bits 38 or 48), which it must then be sent: HomePods on OS 27 are silent
// on the older protocol.
func (s *Speaker) airplay2() bool {
	if s.Airplay != nil {
		return true
	}
	lo, hi, ok := strings.Cut(s.Raop["ft"], ",")
	if !ok {
		n, _ := strconv.ParseUint(strings.TrimPrefix(lo, "0x"), 16, 64)
		return n>>38&1 == 1 || n>>48&1 == 1
	}
	n, _ := strconv.ParseUint(strings.TrimPrefix(hi, "0x"), 16, 64)
	return n>>6&1 == 1 || n>>16&1 == 1
}

// airplayTXT is the speaker's AirPlay 2 record, rebuilt from the older one if need be.
func (s *Speaker) airplayTXT() map[string]string {
	if s.Airplay != nil || !s.airplay2() {
		return s.Airplay
	}
	t := map[string]string{}
	for to, from := range map[string]string{"features": "ft", "flags": "sf", "model": "am", "osvers": "ov", "srcvers": "vs", "pk": "pk", "pw": "pw"} {
		if v := s.Raop[from]; v != "" {
			t[to] = v
		}
	}
	return t
}

func (d *Discovery) add(svc string, r svcRecord) {
	if r.instance == "" || r.port == 0 || r.ip == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var id, name string
	if svc == "_raop._tcp" {
		mac, n, ok := strings.Cut(r.instance, "@")
		if !ok {
			return
		}
		id, name = strings.ToUpper(mac), n
	} else {
		id = strings.ToUpper(strings.ReplaceAll(r.txt["deviceid"], ":", ""))
		name = r.instance
		if id == "" {
			id = "NAME-" + r.instance
		}
	}
	s := d.speakers[id]
	if s == nil {
		s = &Speaker{ID: id}
		d.speakers[id] = s
	}
	s.Seen, s.IP, s.Host = time.Now(), r.ip, r.host
	if svc == "_raop._tcp" {
		s.Raop, s.RaopName, s.RaopPort = r.txt, r.instance, r.port
		if s.Airplay == nil {
			s.Name, s.Port, s.Model = name, r.port, r.txt["am"]
		}
	} else {
		s.Airplay, s.Name, s.Port, s.Model = r.txt, name, r.port, r.txt["model"]
		s.OS = r.txt["osvers"]
		s.Paired = r.txt["tsid"] != ""
	}
	s.Kind, s.KindName = classify(s.Model, s.Airplay["manufacturer"], s.Name)
}

func (d *Discovery) addManual(ip string, port int, name string) Speaker {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, s := range d.speakers {
		if s.IP == ip && s.Port == port {
			return *s
		}
	}
	if name == "" {
		name = ip
	}
	s := &Speaker{ID: "IP-" + ip + "-" + strconv.Itoa(port), Name: name, IP: ip, Port: port, Manual: true,
		Kind: "other", KindName: "Added by address", Seen: time.Now()}
	d.speakers[s.ID] = s
	return *s
}

func classify(model, maker, name string) (string, string) {
	switch {
	case strings.HasPrefix(model, "AudioAccessory5,") || strings.HasPrefix(model, "AudioAccessorySingle5,"):
		return "mini", "HomePod mini"
	case strings.HasPrefix(model, "AudioAccessory11,"):
		return "mini", "HomePod mini 2"
	case strings.HasPrefix(model, "AudioAccessory1,"):
		return "homepod", "HomePod (1st gen)"
	case strings.HasPrefix(model, "AudioAccessory6,"):
		return "homepod", "HomePod (2nd gen)"
	case strings.HasPrefix(model, "AudioAccessory"):
		return "homepod", "HomePod"
	case strings.HasPrefix(model, "AppleTV"):
		return "appletv", "Apple TV"
	case strings.HasPrefix(model, "Mac"), strings.HasPrefix(model, "iMac"):
		return "mac", "Mac"
	}
	l := strings.ToLower(maker + " " + model + " " + name)
	if strings.Contains(l, "devialet") || strings.Contains(l, "phantom") {
		return "phantom", "Devialet Phantom"
	}
	if maker != "" && !strings.Contains(strings.ToLower(model), strings.ToLower(maker)) {
		return "other", strings.TrimSpace(maker + " " + model)
	}
	if model == "" {
		return "other", "AirPlay speaker"
	}
	return "other", model
}

// ---- one-shot multicast DNS -------------------------------------------------

func (d *Discovery) scanMDNS(services []string) {
	ifaces, _ := net.Interfaces()
	var wg sync.WaitGroup
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 || ifc.Flags&net.FlagMulticast == 0 ||
			ifc.Flags&net.FlagPointToPoint != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok || ipn.IP.To4() == nil || ipn.IP.IsLinkLocalUnicast() {
				continue
			}
			wg.Add(1)
			go func(ip net.IP) { defer wg.Done(); d.mdnsOn(ip, services) }(ipn.IP.To4())
		}
	}
	wg.Wait()
}

func (d *Discovery) mdnsOn(ip net.IP, services []string) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
	if err != nil {
		return
	}
	defer c.Close()
	group := &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
	send := func(qs []dnsmessage.Question) {
		if len(qs) == 0 {
			return
		}
		m := dnsmessage.Message{Header: dnsmessage.Header{ID: 0x4344}, Questions: qs}
		if b, err := m.Pack(); err == nil {
			if _, err := c.WriteToUDP(b, group); err != nil {
				d.mu.Lock()
				d.lastErr = err.Error()
				d.mu.Unlock()
			}
		}
	}
	var ptrQ []dnsmessage.Question
	for _, s := range services {
		if n, err := dnsmessage.NewName(s + ".local."); err == nil {
			ptrQ = append(ptrQ, dnsmessage.Question{Name: n, Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET})
		}
	}
	type entry struct {
		svc string
		rec svcRecord
	}
	found := map[string]*entry{}
	hosts := map[string]string{}
	asks := map[string]int{}
	get := func(full string) *entry {
		for _, s := range services {
			if suf := "." + s + ".local."; strings.HasSuffix(full, suf) {
				e := found[full]
				if e == nil {
					e = &entry{svc: s, rec: svcRecord{instance: strings.TrimSuffix(full, suf)}}
					found[full] = e
				}
				return e
			}
		}
		return nil
	}
	start := time.Now()
	resend := []time.Duration{0, 300 * time.Millisecond, 900 * time.Millisecond, 1800 * time.Millisecond, 2800 * time.Millisecond}
	next := 0
	buf := make([]byte, 65536)
	for time.Since(start) < 4*time.Second {
		if next < len(resend) && time.Since(start) >= resend[next] {
			next++
			for i := range ptrQ {
				send(ptrQ[i : i+1]) // one at a time: a combined answer can leave one service out
			}
			// Ask again for whatever a first answer left out.
			var more []dnsmessage.Question
			for full, e := range found {
				if asks[full] > 3 {
					continue
				}
				if e.rec.port == 0 || e.rec.txt == nil {
					asks[full]++
					if n, err := dnsmessage.NewName(full); err == nil {
						more = append(more, dnsmessage.Question{Name: n, Type: dnsmessage.TypeSRV, Class: dnsmessage.ClassINET},
							dnsmessage.Question{Name: n, Type: dnsmessage.TypeTXT, Class: dnsmessage.ClassINET})
					}
				} else if hosts[strings.ToLower(e.rec.host)] == "" {
					asks[full]++
					if n, err := dnsmessage.NewName(e.rec.host); err == nil {
						more = append(more, dnsmessage.Question{Name: n, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET})
					}
				}
			}
			for len(more) > 0 {
				k := min(len(more), 10)
				send(more[:k])
				more = more[k:]
			}
		}
		c.SetReadDeadline(time.Now().Add(120 * time.Millisecond))
		n, _, err := c.ReadFromUDP(buf)
		if err != nil {
			continue
		}
		var m dnsmessage.Message
		if m.Unpack(buf[:n]) != nil {
			continue
		}
		for _, rr := range append(append([]dnsmessage.Resource{}, m.Answers...), m.Additionals...) {
			full := rr.Header.Name.String()
			switch b := rr.Body.(type) {
			case *dnsmessage.PTRResource:
				get(b.PTR.String())
			case *dnsmessage.SRVResource:
				if e := get(full); e != nil {
					e.rec.host, e.rec.port = b.Target.String(), int(b.Port)
				}
			case *dnsmessage.TXTResource:
				if e := get(full); e != nil {
					e.rec.txt = parseTXT(b.TXT)
				}
			case *dnsmessage.AResource:
				hosts[strings.ToLower(full)] = net.IP(b.A[:]).String()
			}
		}
		for _, e := range found {
			if e.rec.ip = hosts[strings.ToLower(e.rec.host)]; e.rec.ip != "" && e.rec.txt != nil {
				d.add(e.svc, e.rec)
			}
		}
	}
}

func parseTXT(parts []string) map[string]string {
	t := map[string]string{}
	for _, p := range parts {
		if k, v, ok := strings.Cut(p, "="); ok {
			t[k] = v
		}
	}
	return t
}

// ---- macOS dns-sd -----------------------------------------------------------

var zoneTXT = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`)

func unescapeDNS(s string) string {
	var b []byte
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			if i+3 < len(s) && s[i+1] >= '0' && s[i+1] <= '9' {
				if n, err := strconv.Atoi(s[i+1 : i+4]); err == nil && n < 256 {
					b = append(b, byte(n))
					i += 3
					continue
				}
			}
			i++
		}
		b = append(b, s[i])
	}
	return string(b)
}

// parseZone reads what `dns-sd -Z <type>` prints: SRV and TXT lines in zone file form.
func parseZone(line, svc string, recs map[string]*svcRecord) {
	f := strings.Fields(line)
	if len(f) < 3 || strings.HasPrefix(line, ";") {
		return
	}
	suf := "." + svc
	if !strings.HasSuffix(f[0], suf) {
		return
	}
	inst := unescapeDNS(strings.TrimSuffix(f[0], suf))
	r := recs[inst]
	if r == nil {
		r = &svcRecord{instance: inst}
		recs[inst] = r
	}
	switch f[1] {
	case "SRV":
		if len(f) >= 6 {
			r.port, _ = strconv.Atoi(f[4])
			r.host = f[5]
		}
	case "TXT":
		var parts []string
		for _, m := range zoneTXT.FindAllStringSubmatch(line[strings.Index(line, "TXT")+3:], -1) {
			parts = append(parts, unescapeDNS(m[1]))
		}
		r.txt = parseTXT(parts)
	}
}

func (d *Discovery) scanDNSSD(svc string) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/dns-sd", "-Z", svc, "local.")
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return
	}
	recs := map[string]*svcRecord{}
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		parseZone(sc.Text(), svc, recs)
	}
	cmd.Wait()
	var wg sync.WaitGroup
	for _, r := range recs {
		if r.host == "" || r.txt == nil {
			continue
		}
		wg.Add(1)
		go func(r *svcRecord) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			ips, _ := net.DefaultResolver.LookupIPAddr(ctx, strings.TrimSuffix(r.host, "."))
			for _, ip := range ips {
				if v4 := ip.IP.To4(); v4 != nil && !v4.IsLoopback() {
					r.ip = v4.String()
					d.add(svc, *r)
					return
				}
			}
		}(r)
	}
	wg.Wait()
}
