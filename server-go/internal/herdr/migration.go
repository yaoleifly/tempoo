package herdr

// The service's side of the move into Herdr Core (index.ts migrateMessage,
// setMigrateAuto, foldSameNamed, migrateSettled, announceMigrate,
// migrateToCore, waitCore): the `migrate` message the views show, the move
// the user asked for (installing or starting Herdr Core first), and the
// chats that were at work then, moved each once it has settled.

import (
	"errors"
	"log"
	"os"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// MigrationSetup is Herdr Core's setup as a move uses it (CoreSetup).
type MigrationSetup interface {
	Binary() string
	Start() bool
	Install() bool
	State() SetupState
}

// MigrationOptions are the service's parts a Migration works with.
type MigrationOptions struct {
	// Setup is Herdr Core's setup; nil where there is no Herdr Core (a
	// test's herdr session): coreStatus "unsupported".
	Setup MigrationSetup
	// Online, Snapshot, Backends, Check, Notify and Kick are the hub's.
	Online   func() bool
	Snapshot func() any
	Backends func() (herdr, core bool)
	Check    func() bool
	Notify   func(msg *jsonx.Object)
	Kick     func()
	// AutoFile keeps "move what settles" across restarts, StayFile that
	// the user moved everything back into the herdr TUI; "" under a test's
	// session.
	AutoFile, StayFile string
	// Deps is directDeps (call, kill, sleep, sessionOf); Log is its log.
	Deps func() AgentDeps
	Log  func(msg string)
	// Asleep, ForgetAsleep, Background and Holding are migrate's deps over
	// the service's sleep list, background processes and restarting set.
	Asleep       func(paneID string) (PaneLaunch, bool)
	ForgetAsleep func(paneID string)
	Background   func(paneID string) ([]string, error)
	Holding      func(paneID string, on bool)
	// Moved is what the service does for a moved pane before the `moved`
	// message goes out (lastUsed.delete).
	Moved func(m MigrateMoved)
	// Fold is core.foldSameNamed (nil: none).
	Fold func() (int, error)
	// LastActive is when a pane of the snapshot was last used or written
	// to; InUse is whether it is focused, open in a view, restarting,
	// going to sleep or waking.
	LastActive func(pane *jsonx.Object) float64
	InUse      func(pane *jsonx.Object) bool
	// MaySweep is whether this machine may move chats by itself (nil: yes).
	MaySweep func() bool
	// TuiFirst is tuiFirst: with new workspaces in the herdr TUI, its chats
	// stay there and none moves by itself (nil: off).
	TuiFirst func() bool
	// Now is Date.now, Pause setTimeout's wait (nil: the clock).
	Now     func() float64
	Pause   func(ms int)
	RandHex func() string
	// Warn is console.warn (nil: log.Printf).
	Warn func(format string, args ...any)
}

// migrationRun is one move under way; asked again meanwhile, it is that one.
type migrationRun struct {
	done  chan struct{}
	state MigrateState
	err   error
	// began closes once the run's first state is set (G148: Begin).
	began     chan struct{}
	beganOnce sync.Once
}

func (r *migrationRun) markBegan() { r.beganOnce.Do(func() { close(r.began) }) }

// Migration is the service's move into Herdr Core.
type Migration struct {
	o MigrationOptions

	mu        sync.Mutex
	migration *MigrateState // the move under way or last done
	back      *MigrateState // the move of everything back, likewise
	run       *migrationRun
	auto      bool
	// stay: the user moved everything back into the herdr TUI, so nothing
	// asks to move it into Herdr Core again (X: @darkodeve).
	stay bool
	// gaveUp is the chats that couldn't move, by pane, in the order a JS
	// Map keeps them: not tried again by themselves.
	gaveUp     map[string]MigrateSkipped
	gaveUpKeys []string

	// announce sends one message at a time, in order; sent is the last.
	announce sync.Mutex
	sent     string

	waiting func() // tests: a second ToCore is about to wait for the first
}

// NewMigration is the service's move, "move what settles" read back from
// o.AutoFile.
func NewMigration(o MigrationOptions) *Migration {
	m := &Migration{o: o, gaveUp: map[string]MigrateSkipped{}}
	if o.AutoFile != "" {
		_, err := os.Stat(o.AutoFile)
		m.auto = err == nil
	}
	if o.StayFile != "" {
		_, err := os.Stat(o.StayFile)
		m.stay = err == nil
	}
	return m
}

func (m *Migration) now() float64 {
	if m.o.Now != nil {
		return m.o.Now()
	}
	return float64(time.Now().UnixMilli())
}

func (m *Migration) pause(ms int) {
	if m.o.Pause != nil {
		m.o.Pause(ms)
		return
	}
	time.Sleep(time.Duration(ms) * time.Millisecond)
}

func (m *Migration) warn(format string, args ...any) {
	if m.o.Warn != nil {
		m.o.Warn(format, args...)
		return
	}
	log.Printf(format, args...)
}

func (m *Migration) coreUp() bool {
	_, core := m.backends()
	return core
}

func (m *Migration) backends() (herdr, core bool) {
	if m.o.Backends == nil {
		return false, false
	}
	return m.o.Backends()
}

func (m *Migration) online() bool { return m.o.Online != nil && m.o.Online() }

func (m *Migration) snapshot() any {
	if m.o.Snapshot == nil {
		return nil
	}
	return m.o.Snapshot()
}

// CoreStatus is coreStatus: Herdr Core as a move into it sees it,
// "running", or its setup phase.
func (m *Migration) CoreStatus() string {
	if m.o.Setup == nil {
		return "unsupported"
	}
	if m.coreUp() {
		return "running"
	}
	return m.o.Setup.State().Phase
}

// Message is migrateMessage. on_core, stay and back are for moving
// everything back (AllToTui), and only there when they say something:
// on_core is how many chats would move while the herdr TUI runs, even when
// it holds no workspace a client could see it by.
func (m *Migration) Message() *jsonx.Object {
	var snap any
	if m.online() {
		snap = m.snapshot()
	}
	here := map[string]bool{}
	for _, p := range objsIn(ccGet(snap, "panes")) {
		if id, ok := p.Val("pane_id").(string); ok {
			here[id] = true
		}
	}
	legacy := 0
	if jsonx.Truthy(snap) {
		legacy = LegacyCount(snap)
	}
	msg := obj("type", "migrate", "legacy", float64(legacy), "core", m.CoreStatus())
	if tui, _ := m.backends(); tui {
		if n := BackCount(snap); n > 0 {
			msg.Set("on_core", float64(n))
		}
	}
	tuiFirst := m.o.TuiFirst != nil && m.o.TuiFirst()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stay || tuiFirst {
		msg.Set("stay", true)
	}
	if m.back != nil {
		msg.Set("back", m.back.JS())
	}
	if m.migration != nil {
		msg.Set("state", m.migration.JS())
	}
	if m.auto {
		msg.Set("auto", true)
	}
	stuck := []any{}
	for _, id := range m.gaveUpKeys {
		if here[id] {
			stuck = append(stuck, m.gaveUp[id].JS())
		}
	}
	if len(stuck) > 0 {
		msg.Set("stuck", stuck)
	}
	return msg
}

// Announce is announceMigrate: sends `migrate` when what it says has
// changed. Notify must not call back into Announce.
func (m *Migration) Announce() {
	m.announce.Lock()
	defer m.announce.Unlock()
	msg := m.Message()
	s := jsonx.MarshalString(msg)
	if s == m.sent {
		return
	}
	m.sent = s
	if m.o.Notify != nil {
		m.o.Notify(msg)
	}
}

// Auto is whether the chats at work when the user asked move as they
// settle.
func (m *Migration) Auto() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.auto
}

// setAuto is setMigrateAuto.
func (m *Migration) setAuto(on bool) {
	m.mu.Lock()
	if m.auto == on {
		m.mu.Unlock()
		return
	}
	m.auto = on
	m.mu.Unlock()
	m.mark(m.o.AutoFile, on)
	m.Announce()
}

// setStay notes that the user moved everything back into the herdr TUI, or
// asked for Herdr Core again. The caller announces it.
func (m *Migration) setStay(on bool) {
	m.mu.Lock()
	same := m.stay == on
	m.stay = on
	m.mu.Unlock()
	if !same {
		m.mark(m.o.StayFile, on)
	}
}

// mark makes the empty file f, or removes it.
func (m *Migration) mark(f string, on bool) {
	if f == "" {
		return
	}
	var err error
	if on {
		err = os.WriteFile(f, nil, 0o644)
	} else if err = os.Remove(f); errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		m.warn("[herdr] %s: %s", f, fsErrText(err))
	}
}

// fsErrText is a Node fs error's message part Go has: the cause, without
// the op and path Go puts first.
func fsErrText(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// Running is whether a move is under way.
func (m *Migration) Running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.run != nil
}

// FoldSameNamed is foldSameNamed: Herdr Core's workspaces of one name
// made one, not while a move runs.
func (m *Migration) FoldSameNamed() int {
	if m.o.Setup == nil || m.o.Fold == nil || m.Running() || !m.coreUp() {
		return 0
	}
	gone, err := m.o.Fold()
	if err != nil {
		return 0
	}
	if gone > 0 {
		log.Printf("[herdr] folded %d Herdr Core workspaces into one of the same name", gone)
	}
	return gone
}

// Settled is migrateSettled: once the user asked to move into Herdr Core,
// the old herdr's chats that were at work then move by themselves, each
// once it has settled: not at work, not open in a view or in herdr's
// focus, and neither used nor written to for five minutes. The service
// runs it every minute; it returns how many moved.
func (m *Migration) Settled() int {
	if !m.Auto() || (m.o.TuiFirst != nil && m.o.TuiFirst()) || m.Running() || !m.online() || !m.coreUp() {
		return 0
	}
	snap := m.snapshot()
	if LegacyCount(snap) == 0 {
		m.setAuto(false)
		return 0
	}
	panes := map[string]*jsonx.Object{}
	for _, p := range objsIn(ccGet(snap, "panes")) {
		if id, ok := p.Val("pane_id").(string); ok {
			panes[id] = p
		}
	}
	m.mu.Lock()
	gaveUp := make(map[string]bool, len(m.gaveUp))
	for id := range m.gaveUp {
		gaveUp[id] = true
	}
	m.mu.Unlock()
	plan := SettledPlan(MigrationPlan(snap), m.now(), 5*60_000,
		func(id string) float64 {
			p := panes[id]
			if p == nil || m.o.LastActive == nil {
				return 0
			}
			return m.o.LastActive(p)
		},
		func(id string) bool {
			p := panes[id]
			return p != nil && m.o.InUse != nil && m.o.InUse(p)
		}, gaveUp)
	if len(plan) == 0 || (m.o.MaySweep != nil && !m.o.MaySweep()) {
		return 0
	}
	done, err := m.ToCore(plan)
	if err != nil {
		return 0
	}
	return done.Moved
}

// ToCore is migrateToCore: moves the old herdr's chats into Herdr Core
// (Migrate), installing or starting Herdr Core first when it isn't
// running; only nil is the move the user asked for (the whole plan, and
// what is at work now moves once it settles). One move at a time: asked
// again while one runs, it waits for that one and answers what it did.
func (m *Migration) ToCore(only []MoveWorkspace) (MigrateState, error) {
	m.mu.Lock()
	if r := m.run; r != nil {
		m.mu.Unlock()
		if m.waiting != nil {
			m.waiting()
		}
		<-r.done
		return r.state, r.err
	}
	r := m.beginRun(only)
	m.runMove(r, only)
	return r.state, r.err
}

// Begin is POST /api/herdr/migrate's migrateToCore(): the whole move,
// asked by the user, run on; Begin returns once its first state is set
// (the route answers with it), or at once when a move already runs.
// onErr hears a move that failed.
func (m *Migration) Begin(onErr func(error)) {
	m.mu.Lock()
	if m.run != nil {
		m.mu.Unlock()
		return
	}
	r := m.beginRun(nil)
	go func() {
		m.runMove(r, nil)
		if r.err != nil && onErr != nil {
			onErr(r.err)
		}
	}()
	<-r.began
}

// beginRun makes the run, with m.mu held; it unlocks.
func (m *Migration) beginRun(only []MoveWorkspace) *migrationRun {
	r := &migrationRun{done: make(chan struct{}), began: make(chan struct{})}
	m.run = r
	if only == nil {
		m.gaveUp = map[string]MigrateSkipped{}
		m.gaveUpKeys = nil
		m.back = nil
	}
	m.mu.Unlock()
	if only == nil {
		m.setStay(false)
		m.setAuto(true)
	}
	return r
}

func (m *Migration) runMove(r *migrationRun, only []MoveWorkspace) {
	defer func() {
		m.mu.Lock()
		m.run = nil
		m.mu.Unlock()
		r.markBegan()
		close(r.done)
		m.FoldSameNamed()
		if m.o.Kick != nil {
			m.o.Kick()
		}
	}()
	r.state, r.err = m.toCore(r, only)
}

func (m *Migration) toCore(r *migrationRun, only []MoveWorkspace) (MigrateState, error) {
	plan := only
	if plan == nil {
		plan = MigrationPlan(m.snapshot())
	}
	begin := MigrateState{Running: true, Skipped: []MigrateSkipped{}}
	for _, w := range plan {
		begin.Total += len(w.Panes)
	}
	m.setState(begin)
	m.Announce()
	r.markBegan()
	done, err := m.move(plan)
	if err != nil {
		m.mu.Lock()
		st := begin
		if m.migration != nil {
			st = *m.migration
		}
		st.Running, st.Current = false, ""
		st.Error = errMessage(err)
		st.FinishedAt = m.now()
		st.failed = true
		m.migration = &st
		m.mu.Unlock()
		m.Announce()
		return MigrateState{}, err
	}
	return done, nil
}

func (m *Migration) setState(s MigrateState) {
	m.mu.Lock()
	m.migration = &s
	m.mu.Unlock()
}

// errMessage is `err instanceof Error ? err.message : String(err)`.
func errMessage(err error) string {
	var re *RPCError
	if errors.As(err, &re) {
		return re.Message
	}
	return err.Error()
}

func (m *Migration) move(plan []MoveWorkspace) (MigrateState, error) {
	if m.o.Setup == nil {
		return MigrateState{}, &RPCError{Code: "unsupported", Message: "Herdr Core is not available here"}
	}
	if !m.coreUp() {
		var ok bool
		if m.o.Setup.Binary() != "" {
			ok = m.o.Setup.Start()
		} else {
			ok = m.o.Setup.Install()
		}
		if !ok || !m.waitCore() {
			why := m.o.Setup.State().Error
			if why == "" {
				why = "Herdr Core didn't start"
			}
			return MigrateState{}, &RPCError{Code: "herdr_unavailable", Message: why}
		}
	}
	d := m.migrateDeps()
	d.Progress = func(s MigrateState) {
		m.setState(s)
		m.Announce()
	}
	done := Migrate(d, plan)
	m.mu.Lock()
	for _, sk := range done.Skipped {
		if sk.Reason != "unsupported" && sk.Reason != "failed" {
			continue
		}
		if _, seen := m.gaveUp[sk.PaneID]; !seen {
			m.gaveUpKeys = append(m.gaveUpKeys, sk.PaneID)
		}
		m.gaveUp[sk.PaneID] = sk
	}
	m.mu.Unlock()
	if LegacyCount(m.snapshot()) == 0 {
		m.setAuto(false)
	}
	return done, nil
}

// MoveToTui is moveToTui: Herdr Core chats back into the herdr TUI, each
// agent opening its session again there (Discord: xy). The automatic move
// into Herdr Core stops, or it would take them straight back.
func (m *Migration) MoveToTui(paneIDs []string) (MigrateState, error) {
	only := map[string]bool{}
	for _, id := range paneIDs {
		only[id] = true
	}
	r, plan, err := m.beginBack(only)
	if err != nil {
		return MigrateState{}, err
	}
	m.setAuto(false)
	m.runBack(r, plan, nil)
	return r.state, nil
}

// AllToTui moves every chat on this computer's Herdr Core back into the
// herdr TUI (X: @darkodeve): moving them out was one click, so moving them
// back is too. It returns once the move has begun; `back` in the migrate
// message says how it goes, and from then on the clients no longer ask to
// move them into Herdr Core.
func (m *Migration) AllToTui() error {
	r, plan, err := m.beginBack(nil)
	if err != nil {
		return err
	}
	begin := MigrateState{Running: true, Skipped: []MigrateSkipped{}}
	for _, w := range plan {
		begin.Total += len(w.Panes)
	}
	m.mu.Lock()
	m.migration, m.back = nil, &begin
	m.mu.Unlock()
	m.setStay(true)
	m.setAuto(false)
	m.Announce()
	go m.runBack(r, plan, func(s MigrateState) {
		m.mu.Lock()
		m.back = &s
		m.mu.Unlock()
		m.Announce()
	})
	return nil
}

// beginBack makes the run of a move into the herdr TUI, of the panes in
// only, or with nil of all that can go (BackPlan).
func (m *Migration) beginBack(only map[string]bool) (*migrationRun, []MoveWorkspace, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.run != nil {
		return nil, nil, &RPCError{Code: "busy", Message: "a move is already running"}
	}
	if up, _ := m.backends(); !up {
		return nil, nil, &RPCError{Code: "herdr_unavailable", Message: "the herdr TUI is not running"}
	}
	plan := BackPlan(m.snapshot(), only)
	if len(plan) == 0 {
		return nil, nil, &RPCError{Code: "not_found", Message: "no Herdr Core chat to move"}
	}
	r := &migrationRun{done: make(chan struct{}), began: make(chan struct{})}
	m.run = r
	return r, plan, nil
}

// runBack moves the plan into the herdr TUI; progress hears how it goes.
func (m *Migration) runBack(r *migrationRun, plan []MoveWorkspace, progress func(MigrateState)) {
	defer func() {
		m.mu.Lock()
		m.run = nil
		m.mu.Unlock()
		r.markBegan()
		close(r.done)
		m.kick()
	}()
	d := m.migrateDeps()
	d.Progress = progress
	r.state = MigrateTo(d, plan, "herdr")
}

// migrateDeps is what Migrate and MigrateTo work with, but for Progress.
func (m *Migration) migrateDeps() MigrateDeps {
	var deps AgentDeps
	if m.o.Deps != nil {
		deps = m.o.Deps()
	}
	return MigrateDeps{
		AgentDeps:    deps,
		Log:          m.o.Log,
		RandHex:      m.o.RandHex,
		Now:          m.o.Now,
		Snapshot:     m.snapshot,
		Kick:         m.kick,
		Asleep:       m.o.Asleep,
		ForgetAsleep: m.o.ForgetAsleep,
		Background:   m.o.Background,
		Holding:      m.o.Holding,
		Moved: func(mv MigrateMoved) {
			if m.o.Moved != nil {
				m.o.Moved(mv)
			}
			if m.o.Notify != nil {
				m.o.Notify(obj("type", "moved", "moved", mv.JS()))
			}
		},
	}
}

func (m *Migration) kick() {
	if m.o.Kick != nil {
		m.o.Kick()
	}
}

// waitCore waits up to 15s for Herdr Core to answer.
func (m *Migration) waitCore() bool {
	for i := 0; i < 30; i++ {
		if m.o.Check != nil && m.o.Check() && m.coreUp() {
			return true
		}
		m.pause(500)
	}
	return false
}
