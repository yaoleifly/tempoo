package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/nodechild"
	"github.com/yetone/alma/server-go/internal/router"
)

// G155: GET /api/lead/all with nothing leading, while Node is idle.
func TestG155LeadAllIdle(t *testing.T) {
	user := t.TempDir()
	t.Setenv("ALMA_USER_DATA_DIR", user)
	t.Setenv("ALMA_NODE_GEN_LAZY_LEADS", "")
	s := &Server{Child: nodechild.New(nodechild.Config{Lazy: true})}
	reg := router.New("")
	s.registerLeadAllIdle(reg)
	get := func() string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/lead/all", nil)
		rt := reg.Lookup(req)
		if rt == nil {
			t.Fatal("no route")
		}
		w := httptest.NewRecorder()
		if err := rt.Handler(w, req, nil, false); errors.Is(err, httpx.ErrDefer) {
			return "defer"
		} else if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(w.Body.String())
	}
	const none = `{"leads":[],"childThreads":[]}`
	if got := get(); got != none {
		t.Fatal("no store:", got)
	}
	file := filepath.Join(user, "leads", "leads.json")
	os.MkdirAll(filepath.Dir(file), 0o755)
	for body, want := range map[string]string{
		// Leads at rest: none shows, their threads are named still.
		`{"version":2,"leads":{"herdr:hc:t4g":{"ref":"herdr:hc:t4g","title":"a","goal":"","active":false,"createdAt":1,"updatedAt":2,"children":[]},
			"alma:t1":{"ref":"alma:t1","active":0,"children":[{"ref":"alma:t2","n":1,"archived":true},{"ref":"alma:t1","n":2,"archived":true},{"ref":"herdr:hc:t9","n":3,"archived":true}]}},"handoffs":[]}`: `{"leads":[],"childThreads":["t2"]}`,
		`{"version":2,"leads":{"alma:t1":{"active":false,"children":[{"n":1,"archived":true}]}}}`: none, // no ref
		// Version 1: its herdr leads are turned off at load.
		`{"leads":{"herdr:w1:p1":{"ref":"herdr:w1:p1","active":true,"children":[]}}}`:             none,
		`{"version":2,"leads":{"herdr:w1:p1":{"ref":"herdr:w1:p1","active":true,"children":[]}}}`: "defer",
		`{"leads":{"alma:t1":{"ref":"alma:t1","active":true,"children":[]}}}`:                     "defer",
		`{"version":2,"leads":{"alma:t1":{"active":false,"children":[{"ref":"alma:t2"}]}}}`:       "defer", // a thread
		`{"version":2,"leads":{"alma:t1":{"active":false}}}`:                                      "defer", // children threw
		`{"version":2,"leads":{"alma:t1":null}}`:                                                  "defer",
		`{"leads":{"x":{"ref":1,"children":[]}}}`:                                                 "defer", // startsWith threw
		`{"version":2,"leads":{"alma:t1":{"active":false,"children":[null]}}}`:                    "defer",
		`{"version":2,"leads":[{"active":true,"children":[]}]}`:                                   "defer",
		`{"version":2,"leads":[]}`:                                                                none,
		`{"leads":null}`:                                                                          none,
		`[1]`:                                                                                     none,
		`{torn`:                                                                                   none,
	} {
		os.WriteFile(file, []byte(body), 0o644)
		if got := get(); got != want {
			t.Errorf("%s: %s, want %s", body, got, want)
		}
	}
	if r := s.Child.WakeReason(); r != "" {
		t.Fatal("Node woken:", r)
	}
	os.WriteFile(file, []byte(`{"version":2,"leads":{}}`), 0o644)
	t.Setenv("ALMA_NODE_GEN_LAZY_LEADS", "1")
	if got := get(); got != "defer" {
		t.Fatal("kill switch:", got)
	}
}

// lead.ts all()/load() as ported.
func TestG155LeadAllNodeSource(t *testing.T) {
	read := func(f string) string {
		src, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", f))
		if err != nil {
			t.Skip(err)
		}
		return string(src)
	}
	lead, routes, server := read("lead/lead.ts"), read("lead/routes.ts"), read("server.ts")
	for _, want := range []string{
		"        const leads = Object.values(this.store.leads)\n            .filter(l => l.active || l.children.some(c => !c.archived))",
		"        if (!raw || typeof raw !== 'object' || !raw.leads || typeof raw.leads !== 'object') return null;\n        const store: Store = { version: 2, leads: raw.leads, handoffs: Array.isArray(raw.handoffs) ? raw.handoffs : [] };",
		"if ((raw.version as number) !== 2) for (const l of Object.values(store.leads)) if (l.ref.startsWith('herdr:')) l.active = false;",
	} {
		if !strings.Contains(lead, want) {
			t.Errorf("lead.ts lost %q", want)
		}
	}
	if !strings.Contains(routes, "route('get', '/api/lead/all', () => leads.all());") {
		t.Error("routes.ts lost /api/lead/all")
	}
	if !strings.Contains(server, "const leadsFile = path.join(app?.getPath ? app.getPath('userData') : process.cwd(), 'leads', 'leads.json');") {
		t.Error("server.ts moved leads.json")
	}
}
