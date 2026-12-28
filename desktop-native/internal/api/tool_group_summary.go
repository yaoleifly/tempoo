package api

import (
	"context"
	"net/http"
)

// ToolGroupSummaryText is a persisted, localized one-line summary of a
// collapsed run of thinking and tool calls.
type ToolGroupSummaryText struct {
	En string `json:"en"`
	Zh string `json:"zh"`
	Ja string `json:"ja"`
	Ru string `json:"ru,omitempty"`
	Ko string `json:"ko,omitempty"`
}

// ToolGroupSummarySegment identifies one settled ActivitySegment for batch lookup.
type ToolGroupSummarySegment struct {
	SegmentKey  string   `json:"segmentKey"`
	MessageID   string   `json:"messageId"`
	ToolCallIDs []string `json:"toolCallIds"`
}

// ToolGroupSummaryBatchResponse is POST /api/tool-group-summary/batch's answer.
type ToolGroupSummaryBatchResponse struct {
	Summaries map[string]ToolGroupSummaryText `json:"summaries"`
	Pending   []string                        `json:"pending"`
}

// ToolGroupSummariesBatch reads persisted summaries for segments and optionally
// enqueues background generation for cache misses without blocking.
func (c *Client) ToolGroupSummariesBatch(ctx context.Context, threadID string, segments []ToolGroupSummarySegment, generate bool) (*ToolGroupSummaryBatchResponse, error) {
	body := map[string]any{
		"threadId": threadID,
		"generate": generate,
		"segments": segments,
	}
	var out ToolGroupSummaryBatchResponse
	if err := c.do(ctx, http.MethodPost, "/api/tool-group-summary/batch", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
