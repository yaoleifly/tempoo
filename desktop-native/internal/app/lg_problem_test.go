package app

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func problemShot(tt *ui.Tester, name string) {
	if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
		var b bytes.Buffer
		_ = png.Encode(&b, tt.Image())
		_ = os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o644)
	}
}

// Every reason reads as a sentence, in the words of the server's codes.
func TestLaunchProblemWords(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	i18n.SetLanguage("en")
	for want, p := range map[string]*herdr.LaunchProblem{
		"":                            nil,
		"agy isn't installed there":   {Code: "missing", Command: "agy models"},
		"agy models took too long":    {Code: "timeout", Command: "agy models"},
		"agy models listed no models": {Code: "empty", Command: "agy models", Detail: "No models"},
		"omp models --json failed":    {Code: "failed", Command: "omp models --json"},
		"omp models --json failed: addon is 19.8.6": {Code: "failed", Command: "omp models --json", Detail: "addon is 19.8.6"},
	} {
		if got := hdsLaunchProblem(herdr.AgentLaunch{Problem: p}); got != want {
			t.Errorf("%+v: %q, want %q", p, got, want)
		}
	}
}

// omp's list is empty: its unit's card and the Recruit form keep the text
// field and say why (Discord: jym — "can't pick a model").
func TestLegionModelProblem(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	var squad map[string]any
	_ = json.Unmarshal([]byte(lgFakeSquad), &squad)
	for _, sl := range squad["slots"].([]any) {
		if u := sl.(map[string]any)["unit"].(map[string]any); u["id"] == "u2" {
			u["agent"] = "omp"
		}
	}
	fs := &lgFakeServer{bodies: map[string]map[string]any{}, squads: []map[string]any{squad}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/herdr/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[],"launch":{"model":["--model","{model}"]},"problem":{"code":"failed","command":"omp models --json","detail":"pi_natives is 19.8.6, omp needs 19.8.11"}}`))
			return
		}
		fs.ServeHTTP(w, r)
	}))
	defer srv.Close()

	a := New()
	defer a.cancel()
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	a.sb.workspaces = []api.Workspace{{ID: "p1", Path: "/x/alma", Name: "alma"}}
	a.lg().place = "p1"
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(1000).Height(1000).Background(p.Background).Children(func() { a.lgPage(c, p) })
	}, 1000, 1000)
	tt.SetScale(2)
	run := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for !cond() {
			select {
			case fn := <-posted:
				fn()
			case <-deadline:
				t.Fatalf("timed out waiting for %s\n%s", what, strings.Join(tt.Texts(), "\n"))
			case <-time.After(5 * time.Millisecond):
			}
			tt.Frame()
		}
		tt.Advance(time.Second)
		tt.Frame()
	}
	const why = "omp models --json failed: pi_natives is 19.8.6, omp needs 19.8.11"
	tt.Frame()
	run("the squad", func() bool { return tt.HasText("Bolt") })
	if err := tt.Click("Bolt"); err != nil {
		t.Fatal(err)
	}
	run("the reason on the card", func() bool { return tt.HasText(why) })
	problemShot(tt, "legion-card.png")

	a.lgx().unit = ""
	run("the card gone", func() bool { return !tt.HasText(why) })
	a.lgx().recruit = lgRecruitForm{open: true, role: "eng", agent: "omp"}
	run("the reason in the form", func() bool { return tt.HasText(why) })
	problemShot(tt, "legion-recruit.png")
	a.lgx().recruit.agent = "alma"
	run("no reason for Alma's own", func() bool { return !tt.HasText(why) })
}

// The squad's folder goes with the ask, on its units' cards and in the Recruit
// form: one in WSL has the distro's omp, Windows has none (Discord: jym). A
// board's cards ask for theirs too.
func TestLegionModelsOfTheSquadsFolder(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if q := r.URL.Query(); r.URL.Path == "/api/herdr/models" && q.Get("agent") == "omp" && q.Get("cwd") == `\\wsl.localhost\Ubuntu\x y` {
			_, _ = w.Write([]byte(`{"models":[{"id":"acme/one","label":"One"}],"launch":{"model":["--model","{model}"]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"models":[],"problem":{"code":"missing","command":"omp models --json"}}`))
	}))
	defer srv.Close()
	a := New()
	defer a.cancel()
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	wait := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for !ok() {
			select {
			case fn := <-posted:
				fn()
			case <-deadline:
				t.Fatalf("timed out waiting for %s", what)
			case <-time.After(5 * time.Millisecond):
			}
		}
	}

	const inWsl = `\\wsl.localhost\Ubuntu\x y`
	st := a.lg()
	st.squads = []api.LegionSquad{
		{ID: "s1", Cwd: `C:\x`, Slots: []api.LegionSlot{{UnitID: "u1"}, {UnitID: "both"}}},
		{ID: "s2", Cwd: inWsl, Slots: []api.LegionSlot{{UnitID: "u2"}, {UnitID: "both"}}},
	}
	for _, c := range []struct{ open, unit, want string }{
		{"", "u2", inWsl}, {"", "both", `C:\x`}, {"", "", ""}, {"", "none", ""},
		{"s2", "both", inWsl}, {"s2", "u1", `C:\x`}, {"s2", "", inWsl}, {"s2", "none", inWsl},
	} {
		st.squadID = c.open
		if got := st.lgUnitCwd(c.unit); got != c.want {
			t.Errorf("squad %q open, unit %q: folder %q, want %q", c.open, c.unit, got, c.want)
		}
	}
	x := a.lgx()
	models := func(cwd string) int { l, _ := a.lgLaunch(x, cwd, "omp"); return len(l.Models) }
	wait("the squad's own omp", func() bool { return models(inWsl) == 1 })
	wait("why Windows has none", func() bool { l, _ := a.lgLaunch(x, `C:\x`, "omp"); return l.Problem != nil })

	bd := a.bdSt()
	bd.be = &herdr.Backend{Base: srv.URL, HTTP: srv.Client()}
	wait("the board's", func() bool { return len(a.bdAgentModels(bd, inWsl, "omp")) > 0 })
	if n := len(a.bdAgentModels(bd, `C:\x`, "omp")); n != 0 {
		t.Errorf("a board on Windows got %d of the distro's models", n)
	}
}

// The model menu of an agent with no list: a new chat's still offers Default,
// a running one's only says why, and typing a model by hand works in both.
func TestModelMenuProblem(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	a := New()
	defer a.cancel()
	p := theme.Light()
	picked := ""
	v := hdsPickerView{agent: "agy", setModel: func(m string) { picked = m }, opts: herdr.AgentLaunch{
		ModelArgs: []string{"--model", "{model}"}, Problem: &herdr.LaunchProblem{Code: "missing", Command: "agy models"}}}
	s := &hdsPicker{}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(340).Background(p.Background).Children(func() { a.hdsPickerModelList(c, p, s, &v) })
	}, 340, 220)
	tt.SetScale(2)
	tt.Frame()
	const why = "agy isn't installed there"
	if !tt.HasText(why) || tt.HasText("No models found") {
		t.Fatalf("a running chat's: %q", tt.Texts())
	}
	problemShot(tt, "menu-running.png")
	v.launch = true
	tt.Frame()
	if !tt.HasText(why) || !tt.HasText("Default model") {
		t.Fatalf("a new chat's: %q", tt.Texts())
	}
	problemShot(tt, "menu-new.png")
	s.search = "gemini-4-pro"
	tt.Frame()
	if err := tt.Click("Use “gemini-4-pro”"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	if picked != "gemini-4-pro" {
		t.Fatalf("picked %q", picked)
	}
	v.opts.Problem, s.search, v.launch = nil, "", false
	tt.Frame()
	if !tt.HasText("No models found") {
		t.Fatalf("with no reason: %q", tt.Texts())
	}
}
