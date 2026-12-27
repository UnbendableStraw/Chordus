package main

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// clockDaemon is the one shared PTP clock every speaker follows.
type clockDaemon struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	ready  bool
	asRoot bool
	errMsg string
	log    []string
	onDeaf func(ip string)   // a speaker hears our clock but does not take it
	clocks map[string]string // clock ID heard from a speaker's address
	locked map[string]bool   // clock IDs that are read well enough to use
}

var (
	followLine = regexp.MustCompile(`Following receiver (\S+) clock gm=(\w+)`)
	lockLine   = regexp.MustCompile(`Followed clock gm=(\w+) locked`)
)

// follows tells whether the speaker's own clock is being read.
func (c *clockDaemon) follows(ip string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.locked[c.clocks[ip]]
}

// clockPatience is how long the clock may take to come up.
var clockPatience = 5 * time.Second

var deafLine = regexp.MustCompile(`Receiver (\S+) probes our clock .*keeps announcing its own grandmaster`)

func (c *clockDaemon) state() (bool, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ready, c.errMsg
}

func (c *clockDaemon) start(engine string) bool {
	c.mu.Lock()
	if c.ready {
		c.mu.Unlock()
		return true
	}
	c.errMsg = ""
	c.clocks, c.locked = map[string]string{}, map[string]bool{}
	endOrphans(engine)
	cmd := exec.Command(engine, "--ptp-daemon")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		c.errMsg = err.Error()
		c.mu.Unlock()
		return false
	}
	c.cmd = cmd
	c.mu.Unlock()

	up, gone := make(chan bool, 2), make(chan struct{})
	go func() {
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			l := sc.Text()
			c.mu.Lock()
			c.log = append(c.log, l)
			if len(c.log) > 300 {
				c.log = c.log[100:]
			}
			c.mu.Unlock()
			if m := followLine.FindStringSubmatch(l); m != nil {
				c.mu.Lock()
				c.clocks[m[1]] = m[2]
				c.mu.Unlock()
			} else if m := lockLine.FindStringSubmatch(l); m != nil {
				c.mu.Lock()
				c.locked[m[1]] = true
				c.mu.Unlock()
			}
			if strings.Contains(l, "daemon up:") {
				up <- true
			}
			if m := deafLine.FindStringSubmatch(l); m != nil && c.onDeaf != nil {
				c.onDeaf(m[1])
			}
		}
	}()
	go func() {
		cmd.Wait()
		pw.Close()
		c.mu.Lock()
		if c.cmd == cmd {
			c.ready, c.cmd = false, nil
		}
		c.mu.Unlock()
		close(gone)
		up <- false
	}()
	ok := false
	select {
	case ok = <-up:
	case <-time.After(clockPatience):
		// It must not come up later and keep the ports from the next one.
		cmd.Process.Kill()
		<-gone
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ready = ok
	if !ok {
		c.errMsg = "Could not take the AirPlay clock ports (UDP 319 and 320)." + portOwner()
	}
	return ok
}

// endOrphans ends engines of ours that outlived a Chordus that crashed. The clock would
// keep its ports and the others their speakers, and every later start would be silent.
func endOrphans(engine string) {
	for try := range 12 {
		out, _ := exec.Command("ps", "-axo", "pid=,ppid=,command=").Output()
		left := 0
		for _, l := range strings.Split(string(out), "\n") {
			f := strings.Fields(l)
			if len(f) < 4 || f[1] != "1" || !strings.Contains(l, " "+engine+" --") {
				continue
			}
			pid, err := strconv.Atoi(f[0])
			if err != nil {
				continue
			}
			left++
			switch try {
			case 0:
				log.Printf("ending an engine left over from an earlier run (%d)", pid)
				syscall.Kill(pid, syscall.SIGTERM)
			case 10:
				syscall.Kill(pid, syscall.SIGKILL)
			}
		}
		if left == 0 {
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// portOwner names the program holding the clock ports, when that can be seen.
func portOwner() string {
	out, _ := exec.Command("lsof", "-nP", "-iUDP:319", "-iUDP:320").Output()
	for i, l := range strings.Split(string(out), "\n") {
		if f := strings.Fields(l); i > 0 && len(f) > 1 {
			return fmt.Sprintf(" %s (process %s) is using them.", f[0], f[1])
		}
	}
	return ""
}

// startAsAdmin runs the clock with administrator rights after macOS asks for them.
// A small watcher ends it when Chordus ends.
func (c *clockDaemon) startAsAdmin(engine, tmp string) error {
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("only available on a Mac")
	}
	c.stop()
	logf := filepath.Join(tmp, "clock.log")
	os.Remove(logf)
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	sh := fmt.Sprintf(`(%s --ptp-daemon >%s 2>&1 & d=$!; while kill -0 %d 2>/dev/null && kill -0 $d 2>/dev/null; do sleep 1; done; kill $d) >/dev/null 2>&1 &`,
		q(engine), q(logf), os.Getpid())
	as := `do shell script "` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(sh) + `" with administrator privileges with prompt "Chordus needs to start the clock that keeps your speakers in sync."`
	if out, err := exec.Command("/usr/bin/osascript", "-e", as).CombinedOutput(); err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	for range 50 {
		time.Sleep(100 * time.Millisecond)
		if b, _ := os.ReadFile(logf); strings.Contains(string(b), "daemon up:") {
			c.mu.Lock()
			c.ready, c.asRoot, c.errMsg = true, true, ""
			c.mu.Unlock()
			return nil
		}
	}
	return fmt.Errorf("the clock did not start.%s", portOwner())
}

func (c *clockDaemon) stop() {
	c.mu.Lock()
	cmd := c.cmd
	if !c.asRoot {
		c.ready = false
	}
	c.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		cmd.Process.Signal(syscall.SIGTERM)
	}
}
