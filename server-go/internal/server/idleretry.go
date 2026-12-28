package server

import (
	"context"
	"log"

	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

// idleRetry is turns.Runner.LocalRetry (G25): the next attempt of a
// Node-less turn the retry shell retries, Node's prepareTurnRequest again on
// the same send (the analyses, the prompt, the tools and the turn_run, on
// the thread's history as it is now), going on from st. prepareTurn's half
// (the user row, the workspace, the generating mark) ran once, at the send.
func (s *Server) idleRetry(ctx context.Context, threadID string, st nodebridge.TurnRetryState) (*nodebridge.TurnPrepareResponse, string) {
	s.entered.retake(threadID, st)
	s.savedUsers.retake(threadID)
	e, ok := s.entered.take(threadID)
	if !ok {
		return nil, "no entered send to retry"
	}
	if st.Model != "" {
		e.Model = st.Model // turns/fallback.go: the send's model failed for good
	}
	s.openDB()
	db := s.DB()
	if db == nil {
		return nil, "no database"
	}
	if !e.Sourced() && turnprep.PickerlessSend(e.ToolKeys, e.EnabledMCP) {
		var res, why string
		if e.ToolKeys, e.EnabledMCP, res, why = s.idleToolSelection(ctx, db, threadID, e.ToolKeys, e.EnabledMCP); why != "" {
			return nil, why
		}
		log.Printf("[GoIdle] thread %s: pickerless send read as %s", threadID, res)
	}
	p, drop, why := s.idleRequest(ctx, db, threadID, e)
	if why != "" {
		if drop != nil {
			drop()
		}
		return nil, why
	}
	return p, ""
}
