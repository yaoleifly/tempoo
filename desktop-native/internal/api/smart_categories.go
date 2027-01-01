package api

import (
	"context"
	"net/http"
)

// SmartCategory is one semantic bucket produced by the tool model (or renamed by the user).
type SmartCategory struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Icon        string `json:"icon"`
	Description string `json:"description,omitempty"`
	Order       int    `json:"order"`
}

// SmartAssignment maps one session (threadId or Herdr tabId) to a SmartCategory.
type SmartAssignment struct {
	CategoryID  string `json:"categoryId"`
	Fingerprint string `json:"fingerprint"`
	AssignedAt  int64  `json:"assignedAt"`
	Locked      bool   `json:"locked,omitempty"`
}

// SmartCategoriesState is the wire payload of GET/PUT /api/smart-categories
// and the /ws/threads smart_categories_updated event.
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

// SmartCategories fetches the current Alma Chat smart classification state.
func (c *Client) SmartCategories(ctx context.Context) (SmartCategoriesState, error) {
	var out SmartCategoriesState
	err := c.do(ctx, http.MethodGet, "/api/smart-categories", nil, &out)
	return out, err
}

// ClassifySmartCategories starts (or runs) Alma Chat smart classification.
// mode is "incremental" or "recluster".
func (c *Client) ClassifySmartCategories(ctx context.Context, mode, language string) (SmartCategoriesState, error) {
	body := map[string]any{"mode": mode}
	if language != "" {
		body["language"] = language
	}
	var out SmartCategoriesState
	err := c.do(ctx, http.MethodPost, "/api/smart-categories/classify", body, &out)
	return out, err
}

// AssignSmartCategory manually assigns threadID to categoryID (or unassigns when categoryID == "").
func (c *Client) AssignSmartCategory(ctx context.Context, threadID, categoryID string) (SmartCategoriesState, error) {
	body := map[string]any{
		"assign": map[string]any{
			"id":         threadID,
			"categoryId": categoryID,
		},
	}
	var out SmartCategoriesState
	err := c.do(ctx, http.MethodPut, "/api/smart-categories", body, &out)
	return out, err
}

// RenameSmartCategory renames a smart category.
func (c *Client) RenameSmartCategory(ctx context.Context, categoryID, name string) (SmartCategoriesState, error) {
	body := map[string]any{
		"rename": map[string]any{
			"id":   categoryID,
			"name": name,
		},
	}
	var out SmartCategoriesState
	err := c.do(ctx, http.MethodPut, "/api/smart-categories", body, &out)
	return out, err
}

// RemoveSmartCategory deletes a smart category and unassigns its members.
func (c *Client) RemoveSmartCategory(ctx context.Context, categoryID string) (SmartCategoriesState, error) {
	body := map[string]any{
		"remove": map[string]any{
			"id": categoryID,
		},
	}
	var out SmartCategoriesState
	err := c.do(ctx, http.MethodPut, "/api/smart-categories", body, &out)
	return out, err
}
