package herdr

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// ThreadGroup is one collapsible sidebar group shared by tabs with the same ID.
type ThreadGroup struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

var threadGroupIDRe = lazyre.New(`^[a-zA-Z0-9_-]{1,64}$`)

// NewThreadGroupID returns a fresh group id ("grp_<8hex>").
func NewThreadGroupID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "grp_" + hex.EncodeToString(b[:])
}

// CleanThreadGroupName strips control chars, trims, and caps at 80 runes.
func CleanThreadGroupName(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if !unicode.IsControl(r) {
			b.WriteRune(r)
		}
	}
	s := strings.TrimSpace(b.String())
	if utf8.RuneCountInString(s) > 80 {
		n := 0
		for i := range s {
			if n == 80 {
				s = strings.TrimSpace(s[:i])
				break
			}
			n++
		}
	}
	return s
}

// CleanThreadGroup validates and normalizes a ThreadGroup.
func CleanThreadGroup(id, name string) (ThreadGroup, bool) {
	id = strings.TrimSpace(id)
	if !threadGroupIDRe.MatchString(id) {
		return ThreadGroup{}, false
	}
	name = CleanThreadGroupName(name)
	if name == "" {
		return ThreadGroup{}, false
	}
	return ThreadGroup{ID: id, Name: name}, true
}

func (s *Store) loadGroups(ctx context.Context) {
	r, err := s.Backend.Get(ctx, "/api/herdr/groups")
	if err == nil && r.OK {
		s.takeGroups(r.JSON)
	}
}

func (s *Store) takeGroups(v any) bool {
	raw, ok := jobj(v)["groups"].(map[string]any)
	if !ok {
		return false
	}
	groups := make(map[string]ThreadGroup, len(raw))
	for tabID, val := range raw {
		tabID = strings.TrimSpace(tabID)
		if tabID == "" {
			continue
		}
		o := jobj(val)
		id, _ := o["id"].(string)
		name, _ := o["name"].(string)
		if g, valid := CleanThreadGroup(id, name); valid {
			groups[tabID] = g
		}
	}
	s.update(func(st *State) { st.Groups = groups })
	return true
}

func cloneGroupsMap(src map[string]ThreadGroup) map[string]ThreadGroup {
	out := make(map[string]ThreadGroup, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// SetTabGroup assigns tabID to g, or removes it from its group when g == nil.
func (s *Store) SetTabGroup(ctx context.Context, tabID string, g *ThreadGroup) error {
	var body map[string]any
	if g != nil {
		clean, ok := CleanThreadGroup(g.ID, g.Name)
		if !ok {
			return &AgentError{"Invalid thread group."}
		}
		s.update(func(st *State) {
			next := cloneGroupsMap(st.Groups)
			next[tabID] = clean
			st.Groups = next
		})
		body = map[string]any{"tab": tabID, "group": map[string]any{"id": clean.ID, "name": clean.Name}}
	} else {
		s.update(func(st *State) {
			if st.Groups == nil {
				return
			}
			next := cloneGroupsMap(st.Groups)
			delete(next, tabID)
			st.Groups = next
		})
		body = map[string]any{"tab": tabID, "group": nil}
	}
	return s.putGroups(ctx, body)
}

// SetPaneGroup assigns the tab owning paneID to g (or ungroups it when g == nil).
// Used right after launching a new tab before the snapshot has caught up.
func (s *Store) SetPaneGroup(ctx context.Context, paneID string, g *ThreadGroup) error {
	var body map[string]any
	if g != nil {
		clean, ok := CleanThreadGroup(g.ID, g.Name)
		if !ok {
			return &AgentError{"Invalid thread group."}
		}
		body = map[string]any{"pane": paneID, "group": map[string]any{"id": clean.ID, "name": clean.Name}}
	} else {
		body = map[string]any{"pane": paneID, "group": nil}
	}
	return s.putGroups(ctx, body)
}

// SetTabsGroup assigns multiple tabs to g (or clears their groups when g == nil).
func (s *Store) SetTabsGroup(ctx context.Context, tabIDs []string, g *ThreadGroup) error {
	var body map[string]any
	if g != nil {
		clean, ok := CleanThreadGroup(g.ID, g.Name)
		if !ok {
			return &AgentError{"Invalid thread group."}
		}
		s.update(func(st *State) {
			next := cloneGroupsMap(st.Groups)
			for _, id := range tabIDs {
				if id != "" {
					next[id] = clean
				}
			}
			st.Groups = next
		})
		body = map[string]any{"tabs": tabIDs, "group": map[string]any{"id": clean.ID, "name": clean.Name}}
	} else {
		s.update(func(st *State) {
			if st.Groups == nil {
				return
			}
			next := cloneGroupsMap(st.Groups)
			for _, id := range tabIDs {
				delete(next, id)
			}
			st.Groups = next
		})
		body = map[string]any{"tabs": tabIDs, "group": nil}
	}
	return s.putGroups(ctx, body)
}

// RenameGroup updates the display name of every tab belonging to groupID.
func (s *Store) RenameGroup(ctx context.Context, groupID, name string) error {
	clean, ok := CleanThreadGroup(groupID, name)
	if !ok {
		return &AgentError{"Invalid thread group name."}
	}
	s.update(func(st *State) {
		if st.Groups == nil {
			return
		}
		next := cloneGroupsMap(st.Groups)
		for tabID, g := range next {
			if g.ID == clean.ID {
				next[tabID] = clean
			}
		}
		st.Groups = next
	})
	return s.putGroups(ctx, map[string]any{"rename": map[string]any{"id": clean.ID, "name": clean.Name}})
}

// DissolveGroup ungroups every tab belonging to groupID.
func (s *Store) DissolveGroup(ctx context.Context, groupID string) error {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return nil
	}
	s.update(func(st *State) {
		if st.Groups == nil {
			return
		}
		next := cloneGroupsMap(st.Groups)
		for tabID, g := range next {
			if g.ID == groupID {
				delete(next, tabID)
			}
		}
		st.Groups = next
	})
	return s.putGroups(ctx, map[string]any{"dissolve": groupID})
}

func (s *Store) putGroups(ctx context.Context, body map[string]any) error {
	r, err := s.Backend.Put(ctx, "/api/herdr/groups", body)
	if err == nil && r.OK && s.takeGroups(r.JSON) {
		return nil
	}
	s.loadGroups(ctx)
	if err != nil {
		return err
	}
	return &AgentError{fmt.Sprintf("The computer answered with HTTP %d.", r.Status)}
}
