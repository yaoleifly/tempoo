package server

import (
	"context"
	"math"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/legion"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const g160Schema = g159Schema + `
CREATE TABLE usage_records (id TEXT PRIMARY KEY, message_id TEXT NOT NULL, thread_id TEXT NOT NULL, model TEXT, provider_id TEXT,
 date TEXT NOT NULL, input_tokens INTEGER DEFAULT 0, output_tokens INTEGER DEFAULT 0, cached_input_tokens INTEGER DEFAULT 0,
 cache_write_input_tokens INTEGER DEFAULT 0, reasoning_tokens INTEGER DEFAULT 0, total_tokens INTEGER DEFAULT 0,
 timestamp TEXT NOT NULL, created_at TEXT NOT NULL);
`

func TestG160LegionGoRegister(t *testing.T) {
	t.Setenv("ALMA_USER_DATA_DIR", t.TempDir())
	data := t.TempDir()
	// No Go leads: Node keeps legion.
	off := &Server{cfg: Config{DataDir: data}, herdrRT: &herdr.Runtime{}, herdrSvc: &herdr.Service{DataDir: data}}
	off.legionGoRegister(router.New(""))
	if off.legion != nil || off.legionGoNodeEnv() != nil {
		t.Fatal("built without Go's leads")
	}

	s := newG159Server(t)
	t.Setenv(legionNodeKey, "1")
	s.legionGoRegister(router.New(""))
	if s.legion != nil {
		t.Fatal("kill switch ignored")
	}
	os.Unsetenv(legionNodeKey)

	reg := router.New("")
	s.legionGoRegister(reg)
	if s.legion == nil || strings.Join(s.legionGoNodeEnv(), " ") != "ALMA_GO_LEGION=1" {
		t.Fatal("not built")
	}
	t.Cleanup(s.legion.Stop)
	for _, p := range []string{"GET /api/legion/roster", "GET /api/legion/squads", "GET /api/legion/op", "GET /api/legion/active",
		"GET /api/legion/bases", "POST /api/legion/scaffold", "POST /api/legion/deploy", "POST /api/legion/spawn",
		"POST /api/legion/report", "POST /api/legion/answer", "POST /api/legion/withdraw", "POST /api/legion/unit/import"} {
		method, path, _ := strings.Cut(p, " ")
		rt := reg.Lookup(httptest.NewRequest(method, path, nil))
		if rt == nil || rt.Group != herdr.Group || rt.Handler == nil {
			t.Fatal("route", p, rt)
		}
	}
	// Node gets told, with herdr's and leads' keys.
	if env := strings.Join(s.herdrGoNodeEnv(), " "); !strings.Contains(env, "ALMA_GO_LEGION=1") || !strings.Contains(env, "ALMA_GO_LEADS=1") {
		t.Fatal(env)
	}
	if want := filepath.Join(os.Getenv("ALMA_USER_DATA_DIR"), "legion"); !strings.HasPrefix(s.legionFile(), want) {
		t.Fatal("store outside", want)
	}
}

func TestG160LegionHostProjects(t *testing.T) {
	db := routetest.DB(t, g160Schema)
	for _, q := range []string{
		`INSERT INTO workspaces (id, path, name) VALUES ('w1', '/src/shop', 'shop')`,
		`INSERT INTO workspaces (id, path, name, remote_host_id) VALUES ('w2', '/src/far', 'far', 'h1')`,
		`INSERT INTO workspaces (id, path, name, is_temporary) VALUES ('w3', '/src/tmp', 'tmp', 1)`,
		`INSERT INTO workspaces (id, path, name, remote_host_id) VALUES ('w4', '/src/shop', 'remote shop', 'h1')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{db: db}
	h := &legionHost{s: s, lh: &leadHost{s: s}}
	host := h.host()
	if p := host.Project("w1"); p == nil || *p != (legion.Project{ID: "w1", Name: "shop", Cwd: "/src/shop"}) {
		t.Fatal(p)
	}
	for _, id := range []string{"w2", "w3", "nope"} {
		if p := host.Project(id); p != nil {
			t.Fatal(id, p)
		}
	}
	if p := host.ProjectAt("/src/shop"); p == nil || p.ID != "w1" {
		t.Fatal(p)
	}
	if p := host.ProjectAt("/src/far"); p != nil {
		t.Fatal("a remote workspace", p)
	}
	// No herdr here: a member cannot start.
	if _, err := host.StartHerdr(context.Background(), legion.HerdrStart{Text: "x"}); err == nil || err.Error() != "herdr is not running" {
		t.Fatal(err)
	}
	// Another computer is nil without the in-app browser link.
	if o, err := host.RemoteBase(context.Background(), "c1"); o != nil || err != nil {
		t.Fatal(o, err)
	}
	// Changed and Notify without a hub or push do nothing.
	host.Changed()
	host.Notify("alma:T1", "t", "b", nil)
}

func TestG160AlmaCost(t *testing.T) {
	db := routetest.DB(t, g160Schema)
	for _, q := range []string{
		`INSERT INTO usage_records (id, message_id, thread_id, model, date, input_tokens, output_tokens, cached_input_tokens, cache_write_input_tokens, timestamp, created_at)
		 VALUES ('u0', 'm0', 'T1', 'claude-x', '2026-12-01', 9000000, 0, 0, 0, '2026-12-01T09:59:59.999Z', '')`,
		`INSERT INTO usage_records (id, message_id, thread_id, model, date, input_tokens, output_tokens, cached_input_tokens, cache_write_input_tokens, timestamp, created_at)
		 VALUES ('u1', 'm1', 'T1', 'claude-x', '2026-12-01', 1000000, 500000, 0, 0, '2026-12-01T10:00:00.000Z', '')`,
		`INSERT INTO usage_records (id, message_id, thread_id, model, date, input_tokens, output_tokens, cached_input_tokens, cache_write_input_tokens, timestamp, created_at)
		 VALUES ('u2', 'm2', 'T1', 'claude-x', '2026-12-01', 1000000, 0, 900000, 0, '2026-12-01T11:00:00.000Z', '')`,
		`INSERT INTO usage_records (id, message_id, thread_id, model, date, input_tokens, output_tokens, cached_input_tokens, cache_write_input_tokens, timestamp, created_at)
		 VALUES ('u3', 'm3', 'T1', NULL, '2026-12-01', 1000000, 0, 0, 0, '2026-12-01T11:00:00.000Z', '')`,
		`INSERT INTO usage_records (id, message_id, thread_id, model, date, input_tokens, output_tokens, cached_input_tokens, cache_write_input_tokens, timestamp, created_at)
		 VALUES ('u4', 'm4', 'T2', 'claude-x', '2026-12-01', 1000000, 0, 0, 0, '2026-12-01T11:00:00.000Z', '')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	since := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC).UnixMilli()
	var asked []string
	price := func(model string) *legion.Pricing {
		asked = append(asked, model)
		if model == "claude-x" {
			return &legion.Pricing{Input: 3, Output: 15, CacheRead: 0.3}
		}
		return nil
	}
	f, err := almaCost(context.Background(), db, "T1", since, price)
	// Two million input, 1.1 of it at $3 and the 0.9 out of the cache at
	// $0.30, and half a million output at $15; the unpriced row adds nothing,
	// the row before since is left out.
	if err != nil || math.Abs(f-11.07) > 1e-9 || strings.Join(asked, ",") != ",claude-x" {
		t.Fatal(f, err, asked)
	}
	if f, err := almaCost(context.Background(), db, "T9", since, price); err != nil || f != 0 {
		t.Fatal(f, err)
	}

	// Through the host: an Alma thread costs nothing priced without the
	// catalogue, a herdr agent on another computer has no cost.
	s := &Server{db: db}
	h := (&legionHost{s: s, lh: &leadHost{s: s}}).host()
	if c, err := h.CostOf(context.Background(), "alma:T1", since); err != nil || c == nil || *c != 0 {
		t.Fatal(c, err)
	}
	if c, err := h.CostOf(context.Background(), "herdr:0123456789abcdef/p1", since); err != nil || c != nil {
		t.Fatal(c, err)
	}
}

func TestG160LegionPush(t *testing.T) {
	data := jsonx.NewObject()
	data.Set("legionOp", "op1")
	data.Set("lead", "spoofed")
	c := legionPush("alma:T1", "Won", "body", data)
	if c.ThreadID != "T1" || c.Kind != "legion" || c.Title != "Won" || len(c.Data) != 2 || c.Data[0] != [2]string{"legionOp", "op1"} || c.Data[1] != [2]string{"lead", "alma:T1"} {
		t.Fatal(c)
	}
	c = legionPush("herdr:0123456789abcdef/p7", "Ask", "b", nil)
	if c.ThreadID != "herdr:p7" {
		t.Fatal(c)
	}
	got := map[string]string{}
	for _, kv := range c.Data {
		got[kv[0]] = kv[1]
	}
	if got["lead"] != "herdr:0123456789abcdef/p7" || got["paneId"] != "p7" || got["computerId"] != "0123456789abcdef" {
		t.Fatal(c.Data)
	}
	if c = legionPush("weird", "x", "y", nil); c.ThreadID != "weird" {
		t.Fatal(c)
	}
}

func TestG160RemoteSysInfo(t *testing.T) {
	ok, _ := jsonx.Parse([]byte(`{"label":"0123456789abcdef","cores":8}`))
	noCores, _ := jsonx.Parse([]byte(`{"label":"0123456789abcdef"}`))
	bad, _ := jsonx.Parse([]byte(`{"error":"no","cores":8}`))
	if remoteSysInfo(200, ok) == nil || remoteSysInfo(500, ok) != nil || remoteSysInfo(200, noCores) != nil ||
		remoteSysInfo(200, bad) != nil || remoteSysInfo(200, nil) != nil {
		t.Fatal("remote sysinfo")
	}
}

func TestG160LegionChanges(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "gitconfig"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, ".config"), "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_CONFIG_GLOBAL": filepath.Join(home, "gitconfig"), "GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.invalid",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.invalid",
	} {
		t.Setenv(k, v)
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(args, err, string(out))
		}
	}
	write := func(name string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	write("a.txt")
	run("add", "a.txt")
	run("commit", "-qm", "a")
	run("checkout", "-qb", "legion/alpha")
	write("b.txt")
	write("c.txt")
	run("add", "b.txt", "c.txt")
	run("commit", "-qm", "b")
	run("checkout", "-q", "main")
	run("checkout", "-qb", "legion/bravo")
	write("b.txt")
	run("add", "b.txt")
	run("commit", "-qm", "b again")
	run("checkout", "-q", "main")
	run("branch", "other")
	c, err := legionChanges(context.Background(), dir)
	if err != nil || c.Files != 2 || strings.Join(c.Branches, ",") != "legion/alpha,legion/bravo" {
		t.Fatal(c, err)
	}
	if _, err := legionChanges(context.Background(), t.TempDir()); err == nil {
		t.Fatal("not a repository")
	}
}

func TestG160LegionNodeSource(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", "server.ts"))
	if err != nil {
		t.Skip(err)
	}
	s := string(src)
	for _, want := range []string{
		"const legion = process.env.ALMA_GO_LEGION === '1' ? null : new LegionService({",
		"if (legion) {\n            registerLegionRoutes(this.app, legion);\n            legion.start();",
	} {
		if !strings.Contains(s, want) {
			t.Fatal("server.ts lacks", want)
		}
	}
	if strings.Count(s, "new LegionService(") != 1 || strings.Count(s, "registerLegionRoutes(") != 1 {
		t.Fatal("Node builds a LegionService under ALMA_GO_LEGION=1")
	}
	if strings.Count(s, "installedAgents: installedCodingAgents,") != 2 || strings.Contains(s, "(['claude', 'codex', 'pi', 'agy'] as const)") {
		t.Fatal("Node Legion must share installedCodingAgents discovery with Lead")
	}
}

func TestG160LegionHerdrStartBody(t *testing.T) {
	withNew := legionHerdrStartBody(legion.HerdrStart{
		Text:         "go",
		Agent:        "claude",
		Title:        "Commander",
		Cwd:          "/code/app",
		Args:         []string{"--model", "opus"},
		NewWorkspace: true,
		Effort:       "high",
	})
	// A commander's thinking effort is the agent's own flag, put on by herdr's start (Discord: jym).
	if withNew.Val("reasoningEffort") != "high" {
		t.Fatalf("expected reasoningEffort=high, got %v", withNew.Val("reasoningEffort"))
	}
	if withNew.Val("new_workspace") != true {
		t.Fatalf("expected new_workspace=true, got %v", withNew.Val("new_workspace"))
	}
	if withNew.Val("cwd") != "/code/app" || withNew.Val("agent") != "claude" {
		t.Fatalf("unexpected body: %s", jsonx.MarshalString(withNew))
	}
	withoutNew := legionHerdrStartBody(legion.HerdrStart{
		Text:  "go",
		Agent: "claude",
		Title: "Commander",
		Cwd:   "/code/app",
	})
	if withoutNew.Has("reasoningEffort") {
		t.Fatalf("no effort, no reasoningEffort: %s", jsonx.MarshalString(withoutNew))
	}
	if withoutNew.Has("new_workspace") {
		t.Fatalf("expected new_workspace omitted when false, got %v", withoutNew.Val("new_workspace"))
	}
}
