package herdr

import (
	"context"
	"math"
	"strings"
)

// The chats the user is done with (GET/PUT /api/herdr/done), beside Later.
// The host decides when one comes back: as soon as anything happens in it.
// Not StatusDone, an agent that finished and wasn't looked at yet.

func (s *Store) loadDone(ctx context.Context) {
	r, err := s.Backend.Get(ctx, "/api/herdr/done")
	if err == nil && r.OK {
		s.takeDone(r.JSON)
	}
}

func (s *Store) takeDone(v any) bool {
	raw, ok := jobj(v)["tabs"].(map[string]any)
	if !ok {
		return false
	}
	tabs := make(map[string]int64, len(raw))
	for tab, val := range raw {
		f, ok := val.(float64)
		if tab = strings.TrimSpace(tab); tab == "" || !ok || math.IsNaN(f) || math.IsInf(f, 0) || f < 1 {
			continue
		}
		tabs[tab] = int64(f)
	}
	s.update(func(st *State) { st.DoneTabs = tabs })
	return true
}

// SetDone marks tabID Done (at: when, unix ms; now is the moment it is
// shown with until the host answers with its own), or takes it out with
// at <= 0. again is an earlier mark put back, which keeps its time.
// The list changes at once, and back if the host refuses.
func (s *Store) SetDone(ctx context.Context, tabID string, at int64, again bool) error {
	if tabID = strings.TrimSpace(tabID); tabID == "" {
		return nil
	}
	s.update(func(st *State) {
		next := cloneLaterMap(st.DoneTabs)
		delete(next, tabID)
		if at > 0 {
			next[tabID] = at
			if _, ok := st.Later[tabID]; ok { // done with is not for later
				later := cloneLaterMap(st.Later)
				delete(later, tabID)
				st.Later = later
			}
		}
		st.DoneTabs = next
	})
	body := map[string]any{"tab": tabID, "done": at > 0}
	if at > 0 && again {
		body["done"] = at
	}
	r, err := s.Backend.Put(ctx, "/api/herdr/done", body)
	if err == nil && r.OK && s.takeDone(r.JSON) {
		return nil
	}
	s.loadDone(ctx)
	s.loadLater(ctx)
	if err != nil {
		return err
	}
	if err := archiveErr(r); err != nil {
		return err
	}
	return &AgentError{"The computer gave no answer."}
}
