package main

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// netDiary writes down how the network is doing while speakers play: how fast the router
// answers, how good this Mac's own Wi-Fi is, and how fast the speakers answer. When the
// speakers go quiet, it tells whose side it was.
type netDiary struct {
	mu     sync.Mutex
	lines  []string
	pings  []int // the last answers of the router in ms, -1 for none
	router string
	mac    bool // this Mac's own way to the router is the slow part
}

const diaryLines = 720 // two hours

func (d *netDiary) add(s string) {
	d.lines = append(d.lines, time.Now().Format("15:04:05 ")+s)
	if len(d.lines) > diaryLines {
		d.lines = d.lines[len(d.lines)-diaryLines*3/4:]
	}
}

func (d *netDiary) text() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.lines, "\n")
}

func (d *netDiary) macIsSlow() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.mac }

// ping keeps the last ten seconds of answers, one every two.
func (d *netDiary) ping(ms int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pings = append(d.pings, ms)
	if len(d.pings) > 5 {
		d.pings = d.pings[1:]
	}
	slow := 0
	for _, v := range d.pings {
		if v < 0 || v > 200 {
			slow++
		}
	}
	d.mac = slow*2 > len(d.pings) && len(d.pings) >= 3
}

func (d *netDiary) routerLine() string {
	lost, all := 0, []int{}
	for _, v := range d.pings {
		if v < 0 {
			lost++
		} else {
			all = append(all, v)
		}
	}
	if len(d.pings) == 0 {
		return "router not measured"
	}
	if len(all) == 0 {
		return "router does not answer"
	}
	slices.Sort(all)
	s := fmt.Sprintf("router %d to %d ms", all[0], all[len(all)-1])
	if lost > 0 {
		s += fmt.Sprintf(", %d of %d lost", lost, len(d.pings))
	}
	return s
}

// watch measures until done says so. speakers describes how they are doing.
func (d *netDiary) watch(done func() bool, speakers func() string) {
	d.mu.Lock()
	d.pings, d.mac = nil, false
	d.mu.Unlock()
	var wifi string
	for i := 0; !done(); i++ {
		if i%30 == 0 {
			gw := gateway()
			d.mu.Lock()
			d.router = gw
			d.mu.Unlock()
		}
		if d.router != "" {
			d.ping(pingMS(d.router))
		}
		if i%5 == 4 {
			if now := wifiState(); now != "" {
				wifi = "; this Mac's Wi-Fi: " + now
			}
			about := speakers()
			d.mu.Lock()
			d.add(d.routerLine() + wifi + "; " + about)
			d.mu.Unlock()
		}
		time.Sleep(2 * time.Second)
	}
}

func run(d time.Duration, name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	out, _ := exec.CommandContext(ctx, name, args...).Output()
	return string(out)
}

func gateway() string {
	var gw string
	if runtime.GOOS == "darwin" {
		_, rest, _ := strings.Cut(run(3*time.Second, "/sbin/route", "-n", "get", "default"), "gateway: ")
		gw, _, _ = strings.Cut(rest, "\n")
	} else {
		_, rest, _ := strings.Cut(run(3*time.Second, "ip", "route", "show", "default"), "via ")
		gw, _, _ = strings.Cut(rest, " ")
	}
	if gw = strings.TrimSpace(gw); net.ParseIP(gw) == nil {
		return ""
	}
	return gw
}

var pingTime = regexp.MustCompile(`time[=<]([\d.]+) ?ms`)

// pingMS asks once and waits up to two seconds.
func pingMS(ip string) int {
	args := []string{"-n", "-c", "1", "-W", "2", ip}
	bin := "ping"
	if runtime.GOOS == "darwin" {
		bin, args = "/sbin/ping", []string{"-n", "-c", "1", "-t", "2", ip}
	}
	m := pingTime.FindStringSubmatch(run(3*time.Second, bin, args...))
	if m == nil {
		return -1
	}
	v, _ := strconv.ParseFloat(m[1], 64)
	return int(v + 0.5)
}

// wifiState reads channel, signal and speed the way the Wi-Fi menu does. It does not
// scan, which would interrupt the sound.
func wifiState() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	out := run(4*time.Second, "/usr/bin/osascript", "-l", "JavaScript", "-e", `ObjC.import("CoreWLAN");
var i = $.CWWiFiClient.sharedWiFiClient.interface, c = i.wlanChannel;
[c.channelNumber, c.channelBand, c.channelWidth, i.rssiValue, i.noiseMeasurement, i.transmitRate].join(" ")`)
	return describeWiFi(out)
}

func describeWiFi(out string) string {
	f := strings.Fields(out)
	if len(f) != 6 || f[3] == "0" {
		return ""
	}
	band := map[string]string{"1": "2.4 GHz", "2": "5 GHz", "3": "6 GHz"}[f[1]]
	width := map[string]string{"1": "20", "2": "40", "3": "80", "4": "160"}[f[2]]
	if band == "" || width == "" {
		return ""
	}
	return fmt.Sprintf("channel %s (%s, %s MHz), signal %s dBm, noise %s dBm, %s Mbit/s", f[0], band, width, f[3], f[4], f[5])
}
