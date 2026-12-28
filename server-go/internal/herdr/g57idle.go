package herdr

// G57: what /ws/herdr sends a client on connect (index.ts serveEvents)
// while the lazy Node child is idle, on a machine with no herdr at all
// (G22's idleOffline). The HerdrService a woken Node builds there is
// offline from its first refresh, so the socket gets
//
//	{type: 'herdr', online: false, reason, setup}   hub.join's initial (no snapshot)
//	{type: 'pins', tabs}                            pins.list()
//	{type: 'archived', count}                       archive.count() + pastChats() (none offline)
//	{type: 'migrate', legacy: 0, core, auto?}       migrateMessage() of a hub with no snapshot
//
// and, from a phone (no ?client=desktop), markPhoneSeen's flag file. The
// hub's kick reads nothing new offline, and Node sends nothing more on
// the socket until herdr comes up, which wakes Node (g23_herdrwatch.go).

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// idleSetupState is setupState() of the offline service (e68b257b4):
// Herdr Core's setup phase with no agent being installed yet, and the
// kinds Alma can install here (agent-setup.ts installableKinds; idleOffline rules out
// Windows, whose list is claude and codex).
func idleSetupState() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("phase", idleCorePhase())
	o.Set("installable", []any{"claude", "codex", "opencode", "amp", "agy"})
	return o
}

// idleCorePhase is core-setup.ts state().phase with no binary: missing on
// a platform Herdr Core is built for.
func idleCorePhase() string {
	if coreSupportedHere(runtime.GOOS, runtime.GOARCH) {
		return "missing"
	}
	return "unsupported"
}

// archiveCount is HerdrArchive's count() of <dir>/archived-tabs.json: the
// chats with an id, an agent and a session. ok=false for a file Node
// would read differently (lone surrogates, a chats that is not a list).
func (s *Service) archiveCount() (int, bool) {
	b, err := os.ReadFile(filepath.Join(s.dir(), "archived-tabs.json"))
	if err != nil {
		return 0, true
	}
	if hasSurrogateEscape(b) {
		return 0, false
	}
	v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(b)))
	if err != nil {
		return 0, true
	}
	f, ok := jsonx.AsObject(v)
	if !ok {
		return 0, true
	}
	chats := f.Val("chats")
	if chats == nil {
		return 0, true // missing or null: `f.chats ?? []`
	}
	list, ok := chats.([]any)
	if !ok {
		return 0, false // .map of a non-list throws in the constructor
	}
	n := 0
	for _, c := range list {
		o, ok := jsonx.AsObject(c)
		if !ok {
			continue
		}
		str := func(k string) string { s, _ := o.Val(k).(string); return s }
		if str("id") != "" && str("agent") != "" && str("session") != "" {
			n++
		}
	}
	return n, true
}

// markPhoneSeen is HerdrService.markPhoneSeen: the flag file a woken Node
// reads, so agents that need the person are pushed from then on.
func (s *Service) markPhoneSeen() {
	f := filepath.Join(s.dir(), "phone-seen")
	if _, err := os.Stat(f); err == nil { // fs.existsSync
		return
	}
	if os.MkdirAll(s.dir(), 0o777) != nil {
		return // the flag only lasts this run
	}
	_ = os.WriteFile(f, []byte(time.Now().UTC().Format("2006-01-02T15:04:05.000Z")), 0o666)
}

// IdleEvents is what /ws/herdr sends on connect while Node is idle, with
// phone for a client other than the desktop; ok=false: the socket is
// Node's (Node is up, herdr may be on the machine, or a file Go would
// read differently).
func (s *Service) IdleEvents(ctx context.Context, phone bool) ([]*jsonx.Object, bool) {
	if s.Idle == nil {
		return nil, false
	}
	e, ok := s.Idle(ctx)
	if !ok {
		return nil, false
	}
	reason, _, ok := idleOffline(e, runtime.GOOS)
	if !ok {
		return nil, false
	}
	s.pins.mu.Lock()
	pinsOK := s.loadPins()
	var tabs, workspaces []any
	if pinsOK {
		tabs = stringsAny(s.pins.tabs)
		workspaces = stringsAny(s.pins.workspaces)
	}
	s.pins.mu.Unlock()
	if !pinsOK {
		return nil, false
	}
	s.groups.mu.Lock()
	groupsOK := s.loadGroups()
	var groupsMap *jsonx.Object
	if groupsOK {
		groupsMap = groupsToJSON(s.groups.byTab)
	}
	s.groups.mu.Unlock()
	if !groupsOK {
		return nil, false
	}
	s.later.mu.Lock()
	laterOK := s.loadLaterLocked()
	var laterMap *jsonx.Object
	if laterOK {
		laterMap = laterToJSON(s.later.byTab)
	}
	s.later.mu.Unlock()
	if !laterOK {
		return nil, false
	}
	archived, ok := s.archiveCount()
	if !ok {
		return nil, false
	}
	if phone {
		s.markPhoneSeen()
	}
	var hub HubState
	hub.SetOnline(false, &reason)
	pins := jsonx.NewRecord(3)
	pins.Set("type", "pins")
	pins.Set("tabs", tabs)
	pins.Set("workspaces", workspaces)
	groups := jsonx.NewRecord(2)
	groups.Set("type", "groups")
	groups.Set("groups", groupsMap)
	later := jsonx.NewRecord(2)
	later.Set("type", "later")
	later.Set("tabs", laterMap)
	arch := jsonx.NewRecord(2)
	arch.Set("type", "archived")
	arch.Set("count", float64(archived))
	migrate := jsonx.NewRecord(4)
	migrate.Set("type", "migrate")
	migrate.Set("legacy", float64(0))
	migrate.Set("core", idleCorePhase())
	if _, err := os.Stat(filepath.Join(s.dir(), "herdr-migrate-auto")); err == nil {
		migrate.Set("auto", true)
	}
	return []*jsonx.Object{hub.HerdrMessage(idleSetupState()), pins, groups, later, arch, migrate}, true
}
