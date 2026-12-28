package server

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/bots"
)

// A proactive bot checks in the way the personal agent does: a routine of
// its own that wakes it in its DM a few times a day, to text first only
// when there is something worth saying. Its HEARTBEAT.md (next to its
// SOUL.md) is its standing checklist for those wake-ups.

const botCheckInSchedule = "30 9,13,17,21 * * *"

var botCheckInPrompt = strings.Join([]string{
	"[System: check-in. You are awake on your own schedule, not because the user wrote.]",
	"Before deciding, look at what's going on:",
	"- the conversation above: anything you promised to follow up on, a plan or deadline they mentioned, something they were worried about;",
	"- your own memory: MEMORY.md and today's note (`alma bot memory <your slug> show`), and HEARTBEAT.md in the same folder if you keep one — it lists what to check on each wake-up;",
	"- anything else your skills let you check that matters today.",
	"If there is something genuinely worth saying — a reminder at the right moment, a follow-up, a heads-up, a result — text them about it in one or two short sentences, in the language you two use, in your own voice.",
	"Do not text if there is nothing specific to say, if you already texted them in the last few hours and they have not replied, or if it would just be a greeting or small talk. In that case reply exactly \"(no output)\".",
}, "\n")

// botCheckInWanted: the bot keeps a check-in routine.
func botCheckInWanted(b *bots.BotProfile) bool {
	return b != nil && !b.IsDefault && b.Enabled && b.Proactive
}

// syncBotCheckIns gives every proactive bot its check-in routine and takes
// it from the others.
func (s *Server) syncBotCheckIns(ctx context.Context) {
	if s.Cron == nil || s.Bots == nil || !s.Cron.Started() {
		return
	}
	list, err := s.Bots.Registry.ListBots(ctx, true)
	if err != nil {
		return
	}
	for i := range list {
		b := &list[i]
		if b.IsDefault {
			continue
		}
		prompt := ""
		if botCheckInWanted(b) {
			prompt = botCheckInPrompt
		}
		if s.Cron.SyncBotCheckIn(b.ID, botCheckInSchedule, prompt) {
			log.Printf("[bots] check-in routine of %s synced (proactive=%v)", b.ID, prompt != "")
		}
	}
}

// botCheckInRemoved: the user deleted a bot's check-in routine, so the bot
// stops texting first (its proactive switch goes off with it).
func (s *Server) botCheckInRemoved(botID string) {
	if s.Bots == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	b, _ := s.Bots.Registry.GetBot(ctx, botID)
	if b == nil || !b.Proactive {
		return
	}
	off := false
	if _, err := s.Bots.Registry.UpdateBot(ctx, b.ID, bots.UpdateBotInput{Proactive: &off}); err != nil {
		log.Printf("[bots] turning proactive off for %s: %v", b.ID, err)
	}
}

func (s *Server) wireBotCheckIns() {
	if s.Cron == nil || s.Bots == nil {
		return
	}
	sync := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s.syncBotCheckIns(ctx)
	}
	s.Cron.OnStarted = sync
	s.Cron.BotCheckInRemoved = s.botCheckInRemoved
	s.Bots.Registry.AddOnChange(func() { go sync() })
}
