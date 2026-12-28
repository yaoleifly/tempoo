package herdrtranscript

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"
)

// A kept listing never hides a transcript written after it was taken:
// the folder's mtime moves, or it changed too lately to be kept.
func TestDirCacheSeesNewTranscripts(t *testing.T) {
	home := t.TempDir()
	old := time.Now().Add(-time.Hour)
	day := filepath.Join(home, ".codex", "sessions", "2026", "12", "20")
	pi := filepath.Join(home, ".pi", "agent", "sessions", "--code-x--")
	for _, d := range []string{day, pi} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	age := func(stamp time.Time, paths ...string) {
		for _, p := range paths {
			if err := os.Chtimes(p, stamp, stamp); err != nil {
				t.Fatal(err)
			}
		}
	}
	write := func(p string) {
		if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	codexID := "0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	piID := "0193a1b2-c3d4-7e5f-8a9b-aaaaaaaaaaaa"
	homes := []string{filepath.Join(home, ".codex")}
	age(old, day, pi)
	if got := FindCodexTranscript(codexID, homes); got != "" {
		t.Fatalf("codex before = %q", got)
	}
	if got := FindPiTranscript("id", piID, home); got != "" {
		t.Fatalf("pi before = %q", got)
	}

	// Written just now: the folder changed too lately to be kept.
	rollout := filepath.Join(day, "rollout-2026-12-20T01-02-03-"+codexID+".jsonl")
	write(rollout)
	session := filepath.Join(pi, "2026-12-20T01-02-03-000Z_"+piID+".jsonl")
	write(session)
	if got := FindCodexTranscript(codexID, homes); got != rollout {
		t.Fatalf("codex fresh = %q", got)
	}
	if got := FindPiTranscript("id", piID, home); got != session {
		t.Fatalf("pi fresh = %q", got)
	}

	// Kept once old; a second rollout moves the folder's mtime again.
	age(old.Add(time.Minute), day, pi, rollout)
	if got := FindCodexTranscript(codexID, homes); got != rollout {
		t.Fatalf("codex kept = %q", got)
	}
	newer := filepath.Join(day, "rollout-2026-12-20T05-06-07-"+codexID+".jsonl")
	write(newer)
	age(old.Add(2*time.Minute), day, newer)
	if got := FindCodexTranscript(codexID, homes); got != newer {
		t.Fatalf("codex newer = %q", got)
	}

	// A pi session found once and then moved: found where it went.
	if got := FindPiTranscript("id", piID, home); got != session {
		t.Fatalf("pi known = %q", got)
	}
	moved := filepath.Join(filepath.Dir(pi), "--code-y--", filepath.Base(session))
	if err := os.MkdirAll(filepath.Dir(moved), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(session, moved); err != nil {
		t.Fatal(err)
	}
	if got := FindPiTranscript("id", piID, home); got != moved {
		t.Fatalf("pi moved = %q", got)
	}
	if err := os.Remove(moved); err != nil {
		t.Fatal(err)
	}
	if got := FindPiTranscript("id", piID, home); got != "" {
		t.Fatalf("pi removed = %q", got)
	}

	// Removed: gone from the answer too.
	if err := os.Remove(newer); err != nil {
		t.Fatal(err)
	}
	age(old.Add(3*time.Minute), day)
	if got := FindCodexTranscript(codexID, homes); got != rollout {
		t.Fatalf("codex after remove = %q", got)
	}
}

// Codex's older day folders are taken from their kept listings between
// looks; the newest day and the one before it are looked at every time.
func TestOldCodexDaysAreLookedAtNowAndThen(t *testing.T) {
	home := t.TempDir()
	homes := []string{filepath.Join(home, ".codex")}
	dayOf := func(m, d string) string { return filepath.Join(home, ".codex", "sessions", "2026", m, d) }
	quiet := time.Now().Add(-3 * dirQuiet)
	days := []string{dayOf("11", "30"), dayOf("12", "09"), dayOf("12", "10"), dayOf("12", "11")}
	for _, d := range days {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	settle := func() {
		for _, d := range days {
			for ; d != home; d = filepath.Dir(d) {
				if err := os.Chtimes(d, quiet, quiet); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	settle()
	id := func(n int) string { return "0193a1b2-c3d4-7e5f-8a9b-00000000000" + strconv.Itoa(n) }
	rollout := func(n int) string { return filepath.Join(days[n], "rollout-2026-12-10T01-02-03-"+id(n)+".jsonl") }
	for n := range days {
		if got := FindCodexTranscript(id(n), homes); got != "" {
			t.Fatalf("day %d before: %q", n, got)
		}
	}
	for n := range days {
		if err := os.WriteFile(rollout(n), []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The two newest days at once, the ones before them when they are due.
	for n, want := range []string{"", "", rollout(2), rollout(3)} {
		if got := FindCodexTranscript(id(n), homes); got != want {
			t.Errorf("day %d: %q, want %q", n, got, want)
		}
	}
	dirCache.mu.Lock()
	for _, l := range dirCache.m {
		l.seen = l.seen.Add(-2 * dirRecheck)
	}
	dirCache.mu.Unlock()
	for n := range days {
		if got := FindCodexTranscript(id(n), homes); got != rollout(n) {
			t.Errorf("day %d, due: %q", n, got)
		}
	}
	// A new day, month or year is the newest at once.
	for _, d := range []string{dayOf("12", "12"), filepath.Join(home, ".codex", "sessions", "2027", "01", "01")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		nine := filepath.Join(d, "rollout-2027-01-01T01-02-03-"+id(9)+".jsonl")
		if err := os.WriteFile(nine, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := FindCodexTranscript(id(9), homes); got != nine {
			t.Errorf("new day: %q, want %q", got, nine)
		}
		if err := os.Remove(nine); err != nil {
			t.Fatal(err)
		}
	}
}

// DirNames is a folder's names from its kept listing, seen again as soon as
// the folder's time moves.
func TestDirNames(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions")
	if names, err := DirNames(dir); err == nil {
		t.Fatalf("a missing folder: %v", names)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	put := func(name string, at time.Time) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(dir, at, at); err != nil {
			t.Fatal(err)
		}
	}
	want := func(names ...string) {
		t.Helper()
		got, err := DirNames(dir)
		if err != nil || !slices.Equal(got, names) {
			t.Fatalf("names = %v (%v), want %v", got, err, names)
		}
	}
	put("20.json", old)
	want("20.json")
	want("20.json")
	put("10.json", old.Add(time.Second))
	want("10.json", "20.json")
	// Changed just now: read again each time, whatever the time says.
	now := time.Now()
	put("30.json", now)
	want("10.json", "20.json", "30.json")
	put("40.json", now)
	want("10.json", "20.json", "30.json", "40.json")
}
