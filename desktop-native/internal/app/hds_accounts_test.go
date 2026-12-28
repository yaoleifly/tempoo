package app

import (
	"encoding/json"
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

// hdsAccountsFake is a computer's /api/herdr/accounts.
type hdsAccountsFake struct {
	hdsAgentsFake
	mu     sync.Mutex
	list   []map[string]any
	found  []map[string]any
	off    bool
	old    bool
	refuse string // the code the next add is refused with
	posts  []map[string]any
	calls  []string
}

func (f *hdsAccountsFake) serve(w http.ResponseWriter, r *http.Request) bool {
	const path = "/api/herdr/accounts"
	if !strings.HasPrefix(r.URL.Path, path) {
		return f.hdsAgentsFake.serve(w, r)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	js := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	if f.old {
		http.NotFound(w, r)
		return true
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	id := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, path), "/")
	at := slices.IndexFunc(f.list, func(x map[string]any) bool { return x["id"] == id })
	if r.Method != http.MethodGet {
		f.calls = append(f.calls, r.Method+" "+id)
	}
	switch r.Method {
	case http.MethodPost:
		f.posts = append(f.posts, body)
		if f.refuse != "" {
			js(400, map[string]any{"error": map[string]any{"code": f.refuse, "message": "no"}})
			f.refuse = ""
			return true
		}
		x := map[string]any{"id": "new", "name": body["name"], "agent": body["agent"], "dir": "/Users/me/.claude-x", "signed_in": false}
		f.list = append(f.list, x)
		js(200, map[string]any{"account": x})
	case http.MethodPut:
		f.list[at]["name"] = body["name"]
		js(200, map[string]any{"account": f.list[at]})
	case http.MethodDelete:
		f.list = slices.Delete(f.list, at, at+1)
		js(200, map[string]any{"ok": true})
	default:
		list, found := f.list, f.found
		if list == nil {
			list = []map[string]any{}
		}
		if found == nil {
			found = []map[string]any{}
		}
		out := map[string]any{"accounts": list, "found": found}
		if f.off {
			out["off"] = true
		}
		js(200, out)
	}
	return true
}

func hdsAccountsTwo() []map[string]any {
	return []map[string]any{
		{"id": "a1", "name": "Work", "agent": "claude", "dir": "/Users/me/.claude-work", "signed_in": true, "email": "me@work.example"},
		{"id": "c1", "name": "Second", "agent": "codex", "dir": "/Users/me/.codex-second", "signed_in": false},
	}
}

// hdsAccountsPage is Settings → General on a computer f answers for.
func hdsAccountsPage(t *testing.T, f *hdsAccountsFake, dark bool) (*settingsHarness, func(what string, ok func() bool)) {
	t.Helper()
	sh := newSettingsHarnessWith(t, "general", 1300, f.serve)
	sh.tt.SetDark(dark)
	sh.a.hds.reg = herdr.NewRegistry(sh.a.client.Base, hdmRemote(), hdsPrefs{})
	sh.a.hds.watched = map[string]bool{}
	t.Cleanup(sh.a.hds.reg.Close)
	return sh, func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !ok(); {
			if time.Now().After(end) {
				t.Fatalf("never: %s; texts %v", what, sh.tt.Texts())
			}
			sh.frames(1)
			time.Sleep(20 * time.Millisecond)
		}
	}
}

// hdsAccountsSettle lets a dialog's or a menu's motion end, in few frames.
func hdsAccountsSettle(sh *settingsHarness) {
	for range 3 {
		sh.tt.Advance(300 * time.Millisecond)
		sh.frames(1)
	}
}

// hdsAccountsShot is the page at twice the size, only when shots are kept.
func hdsAccountsShot(t *testing.T, sh *settingsHarness, name string) {
	if os.Getenv("ALMA_AGENTS_SHOTS") == "" {
		return
	}
	sh.tt.SetScale(2)
	hdsAccountsSettle(sh)
	hdsAgentsShot(t, sh.tt, name)
	sh.tt.SetScale(1)
	sh.frames(1)
}

// Settings → General lists the accounts; one is added, refused with a
// reason in the person's words, renamed and removed there (X: @denia37x).
func TestSettingsAgentAccounts(t *testing.T) {
	f := &hdsAccountsFake{list: hdsAccountsTwo(), found: []map[string]any{{"name": "home", "agent": "claude", "dir": "/Users/me/.claude-home", "signed_in": true, "email": "me@home.example"}}}
	sh, wait := hdsAccountsPage(t, f, false)
	wait("the list", func() bool { return sh.tt.HasText("me@work.example") })
	if !sh.tt.HasText("Agent accounts") || !sh.tt.HasText("Second") || !sh.tt.HasText("Signs in with its first chat") {
		t.Fatalf("list: %v", sh.tt.Texts())
	}
	if !a2AnchorDrawn(sh, hdsAccountsAnchor) {
		t.Fatal("the row carries no anchor")
	}
	sh.tt.Move(10, 1290)
	hdsAccountsShot(t, sh, "accounts-light")
	click := func(text string) {
		t.Helper()
		if err := sh.tt.Click(text); err != nil {
			t.Fatal(err)
		}
		hdsAccountsSettle(sh)
	}
	s := &sh.a.hds.accounts

	// Add: refused first, the dialog stays with the reason.
	click("Add account…")
	if !s.open || !sh.tt.HasText("Already signed in on this computer") || sh.tt.HasText("Folder") {
		t.Fatalf("dialog: open %v, %v", s.open, sh.tt.Texts())
	}
	hdsAccountsShot(t, sh, "accounts-add-light")
	click("home")
	if s.name != "home" || s.dir != "/Users/me/.claude-home" {
		t.Fatalf("a found login: name %q dir %q", s.name, s.dir)
	}
	f.mu.Lock()
	f.refuse = "account_taken"
	f.mu.Unlock()
	click("Add")
	wait("the reason", func() bool { return sh.tt.HasText("That folder is already another account's.") })
	if !s.open || s.busy {
		t.Fatalf("after a refusal: open %v busy %v", s.open, s.busy)
	}
	click("Add")
	wait("the new line", func() bool { return !s.open && len(s.got.Accounts) == 3 })
	f.mu.Lock()
	last := f.posts[len(f.posts)-1]
	f.mu.Unlock()
	if last["agent"] != "claude" || last["name"] != "home" || last["dir"] != "/Users/me/.claude-home" {
		t.Fatalf("added %v", last)
	}

	// Rename the first, then remove it: asked first.
	hdsAccountsSettle(sh)
	click("Rename account")
	if s.edit != "a1" || s.name != "Work" {
		t.Fatalf("rename: %q %q", s.edit, s.name)
	}
	s.name = "Company"
	click("Save")
	wait("the new name", func() bool { return !s.open && sh.tt.HasText("Company") })
	hdsAccountsSettle(sh)
	click("Remove account")
	if !s.removing || !sh.tt.HasText("Remove Company?") {
		t.Fatalf("remove: %v %v", s.removing, sh.tt.Texts())
	}
	hdsAccountsShot(t, sh, "accounts-remove-light")
	click("Remove")
	wait("one less", func() bool { return len(s.got.Accounts) == 2 })
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Equal(f.calls, []string{"POST ", "POST ", "PUT a1", "DELETE a1"}) {
		t.Fatalf("calls %q", f.calls)
	}
}

// The row is left out on a computer with an older Alma, or one that can't
// start an agent on an account.
func TestSettingsAgentAccountsLeftOut(t *testing.T) {
	for _, f := range []*hdsAccountsFake{{old: true}, {off: true, list: hdsAccountsTwo()}} {
		sh, wait := hdsAccountsPage(t, f, true)
		wait("the agents", func() bool {
			return sh.tt.HasText("Claude Code") && !sh.a.hds.accounts.asking && !sh.a.hds.accounts.asked.IsZero()
		})
		sh.frames(6)
		if sh.tt.HasText("Agent accounts") {
			t.Fatalf("old %v off %v: the row is drawn", f.old, f.off)
		}
	}
	sh, wait := hdsAccountsPage(t, &hdsAccountsFake{list: hdsAccountsTwo()}, true)
	wait("the list", func() bool { return sh.tt.HasText("me@work.example") })
	sh.tt.Move(10, 1290)
	hdsAccountsShot(t, sh, "accounts-dark")
}

// hdsAccountsStore is a store of a computer with herdr, and give, which
// changes the accounts it has.
func hdsAccountsStore(t *testing.T) (*herdr.Store, func(...any)) {
	t.Helper()
	var mu sync.Mutex
	accounts := []any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"online": true, "installed": []any{"claude", "codex"}, "installable": []any{"claude", "codex"}, "accounts": accounts})
	}))
	t.Cleanup(srv.Close)
	store := herdr.NewStore(herdr.BackendFor(herdr.LocalHostID, srv.URL, ""))
	store.Start()
	t.Cleanup(store.Stop)
	return store, func(list ...any) {
		t.Helper()
		mu.Lock()
		accounts = append([]any{}, list...)
		mu.Unlock()
		for end := time.Now().Add(10 * time.Second); len(store.State().Accounts) != len(list); time.Sleep(20 * time.Millisecond) {
			store.RefreshAgents()
			if time.Now().After(end) {
				t.Fatalf("the store has %v", store.State().Accounts)
			}
		}
	}
}

// A new chat's tool row picks the account: kept for the agent's next chat,
// back to the default once it is gone, and nothing at all with only one.
func TestHdsAccountChip(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	a := New()
	defer a.Close()
	store, give := hdsAccountsStore(t)
	fresh := func(ws string) *hdsCreating {
		return &hdsCreating{agent: "claude", store: store, lazy: true, ws: herdr.Workspace{ID: ws}}
	}
	cr := fresh("hc:w1")
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(600).Height(400).Padding(200, 20, 20, 20).Children(func() {
			a.hdsAccountChip(c, theme.Light(), cr)
		})
	}, 600, 400)
	frames := func() {
		for range 4 {
			tt.Advance(200 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	if tt.HasText("Default account") {
		t.Fatal("a chip with only the default login")
	}
	give(map[string]any{"id": "a1", "name": "Work", "agent": "claude"}, map[string]any{"id": "c1", "name": "Second", "agent": "codex"})
	frames()
	click := func(text string) {
		t.Helper()
		if err := tt.Click(text); err != nil {
			t.Fatal(err)
		}
		frames()
	}
	click("Default account")
	if !cr.accountPop.open || !tt.HasText("Work") || tt.HasText("Second") || !tt.HasText("Manage accounts…") {
		t.Fatalf("menu: open %v, %v", cr.accountPop.open, tt.Texts())
	}
	click("Work")
	if cr.accountID() != "a1" || cr.accountPop.open {
		t.Fatalf("picked %q, open %v", cr.accountID(), cr.accountPop.open)
	}
	(&hdsLaunch{agent: "claude", model: "opus"}).remember()

	// The next new chat of the agent starts on it too.
	cr = fresh("hc:w1")
	frames()
	if cr.accountID() != "a1" || !tt.HasText("Work") {
		t.Fatalf("next chat on %q: %v", cr.accountID(), tt.Texts())
	}
	// Another machine's workspace, or the herdr TUI's, can't.
	for _, other := range []*hdsCreating{fresh("w1"), {agent: "claude", store: store, lazy: true, ws: herdr.Workspace{ID: "hc:w1", Machine: "box"}}} {
		other.account = "a1"
		if got := other.accountID(); got != "" {
			t.Fatalf("workspace %+v starts on %q", other.ws, got)
		}
	}
	give() // removed on the computer
	frames()
	if cr.accountID() != "" || tt.HasText("Work") {
		t.Fatalf("a removed account: %q %v", cr.accountID(), tt.Texts())
	}
}

// On the page of a new chat the account sits in the row under the box.
func TestHdsAccountOnTheNewChatPage(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	a := New()
	defer a.Close()
	store, give := hdsAccountsStore(t)
	give(map[string]any{"id": "a1", "name": "Work", "agent": "claude"}, map[string]any{"id": "a2", "name": "Client", "agent": "claude"})
	cr := &hdsCreating{id: "creating:test", host: "local", agent: "claude", cwd: "/w", lazy: true, store: store, ws: herdr.Workspace{ID: "hc:w1"}}
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		a.shortcuts(c)
		ui.Column(c).Width(900).Height(640).Background(p.Background).Children(func() {
			a.hdsLazyPage(c, p, hdsSel{Store: store}, cr)
		})
	}, 900, 640)
	shot := func(name string) {
		if os.Getenv("ALMA_AGENTS_SHOTS") != "" {
			tt.SetScale(2)
			tt.Frame()
			hdsAgentsShot(t, tt, name)
			tt.SetScale(1)
		}
	}
	click := func(text string) {
		t.Helper()
		if err := tt.Click(text); err != nil {
			t.Fatalf("%v: %v", err, tt.Texts())
		}
		for range 4 {
			tt.Advance(200 * time.Millisecond)
			tt.Frame()
		}
	}
	tt.Frame()
	tt.Frame()
	click("Default account")
	if !tt.HasText("Work") || !tt.HasText("Client") {
		t.Fatalf("menu: %v", tt.Texts())
	}
	shot("newchat-menu-light")
	click("Work")
	if cr.accountID() != "a1" || !tt.HasText("Work") || tt.HasText("Default account") {
		t.Fatalf("picked %q: %v", cr.accountID(), tt.Texts())
	}
	tt.SetDark(true)
	p = theme.Dark()
	click("Work")
	shot("newchat-menu-dark")
}

func TestHdsCodexAccountCatalog(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	a := New()
	defer a.Close()
	store, give := hdsAccountsStore(t)
	give(map[string]any{"id": "a", "name": "Work", "agent": "codex"}, map[string]any{"id": "b", "name": "Private", "agent": "codex"})
	cr := &hdsCreating{agent: "codex", store: store, lazy: true, ws: herdr.Workspace{ID: "hc:w1"}, cwd: "/project"}
	for id, level := range map[string]string{"a": "ultra", "b": "low"} {
		a.hdsLaunchPut(cr.host, "codex", cr.cwd, id, herdr.AgentLaunch{
			Models:    []herdr.AgentModelOption{{ID: "demo", HasEfforts: true, Efforts: []string{level}}},
			ModelArgs: []string{"--model", "{model}"}, EffortArgs: []string{"--effort", "{effort}"},
		})
	}
	hdsRememberAccount("codex", "a")
	first := a.hdsLaunchOf(cr, nil)
	if first == nil || first.account != "a" || !first.loaded {
		t.Fatal("saved account was not loaded")
	}
	first.setModel("demo")
	first.setEffort("ultra")
	cr.account = "b"
	other := a.hdsLaunchOf(cr, nil)
	if other == first || other.model != "demo" || other.effort != "" || other.opts.EffortsFor("demo")[0] != "low" {
		t.Fatalf("stale choice: %+v", other)
	}
	if _, ok := a.hdsLaunchCached(cr.host, "codex", "/other", ""); ok {
		t.Fatal("default account inherited another catalog")
	}
}
