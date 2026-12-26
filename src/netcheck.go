package main

import (
	"net"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// netCheck times how quickly speakers answer. Audio, clocks and keepalives all cross
// the same Wi-Fi, so slow answers explain dropouts before they happen.
type netCheck struct {
	mu   sync.Mutex
	ms   int
	wifi bool
}

func (n *netCheck) get() (int, bool) { n.mu.Lock(); defer n.mu.Unlock(); return n.ms, n.wifi }

func (n *netCheck) run(sps []Speaker) {
	var on []Speaker
	for _, s := range sps {
		if s.Online && s.IP != "" && s.Port > 0 {
			on = append(on, s)
		}
	}
	if len(on) == 0 {
		return
	}
	var all []int
	for i := 0; i < 18; i++ {
		s := on[i%len(on)]
		t := time.Now()
		if c, err := net.DialTimeout("tcp4", net.JoinHostPort(s.IP, strconv.Itoa(s.Port)), 2*time.Second); err == nil {
			all = append(all, int(time.Since(t).Milliseconds()))
			c.Close()
		}
		time.Sleep(60 * time.Millisecond)
	}
	if len(all) < 6 {
		return
	}
	slices.Sort(all)
	w := usesWiFi(on[0].IP)
	n.mu.Lock()
	n.ms, n.wifi = all[len(all)/2], w
	n.mu.Unlock()
}

// usesWiFi tells whether this Mac reaches ip over Wi-Fi.
func usesWiFi(ip string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	out, _ := exec.Command("/usr/sbin/networksetup", "-listallhardwareports").Output()
	dev := wifiDevice(string(out))
	route, _ := exec.Command("/sbin/route", "-n", "get", ip).Output()
	return dev != "" && strings.Contains(string(route), "interface: "+dev+"\n")
}

func wifiDevice(ports string) string {
	_, rest, ok := strings.Cut(ports, "Hardware Port: Wi-Fi\n")
	if !ok {
		return ""
	}
	l, _, _ := strings.Cut(rest, "\n")
	return strings.TrimSpace(strings.TrimPrefix(l, "Device:"))
}
