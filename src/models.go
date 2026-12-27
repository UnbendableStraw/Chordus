package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The stem models are too big for the app. They are fetched once, when somebody wants to
// use Live and says so, and are kept in the support folder.

//go:embed models.json
var modelsJSON []byte

// modelsURL is where a release keeps the files. The release script sets it.
var modelsURL = ""

type modelFile struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type modelStore struct {
	dir   string // where they belong, empty when Chordus came with its own
	base  string
	files []modelFile
	total int64
	retry time.Duration // before the second try; it doubles from there

	mu   sync.Mutex
	busy bool
	done int64
	err  string
}

func newModelStore(helper []string, base string) *modelStore {
	m := &modelStore{base: base, retry: 2 * time.Second}
	if err := json.Unmarshal(modelsJSON, &m.files); err != nil {
		log.Print("models.json: ", err)
	}
	for _, f := range m.files {
		m.total += f.Size
	}
	m.dir = modelsMissing(helper)
	return m
}

// state is what the page needs to offer them, nil when they are here.
func (m *modelStore) state() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dir == "" {
		return nil
	}
	return map[string]any{"total": m.total, "done": m.done, "busy": m.busy, "error": m.err}
}

// start fetches the models in the background, unless that is under way.
func (m *modelStore) start() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dir == "" || m.busy {
		return nil
	}
	if m.base == "" {
		return errors.New("this copy of Chordus does not know where to get the stem models")
	}
	m.busy, m.err, m.done = true, "", 0
	go func() {
		err := m.fetch()
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.busy = false; err != nil {
			m.err = err.Error()
			log.Print("stem models: ", err)
			return
		}
		m.dir = ""
		log.Print("the stem models are here")
	}()
	return nil
}

// fetch gets what is still missing into a folder of its own, which takes its real name
// only when everything in it is right.
func (m *modelStore) fetch() error {
	part := m.dir + ".partial"
	if err := os.MkdirAll(part, 0o755); err != nil {
		return err
	}
	var have int64
	for _, f := range m.files {
		if st, err := os.Stat(filepath.Join(part, filepath.FromSlash(f.Name))); err == nil {
			have += st.Size()
		}
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(part, &fs); err == nil {
		if free, need := int64(fs.Bavail)*int64(fs.Bsize), m.total-have+200e6; free < need {
			return fmt.Errorf("there is not enough room on this Mac: the stem models need %d MB more", (need-free)/1e6+1)
		}
	}
	var before int64
	for _, f := range m.files {
		wait := m.retry
		for try := 1; ; try++ {
			err := m.get(f, part, before)
			if err == nil {
				break
			}
			if try == 5 {
				return fmt.Errorf("the download stopped: %w. Try again, it goes on where it left off", err)
			}
			time.Sleep(wait)
			wait *= 2
		}
		before += f.Size
	}
	return os.Rename(part, m.dir)
}

// get fetches one file, or the rest of it, and checks the whole.
func (m *modelStore) get(f modelFile, dir string, before int64) error {
	if !filepath.IsLocal(filepath.FromSlash(f.Name)) {
		return fmt.Errorf("a bad file name: %s", f.Name)
	}
	path := filepath.Join(dir, filepath.FromSlash(f.Name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()
	sum := sha256.New()
	at, err := io.Copy(sum, out)
	if err != nil {
		return err
	}
	again := func(why string) error { // nothing of it is worth keeping
		out.Truncate(0)
		return fmt.Errorf("%s %s", f.Name, why)
	}
	if at > f.Size {
		return again("is too long")
	}
	m.reach(before + at)
	if at < f.Size {
		// A release has no folders.
		req, err := http.NewRequest("GET", m.base+"/"+strings.ReplaceAll(f.Name, "/", "--"), nil)
		if err != nil {
			return err
		}
		if at > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", at))
		}
		resp, err := modelsClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusPartialContent && at > 0 &&
			strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", at)):
		case resp.StatusCode == http.StatusOK: // the whole file, whatever we asked for
			if at > 0 {
				if err := out.Truncate(0); err != nil {
					return err
				}
				if _, err := out.Seek(0, io.SeekStart); err != nil {
					return err
				}
				sum.Reset()
				at = 0
			}
		default:
			return fmt.Errorf("the server answered %s", resp.Status)
		}
		// A connection that has gone silent is closed, and the next try goes on from there.
		quiet := time.AfterFunc(modelsQuiet, func() { resp.Body.Close() })
		defer quiet.Stop()
		b := make([]byte, 1<<18)
		for {
			n, err := resp.Body.Read(b)
			quiet.Reset(modelsQuiet)
			if at += int64(n); at > f.Size {
				return again("is too long")
			}
			sum.Write(b[:n])
			if _, err := out.Write(b[:n]); err != nil {
				return err
			}
			m.reach(before + at)
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
		}
		if at < f.Size {
			return fmt.Errorf("%s ended early", f.Name)
		}
	}
	if hex.EncodeToString(sum.Sum(nil)) != f.SHA256 {
		return again("arrived damaged")
	}
	return out.Close()
}

func (m *modelStore) reach(n int64) { m.mu.Lock(); m.done = n; m.mu.Unlock() }

var (
	modelsQuiet  = 30 * time.Second
	modelsClient = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 30 * time.Second, TLSHandshakeTimeout: 15 * time.Second}}
)
