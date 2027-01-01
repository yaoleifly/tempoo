package server

// G29: Node's startup cleanup of the agent tasks a restart cut off, done by
// Go at a launch that leaves Node idle. A Node starting now would, as
// taskManager.ts loads (before its database opens), mark every running,
// created or resumed record of tasks.json failed with the "Process
// terminated on app restart" failure and persist the file; once its
// database opened, settleCutOffCrewRuns (agentCrewService.ts, 530f4837a) fails every queued or running crew run
// that is not live. Until Node first started, such a file made idle
// run-status and agents reads wake it, and the Crew panel kept counting the
// cut-off runs active.
//
// Go does both in lazyBoot, holding s.taskSweep: a Node start waits for it
// (nodechild BeforeStart), so Node then loads the settled file and finds no
// row to settle. A Node already asked for leaves it to Node. A file Go
// cannot read as Node would is left alone: Node settles it when it starts.
// Kill switch ALMA_NODE_TASK_CLEANUP=1.

import (
	"context"
	"database/sql"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/yetone/alma/server-go/internal/agentcrew"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// taskCutOffError is the startup cleanup's result error.
const taskCutOffError = "Process terminated on app restart"

// taskSweepWait is the child's BeforeStart: a start waits for the sweep.
func (s *Server) taskSweepWait() {
	s.taskSweep.Lock()
	defer s.taskSweep.Unlock()
}

// taskCleanup runs the startup cleanup for a Node-less launch.
func (s *Server) taskCleanup(ctx context.Context, db *sql.DB) {
	if os.Getenv("ALMA_NODE_TASK_CLEANUP") == "1" {
		return
	}
	s.taskSweep.Lock()
	defer s.taskSweep.Unlock()
	if !s.Child.Idle() {
		return // a Node already asked for runs its own
	}
	ids, ok, err := settleTaskZombies(time.Now())
	switch {
	case err != nil:
		log.Printf("[TaskManager] Failed to persist tasks: %v", err)
		return // Node, when it starts, settles them
	case !ok:
		log.Printf("[GoLazy] tasks.json left to Node's startup cleanup")
		return
	case len(ids) > 0:
		log.Printf("[TaskManager] Cleaned up %d zombie tasks from previous session", len(ids))
	}
	if n := settleCutOffCrewRuns(ctx, db); n > 0 {
		log.Printf("[AgentCrew] Settled %d crew runs cut off by the restart", n)
	}
}

// settleTaskZombies is the cleanup loop on tasks.json, written back.
// ok=false leaves the file to Node.
func settleTaskZombies(now time.Time) (ids []string, ok bool, err error) {
	path, keys, recs, ok := readIdleTaskFile()
	if !ok {
		return nil, false, nil
	}
	completedAt := now.UTC().Format("2006-01-02T15:04:05.000Z")
	for i, t := range recs {
		if !taskZombie(t) {
			continue
		}
		res := jsonx.NewRecord(4)
		res.Append("success", false)
		res.Append("result", "")
		res.Append("error", taskCutOffError)
		res.Append("completedAt", completedAt)
		t.Set("status", "failed")
		t.Set("result", res)
		ids = append(ids, keys[i])
	}
	if len(ids) == 0 {
		return nil, true, nil
	}
	// Node persists only the records updated in the last 7 days but keeps
	// every loaded one in memory for its run: Go writes them all, so the
	// reads now and a Node started later hold what Node's own cleanup
	// would; Node's next persist drops the old ones.
	all := make([]any, len(recs))
	for i, t := range recs {
		all[i] = t
	}
	data := jsonx.MarshalIndent(all, "  ")
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tasks-*.json")
	if err != nil {
		return nil, true, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return nil, true, err
	}
	if err := tmp.Close(); err != nil {
		return nil, true, err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return nil, true, err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return nil, true, err
	}
	return ids, true, nil
}

// settleCutOffCrewRuns is agentCrewService's: every queued or running crew
// run fails with the cleanup's summary (nothing is live before Node or a
// turn started).
func settleCutOffCrewRuns(ctx context.Context, db *sql.DB) int {
	rows, err := db.QueryContext(ctx, `SELECT task_id FROM agent_runs WHERE status IN ('queued', 'running')`)
	if err != nil {
		log.Printf("[AgentCrew] Failed to settle cut-off runs: %v", err)
		return 0
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	sum, ok := agentcrew.SummarizeMarkdown(taskCutOffError, 280)
	if !ok {
		sum = taskCutOffError
	}
	n := 0
	for _, id := range ids {
		if err := agentcrew.UpdateRunByTask(ctx, db, id, "failed", &sum); err != nil {
			log.Printf("[AgentCrew] Failed to sync task result: %v", err)
		}
		n++
	}
	return n
}
