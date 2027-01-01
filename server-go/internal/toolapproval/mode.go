package toolapproval

import (
	"database/sql"
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// A chat's own permission mode (X: @LockUrLep; GitHub: #438), as an agent's
// chat has one. It is kept as grants, in the same table as "Allow in This
// Chat", so it goes with the chat and an older server reads what it knows:
//
//   - ask: no grant; every tool that may do harm shows a card.
//   - auto: what "Allow in This Chat" gives, for each kind of tool at once.
//     A command that can destroy work still asks (destructiveBash).
//   - bypass: fullKey; nothing asks in this chat.
//
// A chat nobody chose a mode for follows security.defaultToolMode (Settings →
// General), so its value counts at once in every such chat, old or new. A
// chat set to ask by hand is noted (askKey) and keeps asking.
const (
	ModeAsk    = "ask"
	ModeAuto   = "auto"
	ModeBypass = "bypass"
)

// modeSources are the sources policyKeys gives an ":all" key.
var modeSources = []string{"bash", "acp", "ptc"}

func fullKey(threadID string) string { return "full:thread:" + threadID + ":all" }

// askKey notes that a chat was set to ask by hand. By itself it allows
// nothing, and an older server reads it as "ask".
func askKey(threadID string) string { return "mode:thread:" + threadID }

func allKeys(threadID string) []string {
	out := make([]string, len(modeSources))
	for i, s := range modeSources {
		out[i] = s + ":thread:" + threadID + ":all"
	}
	return out
}

// keyMode is the mode a policy key stands for by itself. One command or one
// tool allowed for good leaves the chat asking for the others.
func keyMode(key string) string {
	switch {
	case strings.HasPrefix(key, "full:"):
		return ModeBypass
	case strings.HasSuffix(key, ":all") && !strings.Contains(key, ":command:") && !strings.Contains(key, ":tool:"):
		return ModeAuto
	}
	return ModeAsk
}

// Asks is whether a tool of this chat can show a card at all, with "" in a
// chat not made yet: a headless server decides by itself, "Auto-approve all
// tool requests" is on, or the chat is a channel's, a routine's or a trusted
// project's. A mode changes nothing there, and the clients offer none.
func (d *Dispatcher) Asks(threadID string) bool {
	if headlessPolicy() != "ask" {
		return false
	}
	db := d.database()
	return db == nil || !skipsGlobally(db) && (threadID == "" || !skipsThread(db, threadID))
}

// AutoApprove is whether "Auto-approve all tool requests" is what keeps the
// tools from asking: the clients show the default mode as full access then,
// and turn it off with the mode picked instead.
func (d *Dispatcher) AutoApprove() bool {
	db := d.database()
	return headlessPolicy() == "ask" && db != nil && skipsGlobally(db)
}

// AutoApproveSet tells the clients that "Auto-approve all tool requests"
// changed: whether a chat asks at all changed with it.
func (d *Dispatcher) AutoApproveSet() { d.emitMode("", d.DefaultMode()) }

// modeAllows is whether the chat's mode lets a request with these keys go.
// A member of a bot room works in a hidden thread of its own: the room's
// mode counts for it (what a chat was allowed for good is in keys itself).
func (d *Dispatcher) modeAllows(db *sql.DB, tid string, keys []string) bool {
	if d.granted(db, true, []string{fullKey(tid)}) {
		return true
	}
	room := d.shownIn(tid)
	if room != tid && (d.granted(db, true, []string{fullKey(room)}) || d.granted(db, true, keysIn(keys, tid, room))) {
		return true
	}
	return modeRuns(defaultMode(db), keys) && !d.chose(db, room)
}

// modeRuns is whether a mode lets a request with these keys go: a command
// that can destroy work has no ":all" key.
func modeRuns(mode string, keys []string) bool {
	return mode == ModeBypass || mode == ModeAuto && slices.ContainsFunc(keys, func(k string) bool { return keyMode(k) == ModeAuto })
}

// chose is whether someone picked this chat's mode. "Allow in This Chat" is
// no such choice: it allows one kind of tool and says nothing of the others.
func (d *Dispatcher) chose(db *sql.DB, threadID string) bool {
	if d.granted(db, true, []string{askKey(threadID)}) || d.granted(db, true, []string{fullKey(threadID)}) {
		return true
	}
	for _, k := range allKeys(threadID) {
		if !d.granted(db, true, []string{k}) {
			return false
		}
	}
	return true
}

// DefaultModeOf is security.defaultToolMode in a settings object: the mode
// of every chat without one of its own.
func DefaultModeOf(settings *jsonx.Object) string {
	if settings == nil {
		return ModeAsk
	}
	sec, ok := jsonx.AsObject(settings.Val("security"))
	if !ok {
		return ModeAsk
	}
	switch m, _ := sec.Val("defaultToolMode").(string); m {
	case ModeAuto, ModeBypass:
		return m
	}
	return ModeAsk
}

func defaultMode(db *sql.DB) string { return DefaultModeOf(storedSettings(db)) }

// DefaultMode is the stored one.
func (d *Dispatcher) DefaultMode() string { return defaultMode(d.database()) }

// DefaultModeSet follows a change of the default: the cards it would not
// have raised are answered, and the clients hear of it as the mode of the
// chat "", the next new one.
func (d *Dispatcher) DefaultModeSet() {
	db := d.database()
	mode := defaultMode(db)
	type card struct {
		id, thread string
		keys       []string
	}
	var cards []card
	d.mu.Lock()
	for id, e := range d.pending {
		cards = append(cards, card{id, e.thread, e.keys})
	}
	d.mu.Unlock()
	n := 0
	for _, c := range cards {
		if (c.thread == "" && mode == ModeBypass || c.thread != "" && d.modeAllows(db, c.thread, c.keys)) && d.finalize(c.id, Decision{Approved: true, Reason: "approved", Action: "allow_once"}) {
			n++
		}
	}
	log.Printf("[ToolApproval] default permission mode: %s (%d waiting answered)", mode, n)
	d.emitMode("", mode)
}

func (d *Dispatcher) shownIn(threadID string) string {
	if threadID != "" && d.ShownThread != nil {
		if s := d.ShownThread(threadID); s != "" {
			return s
		}
	}
	return threadID
}

// keysIn are a thread's policy keys as another thread's.
func keysIn(keys []string, from, to string) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = strings.Replace(k, ":thread:"+from+":", ":thread:"+to+":", 1)
	}
	return out
}

// Modes are the chats whose permission mode is not simply the default's:
// those someone picked one for, and those with an "Allow in This Chat".
func (d *Dispatcher) Modes() map[string]string {
	keys := map[string]map[string]bool{}
	add := func(key, thread string) {
		if thread == "" || keyMode(key) == ModeAsk && key != askKey(thread) {
			return
		}
		if keys[thread] == nil {
			keys[thread] = map[string]bool{}
		}
		keys[thread][key] = true
	}
	d.mu.Lock()
	for k := range d.grants {
		add(k, grantThread(k))
	}
	d.mu.Unlock()
	db := d.database()
	if db != nil {
		if rows, err := db.Query(`SELECT policy_key, thread_id FROM tool_approval_grants WHERE policy_key LIKE '%:all' OR policy_key LIKE 'mode:thread:%'`); err == nil {
			defer rows.Close()
			for rows.Next() {
				var key, id string
				if rows.Scan(&key, &id) == nil {
					add(key, id)
				}
			}
		}
	}
	def := defaultMode(db)
	out := make(map[string]string, len(keys))
	for id, has := range keys {
		all := !slices.ContainsFunc(allKeys(id), func(k string) bool { return !has[k] })
		switch asked := has[askKey(id)]; {
		case has[fullKey(id)]:
			out[id] = ModeBypass
		case asked && len(has) == 1:
			out[id] = ModeAsk
		case def == ModeBypass && !asked && !all:
			out[id] = ModeBypass
		default:
			out[id] = ModeAuto
		}
	}
	return out
}

func (d *Dispatcher) database() *sql.DB {
	if d.DB == nil {
		return nil
	}
	return d.DB()
}

// SetMode switches a chat's permission mode. The cards it has waiting are
// answered when the new mode would not have asked.
func (d *Dispatcher) SetMode(threadID, mode string) error {
	if threadID == "" {
		return fmt.Errorf("threadId is required")
	}
	var keys []string
	switch mode {
	case ModeAsk:
		if err := d.Revoke(threadID); err != nil {
			return err
		}
		keys = []string{askKey(threadID)}
	case ModeAuto:
		keys = allKeys(threadID)
	case ModeBypass:
		keys = []string{fullKey(threadID)}
	default:
		return fmt.Errorf("unknown permission mode %q", mode)
	}
	var gone []string
	if mode != ModeAsk {
		gone = append(gone, askKey(threadID))
	}
	if mode == ModeAuto {
		gone = append(gone, fullKey(threadID))
	}
	if db := d.database(); db != nil {
		now := d.clock().UTC().Format("2006-01-02T15:04:05.000Z")
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, k := range gone {
			if _, err := tx.Exec(`DELETE FROM tool_approval_grants WHERE policy_key = ?`, k); err != nil {
				return err
			}
		}
		for _, k := range keys {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO tool_approval_grants (policy_key, thread_id, granted_at) VALUES (?, ?, ?)`, k, threadID, now); err != nil {
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	// The waiting cards, and the chat each is shown in (a lane's: its room).
	d.mu.Lock()
	shown := make(map[string]string, len(d.pending))
	for _, e := range d.pending {
		shown[e.thread] = e.thread
	}
	d.mu.Unlock()
	for id := range shown {
		shown[id] = d.shownIn(id)
	}
	var waiting []string
	d.mu.Lock()
	if d.grants == nil {
		d.grants = map[string]bool{}
	}
	for _, k := range gone {
		delete(d.grants, k)
	}
	for _, k := range keys {
		d.grants[k] = true
	}
	for id, e := range d.pending {
		if e.thread == "" || e.thread != threadID && shown[e.thread] != threadID {
			continue
		}
		if modeRuns(mode, e.keys) {
			waiting = append(waiting, id)
		}
	}
	d.mu.Unlock()
	for _, id := range waiting {
		d.finalize(id, Decision{Approved: true, Reason: "approved", Action: "allow_once"})
	}
	log.Printf("[ToolApproval] permission mode of %s: %s (%d waiting answered)", threadID, mode, len(waiting))
	d.emitMode(threadID, mode)
	return nil
}

// emitMode tells the other windows and phones; a client that does not know
// the frame leaves it.
func (d *Dispatcher) emitMode(threadID, mode string) {
	ev := jsonx.NewObject()
	ev.Set("type", "mode")
	ev.Set("threadId", threadID)
	ev.Set("mode", mode)
	d.emit(ev, nil)
}
