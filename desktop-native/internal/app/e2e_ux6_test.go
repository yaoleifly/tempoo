//go:build e2e

package app

import (
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestE2EUx6: ⌘F on an empty search leads with the threads just visited,
// and ↵ goes straight back to the last one.
func TestE2EUx6(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.View, 1280, 820)
	tt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	p.until(t, "connect", 20*time.Second, tt, func() bool { return a.connected && a.threadsReady })
	var ids []string
	for _, title := range []string{"Refactor the parser", "Fix flaky upload test", "Release notes draft"} {
		th, err := a.client.CreateThread(a.ctx, map[string]any{"title": title})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, th.ID)
	}
	p.until(t, "threads", 10*time.Second, tt, func() bool { return a.threadByID(ids[2]) != nil })
	a.navigate(ids[0])
	tt.Frame()
	a.navigate(ids[1])
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyF)
	for _, dark := range []bool{false, true} {
		tt.SetDark(dark)
		for i := 0; i < 30; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
		name := "light"
		if dark {
			name = "dark"
		}
		shot(t, tt, "ux6-palette-"+name)
	}
	if !tt.HasText("Recent threads") {
		t.Fatalf("no Recent Threads: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.current != ids[0] {
		t.Fatalf("↵ opened %q, want %q", a.current, ids[0])
	}
}
