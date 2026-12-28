package server

// G149: Alma's skills for coding agents with herdr on Go. Node's
// registerHerdrRoutes wrote them at boot (syncAgentSkills(true), the
// skills and pi's alma-live.ts extension), but with herdr on Go it returns
// before that, so a launch whose Node started wrote none. Go writes them
// itself, and the lazy boot and settings paths write pi's extension too,
// as syncAgentSkills does.

import (
	"context"
	"log"

	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/herdrtranscript"
)

// herdrSyncSkills is syncAgentSkills(on): the skills in every agent's
// folder, then pi and omp's live extension. The files written or removed.
func herdrSyncSkills(on bool, off []string, home string, getenv func(string) string) []string {
	out := herdr.SyncAgentSkills(on, off, herdr.BootSkillDirs(home, getenv))
	out = append(out, herdrtranscript.SyncPiLiveExtensions(on, home)...)
	return out
}

// herdrGoSkills is registerHerdrRoutes' boot sync with herdr on Go: with
// the setting on, the skills written (a lazy boot wrote them already; a
// second pass writes nothing).
func (s *Server) herdrGoSkills(ctx context.Context) {
	db := s.DB()
	home := s.nodeHome()
	if db == nil || home == "" || !agentSkillsStored(ctx, db) {
		return
	}
	for _, f := range herdrSyncSkills(true, agentSkillsOffStored(ctx, db), home, s.nodeGetenv) {
		log.Printf("[herdr] skill written: %s", f)
	}
}
