//go:build e2e

package app

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// palSetE2E opens Alma on a fresh server with the palette's settings ready.
func palSetE2E(t *testing.T, dark bool) (*App, *ui.Tester, *pump, *api.Client) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	c := api.NewClient(base)
	if err := c.UpdateSettings(context.Background(), map[string]any{
		"general": map[string]any{"theme": map[bool]string{false: "light", true: "dark"}[dark]},
		"chat":    map[string]any{"streamResponse": true},
	}); err != nil {
		t.Fatal(err)
	}
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.View, 1280, 820)
	tt.SetScale(2)
	tt.SetDark(dark)
	a.Connect(base)
	t.Cleanup(a.Close)
	p.until(t, "connect", 20*time.Second, tt, func() bool { return a.connected && a.threadsReady && a.swTree() != nil })
	return a, tt, p, c
}

// TestE2EPalSettings: a search in the palette changes settings in place: a
// switch flips, a list opens over it and is picked from by key, a row
// unfolds, a theme card is put on, and what was changed is on the server.
func TestE2EPalSettings(t *testing.T) {
	for _, scheme := range []string{"light", "dark"} {
		t.Run(scheme, func(t *testing.T) {
			a, tt, p, c := palSetE2E(t, scheme == "dark")
			saved := func(what, path string, want any) {
				t.Helper()
				p.until(t, what, 10*time.Second, tt, func() bool {
					tt.Advance(100 * time.Millisecond)
					m, err := c.Settings(context.Background())
					if err != nil {
						return false
					}
					section, key, _ := strings.Cut(path, ".")
					var v map[string]any
					_ = json.Unmarshal(m[section], &v)
					return v[key] == want
				})
			}
			search := func(q string) {
				t.Helper()
				a.openPalette()
				tt.Frame()
				tt.Advance(500 * time.Millisecond)
				tt.Type(q)
				tt.Frame()
				tt.Advance(700 * time.Millisecond)
				tt.Frame()
			}
			shut := func() {
				a.closePalette()
				tt.Frame() // the palette comes in anew only after a frame without it
				tt.Advance(500 * time.Millisecond)
			}
			sel := func(value string) {
				t.Helper()
				if a.pal.rows[value].value == "" {
					t.Fatalf("no row %q in %v", value, palE2ERows(a))
				}
				a.pal.sel = value
				tt.Frame()
			}

			search("stream")
			t.Log("stream:", palE2ERows(a))
			shot(t, tt, "palset-"+scheme+"-1-stream")
			sel("toggle:chat.streamResponse")
			tt.Key(0, ui.KeyEnter)
			tt.Frame()
			if !a.pal.open {
				t.Fatal("a switch closed the palette")
			}
			saved("streaming off", "chat.streamResponse", false)
			shut()

			search("theme")
			t.Log("theme:", palE2ERows(a))
			shot(t, tt, "palset-"+scheme+"-2-theme")
			if err := tt.Click("Soft dark"); err != nil {
				t.Fatal(err)
			}
			tt.Advance(400 * time.Millisecond)
			if !a.pal.open {
				t.Fatal("a theme card closed the palette")
			}
			shot(t, tt, "palset-"+scheme+"-3-theme-picked")
			saved("soft dark", "general.theme", themeSoftDark)
			a.palPutTheme(scheme)
			saved("theme back", "general.theme", scheme)
			shut()

			for i, q := range []string{"model", "font", "language"} {
				search(q)
				t.Log(q+":", palE2ERows(a))
				shot(t, tt, "palset-"+scheme+"-"+string(rune('4'+i))+"-"+q)
				if i < 2 {
					shut()
				}
			}
			// The first list found opens on Enter, Esc closes it alone.
			var list string
			for _, v := range a.pal.order {
				_, anchor := palSettingAt(a.pal.rows[v])
				if spec, ok := a.pal.set.specs[anchor]; ok && spec.control != nil {
					sel(v)
					tt.Key(0, ui.KeyEnter)
					tt.Frame()
					tt.Advance(300 * time.Millisecond)
					if a.palMenuOpen() {
						list = v
						break
					}
				}
			}
			if list == "" {
				t.Fatalf("no list among %v", palE2ERows(a))
			}
			shot(t, tt, "palset-"+scheme+"-7-list")
			tt.Key(0, ui.KeyEscape)
			tt.Advance(300 * time.Millisecond)
			if a.palMenuOpen() || !a.pal.open {
				t.Fatalf("Esc: list open %v, palette open %v", a.palMenuOpen(), a.pal.open)
			}
			tt.Key(0, ui.KeyEscape)
			tt.Advance(500 * time.Millisecond)
			if a.pal.open {
				t.Fatal("Esc did not close the palette")
			}
			p.until(t, "a.sw given back", 10*time.Second, tt, func() bool {
				tt.Advance(50 * time.Millisecond)
				return !a.pal.set.borrowed
			})
		})
	}
}

// TestE2EPalSettingsMouse: the same by pointer. A control's click is not its
// row's and leaves the search typing; a press outside an open list, or Esc,
// closes the list and not the palette; ⌘↵ opens the setting's page.
func TestE2EPalSettingsMouse(t *testing.T) {
	a, tt, p, c := palSetE2E(t, false)
	body := strings.NewReader(`{"id":"fake","name":"Fake","type":"custom","apiKey":"x","baseURL":"http://127.0.0.1:9/v1","enabled":true,"models":["fake-1","fake-2"],"apiFormat":"openai-chat"}`)
	resp, err := http.Post(os.Getenv("ALMA_E2E_URL")+"/api/providers", "application/json", body)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	p.until(t, "models", 10*time.Second, tt, func() bool { return len(a.models) > 0 })
	step := func() { tt.Frame(); tt.Advance(400 * time.Millisecond); tt.Frame() }
	search := func(q string) {
		t.Helper()
		if a.pal.open {
			a.closePalette()
			step()
		}
		a.openPalette()
		step()
		tt.Type(q)
		step()
		step()
	}
	const right = 925 // the controls' column
	y := func(title string) float32 {
		t.Helper()
		r, ok := tt.Find(title)
		if !ok {
			t.Fatalf("no %q in %v", title, tt.Texts())
		}
		return r.Y + r.H/2
	}
	press := func(x, y float32) { // two frames, as a hand's
		tt.Move(x, y)
		tt.Press(x, y)
		tt.Frame()
		tt.Release(x, y)
		step()
	}

	search("stream")
	press(right, y("Streaming response"))
	if !a.pal.open || a.sw.on("chat.streamResponse") {
		t.Fatalf("switch: open %v, on %v", a.pal.open, a.sw.on("chat.streamResponse"))
	}
	tt.Type("i")
	step()
	if a.pal.query != "streami" {
		t.Errorf("typing after a click on the switch: query %q", a.pal.query)
	}

	search("language")
	press(right, y("Language"))
	if !a.palMenuOpen() {
		t.Fatal("the list did not open")
	}
	press(60, 760)
	if a.palMenuOpen() || !a.pal.open {
		t.Fatalf("a press outside: list %v, palette %v", a.palMenuOpen(), a.pal.open)
	}
	tt.Type("s")
	step()
	if a.pal.query != "languages" {
		t.Errorf("typing after the list closed: query %q", a.pal.query)
	}
	press(60, 760)
	if a.pal.open {
		t.Fatal("the backdrop did not close the palette")
	}

	search("tool model")
	tt.Key(0, ui.KeyEnter)
	step()
	shot(t, tt, "palset-mouse-1-model")
	if !a.pal.open || len(a.pal.set.unfolded) == 0 {
		t.Fatalf("Tool Model did not unfold: %v", palE2ERows(a))
	}
	p.until(t, "the models to pick from", 10*time.Second, tt, func() bool { return a.a2PickSt().loaded })
	step()
	ty := y("Tool model")
	press(700, ty+36)
	shot(t, tt, "palset-mouse-2-model-list")
	if !a.sw.toolPick.open {
		t.Fatal("the model list did not open")
	}
	tt.Key(0, ui.KeyEscape)
	step()
	if a.sw.toolPick.open || !a.pal.open {
		t.Fatalf("Esc: model list %v, palette %v", a.sw.toolPick.open, a.pal.open)
	}
	press(700, ty+36)
	if err := tt.Click("fake-2"); err != nil {
		t.Error(err)
	}
	step()
	shot(t, tt, "palset-mouse-3-model-picked")
	p.until(t, "tool model saved", 10*time.Second, tt, func() bool {
		tt.Advance(100 * time.Millisecond)
		m, _ := c.Settings(context.Background())
		return strings.Contains(string(m["toolModel"]), "fake-2")
	})

	search("code font")
	p.until(t, "the fonts", 20*time.Second, tt, func() bool {
		st := pageState[uiSPage](&a.sw, "ui")
		return st.fontsAsked && !st.fontsLoading
	})
	step()
	press(right, y("Code font"))
	shot(t, tt, "palset-mouse-4-font")
	if !a.pal.set.pop {
		t.Error("the font list did not open")
	}
	press(60, 760)
	if a.pal.set.pop || !a.pal.open {
		t.Fatalf("a press outside the font list: %v, palette %v", a.pal.set.pop, a.pal.open)
	}

	tt.SetRendering(false)
	for _, q := range []string{"zzzz", "model", "font", "e"} {
		search(q)
		from := time.Now()
		for range 40 {
			tt.Frame()
		}
		t.Logf("a frame with %q: %v, %d rows, %d controls", q, time.Since(from)/40, len(a.pal.order), len(a.pal.set.specs))
	}
	tt.SetRendering(true)

	search("stream")
	tt.Key(ui.Super, ui.KeyEnter)
	tt.Frame()
	if a.pal.open || a.sw.tab != "chat" {
		t.Fatalf("⌘↵: palette %v, tab %q", a.pal.open, a.sw.tab)
	}
}
