package server

import (
	"context"
	"database/sql"
	"log"
	"slices"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

// fallbackModels is settings.chat.fallbackModels: the models a turn moves
// on to when its own fails for good, in order (provider:model).
func fallbackModels(st *jsonx.Object) []string {
	if st == nil {
		return nil
	}
	chat, _ := jsonx.AsObject(st.Val("chat"))
	if chat == nil {
		return nil
	}
	list, _ := chat.Val("fallbackModels").([]any)
	var out []string
	for _, v := range list {
		if m, _ := v.(string); jsonx.TrimJS(m) != "" && !slices.Contains(out, jsonx.TrimJS(m)) {
			out = append(out, jsonx.TrimJS(m))
		}
	}
	return out
}

// pickFallback is the first of list that is not tried yet, still enabled,
// allowed in the thread's project (allowed empty: any) and one Go runs.
func pickFallback(list, tried, enabled, allowed []string) string {
	for _, m := range list {
		if _, _, ok := turnprep.SplitModel(m); !ok || slices.Contains(tried, m) || !slices.Contains(enabled, m) {
			continue
		}
		if len(allowed) > 0 && !slices.Contains(allowed, m) {
			continue
		}
		return m
	}
	return ""
}

// nextFallbackModel is turns.Runner.NextModel.
func (s *Server) nextFallbackModel(ctx context.Context, threadID string, tried []string) string {
	if s.Settings == nil {
		return ""
	}
	st, err := s.Settings.Stored(ctx)
	if err != nil {
		return ""
	}
	list := fallbackModels(st)
	if len(list) == 0 {
		return ""
	}
	s.openDB()
	db := s.DB()
	if db == nil {
		return ""
	}
	enabled, allowed, why := s.fallbackScope(ctx, db, threadID)
	if why != "" {
		log.Printf("[Fallback] thread %s: no fallback model: %s", threadID, why)
		return ""
	}
	return pickFallback(list, tried, enabled, allowed)
}

// fallbackScope is what a fallback of threadID may be: the enabled models
// and its project's model boundary.
func (s *Server) fallbackScope(ctx context.Context, db *sql.DB, threadID string) (enabled, allowed []string, why string) {
	if enabled, why = enabledModelStrings(ctx, db); why != "" {
		return nil, nil, why
	}
	if s.Workspaces != nil {
		var err error
		if _, allowed, err = s.Workspaces.ModelsBoundary(ctx, threadID); err != nil {
			return nil, nil, "model boundary: " + err.Error()
		}
	}
	return enabled, allowed, ""
}
