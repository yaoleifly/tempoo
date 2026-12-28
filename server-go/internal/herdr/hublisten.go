package herdr

// HerdrService's hub listener (index.ts this.hub.join(message => ...)):
// each status change marks its pane used and goes to statusChanged; each
// snapshot announces the migration, notes who uses which pane, names new
// panes' turns, tells the phone alert gate which panes are there, updates
// the Live Activity, names unnamed sessions, looks at held pi sessions,
// hands agy its panes and brings chats back from Later and Done.
//
// Go's hub calls its listeners with its lock held, and much of this calls
// back into the hub (currentSnapshot, redecorate, kick), so the messages
// are queued and handled in order on a goroutine of their own, never
// inside the hub's call.

import (
	"log"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// HubListenerParts are the service's parts the listener hands messages
// to; a nil part is skipped.
type HubListenerParts struct {
	// Use is lastUsed and noteUse.
	Use *PaneUse
	// Status is statusChanged.
	Status *AgentStatus
	// Migration is announceMigrate.
	Migration *Migration
	// Turns is nameNewPanes.
	Turns *TurnNamer
	// PhoneAlerts is phoneAlerts.seen.
	PhoneAlerts *PhoneAlertGate
	// Activity is activity.update.
	Activity *LiveActivity
	// Namers is nameCodexSessions, nameClaudeSessions and namePiSessions.
	Namers *SessionNamers
	// Sources is checkHeldPi and agy.panes.
	Sources *PaneSources
	// Resume is the auto-resume scheduler; working panes cancel any armed send.
	Resume *ResumeScheduler
	// Tabs brings chats back from Later and Done (tabwatch.go).
	Tabs func()
	// OnHerdrState runs when the hub reports its online state.
	OnHerdrState func(online bool)
	// Now is Date.now (nil: the clock).
	Now func() float64
}

// Handle is the listener's body for one message, run in place.
func (p HubListenerParts) Handle(msg *jsonx.Object) {
	switch msg.Val("type") {
	case "herdr":
		if p.OnHerdrState != nil {
			p.OnHerdrState(msg.Val("online") == true)
		}
	case "status":
		change, _ := msg.Val("change").(*jsonx.Object)
		if change == nil {
			return
		}
		if p.Use != nil {
			p.Use.Used(change.Val("pane_id"))
		}
		if p.Status != nil {
			p.Status.Changed(change)
		}
		if p.Resume != nil && change.Val("to") == "working" {
			if pid, ok := change.Val("pane_id").(string); ok && pid != "" {
				p.Resume.CancelBecauseWorking(pid)
			}
		}
	case "snapshot":
		snap := msg.Val("snapshot")
		if p.Migration != nil {
			p.Migration.Announce()
		}
		if p.Use != nil {
			p.Use.NoteUse(snap)
		}
		if p.Turns != nil {
			p.Turns.NameNewPanes(snap)
		}
		if p.PhoneAlerts != nil {
			now := float64(time.Now().UnixMilli())
			if p.Now != nil {
				now = p.Now()
			}
			p.PhoneAlerts.SeenSnapshot(snap, now)
		}
		if p.Activity != nil {
			p.Activity.Update(snap)
		}
		if p.Namers != nil {
			p.Namers.Snapshot(snap)
		}
		if p.Sources != nil {
			p.Sources.Snapshot(snap)
		}
		if p.Tabs != nil {
			p.Tabs()
		}
	}
}

// HubListener is the queue between the hub and Handle.
type HubListener struct {
	handle func(*jsonx.Object)

	mu      sync.Mutex
	queue   []*jsonx.Object
	running bool
	idle    *sync.Cond
}

// NewHubListener is a listener that hands each message to handle, in
// order, on a goroutine of its own.
func NewHubListener(handle func(*jsonx.Object)) *HubListener {
	l := &HubListener{handle: handle}
	l.idle = sync.NewCond(&l.mu)
	return l
}

// Listen is the Listener to join the hub with: it only queues.
func (l *HubListener) Listen(msg *jsonx.Object) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.queue = append(l.queue, msg)
	if !l.running {
		l.running = true
		go l.drain()
	}
}

func (l *HubListener) drain() {
	for {
		l.mu.Lock()
		if len(l.queue) == 0 {
			l.running = false
			l.idle.Broadcast()
			l.mu.Unlock()
			return
		}
		msg := l.queue[0]
		l.queue[0] = nil
		l.queue = l.queue[1:]
		l.mu.Unlock()
		l.run(msg)
	}
}

func (l *HubListener) run(msg *jsonx.Object) {
	// One bad message doesn't stop the ones after it.
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[Herdr] hub listener: %v", r)
		}
	}()
	l.handle(msg)
}

// Wait returns once every message queued so far has been handled.
func (l *HubListener) Wait() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for l.running {
		l.idle.Wait()
	}
}
