package server

// G7 (d) step 7, the idle driver's builder (threads/idleturn.go takes the
// send): a plain send that reaches Go's hub while Node never came up is
// prepared in Go with no frame of Node's. The frames Node would have sent
// with a prepareId (turn_analyses, turn_prompt, turn_tools) are built from
// Go's own bodies (the dry driver's, turnbody.go) and answered by the same
// hooks; the turn_run is composed in Go (turnprep.Compose) and run by the
// runner as a Node-less turn. ALMA_GO_IDLE_TURN=1 turns it on.
//
// A retry, an edit or a regenerate of an idle thread runs here too (G26):
// no user row for a retry or a regenerate, the edit's at its target's slot
// (threads/entry.go), the reply in the retried row's slot, the history cut
// before it. An automated send of a source threads.IdleSource names (G27:
// a cron run's) runs here too. What prepareTurn does that this does not, a
// send that needs it goes to Node: a send with any other source; noTools,
// an ephemeral model or context, Quick Chat, hummingbird; a model not
// named provider:model; a remote workspace or an auto worktree to make; and
// any turn_run key Go could not compose (turnprep.IdleGaps). A thread with
// no workspace path gets its session workspace here (idleworkspace.go).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/server-go/internal/fsanswer"
	"github.com/yetone/alma/server-go/internal/fswatch"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mcpclient"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/snapshots"
	"github.com/yetone/alma/server-go/internal/threads"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/turnkeys"
	"github.com/yetone/alma/server-go/internal/turnprep"
	"github.com/yetone/alma/server-go/internal/turns"
)

// idleTurnEnabled: on by default since G24; ALMA_GO_IDLE_TURN=0 turns it
// off (a send while Node is idle then wakes it).
func idleTurnEnabled() bool { return os.Getenv("ALMA_GO_IDLE_TURN") != "0" }

var idleSeq atomic.Uint64

// idleNodeFields are the send's fields whose turns stay in Node.
// fromQuickChat and hummingbirdContext left them in G27 slice 4
// (idleQuickChat); a string ephemeralContext in slice 5 (alma thread
// send's note, folded in by goEphemeral).
// readOnly: a side question, whose tools Node gates (electron/readOnlyTurn.ts).
var idleNodeFields = []string{"noTools", "ephemeralModel", "readOnly"}

// idleQuickChat is prepareTurn's QuickChat injection for the send's frame
// (Node 65da901a6, generateChatResponse): with the
// general.quickChatInjectScreenContext setting not false, the pre-warmed
// Hummingbird context the client captured, rendered (snippet "" when
// nothing renders). Without one Node probes the focused window, macOS
// only (probeFocusedWindow is null elsewhere): that send stays in Node
// (why). The AX-permission ping goes to the Quick Chat BrowserWindow,
// which the headless sidecar has none of: the native client opens its
// own (x2HbServerProbe).
func (s *Server) idleQuickChat(ctx context.Context, frame []byte) (quick bool, snippet, why string) {
	v, err := jsonx.Parse(frame)
	if err != nil {
		return false, "", "frame: " + err.Error()
	}
	o, _ := jsonx.AsObject(v)
	d, _ := jsonx.AsObject(o.Val("data"))
	if d == nil || !jsonx.Truthy(d.Val("fromQuickChat")) {
		return false, "", ""
	}
	if os.Getenv("ALMA_NODE_TURN_HUMMINGBIRD") == "1" {
		return true, "", "QuickChat (ALMA_NODE_TURN_HUMMINGBIRD)"
	}
	st, err := s.Settings.Stored(ctx)
	if err != nil {
		return true, "", "QuickChat: settings unreadable"
	}
	// parsed?.general?.quickChatInjectScreenContext !== false
	if g, _ := jsonx.AsObject(field(st, "general")); g != nil && g.Val("quickChatInjectScreenContext") == false {
		return true, "", ""
	}
	pre, _ := jsonx.AsObject(d.Val("hummingbirdContext"))
	if pre == nil || !jsonx.Truthy(pre.Val("frontApp")) && !jsonx.Truthy(pre.Val("traversal")) {
		if runtime.GOOS == "darwin" {
			return true, "", "QuickChat with no pre-warmed context (the focused-window probe is Node's)"
		}
		return true, "", ""
	}
	// RenderHummingbirdContext reads encoding/json's values, as /turn/hummingbird decodes them.
	var hb struct{ FrontApp, Traversal any }
	if err := json.Unmarshal(jsonx.Marshal(pre), &hb); err != nil {
		return true, "", "QuickChat context: " + err.Error()
	}
	snippet, err = turns.RenderHummingbirdContext(hb.FrontApp, hb.Traversal)
	if err != nil {
		return true, "", "QuickChat context not rendered in Go"
	}
	return true, snippet, ""
}

// idleFrameWhy is why the send's frame is not one the idle driver takes.
func idleFrameWhy(frame []byte) string {
	v, err := jsonx.Parse(frame)
	if err != nil {
		return "frame: " + err.Error()
	}
	o, _ := jsonx.AsObject(v)
	if o == nil {
		return "frame not an object"
	}
	d, _ := jsonx.AsObject(o.Val("data"))
	if d == nil {
		return "no data"
	}
	for _, k := range idleNodeFields {
		if jsonx.Truthy(d.Val(k)) {
			return k
		}
	}
	if v := d.Val("ephemeralContext"); jsonx.Truthy(v) {
		if _, ok := v.(string); !ok {
			return "ephemeralContext"
		}
	}
	// G27: a source the idle driver prepares (threads.IdleSource).
	if src := d.Val("source"); jsonx.Truthy(src) && threads.IdleSource(jsonx.Marshal(src)) == "" {
		return "source"
	}
	return ""
}

// idleLeadEnabled: a lead chat's turn is prepared Node-less (G221).
func idleLeadEnabled() bool { return os.Getenv("ALMA_NODE_IDLE_LEAD") != "1" }

// leadThread is LeadService.isLeadThread from its store
// (<userData>/leads/leads.json, leads["alma:"+id].active === true). A
// missing or unreadable store is no lead, as Node's load.
func leadThread(threadID string) bool {
	b, err := os.ReadFile(filepath.Join(userDataDir("", "leads"), "leads.json"))
	if err != nil {
		return false
	}
	var st struct {
		Leads map[string]struct {
			Active any `json:"active"`
		} `json:"leads"`
	}
	if json.Unmarshal(b, &st) != nil {
		return false
	}
	l, ok := st.Leads["alma:"+threadID]
	return ok && l.Active == true
}

// idleBuild is threads.IdleBuildFunc.
func (s *Server) idleBuild(ctx context.Context, in threads.IdleSend) (turnID string, run, drop func(), why string) {
	tr, _ := s.Threads.Turns.(*turns.Runner)
	switch {
	case !idleTurnEnabled():
		return "", nil, nil, "off (ALMA_GO_IDLE_TURN)"
	case !turnprep.Enabled() || !turnprep.BodyPromptInGo() || !turnprep.BodyToolsInGo():
		return "", nil, nil, "request build off"
	case !turnkeys.FrameEnabled() || s.turnTools == nil:
		return "", nil, nil, "no turn_tools frame in Go"
	case s.Threads.Analyses == nil:
		return "", nil, nil, "no analyses in Go"
	case !turns.LocalBridgeEnabled():
		return "", nil, nil, "no local bridge"
	case s.titles == nil || tr == nil:
		return "", nil, nil, "no threads service or turn runner"
	}
	if s.hooksHasAny(turnHookNames...) {
		return "", nil, nil, "hooks.json turn hooks"
	}
	if why := idleFrameWhy(in.Frame); why != "" {
		return "", nil, nil, "the send has " + why
	}
	lead := leadThread(in.ThreadID)
	if lead {
		// G221: prepareTurn's lead step is Go's while the leads are
		// (G159); with Node's leads its roster is Node's.
		switch {
		case !idleLeadEnabled():
			return "", nil, nil, "lead thread (ALMA_NODE_IDLE_LEAD)"
		case s.leads == nil:
			return "", nil, nil, "lead thread (the leads are Node's)"
		}
		if _, ok := s.leads.ContextFor(in.ThreadID); !ok {
			return "", nil, nil, "lead thread (no roster)"
		}
	}
	quick, snippet, why := s.idleQuickChat(ctx, in.Frame)
	if why != "" {
		return "", nil, nil, why
	}
	s.openDB()
	db := s.DB()
	if db == nil {
		return "", nil, nil, "no database"
	}
	if waited, err := turns.WaitThreadCompaction(ctx, in.ThreadID); err != nil {
		return "", nil, nil, "waiting for compaction: " + err.Error()
	} else if waited {
		log.Printf("[GoIdle] thread %s: waited for in-flight compaction before preparing turn", in.ThreadID)
	}
	if s.Workspaces != nil {
		s.Workspaces.FollowRoot(ctx, in.ThreadID) // the chat folder may have moved since the setting did
	}
	provision, worktree := false, false
	switch why := s.idleWorkspaceWhy(ctx, db, in.ThreadID); why {
	case "":
	case idleNoWorkspace:
		provision = idleProvisionEnabled()
		if !provision {
			return "", nil, nil, why + " (ALMA_NODE_SESSION_WORKSPACE)"
		}
	case idleAutoWorktree:
		// G219: Go makes it (turn begin S3's code) after the early mark.
		if worktree = idleWorktreeEnabled() && s.worktrees != nil; !worktree {
			return "", nil, nil, why
		}
	default:
		return "", nil, nil, why
	}
	e, ok := s.entered.take(in.ThreadID)
	if !ok {
		return "", nil, nil, "no entered send"
	}
	if quick {
		e.QuickChat, e.QuickSnippet = true, snippet
		s.entered.retarget(in.ThreadID, e)
		log.Printf("[GoIdle] thread %s: QuickChat send, Hummingbird context of %d bytes rendered in Go", in.ThreadID, len(snippet))
	}
	if e.RetryOf != "" && e.NoUser && e.Replace == "" {
		// The WS handler's: a Retry naming the user message the thread ends
		// on (its turn failed before replying) answers that message again;
		// as a retry it would cut the question out and put the reply in its
		// place.
		trailing, why := trailingUserMessage(ctx, db, in.ThreadID, e.RetryOf)
		if why != "" {
			return "", nil, nil, "retry target: " + why
		}
		if trailing {
			log.Printf("[WS] Retry of trailing user message %s → regenerate from the end", e.RetryOf)
			e.RetryOf, e.Regenerate = "", true
			s.entered.retarget(in.ThreadID, e)
		}
	}
	if _, _, ok := turnprep.SplitModel(e.Model); !ok {
		return "", nil, nil, "model " + fmt.Sprintf("%q", e.Model) + " not provider:model"
	}
	// G220: a channel's turn without its own effort takes the channel's.
	if set, why := s.idleChannelEffort(ctx, &e); why != "" {
		return "", nil, nil, why
	} else if set {
		s.entered.retarget(in.ThreadID, e)
	}
	if !e.Sourced() && turnprep.PickerlessSend(e.ToolKeys, e.EnabledMCP) {
		var res string
		if e.ToolKeys, e.EnabledMCP, res, why = s.idleToolSelection(ctx, db, in.ThreadID, e.ToolKeys, e.EnabledMCP); why != "" {
			return "", nil, nil, why
		}
		log.Printf("[GoIdle] thread %s: pickerless send read as %s", in.ThreadID, res)
	}
	// generateChatResponse's capture-or-inherit (G27 slice 2: inherit.go);
	// a retry attempt goes on with the inherited settings, as Node's opts.
	if inherited, why := s.inheritSettings(ctx, db, in.ThreadID, &e); why != "" {
		return "", nil, nil, why
	} else if inherited {
		log.Printf("[GoIdle] thread %s: %s turn inherits the last interactive turn's settings", in.ThreadID, e.Source())
		s.entered.retarget(in.ThreadID, e)
	}
	if lead {
		// prepareTurn's lead step: the lead's tools, no MCP servers (its
		// roster joins the ephemeral context in goEphemeral).
		keys := make([]any, len(turnprep.LeadToolKeys))
		for i, k := range turnprep.LeadToolKeys {
			keys[i] = k
		}
		e.ToolKeys, e.EnabledMCP = keys, []any{}
		s.entered.retarget(in.ThreadID, e)
		log.Printf("[GoIdle] thread %s: lead turn, its tools and roster set in Go", in.ThreadID)
	}
	// G28b: completions pending for the thread join a user's send
	// (drainBgCompletionsForUserTurn), taken once the turn is Go's.
	eph := e.Ephemeral
	foldTaken := s.bgFold(in.ThreadID, &e)
	if e.Ephemeral != eph {
		s.entered.retarget(in.ThreadID, e)
	}

	// generateChatResponse's getThreadWithMessages after the user row: a
	// thread without _activePathRebuilt (every new chat) takes the one-time
	// activePath migration there, before anything reads its messages.
	if err := threadshttp.MigratePathForTurn(ctx, db, in.ThreadID); err != nil {
		log.Printf("[GoIdle] thread %s: activePath migration: %v", in.ThreadID, err)
	}

	// generateChatResponse after the user row, before prepareTurn: the
	// title from the user message alone, then the archived chat's revive
	// and thread_updated. Both are no-ops when done again (a send handed
	// to Node below: the title is in flight or set; the chat is revived).
	// A retry or a regenerate saved no user row: neither (Node's
	// savedUserMessageId gate).
	if in.RowID != "" {
		var msg any
		var raw sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT "message" FROM "chat_messages" WHERE "id" = ?`, in.RowID).Scan(&raw); err == nil && raw.Valid {
			msg, _ = jsonx.Parse([]byte(raw.String))
		}
		s.titles.ScheduleSendTitle(ctx, in.ThreadID, msg)
		// A send with a source is a routine's own prompt, a channel's or an
		// automation's, not the person's in the app.
		s.titles.ReviveOnSend(ctx, in.ThreadID, !e.Sourced())
	}

	// prepareTurn's first write: the thread is generating (and on the
	// send's model) before the workspace, the analyses and the prompt,
	// which can take seconds, so a client that (re)reads the thread
	// meanwhile shows the turn running. A send that goes to Node below
	// is marked again there; a Node that never comes up leaves the flag
	// to startup's reset, as a Node that dies in prepare does.
	// A stop that came first (threads/idleprep.go) skips it: the build
	// ends here and the driver starts nothing.
	mark := func() { s.idleGenerating(ctx, db, in.ThreadID, e.Model, e.RetryOf, e.Facts.StandIn) }
	if in.Guard == nil {
		mark()
	} else if !in.Guard(mark) {
		return "", nil, nil, "stopped during prepare"
	}

	// A folder of a locked Mac whose reads never return (#585): prepareTurn
	// ends the turn with the reason, where the snapshot, the prompt and the
	// tools would each wait for ever.
	if !provision {
		if dir := idleFolder(ctx, db, in.ThreadID); dir != "" && !fsanswer.Answers(dir, folderWait) {
			return "", nil, nil, "the workspace does not answer"
		}
	}

	// prepareTurn's workspace step: the first message of a thread whose
	// project works in worktrees gets its own (G219), a thread with no
	// workspace path its session (or, incognito, temporary) workspace.
	if worktree {
		if why := s.idleWorktree(ctx, db, in.ThreadID, in.Frame); why != "" {
			return "", nil, nil, why
		}
	}
	if provision {
		if why := s.idleProvision(ctx, db, in.ThreadID, in.Frame); why != "" {
			return "", nil, nil, why
		}
	}

	p, drop, why := s.idleRequest(ctx, db, in.ThreadID, e)
	if why != "" {
		return "", nil, drop, why
	}

	// prepareTurn's snapshot: the workspace before the reply, on the user
	// row. Node awaited it before the stream started; walking and hashing a
	// big workspace on a busy Mac took over a minute there, the reply held
	// for all of it. Here it runs beside the stream, and the turn's tools
	// wait for it before they can touch the workspace (turns: Await), so
	// it is still the workspace before the reply.
	// Snapshots are local-git based: remote and UNC/WSL2 9p workspaces skip
	// them so starting an agent never blocks walking/hashing across 9p/SMB.
	if p.WorkspacePath != nil && *p.WorkspacePath != "" && in.RowID != "" && p.WorkspaceHostID == nil {
		if fswatch.IsUNCPath(*p.WorkspacePath) {
			log.Printf("[Snapshot] Skipping pre-generation snapshot for UNC/network workspace %s", *p.WorkspacePath)
		} else {
			s.idleSnapshot(ctx, *p.WorkspacePath, in.RowID)
		}
	}
	foldTaken()
	return p.TurnID, func() { tr.RunPrepared(p) }, nil, ""
}

// idleRequest is the request half of the idle build, Node's
// prepareTurnRequest: the analyses, the prompt, the tools and the composed
// turn_run for the entered send e. It runs once per attempt: the send's
// first, and each retry the Node-less shell starts (idleRetry, G25).
func (s *Server) idleRequest(ctx context.Context, db *sql.DB, threadID string, e turnprep.EnteredSend) (p *nodebridge.TurnPrepareResponse, drop func(), why string) {
	id := fmt.Sprintf("%s:gi%d", threadID, idleSeq.Add(1))
	drop = func() {
		s.prepReqs.Take(id)
		s.prepHeads.Take(id)
	}
	fail := func(w string) (*nodebridge.TurnPrepareResponse, func(), string) { return nil, drop, w }
	s.noteEntered(id, e)

	// turn_analyses (Node's runPreTurnAnalyses frame), its progress broadcast.
	a, why := s.analysesInputs(ctx, db, threadID, e, jsonx.NewObject())
	if why != "" {
		return fail("analyses: " + why)
	}
	sec, why := turnprep.AnalysesSections(a)
	if why != "" {
		return fail("analyses: " + why)
	}
	if !sec.Has("tools") && !sec.Has("memory") && !sec.Has("skills") {
		return fail("no analyses sections")
	}
	sec.Set("prepareId", id)
	sec.Set("threadId", threadID)
	// The tool and skill picks wait chat.autoSelectWaitSeconds; unpicked
	// skills hidden (chat.listUnpickedSkills === false), the picks are the
	// only way a skill reaches the turn, so the skill analysis keeps the full
	// cap, as Node's frame says (electron/pre-turn-analysis.ts).
	if s.Settings != nil {
		if st, err := s.Settings.Stored(ctx); err == nil && st != nil {
			if chat, ok := jsonx.AsObject(st.Val("chat")); ok {
				w := jsonx.NewObject()
				if set, ok := chat.Val("autoSelectWaitSeconds").(float64); ok && set > 0 {
					head := threads.HeadStartMs(set)
					w.Set("tools", head)
					w.Set("skills", head)
				}
				if chat.Val("listUnpickedSkills") == false {
					w.Set("skills", 30000.0)
				}
				if w.Len() > 0 {
					sec.Set("waitMs", w)
				}
			}
		}
	}
	s.turnAnalysesDone(id, threadID, s.Threads.RunAnalyses(threadID, sec))

	// turn_prompt.
	pb := s.buildPromptBodies(ctx, db, threadID, id, e, nil)
	pf := jsonx.NewObject()
	pf.Set("prepareId", id)
	pf.Set("threadId", threadID)
	for _, k := range promptBodyKeys {
		b := pb.bodies[k]
		if b.Why != "" {
			return fail("prompt " + k + ": " + b.Why)
		}
		if !b.Absent {
			pf.Set(k, b.Value)
		}
	}
	ans := s.turnPromptAnswer(ctx, threadID, pf)
	for _, k := range threads.TurnPromptSections {
		if pf.Has(k) {
			if o, _ := jsonx.AsObject(ans.Val(k)); o == nil || !o.Has("result") {
				if why := promptFallbackWhy(k, o); why != "" { // G471
					return fail("prompt " + k + ": " + why)
				}
				return fail("prompt " + k + " not answered in Go")
			}
		}
	}

	// turn_tools.
	bodies, why := s.toolsFrameBodies(ctx, threadID, id)
	if why != "" {
		return fail("tools: " + why)
	}
	tf := jsonx.NewObject()
	tf.Set("prepareId", id)
	tf.Set("threadId", threadID)
	for _, k := range toolsBodyKeys {
		b := bodies[k]
		if b.Why != "" {
			return fail("tools " + k + ": " + b.Why)
		}
		if !b.Absent {
			tf.Set(k, b.Value)
		}
	}
	for _, k := range []string{"catalog", "keys", "guide"} {
		if !tf.Has(k) {
			return fail("tools " + k + " absent")
		}
	}
	out := s.turnTools.Frame(ctx, threadID, tf)
	s.turnToolsGuide(ctx, tf, out)
	s.turnToolsHead(tf, out)
	for _, k := range []string{"catalog", "keys", "guide"} {
		if o, _ := jsonx.AsObject(out.Val(k)); o == nil || !o.Has("result") {
			return fail("tools " + k + " not answered in Go")
		}
	}

	// turn_run (the Prepare hook's take, server.go).
	q := s.prepReqs.Take(id)
	s.prepHeads.Take(id)
	if q == nil {
		return nil, nil, "no request build"
	}
	if q.HeadWhy != "" {
		return nil, nil, "head: " + q.HeadWhy
	}
	if q.Compact != nil {
		q.Insert, q.InsertWhy = s.turnInsertOptions(threadID, q.RetryOf)
	}
	if q.RetryKnown {
		q.Workspace = turnWorkspace(ctx, db, threadID)
	}
	if q.Native != nil && bashBlockInGo() { // G28a: Bash runs in Go, not on Node's tool shell
		var why string
		q.Native.Bash, why = s.goBashBlock(ctx, db, threadID)
		s.injectBotBashEnv(ctx, threadID, q.Native.Bash)
		if q.Native.Bash == nil {
			log.Printf("[GoBash] thread %s: Node's Bash block (%s)", threadID, why)
		}
	}
	if q.Native != nil && idleRemoteEnabled() { // G223: a remote workspace's block
		q.Native.RemoteBlock = s.idleRemoteBlock(db)
	}
	if q.Native != nil && ptcSetupInGo() { // G33a: run_script's sandbox setup is Go's
		var why string
		if q.Native.PTC, why = s.goPTCSetup(); q.Native.PTC == nil {
			log.Printf("[GoPTC] thread %s: Node's run_script setup (%s)", threadID, why)
		}
	}
	if a, why := s.idleACP(ctx, db, threadID, e, q); why != "" { // G279c-2b
		return nil, nil, "acp: " + why
	} else {
		q.ACP = a
	}
	q.NodeLedgerGone = s.nodeIdle() // G334
	c := turnprep.Compose(q)
	if gaps := turnprep.IdleGaps(c); len(gaps) > 0 {
		return nil, nil, "turn_run: " + strings.Join(gaps, "; ")
	}
	// A history Go would hand to Node's conversion needs a Node turn
	// (history-node knows only those): the turn is Node's (Discord: 光明).
	if why := turns.HistoryNodeWhy(c.P.HistoryInGo); why != "" {
		return nil, nil, "turn_run: history: " + why
	}
	p = c.P
	p.GoEntered = q.Entered
	p.GoPrepare.ID = id
	p.NodeLess = true
	p.RetryOf = q.RetryOf
	if p.TurnID == "" || p.ThreadID != threadID {
		return nil, nil, "turn_run: no turn id"
	}
	if p.WorkspaceHostID != nil && !idleRemoteEnabled() {
		return nil, nil, "turn_run: a remote workspace"
	}
	return p, nil, ""
}

// idleSnapshot is prepareTurn's pre-generation snapshot, started in the
// background (in flight when it returns), its id stamped on the user row
// (message_updated) when it is done. A failure is logged, as Node's.
func (s *Server) idleSnapshot(ctx context.Context, path, rowID string) {
	ctx = context.WithoutCancel(ctx)
	snapshots.Get(path).Start("before response to user message: "+rowID, func(snap *snapshots.Snapshot, err error) {
		if err != nil {
			log.Printf("[Snapshot] Failed to create pre-generation snapshot: %v", err)
			return
		}
		log.Printf("[Snapshot] Created pre-generation snapshot %s for user message %s", snap.ID, rowID)
		patch := jsonx.NewObject()
		patch.Set("snapshotId", snap.ID)
		if _, err := s.titles.UpdateMessageMetadata(ctx, rowID, patch); err != nil {
			log.Printf("[Snapshot] user message %s: snapshotId: %v", rowID, err)
		}
	})
}

// folderWait is how long a turn waits here for its workspace to answer. Then
// Node takes it, waits another 12 s (somebody at the Mac may press Allow) and
// ends the turn with the reason (electron/folder-answers.ts).
const folderWait = 3 * time.Second

// idleFolder is the local folder a thread's turn works in, "" for none or a
// remote one.
func idleFolder(ctx context.Context, db *sql.DB, threadID string) string {
	var path, host sql.NullString
	err := db.QueryRowContext(ctx, `SELECT w."path", w."remote_host_id" FROM "chat_threads" t JOIN "workspaces" w
		ON w."id" = CASE WHEN t."enable_artifacts" <> 0 AND COALESCE(t."artifact_workspace_id", '') <> '' THEN t."artifact_workspace_id" ELSE t."workspace_id" END
		WHERE t."id" = ?`, threadID).Scan(&path, &host)
	if err != nil || host.String != "" {
		return ""
	}
	return path.String
}

// idleWorkspaceWhy is why prepareTurn's workspace step needs Node for the
// thread: a remote workspace, or an auto worktree for the thread's first
// message; idleNoWorkspace when there is no workspace path (idleProvision).
func (s *Server) idleWorkspaceWhy(ctx context.Context, db *sql.DB, threadID string) string {
	var wsID, artID, meta sql.NullString
	var arts sql.NullInt64 // boolean columns: SQLite integers
	err := db.QueryRowContext(ctx, `SELECT "workspace_id", "enable_artifacts", "artifact_workspace_id", "metadata" FROM "chat_threads" WHERE "id" = ?`, threadID).
		Scan(&wsID, &arts, &artID, &meta)
	if err != nil {
		return "thread row: " + err.Error()
	}
	type wsRow struct {
		path, host       sql.NullString
		auto, isWorktree sql.NullInt64
	}
	read := func(id string) (*wsRow, string) {
		var w wsRow
		err := db.QueryRowContext(ctx, `SELECT "path", "remote_host_id", "auto_worktree", "is_worktree" FROM "workspaces" WHERE "id" = ?`, id).
			Scan(&w.path, &w.host, &w.auto, &w.isWorktree)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ""
		}
		if err != nil {
			return nil, "workspace row: " + err.Error()
		}
		return &w, ""
	}
	const provision = idleNoWorkspace
	if arts.Int64 != 0 && artID.Valid && artID.String != "" {
		w, why := read(artID.String)
		switch {
		case why != "":
			return why
		case w == nil || !w.path.Valid || w.path.String == "":
			return provision
		}
		return ""
	}
	if !wsID.Valid || wsID.String == "" {
		return provision
	}
	w, why := read(wsID.String)
	switch {
	case why != "":
		return why
	case w != nil && w.host.Valid && w.host.String != "":
		// G223: no auto worktree on a remote host (prepareTurn's
		// !workspace.remoteHostId); one without a path stays Node's.
		if !idleRemoteEnabled() || !w.path.Valid || w.path.String == "" {
			return "a remote workspace"
		}
		return ""
	case w == nil || !w.path.Valid || w.path.String == "":
		return provision
	case w.isWorktree.Int64 != 0:
		return ""
	}
	// threadUseWorktree ?? (workspace.autoWorktree || autoWorktreeAll)
	var use any
	if meta.Valid {
		if v, err := jsonx.Parse([]byte(meta.String)); err == nil {
			if md, _ := jsonx.AsObject(v); md != nil {
				use = md.Val("useWorktree")
			}
		}
	}
	if use == nil {
		use = w.auto.Int64 != 0
		if use == false && s.Settings != nil {
			st, err := s.Settings.Stored(ctx)
			if err != nil {
				return "settings: " + err.Error()
			}
			if st != nil {
				if g, _ := jsonx.AsObject(st.Val("general")); g != nil {
					use = jsonx.Truthy(g.Val("autoWorktreeAll"))
				}
			}
		}
	}
	if !jsonx.Truthy(use) {
		return ""
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM "chat_messages" WHERE "thread_id" = ?`, threadID).Scan(&n); err != nil {
		return "messages: " + err.Error()
	}
	if n <= 1 {
		return idleAutoWorktree
	}
	return ""
}

// idleToolSelection reads a pickerless send as the desktop composer would
// send it for the thread (turnprep.ResolveClientToolSelection).
func (s *Server) idleToolSelection(ctx context.Context, db *sql.DB, threadID string, tools, enabledMCP any) (outTools, outMCP any, resolved, why string) {
	var raw sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT "tools" FROM "chat_threads" WHERE "id" = ?`, threadID).Scan(&raw); err != nil {
		return nil, nil, "", "thread tools: " + err.Error()
	}
	var threadTools any
	if raw.Valid && raw.String != "" {
		v, err := jsonx.Parse([]byte(raw.String))
		if err != nil {
			return nil, nil, "", "thread tools: bad JSON"
		}
		threadTools = v
	}
	var def any
	if s.Settings != nil {
		st, err := s.Settings.Stored(ctx)
		if err != nil {
			return nil, nil, "", "settings: " + err.Error()
		}
		if st != nil {
			if chat, _ := jsonx.AsObject(st.Val("chat")); chat != nil {
				def = chat.Val("defaultToolSelection")
			}
		}
	}
	if s.MCP == nil {
		return nil, nil, "", "Node owns the MCP connections"
	}
	var mcp []turnprep.ClientMCPTool
	for _, sv := range s.MCP.View().Servers {
		if !sv.Initialized {
			continue
		}
		for _, t := range sv.Tools {
			name, _ := t.Val("name").(string)
			mcp = append(mcp, turnprep.ClientMCPTool{ID: mcpclient.ToolID(sv.Name, name), ServerName: sv.Name})
		}
	}
	outTools, outMCP, resolved = turnprep.ResolveClientToolSelection(tools, enabledMCP, threadTools, def, mcp)
	return outTools, outMCP, resolved, ""
}

// trailingUserMessage is the WS handler's retryNamesTrailingUserMessage for
// a retry of rowID on threadID: the row is the thread's user row and the
// last on its active path. A row that is not the thread's is no such row
// (the handler's target check).
func trailingUserMessage(ctx context.Context, db *sql.DB, threadID, rowID string) (bool, string) {
	var tid, raw sql.NullString
	err := db.QueryRowContext(ctx, `SELECT "thread_id", "message" FROM "chat_messages" WHERE "id" = ?`, rowID).Scan(&tid, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ""
	}
	if err != nil {
		return false, "row: " + err.Error()
	}
	if !tid.Valid || tid.String != threadID || !raw.Valid {
		return false, ""
	}
	v, err := jsonx.Parse([]byte(raw.String))
	if err != nil {
		return false, "row message: bad JSON"
	}
	if m, _ := jsonx.AsObject(v); m == nil || m.Val("role") != "user" {
		return false, ""
	}
	var meta sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT "metadata" FROM "chat_threads" WHERE "id" = ?`, threadID).Scan(&meta); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, ""
		}
		return false, "thread row: " + err.Error()
	}
	if !meta.Valid {
		return false, ""
	}
	mv, err := jsonx.Parse([]byte(meta.String))
	if err != nil {
		return false, "thread metadata: bad JSON"
	}
	md, _ := jsonx.AsObject(mv)
	if md == nil {
		return false, ""
	}
	path, _ := md.Val("activePath").([]any)
	return len(path) > 0 && path[len(path)-1] == rowID, ""
}

// pickHeadStart is how long a reply waits for the tool and skill picks, in
// ms: settings.chat.autoSelectWaitSeconds (threads.HeadStartMs).
func (s *Server) pickHeadStart(ctx context.Context) float64 {
	if s.Settings != nil {
		if st, err := s.Settings.Stored(ctx); err == nil && st != nil {
			if chat, ok := jsonx.AsObject(st.Val("chat")); ok {
				return threads.HeadStartMs(chat.Val("autoSelectWaitSeconds"))
			}
		}
	}
	return threads.HeadStartMs(nil)
}
