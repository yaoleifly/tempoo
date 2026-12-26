package workspaces

// G30: the Bash tool's PR detection (tools/bash.ts
// detectAndPersistPRFromOutput, the "pr" bash op of a Go turn) done in Go,
// so a Node-less turn's `gh pr create` does not wake Node. Node's function
// only logs when something is missing or fails; Go does the same. What Go
// would not read as Node does (a gh lookup ghstatus.LookGhIn does not
// reproduce, a stored prNumber drizzle would not hand back as a number, a PR number past 2^53,
// gh JSON only V8 parses that way) is left to Node: DetectPR answers false
// before anything is written. Kill switch ALMA_NODE_BASH_PR=1.

import (
	"context"
	"database/sql"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/ghstatus"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// prOutputURL is detectAndPersistPRFromOutput's prUrlPattern.
var prOutputURL = lazyre.New(`https://github\.com/[^/]+/[^/]+/pull/(\d+)`)

// DetectPREnabled is false under ALMA_NODE_BASH_PR=1 (Node detects).
func DetectPREnabled() bool { return os.Getenv("ALMA_NODE_BASH_PR") != "1" }

// DetectPR is detectAndPersistPRFromOutput for a Go turn's Bash call;
// handled=false leaves it to Node.
func DetectPR(ctx context.Context, db *sql.DB, stdout, stderr, cwd, threadID string) (handled bool) {
	if db == nil {
		return false
	}
	m := prOutputURL.FindStringSubmatch(stdout + "\n" + stderr)
	if m == nil {
		return true
	}
	digits := strings.TrimLeft(m[1], "0")
	if len(digits) > 15 {
		return false // parseInt past 2^53: Node's number is not the digits
	}
	n, _ := strconv.ParseInt("0"+digits, 10, 64)
	if threadID == "" {
		log.Printf("[Bash PR Detection] No thread context, skipping PR persistence")
		return true
	}
	var wsID sql.NullString
	err := db.QueryRowContext(ctx, `SELECT workspace_id FROM chat_threads WHERE id = ?`, threadID).Scan(&wsID)
	if err != nil && err != sql.ErrNoRows {
		return false
	}
	if !wsID.Valid || wsID.String == "" {
		log.Printf("[Bash PR Detection] No workspace for thread, skipping PR persistence")
		return true
	}
	ws, err := byID(ctx, db, wsID.String)
	if err != nil {
		return false
	}
	if ws == nil || !ws.IsWorktree() || ws.str("worktreeBranch") == "" {
		log.Printf("[Bash PR Detection] Workspace is not a worktree, skipping PR persistence")
		return true
	}
	num := strconv.FormatInt(n, 10)
	switch x := ws.obj.Val("prNumber").(type) {
	case nil, string: // never === a number
	case int64:
		if x == n {
			log.Printf("[Bash PR Detection] PR #%s already stored for workspace %s", num, ws.ID())
			return true
		}
	case float64:
		if x == float64(n) {
			log.Printf("[Bash PR Detection] PR #%s already stored for workspace %s", num, ws.ID())
			return true
		}
	default:
		return false
	}
	// githubService.getPRStatus runs gh in the Bash call's cwd.
	if !filepath.IsAbs(cwd) || strings.ContainsRune(cwd, 0) {
		return false
	}
	path, found, ok := ghstatus.LookGhIn(cwd)
	if !ok || (found && !filepath.IsAbs(path)) {
		return false
	}
	if fi, err := os.Stat(cwd); err != nil || !fi.IsDir() {
		return false // spawn's ENOENT: Node's message
	}
	log.Printf("[Bash PR Detection] Detected PR #%s in bash output, fetching PR info...", num)
	g := &gh{path: path, found: found, dir: cwd}
	info, msg, ok := g.prStatus(num)
	if !ok {
		return false // gh only read: Node runs it again
	}
	if msg != "" {
		log.Printf("[Bash PR Detection] Failed to detect/persist PR: Error: %s", msg)
		return true
	}
	cols, vals, ok := prColumns(info)
	if !ok {
		return false
	}
	if _, err := updateRow(ctx, db, ws.ID(), cols, vals); err != nil {
		log.Printf("[Bash PR Detection] Failed to detect/persist PR: %v", err)
		return true
	}
	state := "undefined"
	if v, has := info.Get("state"); has {
		state = jsonx.ToString(v)
	}
	log.Printf("[Bash PR Detection] Successfully persisted PR #%s (%s) for workspace %s", num, state, ws.ID())
	return true
}
