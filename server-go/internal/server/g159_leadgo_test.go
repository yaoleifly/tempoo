package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lead"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const g159Schema = crystalReadsSchema + `
CREATE TABLE workspaces (id TEXT PRIMARY KEY NOT NULL, path TEXT NOT NULL, name TEXT NOT NULL, remote_host_id TEXT,
 is_temporary INTEGER DEFAULT 0, created_at TEXT, updated_at TEXT);
`

func newG159Server(t *testing.T) *Server {
	t.Helper()
	t.Setenv("ALMA_USER_DATA_DIR", t.TempDir())
	data := t.TempDir()
	db := routetest.DB(t, g159Schema)
	s := &Server{db: db, cfg: Config{DataDir: data}, herdrRT: &herdr.Runtime{}, herdrSvc: &herdr.Service{DataDir: data}}
	s.leadGoRegister(router.New(""))
	if s.leads == nil {
		t.Fatal("not built")
	}
	t.Cleanup(s.leads.Stop)
	return s
}

func TestG159LeadGoRegister(t *testing.T) {
	t.Setenv("ALMA_USER_DATA_DIR", t.TempDir())
	data := t.TempDir()
	// No Go herdr: Node keeps leads.
	off := &Server{cfg: Config{DataDir: data}}
	off.leadGoRegister(router.New(""))
	if off.leads != nil || off.leadGoNodeEnv() != nil {
		t.Fatal("built without Go's herdr")
	}

	s := &Server{cfg: Config{DataDir: data}, herdrRT: &herdr.Runtime{}, herdrSvc: &herdr.Service{DataDir: data}}
	t.Setenv(leadsNodeKey, "1")
	s.leadGoRegister(router.New(""))
	if s.leads != nil {
		t.Fatal("kill switch ignored")
	}
	os.Unsetenv(leadsNodeKey)

	reg := router.New("")
	reg.Handle("GET", "/api/lead/all", g22IdleGroup, false, nil)   // G155's idle reader
	reg.Handle("GET", "/api/lead/links", g22IdleGroup, false, nil) // G156's
	s.leadGoRegister(reg)
	if s.leads == nil || strings.Join(s.leadGoNodeEnv(), " ") != "ALMA_GO_LEADS=1" {
		t.Fatal("not built")
	}
	t.Cleanup(s.leads.Stop)
	for _, p := range []string{"GET /api/lead/all", "GET /api/lead/links", "GET /api/lead/status", "GET /api/lead/read", "GET /api/lead/targets",
		"POST /api/lead/start", "POST /api/lead/stop", "POST /api/lead/goal", "POST /api/lead/spawn", "POST /api/lead/send",
		"POST /api/lead/wait", "POST /api/lead/attach", "POST /api/lead/archive", "POST /api/lead/handoff", "POST /api/lead/gate"} {
		method, path, _ := strings.Cut(p, " ")
		rt := reg.Lookup(httptest.NewRequest(method, path, nil))
		if rt == nil || rt.Group != herdr.Group || rt.Handler == nil {
			t.Fatal("route", p, rt)
		}
	}
	// The store lives with the user's data, as Node's did.
	if want := filepath.Join(os.Getenv("ALMA_USER_DATA_DIR"), "leads"); !strings.HasPrefix(s.leadsFile(), want) {
		t.Fatal("store outside", want)
	}
}

func TestG159LeadNodeOps(t *testing.T) {
	s := newG159Server(t)
	ctx := context.Background()
	op := func(kv ...any) *jsonx.Object {
		b := jsonx.NewObject()
		for i := 0; i+1 < len(kv); i += 2 {
			b.Set(kv[i].(string), kv[i+1])
		}
		return s.leadNodeOp(ctx, b)
	}
	if got := op("op", "isLead", "threadId", "t1").String(); got != `{"value":false}` {
		t.Fatal(got)
	}
	if got := op("op", "context", "threadId", "t1").String(); got != `{"value":null}` {
		t.Fatal(got)
	}
	if got := op("op", "nope").String(); got != `{"error":{"status":400,"message":"unknown op"}}` {
		t.Fatal(got)
	}
	body := jsonx.NewObject()
	body.Set("ref", "alma:missing")
	if got := op("op", "start", "body", body).String(); got != `{"error":{"status":404,"message":"Thread not found"}}` {
		t.Fatal(got)
	}
	if got := op("op", "start").String(); !strings.HasPrefix(got, `{"error":{"status":400,`) {
		t.Fatal(got)
	}

	// Over HTTP: a body that is not an object.
	rec := httptest.NewRecorder()
	s.serveLeadNode(rec, httptest.NewRequest(http.MethodPost, leadNodePath, strings.NewReader("[1]")))
	if rec.Code != http.StatusBadRequest {
		t.Fatal(rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.serveLeadNode(rec, httptest.NewRequest(http.MethodPost, leadNodePath, strings.NewReader(`{"op":"isLead","threadId":"x"}`)))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"value":false}` {
		t.Fatal(rec.Code, rec.Body.String())
	}

	none := &Server{}
	if got := none.leadNodeOp(ctx, jsonx.NewObject()).String(); got != `{"error":{"status":503,"message":"leads are not running"}}` {
		t.Fatal(got)
	}
}

func TestG159DeleteLeadChild(t *testing.T) {
	s := newG159Server(t)
	reg := router.New("")
	var got []string
	status, answer := 0, ""
	fake := func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		got = append(got, r.Method+" "+r.URL.Path+" "+string(body))
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
		return nil
	}
	reg.Handle(http.MethodDelete, "/api/threads/:id", "", false, fake)
	reg.Handle(http.MethodPost, "/api/herdr/delete", "", true, fake)
	s.Registry = reg
	s.setEarlyReady()
	h := &leadHost{s: s}
	for _, c := range []struct {
		ref    string
		status int
		answer string
		fails  string
	}{
		{"alma:t1", 204, "", ""},
		{"alma:t1", 404, `{"error":"Thread not found"}`, ""}, // gone already
		{"alma:t1", 500, `{"error":"disk full"}`, "disk full"},
		{"herdr:w1:p1", 200, `{"ok":true,"removed":[]}`, ""},
		{"herdr:w1:p1", 200, `{"error":{"code":"not_found","message":"no herdr chat w1:p1"}}`, ""},
		{"herdr:w1:p1", 502, `{"error":{"code":"herdr_unavailable","message":"herdr is not running"}}`, "herdr is not running"},
		{"herdr:w1:p1", 502, ``, "herdr did not answer"},
	} {
		got, status, answer = nil, c.status, c.answer
		err := h.DeleteLeadChild(context.Background(), lead.ParseRef(c.ref))
		if (err == nil) != (c.fails == "") || err != nil && err.Error() != c.fails {
			t.Errorf("%s %d %s: %v", c.ref, c.status, c.answer, err)
		}
		want := "DELETE /api/threads/t1 "
		if c.ref != "alma:t1" {
			want = `POST /api/herdr/delete {"pane":"w1:p1"}`
		}
		if len(got) != 1 || got[0] != want {
			t.Errorf("%s asked %q", c.ref, got)
		}
	}
}

func TestG159LeadErrStatus(t *testing.T) {
	for _, c := range []struct {
		err  error
		want int
	}{
		{&lead.Error{Status: 409, Msg: "x"}, 409},
		{&lead.RPCError{Code: "herdr_unavailable", Message: "x"}, 503},
		{&lead.RPCError{Code: "pane_not_found", Message: "x"}, 400},
		{errors.New("x"), 500},
	} {
		if got := leadErrStatus(c.err); got != c.want {
			t.Fatal(c.err, got)
		}
	}
}

func TestG159LeadHostReads(t *testing.T) {
	s := newG159Server(t)
	db := s.DB()
	ctx := context.Background()
	h := &leadHost{s: s}
	mustExec(t, db, `INSERT INTO workspaces (id, path, name) VALUES ('w1', '/src/app', 'app')`)
	mustExec(t, db, `INSERT INTO workspaces (id, path, name, remote_host_id) VALUES ('w2', '/remote', 'r', 'h1')`)
	mustExec(t, db, `INSERT INTO workspaces (id, path, name, is_temporary) VALUES ('w3', '/tmp/x', 't', 1)`)
	crThread(t, db, "t1", false,
		user("Fix the login bug"),
		`{"role":"assistant","parts":[{"type":"text","text":"  Looking.  "},{"type":"tool-bash"},{"type":"text","text":"Done "}]}`,
		`{"role":"assistant","parts":[{"type":"text","text":"from a subagent"}]}`,
		`{"role":"system","parts":[{"type":"text","text":"sys"}]}`,
		`{"role":"assistant","parts":[{"type":"reasoning","text":"hmm"}]}`,
	)
	mustExec(t, db, `UPDATE chat_messages SET parent_tool_call_id = 'call1' WHERE id = 't1-2'`)
	for id, ws := range map[string]string{"t1": "w1", "t2": "w2", "t3": "w3"} {
		if id != "t1" {
			crThread(t, db, id, false)
		}
		mustExec(t, db, `UPDATE chat_threads SET workspace_id = ? WHERE id = ?`, ws, id)
	}

	if th := h.Thread(ctx, "t1"); th == nil || th.Title != "T t1" || th.ProjectID != "w1" || th.Cwd != "/src/app" {
		t.Fatal(th)
	}
	for _, id := range []string{"t2", "t3"} {
		if th := h.Thread(ctx, id); th == nil || th.Cwd != "" {
			t.Fatal(id, th)
		}
	}
	if h.Thread(ctx, "gone") != nil {
		t.Fatal("a missing thread")
	}

	got := h.AlmaMessages(ctx, "t1", 10)
	if len(got) != 2 || got[0] != (lead.Message{Role: "user", Text: "Fix the login bug"}) || got[1] != (lead.Message{Role: "assistant", Text: "Looking.  \nDone"}) {
		t.Fatalf("%+v", got)
	}
	if got := h.AlmaMessages(ctx, "t1", 1); len(got) != 1 || got[0].Role != "assistant" {
		t.Fatalf("%+v", got)
	}
	if h.AlmaMessages(ctx, "gone", 10) != nil {
		t.Fatal("a missing thread")
	}

	// Without the desktop app, no other computers.
	if list, err := h.Computers(ctx); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	status, body, err := h.Remote(ctx, "c1", "GET", "panes", nil)
	if err != nil || status != 503 || !strings.Contains(jsonx.MarshalString(body), "isn't connected") {
		t.Fatal(status, body, err)
	}
	if ok, err := h.WaitsOnUser(ctx, "t1"); ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestG159LeadsNodeSource(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", "server.ts"))
	if err != nil {
		t.Skip(err)
	}
	s := string(src)
	for _, want := range []string{
		"process.env.ALMA_GO_LEADS === '1' && GO_PLUGIN_SET_URL",
		"const leads = goLeads ? null : new LeadService(",
		"'" + leadNodePath + "'",
		"this.app.post('/__alma_go/lead-host'",
		"goLeadProxy ? await goLeadProxy.contextFor(threadId)",
	} {
		if !strings.Contains(s, want) {
			t.Fatal("server.ts lacks", want)
		}
	}
	if strings.Count(s, "new LeadService(") != 1 || strings.Count(s, "registerLeadRoutes(this.app, leads)") != 1 {
		t.Fatal("Node builds a LeadService under ALMA_GO_LEADS=1")
	}
}

func TestG159LeadParentMetadataAndBackfill(t *testing.T) {
	s := newG159Server(t)
	db := s.DB()
	ctx := context.Background()
	h := &leadHost{s: s}
	crThread(t, db, "lead1", false)
	crThread(t, db, "legacy1", false)
	mustExec(t, db, `UPDATE chat_threads SET updated_at = '2026-01-01T00:00:00.000Z' WHERE id = 'legacy1'`)

	// CreateLeadThread stamps metadata.leadParentId and keeps no-project when preserveNoProject=true.
	childID, err := h.CreateLeadThread(ctx, "Sub", "", "", "", "lead1", true, false)
	if err != nil {
		t.Fatal(err)
	}
	var parentMeta, wsID sql.NullString
	if err := db.QueryRow(`SELECT json_extract(metadata, '$.leadParentId'), workspace_id FROM chat_threads WHERE id = ?`, childID).Scan(&parentMeta, &wsID); err != nil {
		t.Fatal(err)
	}
	if parentMeta.String != "lead1" {
		t.Fatalf("CreateLeadThread leadParentId = %q, want lead1", parentMeta.String)
	}
	if wsID.Valid && wsID.String != "" {
		t.Fatalf("expected preserveNoProject to keep workspace_id NULL, got %q", wsID.String)
	}

	// Isolated lead child stamps is_incognito=1, metadata.isolated=true, metadata.leadParentId, and keeps workspace_id NULL.
	isoID, err := h.CreateLeadThread(ctx, "Blind Review", "", "", "", "lead1", true, true)
	if err != nil {
		t.Fatal(err)
	}
	var isoInc int
	var isoFlag sql.NullInt64
	var isoParent, isoWS sql.NullString
	if err := db.QueryRow(`SELECT is_incognito, json_extract(metadata, '$.isolated'), json_extract(metadata, '$.leadParentId'), workspace_id FROM chat_threads WHERE id = ?`, isoID).Scan(&isoInc, &isoFlag, &isoParent, &isoWS); err != nil {
		t.Fatal(err)
	}
	if isoInc != 1 || isoFlag.Int64 != 1 || isoParent.String != "lead1" || (isoWS.Valid && isoWS.String != "") {
		t.Fatalf("isolated thread row mismatch: inc=%d iso=%v parent=%q ws=%v", isoInc, isoFlag, isoParent.String, isoWS)
	}

	// Backfill from leads.json stamps missing leadParentId without changing updated_at.
	startBody := jsonx.NewObject()
	startBody.Set("ref", "alma:lead1")
	if _, err := s.leads.StartLead(ctx, startBody); err != nil {
		t.Fatal(err)
	}
	attachBody := jsonx.NewObject()
	attachBody.Set("lead", "alma:lead1")
	attachBody.Set("child", "alma:legacy1")
	if _, err := s.leads.Attach(ctx, attachBody); err != nil {
		t.Fatal(err)
	}
	// Clear metadata to simulate a pre-fix DB row, then run backfill.
	mustExec(t, db, `UPDATE chat_threads SET metadata = '{}', updated_at = '2026-01-01T00:00:00.000Z' WHERE id = 'legacy1'`)
	s.backfillLeadParentIds(ctx, db)
	var backfilled, updatedAt string
	if err := db.QueryRow(`SELECT json_extract(metadata, '$.leadParentId'), updated_at FROM chat_threads WHERE id = 'legacy1'`).Scan(&backfilled, &updatedAt); err != nil {
		t.Fatal(err)
	}
	if backfilled != "lead1" {
		t.Fatalf("backfilled leadParentId = %q, want lead1", backfilled)
	}
	if updatedAt != "2026-01-01T00:00:00.000Z" {
		t.Fatalf("backfill mutated updated_at to %q", updatedAt)
	}
}

func TestG159LeadHerdrPanesPreservesWorkspaceID(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	snap, err := jsonx.Parse([]byte(`{"workspaces":[{"workspace_id":"hc:w1","folder":"/code/alma"}],"panes":[{"pane_id":"hc:p1","workspace_id":"hc:w1","agent":"claude","agent_status":"idle","turn_title":"Lead"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	old := &g136Old{snap: snap.(*jsonx.Object)}
	rt := herdr.NewRuntime(herdr.RuntimeOptions{
		DataDir:         data,
		Old:             old,
		NoCore:          true,
		Hub:             herdr.HerdrHubOptions{Present: func(p string) bool { return p == "/x/herdr.sock" }},
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            func(...string) string { return "" },
		ClaudeProcesses: func(context.Context) []string { return nil },
		ClaudeDirs:      func() []string { return nil },
		CodexHomes:      func() []string { return nil },
		Finders:         func(o herdr.SessionNamersOptions) herdr.SessionNamersOptions { return o },
	})
	rt.Start()
	defer rt.Stop()
	deadline := time.Now().Add(3 * time.Second)
	for rt.Hub.CurrentSnapshot() == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	h := leadHerdr{rt: rt}
	panes := h.Panes()
	if len(panes) != 1 {
		t.Fatalf("expected 1 pane, got %+v", panes)
	}
	if panes[0].ID != "hc:p1" || panes[0].WorkspaceID != "hc:w1" || panes[0].Cwd != "/code/alma" {
		t.Fatalf("unexpected pane: %+v", panes[0])
	}
}

func TestG159LeadHostInstalledAgentsUsesHerdrProbe(t *testing.T) {
	s := newG159Server(t)
	s.herdrRT.Installed = herdr.NewInstalledAgents(herdr.InstalledAgentsOptions{
		GOOS:   "darwin",
		Home:   t.TempDir(),
		Getenv: func(string) string { return "" },
		OnPath: func() map[string]bool {
			return map[string]bool{"omp": true, "opencode": true, "grok": true, "devin": true, "hermes": true, "amp": true}
		},
		Run: func(context.Context, string, []string, string, []string) string { return "" },
	})
	h := &leadHost{s: s}
	got, err := h.InstalledAgents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	has := map[string]bool{}
	for _, a := range got {
		has[a] = true
	}
	for _, want := range []string{"omp", "amp", "opencode", "devin", "hermes", "grok"} {
		if !has[want] {
			t.Fatalf("InstalledAgents = %v, missing %q", got, want)
		}
	}
}
