package herdrtranscript

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

// packCodex does to a rollout what Codex does to an old one.
func packCodex(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file+".zst", z.EncodeAll(b, nil), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file+".zst", st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	return file + ".zst"
}

func TestCodexRecordPacked(t *testing.T) {
	const id = "0f5c3c6e-1111-4111-8111-0a0b0c0d0e0f"
	home := filepath.Join(t.TempDir(), ".codex")
	homes := []string{home}
	day := filepath.Join(home, "sessions", "2026", "11", "02")
	// A later day, so the first one is among those looked at now and then.
	for _, d := range []string{day, filepath.Join(home, "sessions", "2026", "12", "25"), filepath.Join(home, "sessions", "2026", "12", "26")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-20 * 24 * time.Hour)
	age := func(paths ...string) {
		for _, p := range paths {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	plain := filepath.Join(day, "rollout-2026-11-02T10-00-00-"+id+".jsonl")
	text := `{"type":"a"}` + "\n" + `{"type":"b"}` + "\n"
	if err := os.WriteFile(plain, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	age(plain, day)
	want := func(when, file string, packed bool) {
		t.Helper()
		if f, p := FindCodexRecord(id, homes); f != file || p != packed {
			t.Fatalf("%s: record = %q %v", when, f, p)
		}
		if packed {
			file = ""
		}
		if f := FindCodexTranscript(id, homes); f != file {
			t.Fatalf("%s: transcript = %q", when, f)
		}
	}
	want("plain", plain, false)
	// Packed while the day's listing is kept, and resumed again: each is
	// found at once.
	zst := packCodex(t, plain)
	age(day)
	want("packed", zst, true)
	if err := os.WriteFile(plain, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(zst); err != nil {
		t.Fatal(err)
	}
	age(day)
	want("resumed", plain, false)

	// The plain rollout of a session is the one written to last.
	zst = packCodex(t, plain)
	newer := filepath.Join(day, "rollout-2026-11-02T11-00-00-"+id+".jsonl")
	if err := os.WriteFile(newer, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(newer, old.Add(-time.Hour), old.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := os.Chtimes(day, now, now); err != nil {
		t.Fatal(err)
	}
	dirCache.mu.Lock()
	dirCache.m = map[string]*dirListing{}
	dirCache.mu.Unlock()
	want("both", newer, false)

	// Looked into: a copy, made once; Codex's file stays.
	dir := filepath.Join(t.TempDir(), "copies")
	out, err := UnpackCodex(zst, dir)
	if err != nil || filepath.Base(out) != filepath.Base(plain) {
		t.Fatalf("%q %v", out, err)
	}
	if b, _ := os.ReadFile(out); string(b) != text {
		t.Fatalf("%q", b)
	}
	st, _ := os.Stat(out)
	if again, err := UnpackCodex(zst, dir); err != nil || again != out {
		t.Fatalf("%q %v", again, err)
	}
	if st2, _ := os.Stat(out); !st2.ModTime().Equal(st.ModTime()) {
		t.Fatal("unpacked twice")
	}
	if !exists(zst) {
		t.Fatal("Codex's file is gone")
	}
	// Copies of others: the ones not asked for in a day, and past the
	// sixth, go.
	for i, ago := range []time.Duration{1, 2, 3, 4, 5, 6, 30} {
		d := filepath.Join(dir, strings.Repeat(string(rune('a'+i)), 16))
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(d, now.Add(-ago*time.Hour), now.Add(-ago*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := UnpackCodex(zst, dir); err != nil {
		t.Fatal(err)
	}
	left, _ := os.ReadDir(dir)
	if len(left) != 6 || !exists(out) || exists(filepath.Join(dir, strings.Repeat("f", 16))) || exists(filepath.Join(dir, strings.Repeat("g", 16))) {
		t.Fatal(left)
	}

	// Not zstd at all: an error, and nothing left behind.
	bad := filepath.Join(day, "rollout-2026-11-02T12-00-00-"+id+".jsonl.zst")
	if err := os.WriteFile(bad, []byte("not packed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := UnpackCodex(bad, dir); err == nil {
		t.Fatal(out)
	}
	if left, _ := os.ReadDir(dir); len(left) != 6 {
		t.Fatal(left)
	}
}

func TestPackedLines(t *testing.T) {
	lines := func(text string, most, longest int64) (got []string, cut bool) {
		t.Helper()
		cut, err := packedLines(context.Background(), strings.NewReader(text), most, longest, func(line []byte) { got = append(got, string(line)) })
		if err != nil {
			t.Fatal(err)
		}
		return got, cut
	}
	big := strings.Repeat("x", 700_000)
	all, cut := lines("one\n\n"+big+"\ntwo\nnot done", 1<<30, 1<<20)
	if cut || !slices.Equal(all, []string{"one", big, "two"}) {
		t.Fatalf("%d lines, cut %v", len(all), cut)
	}
	// A line too long is passed over, the ones around it are not.
	if got, cut := lines("one\n"+big+"\ntwo\n", 1<<30, 300_000); cut || !slices.Equal(got, []string{"one", "two"}) {
		t.Fatalf("%d lines, cut %v", len(got), cut)
	}
	if got, cut := lines("one\ntwo\nthree\n", 5, 1<<20); !cut || !slices.Equal(got, []string{"one", "two"}) {
		t.Fatal(got, cut)
	}
	if got, cut := lines("one\ntwo\n", 8, 1<<20); cut || len(got) != 2 {
		t.Fatal(got, cut)
	}
}
