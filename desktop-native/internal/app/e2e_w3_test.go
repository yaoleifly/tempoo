//go:build e2e

package app

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// w3: the retro themes' chrome, shot as w3-out/w3-ref.mjs shoots the
// Electron references: a thread (focused and blurred), a menu, the project
// sidebar's Explorer tree (open and with a folder closed) and the settings
// property sheet, for win98, winxp, longhorn and longhorn-dark.
func TestE2EW3Retro(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	llm := fakeLLM(t)
	x := &sbE2E{t: t, base: base, ids: map[string]string{}}
	x.req("POST", "/api/providers", map[string]any{"id": "fake", "name": "Fake", "type": "custom", "apiKey": "x", "baseURL": llm, "enabled": true, "models": []string{"fake-1"}, "apiFormat": "openai-chat"})
	x.req("PUT", "/api/settings", map[string]any{"chat": map[string]any{"defaultModel": "fake:fake-1", "autoGenerateTitle": false}, "onboarding": map[string]any{"dismissed": true, "permissionsDismissed": true}})
	for _, d := range []string{"alma-app", "notes"} {
		_ = os.MkdirAll("/tmp/w3ref/"+d, 0o755)
	}
	wsA := x.req("POST", "/api/workspaces", map[string]any{"path": "/tmp/w3ref/alma-app", "name": "alma-app"})["id"]
	wsB := x.req("POST", "/api/workspaces", map[string]any{"path": "/tmp/w3ref/notes", "name": "notes"})["id"]
	for _, s := range []struct {
		title string
		ws    any
	}{{"Parser cleanup", wsA}, {"Benchmark runs", wsA}, {"Fix login bug", wsA}, {"Grocery list", wsB}, {"Reading notes", wsB}, {"Weekly planning", nil}} {
		body := map[string]any{"title": s.title, "model": "fake:fake-1"}
		if s.ws != nil {
			body["workspaceId"] = s.ws
		}
		x.ids[s.title], _ = x.req("POST", "/api/threads", body)["id"].(string)
		time.Sleep(30 * time.Millisecond)
	}
	x.req("PUT", "/api/settings", map[string]any{"ui": map[string]any{"sidebarMode": "simple"}})

	x.p = &pump{ch: make(chan func(), 4096)}
	x.a = New()
	x.a.post = x.p.post
	x.tt = ui.NewTester(x.a.View, 1280, 820)
	x.tt.SetScale(2)
	x.a.Connect(base)
	defer x.a.Close()
	x.p.until(t, "connect + threads", 20*time.Second, x.tt, func() bool {
		return x.a.connected && x.a.threadsReady && x.a.settingsTree != nil && len(x.a.models) > 0
	})
	x.wait(800 * time.Millisecond)
	x.a.send("Say hi")
	x.p.until(t, "thread created", 10*time.Second, x.tt, func() bool { return x.a.current != "" })
	thread := x.a.current
	x.p.until(t, "reply", 30*time.Second, x.tt, func() bool { return !x.a.generating[thread] })
	x.wait(800 * time.Millisecond)

	st := ui.NewTester(x.a.SettingsView, 980, 740)
	st.SetScale(2)
	settle := func(tt *ui.Tester, d time.Duration) {
		for i := time.Duration(0); i < d; i += 8 * time.Millisecond {
			select {
			case fn := <-x.p.ch:
				fn()
			default:
			}
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
		}
	}

	// The last two: a modern scheme wearing a retro chrome through its
	// style (tc_style.go), bevels and band in the scheme's own colours.
	for _, th := range []struct{ name, scheme, wear string }{{"win98", "light", ""}, {"winxp", "light", ""}, {"longhorn", "light", ""}, {"longhorn-dark", "dark", ""},
		{"win98", "light", "everforest_light"}, {"winxp", "dark", "catppuccin"}} {
		pick := th.name
		if th.wear != "" {
			pick = th.wear
		}
		light, dark := "one_light", "onedark"
		if th.scheme == "light" {
			light = pick
		} else {
			dark = pick
		}
		tc := map[string]any{"lightTheme": light, "darkTheme": dark}
		if th.wear != "" {
			tc["styles"] = map[string]any{th.wear: map[string]any{"chrome": th.name, "square": false, "font": ""}}
		}
		x.req("PUT", "/api/settings", map[string]any{"general": map[string]any{"theme": th.scheme}, "themeConfig": tc, "ui": map[string]any{"sidebarMode": "simple"}})
		x.a.loadSettings(x.a.client)
		x.tt.SetDark(th.scheme == "dark")
		st.SetDark(th.scheme == "dark")
		x.wait(300 * time.Millisecond)  // apply the fetched tree first
		settle(st, 50*time.Millisecond) // then sw.local takes it
		x.wait(900 * time.Millisecond)
		if got := x.a.gwmRetroName(th.scheme == "dark"); got != th.name {
			t.Fatalf("retro name = %q, want %q", got, th.name)
		}
		label := th.name
		if th.wear != "" {
			label = th.wear + "-as-" + th.name
		}
		sh := func(n string) { x.shot("w3-" + label + "-" + n) }

		x.a.navigate("")
		x.reset()
		sh("1-home")
		x.a.navigate(thread)
		x.reset()
		x.wait(600 * time.Millisecond)
		sh("2-thread")
		gwmNilFlags.blurred = true
		x.wait(300 * time.Millisecond)
		sh("3-blurred")
		gwmNilFlags.blurred = false
		x.wait(300 * time.Millisecond)

		if cx, cy, ok := x.row("Weekly planning"); ok {
			x.tt.RightClickAt(cx+fa7W3MenuDX, cy+fa7W3MenuDY) // fa7: where Playwright's text click lands
			x.wait(500 * time.Millisecond)
			sh("4-menu")
			x.reset()
		}

		x.setMode("project", nil)
		x.tt.Move(700, 500)
		x.wait(600 * time.Millisecond)
		sh("5-project")
		if has := strings.Contains(strings.Join(x.tt.Texts(), "\n"), "3 projects"); has != (th.name != "longhorn-dark") { // longhorn-dark has none
			t.Errorf("%s: Explorer status bar shown = %v (texts %q)", th.name, has, x.tt.Texts())
		}
		if r, ok := x.tt.Find("notes"); ok {
			x.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			x.tt.Move(700, 500)
			x.wait(700 * time.Millisecond)
			sh("6-project-collapsed")
			x.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			x.wait(500 * time.Millisecond)
		}
		x.setMode("simple", nil)

		x.a.sw.tab = "general"
		settle(st, 900*time.Millisecond)
		shot(t, st, "w3-"+label+"-7-settings")
		if _, ok := st.Find("Activity recorder"); !ok {
			t.Errorf("%s: no tab strip", th.name)
		}
		if r, ok := st.Find("Channels"); ok {
			st.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			st.Move(500, 600)
			settle(st, 900*time.Millisecond)
			shot(t, st, "w3-"+label+"-8-settings-tab3")
			if x.a.sw.tab != "channels" {
				t.Errorf("%s: tab click went to %q", th.name, x.a.sw.tab)
			}
		}
		if r, ok := st.Find("Providers"); ok {
			st.Move(r.X+r.W/2, r.Y+r.H/2)
			settle(st, 300*time.Millisecond)
			shot(t, st, "w3-"+label+"-9-settings-hover")
		}
	}
}
