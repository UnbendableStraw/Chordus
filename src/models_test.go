package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// shop serves model files the way a release does, and can misbehave.
func shop(t *testing.T, bend func(w http.ResponseWriter, r *http.Request, body []byte) bool) (*modelStore, map[string][]byte, *[]string) {
	files := map[string][]byte{"model.json": []byte("{}"), "a.safetensors": bytes.Repeat([]byte("abc"), 200000), "vocals/b.safetensors": bytes.Repeat([]byte("xyz"), 100000)}
	var mu sync.Mutex
	asked := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		mu.Lock()
		*asked = append(*asked, name+" "+r.Header.Get("Range"))
		mu.Unlock()
		b, ok := files[strings.ReplaceAll(name, "--", "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if bend == nil || !bend(w, r, b) {
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
		}
	}))
	t.Cleanup(srv.Close)
	m := &modelStore{dir: filepath.Join(t.TempDir(), "model"), base: srv.URL, retry: time.Millisecond}
	for _, n := range []string{"a.safetensors", "model.json", "vocals/b.safetensors"} {
		h := sha256.Sum256(files[n])
		m.files = append(m.files, modelFile{n, int64(len(files[n])), hex.EncodeToString(h[:])})
		m.total += int64(len(files[n]))
	}
	return m, files, asked
}

func same(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	for n, want := range files {
		if got, err := os.ReadFile(filepath.Join(dir, n)); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s is not right: %d bytes, %v", n, len(got), err)
		}
	}
}

func TestModelsArrive(t *testing.T) {
	m, files, _ := shop(t, nil)
	dir := m.dir
	if err := m.start(); err != nil {
		t.Fatal(err)
	}
	for range 300 {
		if m.state() == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st := m.state(); st != nil {
		t.Fatalf("still going: %v", st)
	}
	same(t, dir, files)
	if _, err := os.Stat(dir + ".partial"); err == nil {
		t.Error("the partial folder is still there")
	}
}

// A connection that breaks goes on where it was, and one damaged file is fetched again.
func TestModelsBrokenDownload(t *testing.T) {
	var cut, hurt sync.Once
	m, files, asked := shop(t, func(w http.ResponseWriter, r *http.Request, b []byte) (did bool) {
		if strings.HasPrefix(r.URL.Path, "/a.") {
			cut.Do(func() {
				did = true
				w.Header().Set("Content-Length", "600000")
				w.Write(b[:250000])
			})
		}
		if strings.HasPrefix(r.URL.Path, "/vocals") {
			hurt.Do(func() { did = true; w.Write(bytes.Repeat([]byte("?"), len(b))) })
		}
		return did
	})
	dir := m.dir
	if err := m.fetch(); err != nil {
		t.Fatal(err)
	}
	same(t, dir, files)
	if got := strings.Join(*asked, "|"); got != "a.safetensors |a.safetensors bytes=250000-|model.json |vocals--b.safetensors |vocals--b.safetensors " {
		t.Errorf("asked for %s", got)
	}
}

// A server that will not send the rest sends everything, and that is fine too.
func TestModelsNoRange(t *testing.T) {
	m, files, _ := shop(t, func(w http.ResponseWriter, r *http.Request, b []byte) bool { w.Write(b); return true })
	dir := m.dir
	os.MkdirAll(dir+".partial", 0o755)
	os.WriteFile(filepath.Join(dir+".partial", "a.safetensors"), files["a.safetensors"][:1000], 0o644)
	if err := m.fetch(); err != nil {
		t.Fatal(err)
	}
	same(t, dir, files)
}

func TestModelsWrongFile(t *testing.T) {
	m, _, _ := shop(t, func(w http.ResponseWriter, r *http.Request, b []byte) bool {
		w.Write(bytes.Repeat([]byte("?"), len(b)))
		return true
	})
	if err := m.fetch(); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("took a wrong file: %v", err)
	}
	if _, err := os.Stat(m.dir); err == nil {
		t.Error("the folder looks complete")
	}
	m.files[0].Name = "../outside"
	if err := m.get(m.files[0], t.TempDir(), 0); err == nil {
		t.Error("wrote outside its folder")
	}
}

func TestModelsList(t *testing.T) {
	m := newModelStore(nil, "")
	if len(m.files) < 10 || m.total < 500e6 || m.state() != nil {
		t.Errorf("%d files, %d bytes", len(m.files), m.total)
	}
	names := map[string]bool{}
	for _, f := range m.files {
		names[f.Name] = true
		if len(f.SHA256) != 64 || f.Size <= 0 || strings.Contains(f.Name, "--") {
			t.Errorf("%+v", f)
		}
	}
	for _, n := range []string{"model.json", "vocals/model.json", "lead/model.json"} {
		if !names[n] {
			t.Errorf("%s is not in the list", n)
		}
	}
}
