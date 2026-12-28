package server

import (
	"context"
	"log"

	"github.com/yetone/alma/server-go/internal/bots"
)

// botModelToChat puts the model and effort a person just chose for a bot on
// the chat they have with it: its chat keeps a model of its own, from the
// day it was made, so the bot went on answering with the one before
// (Discord: aike888). A room asks the bot itself (botTurnModel).
func (s *Server) botModelToChat(ctx context.Context, before, after *bots.BotProfile) {
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	chat := str(after.DmThreadID)
	if after.IsDefault {
		if a := s.ensurePersonalAgentForBots(); a != nil {
			chat = a.MainThreadID(ctx)
		}
	}
	db := s.DB()
	if s.botThreads == nil || db == nil || chat == "" {
		return
	}
	modelOf := func(b *bots.BotProfile) string {
		if m := str(b.Model); m != "" {
			return qualifyBotModel(ctx, db, m)
		}
		return s.defaultModelForBots(ctx)
	}
	model := modelOf(after)
	if model == modelOf(before) {
		model = ""
	}
	effort := str(after.ReasoningEffort)
	if effort == str(before.ReasoningEffort) {
		effort = ""
	}
	if err := s.botThreads.SetModel(ctx, chat, model, effort); err != nil {
		log.Printf("[bots] %s: its chat stays on its model: %v", after.Slug, err)
	}
}
