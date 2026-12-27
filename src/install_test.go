package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func touch(t *testing.T, parts ...string) {
	t.Helper()
	f := filepath.Join(parts...)
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, nil, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestFindHelper(t *testing.T) {
	root := t.TempDir()
	support := filepath.Join(root, "support")
	exe := filepath.Join(root, "Applications", "Chordus.app", "Contents", "MacOS", "Chordus")
	if h := findHelper(exe, support); h != nil {
		t.Errorf("found a splitter that is not there: %v", h)
	}

	// Next to the app, with its models.
	beside := filepath.Join(root, "Applications", "live")
	touch(t, beside, "python", "bin", "python3")
	touch(t, beside, "split", "live.py")
	touch(t, beside, "model", "model.json")
	h := findHelper(exe, support)
	if len(h) == 0 || h[0] != filepath.Join(beside, "python", "bin", "python3") || slices.Contains(h, "--model") {
		t.Errorf("beside the app: %v", h)
	}
	if d := modelsMissing(h); d != "" {
		t.Errorf("models beside the app are reported missing: %s", d)
	}

	// Inside the app it comes first, and the models are in the support folder.
	inside := filepath.Join(root, "Applications", "Chordus.app", "Contents", "Resources", "live")
	touch(t, inside, "python", "bin", "python3")
	touch(t, inside, "split", "live.py")
	h = findHelper(exe, support)
	models := filepath.Join(support, "model")
	if len(h) == 0 || h[0] != filepath.Join(inside, "python", "bin", "python3") || h[len(h)-1] != models {
		t.Fatalf("inside the app: %v", h)
	}
	if d := modelsMissing(h); d != models {
		t.Errorf("missing models: got %q", d)
	}
	touch(t, models, "model.json")
	if d := modelsMissing(h); d != "" {
		t.Errorf("models are there but reported missing: %s", d)
	}
}

func TestOlder(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"1.7", "1.8", true}, {"1.8", "1.7", false}, {"1.7", "1.7", false}, {"1.9", "1.10", true}, {"1.7", "1.7.1", true}, {"2.0", "1.9", false}, {"1.7", "1.7.0", false}} {
		if got := older(c.a, c.b); got != c.want {
			t.Errorf("older(%q, %q) = %v", c.a, c.b, got)
		}
	}
}
