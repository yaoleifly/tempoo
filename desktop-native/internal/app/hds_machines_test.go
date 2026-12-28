package app

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestHdmIsLink(t *testing.T) {
	for in, want := range map[string]bool{
		"alma://connect?e2e=1&k=x": true, " ALMA:connect": true, "https://relay.example/x": true,
		"ssh://me@10.0.0.7:2222": false, "vps": false, "me@10.0.0.7": false, "ssh me@vps": false, "alma": false, "": false,
	} {
		if got := hdmIsLink(in); got != want {
			t.Errorf("hdmIsLink(%q) = %v", in, got)
		}
	}
}

func TestHdsMachineErrText(t *testing.T) {
	got := hdsMachineErrText("vps", &herdr.MachineError{Code: "unreachable", Message: "cannot reach ssh://vps: Connection refused."})
	if want := "Can't reach vps: Connection refused. Check that “ssh vps” works in a terminal."; got != want {
		t.Errorf("unreachable: %q", got)
	}
	if got := hdsMachineErrText("vps", &herdr.MachineError{Message: "HTTP 404"}); got != "SSH needs Herdr Core running on this computer." {
		t.Errorf("an older Alma: %q", got)
	}
}

// Folders are one computer's: those open on another one aren't offered here.
func TestHdsRecentFoldersOfOneComputer(t *testing.T) {
	snap := herdr.Snapshot{
		Workspaces: []herdr.Workspace{{ID: "a", Folder: "/Users/me/app"}, {ID: "b", Folder: "/home/me/app", Machine: "vps"}, {ID: "c", Machine: "vps"}},
		Panes:      []herdr.Pane{{ID: "p1", WorkspaceID: "a"}, {ID: "p2", WorkspaceID: "b"}, {ID: "p3", WorkspaceID: "c", Cwd: "/srv"}, {ID: "p4", WorkspaceID: "b"}},
	}
	if got := hdsRecentFolders(snap); !slices.Equal(got, []string{"/Users/me/app"}) {
		t.Errorf("here: %v", got)
	}
	if got := hdsRecentFoldersOn(snap, "vps"); !slices.Equal(got, []string{"/home/me/app", "/srv"}) {
		t.Errorf("there: %v", got)
	}
}

// sshBox is a fake alma-server that reaches computers over ssh.
type sshBox struct {
	mu       sync.Mutex
	machines []map[string]any
	adds     []map[string]any
	creates  []map[string]any
	calls    []string
	agents   chan struct{} // the agents answer waits for this one
	coreless bool          // vps has no Herdr Core until it is installed
	password string        // vps wants it, then has this computer's key
}

func (b *sshBox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	fail := func(code int, kind, msg string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": kind, "message": msg}})
	}
	out := any(map[string]any{})
	w.Header().Set("Content-Type", "application/json")
	switch r.Method + " " + r.URL.Path {
	case "GET /api/herdr/machines":
		out = map[string]any{"available": true, "machines": append([]map[string]any{}, b.machines...)}
	case "POST /api/herdr/machines":
		b.adds = append(b.adds, body)
		target := body["target"].(string)
		switch {
		case target == "nowhere":
			fail(422, "unreachable", "cannot reach ssh://nowhere: Could not resolve hostname nowhere")
			return
		case b.password != "" && body["password"] == nil:
			w.WriteHeader(422)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "needs_login", "message": "Permission denied",
				"host": target + " (10.0.0.2)", "fingerprint": "SHA256:uNiVztksCsDhcc0u9e8BgrJXVGDgtnKfFtNdwLdJfLM"}})
			return
		case b.password != "" && body["password"] != b.password:
			fail(422, "wrong_password", "Permission denied (password).")
			return
		case b.coreless && body["install"] != true:
			b.password = "" // the key is there
			fail(422, "hc_missing", "hc is not installed on "+target)
			return
		}
		m := map[string]any{"name": target, "target": "ssh://" + target, "host": target, "state": "connected", "version": "0.1.23"}
		b.machines = append(b.machines, m)
		out = map[string]any{"machine": m}
	case "POST /api/herdr/machines/rename":
		b.calls = append(b.calls, "rename "+body["name"].(string)+" "+body["to"].(string))
		b.machines[0]["name"] = body["to"]
	case "POST /api/herdr/machines/remove":
		b.calls = append(b.calls, "remove "+body["name"].(string))
		b.machines = nil
	case "GET /api/remote-hosts/ssh-config":
		out = []map[string]any{{"alias": "vps"}, {"alias": "studio"}}
	case "GET /api/herdr/agents":
		if r.URL.Query().Get("machine") == "" {
			out = map[string]any{"installed": []string{"claude", "codex"}}
			break
		}
		if ch := b.agents; ch != nil {
			b.mu.Unlock()
			<-ch
			b.mu.Lock()
		}
		out = map[string]any{"installed": []string{"codex", "opencode"}, "machine": r.URL.Query().Get("machine")}
	case "GET /api/herdr/machine/dirs":
		out = map[string]any{"path": "/home/me", "home": "/home/me", "dirs": []string{"api", "site"}}
	case "POST /api/herdr/rpc":
		if body["method"] == "workspace.create" {
			b.creates = append(b.creates, body["params"].(map[string]any))
			fail(422, "nope", "stopped by the test")
			return
		}
	}
	_ = json.NewEncoder(w).Encode(out)
}

// Add computer takes a host to ssh to: with no Herdr Core there it offers to
// install it, then New workspace opens on that computer, with its agents and
// folders. Computers renames and forgets it.
func TestHdsMachinesFlow(t *testing.T) {
	was := hdsMachineAgentsWait
	hdsMachineAgentsWait = 5 * time.Minute // a slow test machine draws for longer than that
	defer func() { hdsMachineAgentsWait = was }()
	box := &sshBox{coreless: true, password: "s3 cret", agents: make(chan struct{})}
	srv := httptest.NewServer(box)
	defer srv.Close()
	a := New()
	t.Cleanup(a.Close)
	updates := make(chan func(), 64)
	a.post = func(fn func()) { updates <- fn }
	reg := herdr.NewRegistry(srv.URL, nil, nil)
	reg.Refresh()
	t.Cleanup(reg.Close)
	a.hds.reg, a.hds.watched = reg, map[string]bool{}
	a.navigate("/agents")

	p := theme.Light()
	draw := func(c *ui.Context) {
		sel := a.hdsSelected()
		ui.Box(c).Fill().Background(p.Background)
		a.hdsNewWorkspaceDialog(c, p, sel)
		a.hdmManage(c, p, "hds", sel.Hosts.Hosts, func(string) {})
		a.hdmDialogs(c, p, sel)
	}
	tt := ui.NewTester(draw, 720, 640)
	step := func() {
		for len(updates) > 0 {
			(<-updates)()
		}
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	settle := func() {
		for range 40 {
			step()
		}
	}
	waitFor := func(desc string, fn func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(3 * time.Millisecond) {
			if step(); fn() {
				return
			}
		}
		t.Fatalf("timed out waiting for %s; texts=%v", desc, tt.Texts())
	}
	click := func(s string) {
		t.Helper()
		if err := tt.Click(s); err != nil {
			t.Fatalf("%v; texts=%v", err, tt.Texts())
		}
		step()
	}
	shot := func(name string) {
		dir := os.Getenv("HDS_SHOTS")
		if dir == "" {
			return
		}
		settle()
		for _, dark := range []bool{true, false} {
			n := "ssh-" + name + "-light.png"
			if p = theme.Light(); dark {
				p, n = theme.Dark(), "ssh-"+name+"-dark.png"
			}
			settle()
			var buf bytes.Buffer
			_ = png.Encode(&buf, tt.Image())
			_ = os.WriteFile(filepath.Join(dir, n), buf.Bytes(), 0o644)
		}
	}
	has := tt.HasText

	// The names in ~/.ssh/config are offered while nothing is typed.
	a.hdmOpenAdd()
	waitFor("the names", func() bool { return has("vps") && has("studio") })
	shot("add")
	tt.Type("nowhere")
	step()
	if has("studio") {
		t.Error("names still offered beside what is typed")
	}
	click("Add")
	waitFor("the error", func() bool { return strings.Contains(strings.Join(tt.Texts(), "\n"), "Can't reach nowhere") })
	shot("unreachable")

	// It wants a password, and is new here. A wrong one is asked for again.
	a.hds.hdm.addLink = ""
	settle()
	click("vps")
	click("Add")
	waitFor("the question", func() bool { return has("Sign in and add") })
	if !has("First connection to vps (10.0.0.2). Its key:") || !has("SHA256:uNiVztksCsDhcc0u9e8BgrJXVGDgtnKfFtNdwLdJfLM") {
		t.Errorf("no word of its key: %v", tt.Texts())
	}
	shot("password")
	settle()
	tt.Key(0, ui.KeyEnter)
	step()
	if a.hds.hdm.addBusy {
		t.Error("sent without a password")
	}
	settle()
	tt.Type("nope")
	step()
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "nope") {
		t.Error("the password shows")
	}
	click("Sign in and add")
	waitFor("the wrong one", func() bool { return has("vps didn't take that password.") })
	shot("wrong-password")
	settle()
	tt.Type("s3 cret")
	step()
	click("Sign in and add")

	// Herdr Core isn't there yet: a second press installs it.
	waitFor("the offer", func() bool { return has("Install and add") })
	if !has("Herdr Core isn't on vps yet. Alma can install it there.") {
		t.Errorf("no word of what is missing: %v", tt.Texts())
	}
	shot("install")
	if a.hds.hdm.addPass != "" {
		t.Error("the password is kept")
	}
	click("Install and add")
	waitFor("the computer", func() bool { return !a.hds.hdm.adding && a.hds.newWs })
	box.mu.Lock()
	if n := len(box.adds); n != 5 || box.adds[1]["password"] != nil || box.adds[2]["password"] != "nope" || box.adds[3]["password"] != "s3 cret" ||
		box.adds[3]["hostKey"] != "SHA256:uNiVztksCsDhcc0u9e8BgrJXVGDgtnKfFtNdwLdJfLM" || box.adds[3]["install"] == true ||
		box.adds[4]["install"] != true || box.adds[4]["target"] != "vps" || box.adds[4]["password"] != nil {
		t.Errorf("asked to add %v", box.adds)
	}
	box.mu.Unlock()

	// New workspace is on it. Its agents are asked for, so nothing starts yet.
	if a.hds.newWsMachine != "vps" {
		t.Fatalf("New workspace on %q", a.hds.newWsMachine)
	}
	a.hds.newWsAgent = "claude"
	settle()
	if has("Claude Code") || has("More folders") || !has("Nothing") {
		t.Errorf("while asking: %v", tt.Texts())
	}
	click("Create")
	if a.hds.newWsBusy {
		t.Error("created before its agents are known")
	}
	shot("asking")
	close(box.agents)
	waitFor("its agents", func() bool { return has("Codex") && has("OpenCode") })
	if has("Claude Code") || a.hds.newWsAgent != "codex" {
		t.Errorf("agent %q of %v", a.hds.newWsAgent, tt.Texts())
	}
	shot("newws")
	click("Choose…")
	waitFor("its folders", func() bool { return has("api") && has("site") })
	click("Choose")
	settle()
	if a.hds.newWsFolder != "/home/me" {
		t.Errorf("folder %q", a.hds.newWsFolder)
	}
	click("Create")
	waitFor("the answer", func() bool { return a.hds.newWsErr != "" })
	box.mu.Lock()
	if len(box.creates) != 1 || box.creates[0]["machine"] != "vps" || box.creates[0]["cwd"] != "/home/me" {
		t.Errorf("created %v", box.creates)
	}
	box.mu.Unlock()
	click(hdsHostName(nil)) // back to this computer: its folder isn't one here
	settle()
	if a.hds.newWsMachine != "" || a.hds.newWsFolder != "" || !has("More folders") {
		t.Errorf("here: on %q in %q, %v", a.hds.newWsMachine, a.hds.newWsFolder, tt.Texts())
	}
	a.hds.newWs = false
	settle()

	// Added already, it isn't offered again.
	a.hdmOpenAdd()
	waitFor("the names", func() bool { return has("studio") })
	if has("vps") {
		t.Errorf("vps offered again: %v", tt.Texts())
	}
	a.hds.hdm.adding = false
	settle()

	// Computers has it, though no other computer is paired.
	a.hds.hdm.managing, a.hds.hdm.manageFrom = true, "hds"
	settle()
	if !a.hds.hdm.managing || !has("vps") || !has("SSH") {
		t.Fatalf("Computers: %v", tt.Texts())
	}
	shot("computers")
	if err := tt.RightClick("vps"); err != nil {
		t.Fatal(err)
	}
	step()
	if err := tt.ChooseMenuItem("Rename…"); err != nil {
		t.Fatal(err)
	}
	settle()
	if a.hds.hdm.renaming != "ssh:vps" {
		t.Fatalf("renaming %q", a.hds.hdm.renaming)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("web")
	step()
	tt.Key(0, ui.KeyEnter)
	waitFor("the new name", func() bool { return has("web") && has("SSH · vps") })
	if err := tt.RightClick("web"); err != nil {
		t.Fatal(err)
	}
	step()
	if err := tt.ChooseMenuItem("Forget…"); err != nil {
		t.Fatal(err)
	}
	settle()
	if !has("What runs there goes on.") {
		t.Errorf("Forget: %v", tt.Texts())
	}
	shot("forget")
	ok := tt.FindAll("Forget")
	r := ok[len(ok)-1] // the row's trash has the same name
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	step()
	waitFor("it gone", func() bool { return !a.hds.hdm.managing })
	box.mu.Lock()
	defer box.mu.Unlock()
	if !slices.Equal(box.calls, []string{"rename vps web", "remove web"}) {
		t.Errorf("calls %v", box.calls)
	}
}
