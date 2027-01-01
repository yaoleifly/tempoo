// Sleeping chats (electron/herdr/sleep.ts): herdr tabs whose agent was quit
// to free the computer, kept open as they were.
//
// Every coding agent holds hundreds of MB and some CPU, idle or not, and a
// person may keep dozens of tabs. A chat nobody has used for a while is put
// to sleep: its agent quits, the tab stays where it was with its title, and
// the clients go on showing it as before — its chat is read from the
// session file the agent left on disk, which needs no agent. What it takes
// to open the same session again (agent, session, flags, folder) is kept
// here, by pane. The first thing typed into the pane (a message from any
// client, a key) wakes it: the agent starts again on its session and then
// gets the input.
//
// A sleeping pane and an agent seen running are kept as *jsonx.Object, in
// the key order the TypeScript writes them, so the shared files read the
// same whichever server wrote them.
package herdr

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// WokenCarryMS is how long a woken chat may show what it showed asleep (Carry).
const WokenCarryMS = 60_000

// agentOnlyTitle is a terminal title that names only the agent, the shell or
// a path (desktop herdr genericTitle).
// (A JS `.` is [^\n\r\x{2028}\x{2029}].)
var agentOnlyTitle = lazyre.New(`(?i)^(claude( code)?|codex|pi|omp|agy|antigravity|opencode|amp|devin|hermes|grok|codebuddy( code)?|π( - [^\n\r\x{2028}\x{2029}]*)?|zsh|bash|fish|sh|pwsh|powershell|cmd|~[^\n\r\x{2028}\x{2029}]*|/[^\n\r\x{2028}\x{2029}]*|[a-z]:\\[^\n\r\x{2028}\x{2029}]*|[^\n\r\x{2028}\x{2029}]*\.exe( [^\n\r\x{2028}\x{2029}]*)?)$`)

// jsFold keeps Go's (?i) to JS's /i (no u flag), which never folds a
// non-ASCII letter to an ASCII one: ſ and the Kelvin sign match no letter.
var jsFold = strings.NewReplacer("ſ", "\uFFFD", "\u212A", "\uFFFD")

// jsSame is `a === b` on JSON values.
func jsSame(a, b any) bool {
	switch x := a.(type) {
	case []any:
		y, ok := b.([]any)
		return ok && len(x) > 0 && len(y) > 0 && &x[0] == &y[0]
	case *jsonx.Object:
		y, ok := b.(*jsonx.Object)
		return ok && x == y
	}
	if _, ok := b.([]any); ok {
		return false
	}
	return a == b
}

func sleepNowMS() float64 { return float64(time.Now().UnixMilli()) }

// paneMap is a JS Map of pane id to object: insertion order, a set of a
// key it has keeps its place.
type paneMap struct {
	order []string
	m     map[string]*jsonx.Object
}

func newPaneMap() *paneMap { return &paneMap{m: map[string]*jsonx.Object{}} }

func (pm *paneMap) get(k string) *jsonx.Object { return pm.m[k] }

func (pm *paneMap) has(k string) bool { _, ok := pm.m[k]; return ok }

func (pm *paneMap) set(k string, v *jsonx.Object) {
	if _, ok := pm.m[k]; !ok {
		pm.order = append(pm.order, k)
	}
	pm.m[k] = v
}

func (pm *paneMap) delete(k string) bool {
	if _, ok := pm.m[k]; !ok {
		return false
	}
	delete(pm.m, k)
	for i, x := range pm.order {
		if x == k {
			pm.order = append(pm.order[:i:i], pm.order[i+1:]...)
			break
		}
	}
	return true
}

func (pm *paneMap) values() []*jsonx.Object {
	out := make([]*jsonx.Object, 0, len(pm.order))
	for _, k := range pm.order {
		out = append(out, pm.m[k])
	}
	return out
}

// sleepWoken is what a just-woken chat showed asleep.
type sleepWoken struct {
	agent         any
	agentSession  *jsonx.Object
	terminalTitle any
	at            float64
}

// HerdrSleep keeps the sleeping chats (sleep.ts HerdrSleep). Panes are
// *jsonx.Object: pane_id, tab_id, workspace_id, agent, agent_session,
// args, cwd, terminal_title, slept_at, asleep.
type HerdrSleep struct {
	mu        sync.Mutex
	file      string
	panes     *paneMap
	stamp     string
	checkedAt float64
	woken     map[string]*sleepWoken
	// wokeAt is when each chat last woke; Carry's woken may be gone sooner.
	wokeAt map[string]float64
	// far: this is the list of other computers' sleeping chats (FarSleep).
	// taken is each one's entry as that computer has it, chosen the
	// permission mode picked here for one.
	far    bool
	taken  map[string]*jsonx.Object
	chosen map[string]farChosen
	// Now is Date.now.
	Now func() float64
}

// NewHerdrSleep reads `file` ("": kept in memory only), shared by every
// Alma server on this herdr: each reads it again when another changed it.
// `legacy` files (one per data folder, before) are taken in once.
func NewHerdrSleep(file string, legacy []string) *HerdrSleep {
	s := &HerdrSleep{file: file, panes: newPaneMap(), woken: map[string]*sleepWoken{}, wokeAt: map[string]float64{}, Now: sleepNowMS}
	s.reload()
	took := false
	for _, old := range legacy {
		if old == "" || old == file {
			continue
		}
		for _, p := range readSleeping(old) {
			id := jsonx.ToString(p.Val("pane_id"))
			if s.panes.has(id) {
				continue
			}
			s.panes.set(id, p)
			took = true
		}
		if _, err := os.Stat(old); err == nil {
			_ = os.Rename(old, old+".migrated") // read again next start; adds nothing new
		}
	}
	if took {
		s.save()
	}
	return s
}

func (s *HerdrSleep) Get(paneID string) *jsonx.Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh(false)
	return s.panes.get(paneID)
}

func (s *HerdrSleep) Has(paneID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh(false)
	return s.panes.has(paneID)
}

func (s *HerdrSleep) List() []*jsonx.Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh(false)
	return s.panes.values()
}

func (s *HerdrSleep) Add(p *jsonx.Object) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh(true)
	s.panes.set(jsonx.ToString(p.Val("pane_id")), p)
	s.save()
}

func (s *HerdrSleep) MarkAsleep(paneID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh(true)
	p := s.panes.get(paneID)
	if p == nil {
		return
	}
	p.Set("asleep", true)
	s.save()
}

// PermissionMode returns the observed permission tier ("ask", "auto", or
// "bypass") stored for a sleeping pane, or "" if the pane isn't sleeping or
// doesn't support per-pane permission modes.
func (s *HerdrSleep) PermissionMode(paneID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh(false)
	p := s.panes.get(paneID)
	if p == nil || p.Val("asleep") != true {
		return ""
	}
	agent, _ := p.Val("agent").(string)
	if !SupportsPermissionMode(agent) {
		return ""
	}
	if stored, ok := p.Val("permission_mode").(string); ok {
		if m := ParseObservedPermissionMode(stored); m != "" {
			return m
		}
	}
	if agent == "pi" {
		if args := strsOf(p.Val("args")); !HasExplicitPermissionFlag(agent, args) {
			return DefaultPermissionModeForAgent(agent)
		}
	}
	return PermissionModeFromArgs(agent, strsOf(p.Val("args")))
}

// SetPermissionMode rewrites a sleeping pane's stored CLI args for mode
// ("ask" or "bypass") so it wakes with the requested permission tier.
// Returns (true, nil) if the sleeping pane was updated, (false, nil) if the
// pane is not currently asleep, or an error for an unsupported sleeping agent.
func (s *HerdrSleep) SetPermissionMode(paneID, mode string) (bool, error) {
	mode = ParsePermissionMode(mode)
	if mode == "" {
		return false, rpcErr("bad_request", "mode must be ask or bypass")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh(true)
	p := s.panes.get(paneID)
	if p == nil || p.Val("asleep") != true {
		return false, nil
	}
	agent, _ := p.Val("agent").(string)
	if !SupportsPermissionMode(agent) {
		if agent == "" {
			agent = "this agent"
		}
		return false, rpcErr("unsupported_agent", agent+" does not support per-pane permission modes")
	}
	next := ApplyPermissionMode(agent, strsOf(p.Val("args")), mode)
	p.Set("args", strs(next))
	p.Set("permission_mode", mode)
	if s.far {
		s.chosen[paneID] = farChosen{sleep: sleepKey(p), args: p.Val("args"), mode: mode}
	} else if agent == "pi" {
		WritePiPermissionMode("", paneID, mode)
	}
	s.save()
	return true, nil
}

func (s *HerdrSleep) Remove(paneID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.remove(paneID)
}

func (s *HerdrSleep) remove(paneID string) bool {
	s.refresh(true)
	if !s.panes.delete(paneID) {
		return false
	}
	s.save()
	return true
}

// Wake: the pane's agent runs again. It is no longer asleep, but what it
// showed asleep is carried until the agent reports its own (Carry). now < 0
// is Date.now.
func (s *HerdrSleep) Wake(paneID string, now float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now < 0 {
		now = s.Now()
	}
	s.refresh(false)
	if p := s.panes.get(paneID); p != nil {
		s.noteWoken(paneID, p, now)
	}
	delete(s.taken, paneID)
	if s.wokeAt == nil {
		s.wokeAt = map[string]float64{}
	}
	s.wokeAt[paneID] = now
	s.remove(paneID)
}

// noteWoken keeps what a chat showed asleep, for Carry (the lock is held).
func (s *HerdrSleep) noteWoken(paneID string, p *jsonx.Object, now float64) {
	as, _ := p.Val("agent_session").(*jsonx.Object)
	s.woken[paneID] = &sleepWoken{agent: p.Val("agent"), agentSession: cloneObj(as), terminalTitle: p.Val("terminal_title"), at: now}
}

func cloneObj(o *jsonx.Object) *jsonx.Object {
	if o == nil {
		return jsonx.NewObject()
	}
	return o.Clone()
}

// Carry is what a just-woken pane still shows of its sleep: the session it
// slept with while the live one is missing or not to be trusted yet
// (`trustLive`), its title while the live title is missing or only names
// the agent or shell. Ends after WokenCarryMS, or when the pane's agent is
// gone or another. Nil for nothing. now < 0 is Date.now.
func (s *HerdrSleep) Carry(paneID string, pane *jsonx.Object, trustLive bool, now float64) *jsonx.Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now < 0 {
		now = s.Now()
	}
	w := s.woken[paneID]
	if w == nil {
		return nil
	}
	agent := routeField(pane, "agent")
	if !jsonx.Truthy(agent) || !jsSame(agent, w.agent) || now-w.at > WokenCarryMS {
		delete(s.woken, paneID)
		return nil
	}
	out := jsonx.NewObject()
	live := routeField(pane, "agent_session", "value")
	wv := w.agentSession.Val("value")
	if jsonx.Truthy(wv) && (!jsonx.Truthy(live) || (!trustLive && !jsSame(live, wv))) {
		out.Set("agent_session", w.agentSession.Clone())
	}
	title := ""
	if t := routeField(pane, "terminal_title_stripped"); t != nil {
		title = jsonx.TrimJS(jsonx.ToString(t))
	}
	if jsonx.Truthy(w.terminalTitle) && (title == "" || agentOnlyTitle.MatchString(jsFold.Replace(title))) {
		out.Set("terminal_title_stripped", w.terminalTitle)
	}
	if out.Len() == 0 {
		return nil
	}
	return out
}

// Prune forgets panes the snapshot no longer has (closed tabs).
func (s *HerdrSleep) Prune(paneIDs map[string]bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh(true)
	changed := false
	for _, id := range append([]string(nil), s.panes.order...) {
		if !paneIDs[id] {
			s.panes.delete(id)
			changed = true
		}
	}
	if changed {
		s.save()
	}
	return changed
}

// Overlay is the fields a sleeping pane shows in place of its gone agent.
// Nil while its agent still runs (going to sleep) or runs again: woke is
// then true (woken, or started by hand in the terminal) and the entry
// should go.
func (s *HerdrSleep) Overlay(paneID string, pane *jsonx.Object) (overlay *jsonx.Object, woke bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh(false)
	p := s.panes.get(paneID)
	if p == nil {
		return nil, false
	}
	if jsonx.Truthy(routeField(pane, "agent")) {
		return nil, p.Val("asleep") == true
	}
	return sleepingOverlay(p), false
}

// AsleepOverlay is Overlay for a pane herdr still names an agent in while
// its screen shows it asleep: nil when it has no entry.
func (s *HerdrSleep) AsleepOverlay(paneID string) *jsonx.Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh(false)
	if p := s.panes.get(paneID); p != nil {
		return sleepingOverlay(p)
	}
	return nil
}

// Adopt files a pane whose screen ends at the sleep notice but which has
// no entry (lost to a restart or a stale agent report) as asleep again, so
// it shows sleeping and wakes into its session instead of passing for a
// disconnect (Discord: lzyleo.). Not for a chat woken a short while ago,
// whose screen may still show the notice. False when it did nothing.
func (s *HerdrSleep) Adopt(paneID, agent, sessionID string, cwd any, now float64) bool {
	if paneID == "" || agent == "" || sessionID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if now < 0 {
		now = s.Now()
	}
	if at, ok := s.wokeAt[paneID]; ok {
		if now-at < WokenCarryMS {
			return false
		}
		delete(s.wokeAt, paneID)
	}
	s.refresh(true)
	if s.panes.has(paneID) {
		return false
	}
	e := jsonx.NewObject()
	e.Set("pane_id", paneID)
	e.Set("agent", agent)
	e.Set("agent_session", obj("agent", agent, "kind", "id", "value", sessionID))
	e.Set("args", []any{})
	if c, ok := cwd.(string); ok && c != "" {
		e.Set("cwd", c)
	} else {
		e.Set("cwd", nil)
	}
	e.Set("terminal_title", nil)
	e.Set("slept_at", now)
	e.Set("asleep", true)
	s.panes.set(paneID, e)
	s.save()
	return true
}

// sleepingOverlay is what a sleeping entry shows over its pane.
func sleepingOverlay(p *jsonx.Object) *jsonx.Object {
	as, _ := p.Val("agent_session").(*jsonx.Object)
	o := jsonx.NewObject()
	o.Set("agent", p.Val("agent"))
	o.Set("agent_status", "idle")
	o.Set("agent_session", cloneObj(as))
	o.Set("sleeping", true)
	if t := p.Val("terminal_title"); jsonx.Truthy(t) {
		o.Set("terminal_title_stripped", t)
	}
	return o
}

// refresh reads the file again when another process wrote it. Reads look
// at most once a second (Overlay runs per pane per snapshot); a change
// looks every time, so it never writes over another's entries.
func (s *HerdrSleep) refresh(force bool) {
	if s.file == "" {
		return
	}
	now := s.Now()
	if !force && now-s.checkedAt < 1_000 {
		return
	}
	s.checkedAt = now
	if fileStamp(s.file) != s.stamp {
		s.reload()
	}
}

func (s *HerdrSleep) reload() {
	if s.file == "" {
		return
	}
	// This process's chats still going to sleep are only in memory.
	var going []*jsonx.Object
	for _, p := range s.panes.values() {
		if !jsonx.Truthy(p.Val("asleep")) {
			going = append(going, p)
		}
	}
	s.stamp = fileStamp(s.file)
	s.panes = newPaneMap()
	for _, p := range readSleeping(s.file) {
		s.panes.set(jsonx.ToString(p.Val("pane_id")), p)
	}
	for _, p := range going {
		id := jsonx.ToString(p.Val("pane_id"))
		if !s.panes.has(id) {
			s.panes.set(id, p)
		}
	}
}

// fileStamp is the file as last seen: its change time, size and file.
func fileStamp(file string) string {
	st, err := os.Stat(file)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d:%d", st.ModTime().UnixNano(), st.Size(), fileIno(st))
}

func (s *HerdrSleep) save() {
	if s.file == "" {
		return
	}
	list := make([]any, 0, len(s.panes.order))
	for _, p := range s.panes.values() {
		list = append(list, p)
	}
	body := jsonx.NewObject()
	body.Set("panes", list)
	if writeWhole(s.file, fmt.Sprint(os.Getpid()), jsonx.Marshal(body)) == nil {
		s.stamp = fileStamp(s.file)
	}
	// else: lasts this run
}

// writeWhole writes the file whole and renames it in place: another
// process never reads half a file.
func writeWhole(file, pid string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o777); err != nil {
		return err
	}
	tmp := file + "." + pid + ".tmp"
	if err := os.WriteFile(tmp, data, 0o666); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

func readSleeping(file string) []*jsonx.Object {
	if file == "" {
		return nil
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	list, _ := parseSleeping(raw)
	return list
}

// parseSleeping is the chats a sleeping.json holds, ok false when it isn't
// one.
func parseSleeping(raw []byte) (out []*jsonx.Object, ok bool) {
	v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(raw)))
	if err != nil {
		return nil, false
	}
	o, _ := v.(*jsonx.Object)
	if o == nil {
		return nil, false
	}
	arr, ok := o.Val("panes").([]any)
	if !ok {
		return nil, false // .map of a non-array throws
	}
	for _, x := range arr {
		if p := cleanSleeping(x); p != nil {
			out = append(out, p)
		}
	}
	return out, true
}

func jsStr(v any) string { s, _ := v.(string); return s }

func cleanSleeping(v any) *jsonx.Object {
	o, ok := v.(*jsonx.Object)
	if !ok || o == nil {
		return nil
	}
	s, _ := o.Val("agent_session").(*jsonx.Object)
	if s == nil {
		s = jsonx.NewObject()
	}
	if jsStr(o.Val("pane_id")) == "" || jsStr(o.Val("agent")) == "" || jsStr(s.Val("value")) == "" {
		return nil
	}
	// One that never finished going to sleep: its pane's agent is the truth.
	if o.Val("asleep") != true {
		return nil
	}
	as := jsonx.NewObject()
	if a := jsStr(s.Val("agent")); a != "" {
		as.Set("agent", a)
	}
	if k := jsStr(s.Val("kind")); k != "" {
		as.Set("kind", k)
	}
	as.Set("value", jsStr(s.Val("value")))
	p := jsonx.NewObject()
	p.Set("pane_id", jsStr(o.Val("pane_id")))
	p.Set("tab_id", jsStr(o.Val("tab_id")))
	p.Set("workspace_id", jsStr(o.Val("workspace_id")))
	p.Set("agent", jsStr(o.Val("agent")))
	p.Set("agent_session", as)
	p.Set("args", stringsOf(o.Val("args")))
	p.Set("cwd", strOrNull(o.Val("cwd")))
	p.Set("terminal_title", strOrNull(o.Val("terminal_title")))
	if n, ok := o.Val("slept_at").(float64); ok {
		p.Set("slept_at", n)
	} else {
		p.Set("slept_at", 0.0)
	}
	p.Set("asleep", true)
	if pm := ParseObservedPermissionMode(jsStr(o.Val("permission_mode"))); pm != "" {
		p.Set("permission_mode", pm)
	}
	return p
}

// stringsOf is `Array.isArray(v) ? v.filter(string) : []`.
func stringsOf(v any) []any {
	out := []any{}
	if arr, ok := v.([]any); ok {
		for _, x := range arr {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func strOrNull(v any) any {
	if s, ok := v.(string); ok {
		return s
	}
	return nil
}

// resumableAgentOf is archive.ts resumableAgentOf: the agent a pane's chat
// opens again with ("": none).
func resumableAgentOf(p *jsonx.Object) string {
	var agent any
	if p.Val("agent") == "omp" {
		agent = "omp"
	} else if a, ok := objGet(routeField(p, "agent_session"), "agent"); ok && a != nil {
		agent = a
	} else {
		agent = p.Val("agent")
	}
	if s, ok := agent.(string); ok && isResumable(s) {
		return s
	}
	return ""
}

func objGet(v any, k string) (any, bool) {
	o, _ := v.(*jsonx.Object)
	if o == nil {
		return nil, false
	}
	return o.Get(k)
}

// SleepPolicy says which chats may sleep (sleep.ts SleepPolicy).
type SleepPolicy struct {
	IdleMS float64
	// IdleMSOf is a pane's own idle time before it sleeps, in place of
	// IdleMS; ok false: it stays awake. Nil: IdleMS for every pane.
	IdleMSOf func(p *jsonx.Object) (ms float64, ok bool)
	Now      float64
	PerSweep int
	// LastActive: ok false when unknown.
	LastActive func(p *jsonx.Object) (ms float64, ok bool)
	// UsedWithin is whether what is cheap to look at already shows a pane
	// in use less than idle ms ago, so LastActive (which reads the
	// session's folder and every subagent's file in it) can't make it
	// older than that. Nil: always LastActive.
	UsedWithin func(p *jsonx.Object, idle float64) bool
	// Keep: panes that stay awake (someone has them open, a task follows
	// them, another computer's).
	Keep func(p *jsonx.Object) bool
}

// Sleepable is a chat to put to sleep and when it was last used.
type Sleepable struct {
	Pane       *jsonx.Object
	LastActive float64
}

// PickSleepable is the chats to put to sleep now: alone in their tab, with
// an agent that can open its session again, not at work or waiting on the
// person, not focused, and unused for the idle time. The longest idle first.
func PickSleepable(snapshot any, policy SleepPolicy) []Sleepable {
	var panes []*jsonx.Object
	if arr, ok := routeField(snapshot, "panes").([]any); ok {
		for _, x := range arr {
			p, _ := x.(*jsonx.Object)
			if p == nil {
				p = jsonx.NewObject() // a non-object pane reads as one with nothing
			}
			if !jsonx.Truthy(p.Val("sleeping")) {
				panes = append(panes, p)
			}
		}
	}
	perTab := map[string]int{}
	for _, p := range panes {
		perTab[mapKey(p, "tab_id")]++
	}
	var out []Sleepable
	for _, p := range panes {
		if perTab[mapKey(p, "tab_id")] != 1 || jsonx.Truthy(p.Val("focused")) {
			continue
		}
		if !jsonx.Truthy(p.Val("agent")) || resumableAgentOf(p) == "" || !jsonx.Truthy(routeField(p, "agent_session", "value")) {
			continue
		}
		if st := p.Val("agent_status"); st == "working" || st == "blocked" {
			continue
		}
		if policy.Keep(p) {
			continue
		}
		idle := policy.IdleMS
		if policy.IdleMSOf != nil {
			ms, ok := policy.IdleMSOf(p)
			if !ok {
				continue
			}
			idle = ms
		}
		if policy.UsedWithin != nil && policy.UsedWithin(p, idle) {
			continue
		}
		last, ok := policy.LastActive(p)
		if !ok || policy.Now-last < idle {
			continue
		}
		out = append(out, Sleepable{Pane: p, LastActive: last})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LastActive < out[j].LastActive })
	// .slice(0, perSweep): a negative end counts from the end.
	end := policy.PerSweep
	if end < 0 {
		end = max(len(out)+end, 0)
	}
	return out[:min(end, len(out))]
}

// mapKey is a JS Map key for p[k]: a missing key and null differ, a string
// is itself.
func mapKey(p *jsonx.Object, k string) string {
	v, ok := p.Get(k)
	if !ok {
		return "u"
	}
	if s, ok := v.(string); ok {
		return "s" + s
	}
	return "j" + jsonx.MarshalString(v)
}

// FollowedAwakeMS: a chat the personal agent follows stays awake while its
// task moves (it worked or stopped within this long).
const FollowedAwakeMS = 60 * 60_000

// FollowState is a follow's start and last move (ActiveAt nil: none yet).
type FollowState struct {
	StartedAt float64
	ActiveAt  *float64
}

// FollowKeepsAwake is whether a follow keeps its chat awake now.
func FollowKeepsAwake(w *FollowState, now float64) bool {
	if w == nil {
		return false
	}
	at := w.StartedAt
	if w.ActiveAt != nil {
		at = *w.ActiveAt
	}
	return now-at < FollowedAwakeMS
}

// ReapRule is how long chats sit unused before their agent quits (nil: off).
type ReapRule struct {
	SleepMS  *float64
	ReapMS   *float64
	Spawned  map[string]bool
	Followed func(paneID string) bool
}

// SleepLimit is how long a chat sits unused before its agent quits (nil:
// never). A chat Alma opened for a task, and no longer follows, goes after
// ReapMS; every other chat waits the usual SleepMS.
func SleepLimit(paneID string, rule ReapRule) *float64 {
	if rule.ReapMS != nil && rule.Spawned[paneID] && !rule.Followed(paneID) {
		if rule.SleepMS == nil {
			return rule.ReapMS
		}
		m := min(*rule.ReapMS, *rule.SleepMS)
		return &m
	}
	return rule.SleepMS
}

// wakingMethods type into a pane: a sleeping one wakes first.
var wakingMethods = map[string]bool{"agent.prompt": true, "pane.send_text": true, "pane.send_keys": true, "pane.send_input": true, "agent.send_keys": true, "pane.run": true}

// WakeTarget is the pane a call types into: `pane_id`, or agent.prompt's
// `target` (ok false: none).
func WakeTarget(method string, params any) (string, bool) {
	if !wakingMethods[method] {
		return "", false
	}
	o, _ := params.(*jsonx.Object)
	if o == nil {
		return "", false
	}
	if s, ok := o.Val("pane_id").(string); ok {
		return s, true
	}
	if s, ok := o.Val("target").(string); ok {
		return s, true
	}
	return "", false
}

// SideFolderMtime is the newest write in the folder an agent keeps beside
// its session file (`<session>.jsonl` → `<session>/`), in ms: Claude Code's
// and omp's subagents write their own transcripts there. 0 when none.
func SideFolderMtime(transcript string, depth int) float64 {
	dir := strings.TrimSuffix(transcript, ".jsonl")
	if dir == transcript {
		return 0
	}
	newest := 0.0
	var walk func(d string, left int)
	walk = func(d string, left int) {
		entries, err := os.ReadDir(d)
		if err != nil {
			return
		}
		for _, e := range entries {
			p := filepath.Join(d, e.Name())
			if e.IsDir() {
				if left > 0 {
					walk(p, left-1)
				}
				continue
			}
			st, err := os.Stat(p)
			if err != nil {
				continue // gone
			}
			newest = max(newest, mtimeMS(st))
		}
	}
	walk(dir, depth)
	return newest
}

// mtimeMS is Node's stat mtimeMs.
func mtimeMS(st os.FileInfo) float64 {
	t := st.ModTime()
	return float64(t.Unix())*1e3 + float64(t.Nanosecond())/1e6
}

// SleepProc is a process from ps: its age in seconds.
type SleepProc struct {
	Pid     float64
	Ppid    float64
	Age     float64
	Command string
}

// etimeSeconds is `[[dd-]hh:]mm:ss` (ps etime) in seconds.
func etimeSeconds(s string) float64 {
	days, rest := "0", s
	if strings.Contains(s, "-") {
		parts := strings.Split(s, "-")
		days, rest = parts[0], parts[1]
	}
	var parts []float64
	for _, x := range strings.Split(rest, ":") {
		parts = append(parts, jsonx.StringToNumber(x))
	}
	for len(parts) < 3 {
		parts = append([]float64{0}, parts...)
	}
	return jsonx.StringToNumber(days)*86_400 + parts[0]*3_600 + parts[1]*60 + parts[2]
}

const jsSpaceClass = `[\t\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

// ParseSleepPs reads `ps -axo pid=,ppid=,etime=,command=`, by
// /^\s*(\d+)\s+(\d+)\s+([\d:-]+)\s+(.*)$/ with JS's \s and dot.
func ParseSleepPs(out string) []SleepProc {
	var procs []SleepProc
	for line := range strings.SplitSeq(out, "\n") {
		pid, ppid, etime, command, ok := psFields(line)
		if !ok || strings.Trim(etime, "0123456789:-") != "" {
			continue
		}
		age := etimeSeconds(etime)
		if math.IsNaN(age) || math.IsInf(age, 0) {
			continue
		}
		procs = append(procs, SleepProc{Pid: jsonx.StringToNumber(pid), Ppid: jsonx.StringToNumber(ppid), Age: age, Command: command})
	}
	return procs
}

// helperProc: helpers an agent keeps for its whole run, which say nothing
// about work, nor does what they start. Codex's code-mode host and ChatGPT's
// computer-use node start when first needed and stay, idle, until it quits.
// So does the git file watcher Claude Code runs under itself, one for each
// repository: 13 of 20 idle Claude chats never slept for it alone.
var helperProc = lazyre.New(`(?i)\bmcp\b|mcp[-_]server|[-_]mcp\b|language[-_]server|\blsp\b|caffeinate|statusline|code-mode-host|cua_node|fsmonitor--daemon run`)

// workerProc: workers an agent starts as it needs them and keeps (omp's
// eval kernels, its shell, its daemon). /__omp_worker_(?!subagent)|ipykernel/
func workerProc(cmd string) bool {
	if strings.Contains(cmd, "ipykernel") {
		return true
	}
	const w = "__omp_worker_"
	for i := 0; ; {
		j := strings.Index(cmd[i:], w)
		if j < 0 {
			return false
		}
		at := i + j + len(w)
		if !strings.HasPrefix(cmd[at:], "subagent") {
			return true
		}
		i += j + 1
	}
}

// subagentProc: always work, omp's own subagents.
func subagentProc(cmd string) bool { return strings.Contains(cmd, "__omp_worker_subagent") }

// BackgroundWork is what an agent left running after its turn: processes
// under it that it started later than its first `graceS` seconds (helpers
// start with it) and that are not known helpers. Quitting the agent would
// take them down with it, so such a chat stays awake.
func BackgroundWork(procs []SleepProc, foreground []float64, graceS float64) []SleepProc {
	byPid := map[float64]SleepProc{}
	for _, p := range procs {
		byPid[p.Pid] = p
	}
	// The agent: the oldest of the pane's foreground processes; any other
	// foreground one is work it runs right now.
	var roots []SleepProc
	for _, pid := range foreground {
		if p, ok := byPid[pid]; ok {
			roots = append(roots, p)
		}
	}
	if len(roots) == 0 {
		return nil
	}
	agent := roots[0]
	for _, b := range roots[1:] {
		if b.Age > agent.Age {
			agent = b
		}
	}
	children := map[float64][]SleepProc{}
	for _, p := range procs {
		children[p.Ppid] = append(children[p.Ppid], p)
	}
	var out []SleepProc
	seen := map[float64]bool{agent.Pid: true}
	var visit func(pid float64, underHelper bool)
	visit = func(pid float64, underHelper bool) {
		for _, c := range children[pid] {
			if seen[c.Pid] {
				continue
			}
			seen[c.Pid] = true
			if subagentProc(c.Command) {
				out = append(out, c)
				visit(c.Pid, true)
				continue
			}
			helper := underHelper || helperProc.MatchString(jsFold.Replace(c.Command)) || c.Age > agent.Age-graceS
			if !helper && !workerProc(c.Command) {
				out = append(out, c)
			}
			visit(c.Pid, helper)
		}
	}
	visit(agent.Pid, false)
	return out
}

// HerdrSharedDir is where what every Alma server on this computer's herdr
// shares lives: the sleeping chats and who sweeps.
func HerdrSharedDir(home string) string {
	return filepath.Join(home, ".local", "state", "alma", "herdr")
}

// SweepHoldMS: a holder that hasn't swept this long is taken over,
// whatever its pid says.
const SweepHoldMS = 10 * 60_000

// ClaimSweep is whether this server may sweep (sleep, restore) now: one
// server per herdr does. The person's own Alma takes over from any other;
// another sweeps only while no live one holds it. Claims the file when it
// may.
func ClaimSweep(file string, pid float64, primary bool, now float64, alive func(pid float64) bool) bool {
	var holder *struct {
		pid     float64
		primary bool
		at      float64
	}
	if raw, err := os.ReadFile(file); err == nil {
		if v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(raw))); err == nil {
			if o, _ := v.(*jsonx.Object); o != nil {
				if hp, ok := o.Val("pid").(float64); ok && hp > 0 {
					at, _ := o.Val("at").(float64)
					holder = &struct {
						pid     float64
						primary bool
						at      float64
					}{hp, o.Val("primary") == true, at}
				}
			}
		}
	}
	mine := holder == nil || holder.pid == pid || now-holder.at > SweepHoldMS || !alive(holder.pid) || (primary && !holder.primary)
	if !mine {
		return false
	}
	o := jsonx.NewObject()
	o.Set("pid", pid)
	o.Set("primary", primary)
	o.Set("at", now)
	_ = writeWhole(file, jsonx.FormatNumber(pid), jsonx.Marshal(o)) // else sweeps alone, unrecorded
	return true
}

// ExitGraceMS is how long a pane's agent must stay gone before its chat
// counts as asleep: a restart starts it again sooner.
const ExitGraceMS = 30_000

// NeedLaunch is a running agent whose launch (flags, folder) is unread.
type NeedLaunch struct {
	PaneID  string
	Session any
}

// AgentExits keeps the chats whose agent quit without being put to sleep:
// it exited by itself, crashed, was told to quit in its terminal, or quit
// while Alma was not running (sleep.ts AgentExits). Every resumable agent
// a pane runs is remembered (and kept on disk); one gone for ExitGraceMS is
// handed back as a sleeping pane. A seen agent is a *jsonx.Object: tab_id,
// workspace_id, agent, agent_session, args, cwd, terminal_title.
type AgentExits struct {
	mu           sync.Mutex
	file         string
	seen         *paneMap
	goneSince    map[string]float64
	missingSince map[string]float64
	stamp        string
	// ran: the panes whose agent was seen running since Alma started, not
	// only remembered on disk from before.
	ran map[string]bool
}

func NewAgentExits(file string) *AgentExits {
	x := &AgentExits{file: file, seen: newPaneMap(), goneSince: map[string]float64{}, missingSince: map[string]float64{}, ran: map[string]bool{}}
	for _, e := range readSeen(file) {
		x.seen.set(e.id, e.agent)
	}
	return x
}

func (x *AgentExits) Get(paneID string) *jsonx.Object {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.seen.get(paneID)
}

// IDs is every pane whose agent is remembered.
func (x *AgentExits) IDs() []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return append([]string(nil), x.seen.order...)
}

// Gone is whether a remembered agent had already quit when its pane was last
// looked at.
func (x *AgentExits) Gone(paneID string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	_, ok := x.goneSince[paneID]
	return ok
}

// Ran is whether a pane's agent was seen running since Alma started.
func (x *AgentExits) Ran(paneID string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.ran[paneID]
}

// Forget drops a pane's agent.
func (x *AgentExits) Forget(paneID string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.seen.get(paneID) == nil {
		return
	}
	x.seen.delete(paneID)
	delete(x.goneSince, paneID)
	delete(x.missingSince, paneID)
	x.save()
}

// SetLaunch is the launch of a running agent, read once per session.
// cwd "" is none.
func (x *AgentExits) SetLaunch(paneID, session string, flags []string, cwd string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	s := x.seen.get(paneID)
	if s == nil {
		return
	}
	if v, _ := s.Val("agent_session").(*jsonx.Object); v == nil || !jsSame(v.Val("value"), session) {
		return
	}
	s.Set("args", strs(flags))
	if cwd != "" {
		s.Set("cwd", cwd)
	}
	x.save()
}

// paneKey is a pane id as a map key.
func paneKey(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return "\x00" + jsonx.MarshalString(v)
}

// setDefined is `{k: v}` in an object literal: an undefined value leaves
// the key out of JSON.
func setIfDefined(o *jsonx.Object, k string, v any, defined bool) {
	if defined {
		o.Set(k, v)
	}
}

// or is `a || b` on object fields (ok: defined).
func or(a any, aok bool, b any, bok bool) (any, bool) {
	if aok && jsonx.Truthy(a) {
		return a, true
	}
	return b, bok
}

// Observe looks at the panes now. Returns the panes whose agent is gone
// for good (to put asleep) and the running ones whose launch is still
// unread. `skip`: panes another step quits and starts on purpose or that
// already sleep. `atTerminal`: panes the person is at the terminal of: an
// agent gone from one was quit by them there, so it is forgotten.
func (x *AgentExits) Observe(panes []*jsonx.Object, now float64, skip func(paneID any) bool, atTerminal func(paneID any) bool) (exited []*jsonx.Object, needLaunch []NeedLaunch) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if atTerminal == nil {
		atTerminal = func(any) bool { return false }
	}
	changed := false
	// No panes at all: herdr is starting, not every tab closed.
	if len(panes) > 0 {
		ids := map[string]bool{}
		for _, p := range panes {
			ids[paneKey(p.Val("pane_id"))] = true
		}
		for _, id := range append([]string(nil), x.seen.order...) {
			if ids[id] {
				delete(x.missingSince, id)
				continue
			}
			since, ok := x.missingSince[id]
			if !ok {
				x.missingSince[id] = now
			} else if now-since > 5*60_000 {
				x.seen.delete(id)
				delete(x.missingSince, id)
				delete(x.goneSince, id)
				changed = true
			}
		}
	}
	for _, p := range panes {
		pid := p.Val("pane_id")
		key := paneKey(pid)
		if jsonx.Truthy(p.Val("sleeping")) {
			delete(x.goneSince, key)
			continue
		}
		if jsonx.Truthy(p.Val("agent")) {
			delete(x.goneSince, key)
			agent := resumableAgentOf(p)
			value := routeField(p, "agent_session", "value")
			if agent == "" || !jsonx.Truthy(value) {
				continue
			}
			x.ran[key] = true
			prev := x.seen.get(key)
			same := false
			if prev != nil {
				pv := routeField(prev, "agent_session", "value")
				same = jsSame(pv, value) && jsSame(prev.Val("agent"), agent)
			}
			var title any
			if t := p.Val("terminal_title_stripped"); jsonx.Truthy(t) {
				title = t
			}
			next := jsonx.NewObject()
			tab, tok := p.Get("tab_id")
			setIfDefined(next, "tab_id", tab, tok)
			ws, wok := p.Get("workspace_id")
			setIfDefined(next, "workspace_id", ws, wok)
			next.Set("agent", agent)
			as := jsonx.NewObject()
			if src, _ := p.Val("agent_session").(*jsonx.Object); src != nil {
				as = src.Clone()
			}
			as.Set("value", value)
			next.Set("agent_session", as)
			if same {
				a, ok := prev.Get("args")
				setIfDefined(next, "args", a, ok)
			} else {
				next.Set("args", nil)
			}
			var prevCwd any
			if same {
				prevCwd = prev.Val("cwd")
			}
			if jsonx.Truthy(prevCwd) {
				next.Set("cwd", prevCwd)
			} else {
				fc, fok := p.Get("foreground_cwd")
				c, cok := p.Get("cwd")
				v, vok := or(fc, fok, c, cok)
				if !vok || !jsonx.Truthy(v) {
					v = nil
				}
				next.Set("cwd", v)
			}
			if title != nil {
				next.Set("terminal_title", title)
			} else if same {
				t, ok := prev.Get("terminal_title")
				setIfDefined(next, "terminal_title", t, ok)
			} else {
				next.Set("terminal_title", nil)
			}
			if prev == nil || jsonx.MarshalString(prev) != jsonx.MarshalString(next) {
				x.seen.set(key, next)
				changed = true
			}
			if a, ok := next.Get("args"); ok && a == nil {
				needLaunch = append(needLaunch, NeedLaunch{PaneID: jsonx.ToString(pid), Session: value})
			}
			continue
		}
		s := x.seen.get(key)
		if s == nil {
			continue
		}
		if skip(pid) {
			delete(x.goneSince, key)
			continue
		}
		if atTerminal(pid) {
			x.seen.delete(key)
			delete(x.goneSince, key)
			changed = true
			continue
		}
		since, ok := x.goneSince[key]
		if !ok {
			x.goneSince[key] = now
			continue
		}
		if now-since < ExitGraceMS {
			continue
		}
		e := jsonx.NewObject()
		pv, pok := p.Get("pane_id")
		setIfDefined(e, "pane_id", pv, pok)
		pt, ptok := p.Get("tab_id")
		st, stok := s.Get("tab_id")
		v, vok := or(pt, ptok, st, stok)
		setIfDefined(e, "tab_id", v, vok)
		pw, pwok := p.Get("workspace_id")
		sw, swok := s.Get("workspace_id")
		v, vok = or(pw, pwok, sw, swok)
		setIfDefined(e, "workspace_id", v, vok)
		exitedAgent(e, s, now)
		exited = append(exited, e)
		x.seen.delete(key)
		delete(x.goneSince, key)
		changed = true
	}
	if changed {
		x.save()
	}
	return exited, needLaunch
}

// exitedAgent fills a sleeping pane's entry with the agent it ran (s, as
// AgentExits remembers it).
func exitedAgent(e, s *jsonx.Object, now float64) {
	e.Set("agent", s.Val("agent"))
	as, _ := s.Val("agent_session").(*jsonx.Object)
	e.Set("agent_session", cloneObj(as))
	if a, ok := s.Get("args"); ok && a != nil {
		e.Set("args", a)
	} else {
		e.Set("args", []any{})
	}
	c, cok := s.Get("cwd")
	setIfDefined(e, "cwd", c, cok)
	t, tok := s.Get("terminal_title")
	setIfDefined(e, "terminal_title", t, tok)
	e.Set("slept_at", now)
	e.Set("asleep", true)
}

func (x *AgentExits) save() {
	if x.file == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(x.file), 0o777); err != nil {
		return // lasts this run
	}
	panes := jsonx.NewObject()
	for _, id := range x.seen.order {
		panes.Set(id, x.seen.m[id])
	}
	o := jsonx.NewObject()
	o.Set("panes", panes)
	body := jsonx.MarshalString(o)
	if body == x.stamp {
		return
	}
	tmp := fmt.Sprintf("%s.%d.tmp", x.file, os.Getpid())
	if os.WriteFile(tmp, []byte(body), 0o666) != nil || os.Rename(tmp, x.file) != nil {
		return
	}
	x.stamp = body
}

type seenEntry struct {
	id    string
	agent *jsonx.Object
}

func readSeen(file string) []seenEntry {
	if file == "" {
		return nil
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(raw)))
	if err != nil {
		return nil
	}
	o, _ := v.(*jsonx.Object)
	if o == nil {
		return nil
	}
	// Object.entries(v.panes ?? {}): an object's own keys, an array's indices.
	var ids []string
	var vals []any
	switch ps := o.Val("panes").(type) {
	case *jsonx.Object:
		if ps != nil {
			for _, k := range ps.Keys() {
				ids = append(ids, k)
				vals = append(vals, ps.Val(k))
			}
		}
	case []any:
		for i, x := range ps {
			ids = append(ids, fmt.Sprint(i))
			vals = append(vals, x)
		}
	}
	var out []seenEntry
	for i, id := range ids {
		o, _ := vals[i].(*jsonx.Object)
		if o == nil {
			continue
		}
		s, _ := o.Val("agent_session").(*jsonx.Object)
		if s == nil {
			s = jsonx.NewObject()
		}
		agent := jsStr(o.Val("agent"))
		value := jsStr(s.Val("value"))
		if agent == "" || value == "" {
			continue
		}
		as := jsonx.NewObject()
		if a, ok := s.Val("agent").(string); ok {
			as.Set("agent", a)
		}
		if k, ok := s.Val("kind").(string); ok {
			as.Set("kind", k)
		}
		as.Set("value", value)
		e := jsonx.NewObject()
		e.Set("tab_id", jsStr(o.Val("tab_id")))
		e.Set("workspace_id", jsStr(o.Val("workspace_id")))
		e.Set("agent", agent)
		e.Set("agent_session", as)
		if _, ok := o.Val("args").([]any); ok {
			e.Set("args", stringsOf(o.Val("args")))
		} else {
			e.Set("args", nil)
		}
		e.Set("cwd", strOrNull(o.Val("cwd")))
		e.Set("terminal_title", strOrNull(o.Val("terminal_title")))
		out = append(out, seenEntry{id, e})
	}
	return out
}
