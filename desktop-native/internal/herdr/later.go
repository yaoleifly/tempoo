package herdr

import (
	"context"
	"fmt"
	"math"
	"strings"
)

func (s *Store) loadLater(ctx context.Context) {
	r, err := s.Backend.Get(ctx, "/api/herdr/later")
	if err == nil && r.OK {
		s.takeLater(r.JSON)
	}
}

func (s *Store) takeLater(v any) bool {
	raw, ok := jobj(v)["tabs"].(map[string]any)
	if !ok {
		return false
	}
	tabs := make(map[string]int64, len(raw))
	for tabID, val := range raw {
		tabID = strings.TrimSpace(tabID)
		if tabID == "" {
			continue
		}
		f, ok := val.(float64)
		if !ok || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
			continue
		}
		ms := int64(math.Round(f))
		if ms > 0 {
			tabs[tabID] = ms
		}
	}
	s.update(func(st *State) { st.Later = tabs })
	return true
}

func cloneLaterMap(src map[string]int64) map[string]int64 {
	out := make(map[string]int64, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// SetLater puts tabID off until untilMs (unix ms), or cancels Later when untilMs <= 0.
// Local state updates immediately and rolls back on failure.
func (s *Store) SetLater(ctx context.Context, tabID string, untilMs int64) error {
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		return nil
	}
	var prev map[string]int64
	s.update(func(st *State) {
		prev = st.Later
		next := cloneLaterMap(st.Later)
		if untilMs > 0 {
			next[tabID] = untilMs
			if _, ok := st.DoneTabs[tabID]; ok { // put off, so not done with
				done := cloneLaterMap(st.DoneTabs)
				delete(done, tabID)
				st.DoneTabs = done
			}
		} else {
			delete(next, tabID)
		}
		st.Later = next
	})
	body := map[string]any{"tab": tabID, "until": nil}
	if untilMs > 0 {
		body["until"] = untilMs
	}
	return s.putLater(ctx, body, prev)
}

// SetAllLater replaces the whole Later map (used when migrating local legacy entries).
func (s *Store) SetAllLater(ctx context.Context, tabs map[string]int64) error {
	var prev map[string]int64
	clean := make(map[string]int64, len(tabs))
	for k, v := range tabs {
		k = strings.TrimSpace(k)
		if k != "" && v > 0 {
			clean[k] = v
		}
	}
	s.update(func(st *State) {
		prev = st.Later
		st.Later = clean
	})
	return s.putLater(ctx, map[string]any{"tabs": clean}, prev)
}

func (s *Store) putLater(ctx context.Context, body map[string]any, prev map[string]int64) error {
	r, err := s.Backend.Put(ctx, "/api/herdr/later", body)
	if err == nil && r.OK && s.takeLater(r.JSON) {
		return nil
	}
	s.update(func(st *State) { st.Later = prev })
	s.loadLater(ctx)
	if s.State().DoneTabs != nil {
		s.loadDone(ctx)
	}
	if err != nil {
		return err
	}
	return &AgentError{fmt.Sprintf("The computer answered with HTTP %d.", r.Status)}
}
