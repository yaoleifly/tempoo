package herdr

// GET and PUT /api/herdr/groups, the user- or agent-defined thread groups on
// this computer (HerdrGroups in electron/herdr/groups.ts): a tab belongs to at
// most one group {id, name}, and tabs that share an id form one collapsible
// group across workspaces and computers. Go owns the map and its file,
// <DataDir>/herdr/thread-groups.json; every change is pushed to the clients on
// /ws/herdr as {"type":"groups","groups":{...}} and to each socket that
// connects.

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// ThreadGroup is one sidebar group shared by tabs carrying the same ID.
type ThreadGroup struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// GroupsChanged hands the updated tab→group map to Node's herdr service
// (nodebridge.Client.HerdrGroups) or the Go Runtime's /ws/herdr hub.
type GroupsChanged func(ctx context.Context, groups map[string]ThreadGroup) error

type groupState struct {
	mu     sync.Mutex
	loaded bool
	byTab  map[string]ThreadGroup
}

const (
	threadGroupIDMax   = 64
	threadGroupNameMax = 80
)

var threadGroupIDRe = lazyre.New(`^[a-zA-Z0-9_-]+$`)

func (s *Service) groupsFile() string { return filepath.Join(s.dir(), "thread-groups.json") }

// CleanThreadGroup validates and normalizes {id, name}.
func CleanThreadGroup(id, name string) (ThreadGroup, bool) {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > threadGroupIDMax || !threadGroupIDRe.MatchString(id) {
		return ThreadGroup{}, false
	}
	name = CleanThreadGroupName(name)
	if name == "" {
		return ThreadGroup{}, false
	}
	return ThreadGroup{ID: id, Name: name}, true
}

// CleanThreadGroupName strips control characters, trims, and caps at 80 runes.
func CleanThreadGroupName(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if unicode.IsControl(r) {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	s := strings.TrimSpace(b.String())
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) > threadGroupNameMax {
		s = strings.TrimSpace(string(runes[:threadGroupNameMax]))
	}
	return s
}

func parseThreadGroupObj(v any) (ThreadGroup, bool) {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return ThreadGroup{}, false
	}
	id, ok1 := o.Val("id").(string)
	name, ok2 := o.Val("name").(string)
	if !ok1 || !ok2 {
		return ThreadGroup{}, false
	}
	return CleanThreadGroup(id, name)
}

func cleanGroupsObject(o *jsonx.Object) map[string]ThreadGroup {
	out := map[string]ThreadGroup{}
	if o == nil {
		return out
	}
	for _, k := range o.Keys() {
		tab := strings.TrimSpace(k)
		if tab == "" {
			continue
		}
		if g, ok := parseThreadGroupObj(o.Val(k)); ok {
			out[tab] = g
		}
	}
	return out
}

func groupsToJSON(m map[string]ThreadGroup) *jsonx.Object {
	o := jsonx.NewObject()
	if len(m) == 0 {
		return o
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		g := m[k]
		goObj := jsonx.NewObject()
		goObj.Set("id", g.ID)
		goObj.Set("name", g.Name)
		o.Set(k, goObj)
	}
	return o
}

func cloneGroupsMap(m map[string]ThreadGroup) map[string]ThreadGroup {
	out := make(map[string]ThreadGroup, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (s *Service) loadGroups() bool {
	g := &s.groups
	if g.loaded {
		return true
	}
	g.byTab = map[string]ThreadGroup{}
	if b, err := os.ReadFile(s.groupsFile()); err == nil {
		if hasSurrogateEscape(b) {
			return false
		}
		if v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(b))); err == nil {
			if o, ok := jsonx.AsObject(v); ok {
				g.byTab = cleanGroupsObject(o)
			}
		}
	}
	g.loaded = true
	return true
}

func (s *Service) groupPayload() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("groups", groupsToJSON(s.groups.byTab))
	return o
}

// TabGroups returns the tab→group JSON object for /ws/herdr connect.
func (s *Service) TabGroups() *jsonx.Object {
	s.groups.mu.Lock()
	defer s.groups.mu.Unlock()
	if !s.loadGroups() {
		return jsonx.NewObject()
	}
	return groupsToJSON(s.groups.byTab)
}

func (s *Service) tabGroupOf(tabID string) (ThreadGroup, bool) {
	if tabID == "" {
		return ThreadGroup{}, false
	}
	s.groups.mu.Lock()
	defer s.groups.mu.Unlock()
	if !s.loadGroups() {
		return ThreadGroup{}, false
	}
	g, ok := s.groups.byTab[tabID]
	return g, ok
}

// setTabGroup updates tabID's group and persists + broadcasts it.
func (s *Service) setTabGroup(tabID string, group *ThreadGroup) {
	if tabID == "" {
		return
	}
	s.groups.mu.Lock()
	defer s.groups.mu.Unlock()
	if !s.loadGroups() {
		return
	}
	if group == nil {
		if _, ok := s.groups.byTab[tabID]; !ok {
			return
		}
		next := cloneGroupsMap(s.groups.byTab)
		delete(next, tabID)
		s.saveGroups(next)
		return
	}
	clean, ok := CleanThreadGroup(group.ID, group.Name)
	if !ok {
		return
	}
	if cur, exists := s.groups.byTab[tabID]; exists && cur == clean {
		return
	}
	next := cloneGroupsMap(s.groups.byTab)
	next[tabID] = clean
	s.saveGroups(next)
}

// ungroupTab removes tabID from its group when its tab is deleted.
func (s *Service) ungroupTab(tabID string) {
	s.setTabGroup(tabID, nil)
}

func (s *Service) tabIDForPane(pane string) string {
	pane = strings.TrimSpace(pane)
	if pane == "" {
		return ""
	}
	if s.Runtime != nil {
		if p := s.Runtime.PaneSession(pane); p != nil {
			if tid, ok := p.Val("tab_id").(string); ok && tid != "" {
				return tid
			}
		}
	}
	return ""
}

func (s *Service) getGroups(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	s.groups.mu.Lock()
	defer s.groups.mu.Unlock()
	if !s.loadGroups() {
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, http.StatusOK, s.groupPayload())
	return nil
}

// putGroups is PUT /api/herdr/groups:
//   - {tab, group: {id, name} | null}   assign or ungroup one tab
//   - {pane, group: {id, name} | null}  assign or ungroup the pane's tab
//   - {tabs: [...], group: {id, name} | null}  batch assign or ungroup
//   - {rename: {id, name}}              rename every member of a group
//   - {dissolve: id}                    ungroup every member of a group
//   - {groups: {tabId: {id, name}}}     replace the entire map
func (s *Service) putGroups(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	o := jsonx.NewObject()
	if len(body) > 0 || over {
		if hasSurrogateEscape(body) || !utf8.Valid(body) {
			return httpx.ErrDefer
		}
		var ok bool
		if o, ok = httpx.JSONBody(r, body, over); !ok {
			return httpx.ErrDefer
		}
	}

	s.groups.mu.Lock()
	defer s.groups.mu.Unlock()
	if !s.loadGroups() {
		return httpx.ErrDefer
	}

	// 1. Replace entire map
	if rawAll, has := o.Get("groups"); has {
		allObj, ok := jsonx.AsObject(rawAll)
		if !ok {
			rpcError(w, r, http.StatusBadRequest, "bad_request", "groups must be an object")
			return nil
		}
		httpx.JSON(w, r, http.StatusOK, s.saveGroups(cleanGroupsObject(allObj)))
		return nil
	}

	// 2. Rename a group across all its members
	if rawRename, has := o.Get("rename"); has {
		g, ok := parseThreadGroupObj(rawRename)
		if !ok {
			rpcError(w, r, http.StatusBadRequest, "bad_request", "rename requires valid {id, name}")
			return nil
		}
		next := cloneGroupsMap(s.groups.byTab)
		for tid, cur := range next {
			if cur.ID == g.ID {
				next[tid] = g
			}
		}
		httpx.JSON(w, r, http.StatusOK, s.saveGroups(next))
		return nil
	}

	// 3. Dissolve a group
	if rawDissolve, has := o.Get("dissolve"); has {
		gid, ok := rawDissolve.(string)
		gid = strings.TrimSpace(gid)
		if !ok || gid == "" {
			rpcError(w, r, http.StatusBadRequest, "bad_request", "dissolve requires a group id")
			return nil
		}
		next := cloneGroupsMap(s.groups.byTab)
		for tid, cur := range next {
			if cur.ID == gid {
				delete(next, tid)
			}
		}
		httpx.JSON(w, r, http.StatusOK, s.saveGroups(next))
		return nil
	}

	// 4. Single tab / pane / batch tabs
	var targetTabs []string
	if rawTabs, has := o.Get("tabs"); has {
		arr, ok := rawTabs.([]any)
		if !ok {
			rpcError(w, r, http.StatusBadRequest, "bad_request", "tabs must be an array of strings")
			return nil
		}
		targetTabs = cleanPins(arr)
		if len(targetTabs) == 0 {
			rpcError(w, r, http.StatusBadRequest, "bad_request", "tabs must not be empty")
			return nil
		}
	} else if tab, ok := o.Val("tab").(string); ok && strings.TrimSpace(tab) != "" {
		targetTabs = []string{strings.TrimSpace(tab)}
	} else if pane, ok := o.Val("pane").(string); ok && strings.TrimSpace(pane) != "" {
		tid := s.tabIDForPane(pane)
		if tid == "" {
			if s.Runtime == nil {
				return httpx.ErrDefer // let Node resolve from its hub snapshot
			}
			rpcError(w, r, http.StatusNotFound, "not_found", "no herdr pane "+strings.TrimSpace(pane))
			return nil
		}
		targetTabs = []string{tid}
	} else {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "tab, pane, tabs, rename, dissolve, or groups is required")
		return nil
	}

	rawGroup, hasGroup := o.Get("group")
	if !hasGroup {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "group is required (object or null)")
		return nil
	}
	next := cloneGroupsMap(s.groups.byTab)
	if rawGroup == nil {
		for _, tid := range targetTabs {
			delete(next, tid)
		}
	} else {
		g, ok := parseThreadGroupObj(rawGroup)
		if !ok {
			rpcError(w, r, http.StatusBadRequest, "bad_request", "group must be null or {id, name}")
			return nil
		}
		// Keep group name consistent across existing members with the same id.
		for tid, cur := range next {
			if cur.ID == g.ID {
				next[tid] = g
			}
		}
		for _, tid := range targetTabs {
			next[tid] = g
		}
	}
	httpx.JSON(w, r, http.StatusOK, s.saveGroups(next))
	return nil
}

// saveGroups persists next to disk and broadcasts it. Caller holds s.groups.mu.
func (s *Service) saveGroups(next map[string]ThreadGroup) *jsonx.Object {
	s.groups.byTab = next
	payload := s.groupPayload()
	if err := os.MkdirAll(s.dir(), 0o755); err == nil {
		_ = os.WriteFile(s.groupsFile(), jsonx.Marshal(payload.Val("groups")), 0o644)
	}
	if s.GroupsChanged != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.GroupsChanged(ctx, cloneGroupsMap(next)); err != nil {
			log.Printf("herdr: telling Node about the groups failed: %v", err)
		}
	}
	return payload
}

// firstTabID extracts the tab_id from a tab.create RPC result.
func firstTabID(v any) (string, bool) {
	switch x := v.(type) {
	case *jsonx.Object:
		if id, ok := x.Val("tab_id").(string); ok && id != "" {
			return id, true
		}
		for _, k := range x.Keys() {
			if id, ok := firstTabID(x.Val(k)); ok && id != "" {
				return id, true
			}
		}
	case []any:
		for _, e := range x {
			if id, ok := firstTabID(e); ok && id != "" {
				return id, true
			}
		}
	}
	return "", false
}
