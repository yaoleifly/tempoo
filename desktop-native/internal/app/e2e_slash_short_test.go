//go:build e2e

package app

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// In a short window the composer's slash picker stays inside it, and its
// rows stay reachable (after T3Code's #37179), on the home screen and in a
// thread, whose composer sits at the bottom.
func TestE2ESlashShortWindow(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	for _, n := range []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta", "eta", "theta", "iota", "kappa"} {
		cmpE2EPost(t, "POST", base+"/api/prompts", map[string]any{"name": "p-" + n, "content": "prompt " + n}, 409)
	}
	prov := map[string]any{
		"id": "fake", "name": "Fake", "type": "custom", "apiKey": "x", "baseURL": cmpSlowLLM(t),
		"enabled": true, "models": []string{"fake-1"}, "apiFormat": "openai-chat",
	}
	cmpE2EPost(t, "POST", base+"/api/providers", prov, 400, 409, 500)
	cmpE2EPost(t, "PUT", base+"/api/providers/fake", prov)
	if err := api.NewClient(base).UpdateSettings(context.Background(), map[string]any{"chat": map[string]any{"defaultModel": "fake:fake-1"}}); err != nil {
		t.Fatal(err)
	}
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	const W, H = 1100, 420
	tt := ui.NewTester(a.View, W, H)
	tt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	p.until(t, "connect", 20*time.Second, tt, func() bool { return a.connected && a.threadsReady && len(a.cmp.prompts) > 0 && len(a.models) > 0 && a.defaultModel != "" })
	check := func(where string) {
		t.Helper()
		rr, ok := tt.Find("Add files and more")
		if !ok {
			t.Fatalf("%s: no composer: %v", where, tt.Texts())
		}
		pause := func(d time.Duration) {
			end := time.Now().Add(d)
			p.until(t, "pause", d+5*time.Second, tt, func() bool { return time.Now().After(end) })
		}
		pause(300 * time.Millisecond)
		tt.ClickAt(rr.X+60, rr.Y-40) // the text box, over the toolbar
		tt.Move(700, 60)
		tt.Advance(100 * time.Millisecond)
		tt.Key(ui.Cmd, ui.KeyA) // a draft left by another test
		tt.Key(0, ui.KeyBackspace)
		tt.Type("/")
		pause(200 * time.Millisecond)
		shot(t, tt, "slash-short-"+where+"-typed")
		for i := 0; ; i++ {
			if s := a.cmp.slash; s != nil && s.p.open && len(s.items) > 0 {
				break
			}
			if i > 300 {
				if s := a.cmp.slash; s != nil {
					t.Fatalf("%s: picker not open: key=%q text=%q match=%v open=%v items=%d prompts=%d", where, s.key, s.text, s.match, s.p.open, len(s.items), len(a.cmp.prompts))
				}
				t.Fatalf("%s: no picker state", where)
			}
			pause(16 * time.Millisecond)
		}
		tt.Advance(600 * time.Millisecond)
		s := a.cmp.slash
		hdr, ok := tt.Find(s.header)
		shot(t, tt, "slash-short-"+where)
		if !ok || hdr.Y < 0 {
			t.Errorf("%s: picker header off the window: %+v ok=%v", where, hdr, ok)
		}
		// Every row is reachable: walk to the last with the keyboard.
		for range s.items {
			tt.Key(0, ui.KeyDown)
		}
		tt.Key(0, ui.KeyUp)
		tt.Advance(400 * time.Millisecond)
		last := s.items[len(s.items)-1].label
		if r, ok := tt.Find(last); !ok || r.H == 0 || r.Y < 0 || r.Y+r.H > H {
			t.Errorf("%s: last row %q not shown inside the window: %+v ok=%v", where, last, r, ok)
		}
		shot(t, tt, "slash-short-"+where+"-last")
		// A real pointer move still selects the row under it.
		prev := s.items[len(s.items)-2].label
		if r, ok := tt.Find(prev); ok && r.H > 0 {
			tt.Move(r.X+10, r.Y+r.H/2)
			pause(50 * time.Millisecond)
			tt.Move(r.X+14, r.Y+r.H/2)
			pause(50 * time.Millisecond)
			if s.sel != len(s.items)-2 {
				t.Errorf("%s: moving onto %q selected row %d", where, prev, s.sel)
			}
		}
		tt.Move(700, 60)
		tt.Key(0, ui.KeyEscape)
		tt.Key(0, ui.KeyBackspace)
		tt.Advance(400 * time.Millisecond)
	}
	check("home")
	th, err := a.client.CreateThread(context.Background(), map[string]any{"title": "Short window"})
	if err != nil {
		t.Fatal(err)
	}
	{
		a.openThread(th.ID)
		p.until(t, "thread open", 10*time.Second, tt, func() bool {
			ts := a.states[a.current]
			return ts != nil && ts.data != nil
		})
		tt.Advance(800 * time.Millisecond)
		check("thread")
	}
}
