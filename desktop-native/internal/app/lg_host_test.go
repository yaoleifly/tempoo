package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// With another computer's agents on show, Legion is that computer's:
// its own squads, barracks/bases state and operations, read from its
// server, not this computer's (Discord: jym: the page opened empty there).
func TestLegionFollowsTheComputerShown(t *testing.T) {
	a := New()
	defer a.cancel()
	a.client = api.NewClient("http://127.0.0.1:1")
	a.cvEnter(lgRoute)

	a.lgUseHost(herdr.LocalHostID)
	local := a.lg()
	if local.host != "" || a.lgClient() != a.client {
		t.Fatalf("this computer's Legion: host %q", local.host)
	}
	local.squadID = "here"
	a.lgb().ops["op:x"] = &lgOpEntry{}
	a.lgx().view = lgViewBases

	a.lgUseHost("mac-mini")
	far := a.lg()
	if far == local || far.host != "mac-mini" || far.squadID != "" {
		t.Fatalf("another computer's Legion shares this one's state: %+v", far)
	}
	if a.lgb().ops["op:x"] != nil {
		t.Fatal("another computer's operations share this one's")
	}
	if a.lgx().view != lgViewSquad {
		t.Fatalf("another computer's barracks/bases state leaked: view=%q", a.lgx().view)
	}
	if a.lgClient() == a.client {
		t.Fatal("another computer's Legion read from this computer's server")
	}

	// An Alma chat is its own computer's, whatever the herdr side showed.
	a.cv.page = ""
	if a.lg() != local {
		t.Fatal("off the herdr side, Legion is not this computer's")
	}
	a.cv.page = lgRoute
	if a.lg() != far {
		t.Fatal("back on the page, the computer shown was lost")
	}
}

type lgRemoteServer struct {
	mu         sync.Mutex
	workspaces []api.Workspace
	squads     []map[string]any
	bodies     map[string]map[string]any
	squadsHits int
	lastOpRef  string
	opView     *api.LegionOpView
}

func (f *lgRemoteServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	var body map[string]any
	if r.Method == http.MethodPost {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		if f.bodies == nil {
			f.bodies = map[string]map[string]any{}
		}
		f.bodies[r.URL.Path] = body
	}
	switch r.URL.Path {
	case "/api/workspaces":
		if r.Method == http.MethodPost {
			path, _ := body["path"].(string)
			name, _ := body["name"].(string)
			ws := api.Workspace{ID: "remote-created", Path: path, Name: name}
			f.workspaces = append(f.workspaces, ws)
			_ = json.NewEncoder(w).Encode(ws)
			return
		}
		_ = json.NewEncoder(w).Encode(f.workspaces)
	case "/api/fs/browse":
		p := r.URL.Query().Get("path")
		if p == "" {
			p = "/remote/home"
		}
		parent := "/remote"
		_ = json.NewEncoder(w).Encode(api.FsListing{
			Path:    p,
			Parent:  &parent,
			Home:    "/remote/home",
			Entries: []api.FsEntry{{Name: "repo", Path: p + "/repo"}},
		})
	case "/api/legion/squads":
		f.squadsHits++
		_ = json.NewEncoder(w).Encode(map[string]any{"squads": f.squads})
	case "/api/legion/roster":
		_ = json.NewEncoder(w).Encode(map[string]any{"units": []any{}})
	case "/api/legion/scaffold":
		pid, _ := body["projectId"].(string)
		idx := slices.IndexFunc(f.workspaces, func(ws api.Workspace) bool { return ws.ID == pid && !ws.IsDefault })
		if idx < 0 {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":"project not found"}`))
			return
		}
		ws := f.workspaces[idx]
		var s map[string]any
		_ = json.Unmarshal([]byte(lgFakeSquad), &s)
		s["id"] = "sq-remote"
		s["name"] = ws.Name
		s["cwd"] = ws.Path
		s["projectId"] = ws.ID
		f.squads = []map[string]any{s}
		_ = json.NewEncoder(w).Encode(s)
	case "/api/legion/deploy":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"op":       map[string]any{"id": "op-r1", "squadId": "sq-remote", "task": body["task"], "lead": "alma:rt9", "state": "active"},
			"lead":     "alma:rt9",
			"threadId": "rt9",
		})
	case "/api/legion/op":
		f.lastOpRef = r.URL.Query().Get("ref")
		if f.opView != nil && f.lastOpRef == "herdr:p42" {
			_ = json.NewEncoder(w).Encode(f.opView)
			return
		}
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"error":"no operation here"}`))
	case "/api/models":
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []api.Model{{ID: "m1", Name: "Remote Model", ProviderID: "rprov", ProviderName: "RemoteProv"}}})
	default:
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"error":"not found"}`))
	}
}

func lgNewRemotePair(t *testing.T, remote *lgRemoteServer) (*App, *App, chan func()) {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	srv := httptest.NewServer(remote)
	t.Cleanup(srv.Close)

	posted := make(chan func(), 128)
	r := New()
	t.Cleanup(r.cancel)
	r.post = func(fn func()) { posted <- fn }
	r.client = api.NewClient("http://127.0.0.1:1")
	r.sb.workspaces = []api.Workspace{{ID: "p-local", Path: "/local/only", Name: "local-only"}}
	r.models = []api.Model{{ID: "m0", Name: "Local Model", ProviderID: "lprov", ProviderName: "LocalProv"}}
	r.threads = []api.Thread{{ID: "lt1", Title: "Local chat"}}

	k := New()
	t.Cleanup(k.cancel)
	k.rc.parent, k.rc.host = r, "mac-mini"
	k.post = r.post
	k.client = api.NewClient(srv.URL)
	k.client.Remote = true
	k.connected, k.threadsReady = true, true
	k.threads = []api.Thread{{ID: "rt1", Title: "Remote chat"}}

	r.rc.kids = map[string]*App{"mac-mini": k}
	r.cvEnter(lgRoute)
	r.lgUseHost("mac-mini")
	return r, k, posted
}

func lgRunUntil(t *testing.T, tt *ui.Tester, posted chan func(), what string, cond func() bool) {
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
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
}

// On another computer's Legion, Assemble's project switcher lists that
// computer's projects (fetched even if its Alma sidebar never opened), not
// this computer's — sending a local projectId 404'd with "project not found".
func TestLegionRemoteAssembleUsesRemoteProjects(t *testing.T) {
	remote := &lgRemoteServer{
		workspaces: []api.Workspace{
			{ID: "p-def", Path: "/remote/def", Name: "Default", IsDefault: true},
			{ID: "p-remote-1", Path: "/remote/alpha", Name: "remote-alpha"},
			{ID: "p-remote-2", Path: "/remote/beta", Name: "remote-beta"},
		},
	}
	r, k, posted := lgNewRemotePair(t, remote)
	// Confirm remote workspaces start unloaded, as when the user stays on Herdr.
	if len(k.sb.workspaces) != 0 {
		t.Fatalf("expected empty initial remote workspaces, got %d", len(k.sb.workspaces))
	}

	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(900).Height(900).Background(p.Background).Children(func() {
			r.lgPage(c, p)
		})
	}, 900, 900)
	tt.Frame()
	lgRunUntil(t, tt, posted, "remote project shown", func() bool {
		return tt.HasText("Assemble a squad") && tt.HasText("remote-alpha")
	})
	if tt.HasText("local-only") {
		t.Fatalf("local project leaked onto remote Legion:\n%s", strings.Join(tt.Texts(), "\n"))
	}

	// Open the project switcher and pick the second remote project.
	if err := tt.Click("Project"); err != nil {
		t.Fatal(err)
	}
	lgRunUntil(t, tt, posted, "project popover", func() bool { return tt.HasText("remote-beta") })
	if tt.HasText("local-only") || tt.HasText("Default") {
		t.Fatalf("unexpected project in remote switcher:\n%s", strings.Join(tt.Texts(), "\n"))
	}
	if err := tt.Click("remote-beta"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4 && tt.HasText("remote-alpha"); i++ {
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
	}
	if r.lg().place != "p-remote-2" || r.lg().placeOpen || tt.HasText("remote-alpha") {
		t.Fatalf("after picking remote-beta: place=%q open=%v texts=%v", r.lg().place, r.lg().placeOpen, tt.Texts())
	}

	// Assemble sends the remote projectId and succeeds without "project not found".
	if err := tt.Click("Assemble"); err != nil {
		t.Fatal(err)
	}
	lgRunUntil(t, tt, posted, "remote squad assembled", func() bool {
		return r.lg().squadID == "sq-remote" && tt.HasText("Standing orders")
	})
	remote.mu.Lock()
	sb := remote.bodies["/api/legion/scaffold"]
	remote.mu.Unlock()
	if sb["projectId"] != "p-remote-2" {
		t.Fatalf("scaffold projectId = %v, want p-remote-2", sb["projectId"])
	}

	// Switching back to this computer sees local projects only.
	r.lgUseHost(herdr.LocalHostID)
	ps := r.lgProjects()
	if len(ps) != 1 || ps[0].ID != "p-local" {
		t.Fatalf("local projects = %+v", ps)
	}
}

// When the remote computer has no projects yet, Add Project opens the
// remote folder browser right over the Legion page and creates the project
// on the remote server.
func TestLegionRemoteAddProjectBrowsesRemoteComputer(t *testing.T) {
	remote := &lgRemoteServer{
		workspaces: []api.Workspace{{ID: "p-def", Path: "/remote/def", Name: "Default", IsDefault: true}},
	}
	r, k, posted := lgNewRemotePair(t, remote)
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(900).Height(900).Background(p.Background).Children(func() {
			r.lgPage(c, p)
		})
	}, 900, 900)
	tt.Frame()
	lgRunUntil(t, tt, posted, "no remote project prompt", func() bool {
		return tt.HasText("Add a project first; a squad works in its folder.") && tt.HasText("Add project")
	})
	if tt.HasText("local-only") {
		t.Fatalf("local project shown when remote has none:\n%s", strings.Join(tt.Texts(), "\n"))
	}

	if err := tt.Click("Add project"); err != nil {
		t.Fatal(err)
	}
	lgRunUntil(t, tt, posted, "remote folder browser", func() bool {
		return k.rcb.open && tt.HasText("Choose a folder") && tt.HasText("repo")
	})
	if err := tt.Click("Choose"); err != nil {
		t.Fatal(err)
	}
	lgRunUntil(t, tt, posted, "created remote project shown", func() bool {
		return !k.rcb.open && tt.HasText("home") && tt.HasText("Assemble")
	})
	remote.mu.Lock()
	cb := remote.bodies["/api/workspaces"]
	remote.mu.Unlock()
	if cb["path"] != "/remote/home" {
		t.Fatalf("remote CreateWorkspace body = %v", cb)
	}
}

// Remote Legion uses the remote computer's models, recruit sources, deploy
// navigation, herdr pane refs, and websocket legion_changed events.
func TestLegionRemoteModelsDeployRefsAndEvents(t *testing.T) {
	var sq map[string]any
	if err := json.Unmarshal([]byte(lgFakeSquad), &sq); err != nil {
		t.Fatal(err)
	}
	sq["id"] = "sq-remote"
	sq["scaffold"] = nil
	opView := lgOpFixture(time.Now())
	opView.Op.State = "active"
	opView.Op.Lead = "alma:rt9"
	remote := &lgRemoteServer{
		workspaces: []api.Workspace{{ID: "p-remote-1", Path: "/remote/alpha", Name: "remote-alpha"}},
		squads:     []map[string]any{sq},
		opView:     &opView,
	}
	r, k, posted := lgNewRemotePair(t, remote)

	// Models and recruit sources come from k, never local r.
	k.models = []api.Model{{ID: "m1", Name: "Remote Model", ProviderID: "rprov", ProviderName: "RemoteProv"}}
	models := r.lgAlmaModels("")
	if !slices.ContainsFunc(models, func(o selOpt) bool { return o.value == "rprov:m1" }) ||
		slices.ContainsFunc(models, func(o selOpt) bool { return o.value == "lprov:m0" }) {
		t.Fatalf("lgAlmaModels = %+v", models)
	}
	sources := r.lgRecruitSources()
	if !slices.ContainsFunc(sources, func(o selOpt) bool { return o.value == "alma:rt1" && o.label == "Remote chat" }) ||
		slices.ContainsFunc(sources, func(o selOpt) bool { return o.value == "alma:lt1" }) {
		t.Fatalf("lgRecruitSources = %+v", sources)
	}

	// lgOpen picks the remote computer's open project, not local's.
	localPID, remotePID := "p-local", "p-remote-1"
	r.threads[0].WorkspaceID = &localPID
	r.ux39Set(localPID)
	k.sb.workspaces = []api.Workspace{{ID: "p-remote-1", Path: "/remote/alpha", Name: "remote-alpha"}}
	k.current = "rt1"
	k.threads[0].WorkspaceID = &remotePID
	r.lgOpen()
	if r.lg().place != "p-remote-1" {
		t.Fatalf("lgOpen place = %q, want p-remote-1", r.lg().place)
	}

	// Deploy opens the commander thread on k, not on local r.
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(900).Height(900).Background(p.Background).Children(func() {
			r.lgPage(c, p)
		})
	}, 900, 900)
	tt.Frame()
	lgRunUntil(t, tt, posted, "remote squad loaded", func() bool { return r.lg().squadID == "sq-remote" && tt.HasText("Deploy") })

	// Remote legion_changed refetches r's remote Legion and stales its battle cache;
	// local legion_changed leaves mac-mini untouched.
	remote.mu.Lock()
	hitsBefore := remote.squadsHits
	remote.mu.Unlock()
	remoteOp := &lgOpEntry{}
	r.lgb().ops["op:x"] = remoteOp
	r.lgOnEvent(api.Event{Type: "legion_changed"})
	if remoteOp.stale {
		t.Fatal("local legion_changed staled remote battle cache")
	}
	k.lgOnEvent(api.Event{Type: "legion_changed"})
	if !remoteOp.stale {
		t.Fatal("remote legion_changed did not stale remote battle cache")
	}
	lgRunUntil(t, tt, posted, "remote refetch on event", func() bool {
		remote.mu.Lock()
		defer remote.mu.Unlock()
		return remote.squadsHits > hitsBefore
	})

	// Deploy on mac-mini switches Alma side to mac-mini and navigates k to rt9.
	if err := tt.Click("Deploy"); err != nil {
		t.Fatal(err)
	}
	lgRunUntil(t, tt, posted, "deploy dialog", func() bool { return r.lg().deploy.open })
	r.lg().deploy.task = "Fix remote bug"
	tt.Frame()
	btns := tt.FindAll("Deploy")
	btn := btns[len(btns)-1]
	tt.ClickAt(btn.X+btn.W/2, btn.Y+btn.H/2)
	lgRunUntil(t, tt, posted, "remote deploy navigation", func() bool {
		return r.rc.sel == "mac-mini" && k.cvRoute() == "rt9"
	})
	if r.cvRoute() == "rt9" {
		t.Fatal("deploy navigated local App to remote thread id")
	}

	// From a remote Alma chat k, opening a bare herdr pane ref targets mac-mini.
	k.lgOpenRef("herdr:p42")
	if r.cvRoute() != "/agents/mac-mini/p42" {
		t.Fatalf("k.lgOpenRef(herdr:p42) navigated to %q, want /agents/mac-mini/p42", r.cvRoute())
	}

	// On /agents/mac-mini/p42, squad bar normalizes herdr:mac-mini/p42 to herdr:p42 for mac-mini's server.
	if got := lgRefForHost("herdr:mac-mini/p42", "mac-mini"); got != "herdr:p42" {
		t.Fatalf("lgRefForHost = %q", got)
	}
	if got := lgRefForHost("herdr:other/p42", "mac-mini"); got != "herdr:other/p42" {
		t.Fatalf("lgRefForHost(other) = %q", got)
	}
	shown := false
	barTT := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(760).Height(80).Background(p.Background).Children(func() {
			shown = r.lgSquadBar(c, p, "herdr:mac-mini/p42", 0)
		})
	}, 760, 80)
	barTT.Frame()
	lgRunUntil(t, barTT, posted, "remote herdr pane squad bar", func() bool { return shown && barTT.HasText("alma") })
	remote.mu.Lock()
	gotRef := remote.lastOpRef
	remote.mu.Unlock()
	if gotRef != "herdr:p42" {
		t.Fatalf("remote /api/legion/op ref = %q, want herdr:p42", gotRef)
	}
}

// The same provider may have several models and share a model id with
// another provider. The first enabled one only seeds a new selection.
func TestLegionACPAgents(t *testing.T) {
	a, remote, _ := lgNewRemotePair(t, &lgRemoteServer{})
	a.models = []api.Model{{ProviderID: "local", ProviderType: "acp", ID: "local-only"}}
	remote.models = []api.Model{
		{ProviderID: "cloud", ID: "one"},
		{ProviderID: "custom", ProviderName: "Kimi", ProviderType: "acp", ID: "kimi/k3"},
		{ProviderID: "custom", ProviderName: "Kimi", ProviderType: "acp", ID: "kimi/k3-pro", Name: "K3 Pro"},
		{ProviderID: "cursor", ProviderName: "Cursor CLI", ProviderType: "acp", ID: "kimi/k3"},
	}
	current, opts := a.lgAgentMenu("alma", "custom:kimi/k3-pro")
	want := append(lgAgentOpts(), selOpt{"custom:kimi/k3", "Kimi (ACP)"}, selOpt{"cursor:kimi/k3", "Cursor CLI (ACP)"})
	if current != "custom:kimi/k3" || !slices.Equal(opts, want) {
		t.Fatalf("agent %q, options %+v", current, opts)
	}
	if got := a.lgAlmaModels("custom:kimi/k3-pro"); !slices.Equal(got, []selOpt{{"custom:kimi/k3", "kimi/k3"}, {"custom:kimi/k3-pro", "K3 Pro"}}) {
		t.Fatalf("Kimi models = %+v", got)
	}
	if got := a.lgAlmaModels(""); len(got) != 2 || got[0].value != "" || got[1].value != "cloud:one" {
		t.Fatalf("Alma models = %+v", got)
	}
	if got := a.lgAgentModel("alma", "custom:kimi/k3-pro"); got != "Kimi (ACP) · kimi/k3-pro" {
		t.Fatal(got)
	}
	remote.models = remote.models[:1]
	if current, opts := a.lgAgentMenu("alma", "custom:kimi/k3"); current != "alma" || !slices.Equal(opts, lgAgentOpts()) {
		t.Fatalf("disabled provider still offered: %q %+v", current, opts)
	}
	if got := a.lgAlmaModels("custom:kimi/k3"); got[len(got)-1].value != "custom:kimi/k3" {
		t.Fatalf("lost saved model: %+v", got)
	}
}
