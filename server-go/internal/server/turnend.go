package server

import (
	"context"
	"log"

	"github.com/yetone/alma/server-go/internal/crystal"
	"github.com/yetone/alma/server-go/internal/refs"
	"github.com/yetone/alma/server-go/internal/threadbriefs"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

// turnEndFanout is applyThreadSyncSideEffects' turn-end fan-out for a turn
// Go's /ws/threads hub announced while Node was idle (G7d step 3,
// threads.Service.OnTurnEnd). Node's gate posts each part to Go when Go
// runs it (goalTurnEnd, recipeTurnEnd, crystalTurnEnd, briefTurnEnd, the
// same switches as their child env); here Go starts them directly. A part
// Go does not run is Node's local scheduler, which an idle Node never
// sees: that is logged as a gap.
func (s *Server) turnEndFanout(threadID string) {
	if s.Bots == nil || s.Bots.SpeakingBotID(threadID) == "" {
		s.turnBots.clear(threadID)
	}
	s.openDB()
	if s.isRoomLane(context.Background(), threadID) {
		// A room member's hidden lane: its draft is not a chat of its own.
		// What passes reaches the room, and the room is what the rest reads.
		return
	}
	gap := func(part, why string) {
		log.Printf("[threads] thread %s: turn-end %s not run (%s; Node's while idle)", threadID, part, why)
	}
	if !threadshttp.GoalEnabled() || !s.Registry.Enabled(threadshttp.GroupGoal) || s.goals == nil {
		gap("goal", "goal evaluation is Node's")
	} else if why := s.goals.GoalTurnEnd(context.Background(), threadID); why != "" {
		gap("goal", why)
	}
	if !refs.RecipesEnabled() || !s.Registry.Enabled(refs.Group) || s.Refs == nil {
		gap("recipes", "recipe evaluation is Node's")
	} else {
		s.Refs.RecipesTurnEnd(threadID)
	}
	if !s.Registry.Enabled(crystal.Group) || s.Crystal == nil {
		gap("crystal", "crystal extraction is Node's")
	} else {
		s.Crystal.Schedule(threadID)
	}
	if !s.Registry.Enabled(threadbriefs.Group) || s.Briefs == nil {
		gap("brief", "thread brief is Node's")
	} else {
		s.Briefs.Schedule(threadID)
	}
	if s.smartAlma != nil && s.smartAlma.HasCategories() {
		s.smartAlma.ScheduleIncremental()
	}
}
