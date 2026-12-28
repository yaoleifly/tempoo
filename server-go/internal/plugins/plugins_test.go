package plugins

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const schemaSQL = `
CREATE TABLE plugins (
	id TEXT PRIMARY KEY, name TEXT NOT NULL, version TEXT NOT NULL, description TEXT NOT NULL,
	author TEXT NOT NULL, icon TEXT, source TEXT NOT NULL, source_path TEXT NOT NULL, install_url TEXT,
	manifest TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1, settings TEXT NOT NULL DEFAULT '{}',
	installed_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE TABLE plugin_permissions (
	id TEXT PRIMARY KEY, plugin_id TEXT NOT NULL REFERENCES plugins(id) ON DELETE CASCADE,
	permission TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'pending', granted_at TEXT,
	created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE(plugin_id, permission)
);`

// fakeHost is Node's plugin host for the ops (electron/go-b94-bridge.ts
// over pluginManager), built the way pluginManager.loadPlugins builds its
// PluginInfo objects. Answers go through JSON, as over the bridge.
type fakeHost struct {
	t           *testing.T
	db          *sql.DB
	dir         string
	initialized bool
	order       []string
	plugins     map[string]*jsonx.Object
	known       []any
	failActive  map[string]string // id → activation error
	throw       map[string]string // op → thrown message
	ops         []string
	broadcasts  []string
	mu          sync.Mutex
}

func newFakeHost(t *testing.T, db *sql.DB, dir string) *fakeHost {
	return &fakeHost{t: t, db: db, dir: dir, plugins: map[string]*jsonx.Object{}, known: []any{},
		failActive: map[string]string{}, throw: map[string]string{}}
}

func (h *fakeHost) entry(p *jsonx.Object) *jsonx.Object {
	e := jsonx.NewObject()
	e.Set("id", p.Val("id"))
	e.Set("status", p.Val("status"))
	if p.Has("error") {
		e.Set("error", p.Val("error"))
	}
	if p.Has("installUrl") {
		e.Set("installUrl", p.Val("installUrl"))
	}
	e.Set("updatedAt", p.Val("updatedAt"))
	e.Set("permissions", p.Val("permissions"))
	e.Set("digest", digest(p))
	return e
}

// load is loadPlugins over the global directory (Go has presynced: a
// missing row fails the test).
func (h *fakeHost) load() {
	ents, _ := os.ReadDir(h.dir)
	sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		d := filepath.Join(h.dir, e.Name())
		data, err := os.ReadFile(filepath.Join(d, "manifest.json"))
		if err != nil {
			continue
		}
		m, vd := parseManifest(data)
		if vd != valid {
			continue
		}
		id := str0(m, "id")
		r, err := getRow(context.Background(), h.db, id)
		if err != nil || r == nil {
			h.t.Fatalf("load %s: no row (presync missed it): %v", id, err)
		}
		perms := []any{}
		rs, err := h.db.Query(`SELECT permission, status, granted_at FROM plugin_permissions WHERE plugin_id = ? ORDER BY rowid`, id)
		if err != nil {
			h.t.Fatal(err)
		}
		have := map[string]bool{}
		for rs.Next() {
			var perm, st string
			var g sql.NullString
			if err := rs.Scan(&perm, &st, &g); err != nil {
				h.t.Fatal(err)
			}
			pr := jsonx.NewObject()
			pr.Set("pluginId", id)
			pr.Set("permission", perm)
			pr.Set("status", st)
			if g.Valid {
				pr.Set("grantedAt", g.String)
			}
			perms = append(perms, pr)
			have[perm] = true
		}
		rs.Close()
		mp, _ := m.Val("permissions").([]any)
		for _, x := range mp {
			if !have[x.(string)] {
				h.t.Fatalf("load %s: permission %v not presynced", id, x)
			}
		}
		var settings any = jsonx.NewObject()
		if r.Settings != "" {
			settings, _ = jsonx.Parse([]byte(r.Settings))
		}
		status := "disabled"
		if r.Enabled {
			status = "enabled"
		}
		p := jsonx.NewObject()
		p.Set("id", id)
		p.Set("name", m.Val("name"))
		p.Set("version", m.Val("version"))
		p.Set("description", m.Val("description"))
		p.Set("author", m.Val("author"))
		if m.Has("icon") {
			p.Set("icon", m.Val("icon"))
		}
		p.Set("type", m.Val("type"))
		p.Set("source", "global")
		p.Set("sourcePath", d)
		p.Set("manifest", m)
		p.Set("status", status)
		p.Set("enabled", r.Enabled)
		p.Set("permissions", perms)
		p.Set("settings", settings)
		p.Set("installedAt", r.InstalledAt)
		p.Set("updatedAt", r.UpdatedAt)
		if h.plugins[id] == nil {
			h.order = append(h.order, id)
		}
		h.plugins[id] = p
	}
	h.initialized = true
}

func (h *fakeHost) activate(p *jsonx.Object) bool {
	id := str0(p, "id")
	if msg, ok := h.failActive[id]; ok {
		p.Set("status", "error")
		p.Set("error", msg)
		return false
	}
	p.Set("status", "enabled")
	return true
}

func (h *fakeHost) deactivate(p *jsonx.Object) {
	p.Set("status", "disabled")
	p.Set("enabled", false)
}

func (h *fakeHost) all() []any {
	out := []any{}
	for _, id := range h.order {
		out = append(out, h.plugins[id])
	}
	return out
}

func (h *fakeHost) send(ev string) { h.broadcasts = append(h.broadcasts, ev) }

func (h *fakeHost) Host(ctx context.Context, op string, args *jsonx.Object) (*jsonx.Object, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ops = append(h.ops, op)
	a, _ := jsonx.AsObject(jsonx.DeepClone(args))
	out := jsonx.NewObject()
	if msg, ok := h.throw[op]; ok {
		out.Set("threw", msg)
		return out, nil
	}
	id := str0(a, "id")
	p := h.plugins[id]
	answer := func(p *jsonx.Object) {
		out.Set("plugin", h.entry(p))
		out.Set("echo", p)
	}
	switch op {
	case "state":
		out.Set("initialized", h.initialized)
		list := []any{}
		for _, id := range h.order {
			list = append(list, h.entry(h.plugins[id]))
		}
		out.Set("plugins", list)
		out.Set("knownUpdates", h.known)
	case "enable":
		if p == nil {
			out.Set("found", false)
			break
		}
		p.Set("enabled", true)
		p.Set("updatedAt", a.Val("updatedAt"))
		ok := h.activate(p)
		if ok {
			h.send("plugin_enabled")
		}
		out.Set("found", true)
		out.Set("ok", ok)
		answer(p)
	case "disable":
		if p == nil {
			out.Set("found", false)
			break
		}
		h.deactivate(p)
		p.Delete("error")
		p.Set("updatedAt", a.Val("updatedAt"))
		h.send("plugin_disabled")
		out.Set("found", true)
		answer(p)
	case "notify":
		h.send("plugin_installed")
		answer(p)
	case "settings":
		p.Set("settings", a.Val("settings"))
		p.Set("updatedAt", a.Val("updatedAt"))
		h.send("plugin_settings_updated")
		out.Set("plugin", h.entry(p))
		out.Set("echo", p.Val("settings"))
	case "permission":
		perms, _ := p.Val("permissions").([]any)
		var ex *jsonx.Object
		for _, x := range perms {
			if o, _ := jsonx.AsObject(x); str0(o, "permission") == str0(a, "permission") {
				ex = o
			}
		}
		if a.Val("status") == "granted" {
			if ex != nil {
				ex.Set("status", "granted")
				ex.Set("grantedAt", a.Val("grantedAt"))
			} else {
				n := jsonx.NewObject()
				n.Set("pluginId", id)
				n.Set("permission", a.Val("permission"))
				n.Set("status", "granted")
				n.Set("grantedAt", a.Val("grantedAt"))
				p.Set("permissions", append(perms, n))
			}
		} else if ex != nil {
			ex.Set("status", "denied")
			ex.Delete("grantedAt")
		} else {
			n := jsonx.NewObject()
			n.Set("pluginId", id)
			n.Set("permission", a.Val("permission"))
			n.Set("status", "denied")
			p.Set("permissions", append(perms, n))
		}
		h.send("plugin_permissions_updated")
		out.Set("plugin", h.entry(p))
		out.Set("echo", p.Val("permissions"))
	case "deactivate":
		if p == nil {
			out.Set("found", false)
			break
		}
		h.deactivate(p)
		out.Set("found", true)
		out.Set("plugin", h.entry(p))
	case "forget":
		delete(h.plugins, id)
		for i, x := range h.order {
			if x == id {
				h.order = append(h.order[:i:i], h.order[i+1:]...)
				break
			}
		}
		h.known = dropUpdate(h.known, id)
		h.send("plugin_uninstalled")
	case "load":
		h.load()
		p = h.plugins[id]
		if p == nil {
			out.Set("found", false)
			break
		}
		if u, ok := a.Val("installUrl").(string); ok {
			p.Set("installUrl", u)
		}
		if a.Has("settings") {
			p.Set("settings", a.Val("settings"))
		}
		if a.Has("permissions") {
			p.Set("permissions", a.Val("permissions"))
		}
		out.Set("found", true)
		answer(p)
	case "activate":
		if p.Val("enabled") == true {
			h.activate(p)
		}
		if a.Val("event") == "updated" {
			h.known = dropUpdate(h.known, id)
			h.send("plugin_updated")
		} else {
			h.send("plugin_installed")
		}
		answer(p)
	case "refresh":
		for _, x := range h.order {
			h.deactivate(h.plugins[x])
		}
		h.order, h.plugins = nil, map[string]*jsonx.Object{}
		h.load()
		entries := []any{}
		for _, x := range h.order {
			if h.plugins[x].Val("enabled") == true {
				h.activate(h.plugins[x])
			}
			entries = append(entries, h.entry(h.plugins[x]))
		}
		out.Set("plugins", entries)
		out.Set("echo", h.all())
	case "set-updates":
		h.known, _ = a.Val("updates").([]any)
		h.send("plugin_updates_available")
	case "check-updates":
		out.Set("updates", []any{})
	default:
		return nil, fmt.Errorf("unknown op %s", op)
	}
	v, err := jsonx.Parse(jsonx.Marshal(out))
	if err != nil {
		return nil, err
	}
	o, _ := jsonx.AsObject(v)
	return o, nil
}

type env struct {
	t    *testing.T
	db   *sql.DB
	dir  string
	host *fakeHost
	reg  *router.Registry
	svc  *Service
}

func manifestJSON(id, version string, extra string) string {
	return fmt.Sprintf(`{"id":%q,"name":"Plugin %s","version":%q,"description":"d","author":{"name":"Ann"},"main":"main.js","engines":{"alma":">=0.1"},"type":"tool"%s}`, id, id, version, extra)
}

func writePlugin(t *testing.T, dir, id, version, extra string) string {
	t.Helper()
	d := filepath.Join(dir, sanitize(id))
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "manifest.json"), []byte(manifestJSON(id, version, extra)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "main.js"), []byte("module.exports = {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}

// newEnv is a plugins directory with the given plugins, loaded by the
// host the way Node starts (presync stands in for loadPlugins' saves).
func newEnv(t *testing.T, plugins ...string) *env {
	t.Helper()
	db := routetest.DB(t, schemaSQL)
	dir := filepath.Join(t.TempDir(), "plugins")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, id := range plugins {
		writePlugin(t, dir, id, "1.0.0", `,"permissions":["network"]`)
	}
	e := &env{t: t, db: db, dir: dir}
	e.host = newFakeHost(t, db, dir)
	_, list, err := scan(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := presync(context.Background(), db, list); err != nil {
		t.Fatal(err)
	}
	e.host.load()
	e.svc = &Service{DB: func() *sql.DB { return db }, Host: e.host.Host, Dir: func() (string, bool) { return dir, true }}
	e.reg = router.New("")
	Register(e.reg, e.svc)
	return e
}

func (e *env) want(method, target, body string, status int) any {
	e.t.Helper()
	return routetest.Want(e.t, e.reg, method, target, body, status)
}

func (e *env) obj(method, target, body string, status int) *jsonx.Object {
	e.t.Helper()
	return routetest.Obj(e.t, e.reg, method, target, body, status)
}

func (e *env) deferred(method, target, body string) {
	e.t.Helper()
	w, err := routetest.Do(e.t, e.reg, method, target, body)
	if !errors.Is(err, httpx.ErrDefer) {
		e.t.Fatalf("%s %s: %v (%d %s), want ErrDefer", method, target, err, w.Code, w.Body)
	}
	if w.Body.Len() != 0 {
		e.t.Fatalf("%s %s: deferred after writing %s", method, target, w.Body)
	}
}

// same is "the route answered the host's object": byte-equal JSON.
func (e *env) same(got any, id string) {
	e.t.Helper()
	if a, b := jsonx.MarshalString(got), jsonx.MarshalString(e.host.plugins[id]); a != b {
		e.t.Fatalf("answer differs from the host's object:\n got %s\nwant %s", a, b)
	}
}

func errMsg(v any) string {
	o, _ := jsonx.AsObject(v)
	return str0(o, "error")
}

func TestGetPlugins(t *testing.T) {
	e := newEnv(t, "a", "@scope/b")
	list, _ := e.want("GET", "/api/plugins", "", 200).([]any)
	if len(list) != 2 || jsonx.MarshalString(list) != jsonx.MarshalString(e.host.all()) {
		t.Fatalf("list %s", jsonx.MarshalString(list))
	}
	p, _ := jsonx.AsObject(list[0])
	want := "id,name,version,description,author,type,source,sourcePath,manifest,status,enabled,permissions,settings,installedAt,updatedAt"
	if got := strings.Join(p.Keys(), ","); got != want {
		t.Fatalf("keys %s", got)
	}
	e.same(e.want("GET", "/api/plugins/a", "", 200), "a")
	if m := errMsg(e.want("GET", "/api/plugins/nope", "", 404)); m != "Plugin not found" {
		t.Fatal(m)
	}
	e.deferred("GET", "/api/plugins/ui-host", "")
	e.deferred("GET", "/api/plugins/Commands", "")

	// The host's object changed by something Go cannot see: defer.
	e.host.plugins["a"].Set("version", "9.9.9")
	e.deferred("GET", "/api/plugins", "")
	e.deferred("GET", "/api/plugins/a", "")
	e.same(e.want("GET", "/api/plugins/@scope%2Fb", "", 200), "@scope/b")

	// Not loaded yet: Node's answer.
	e.host.initialized = false
	e.deferred("GET", "/api/plugins", "")
}

func TestEnableDisable(t *testing.T) {
	e := newEnv(t, "a")
	p := e.obj("POST", "/api/plugins/a/disable", "", 200)
	e.same(p, "a")
	if p.Val("enabled") != false || p.Val("status") != "disabled" {
		t.Fatalf("disable: %s", jsonx.MarshalString(p))
	}
	r, _ := getRow(context.Background(), e.db, "a")
	if r.Enabled || r.UpdatedAt != p.Val("updatedAt") {
		t.Fatalf("row %+v", r)
	}
	p = e.obj("POST", "/api/plugins/a/enable", "", 200)
	e.same(p, "a")
	if p.Val("enabled") != true || p.Val("status") != "enabled" {
		t.Fatalf("enable: %s", jsonx.MarshalString(p))
	}
	if r, _ := getRow(context.Background(), e.db, "a"); !r.Enabled {
		t.Fatal("row not enabled")
	}
	if m := errMsg(e.want("POST", "/api/plugins/x/enable", "", 404)); m != "Plugin not found or failed to enable" {
		t.Fatal(m)
	}
	if m := errMsg(e.want("POST", "/api/plugins/x/disable", "", 404)); m != "Plugin not found" {
		t.Fatal(m)
	}
	// Activation fails: enablePlugin returns false → the route's 404.
	e.obj("POST", "/api/plugins/a/disable", "", 200)
	e.host.failActive["a"] = "boom"
	if m := errMsg(e.want("POST", "/api/plugins/a/enable", "", 404)); m != "Plugin not found or failed to enable" {
		t.Fatal(m)
	}
	// The error key now sits last on the host's object; Go renders it.
	e.same(e.want("GET", "/api/plugins/a", "", 200), "a")
	e.host.throw["disable"] = "dispose failed"
	if m := errMsg(e.want("POST", "/api/plugins/a/disable", "", 500)); m != "Failed to disable plugin: dispose failed" {
		t.Fatal(m)
	}
}

func TestSettings(t *testing.T) {
	e := newEnv(t, "a")
	if s := jsonx.MarshalString(e.want("GET", "/api/plugins/a/settings", "", 200)); s != "{}" {
		t.Fatal(s)
	}
	got := e.want("PUT", "/api/plugins/a/settings", `{"x":1,"y":{"z":true}}`, 200)
	if s := jsonx.MarshalString(got); s != `{"x":1,"y":{"z":true}}` {
		t.Fatal(s)
	}
	got = e.want("PUT", "/api/plugins/a/settings", `{"x":2,"w":"s"}`, 200)
	if s := jsonx.MarshalString(got); s != `{"x":2,"y":{"z":true},"w":"s"}` {
		t.Fatal(s)
	}
	r, _ := getRow(context.Background(), e.db, "a")
	if r.Settings != `{"x":2,"y":{"z":true},"w":"s"}` {
		t.Fatal(r.Settings)
	}
	e.same(e.want("GET", "/api/plugins/a", "", 200), "a")
	if m := errMsg(e.want("PUT", "/api/plugins/x/settings", `{}`, 404)); m != "Plugin not found" {
		t.Fatal(m)
	}
	e.deferred("PUT", "/api/plugins/a/settings", `[1]`)
}

func TestPermissions(t *testing.T) {
	e := newEnv(t, "a")
	perms, _ := e.want("GET", "/api/plugins/a/permissions", "", 200).([]any)
	if len(perms) != 1 {
		t.Fatal(perms)
	}
	for body, msg := range map[string]string{
		`{}`:                                  "permission and status are required",
		`{"permission":"x"}`:                  "permission and status are required",
		`{"permission":"x","status":"maybe"}`: `Invalid status. Must be "granted" or "denied"`,
	} {
		if m := errMsg(e.want("PUT", "/api/plugins/a/permissions", body, 400)); m != msg {
			t.Fatalf("%s: %s", body, m)
		}
	}
	e.deferred("PUT", "/api/plugins/a/permissions", `{"permission":1,"status":"denied"}`)
	if m := errMsg(e.want("PUT", "/api/plugins/x/permissions", `{"permission":"x","status":"denied"}`, 404)); m != "Plugin not found" {
		t.Fatal(m)
	}
	got := e.want("PUT", "/api/plugins/a/permissions", `{"permission":"network","status":"denied"}`, 200)
	if s := jsonx.MarshalString(got); s != `[{"pluginId":"a","permission":"network","status":"denied"}]` {
		t.Fatal(s)
	}
	var g sql.NullString
	e.db.QueryRow(`SELECT granted_at FROM plugin_permissions WHERE plugin_id='a' AND permission='network'`).Scan(&g)
	if !g.Valid {
		t.Fatal("denied keeps the stored granted_at (upsert leaves it)")
	}
	got = e.want("PUT", "/api/plugins/a/permissions", `{"permission":"shell","status":"granted"}`, 200)
	list, _ := got.([]any)
	if len(list) != 2 {
		t.Fatal(jsonx.MarshalString(got))
	}
	e.same(e.want("GET", "/api/plugins/a", "", 200), "a")
}

func TestRefreshPresyncs(t *testing.T) {
	e := newEnv(t, "a")
	writePlugin(t, e.dir, "b", "1.0.0", `,"permissions":["fs","network"]`)
	o := e.obj("POST", "/api/plugins/refresh", "", 200)
	list, _ := o.Val("plugins").([]any)
	if len(list) != 2 || jsonx.MarshalString(list) != jsonx.MarshalString(e.host.all()) {
		t.Fatalf("refresh %s", jsonx.MarshalString(o))
	}
	e.host.throw["refresh"] = "x"
	if m := errMsg(e.want("POST", "/api/plugins/refresh", "", 500)); m != "Failed to refresh plugins: x" {
		t.Fatal(m)
	}
}

func TestUninstall(t *testing.T) {
	e := newEnv(t, "a", "b")
	e.svc.updates = []any{update("a", "1.0.0", "2.0.0", "u"), update("b", "1.0.0", "2.0.0", "u")}
	e.host.known, _ = jsonx.DeepClone(e.svc.updates).([]any)
	w, err := routetest.Do(t, e.reg, "DELETE", "/api/plugins/a", "")
	if err != nil || w.Code != 204 || w.Body.Len() != 0 {
		t.Fatalf("%v %d %s", err, w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "a")); !os.IsNotExist(err) {
		t.Fatal("files left")
	}
	var n int
	e.db.QueryRow(`SELECT (SELECT COUNT(*) FROM plugins WHERE id='a') + (SELECT COUNT(*) FROM plugin_permissions WHERE plugin_id='a')`).Scan(&n)
	if n != 0 || e.host.plugins["a"] != nil {
		t.Fatal("rows or host entry left")
	}
	o := e.obj("GET", "/api/plugins/updates/known", "", 200)
	if l, _ := o.Val("updates").([]any); len(l) != 1 {
		t.Fatal(jsonx.MarshalString(o))
	}
	if m := errMsg(e.want("DELETE", "/api/plugins/a", "", 404)); m != "Plugin not found" {
		t.Fatal(m)
	}
}

func TestInstallLocal(t *testing.T) {
	e := newEnv(t)
	src := t.TempDir()
	srcDir := writePlugin(t, src, "@me/tool", "1.2.0", `,"icon":"🔧","permissions":["network"]`)
	os.MkdirAll(filepath.Join(srcDir, "lib"), 0o700)
	os.WriteFile(filepath.Join(srcDir, "lib", "x.sh"), []byte("#!/bin/sh"), 0o755)
	body := jsonx.MarshalString(map[string]any{"sourcePath": srcDir})
	p := e.obj("POST", "/api/plugins", body, 201)
	e.same(p, "@me/tool")
	target := filepath.Join(e.dir, "-me-tool")
	if p.Val("sourcePath") != target || p.Val("icon") != "🔧" {
		t.Fatal(jsonx.MarshalString(p))
	}
	if st, err := os.Stat(filepath.Join(target, "lib", "x.sh")); err != nil || (goruntime.GOOS != "windows" && st.Mode().Perm() != 0o755) {
		t.Fatalf("copy: %v %v", st, err)
	}
	if st, _ := os.Stat(filepath.Join(target, "lib")); goruntime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", st.Mode())
	}
	// Installed already: the existing object, 201.
	e.same(e.want("POST", "/api/plugins", body, 201), "@me/tool")

	for b, msg := range map[string]string{
		`{}`: "sourcePath is required",
		jsonx.MarshalString(map[string]any{"sourcePath": filepath.Join(src, "none")}): "No manifest.json found at " + filepath.Join(src, "none"),
	} {
		if m := errMsg(e.want("POST", "/api/plugins", b, 400)); m != msg {
			t.Fatalf("%s: %s", b, m)
		}
	}
	bad := filepath.Join(src, "bad")
	os.MkdirAll(bad, 0o755)
	os.WriteFile(filepath.Join(bad, "manifest.json"), []byte(`{"id":"bad"}`), 0o644)
	if m := errMsg(e.want("POST", "/api/plugins", jsonx.MarshalString(map[string]any{"sourcePath": bad}), 400)); m != "Invalid manifest.json at "+bad {
		t.Fatal(m)
	}
	other := writePlugin(t, src, "c", "1.0.0", "")
	if m := errMsg(e.want("POST", "/api/plugins", jsonx.MarshalString(map[string]any{"sourcePath": other, "source": "local"}), 400)); m != "Local plugin installation requires workspace path" {
		t.Fatal(m)
	}
	e.deferred("POST", "/api/plugins", `{"sourcePath":"relative/dir"}`)
	e.deferred("POST", "/api/plugins", `{"sourcePath":5}`)
}

// zipball is a GitHub archive: repo-branch/<files>.
func zipball(t *testing.T, root string, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	zw.Create(root + "/")
	for _, n := range names {
		f, err := zw.Create(root + "/" + n)
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(files[n]))
	}
	zw.Close()
	return buf.Bytes()
}

type fakeGitHub struct {
	mu       sync.Mutex
	zips     map[string][]byte // path → body
	registry string
	hits     []string
}

func (g *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hits = append(g.hits, r.URL.Path)
	if r.URL.Path == "/registry.json" {
		if g.registry == "" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(g.registry))
		return
	}
	if b, ok := g.zips[r.URL.Path]; ok {
		w.Write(b)
		return
	}
	http.NotFound(w, r)
}

// withGitHub points the GitHub, raw and registry hosts at a local fake.
func withGitHub(t *testing.T) *fakeGitHub {
	g := &fakeGitHub{zips: map[string][]byte{}}
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	oldG, oldR, oldReg := GitHubBase, RawBase, RegistryURL
	GitHubBase, RawBase, RegistryURL = srv.URL, srv.URL+"/raw", srv.URL+"/registry.json"
	t.Cleanup(func() { GitHubBase, RawBase, RegistryURL = oldG, oldR, oldReg })
	return g
}

func update(id, cur, latest, src string) *jsonx.Object {
	u := jsonx.NewObject()
	u.Set("pluginId", id)
	u.Set("currentVersion", cur)
	u.Set("latestVersion", latest)
	u.Set("updateSource", src)
	return u
}

func TestInstallFromGitHub(t *testing.T) {
	g := withGitHub(t)
	e := newEnv(t)
	g.zips["/o/plugs/archive/refs/heads/dev.zip"] = zipball(t, "plugs-dev", map[string]string{
		"gh/manifest.json": manifestJSON("gh", "1.0.0", ""),
		"gh/main.js":       "x",
		"other/a.txt":      "not copied",
	})
	url := "https://github.com/o/plugs/tree/dev/gh"
	p := e.obj("POST", "/api/plugins", jsonx.MarshalString(map[string]any{"sourcePath": url}), 201)
	e.same(p, "gh")
	if p.Val("installUrl") != url {
		t.Fatal(jsonx.MarshalString(p))
	}
	r, _ := getRow(context.Background(), e.db, "gh")
	if r.InstallURL == nil || *r.InstallURL != url {
		t.Fatalf("row %+v", r)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "gh", "main.js")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "gh", "a.txt")); err == nil {
		t.Fatal("copied outside the path")
	}
	for u, msg := range map[string]string{
		"https://github.com/o/missing":        "Failed to download zipball: 404 Not Found",
		"https://github.com/o":                "Invalid GitHub URL: https://github.com/o",
		"https://github.com/o/plugs/tree/dev": "No manifest.json found in repository root",
	} {
		if m := errMsg(e.want("POST", "/api/plugins", jsonx.MarshalString(map[string]any{"sourcePath": u}), 400)); m != msg {
			t.Fatalf("%s: %s", u, m)
		}
	}
	e.deferred("POST", "/api/plugins", jsonx.MarshalString(map[string]any{"sourcePath": "https://github.com/o/p?x=1"}))
}

func TestCheckAndUpdate(t *testing.T) {
	g := withGitHub(t)
	e := newEnv(t, "a", "b")
	g.registry = `{"plugins":[{"id":"a","version":"1.1.0","repository":"https://github.com/o/plugs","path":"a"},{"id":"b","version":"1.0.0","repository":"https://github.com/o/plugs","path":"b"}]}`
	o := e.obj("GET", "/api/plugins/updates", "", 200)
	want := `{"updates":[{"pluginId":"a","currentVersion":"1.0.0","latestVersion":"1.1.0","updateSource":"https://github.com/o/plugs/tree/main/a"}]}`
	if s := jsonx.MarshalString(o); s != want {
		t.Fatal(s)
	}
	if s := jsonx.MarshalString(e.obj("GET", "/api/plugins/updates/known", "", 200)); s != want {
		t.Fatal(s)
	}
	// A list Go did not compute (Node's own check): defer.
	e.host.known = []any{}
	e.deferred("GET", "/api/plugins/updates/known", "")
	e.host.known, _ = jsonx.DeepClone(e.svc.updates).([]any)

	e.obj("PUT", "/api/plugins/a/settings", `{"k":"v"}`, 200)
	e.want("PUT", "/api/plugins/a/permissions", `{"permission":"network","status":"denied"}`, 200)
	g.zips["/o/plugs/archive/refs/heads/main.zip"] = zipball(t, "plugs-main", map[string]string{
		"a/manifest.json": manifestJSON("a", "1.1.0", `,"permissions":["network","fs"]`),
		"a/new.js":        "y",
	})
	p := e.obj("POST", "/api/plugins/a/update", "", 200)
	e.same(p, "a")
	if p.Val("version") != "1.1.0" || jsonx.MarshalString(p.Val("settings")) != `{"k":"v"}` || p.Val("installUrl") != "https://github.com/o/plugs/tree/main/a" {
		t.Fatal(jsonx.MarshalString(p))
	}
	if _, err := os.Stat(filepath.Join(e.dir, "a", "main.js")); err == nil {
		t.Fatal("old files kept")
	}
	var st string
	e.db.QueryRow(`SELECT status FROM plugin_permissions WHERE plugin_id='a' AND permission='network'`).Scan(&st)
	if st != "denied" {
		t.Fatal("saved permission not restored:", st)
	}
	if s := jsonx.MarshalString(e.obj("GET", "/api/plugins/updates/known", "", 200)); s != `{"updates":[]}` {
		t.Fatal(s)
	}
	if m := errMsg(e.want("POST", "/api/plugins/x/update", "", 500)); m != "Plugin not found: x" {
		t.Fatal(m)
	}
	g.registry = `{"plugins":[]}`
	if m := errMsg(e.want("POST", "/api/plugins/b/update", "", 500)); m != "No update source available for plugin: b" {
		t.Fatal(m)
	}
	// The download fails: Node had already deactivated and removed it.
	g.registry = `{"plugins":[{"id":"b","version":"2.0.0","repository":"https://github.com/o/gone","path":"b"}]}`
	if m := errMsg(e.want("POST", "/api/plugins/b/update", "", 500)); m != "Failed to download zipball: 404 Not Found" {
		t.Fatal(m)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "b")); !os.IsNotExist(err) {
		t.Fatal("old files kept after a failed update")
	}
	if e.host.plugins["b"].Val("status") != "disabled" {
		t.Fatal("not deactivated")
	}
}

func TestCheckRoundWithoutDatabase(t *testing.T) {
	e := newEnv(t)
	e.svc.DB = func() *sql.DB { return nil }
	e.svc.checkRound(context.Background())
	if len(e.host.ops) == 0 || e.host.ops[len(e.host.ops)-1] != "check-updates" {
		t.Fatalf("expected host fallback, got %v", e.host.ops)
	}
	e.deferred("GET", "/api/plugins", "")
}

func TestCheckRoundDefersToHost(t *testing.T) {
	g := withGitHub(t)
	e := newEnv(t, "a")
	g.registry = `{"plugins":[{"id":"a","version":{"x":1},"repository":"https://github.com/o/p","path":"a"}]}`
	e.svc.checkRound(context.Background())
	if e.host.ops[len(e.host.ops)-1] != "check-updates" {
		t.Fatal(e.host.ops)
	}
	g.registry = `{"plugins":[{"id":"a","version":"3.0.0","repository":"https://github.com/o/p","path":"a"}]}`
	e.svc.checkRound(context.Background())
	if e.host.ops[len(e.host.ops)-1] != "set-updates" || len(e.host.known) != 1 {
		t.Fatal(e.host.ops, e.host.known)
	}
}

func TestPlanCopy(t *testing.T) {
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "d")
	os.WriteFile(filepath.Join(src, "f"), []byte("1"), 0o640)
	if err := os.Symlink("f", filepath.Join(src, "l")); err != nil {
		t.Fatal(err)
	}
	if _, err := planCopy(src, dst, false); !errors.Is(err, httpx.ErrDefer) {
		t.Fatal("symlink copied")
	}
	os.Remove(filepath.Join(src, "l"))
	if _, err := planCopy(src, filepath.Join(src, "sub"), false); !errors.Is(err, httpx.ErrDefer) {
		t.Fatal("overlap copied")
	}
	os.MkdirAll(filepath.Join(dst, "f"), 0o755)
	if _, err := planCopy(src, dst, false); !errors.Is(err, httpx.ErrDefer) {
		t.Fatal("type clash copied")
	}
	pl, err := planCopy(src, dst, true)
	if err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(dst)
	if err := pl.apply(); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dst, "f")); err != nil || (goruntime.GOOS != "windows" && st.Mode().Perm() != 0o640) {
		t.Fatal(st, err)
	}
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"1.0.0", "1.0.1", -1}, {"v2.0", "1.9.9", 1}, {"1.0", "1.0.0", 0}, {"1.10.0", "1.9.0", 1}} {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Errorf("%s vs %s = %d", c.a, c.b, got)
		}
	}
}

func TestParseGitHubURL(t *testing.T) {
	ref, ok, sure := parseGitHubURL("github.com/o/r/tree/b/x/y")
	if !ok || !sure || ref != (ghRef{"o", "r", "b", "x/y"}) {
		t.Fatal(ref, ok, sure)
	}
	if _, ok, sure := parseGitHubURL("https://github.com/o"); ok || !sure {
		t.Fatal("one segment")
	}
	if _, _, sure := parseGitHubURL("https://github.com/o/r#x"); sure {
		t.Fatal("fragment")
	}
}

func TestManifestVerdicts(t *testing.T) {
	if _, vd := parseManifest([]byte(manifestJSON("ok", "1.0.0", ""))); vd != valid {
		t.Fatal("valid manifest")
	}
	if _, vd := parseManifest([]byte(manifestJSON("bad id!", "1.0.0", ""))); vd != invalid {
		t.Fatal("bad id")
	}
	for _, id := range []string{".", "..", "..."} {
		if _, vd := parseManifest([]byte(manifestJSON(id, "1.0.0", ""))); vd != invalid {
			t.Errorf("id %q is a plugin's name", id)
		}
	}
	if _, vd := parseManifest([]byte(manifestJSON("a.b", "1.0.0", ""))); vd != valid {
		t.Error("a dot in an id")
	}
	if _, vd := parseManifest([]byte(manifestJSON("ok", "1.0", ""))); vd != invalid {
		t.Fatal("bad version")
	}
	if _, vd := parseManifest([]byte(manifestJSON("ok", "1.0.0", `,"homepage":"x"`))); vd != unsure {
		t.Fatal("url check is unsure")
	}
	m, _ := parseManifest([]byte(manifestJSON("ok", "1.0.0", `,"extra":1`)))
	if m.Has("extra") {
		t.Fatal("unknown keys stripped")
	}
}

// The host's digest is sha256(JSON.stringify(plugin)); Go's must be the
// same bytes (electron/go-b94-bridge.test.ts pins the same value).
func TestDigestMatchesJSONStringify(t *testing.T) {
	v, err := jsonx.Parse([]byte(`{"id":"@s/p","name":"<a&b> é🔧","version":"1.0.0","n":[1e21,0.1,-0,100,1.5e-7],"ctl":"\u0007 \"\\/","settings":{"2":true,"1":null,"z":{}},"perm":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := digest(v); got != "fbbbc9dd6895a2417b666c0ccc2fde63360584f730f705dd8cca64530a87fa0f" {
		t.Fatalf("digest %s of %s", got, jsonx.Marshal(v))
	}
}
