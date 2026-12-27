package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func testApp(t *testing.T) *app {
	p := liveRig(t)
	p.disc, p.clock = newDiscovery(), &clockDaemon{}
	p.starting, p.failed, p.lastLog = map[string]bool{}, map[string]string{}, map[string]string{}
	p.newScore()
	a := &app{Player: p, root: t.TempDir(), quit: make(chan struct{})}
	a.savePrefs = a.savePrefsLocked
	return a
}

// The page asks for the state twice a second while speakers come and go. The answer must
// not share the cast with the show: Go ends the whole program when that happens.
func TestStateWhileCastChanges(t *testing.T) {
	a := testApp(t)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 3000 {
			id := fmt.Sprint("new", i%50)
			a.mu.Lock()
			if a.show.Cast[id] == nil {
				a.show.Cast[id] = &Cast{Tracks: []string{}}
			} else {
				delete(a.show.Cast, id)
			}
			a.mu.Unlock()
		}
	}()
	for range 300 {
		json.NewEncoder(io.Discard).Encode(a.state(false))
	}
	wg.Wait()
}

// Somebody who opens the connection log and does not read on must not hold up the player.
func TestSlowLogReader(t *testing.T) {
	a := testApp(t)
	for i := range 20 {
		s := &session{changed: make(chan struct{})}
		for range 300 {
			s.log = append(s.log, strings.Repeat("x", 2000))
		}
		a.sessions[fmt.Sprint(i)] = s
	}
	srv := httptest.NewUnstartedServer(nil)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	srv.Config.Handler = a.routes(port)
	srv.Start()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { c.Close(); srv.Close() }()
	c.(*net.TCPConn).SetReadBuffer(4096)
	fmt.Fprintf(c, "GET /api/log HTTP/1.1\r\nHost: 127.0.0.1:%d\r\n\r\n", port)
	bufio.NewReaderSize(c, 16).ReadByte()
	time.Sleep(300 * time.Millisecond)
	free := make(chan bool)
	go func() { a.mu.Lock(); a.mu.Unlock(); close(free) }()
	select {
	case <-free:
	case <-time.After(2 * time.Second):
		t.Fatal("the player is locked while the log waits for its reader")
	}
}

// Stop and Quit in quick succession both stop the splitter.
func TestLiveStopTwice(t *testing.T) {
	l := newLive([]string{"/bin/sh", "-c", "cat >/dev/null; sleep 0.5"})
	if err := l.start(12); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if e := recover(); e != nil {
					t.Errorf("stop %d: %v", i, e)
				}
			}()
			time.Sleep(time.Duration(i) * 100 * time.Millisecond)
			l.stop()
		}()
	}
	wg.Wait()
	if l.cmd != nil {
		t.Error("still running")
	}
}

// A clock that comes up too late must not keep its ports from the next attempt.
func TestLateClock(t *testing.T) {
	dir := t.TempDir()
	pidf := filepath.Join(dir, "pid")
	engine := filepath.Join(dir, "engine")
	os.WriteFile(engine, []byte("#!/bin/sh\necho $$ >"+pidf+"\nexec sleep 30\n"), 0o755)
	c := &clockDaemon{}
	if c.start(engine) {
		t.Fatal("it never said it was up")
	}
	b, _ := os.ReadFile(pidf)
	var pid int
	fmt.Fscan(bytes.NewReader(b), &pid)
	if pid == 0 {
		t.Fatal("no process")
	}
	if syscall.Kill(pid, 0) == nil {
		syscall.Kill(pid, syscall.SIGKILL)
		t.Error("the late clock is still running")
	}
}

// What the engine says about a connection stays in the log however long Live plays.
func TestLogKeepsWhatMatters(t *testing.T) {
	s := &session{changed: make(chan struct{})}
	s.line("[STATUS] connected")
	for range 500 {
		s.line("[1] run_airplay2:2173 [AP2] PCM input starved; waiting in 250 ms intervals")
		s.line("[1] run_airplay2:2185 [AP2] PCM input recovered after 3304 ms")
	}
	if !strings.Contains(strings.Join(s.log, "\n"), "connected") {
		t.Error("pushed out by lines that say nothing")
	}
}

func TestPageClosed(t *testing.T) {
	for _, c := range []struct {
		phase     string
		held, bye bool
		want      int64
	}{{"playing", true, true, 0}, {"ready", true, true, 1800}, {"connecting", false, false, 1800}, {"idle", false, true, 8}, {"idle", false, false, 300}} {
		if got := idleLimit(c.phase, c.held, c.bye); got != c.want {
			t.Errorf("%+v: %d", c, got)
		}
	}
}
