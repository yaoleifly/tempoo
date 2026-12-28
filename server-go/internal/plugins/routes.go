// Package plugins is the Go port of the plugin *management* routes of
// /api/plugins (electron/server.ts getPlugins … updatePlugin, and the
// pluginManager / databaseService code they call). Go owns the data and
// the file work: it reads the manifests on disk and the plugins and
// plugin_permissions tables, writes them, checks the registry for updates,
// downloads and extracts plugins, copies them into place and deletes them.
// Node's plugin host keeps running plugin code: Go tells it what to do
// through single-purpose ops (electron/go-b94-bridge.ts) — load the plugins
// from disk, activate or deactivate one, take new settings or permissions
// into its in-memory copy — each of which also sends the broadcasts the
// Express handler sends.
//
// Node's in-memory PluginInfo is what the routes answer. Go builds the same
// object from disk and the database, and answers only when its digest is
// the one the host reports (sha256 of JSON.stringify): a plugin whose
// running code or a manual edit made the two differ is deferred before any
// side effect.
package plugins

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/pluginspath"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "plugins"

// Host runs one op on Node's plugin host (nodebridge.Client.Plugins).
type Host func(ctx context.Context, op string, args *jsonx.Object) (*jsonx.Object, error)

// Service holds what the routes share.
type Service struct {
	DB   func() *sql.DB
	Host Host
	// Dir is the global plugins directory (pluginspath.Dir when nil).
	Dir func() (string, bool)
	// ResolveSystemProxy answers network.proxy type "system" for the
	// registry, manifest and zipball fetches (G363); nil leaves those
	// fetches to Node.
	ResolveSystemProxy func(ctx context.Context, target string) (string, error)

	mu      sync.Mutex // one management op at a time, as Node's awaits interleave
	updates []any      // the last check's result (Node's knownUpdates)
}

// hostErr is an op that threw in Node: its error message.
type hostErr struct{ msg string }

func (e *hostErr) Error() string { return e.msg }

func (s *Service) dir() (string, bool) {
	if s.Dir != nil {
		return s.Dir()
	}
	return pluginspath.Dir()
}

func (s *Service) op(ctx context.Context, op string, args *jsonx.Object) (*jsonx.Object, error) {
	if args == nil {
		args = jsonx.NewObject()
	}
	o, err := s.Host(ctx, op, args)
	if err != nil {
		return nil, err
	}
	if o == nil {
		return nil, errors.New("plugins: empty answer from " + op)
	}
	if m, ok := o.Get("threw"); ok {
		return nil, &hostErr{jsonx.ToString(m)}
	}
	return o, nil
}

// hostState is the host's plugin map next to what Go reads from disk and
// the database.
type hostState struct {
	initialized bool
	list        []*runtime
	byID        map[string]*runtime
	known       []any
	dir         string
	disk        map[string]*disk
	rows        map[string]*row
}

// state asks the host for its map and reads disk and database. Any
// failure is httpx.ErrDefer: nothing has happened yet.
func (s *Service) state(ctx context.Context) (*hostState, error) {
	dir, ok := s.dir()
	if !ok {
		return nil, httpx.ErrDefer
	}
	o, err := s.op(ctx, "state", nil)
	if err != nil {
		log.Printf("[plugins] state: %v", err)
		return nil, httpx.ErrDefer
	}
	st := &hostState{dir: dir, byID: map[string]*runtime{}}
	st.initialized = o.Val("initialized") == true
	list, ok1 := o.Val("plugins").([]any)
	known, ok2 := o.Val("knownUpdates").([]any)
	if !ok1 || !ok2 {
		return nil, httpx.ErrDefer
	}
	st.known = known
	for _, v := range list {
		rt, ok := parseRuntime(v)
		if !ok || st.byID[rt.ID] != nil {
			return nil, httpx.ErrDefer
		}
		st.list = append(st.list, rt)
		st.byID[rt.ID] = rt
	}
	if err := st.reread(ctx, s.DB()); err != nil {
		return nil, httpx.ErrDefer
	}
	return st, nil
}

func (st *hostState) reread(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return httpx.ErrDefer
	}
	d, _, err := scan(st.dir)
	if err != nil {
		return err
	}
	rs, err := rows(ctx, db)
	if err != nil {
		return err
	}
	st.disk, st.rows = d, rs
	return nil
}

// loaded is state for a route that needs the host's plugins loaded.
func (s *Service) loaded(ctx context.Context) (*hostState, error) {
	st, err := s.state(ctx)
	if err != nil {
		return nil, err
	}
	if !st.initialized {
		return nil, httpx.ErrDefer
	}
	return st, nil
}

// plugin is the host's PluginInfo for rt, built by Go; ErrDefer when it
// is not the host's.
func (st *hostState) plugin(rt *runtime) (*jsonx.Object, error) {
	o, ok := render(rt, st.disk[rt.ID], st.rows[rt.ID])
	if !ok {
		return nil, httpx.ErrDefer
	}
	return o, nil
}

func (st *hostState) all() ([]any, error) {
	out := make([]any, 0, len(st.list))
	for _, rt := range st.list {
		p, err := st.plugin(rt)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (st *hostState) candidates() ([]candidate, error) {
	var out []candidate
	for _, rt := range st.list {
		p, err := st.plugin(rt)
		if err != nil {
			return nil, err
		}
		v, ok := p.Val("version").(string)
		if !ok {
			return nil, httpx.ErrDefer
		}
		out = append(out, candidate{id: rt.ID, version: v, installURL: rt.InstallURL})
	}
	return out, nil
}

// settle is the object a route answers after an op: Go's build of the
// host's plugin when it matches, else the host's own copy (echo).
func (s *Service) settle(ctx context.Context, dir string, entry, echo any) any {
	rt, ok := parseRuntime(entry)
	if !ok {
		return echo
	}
	st := &hostState{dir: dir}
	if err := st.reread(ctx, s.DB()); err == nil {
		if o, ok := render(rt, st.disk[rt.ID], st.rows[rt.ID]); ok {
			return o
		}
	}
	log.Printf("[plugins] %s: Go's copy differs from the host's after the op; answering the host's", rt.ID)
	return echo
}

// pluginWrite is savePluginState({...}) from a PluginInfo object, as every
// save in pluginManager builds it (installUrl left out).
func pluginWrite(p *jsonx.Object) stateWrite {
	w := stateWrite{
		ID: str0(p, "id"), Name: str0(p, "name"), Version: str0(p, "version"), Description: str0(p, "description"),
		Source: str0(p, "source"), SourcePath: str0(p, "sourcePath"),
		Manifest: jsonx.MarshalString(p.Val("manifest")), Settings: jsonx.MarshalString(p.Val("settings")),
		InstalledAt: str0(p, "installedAt"), UpdatedAt: str0(p, "updatedAt"),
	}
	switch a := p.Val("author").(type) {
	case string:
		w.Author = a
	case *jsonx.Object:
		w.Author = str0(a, "name")
	}
	if ic, ok := p.Val("icon").(string); ok {
		w.Icon = &ic
	}
	w.Enabled = p.Val("enabled") == true
	return w
}

func sanitize(id string) string { return strings.NewReplacer("/", "-", "@", "-").Replace(id) }

// Register adds the routes in Express's order. The runtime-bound routes
// (ui-host, respond, commands, execute-command, progress/cancel,
// statusbar/execute) stay in Node.
func Register(r *router.Registry, s *Service) {
	r.Handle(http.MethodGet, "/api/plugins", Group, false, s.getAll)
	r.Handle(http.MethodPost, "/api/plugins", Group, true, s.install)
	r.Handle(http.MethodPost, "/api/plugins/refresh", Group, false, s.refresh)
	r.Handle(http.MethodGet, "/api/plugins/updates", Group, false, s.checkUpdates)
	r.Handle(http.MethodGet, "/api/plugins/updates/known", Group, false, s.knownUpdates)
	r.Handle(http.MethodGet, "/api/plugins/:id", Group, false, s.getOne)
	r.Handle(http.MethodDelete, "/api/plugins/:id", Group, false, s.uninstall)
	r.Handle(http.MethodPost, "/api/plugins/:id/enable", Group, false, s.enable)
	r.Handle(http.MethodPost, "/api/plugins/:id/disable", Group, false, s.disable)
	r.Handle(http.MethodGet, "/api/plugins/:id/settings", Group, false, s.getSettings)
	r.Handle(http.MethodPut, "/api/plugins/:id/settings", Group, true, s.putSettings)
	r.Handle(http.MethodGet, "/api/plugins/:id/permissions", Group, false, s.getPermissions)
	r.Handle(http.MethodPut, "/api/plugins/:id/permissions", Group, true, s.putPermissions)
	r.Handle(http.MethodPost, "/api/plugins/:id/update", Group, false, s.update)
}

func (s *Service) getAll(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.loaded(ForRead(r.Context()))
	if err != nil {
		return err
	}
	list, err := st.all()
	if err != nil {
		return err
	}
	httpx.JSON(w, r, 200, list)
	return nil
}

func (s *Service) getOne(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	id := router.Param(r, "id")
	if strings.EqualFold(id, "ui-host") || strings.EqualFold(id, "commands") {
		return httpx.ErrDefer // Express's literal routes, which stay in Node
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.loaded(ForRead(r.Context()))
	if err != nil {
		return err
	}
	rt := st.byID[id]
	if rt == nil {
		httpx.Error(w, r, 404, "Plugin not found")
		return nil
	}
	p, err := st.plugin(rt)
	if err != nil {
		return err
	}
	httpx.JSON(w, r, 200, p)
	return nil
}

func (s *Service) knownUpdates(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.state(ForRead(r.Context()))
	if err != nil {
		return err
	}
	mine := s.updates
	if mine == nil {
		mine = []any{}
	}
	if jsonx.MarshalString(mine) != jsonx.MarshalString(st.known) {
		return httpx.ErrDefer // the host's list came from a check Go did not run
	}
	out := jsonx.NewObject()
	out.Set("updates", mine)
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *Service) checkUpdates(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ctx := r.Context()
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.loaded(ForRead(ctx))
	if err != nil {
		return err
	}
	cands, err := st.candidates()
	if err != nil {
		return err
	}
	updates, err := s.check(ctx, cands)
	if err != nil {
		return err
	}
	a := jsonx.NewObject()
	a.Set("updates", updates)
	if _, err := s.op(ctx, "set-updates", a); err != nil {
		log.Printf("[plugins] set-updates: %v", err)
		return httpx.ErrDefer
	}
	s.updates = updates
	out := jsonx.NewObject()
	out.Set("updates", updates)
	httpx.JSON(w, r, 200, out)
	return nil
}

// target is the host's plugin for the route's :id: rt=nil when the host
// has none.
func (s *Service) target(r *http.Request) (*hostState, *runtime, string, error) {
	st, err := s.loaded(r.Context())
	if err != nil {
		return nil, nil, "", err
	}
	id := router.Param(r, "id")
	return st, st.byID[id], id, nil
}

// targetRead is target for a route that only reads (ForRead).
func (s *Service) targetRead(r *http.Request) (*hostState, *runtime, string, error) {
	return s.target(r.WithContext(ForRead(r.Context())))
}

func (s *Service) enable(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ctx := r.Context()
	s.mu.Lock()
	defer s.mu.Unlock()
	st, rt, id, err := s.target(r)
	if err != nil {
		return err
	}
	if rt == nil {
		httpx.Error(w, r, 404, "Plugin not found or failed to enable")
		return nil
	}
	p, err := st.plugin(rt)
	if err != nil {
		return err
	}
	now := nowISO()
	sw := pluginWrite(p)
	sw.Enabled, sw.UpdatedAt = true, now
	if err := upsertState(ctx, s.DB(), sw); err != nil {
		log.Printf("[plugins] enable %s: %v", id, err)
		return httpx.ErrDefer
	}
	a := jsonx.NewObject()
	a.Set("id", id)
	a.Set("updatedAt", now)
	o, err := s.op(ctx, "enable", a)
	var he *hostErr
	if errors.As(err, &he) {
		httpx.Error(w, r, 500, "Failed to enable plugin: "+he.msg)
		return nil
	}
	if err != nil {
		return err
	}
	if o.Val("found") != true || o.Val("ok") != true {
		httpx.Error(w, r, 404, "Plugin not found or failed to enable")
		return nil
	}
	httpx.JSON(w, r, 200, s.settle(ctx, st.dir, o.Val("plugin"), o.Val("echo")))
	return nil
}

func (s *Service) disable(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ctx := r.Context()
	s.mu.Lock()
	defer s.mu.Unlock()
	st, rt, id, err := s.target(r)
	if err != nil {
		return err
	}
	if rt == nil {
		httpx.Error(w, r, 404, "Plugin not found")
		return nil
	}
	p, err := st.plugin(rt)
	if err != nil {
		return err
	}
	now := nowISO()
	sw := pluginWrite(p)
	sw.Enabled, sw.UpdatedAt = false, now
	if err := upsertState(ctx, s.DB(), sw); err != nil {
		log.Printf("[plugins] disable %s: %v", id, err)
		return httpx.ErrDefer
	}
	a := jsonx.NewObject()
	a.Set("id", id)
	a.Set("updatedAt", now)
	o, err := s.op(ctx, "disable", a)
	var he *hostErr
	if errors.As(err, &he) {
		httpx.Error(w, r, 500, "Failed to disable plugin: "+he.msg)
		return nil
	}
	if err != nil {
		return err
	}
	if o.Val("found") != true {
		httpx.Error(w, r, 404, "Plugin not found")
		return nil
	}
	httpx.JSON(w, r, 200, s.settle(ctx, st.dir, o.Val("plugin"), o.Val("echo")))
	return nil
}

func (s *Service) getSettings(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, rt, _, err := s.targetRead(r)
	if err != nil {
		return err
	}
	if rt == nil {
		httpx.Error(w, r, 404, "Plugin not found")
		return nil
	}
	p, err := st.plugin(rt)
	if err != nil {
		return err
	}
	httpx.JSON(w, r, 200, p.Val("settings"))
	return nil
}

func (s *Service) putSettings(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	ctx := r.Context()
	b, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, rt, id, err := s.target(r)
	if err != nil {
		return err
	}
	if rt == nil {
		httpx.Error(w, r, 404, "Plugin not found")
		return nil
	}
	p, err := st.plugin(rt)
	if err != nil {
		return err
	}
	cur, ok := jsonx.AsObject(p.Val("settings"))
	if !ok {
		return httpx.ErrDefer // spreading a non-object
	}
	merged := jsonx.DeepClone(cur).(*jsonx.Object)
	for _, k := range b.Keys() {
		merged.Set(k, b.Val(k))
	}
	now := nowISO()
	sw := pluginWrite(p)
	sw.Settings, sw.UpdatedAt = jsonx.MarshalString(merged), now
	if err := upsertState(ctx, s.DB(), sw); err != nil {
		log.Printf("[plugins] settings %s: %v", id, err)
		return httpx.ErrDefer
	}
	a := jsonx.NewObject()
	a.Set("id", id)
	a.Set("settings", merged)
	a.Set("updatedAt", now)
	o, err := s.op(ctx, "settings", a)
	var he *hostErr
	if errors.As(err, &he) {
		httpx.Error(w, r, 500, "Failed to update plugin settings: "+he.msg)
		return nil
	}
	if err != nil {
		return err
	}
	var out any = merged
	if jsonx.MarshalString(o.Val("echo")) != jsonx.MarshalString(merged) {
		out = o.Val("echo")
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *Service) getPermissions(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, rt, _, err := s.targetRead(r)
	if err != nil {
		return err
	}
	if rt == nil {
		httpx.Error(w, r, 404, "Plugin not found")
		return nil
	}
	p, err := st.plugin(rt)
	if err != nil {
		return err
	}
	httpx.JSON(w, r, 200, p.Val("permissions"))
	return nil
}

func (s *Service) putPermissions(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	ctx := r.Context()
	b, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	pv, sv := b.Val("permission"), b.Val("status")
	if !jsonx.Truthy(pv) || !jsonx.Truthy(sv) {
		httpx.Error(w, r, 400, "permission and status are required")
		return nil
	}
	if sv != "granted" && sv != "denied" {
		httpx.Error(w, r, 400, `Invalid status. Must be "granted" or "denied"`)
		return nil
	}
	perm, ok := pv.(string)
	if !ok {
		return httpx.ErrDefer
	}
	status := sv.(string)
	s.mu.Lock()
	defer s.mu.Unlock()
	st, rt, id, err := s.target(r)
	if err != nil {
		return err
	}
	if rt == nil {
		httpx.Error(w, r, 404, "Plugin not found")
		return nil
	}
	if _, err := st.plugin(rt); err != nil {
		return err
	}
	var granted *string
	if status == "granted" {
		granted = strPtr(nowISO())
	}
	if err := upsertPermission(ctx, s.DB(), id, perm, status, granted); err != nil {
		log.Printf("[plugins] permission %s: %v", id, err)
		return httpx.ErrDefer
	}
	a := jsonx.NewObject()
	a.Set("id", id)
	a.Set("permission", perm)
	a.Set("status", status)
	if granted != nil {
		a.Set("grantedAt", *granted)
	}
	o, err := s.op(ctx, "permission", a)
	var he *hostErr
	if errors.As(err, &he) {
		httpx.Error(w, r, 500, "Failed to update plugin permissions: "+he.msg)
		return nil
	}
	if err != nil {
		return err
	}
	httpx.JSON(w, r, 200, s.settlePerms(ctx, st.dir, o))
	return nil
}

// settlePerms answers the plugin's permissions after a permission op.
func (s *Service) settlePerms(ctx context.Context, dir string, o *jsonx.Object) any {
	if p, ok := jsonx.AsObject(s.settle(ctx, dir, o.Val("plugin"), nil)); ok {
		return p.Val("permissions")
	}
	return o.Val("echo")
}

func (s *Service) refresh(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ctx := r.Context()
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.state(ctx)
	if err != nil {
		return err
	}
	_, list, err := scan(st.dir)
	if err != nil {
		return err
	}
	if err := presync(ctx, s.DB(), list); err != nil {
		log.Printf("[plugins] refresh: %v", err)
		return httpx.ErrDefer
	}
	o, err := s.op(ctx, "refresh", nil)
	var he *hostErr
	if errors.As(err, &he) {
		httpx.Error(w, r, 500, "Failed to refresh plugins: "+he.msg)
		return nil
	}
	if err != nil {
		return err
	}
	out := jsonx.NewObject()
	out.Set("plugins", s.settleAll(ctx, st.dir, o))
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *Service) settleAll(ctx context.Context, dir string, o *jsonx.Object) any {
	entries, _ := o.Val("plugins").([]any)
	echo := o.Val("echo")
	st := &hostState{dir: dir}
	if err := st.reread(ctx, s.DB()); err != nil {
		return echo
	}
	out := make([]any, 0, len(entries))
	for _, e := range entries {
		rt, ok := parseRuntime(e)
		if !ok {
			return echo
		}
		p, ok := render(rt, st.disk[rt.ID], st.rows[rt.ID])
		if !ok {
			log.Printf("[plugins] refresh: Go's copy of %s differs from the host's; answering the host's", rt.ID)
			return echo
		}
		out = append(out, p)
	}
	return out
}

func (s *Service) uninstall(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ctx := r.Context()
	s.mu.Lock()
	defer s.mu.Unlock()
	st, rt, id, err := s.target(r)
	if err != nil {
		return err
	}
	if rt == nil {
		httpx.Error(w, r, 404, "Plugin not found")
		return nil
	}
	if _, err := st.plugin(rt); err != nil {
		return err
	}
	a := jsonx.NewObject()
	a.Set("id", id)
	_, err = s.op(ctx, "deactivate", a)
	var he *hostErr
	if errors.As(err, &he) {
		httpx.Error(w, r, 500, "Failed to uninstall plugin: "+he.msg)
		return nil
	}
	if err != nil {
		return err
	}
	// From here Node's uninstallPlugin would do the same again: deactivating
	// an inactive plugin and removing a missing directory are no-ops.
	if err := os.RemoveAll(st.disk[id].dir); err != nil {
		log.Printf("[Plugins] Failed to remove plugin files: %v", err)
	}
	if err := deleteState(ctx, s.DB(), id); err != nil {
		log.Printf("[plugins] uninstall %s: %v", id, err)
		return httpx.ErrDefer
	}
	s.updates = dropUpdate(s.updates, id)
	if _, err := s.op(ctx, "forget", a); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

func dropUpdate(list []any, id string) []any {
	if list == nil {
		return nil
	}
	out := []any{}
	for _, u := range list {
		if o, ok := jsonx.AsObject(u); ok && o.Val("pluginId") == id {
			continue
		}
		out = append(out, u)
	}
	return out
}

// manifestAt is existsSync + parseManifest for installPlugin: missing
// (Node's "No manifest.json found"), m=nil (its "Invalid manifest.json"),
// or ErrDefer.
func manifestAt(p string) (m *jsonx.Object, missing bool, err error) {
	st, err := os.Stat(p)
	if err != nil {
		if notExist(err) {
			return nil, true, nil
		}
		return nil, false, httpx.ErrDefer
	}
	if st.IsDir() {
		return nil, false, nil
	}
	if !st.Mode().IsRegular() {
		return nil, false, httpx.ErrDefer
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, false, httpx.ErrDefer
	}
	m, vd := parseManifest(data)
	if vd == unsure {
		return nil, false, httpx.ErrDefer
	}
	return m, false, nil
}

func (s *Service) install(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	ctx := r.Context()
	b, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	spv := b.Val("sourcePath")
	if !jsonx.Truthy(spv) {
		httpx.Error(w, r, 400, "sourcePath is required")
		return nil
	}
	sp, ok := spv.(string)
	if !ok {
		return httpx.ErrDefer
	}
	var source any = "global"
	if v, has := b.Get("source"); has {
		source = v
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.loaded(ctx)
	if err != nil {
		return err
	}
	fail := func(msg string) error {
		httpx.Error(w, r, 400, msg)
		return nil
	}
	local := sp
	var installURL *string
	if isGitHubURL(sp) {
		tmp, err := s.download(ctx, sp)
		var fe *errFatal
		if errors.As(err, &fe) {
			return fail(fe.msg)
		}
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		local, source, installURL = tmp, "marketplace", strPtr(sp)
	} else if !filepath.IsAbs(sp) {
		return httpx.ErrDefer // relative to Node's working directory
	}
	m, missing, err := manifestAt(filepath.Join(local, "manifest.json"))
	if err != nil {
		return err
	}
	if missing {
		return fail("No manifest.json found at " + sp)
	}
	if m == nil {
		return fail("Invalid manifest.json at " + sp)
	}
	id := str0(m, "id")
	if rt := st.byID[id]; rt != nil {
		if _, err := st.plugin(rt); err != nil {
			return err
		}
		a := jsonx.NewObject()
		a.Set("id", id)
		a.Set("event", "installed")
		o, err := s.op(ctx, "notify", a)
		if err != nil {
			return err
		}
		httpx.JSON(w, r, 201, s.settle(ctx, st.dir, o.Val("plugin"), o.Val("echo")))
		return nil
	}
	if source != "global" && source != "marketplace" {
		return fail("Local plugin installation requires workspace path")
	}
	san := sanitize(id)
	if san == "." || san == ".." {
		return httpx.ErrDefer
	}
	target := filepath.Join(st.dir, san)
	if local != target {
		pl, err := planCopy(local, target, false)
		if err != nil {
			return err
		}
		// cpSync over what is there is what Node would do again, so a
		// failure part way still defers.
		if err := pl.apply(); err != nil {
			log.Printf("[plugins] install %s: %v", id, err)
			return httpx.ErrDefer
		}
	}
	if _, list, err := scan(st.dir); err != nil {
		return err
	} else if err := presync(ctx, s.DB(), list); err != nil {
		log.Printf("[plugins] install %s: %v", id, err)
		return httpx.ErrDefer
	}
	a := jsonx.NewObject()
	a.Set("id", id)
	if installURL != nil {
		a.Set("installUrl", *installURL)
	}
	o, err := s.op(ctx, "load", a)
	var he *hostErr
	if errors.As(err, &he) {
		return fail(he.msg)
	}
	if err != nil {
		return err
	}
	if o.Val("found") != true {
		return fail("Failed to load plugin after installation: " + id)
	}
	if installURL != nil {
		echo, ok := jsonx.AsObject(o.Val("echo"))
		if !ok {
			return errors.New("plugins: load: no plugin")
		}
		sw := pluginWrite(echo)
		sw.InstallURL, sw.UpdatedAt = installURL, nowISO()
		if err := upsertState(ctx, s.DB(), sw); err != nil {
			return fail(err.Error())
		}
	}
	b2 := jsonx.NewObject()
	b2.Set("id", id)
	b2.Set("event", "installed")
	o, err = s.op(ctx, "activate", b2)
	if errors.As(err, &he) {
		return fail(he.msg)
	}
	if err != nil {
		return err
	}
	httpx.JSON(w, r, 201, s.settle(ctx, st.dir, o.Val("plugin"), o.Val("echo")))
	return nil
}

// savedPerms checks the permissions updatePlugin restores: records whose
// permission and status are strings and grantedAt a string or absent.
func savedPerms(v any) ([]*jsonx.Object, bool) {
	list, ok := v.([]any)
	if !ok {
		return nil, false
	}
	var out []*jsonx.Object
	for _, x := range list {
		o, ok := jsonx.AsObject(x)
		if !ok {
			return nil, false
		}
		_, ok1 := o.Val("permission").(string)
		_, ok2 := o.Val("status").(string)
		g, has := o.Get("grantedAt")
		if _, ok3 := g.(string); !ok1 || !ok2 || has && !ok3 {
			return nil, false
		}
		out = append(out, o)
	}
	return out, true
}

func (s *Service) update(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ctx := r.Context()
	s.mu.Lock()
	defer s.mu.Unlock()
	st, rt, id, err := s.target(r)
	if err != nil {
		return err
	}
	fail := func(msg string) error {
		httpx.Error(w, r, 500, msg)
		return nil
	}
	if rt == nil {
		return fail("Plugin not found: " + id)
	}
	p, err := st.plugin(rt)
	if err != nil {
		return err
	}
	perms, ok := savedPerms(p.Val("permissions"))
	if !ok {
		return httpx.ErrDefer
	}
	reg, err := s.registry(ctx)
	if err != nil {
		return err
	}
	source := ""
	if e, ok := reg[id]; ok {
		if !e.sure {
			return httpx.ErrDefer
		}
		source = e.url
	} else if u, ok := rt.InstallURL.(string); ok && isGitHubURL(u) {
		source = u
	}
	if source == "" {
		return fail("No update source available for plugin: " + id)
	}
	savedURL := source
	if u, ok := rt.InstallURL.(string); ok && u != "" {
		savedURL = u
	}
	oldDir := st.disk[id].dir
	idArg := jsonx.NewObject()
	idArg.Set("id", id)
	// Node deactivates and removes the old files before it downloads; Go
	// downloads first so that what it cannot reproduce defers untouched,
	// and does the two steps before answering a failure Node reports.
	abandon := func(msg string) error {
		_, err := s.op(ctx, "deactivate", idArg)
		var he *hostErr
		if errors.As(err, &he) {
			return fail(he.msg)
		}
		if err != nil {
			return err
		}
		if err := os.RemoveAll(oldDir); err != nil {
			log.Printf("[Plugins] Failed to remove old plugin files: %v", err)
		}
		return fail(msg)
	}
	tmp, err := s.download(ctx, source)
	var fe *errFatal
	if errors.As(err, &fe) {
		return abandon(fe.msg)
	}
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	m, _, err := manifestAt(filepath.Join(tmp, "manifest.json"))
	if err != nil {
		return err
	}
	if m == nil {
		return abandon("Invalid manifest.json in update")
	}
	if str0(m, "id") != id {
		return httpx.ErrDefer // Node keeps the old object under id: not ported
	}
	san := sanitize(id)
	if san == "." || san == ".." {
		return httpx.ErrDefer
	}
	target := filepath.Join(st.dir, san)
	pl, err := planCopy(tmp, target, filepath.Clean(target) == filepath.Clean(oldDir))
	if err != nil {
		return err
	}
	_, err = s.op(ctx, "deactivate", idArg)
	var he *hostErr
	if errors.As(err, &he) {
		return fail(he.msg)
	}
	if err != nil {
		return err
	}
	if err := os.RemoveAll(oldDir); err != nil {
		log.Printf("[Plugins] Failed to remove old plugin files: %v", err)
	}
	// Node's updatePlugin would now find the plugin inactive and its old
	// files gone, and do the rest the same way: a failure defers.
	if err := pl.apply(); err != nil {
		log.Printf("[plugins] update %s: %v", id, err)
		return httpx.ErrDefer
	}
	if _, list, err := scan(st.dir); err != nil {
		return err
	} else if err := presync(ctx, s.DB(), list); err != nil {
		log.Printf("[plugins] update %s: %v", id, err)
		return httpx.ErrDefer
	}
	a := jsonx.NewObject()
	a.Set("id", id)
	a.Set("installUrl", savedURL)
	a.Set("settings", p.Val("settings"))
	a.Set("permissions", p.Val("permissions"))
	o, err := s.op(ctx, "load", a)
	if errors.As(err, &he) {
		return fail(he.msg)
	}
	if err != nil {
		return err
	}
	if o.Val("found") != true {
		return fail("Failed to reload plugin after update: " + id)
	}
	echo, ok := jsonx.AsObject(o.Val("echo"))
	if !ok {
		return errors.New("plugins: load: no plugin")
	}
	sw := pluginWrite(echo)
	sw.InstallURL, sw.Settings, sw.UpdatedAt = &savedURL, jsonx.MarshalString(p.Val("settings")), nowISO()
	if err := upsertState(ctx, s.DB(), sw); err != nil {
		return fail(err.Error())
	}
	for _, pr := range perms {
		var g *string
		if v, ok := pr.Val("grantedAt").(string); ok {
			g = &v
		}
		if err := upsertPermission(ctx, s.DB(), id, str0(pr, "permission"), str0(pr, "status"), g); err != nil {
			log.Printf("[Plugins] Failed to restore permission: %v", err)
		}
	}
	b := jsonx.NewObject()
	b.Set("id", id)
	b.Set("event", "updated")
	o, err = s.op(ctx, "activate", b)
	if errors.As(err, &he) {
		return fail(he.msg)
	}
	if err != nil {
		return err
	}
	s.updates = dropUpdate(s.updates, id)
	httpx.JSON(w, r, 200, s.settle(ctx, st.dir, o.Val("plugin"), o.Val("echo")))
	return nil
}
