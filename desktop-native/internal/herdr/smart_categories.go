package herdr

import (
	"context"
	"encoding/json"
	"strings"
)

// SmartCategory is one AI-generated (or user-renamed) category for Herdr sessions.
type SmartCategory struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Icon        string `json:"icon"`
	Description string `json:"description,omitempty"`
	Order       int    `json:"order"`
}

// SmartAssignment maps a Herdr tab ID to a SmartCategory.
type SmartAssignment struct {
	CategoryID  string `json:"categoryId"`
	Fingerprint string `json:"fingerprint"`
	AssignedAt  int64  `json:"assignedAt"`
	Locked      bool   `json:"locked,omitempty"`
}

// SmartCategoriesState is the wire payload of /api/herdr/smart-categories and
// the /ws/herdr {"type":"smart_categories","state":...} event.
type SmartCategoriesState struct {
	Version     int                        `json:"version"`
	Categories  []SmartCategory            `json:"categories"`
	Assignments map[string]SmartAssignment `json:"assignments"`
	UpdatedAt   int64                      `json:"updatedAt"`
	Model       string                     `json:"model,omitempty"`
	Running     bool                       `json:"running"`
	Error       string                     `json:"error,omitempty"`
	ErrorCode   string                     `json:"errorCode,omitempty"`
}

func cloneSmartCategoriesState(in *SmartCategoriesState) *SmartCategoriesState {
	if in == nil {
		return nil
	}
	cp := *in
	cp.Categories = append([]SmartCategory(nil), in.Categories...)
	cp.Assignments = make(map[string]SmartAssignment, len(in.Assignments))
	for k, v := range in.Assignments {
		cp.Assignments[k] = v
	}
	return &cp
}

func parseSmartCategoriesState(raw any) (*SmartCategoriesState, bool) {
	if raw == nil {
		return nil, false
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, false
	}
	var st SmartCategoriesState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, false
	}
	if st.Assignments == nil {
		st.Assignments = map[string]SmartAssignment{}
	}
	if st.Categories == nil {
		st.Categories = []SmartCategory{}
	}
	return &st, true
}

func (s *Store) takeSmartCategories(v any) bool {
	m := jobj(v)
	raw := any(m)
	if inner, ok := m["state"]; ok && inner != nil {
		raw = inner
	}
	st, ok := parseSmartCategoriesState(raw)
	if !ok {
		return false
	}
	s.update(func(cur *State) { cur.SmartCategories = st })
	return true
}

// LoadSmartCategories fetches GET /api/herdr/smart-categories from the host.
func (s *Store) LoadSmartCategories(ctx context.Context) error {
	r, err := s.Backend.Get(ctx, "/api/herdr/smart-categories")
	if err != nil {
		return err
	}
	if r.OK {
		s.takeSmartCategories(r.JSON)
		return nil
	}
	if err := archiveErr(r); err != nil {
		return err
	}
	return &AgentError{"Smart categories unavailable on this computer."}
}

// ClassifySmartCategories triggers POST /api/herdr/smart-categories/classify.
func (s *Store) ClassifySmartCategories(ctx context.Context, mode, language string) error {
	body := map[string]any{"mode": mode}
	if strings.TrimSpace(language) != "" {
		body["language"] = strings.TrimSpace(language)
	}
	r, err := s.Backend.Post(ctx, "/api/herdr/smart-categories/classify", body)
	if err != nil {
		return err
	}
	if r.OK {
		s.takeSmartCategories(r.JSON)
		return nil
	}
	if err := archiveErr(r); err != nil {
		return err
	}
	return &AgentError{"Couldn't start smart classification."}
}

// AssignSmartCategory manually assigns tabID to categoryID (or unassigns when categoryID == "").
func (s *Store) AssignSmartCategory(ctx context.Context, tabID, categoryID string) error {
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		return nil
	}
	body := map[string]any{
		"assign": map[string]any{
			"id":         tabID,
			"categoryId": strings.TrimSpace(categoryID),
		},
	}
	r, err := s.Backend.Put(ctx, "/api/herdr/smart-categories", body)
	if err != nil {
		return err
	}
	if r.OK {
		s.takeSmartCategories(r.JSON)
		return nil
	}
	if err := archiveErr(r); err != nil {
		return err
	}
	return &AgentError{"Couldn't move chat to category."}
}

// RenameSmartCategory renames a Herdr smart category on the host.
func (s *Store) RenameSmartCategory(ctx context.Context, categoryID, name string) error {
	body := map[string]any{
		"rename": map[string]any{
			"id":   strings.TrimSpace(categoryID),
			"name": strings.TrimSpace(name),
		},
	}
	r, err := s.Backend.Put(ctx, "/api/herdr/smart-categories", body)
	if err != nil {
		return err
	}
	if r.OK {
		s.takeSmartCategories(r.JSON)
		return nil
	}
	if err := archiveErr(r); err != nil {
		return err
	}
	return &AgentError{"Couldn't rename category."}
}

// RemoveSmartCategory deletes a Herdr smart category on the host.
func (s *Store) RemoveSmartCategory(ctx context.Context, categoryID string) error {
	body := map[string]any{
		"remove": map[string]any{
			"id": strings.TrimSpace(categoryID),
		},
	}
	r, err := s.Backend.Put(ctx, "/api/herdr/smart-categories", body)
	if err != nil {
		return err
	}
	if r.OK {
		s.takeSmartCategories(r.JSON)
		return nil
	}
	if err := archiveErr(r); err != nil {
		return err
	}
	return &AgentError{"Couldn't remove category."}
}
