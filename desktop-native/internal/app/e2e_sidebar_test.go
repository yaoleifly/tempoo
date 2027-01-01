//go:build e2e

package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// sbE2E drives the sidebar shots, seeded as scratchpad sbref.mjs seeds the
// Electron references: two projects with threads, labels, favorites, a
// pinned favorite and a sidebar pin.
type sbE2E struct {
	t    *testing.T
	tt   *ui.Tester
	a    *App
	p    *pump
	base string
	ids  map[string]string
	lblA string
	lblB string

	sbHooks func() // puts back the hooks sbFakeExtras replaced
}

func (x *sbE2E) req(method, path string, body any) map[string]any {
	var r *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	} else {
		r = bytes.NewReader(nil)
	}
	rq, _ := http.NewRequest(method, x.base+path, r)
	rq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(rq)
	if err != nil {
		x.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out
}

// wait lets d pass on both clocks, pumping posted work.
// wait lets d pass on both clocks: the tester's, which the animations
// run on, in 8ms frames, and the wall's, for the server's replies. A slow
// frame must not leave an animation short of where the ref's is.
func (x *sbE2E) wait(d time.Duration) {
	end := time.Now().Add(d)
	var anim time.Duration
	for anim < d || time.Now().Before(end) {
		select {
		case fn := <-x.p.ch:
			fn()
		default:
		}
		if anim < d {
			x.tt.Advance(8 * time.Millisecond)
			anim += 8 * time.Millisecond
		}
		x.tt.Frame()
		time.Sleep(2 * time.Millisecond)
	}
}

// step advances only the tester's clock (animation frames).
func (x *sbE2E) step(d time.Duration) {
	x.tt.Advance(d)
	x.tt.Frame()
}

func (x *sbE2E) shot(name string) { shot(x.t, x.tt, name) }

func (x *sbE2E) reset() {
	x.tt.Key(0, ui.KeyEscape)
	x.tt.Move(700, 400)
	x.wait(400 * time.Millisecond)
}

func (x *sbE2E) row(title string) (float32, float32, bool) {
	r, ok := x.tt.Find(title)
	if !ok || r.X > 270 {
		return 0, 0, false
	}
	return r.X + r.W/2, r.Y + r.H/2, true
}

func (x *sbE2E) setMode(mode string, extra map[string]any) {
	s := x.req("GET", "/api/settings", nil)
	u, _ := s["ui"].(map[string]any)
	if u == nil {
		u = map[string]any{}
	}
	u["sidebarMode"] = mode
	for k, v := range extra {
		u[k] = v
	}
	x.req("PUT", "/api/settings", map[string]any{"ui": u})
	x.a.loadSettings(x.a.client)
	x.wait(900 * time.Millisecond)
}

func TestE2ESidebar(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	llm := fakeLLM(t)
	x := &sbE2E{t: t, base: base, ids: map[string]string{}}
	x.req("POST", "/api/providers", map[string]any{"id": "fake", "name": "Fake", "type": "custom", "apiKey": "x", "baseURL": llm, "enabled": true, "models": []string{"fake-1"}, "apiFormat": "openai-chat"})
	x.req("PUT", "/api/settings", map[string]any{"chat": map[string]any{"defaultModel": "fake:fake-1", "autoGenerateTitle": false}, "onboarding": map[string]any{"dismissed": true, "permissionsDismissed": true}})

	for _, d := range []string{"alma-app", "notes", "empty-proj"} { // p1: real dirs, so opening a project thread doesn't toast ENOENT
		_ = os.MkdirAll("/tmp/sbref/"+d, 0o755)
	}
	wsA := x.req("POST", "/api/workspaces", map[string]any{"path": "/tmp/sbref/alma-app", "name": "alma-app"})["id"]
	wsB := x.req("POST", "/api/workspaces", map[string]any{"path": "/tmp/sbref/notes", "name": "notes"})["id"]
	x.req("POST", "/api/workspaces", map[string]any{"path": "/tmp/sbref/empty-proj", "name": "empty-proj"})
	x.lblA, _ = x.req("POST", "/api/thread-labels", map[string]any{"name": "Work", "color": "#3b82f6"})["id"].(string)
	x.lblB, _ = x.req("POST", "/api/thread-labels", map[string]any{"name": "Personal", "color": "#22c55e"})["id"].(string)
	type seedRow struct {
		title  string
		ws     any
		fav    bool
		status string
		labels []string
	}
	seed := []seedRow{
		{"Release checklist", nil, false, "done", nil},
		{"Old idea 1", wsA, false, "archived", nil},
		{"Old idea 2", wsA, false, "inbox", nil},
		{"Parser cleanup", wsA, false, "todo", []string{x.lblA}},
		{"Benchmark runs", wsA, false, "in_progress", []string{x.lblA}},
		{"Grocery list", wsB, false, "inbox", []string{x.lblB}},
		{"Fix login bug", wsA, true, "todo", []string{x.lblA}},
		{"Design review notes", wsA, false, "inbox", nil},
		{"Reading notes", wsB, true, "inbox", []string{x.lblB}},
		{"Refactor sidebar", wsA, false, "in_progress", nil},
		{"Weekly planning", nil, false, "inbox", nil},
		{"Plan the launch", wsA, true, "todo", []string{x.lblA, x.lblB}},
	}
	for _, s := range seed {
		body := map[string]any{"title": s.title, "model": "fake:fake-1"}
		if s.ws != nil {
			body["workspaceId"] = s.ws
		}
		id, _ := x.req("POST", "/api/threads", body)["id"].(string)
		x.ids[s.title] = id
		labels := s.labels
		if labels == nil {
			labels = []string{}
		}
		patch := map[string]any{"skipUpdatedAt": true, "metadata": map[string]any{"gtdStatus": s.status, "labelIds": labels}}
		if s.fav {
			patch["isFavorited"] = true
		}
		x.req("PUT", "/api/threads/"+id, patch)
		time.Sleep(30 * time.Millisecond)
	}
	x.req("PUT", "/api/threads/"+x.ids["Plan the launch"], map[string]any{"isFavoritePinned": true, "favoritePinnedOrder": 1, "skipUpdatedAt": true})
	x.req("PUT", "/api/threads/"+x.ids["Weekly planning"]+"/sidebar-pin", map[string]any{"slot": 1})
	x.req("PUT", "/api/settings", map[string]any{"ui": map[string]any{"sidebarMode": "simple"}})

	x.p = &pump{ch: make(chan func(), 4096)}
	x.a = New()
	x.a.post = x.p.post
	x.tt = ui.NewTester(x.a.View, 1280, 820)
	x.tt.SetScale(2)
	x.a.Connect(base)
	defer x.a.Close()
	x.p.until(t, "connect + threads", 20*time.Second, x.tt, func() bool {
		return x.a.connected && x.a.threadsReady && x.a.settingsTree != nil
	})
	x.wait(1500 * time.Millisecond)

	for _, scheme := range []string{"light", "dark"} {
		x.tt.SetDark(scheme == "dark")
		x.a.navigate("")
		x.reset()
		sbE2ERun(x, scheme)
	}
	_ = api.NewThreadTitle
	_ = fmt.Sprint
}

// at moves the pointer to a sidebar row's center.
func (x *sbE2E) at(title string) (float32, float32) {
	cx, cy, ok := x.row(title)
	if !ok {
		x.t.Logf("row %q not found", title)
	}
	return cx, cy
}

func (x *sbE2E) hover(title string) {
	cx, cy := x.at(title)
	x.tt.Move(cx, cy)
	x.wait(400 * time.Millisecond)
}

func (x *sbE2E) rclick(title string) {
	cx, cy := x.at(title)
	x.tt.Move(cx, cy)
	x.tt.RightClickAt(cx, cy)
}

func (x *sbE2E) click(title string, mods ui.Modifiers) {
	cx, cy := x.at(title)
	x.tt.Move(cx, cy)
	x.tt.ClickAtWith(mods, cx, cy)
}

// clickText clicks visible text anywhere (menu items, dialog buttons).
func (x *sbE2E) clickText(s string) {
	if err := x.tt.Click(s); err != nil {
		x.t.Logf("click %q: %v", s, err)
	}
}

func (x *sbE2E) frames(name string, times []int) {
	prev := 0
	for _, t := range times {
		x.step(time.Duration(t-prev) * time.Millisecond)
		prev = t
		x.shot(name + "-" + strconv.Itoa(t))
	}
	x.wait(700 * time.Millisecond)
}

func sbE2ERun(x *sbE2E, scheme string) {
	sh := func(n string) { x.shot(scheme + "-" + n) }
	light := scheme == "light"
	// ---------- Simple ----------
	x.setMode("simple", nil)
	x.a.navigate("")
	x.reset()
	sh("sb-simple-home")
	if light {
		x.hover("Fix login bug")
		sh("sb-simple-hover")
		_, cy := x.at("Fix login bug")
		// The delete button sits at the row's end: the row's right edge
		// (card 9.1 + border 1 + list padding 6.5 + 241) less 4.8 and half
		// its 20.5 width.
		bx := float32(257.6 - 4.8 - 10.25)
		x.tt.Move(bx, cy)
		x.wait(100 * time.Millisecond)
		x.tt.ClickAt(bx, cy)
		x.wait(400 * time.Millisecond)
		sh("sb-simple-armed")
		x.reset()
		x.wait(3500 * time.Millisecond)
	}
	x.click("Plan the launch", 0)
	x.wait(800 * time.Millisecond)
	x.tt.Move(700, 400)
	x.wait(400 * time.Millisecond)
	sh("sb-simple-active")
	p1RclickAt(x, "Plan the launch", 87.5, 100.3) // p1: Playwright's title-centre point
	x.wait(400 * time.Millisecond)
	sh("sb-simple-menu")
	if light {
		// The row's own delete pill is also labeled "Delete": click the
		// menu item under Select Mode (26 + 1.625 + the separator's 5.875).
		if r, ok := x.tt.Find("Select Mode"); ok {
			x.tt.Move(r.X+r.W/2, r.Y+r.H/2+33.5)
			x.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2+33.5)
		} else {
			x.t.Logf("Select Mode not found")
		}
		x.wait(500 * time.Millisecond)
		sh("sb-simple-delete-confirm")
		x.clickText("Cancel")
		x.wait(500 * time.Millisecond)
		x.reset()
		x.rclick("Reading notes")
		x.wait(300 * time.Millisecond)
		x.clickText("Select Mode")
		x.wait(300 * time.Millisecond)
		x.click("Grocery list", ui.Shift)
		x.wait(400 * time.Millisecond)
		x.tt.Move(700, 400)
		x.wait(300 * time.Millisecond)
		sh("sb-simple-select")
		x.rclick("Grocery list")
		x.wait(400 * time.Millisecond)
		sh("sb-simple-batch-menu") // Archive Selected
		x.tt.Key(0, ui.KeyEscape)
		x.wait(300 * time.Millisecond)
		x.clickText("Delete")
		x.wait(500 * time.Millisecond)
		sh("sb-simple-batch-confirm")
		x.clickText("Cancel")
		x.wait(300 * time.Millisecond)
		x.a.selectMode, x.a.selected = false, map[string]bool{}
		x.reset()
		x.click("Plan the launch", 0)
		x.step(60 * time.Millisecond)
		x.click("Plan the launch", 0)
		x.wait(500 * time.Millisecond)
		sh("sb-simple-rename")
		x.tt.Key(0, ui.KeyEscape)
		x.wait(300 * time.Millisecond)
		x.tt.Move(700, 400)
		x.tt.Key(ui.Cmd, ui.KeyB)
		x.tt.Frame()
		x.frames(scheme+"-sb-collapse", []int{100, 250, 400})
		x.wait(400 * time.Millisecond)
		sh("sb-collapsed")
		x.tt.Key(ui.Cmd, ui.KeyB)
		x.tt.Frame()
		x.frames(scheme+"-sb-expand", []int{100, 250, 400})
		x.reset()
		x.rclick("Fix login bug")
		x.tt.Frame()
		x.frames(scheme+"-sb-menu-in", []int{50, 100})
		x.reset()
	}

	// ---------- Project ----------
	x.setMode("project", nil)
	x.a.navigate("")
	x.reset()
	sh("sb-project-home")
	if light {
		x.hover("alma-app")
		sh("sb-project-header-hover")
		x.rclick("alma-app")
		x.wait(400 * time.Millisecond)
		sh("sb-project-header-menu") // Archive All
		x.tt.Key(0, ui.KeyEscape)
		x.wait(300 * time.Millisecond)
		x.reset()
		x.hover("Refactor sidebar")
		sh("sb-project-row-hover")
		p1RclickAt(x, "Refactor sidebar", 94.1, 336.8) // p1: Playwright's title-centre point
		x.wait(400 * time.Millisecond)
		sh("sb-project-menu")
		x.reset()
		if r, ok := x.tt.Find("Show all"); ok {
			x.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		} else {
			for _, t := range x.tt.Texts() {
				if strings.HasPrefix(t, "Show all") {
					x.clickText(t)
					break
				}
			}
		}
		x.wait(700 * time.Millisecond)
		x.tt.Move(700, 400)
		x.wait(300 * time.Millisecond)
		sh("sb-project-revealed")
		x.clickText("Show recent only")
		x.wait(500 * time.Millisecond)
		x.click("alma-app", 0)
		x.wait(800 * time.Millisecond)
		x.tt.Move(700, 400)
		x.wait(300 * time.Millisecond)
		sh("sb-project-group-collapsed")
		x.click("alma-app", 0)
		x.wait(800 * time.Millisecond)
	}

	// ---------- GTD ----------
	x.setMode("gtd", map[string]any{"gtdSidebarSections": map[string]any{"favorites": true, "inbox": true, "todo": true, "labels": map[string]any{x.lblA: true}}})
	x.a.navigate("")
	x.reset()
	sh("sb-gtd-home")
	if light {
		x.rclick("Parser cleanup")
		x.wait(400 * time.Millisecond)
		sh("sb-gtd-menu")
		if r, ok := x.tt.Find("Set Status"); ok {
			x.tt.Move(r.X+r.W/2, r.Y+r.H/2)
		}
		x.wait(500 * time.Millisecond)
		sh("sb-gtd-menu-status")
		x.reset()
		x.rclick("Labels")
		x.wait(400 * time.Millisecond)
		sh("sb-gtd-labels-menu")
		if r, ok := x.tt.Find("Add label"); ok {
			x.tt.Move(r.X+r.W/2, r.Y+r.H/2)
			x.wait(50 * time.Millisecond)
			x.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		} else {
			x.t.Logf("Add Label not found")
		}
		x.wait(600 * time.Millisecond)
		sh("sb-gtd-label-dialog")
		x.reset()
	}
	x.setMode("simple", nil)
}
