package fsanswer

import (
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// lab is a guard over dir whose opens under dir/stuck wait for gate.
func lab(t *testing.T) (g *guard, dir string, gate chan struct{}, opens *atomic.Int32) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gate, opens = make(chan struct{}), &atomic.Int32{}
	stuck := filepath.Join(dir, "guarded", "stuck")
	g = &guard{
		places: func() []string { return []string{filepath.Join(dir, "guarded")} },
		open: func(p string) {
			opens.Add(1)
			if len(p) >= len(stuck) && p[:len(stuck)] == stuck {
				<-gate
			}
		},
	}
	for _, d := range []string{"guarded/ok", "guarded/stuck/a", "guarded/stuck/b", "free"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return g, dir, gate, opens
}

func TestSilentFolderIsWaitedForOnce(t *testing.T) {
	g, dir, gate, opens := lab(t)
	a := filepath.Join(dir, "guarded/stuck/a")
	began := time.Now()
	if g.answers(a, 80*time.Millisecond) {
		t.Fatal("a folder whose open never returned answered")
	}
	if d := time.Since(began); d < 80*time.Millisecond {
		t.Fatalf("gave up after %v, before its time", d)
	}
	// Nobody waits for it again, and it is not opened again.
	began = time.Now()
	for range 100 {
		if g.answers(a, time.Minute) {
			t.Fatal("answered while its open still waits")
		}
	}
	if d := time.Since(began); d > time.Second {
		t.Fatalf("100 more questions took %v", d)
	}
	if n := opens.Load(); n != 1 {
		t.Fatalf("%d opens, want 1", n)
	}
	// One beside it is tried, and only for a moment.
	began = time.Now()
	if g.answers(filepath.Join(dir, "guarded/stuck/b"), time.Minute) {
		t.Fatal("b answered")
	}
	if d := time.Since(began); d > 5*time.Second {
		t.Fatalf("b was waited for %v", d)
	}
	// One that does open is read as ever, in the same place.
	if !g.answers(filepath.Join(dir, "guarded/ok"), time.Minute) {
		t.Fatal("ok did not answer")
	}
	// Somebody pressed Allow (or Don't Allow).
	close(gate)
	for end := time.Now().Add(5 * time.Second); !g.answers(a, time.Second); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("still silent after its open returned")
		}
	}
}

func TestOnlyGuardedPlacesAreTried(t *testing.T) {
	g, dir, gate, opens := lab(t)
	defer close(gate)
	for _, p := range []string{"free", "missing", "guarded-not"} {
		if !g.answers(filepath.Join(dir, p), time.Minute) {
			t.Fatalf("%s did not answer", p)
		}
	}
	if n := opens.Load(); n != 0 {
		t.Fatalf("%d opens outside the guarded place", n)
	}
	if runtime.GOOS == "windows" {
		return // a link needs a right there
	}
	link := filepath.Join(dir, "free", "link")
	if err := os.Symlink(filepath.Join(dir, "guarded/stuck/a"), link); err != nil {
		t.Fatal(err)
	}
	if g.answers(link, 20*time.Millisecond) {
		t.Fatal("a link into the silent folder answered")
	}
}

func TestStuckOpensAreFew(t *testing.T) {
	g, dir, gate, opens := lab(t)
	defer close(gate)
	for i := range 40 {
		d := filepath.Join(dir, "guarded/stuck", "s"+string(rune('A'+i)))
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if g.answers(d, 20*time.Millisecond) {
			t.Fatal("answered")
		}
	}
	if n := opens.Load(); n != most {
		t.Fatalf("%d opens stuck, want %d", n, most)
	}
}

func BenchmarkAnswers(b *testing.B) {
	home, _ := os.UserHomeDir()
	for _, p := range []string{home, filepath.Join(home, "Downloads")} {
		b.Run(filepath.Base(p), func(b *testing.B) {
			for b.Loop() {
				Answers(p, time.Second)
			}
		})
	}
}
