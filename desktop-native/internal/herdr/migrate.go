package herdr

// Moving chats between the herdr TUI and Herdr Core, all at once or one by
// one (server-go/internal/herdr/migration.go).
// The host's Alma does the moving and says how it goes on /ws/herdr:
// {"type":"migrate"} for where it stands, {"type":"moved"} for each chat
// that moved, with its old ids and new ones. Here the pins and mutes move
// with it, before the old tab closes, so a pinned chat stays pinned.

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// MigrateSkipped is a chat that stayed where it was, and why: "busy" (at
// work, waiting on the user, or running background work), "running" (a
// shell running a program), "unsupported" (an agent that can't open its
// session again), "account" (on a login only Herdr Core can open) or
// "failed".
type MigrateSkipped struct {
	PaneID  string
	Title   string
	Reason  string
	Message string
}

// Migration is where moving into Herdr Core stands on a host. Known is
// false against an Alma that can't move chats.
type Migration struct {
	Known bool
	// Legacy is how many chats the old herdr holds.
	Legacy int
	// Core is "running", or Herdr Core's setup phase (SetupPhase).
	Core string
	// Started: a move ran or runs since the host's Alma started.
	Started  bool
	Running  bool
	Total    int
	Done     int
	Moved    int
	Current  string
	Skipped  []MigrateSkipped
	Error    string
	Finished bool
	// Auto: the user asked, so the host moves each chat once it settles.
	Auto bool
	// Stuck: chats that won't move by themselves, and why.
	Stuck []MigrateSkipped
	// OnCore is how many Herdr Core chats can go back into the herdr TUI; 0
	// while the TUI is closed, and from an Alma that can't move them all.
	OnCore int
	// Stay: the user keeps chats in the herdr TUI, so nothing offers to
	// move them.
	Stay bool
	// Back is the last move of everything back into the herdr TUI.
	Back MoveBack
}

// MoveBack is how a move back into the herdr TUI goes.
type MoveBack struct {
	Started  bool // one ran or runs since the host's Alma started
	Running  bool
	Total    int
	Done     int
	Moved    int
	Current  string
	Skipped  []MigrateSkipped
	Error    string
	Finished bool
}

// Busy: chats are on their way, either way.
func (m Migration) Busy() bool { return m.Running || m.Back.Running }

// CanReturn: there are chats that can move back into the herdr TUI.
func (m Migration) CanReturn() bool { return m.Known && !m.Busy() && m.OnCore > 0 }

// CanStart: there is something to move and Herdr Core can run here.
func (m Migration) CanStart() bool {
	return m.Known && !m.Busy() && m.Legacy > 0 && m.Core != "" && m.Core != string(SetupUnsupported)
}

// Waiting is how many chats will still move by themselves.
func (m Migration) Waiting() int {
	if !m.Auto {
		return 0
	}
	return max(m.Legacy-len(m.Stuck), 0)
}

func parseMigration(j map[string]any) Migration {
	m := Migration{Known: true}
	n, _ := jnum(j, "legacy")
	m.Legacy = n
	m.Core, _ = j["core"].(string)
	m.Auto = j["auto"] == true
	m.Stuck = parseSkipped(j["stuck"])
	m.OnCore, _ = jnum(j, "on_core")
	m.Stay = j["stay"] == true
	if b, ok := j["back"].(map[string]any); ok {
		m.Back.Started = true
		m.Back.Running = b["running"] == true
		m.Back.Total, _ = jnum(b, "total")
		m.Back.Done, _ = jnum(b, "done")
		m.Back.Moved, _ = jnum(b, "moved")
		m.Back.Current, _ = b["current"].(string)
		m.Back.Error, _ = b["error"].(string)
		_, m.Back.Finished = b["finished_at"].(float64)
		m.Back.Skipped = parseSkipped(b["skipped"])
	}
	if st, ok := j["state"].(map[string]any); ok {
		m.Started = true
		m.Running = st["running"] == true
		m.Total, _ = jnum(st, "total")
		m.Done, _ = jnum(st, "done")
		m.Moved, _ = jnum(st, "moved")
		m.Current, _ = st["current"].(string)
		m.Error, _ = st["error"].(string)
		_, m.Finished = st["finished_at"].(float64)
		m.Skipped = parseSkipped(st["skipped"])
	}
	return m
}

func parseSkipped(v any) []MigrateSkipped {
	l, _ := v.([]any)
	var out []MigrateSkipped
	for _, x := range l {
		o, _ := x.(map[string]any)
		if o == nil {
			continue
		}
		s := MigrateSkipped{}
		s.PaneID, _ = o["pane_id"].(string)
		s.Title, _ = o["title"].(string)
		s.Reason, _ = o["reason"].(string)
		s.Message, _ = o["message"].(string)
		out = append(out, s)
	}
	return out
}

// Moved is a chat that moved into Herdr Core.
type Moved struct {
	FromPane, FromTab, FromWorkspace string
	ToPane, ToTab, ToWorkspace       string
}

func parseMoved(j map[string]any) (Moved, bool) {
	o, _ := j["moved"].(map[string]any)
	if o == nil {
		return Moved{}, false
	}
	var m Moved
	m.FromPane, _ = o["from_pane"].(string)
	m.FromTab, _ = o["from_tab"].(string)
	m.FromWorkspace, _ = o["from_workspace"].(string)
	m.ToPane, _ = o["to_pane"].(string)
	m.ToTab, _ = o["to_tab"].(string)
	m.ToWorkspace, _ = o["to_workspace"].(string)
	return m, m.FromPane != "" && m.ToPane != ""
}

// MovedTo is the pane a chat moved to, or "".
func (st State) MovedTo(pane string) string {
	seen := map[string]bool{}
	to := st.Moves[pane]
	// A chat moved twice ends where it ended.
	for to != "" && st.Moves[to] != "" && !seen[to] {
		seen[to] = true
		to = st.Moves[to]
	}
	return to
}

// takeMoved notes a move and moves the chat's pin and mutes after it:
// the new tab takes the old one's place among the pins.
func (s *Store) takeMoved(m Moved) {
	var pins, wsPins []string
	repin, repinWs := false, false
	var movedGroup *ThreadGroup
	var movedLater, movedDone int64
	muteTab, muteWs := false, false
	s.update(func(st *State) {
		next := make(map[string]string, len(st.Moves)+1)
		for k, v := range st.Moves {
			next[k] = v
		}
		next[m.FromPane] = m.ToPane
		st.Moves = next
		if m.ToWorkspace != "" {
			for _, id := range st.PinnedWorkspaces {
				if id == m.FromWorkspace {
					id, repinWs = m.ToWorkspace, true
				}
				if !contains(wsPins, id) {
					wsPins = append(wsPins, id)
				}
			}
			if repinWs {
				st.PinnedWorkspaces = wsPins
			}
		}
		if m.ToTab == "" {
			return
		}
		for _, id := range st.Pins {
			if id == m.FromTab {
				id, repin = m.ToTab, true
			}
			if !contains(pins, id) {
				pins = append(pins, id)
			}
		}
		if repin {
			st.Pins = pins
		}
		if g, ok := st.Groups[m.FromTab]; ok && m.FromTab != m.ToTab {
			gCopy := g
			movedGroup = &gCopy
			ng := cloneGroupsMap(st.Groups)
			delete(ng, m.FromTab)
			ng[m.ToTab] = g
			st.Groups = ng
		}
		if u, ok := st.Later[m.FromTab]; ok && u > 0 && m.FromTab != m.ToTab {
			movedLater = u
			nl := cloneLaterMap(st.Later)
			delete(nl, m.FromTab)
			nl[m.ToTab] = u
			st.Later = nl
		}
		if at := st.DoneTabs[m.FromTab]; at > 0 && m.FromTab != m.ToTab {
			movedDone = at
			nd := cloneLaterMap(st.DoneTabs)
			delete(nd, m.FromTab)
			nd[m.ToTab] = at
			st.DoneTabs = nd
		}
		muteTab = st.MutedTabs[m.FromTab] && !st.MutedTabs[m.ToTab]
		muteWs = m.ToWorkspace != "" && st.Muted[m.FromWorkspace] && !st.Muted[m.ToWorkspace]
	})
	if !repin && !repinWs && movedGroup == nil && movedLater == 0 && movedDone == 0 && !muteTab && !muteWs {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if repin {
			_ = s.SetPins(ctx, pins)
		}
		if repinWs {
			_ = s.SetPinnedWorkspaces(ctx, wsPins)
		}
		if movedGroup != nil {
			_ = s.SetTabGroup(ctx, m.ToTab, movedGroup)
			_ = s.SetTabGroup(ctx, m.FromTab, nil)
		}
		if movedLater > 0 {
			_ = s.SetLater(ctx, m.ToTab, movedLater)
			_ = s.SetLater(ctx, m.FromTab, 0)
		}
		if movedDone > 0 {
			_ = s.SetDone(ctx, m.ToTab, movedDone, true)
			_ = s.SetDone(ctx, m.FromTab, 0, false)
		}
		if muteTab {
			_ = s.setMuted(ctx, map[string]any{"tab": m.ToTab, "muted": true})
		}
		if muteWs {
			_ = s.setMuted(ctx, map[string]any{"workspace": m.ToWorkspace, "muted": true})
		}
	}()
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// Migrate has the host's Alma move the old herdr's chats into Herdr Core,
// installing or starting Herdr Core first. It returns once the move has
// begun; /ws/herdr says how it goes.
func (s *Store) Migrate(ctx context.Context) error {
	s.update(func(st *State) {
		m := st.Migration
		m.Started, m.Running, m.Done, m.Moved, m.Total, m.Skipped, m.Error, m.Finished = true, true, 0, 0, m.Legacy, nil, "", false
		m.Back, m.Stay = MoveBack{}, false
		st.Migration = m
	})
	r, err := s.Backend.Post(ctx, "/api/herdr/migrate", map[string]any{})
	if err == nil && r.OK {
		if j := jobj(r.JSON); j["type"] == "migrate" {
			s.update(func(st *State) { st.Migration = parseMigration(j) })
		}
		return nil
	}
	msg := moveErr(r, err)
	s.update(func(st *State) {
		m := st.Migration
		m.Running, m.Error, m.Finished = false, msg, true
		st.Migration = m
	})
	return &AgentError{msg}
}

// moveErr is why the host's Alma didn't start a move, in its words.
func moveErr(r Response, err error) string {
	msg := ""
	if err != nil {
		msg = err.Error()
	} else if e := jobj(jobj(r.JSON)["error"]); e != nil {
		msg, _ = e["message"].(string)
	}
	if msg == "" {
		msg = fmt.Sprintf("The computer answered with HTTP %d.", r.Status)
	}
	return msg
}

// AllToTui has the host's Alma move every chat on Herdr Core back into the
// herdr TUI, and leave them there. It returns once the move has begun;
// /ws/herdr says how it goes.
func (s *Store) AllToTui(ctx context.Context) error {
	s.update(func(st *State) {
		m := st.Migration
		m.Started, m.Finished, m.Auto, m.Stuck, m.Stay = false, false, false, nil, true
		m.Back = MoveBack{Started: true, Running: true, Total: m.OnCore}
		st.Migration = m
	})
	r, err := s.Backend.Post(ctx, "/api/herdr/move-to-tui", map[string]any{"all": true})
	if err == nil && r.OK {
		if j := jobj(r.JSON); j["type"] == "migrate" {
			s.update(func(st *State) { st.Migration = parseMigration(j) })
		}
		return nil
	}
	msg := moveErr(r, err)
	s.update(func(st *State) {
		m := st.Migration
		m.Back.Running, m.Back.Error, m.Back.Finished = false, msg, true
		st.Migration = m
	})
	return &AgentError{msg}
}

// MoveToTui has the host's Alma move Herdr Core chats back into the herdr
// TUI, each agent reopening its conversation there (POST
// /api/herdr/move-to-tui). It answers how many moved and the ones that
// stayed; /ws/herdr says where each went.
func (s *Store) MoveToTui(ctx context.Context, paneIDs []string) (int, []MigrateSkipped, error) {
	r, err := s.Backend.Post(ctx, "/api/herdr/move-to-tui", map[string]any{"pane_ids": paneIDs})
	if err != nil {
		return 0, nil, err
	}
	if r.Status == 404 && jobj(jobj(r.JSON)["error"]) == nil {
		return 0, nil, &AgentError{"Update Alma on that computer to move chats to the herdr TUI."}
	}
	if err := archiveErr(r); err != nil {
		return 0, nil, err
	}
	s.Kick()
	j := jobj(r.JSON)
	n, _ := j["moved"].(float64)
	return int(n), parseSkipped(j["skipped"]), nil
}

// CanMoveToTui is whether a chat in pane can move back into the herdr TUI:
// it is on Herdr Core and the herdr TUI runs beside it. The host's Alma
// says so with OnCore; an older one is taken at the TUI's workspaces in the
// snapshot, of which it has none once every chat has left it.
func CanMoveToTui(st State, pane string) bool {
	if !strings.HasPrefix(pane, "hc:") {
		return false
	}
	if st.Migration.OnCore > 0 {
		return true
	}
	for _, w := range st.Snapshot.Workspaces {
		if !strings.HasPrefix(w.ID, "hc:") {
			return true
		}
	}
	return false
}
