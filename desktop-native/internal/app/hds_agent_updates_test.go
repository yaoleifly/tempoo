package app

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// hdsVersionsFake is an Alma that knows its agents' versions: an update
// asked for waits, runs and is done, a step each time the list is asked.
type hdsVersionsFake struct {
	hdsAgentsFake
	vmu    sync.Mutex
	agents []api.AgentVersion
	posts  [][]string
	steps  bool // take a step at each question
	broken string
}

func (f *hdsVersionsFake) serve(w http.ResponseWriter, r *http.Request) bool {
	switch r.URL.Path {
	case "/api/herdr/agents/versions":
		f.vmu.Lock()
		defer f.vmu.Unlock()
		if f.steps {
			f.step()
		}
	case "/api/herdr/agents/update":
		var body struct{ Kinds []string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.vmu.Lock()
		defer f.vmu.Unlock()
		f.posts = append(f.posts, body.Kinds)
		for i := range f.agents {
			if slices.Contains(body.Kinds, f.agents[i].Kind) {
				f.agents[i].Phase, f.agents[i].Code = "queued", ""
			}
		}
	default:
		return f.hdsAgentsFake.serve(w, r)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"agents": f.agents})
	return true
}

func (f *hdsVersionsFake) step() {
	for i := range f.agents {
		v := &f.agents[i]
		switch v.Phase {
		case "queued":
			v.Phase = "updating"
			return
		case "updating", "installing":
			if v.Kind == f.broken {
				f.broken = ""
				v.Phase, v.Code, v.Error = "failed", "network", "curl: (6) Could not resolve host"
				return
			}
			v.Phase, v.Installed, v.Version, v.Update = "", true, v.Latest, false
			return
		}
	}
}

func (f *hdsVersionsFake) asked() [][]string {
	f.vmu.Lock()
	defer f.vmu.Unlock()
	return append([][]string(nil), f.posts...)
}

func hdsVersionsAgents() []api.AgentVersion {
	return []api.AgentVersion{
		{Kind: "claude", Name: "Claude Code", Installed: true, Installable: true, Version: "2.1.332", Latest: "2.1.358", Update: true},
		{Kind: "codex", Name: "Codex", Installed: true, Installable: true, Version: "0.180.0", Latest: "0.180.0"},
		{Kind: "amp", Name: "Amp", Installed: true, Installable: true, Version: "0.0.1797912038", Latest: "0.0.1798228844", Update: true},
		{Kind: "omp", Name: "OMP", Installed: true},
		{Kind: "agy", Name: "Antigravity", Installable: true, Latest: "1.6.4"},
	}
}

func newHdsVersions(t *testing.T, f *hdsVersionsFake, dark bool) *settingsHarness {
	t.Helper()
	prev, every := i18n.Language(), hdsVersionsEvery
	i18n.SetLanguage("en")
	hdsVersionsEvery = 40 * time.Millisecond
	t.Cleanup(func() { i18n.SetLanguage(prev); hdsVersionsEvery = every })
	sh := newSettingsHarnessWith(t, "general", 1100, f.serve)
	sh.tt.SetScale(2)
	sh.tt.SetDark(dark)
	sh.a.hds.reg = herdr.NewRegistry(sh.a.client.Base, hdmRemote(), hdsPrefs{})
	sh.a.hds.watched = map[string]bool{}
	t.Cleanup(sh.a.hds.reg.Close)
	return sh
}

func hdsWaitText(t *testing.T, sh *settingsHarness, texts ...string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		sh.frames(3)
		missing := ""
		for _, s := range texts {
			if !sh.tt.HasText(s) {
				missing = s
			}
		}
		if missing == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %q in %v", missing, sh.tt.Texts())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The list says each agent's version; one with a newer version has Update,
// two of them Update all, which updates them one after another.
func TestHdsAgentVersionsUpdateAll(t *testing.T) {
	for _, dark := range []bool{false, true} {
		f := &hdsVersionsFake{agents: hdsVersionsAgents()}
		sh := newHdsVersions(t, f, dark)
		hdsWaitText(t, sh, "2.1.332 → 2.1.358", "0.180.0", "0.0.1797912038 → 0.0.1798228844", "Update all", "Install")
		if n := len(hdsDistinct(sh.tt.FindAll("Update"))); n != 2 {
			t.Fatalf("Update buttons = %d, want 2", n)
		}
		name := "settings-agent-versions-light"
		if dark {
			name = "settings-agent-versions-dark"
		}
		sh.tt.Move(10, 1090)
		sh.frames(10)
		hdsAgentsShot(t, sh.tt, name)

		sh.click(t, "Update all")
		sh.frames(2)
		if !sh.tt.HasText("Waiting") || sh.tt.HasText("Update all") {
			t.Fatalf("nothing shows right after the click: %v", sh.tt.Texts())
		}
		hdsWaitText(t, sh, "Waiting")
		f.vmu.Lock()
		f.step()
		f.vmu.Unlock()
		hdsWaitText(t, sh, "Updating", "Waiting")
		sh.frames(10)
		hdsAgentsShot(t, sh.tt, strings.Replace(name, "versions", "updating", 1))
		f.vmu.Lock()
		f.steps = true
		f.vmu.Unlock()
		hdsWaitText(t, sh, "2.1.358", "0.0.1798228844")
		if sh.tt.HasText("Update") || sh.tt.HasText("Updating") {
			t.Fatalf("still something to update: %v", sh.tt.Texts())
		}
		if got := f.asked(); len(got) != 1 || !slices.Equal(got[0], []string{"claude", "amp"}) {
			t.Fatalf("asked to update %v", got)
		}
		if got := f.installed(); len(got) != 0 {
			t.Fatalf("installs through the old route: %v", got)
		}
	}
}

// An update that fails says why with Try again, which updates that one;
// Install of a missing one goes the same way.
func TestHdsAgentUpdateFailsAndInstalls(t *testing.T) {
	f := &hdsVersionsFake{agents: hdsVersionsAgents()[:1], steps: true, broken: "claude"}
	f.agents = append(f.agents, hdsVersionsAgents()[4])
	sh := newHdsVersions(t, f, false)
	hdsWaitText(t, sh, "Update")
	if sh.tt.HasText("Update all") {
		t.Fatal("Update all for one")
	}
	sh.click(t, "Update")
	hdsWaitText(t, sh, "Couldn't reach the download server", "Try again")
	sh.frames(10)
	hdsAgentsShot(t, sh.tt, "settings-agent-update-failed")
	sh.click(t, "Try again")
	hdsWaitText(t, sh, "2.1.358")
	sh.click(t, "Install")
	hdsWaitText(t, sh, "1.6.4")
	want := [][]string{{"claude"}, {"claude"}, {"agy"}}
	if got := f.asked(); len(got) != 3 || !slices.EqualFunc(got, want, slices.Equal[[]string]) {
		t.Fatalf("asked %v, want %v", got, want)
	}
}

// An answer to a question from before the update was asked for doesn't put
// the list back.
func TestHdsVersionsLateAnswer(t *testing.T) {
	first, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f := &hdsVersionsFake{agents: hdsVersionsAgents()}
	a, ch := newUnloadedSettingsApp(t, "general", func(w http.ResponseWriter, r *http.Request) {
		late := false
		if r.URL.Path == "/api/herdr/agents/versions" {
			once.Do(func() { late = true })
		}
		if late {
			f.vmu.Lock()
			b, _ := json.Marshal(map[string]any{"agents": f.agents})
			f.vmu.Unlock()
			close(first)
			<-release
			_, _ = w.Write(b)
			return
		}
		if !f.serve(w, r) {
			_, _ = w.Write([]byte(`{}`))
		}
	})
	run := func() {
		for {
			select {
			case fn := <-ch:
				fn()
			case <-time.After(150 * time.Millisecond):
				return
			}
		}
	}
	a.hds.versions.list = hdsVersionsAgents()
	a.hdsVersionsFollow(nil)
	<-first
	a.hdsAgentsUpdate("claude")
	run()
	if p := a.hds.versions.list[0].Phase; p != "queued" {
		t.Fatalf("phase after the update's answer = %q", p)
	}
	close(release)
	select {
	case fn := <-ch:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("no late answer")
	}
	if p := a.hds.versions.list[0].Phase; p != "queued" {
		t.Fatalf("the late answer put the phase back to %q", p)
	}
	if !a.hds.versions.following {
		t.Fatal("nobody asks on")
	}
}

// Another computer's list is asked of that computer: no herdr of this one
// is needed. An Alma without the route leaves the list as it was.
func TestHdsVersionsOlderAlma(t *testing.T) {
	f := &hdsAgentsFake{}
	sh := newSettingsHarnessWith(t, "general", 1100, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/herdr/agents/versions" {
			http.NotFound(w, r)
			return true
		}
		return f.serve(w, r)
	})
	sh.a.hds.reg = herdr.NewRegistry(sh.a.client.Base, hdmRemote(), hdsPrefs{})
	sh.a.hds.watched = map[string]bool{}
	t.Cleanup(sh.a.hds.reg.Close)
	hdsWaitText(t, sh, "Claude Code", "Antigravity", "Install")
	if !sh.a.hds.versions.old {
		t.Fatal("the 404 wasn't taken as an older Alma")
	}
}
