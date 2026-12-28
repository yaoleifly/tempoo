package app

// The side chats' records are shared with the phones: what a side chat is
// beside, how many of its messages are the copied history, and whether it
// may run commands are kept on the server as metadata.side (package sidechat
// in server-go), and here beside what is this desktop's own, its tabs.
//
//   - A thread row that carries the mark becomes a record here, so a side
//     chat asked on a phone opens as one (ux34Adopt);
//   - One beside an agent's session has no row in any list: the dock asks
//     for its parent's when it comes on screen (ux34Refresh);
//   - A change made here is written there (ux34Put), and the records from
//     before the mark are, once (ux34ShareOld).

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// ux34AskAgain is how soon the dock may ask again for the same parent's.
const ux34AskAgain = 5 * time.Second

// ux34Sync is what is on its way to and from the server.
type ux34Sync struct {
	putting map[string]bool      // a record being written
	again   map[string]bool      // it changed while it was
	wrote   map[string]time.Time // when it last changed here
	old     *api.Client          // the server the old records were offered to
	client  *api.Client          // the server asked, and what for
	parent  string
	open    bool
	at      time.Time
}

// ux34Record is metadata.side.
type ux34Record struct {
	Parent string `json:"parent"`
	Base   int    `json:"base"`
	Run    bool   `json:"run"`
}

// ux34RecordOf reads a thread's mark, nil for a thread without one.
func ux34RecordOf(metadata json.RawMessage) *ux34Record {
	if !bytes.Contains(metadata, []byte(`"side":`)) {
		return nil
	}
	var m struct {
		Side *ux34Record `json:"side"`
	}
	if json.Unmarshal(metadata, &m) != nil || m.Side == nil || m.Side.Parent == "" {
		return nil
	}
	return m.Side
}

func ux34Same(sd *ux34Side, r *ux34Record) bool {
	return r != nil && sd.Parent == r.Parent && sd.Base == r.Base && sd.Run == r.Run
}

// ux34Adopt takes the marks of rows asked for at asked.
func (a *App) ux34Adopt(rows []api.Thread, asked time.Time) {
	for i := range rows {
		a.ux34AdoptRow(&rows[i], asked)
	}
}

func (a *App) ux34AdoptRow(t *api.Thread, asked time.Time) {
	if r := ux34RecordOf(t.Metadata); r != nil && r.Parent != t.ID {
		var m struct {
			SideChat *ux34Agent `json:"sideChat"`
		}
		if ux34IsAgentParent(r.Parent) {
			_ = json.Unmarshal(t.Metadata, &m)
		}
		a.ux34AdoptRecord(t.ID, r, m.SideChat, "", 0, asked)
	}
}

// ux34AdoptRecord makes the server's record of a side chat this desktop's. A
// change made here that the answer may not know of yet stays.
func (a *App) ux34AdoptRecord(id string, r *ux34Record, ref *ux34Agent, title string, at int64, asked time.Time) {
	if a.goneThreads[id] {
		return
	}
	sd := ux34Of(id)
	if sd != nil {
		sync := &a.ux34S().sync
		if ux34Same(sd, r) || sync.putting[id] || !sync.wrote[id].Before(asked) || !sd.Shared {
			return
		}
		sd.Base, sd.Run = r.Base, r.Run
		if sd.Parent != r.Parent {
			a.ux34CloseTab(sd.Parent, id)
			sd.Parent = r.Parent
			if sd.Agent != nil {
				ref := *sd.Agent
				ref.Session = strings.TrimPrefix(r.Parent, ux34AgentPrefix+ref.Host+":")
				sd.Agent = &ref
			}
		}
		ux34Save()
		return
	}
	sd = &ux34Side{Parent: r.Parent, Base: r.Base, Run: r.Run, Title: title, At: at, Shared: true}
	if ux34IsAgentParent(r.Parent) {
		if ref == nil || ref.Host == "" {
			return
		}
		// The record goes with a session that moved; the mark may not have.
		ref.Session = strings.TrimPrefix(r.Parent, ux34AgentPrefix+ref.Host+":")
		ref.Away = ref.Away || ref.Host != herdr.LocalHostID
		sd.Agent = ref
	}
	ux34Load()[id] = sd
	ux34Save()
}

// ux34Put writes the record of the side chat at id to the server.
func (a *App) ux34Put(id string) {
	sd, c := ux34Of(id), a.client
	if sd == nil {
		return
	}
	sync := &a.ux34S().sync
	if sync.putting == nil {
		sync.putting, sync.again, sync.wrote = map[string]bool{}, map[string]bool{}, map[string]time.Time{}
	}
	sync.wrote[id] = time.Now()
	if sd.Shared {
		sd.Shared = false
		ux34Save()
	}
	if c == nil {
		return
	}
	if sync.putting[id] {
		sync.again[id] = true
		return
	}
	sync.putting[id] = true
	r := ux34Record{Parent: sd.Parent, Base: sd.Base, Run: sd.Run}
	meta := map[string]any{"side": r}
	if sd.Agent != nil {
		meta["sideChat"] = sd.Agent
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 20*time.Second)
		defer cancel()
		t, err := c.UpdateThread(ctx, id, map[string]any{"skipUpdatedAt": true, "metadata": meta})
		a.update(func() {
			delete(sync.putting, id)
			if sync.again[id] {
				delete(sync.again, id)
				a.ux34Put(id)
				return
			}
			// What did not arrive goes with the old ones at the next start.
			if now := ux34Of(id); now != nil && err == nil && ux34Same(now, &r) {
				now.Shared = true
				ux34Save()
				// The row kept here still said the old, and a merge of it
				// (a rename) would bring that back.
				if row := a.threadByID(id); row != nil && a.client == c && len(t.Metadata) > 0 {
					row.Metadata = t.Metadata
				}
			}
		})
	}()
}

// ux34ShareOld gives c the records it does not have: side chats from before
// the mark, and changes that did not reach it. Once a connection.
func (a *App) ux34ShareOld(c *api.Client) {
	sync := &a.ux34S().sync
	if sync.old == c {
		return
	}
	sync.old = c
	var ids []string
	for id, sd := range ux34Load() {
		if sd != nil && !sd.Shared && sd.Parent != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	sort.Strings(ids)
	go func() {
		// Deleted ones, and another computer's, are not asked to change.
		for len(ids) > 0 {
			n := min(len(ids), 100)
			some := ids[:n]
			ids = ids[n:]
			rows, err := c.ThreadsByID(a.ctxOrBg(), some)
			if err != nil {
				return
			}
			a.update(func() {
				for i := range rows {
					sd := ux34Of(rows[i].ID)
					if sd == nil || sd.Shared || a.client != c {
						continue
					}
					if ux34Same(sd, ux34RecordOf(rows[i].Metadata)) {
						sd.Shared = true
						ux34Save()
						continue
					}
					a.ux34Put(rows[i].ID)
				}
			})
		}
	}()
}

// ux34Refresh asks the server for parentID's side chats when they come on
// screen: one asked on a phone is among the closed ones, a click away.
func (a *App) ux34Refresh(parentID string) {
	st := a.ux34S()
	sync := &st.sync
	c := a.client
	if c == nil || parentID == "" {
		return
	}
	opened := st.historyOpen && !sync.open
	sync.open = st.historyOpen
	if sync.client == c && sync.parent == parentID && (!opened || time.Since(sync.at) < ux34AskAgain) {
		return
	}
	asked := time.Now()
	sync.client, sync.parent, sync.at = c, parentID, asked
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 20*time.Second)
		defer cancel()
		rows, err := c.SideChats(ctx, parentID)
		if err != nil {
			return // an older server, or not now: what is kept here is shown
		}
		a.update(func() {
			if a.client != c {
				return
			}
			for _, r := range rows {
				var ref *ux34Agent
				if len(r.SideChat) > 0 {
					_ = json.Unmarshal(r.SideChat, &ref)
				}
				at := int64(0)
				if w, err := time.Parse(time.RFC3339, r.UpdatedAt); err == nil {
					at = w.UnixMilli()
				}
				a.ux34AdoptRecord(r.ID, &ux34Record{Parent: parentID, Base: r.Base, Run: r.Run}, ref, r.Title, at, asked)
			}
		})
	}()
}
