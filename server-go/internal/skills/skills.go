// Package skills is the Go port of the skills route group (getSkills,
// getSkill, updateSkill, deleteSkill and refreshSkills in
// electron/server.ts, over electron/skills/skillsManager.ts).
//
// Skills are SKILL.md folders on disk plus a row of state (enabled, sort
// order) in the skills table. The Go server owns the routes wholesale: it
// scans the folders, keeps the HTTP-facing cache with skillsManager's
// semantics (a 30s cache keyed on the workspace and the disabled skill
// folders), and is the only writer of the skills table and of personal
// skill deletion. Node's own skillsManager cache, which generation and the
// Skill tool read, is told about every write through the skills bridge
// (go-bridge(skills) in electron/server.ts), which also broadcasts on
// /ws/skills, a Node-owned socket. What only Node knows comes over the
// bridge too: where the bundled skills live (process.resourcesPath) and a
// remote workspace's project skills (scanned through the host's daemon).
package skills

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/agentplugins"
	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "skills"

// cacheTTL is SkillsManager.CACHE_TTL_MS.
const cacheTTL = 30 * time.Second

// pinned is PINNED_BUNDLED_SKILLS: bundled skills no source may shadow.
var pinned = map[string]bool{"herdr": true}

// Bridge is what the routes need from Node (nodebridge.Client).
type Bridge interface {
	// SkillsEnv resolves the bundled skills directory ("" when there is
	// none) and runs Node's one-time legacy bundled-copy cleanup.
	SkillsEnv(ctx context.Context) (bundledDir string, err error)
	// SkillsRemoteScan scans a remote workspace's project skills.
	SkillsRemoteScan(ctx context.Context, hostID, workspacePath string) ([]any, error)
	// SkillsEffect applies a write to Node's skills cache and broadcasts.
	SkillsEffect(ctx context.Context, effect *jsonx.Object) error
}

// Service serves the routes.
type Service struct {
	DB     func() *sql.DB
	Bridge Bridge
	// Home is the user's home directory (os.UserHomeDir when nil).
	Home func() (string, error)
	// Broadcast, when set, sends a /ws/skills event from Go (G9); nil:
	// Node broadcasts it as part of the effect.
	Broadcast func(typ string, data any)
	// Idle and IndexSkillBody (G23): while the lazy Node child is idle, a
	// write's reference-index half (the deleted skill's
	// indexBodyReferences, reindexSkillBodies after a refresh) is done
	// here, leaving Node only the cache patches it does without (it loads
	// its skills when it starts). nil: Node does it.
	Idle           func() bool
	IndexSkillBody func(ctx context.Context, name, body string)

	mu         sync.Mutex
	order      []string // ids in Map insertion order
	byID       map[string]*jsonx.Object
	loadedAt   time.Time // zero: invalidated
	everLoaded bool
	lastWS     wsKey
	lastDis    string
	envOK      bool
	bundledDir string
}

// wsKey is the workspacePath loadSkills was called with: undefined, null
// and strings are different cache keys (===).
type wsKey struct {
	kind uint8 // 0 undefined, 1 null, 2 string
	s    string
}

var errDefer = httpx.ErrDefer

// Register adds the routes in Express order.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/skills", Group, false, s.list)
	r.Handle(http.MethodGet, "/api/skills/:id", Group, false, s.get)
	r.Handle(http.MethodPut, "/api/skills/:id", Group, true, s.update)
	r.Handle(http.MethodDelete, "/api/skills/:id", Group, false, s.remove)
	r.Handle(http.MethodPost, "/api/skills/refresh", Group, true, s.refresh)
}

func (s *Service) db() *sql.DB {
	if s.DB == nil || s.Bridge == nil {
		return nil
	}
	return s.DB()
}

func (s *Service) home() (string, error) {
	if s.Home != nil {
		return s.Home()
	}
	return os.UserHomeDir()
}

// GET /api/skills
func (s *Service) list(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	ws, ok := queryWorkspace(r)
	if !ok {
		return errDefer
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.load(r.Context(), db, ws, false); err != nil {
		return errDefer
	}
	out := jsonx.NewObject()
	out.Set("skills", metaList(s.sorted()))
	httpx.JSON(w, r, 200, out)
	return nil
}

// GET /api/skills/:id
func (s *Service) get(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureLoaded(r.Context(), db); err != nil {
		return errDefer
	}
	sk := s.byID[router.Param(r, "id")]
	if sk == nil {
		httpx.Error(w, r, 404, "Skill not found")
		return nil
	}
	httpx.JSON(w, r, 200, withText(sk))
	return nil
}

// PUT /api/skills/:id
func (s *Service) update(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	b := jsonx.NewObject() // Express 5 leaves req.body undefined: `?? {}`
	if len(raw) > 0 || over {
		var ok bool
		if b, ok = httpx.JSONBody(r, raw, over); !ok {
			return errDefer
		}
	}
	if av, ok := b.Get("agents"); ok {
		return s.updateAgents(w, r, db, av)
	}
	ev, hasE := b.Get("enabled")
	sv, hasS := b.Get("sortOrder")
	if !hasE && !hasS {
		httpx.Error(w, r, 400, "enabled or sortOrder is required")
		return nil
	}
	enabled, okE := ev.(bool)
	sortOrder, okS := sv.(float64)
	if (hasE && !okE) || (hasS && !okS) {
		return errDefer // Node would store a non-boolean / non-number as is
	}
	id := router.Param(r, "id")

	s.mu.Lock()
	if err := s.ensureLoaded(r.Context(), db); err != nil {
		s.mu.Unlock()
		return errDefer
	}
	sk := s.byID[id]
	if sk == nil {
		s.mu.Unlock()
		httpx.Error(w, r, 404, "Skill not found")
		return nil
	}
	if !hasE {
		enabled, _ = sk.Val("enabled").(bool)
	}
	if !hasS {
		sortOrder = jsonx.ToNumber(sk.Val("sortOrder"))
	}
	path, _ := sk.Val("path").(string)
	now := dbrow.Now()
	if err := saveState(r.Context(), db, id, path, enabled, sortOrder, now); err != nil {
		s.mu.Unlock()
		log.Printf("[skills] save state: %v", err)
		return errDefer
	}
	if hasE {
		sk.Set("enabled", enabled)
		sk.Set("updatedAt", now)
		s.loadedAt = time.Time{}
	}
	if hasS {
		sk.Set("sortOrder", sortOrder)
		sk.Set("updatedAt", now)
	}
	snap := withText(sk)
	s.mu.Unlock()

	patch := jsonx.NewObject()
	patch.Set("id", id)
	patch.Set("enabled", enabled)
	patch.Set("sortOrder", sortOrder)
	patch.Set("updatedAt", now)
	e := jsonx.NewObject()
	e.Set("patch", patch)
	if hasE {
		e.Set("invalidate", true)
	}
	e.Set("broadcast", event("skill_updated", snap))
	s.effect(e)
	httpx.JSON(w, r, 200, snap)
	return nil
}

// DELETE /api/skills/:id
func (s *Service) remove(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	id := router.Param(r, "id")
	s.mu.Lock()
	if err := s.ensureLoaded(r.Context(), db); err != nil {
		s.mu.Unlock()
		return errDefer
	}
	sk := s.byID[id]
	fail := func() error {
		s.mu.Unlock()
		httpx.Error(w, r, 404, "Skill not found or cannot be deleted")
		return nil
	}
	if sk == nil || sk.Val("source") != "personal" {
		return fail()
	}
	path, _ := sk.Val("path").(string)
	if err := os.RemoveAll(path); err != nil {
		log.Printf("[skills] delete %s: %v", path, err)
		return fail()
	}
	name, _ := sk.Val("name").(string)
	delete(s.byID, id)
	for i, x := range s.order {
		if x == id {
			s.order = append(s.order[:i:i], s.order[i+1:]...)
			break
		}
	}
	s.loadedAt = time.Time{}
	s.mu.Unlock()

	e := jsonx.NewObject()
	e.Set("remove", id)
	e.Set("invalidate", true)
	e.Set("unindex", name)
	data := jsonx.NewObject()
	data.Set("id", id)
	e.Set("broadcast", event("skill_deleted", data))
	s.effect(e)
	httpx.NoContent(w)
	return nil
}

// POST /api/skills/refresh
func (s *Service) refresh(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	b, ok := httpx.JSONBody(r, raw, over)
	if !ok {
		return errDefer // no body: Node's destructuring throws (500)
	}
	var ws wsKey
	if v, has := b.Get("workspacePath"); has {
		switch x := v.(type) {
		case nil:
			ws = wsKey{kind: 1}
		case string:
			ws = wsKey{kind: 2, s: x}
		default:
			return errDefer
		}
	}
	s.mu.Lock()
	merged, err := s.load(r.Context(), db, ws, true)
	if err != nil {
		s.mu.Unlock()
		return errDefer
	}
	list := metaList(merged)
	s.mu.Unlock()

	e := jsonx.NewObject()
	rf := jsonx.NewObject()
	if v, has := b.Get("workspacePath"); has {
		rf.Set("workspacePath", v)
	}
	e.Set("refresh", rf)
	e.Set("broadcast", event("skills_refreshed", list))
	s.effect(e)
	out := jsonx.NewObject()
	out.Set("skills", list)
	httpx.JSON(w, r, 200, out)
	return nil
}

// idleIndex (G23) does e's reference-index half while Node is idle and
// takes it out of e: unindex is indexBodyReferences(skill URI, empty) (a
// string name, as Node's check), refresh is reindexSkillBodies over the
// skills just loaded (getAllSkills; each body, empty for none). A skill whose
// name or body Node would read its own way leaves the refresh to Node.
func (s *Service) idleIndex(ctx context.Context, e *jsonx.Object) {
	if s.Idle == nil || s.IndexSkillBody == nil || !s.Idle() {
		return
	}
	if v, has := e.Get("unindex"); has {
		if name, ok := v.(string); ok && name != "" {
			s.IndexSkillBody(ctx, name, "")
		}
		e.Delete("unindex")
	}
	if _, has := e.Get("refresh"); !has {
		return
	}
	s.mu.Lock()
	list := s.sorted()
	s.mu.Unlock()
	names := make([]string, 0, len(list))
	bodies := make([]string, 0, len(list))
	for _, sk := range list {
		name, ok := sk.Val("name").(string)
		c := withText(sk).Val("content")
		body, isStr := c.(string)
		if !ok || !isStr && jsonx.Truthy(c) {
			return
		}
		names, bodies = append(names, name), append(bodies, body)
	}
	for i, name := range names {
		s.IndexSkillBody(ctx, name, bodies[i])
	}
	e.Delete("refresh")
}

func event(typ string, data any) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("type", typ)
	o.Set("data", data)
	return o
}

// effect tells Node; a failure is logged (the write is done, as in Node,
// whose broadcast cannot fail the request).
func (s *Service) effect(e *jsonx.Object) {
	var ev *jsonx.Object
	if s.Broadcast != nil {
		ev, _ = e.Val("broadcast").(*jsonx.Object)
		e.Delete("broadcast")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.idleIndex(ctx, e)
	if err := s.Bridge.SkillsEffect(ctx, e); err != nil {
		log.Printf("[skills] Node bridge: %v", err)
	}
	// After Node's cache patch, as Node broadcasts after applying it.
	if ev != nil {
		typ, _ := ev.Val("type").(string)
		data, _ := ev.Get("data")
		s.Broadcast(typ, data)
	}
}

// metaList strips content and fullContent (the routes' `({content,
// fullContent, ...meta}) => meta`).
func metaList(l []*jsonx.Object) []any {
	out := make([]any, 0, len(l))
	for _, sk := range l {
		m := sk.Clone()
		m.Delete("content")
		m.Delete("fullContent")
		out = append(out, m)
	}
	return out
}

// sorted is getAllSkills: the cache by sortOrder (a stable sort).
func (s *Service) sorted() []*jsonx.Object {
	l := make([]*jsonx.Object, 0, len(s.order))
	for _, id := range s.order {
		l = append(l, s.byID[id])
	}
	sort.SliceStable(l, func(i, j int) bool {
		return jsonx.ToNumber(l[i].Val("sortOrder")) < jsonx.ToNumber(l[j].Val("sortOrder"))
	})
	return l
}

// ensureLoaded stands in for Node's startup loadSkills() (no workspace):
// the routes that read the cache without loading find it filled.
func (s *Service) ensureLoaded(ctx context.Context, db *sql.DB) error {
	if s.everLoaded {
		return nil
	}
	_, err := s.load(ctx, db, wsKey{}, false)
	return err
}

// load is loadSkills (force: refresh). It returns the merged list, in
// merge order. On an error the cache is left as it was.
func (s *Service) load(ctx context.Context, db *sql.DB, ws wsKey, force bool) ([]*jsonx.Object, error) {
	disabled := disabledFolders(db)
	disKey := strings.Join(disabled, ",")
	if !force && len(s.byID) > 0 && !s.loadedAt.IsZero() && time.Since(s.loadedAt) < cacheTTL && ws == s.lastWS && disKey == s.lastDis {
		return s.sorted(), nil // only list reads a hit, and it sorts
	}
	home, err := s.home()
	if err != nil || home == "" {
		return nil, errDefer
	}
	if !s.envOK {
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		dir, err := s.Bridge.SkillsEnv(c)
		cancel()
		if err != nil {
			log.Printf("[skills] Node bridge (env): %v", err)
			return nil, errDefer
		}
		s.bundledDir, s.envOK = dir, true
	}
	off := map[string]bool{}
	for _, d := range disabled {
		off[d] = true
	}
	var bundled []*jsonx.Object
	if s.bundledDir != "" {
		bundled = scanDir(s.bundledDir, "bundled")
	}
	refreshAgentCopies(bundled, agentDirs(home)) // agentcopy.go (Discord: royce)
	personal := scanDir(filepath.Join(home, ".config", "alma", "skills"), "personal")
	var claudeCode, codex, agents, marketplace []*jsonx.Object
	if !off["claudeCode"] {
		claudeCode = scanDir(filepath.Join(home, ".claude", "skills"), "claude-code")
	}
	if !off["codex"] {
		codex = scanDir(filepath.Join(home, ".codex", "skills"), "codex")
	}
	if !off["agents"] {
		agents = scanDir(filepath.Join(home, ".agents", "skills"), "agents")
		// Agent Plugins in ~/.agents/plugins bring skills too (Discord: xsw).
		for _, d := range agentplugins.SkillDirs(home) {
			agents = append(agents, scanDir(d, "agents")...)
		}
	}
	if !off["claudePlugins"] {
		marketplace = scanMarketplace(filepath.Join(home, ".claude", "plugins"))
	}
	var project []*jsonx.Object
	if ws.kind == 2 && ws.s != "" {
		host, err := remoteHost(db, ws.s)
		if err != nil {
			return nil, err
		}
		if host != "" {
			c, cancel := context.WithTimeout(ctx, 60*time.Second)
			l, err := s.Bridge.SkillsRemoteScan(c, host, ws.s)
			cancel()
			if err != nil {
				log.Printf("[skills] Node bridge (remote scan): %v", err)
				return nil, errDefer
			}
			for _, v := range l {
				o, ok := jsonx.AsObject(v)
				if !ok {
					return nil, errDefer
				}
				if _, ok := o.Val("name").(string); !ok {
					return nil, errDefer
				}
				project = append(project, o)
			}
		} else {
			if !filepath.IsAbs(ws.s) {
				return nil, errDefer // Node resolves it against its own cwd
			}
			byName := newOrdered()
			for _, sub := range [][2]string{{".claude", "skills"}, {".agents", "skills"}, {".alma", "skills"}} {
				for _, sk := range scanDir(filepath.Join(ws.s, sub[0], sub[1]), "project") {
					byName.set(lowerName(sk), sk)
				}
			}
			project = byName.values()
		}
	}

	bundledNames := map[string]bool{}
	for _, sk := range bundled {
		bundledNames[lowerName(sk)] = true
	}
	isPinned := func(k string) bool { return pinned[k] && bundledNames[k] }
	byName := newOrdered()
	add := func(l []*jsonx.Object, skip func(string) bool) {
		for _, sk := range l {
			k := lowerName(sk)
			if skip(k) {
				continue
			}
			byName.set(k, sk)
		}
	}
	isBundled := func(k string) bool { return bundledNames[k] }
	add(project, isPinned)
	add(marketplace, isBundled)
	add(agents, isBundled)
	add(codex, isPinned)
	add(claudeCode, isBundled)
	add(personal, isBundled)
	for _, sk := range personal {
		if k := lowerName(sk); bundledNames[k] && !pinned[k] && replacesBuiltIn(sk) {
			byName.set(k, sk) // the user's version of it (owncopy.go)
		}
	}
	for _, sk := range bundled {
		if k := lowerName(sk); !byName.has(k) {
			byName.set(k, sk)
		}
	}
	all := byName.values()

	states, statesInOrder, err := readStates(db)
	if err != nil {
		return nil, err
	}
	now := dbrow.Now()
	merged := make([]*jsonx.Object, 0, len(all))
	for i, fs := range all {
		id, _ := fs.Val("id").(string)
		st, ok := states[id]
		if fs.Val("source") == "bundled" {
			p, _ := fs.Val("path").(string)
			st, ok = newestBundledState(st, ok, statesInOrder, p)
		}
		sk := fs.Clone()
		if ok {
			sk.Set("enabled", st.enabled)
			sk.Set("sortOrder", st.sortOrder)
			sk.Set("updatedAt", st.updatedAt)
		} else {
			sk.Set("enabled", true)
			sk.Set("sortOrder", float64(i))
			sk.Set("updatedAt", now)
		}
		merged = append(merged, sk)
	}

	s.byID = map[string]*jsonx.Object{}
	s.order = s.order[:0]
	for _, sk := range merged {
		id, _ := sk.Val("id").(string)
		if _, dup := s.byID[id]; !dup {
			s.order = append(s.order, id)
		}
		s.byID[id] = sk
	}
	s.loadedAt = time.Now()
	s.everLoaded = true
	s.lastWS = ws
	s.lastDis = disKey
	return merged, nil
}

func lowerName(sk *jsonx.Object) string {
	n, _ := sk.Val("name").(string)
	return strings.ToLower(n)
}

// ordered is a JS Map keyed by string: a set on an existing key keeps its
// position.
type ordered struct {
	keys []string
	m    map[string]*jsonx.Object
}

func newOrdered() *ordered { return &ordered{m: map[string]*jsonx.Object{}} }

func (o *ordered) has(k string) bool { _, ok := o.m[k]; return ok }

func (o *ordered) set(k string, v *jsonx.Object) {
	if _, ok := o.m[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.m[k] = v
}

func (o *ordered) values() []*jsonx.Object {
	out := make([]*jsonx.Object, 0, len(o.keys))
	for _, k := range o.keys {
		out = append(out, o.m[k])
	}
	return out
}

type state struct {
	id, path, updatedAt string
	enabled             bool
	sortOrder           float64
}

// readStates is getAllSkillStates (ORDER BY sort_order). A failed read is
// no states, as in Node (logged and ignored); a row Node would hand on
// with another type is left to Node.
func readStates(db *sql.DB) (map[string]state, []state, error) {
	rows, err := db.Query(`SELECT "id", "path", "enabled", "sort_order", "updated_at" FROM "skills" ORDER BY "skills"."sort_order" ASC`)
	if err != nil {
		return map[string]state{}, nil, nil
	}
	defer rows.Close()
	m := map[string]state{}
	var l []state
	for rows.Next() {
		var id, path, upd, en, so any
		if err := rows.Scan(&id, &path, &en, &so, &upd); err != nil {
			return nil, nil, errDefer
		}
		var st state
		var ok1, ok2, ok3 bool
		st.id, ok1 = id.(string)
		st.path, ok2 = path.(string)
		st.updatedAt, ok3 = upd.(string)
		if !ok1 || !ok2 || !ok3 {
			return nil, nil, errDefer
		}
		switch x := so.(type) {
		case int64:
			st.sortOrder = float64(x)
		case float64:
			st.sortOrder = x
		default:
			return nil, nil, errDefer
		}
		switch x := en.(type) { // drizzle boolean: Number(v) === 1
		case int64:
			st.enabled = x == 1
		case float64:
			st.enabled = x == 1
		case nil:
		case string:
			st.enabled = jsonx.StringToNumber(x) == 1
		case []byte:
			st.enabled = jsonx.StringToNumber(string(x)) == 1
		}
		m[st.id] = st
		l = append(l, st)
	}
	if rows.Err() != nil {
		return map[string]state{}, nil, nil
	}
	return m, l, nil
}

// tail is the last two segments of a path split on / and \.
func tail(p string) (string, string) {
	parts := strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' })
	var a, b string
	if n := len(parts); n >= 1 {
		b = parts[n-1]
		if n >= 2 {
			a = parts[n-2]
		}
	}
	return a, b
}

// bundledStateByDir: a bundled skill's path (and so its id) moves between
// launches; fall back to the newest state saved for the same bundled folder.
func bundledStateByDir(states []state, skillPath string) (state, bool) {
	_, dir := tail(skillPath)
	var best state
	found := false
	for _, st := range states {
		parent, d := tail(st.path)
		if d != dir || (parent != "bundled-skills" && parent != "bundled") {
			continue
		}
		if !found || st.updatedAt > best.updatedAt {
			best, found = st, true
		}
	}
	return best, found
}

// newestBundledState is newestBundledState: of the state under the
// skill's own id and the newest one for its bundled folder, the later.
func newestBundledState(own state, hasOwn bool, states []state, skillPath string) (state, bool) {
	byDir, hasDir := bundledStateByDir(states, skillPath)
	switch {
	case !hasOwn:
		return byDir, hasDir
	case !hasDir:
		return own, true
	case byDir.updatedAt > own.updatedAt:
		return byDir, true
	}
	return own, true
}

// saveState is upsertSkillState with the values Node passes (the skill's
// enabled and sortOrder after the change), in one transaction.
func saveState(ctx context.Context, db *sql.DB, id, path string, enabled bool, sortOrder float64, now string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	en := 0
	if enabled {
		en = 1
	}
	var one int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM "skills" WHERE "id" = ?`, id).Scan(&one)
	switch {
	case err == nil:
		_, err = tx.ExecContext(ctx, `UPDATE "skills" SET "path" = ?, "enabled" = ?, "sort_order" = ?, "updated_at" = ? WHERE "id" = ?`, path, en, sortOrder, now, id)
	case errors.Is(err, sql.ErrNoRows):
		_, err = tx.ExecContext(ctx, `INSERT INTO "skills" ("id", "path", "enabled", "sort_order", "updated_at") VALUES (?, ?, ?, ?, ?)`, id, path, en, sortOrder, now)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// disabledFolders is the setDisabledFoldersSource callback: the external
// folders settings.skillFolders turns off, sorted (the cache key).
func disabledFolders(db *sql.DB) []string {
	var data string
	if err := db.QueryRow(`SELECT "settings_data" FROM "app_settings" WHERE "id" = 'default'`).Scan(&data); err != nil {
		return nil
	}
	v, err := jsonx.Parse([]byte(data))
	if err != nil {
		return nil
	}
	o, _ := jsonx.AsObject(v)
	if o == nil {
		return nil
	}
	f, _ := jsonx.AsObject(o.Val("skillFolders"))
	if f == nil {
		return nil
	}
	var out []string
	for _, k := range []string{"agents", "claudeCode", "claudePlugins", "codex"} { // sorted
		if v, ok := f.Get(k); ok && v == false {
			out = append(out, k)
		}
	}
	return out
}

// remoteHost is resolveHostIdForPath: the workspace row's remote host.
func remoteHost(db *sql.DB, p string) (string, error) {
	var h any
	err := db.QueryRow(`SELECT "remote_host_id" FROM "workspaces" WHERE "path" = ?`, p).Scan(&h)
	if err != nil {
		return "", nil // no row, or a failed read: Node catches it (null)
	}
	switch x := h.(type) {
	case nil:
		return "", nil
	case string:
		return x, nil
	}
	return "", errDefer
}

// queryWorkspace is req.query.workspacePath under Express 5's simple
// parser; a repeated key (an array) or input querystring might read
// differently is left to Node.
func queryWorkspace(r *http.Request) (wsKey, bool) {
	raw := r.URL.RawQuery
	if strings.Count(raw, "&") >= 999 || strings.Contains(raw, ";") {
		return wsKey{}, false
	}
	v, err := url.ParseQuery(raw)
	if err != nil {
		return wsKey{}, false
	}
	vs, has := v["workspacePath"]
	if !has {
		return wsKey{}, true
	}
	if len(vs) != 1 || !utf8.ValidString(vs[0]) {
		return wsKey{}, false
	}
	return wsKey{kind: 2, s: vs[0]}, true
}

// RefsSkills (G22) is the refs-search runtime's skills for a Node child
// that is idle: a booted Node's skillsManager holds its startup
// loadSkills() (no workspace), so getAllSkills() is the list loaded with
// no workspace, the enabled ones as {name, description, source}.
func (s *Service) RefsSkills(ctx context.Context) ([]any, bool) {
	db := s.db()
	if db == nil {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.load(ctx, db, wsKey{}, false); err != nil {
		return nil, false
	}
	out := []any{}
	for _, sk := range s.sorted() {
		if sk.Val("enabled") != true {
			continue
		}
		o := jsonx.NewObject()
		for _, k := range []string{"name", "description", "source"} {
			if v, has := sk.Get(k); has {
				o.Set(k, v)
			}
		}
		out = append(out, o)
	}
	return out, true
}
