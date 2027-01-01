// Package threadshttp is the Go port of the thread/message HTTP routes of
// electron/server.ts that Go can answer as the faithful single writer:
//
//	GET    /api/threads                              getThreads
//	POST   /api/threads                              createThread
//	PUT    /api/threads/:id                          updateThread
//	PUT    /api/threads/:id/sidebar-pin              setThreadSidebarPin
//	GET    /api/threads/:threadId/messages           getMessages
//	GET    /api/threads/:threadId/subagent-messages  getSubagentMessages
//	POST   /api/messages/:messageId/switch-version   switchMessageVersion
//	DELETE /api/messages/:messageId                  deleteMessage
//
// and, in b8.go, the reads that need only SQLite (goal, loop, file-writes,
// diff-stats with its cache upsert, traces, a message's trace, a mission's
// harness timeline).
//
// None of them reads Node-memory state: every value they report is a
// column of chat_threads/chat_messages (isGenerating included — Node reads
// the column too). Each write is one BEGIN IMMEDIATE transaction on a
// connection with foreign_keys on (as Node's is); its /ws/threads
// broadcasts go through Node's broadcastThreadSync (POST
// /__alma_go/refs-effect), after the commit and before the response, in
// Node's order, so the channel-mapped-thread filter and the plugin hooks
// (thread.created) run exactly as for Node's own writes. message_deleted is
// what makes clients tombstone the id (threadStateLedger addTombstone).
//
// Every input whose Node behavior is not reproduced here (artifact
// workspace creation, a body JSON.parse and Go's decoder would read
// differently, a Drizzle coercion, an SQL error and its better-sqlite3
// message, ...) returns httpx.ErrDefer before anything is written. The
// rest of /api/threads/* stays in Node; PLAN.md "Threads HTTP" lists each
// route with its blocker.
package threadshttp

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/botlane"
	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/sidechat"
	"github.com/yetone/alma/server-go/internal/toolgen"
)

// Group is the route group's kill-switch name.
const Group = "threads-http"

// Service serves the group.
type Service struct {
	DB func() *sql.DB // nil until the database is open
	// ThreadSync is Node's broadcastThreadSync(type, data) on /ws/threads
	// (with its side effects). Writes defer to Node without it.
	ThreadSync func(ctx context.Context, typ string, data any) error
	// Node is one op on Node's /__alma_go/threads-rt (B22); the routes
	// that need Node's runtime defer without it.
	Node func(ctx context.Context, body *jsonx.Object) (*jsonx.Object, error)
	// NodeLong is Node with no deadline of its own, for an op whose work
	// grows with the workspace: rollback-files restores a snapshot, and
	// the 10s deadline cut a real project's rollback off half done, then
	// sent the route to Node to run it all again. nil = Node.
	NodeLong func(ctx context.Context, body *jsonx.Object) (*jsonx.Object, error)
	// SideChatCreated hears of a chat opened beside a coding agent's session
	// before anything is broadcast about it (package sidechat).
	SideChatCreated func(threadID string)
	// Busy (B24, ALMA_GO_TURNS=1) is the Go registry's view of a running
	// generation, or (B26) of a send Go forwarded whose prepare has not
	// ended: a rollback or a version switch of such a thread goes to Node,
	// as on a busy thread, without asking Node first. nil = Node's check
	// alone.
	Busy func(threadID string) bool
	// OverlayLive splices active in-memory assistant parts and exact
	// (streamEpoch, streamSeq) watermarks into GET /api/threads/:id replies,
	// reporting whether any message row was updated.
	OverlayLive func(threadID string, thread *jsonx.Object) bool
	// BusyIDs (B29, ALMA_GO_TURNS=1) is every thread Busy holds: batch
	// delete's skip list. nil = the route defers to Node.
	BusyIDs func() []string
	// BeginWrite (B30, ALMA_GO_TURNS=1) decides "idle" and opens a Go write
	// on the thread in one step (genreg.BeginWrite): the notice row. nil =
	// Node writes it (B29).
	BeginWrite func(threadID string) (end func(), ok bool)
	// NodeLessTurn and InjectParts (G453, turns.Runner): the Node-less turn
	// a send-photo/send-document/send-voice targets while it streams. nil =
	// such requests while the thread generates defer to Node.
	NodeLessTurn func(threadID string) (storageID string, ok bool)
	InjectParts  func(threadID, storageID string, raw []byte) bool
	// LocalGen reports whether threadID's running generation in genreg is a
	// Node-less Go turn (including after streaming ends, e.g. finalizing or
	// retry backoff, when Node holds no inflightAssistantMessages entry).
	LocalGen func(threadID string) bool
	// AwaitLiveRow waits until the active Go turn streaming storageID in
	// threadID has committed its first assistant row to SQLite.
	AwaitLiveRow func(ctx context.Context, threadID, storageID string)
	// CompactManual (G454, the server): POST /api/threads/:id/compact for
	// a thread that exists, with the body's model ("" none): the status and
	// answer, or why it stays Node's. nil = Node's.
	CompactManual func(ctx context.Context, threadID, model string) (status int, answer *jsonx.Object, why string)
	// SnapshotWidget persists an HTML file + companion local assets into the
	// local cards store for POST /api/threads/:threadId/send-widget.
	SnapshotWidget func(ctx context.Context, threadID, existingID, filePath, title, desc string, assets []string) (cardID string, version int, finalTitle, finalDesc, rewrittenHTML string, err error)
	// GoOwned (B26, ALMA_GO_TURNS=1): a Go turn owns the thread's running
	// generation (Go writes its rows), so GET /api/threads/:id is served
	// here while it generates. nil = such a read defers to Node.
	GoOwned func(threadID string) bool
	// StopNodeLess stops a Node-less Go turn (MarkLocal) on threadID before
	// deleting the thread so the turn never keeps streaming or mutating disk
	// after Node's deleteThreadCore removes the SQLite row. nil = none.
	StopNodeLess func(threadID string) bool
	// ShadowGet (contract runs only, ALMA_CT_SHADOW_READS=1) reads Node's
	// answer to a route, to compare a while-generating read Go served.
	ShadowGet func(ctx context.Context, path string) (int, []byte, error)
	// NodeIdle (G19 lazy Node) reports a Node child not started yet: the
	// shadow compare is skipped then, since asking would start Node for
	// a check only (G7 part 5). nil = never idle.
	NodeIdle func() bool
	// KillThread (G22) kills the thread's sessions in Go's terminal
	// manager, for a delete cleaned up in Go while Node is idle. nil = Go
	// owns no terminals (Node's own die with Node's child).
	KillThread func(threadID string)
	// ArchiveForget removes the Markdown archives of chats that leave
	// Recently Deleted for good, and ArchiveSoon writes a restored chat's
	// again (package archiver). nil = Node has the archiver.
	ArchiveForget func(threadIDs ...string)
	ArchiveSoon   func(threadID string)
	// ThreadBotAuthor returns the active botAuthor metadata object for an
	// assistant message inserted into threadID, or nil for default non-room turns.
	ThreadBotAuthor func(ctx context.Context, threadID string) *jsonx.Object
	// BotAuthorByID returns the botAuthor metadata object for an explicit botId
	// (nil for unknown or default Alma). Used when a Bot Room notice speaks as
	// a specific bot.
	BotAuthorByID func(ctx context.Context, botID string) *jsonx.Object
	// Tasks (B51) is go-bridge(b35) op "list": taskManager's records as
	// JSON.stringify text. nil = GET agent-crew with runs defers.
	Tasks func(ctx context.Context) (string, error)
	// TaskByToolCall looks up a spawned subagent Task by (parentMessageId,
	// parentToolCallId) so FixStuckToolStates includes the taskId and
	// TaskOutput await instructions when a foreground Task times out.
	TaskByToolCall func(messageID, toolCallID string) (StuckTaskInfo, bool)
	// DataDir is Node's app.getPath('userData'): the default workspace's
	// path for prompt-app execute (B96) and send-photo's gallery_cache (B97).
	// "" = both defer.
	DataDir string
	// LeadChildren returns direct Alma child thread IDs for an Alma lead from
	// leads.json (active or archived), combined with SQLite metadata.leadParentId
	// during status cascades (X: @CaptainXTop).
	LeadChildren func(parentID string) []string
	// IsLeadThread reports whether threadID is an active Alma lead thread.
	IsLeadThread func(threadID string) bool
	// AttachLeadChild attaches a newly created Alma child thread to an active
	// Alma lead in leads.json (best effort).
	AttachLeadChild func(ctx context.Context, leadThreadID, childThreadID string)
	// PublicPort (B97) is Node's this.port, in the gallery cache URL.
	PublicPort int
	// ImageNet (go-bridge imagegen) sends an image generation's provider
	// call; nil leaves image generation to Node.
	ImageNet *providers.Streamer
	// Production (B97) is NODE_ENV === 'production' (Node's environment is
	// Go's): Node registers no inject-test-message route then.
	Production bool
	// Titles (go-bridge(title)) runs auto titles and regenerate-title; nil
	// = both stay in Node.
	Titles *Titles
	// PersistImages and Reindex (S4a, turn_user.go; server.go wires
	// turns.PersistUIMessageImages and msgindex.Reindex): nil = a Go turn's
	// user row is saved by Node.
	PersistImages func(stored []byte) ([]byte, bool)
	Reindex       func(ctx context.Context, db *sql.DB, id string) (bool, error)
	// TrashIndex (G23, trash_routes.go) rebuilds a restored chat's FTS
	// entries and reference links; nil = Node restores.
	TrashIndex *TrashIndex
	// IdleTimeClues (G23, g23rt.go) reads a message's time clues in Go
	// while Node is idle; false = Node reads it. nil = always Node.
	IdleTimeClues func(ctx context.Context, id string) bool
	// IdleLoopWritten (G50, g23rt.go) is threads-rt loop-written's
	// looping set and timer in Go while Node is idle: false when Go's loop
	// timer is not running (Node's has the loops). nil = Node's.
	IdleLoopWritten func(threadID string, active, written bool) bool
	// LoopsOwned (G208) is whether Go's loop timer holds the loops whether
	// Node runs or not: loop-written is then Go's with Node up too. nil =
	// only while Node is idle.
	LoopsOwned func() bool
	// LoopDeferred (G208) is told of a loop write Go gave to Node, so Go's
	// timer finds Node's write. nil = none.
	LoopDeferred func(threadID string)
	// IdleGauge (G23) is threads-rt context-gauge answered in Go while
	// Node is idle; nil = Node's, with why as a fixed phrase (G358).
	IdleGauge func(ctx context.Context, threadID, providerID, modelID string) (*jsonx.Object, string)
	// ACPLiveContext returns a live Go-hosted ACP session's latest measured
	// context usage for GET /api/threads/:threadId/context-usage.
	ACPLiveContext func(threadID, providerID, modelID string) (used int, inflight bool, ok bool)
	// MemoryEvent (G23, g23inject.go) broadcasts on Go's /ws/memory
	// (broadcastToClients); nil = Go does not serve it.
	MemoryEvent func(typ string, data any)
	// Slugs (turn begin S1) generates a first turn's session-workspace
	// slug; nil = Node does.
	Slugs *toolgen.Service
	// Worktrees (turn begin S3) makes a first turn's auto worktree; nil =
	// Node does.
	Worktrees *Worktrees
	// Goals (go-bridge(goal)) runs a goal's end-of-turn evaluation; nil =
	// it stays in Node.
	Goals *Goals
	// ActivateIdle (G23, g23activate.go) reports an idle Node child with no
	// enabled plugin: a thread's activation is Go's then. nil = Node's.
	ActivateIdle func(ctx context.Context) bool

	active activeState

	// aa is the auto-archive sweep's kick (autoarchive.go).
	aa aaClock
	// RemoveWorktree (G336) is gitService.deleteWorktree(parentPath,
	// worktreePath, false): git worktree remove without --force, run in
	// the parent. nil = no worktree cleanup sweep.
	RemoveWorktree func(ctx context.Context, parentPath, worktreePath string) error
	// wtc is the worktree cleanup sweep's kick (worktreecleanup.go).
	wtc aaClock
	// ACPCommands (G397) is getACPCommands past its checks: the thread's
	// agent opened by the Go ACP host and the slash commands it gave (a
	// JSON array); ok false leaves the request to Node.
	ACPCommands func(ctx context.Context, db *sql.DB, threadID, providerID string, provider *jsonx.Object) (cmds any, ok bool)

	sent sentLists // the last chat lists sent to clients that take a difference
}

var threadsTable = &dbrow.Table{Name: "chat_threads", Cols: []dbrow.Col{
	{Key: "id", Name: "id", Kind: dbrow.Text, NotNull: true},
	{Key: "title", Name: "title", Kind: dbrow.Text, NotNull: true},
	{Key: "model", Name: "model", Kind: dbrow.Text},
	{Key: "tools", Name: "tools", Kind: dbrow.JSON},
	{Key: "toolsCompactView", Name: "tools_compact_view", Kind: dbrow.Bool},
	{Key: "promptAppId", Name: "prompt_app_id", Kind: dbrow.Text},
	{Key: "workspaceId", Name: "workspace_id", Kind: dbrow.Text},
	{Key: "artifactWorkspaceId", Name: "artifact_workspace_id", Kind: dbrow.Text},
	{Key: "isGenerating", Name: "is_generating", Kind: dbrow.Bool},
	{Key: "isFavorited", Name: "is_favorited", Kind: dbrow.Bool},
	{Key: "isFavoritePinned", Name: "is_favorite_pinned", Kind: dbrow.Bool},
	{Key: "favoritePinnedOrder", Name: "favorite_pinned_order", Kind: dbrow.Int},
	{Key: "sidebarPinSlot", Name: "sidebar_pin_slot", Kind: dbrow.Int},
	{Key: "isIncognito", Name: "is_incognito", Kind: dbrow.Bool},
	{Key: "enableArtifacts", Name: "enable_artifacts", Kind: dbrow.Bool},
	{Key: "parentThreadId", Name: "parent_thread_id", Kind: dbrow.Text},
	{Key: "reasoningEffort", Name: "reasoning_effort", Kind: dbrow.Text},
	{Key: "fastMode", Name: "fast_mode", Kind: dbrow.Bool},
	{Key: "skillIds", Name: "skill_ids", Kind: dbrow.JSON},
	{Key: "metadata", Name: "metadata", Kind: dbrow.JSON},
	{Key: "createdAt", Name: "created_at", Kind: dbrow.Text, NotNull: true},
	{Key: "updatedAt", Name: "updated_at", Kind: dbrow.Text, NotNull: true},
}}

var messagesTable = &dbrow.Table{Name: "chat_messages", Cols: []dbrow.Col{
	{Key: "id", Name: "id", Kind: dbrow.Text, NotNull: true},
	{Key: "threadId", Name: "thread_id", Kind: dbrow.Text, NotNull: true},
	{Key: "parentId", Name: "parent_id", Kind: dbrow.Text},
	{Key: "slotId", Name: "slot_id", Kind: dbrow.Text},
	{Key: "depth", Name: "depth", Kind: dbrow.Int, NotNull: true},
	{Key: "parentToolCallId", Name: "parent_tool_call_id", Kind: dbrow.Text},
	{Key: "message", Name: "message", Kind: dbrow.JSON, NotNull: true},
	{Key: "timestamp", Name: "timestamp", Kind: dbrow.Text, NotNull: true},
	{Key: "metadata", Name: "metadata", Kind: dbrow.JSON},
	{Key: "createdAt", Name: "created_at", Kind: dbrow.Text, NotNull: true},
	{Key: "updatedAt", Name: "updated_at", Kind: dbrow.Text, NotNull: true},
}}

// listOrder is getAllThreads' WHERE/ORDER BY (the same SQL, so ties keep
// SQLite's order).
const listOrder = `WHERE "prompt_app_id" IS NULL ORDER BY "is_favorited" DESC, "is_favorite_pinned" DESC, "favorite_pinned_order" DESC, "updated_at" DESC`

// loneSurrogate matches a \uD800-\uDFFF escape: JSON.parse keeps a lone
// surrogate that Go's decoder replaces, so a body (or a stored document
// that would be written back) carrying one stays Node's.
var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// strictISO is new Date().toISOString() output, whose localeCompare order
// is its byte order.
var strictISO = lazyre.New(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)

// Register adds the group's routes, in Express's order.
func Register(r *router.Registry, s *Service) {
	r.Handle(http.MethodGet, "/api/threads", Group, false, s.list)
	r.Handle(http.MethodPost, "/api/threads", Group, true, s.create)
	r.Handle(http.MethodPut, "/api/threads/:id", Group, true, s.update)
	r.Handle(http.MethodPut, "/api/threads/:id/sidebar-pin", Group, true, s.sidebarPin)
	r.Handle(http.MethodGet, "/api/threads/:threadId/messages", Group, false, s.messages)
	r.Handle(http.MethodGet, "/api/threads/:threadId/subagent-messages", Group, false, s.subagentMessages)
	r.Handle(http.MethodPost, "/api/messages/:messageId/switch-version", Group, true, s.switchVersion)
	r.Handle(http.MethodDelete, "/api/messages/:messageId", Group, false, s.deleteMessage)
	registerDedupe(r, s)
	registerSideChats(r, s)
	registerB8(r, s)
	registerSearch(r, s)
	registerMessageSearch(r, s)
	registerB22(r, s)
	registerTurns(r, s)
	registerB29(r, s)
	registerB35(r, s)
	registerB45(r, s)
	registerPats(r, s)
	registerReadSync(r, s)
	registerB46(r, s)
	registerB47(r, s)
	registerB49(r, s)
	registerContextImages(r, s) // G184
	registerB51(r, s)
	registerB97(r, s)
	registerB99(r, s)
	registerTitle(r, s)
	registerTrash(r, s) // G23: Recently Deleted
}

func (s *Service) db() (*sql.DB, error) {
	if s == nil || s.DB == nil || s.DB() == nil {
		return nil, httpx.ErrDefer
	}
	return s.DB(), nil
}

// writeDB is db() for a write: it also needs Node's broadcast.
func (s *Service) writeDB() (*sql.DB, error) {
	if s == nil || s.ThreadSync == nil {
		return nil, httpx.ErrDefer
	}
	return s.db()
}

// broadcast is broadcastThreadSync(type, data); a failure is logged (the
// row is committed, as in Node when a socket send fails).
func (s *Service) broadcast(ctx context.Context, typ string, data any) {
	if err := s.ThreadSync(ctx, typ, data); err != nil {
		log.Printf("[threads-http] broadcast %s: %v", typ, err)
	}
}

// errDefer inside a write transaction rolls it back and defers.
var errDefer = httpx.ErrDefer

// writeTx runs fn in one BEGIN IMMEDIATE transaction on a connection with
// foreign_keys on, as Node's connection runs. Any error rolls back and
// leaves the request to Node (nothing was written): an SQL failure's 500
// text is better-sqlite3's, which this port does not reproduce.
func writeTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return errDefer
	}
	defer conn.Close()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return errDefer
	}
	defer tx.Rollback() //nolint:errcheck
	if err := fn(tx); err != nil {
		if !errors.Is(err, errDefer) {
			log.Printf("[threads-http] deferring after %v", err)
		}
		return keepWhy(err)
	}
	if err := tx.Commit(); err != nil {
		return errDefer
	}
	return nil
}

// dbtx is what the read and write helpers need from a transaction:
// *sql.Tx (writeTx) or readTx's connTx.
type dbtx interface {
	Exec(string, ...any) (sql.Result, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	Query(string, ...any) (*sql.Rows, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// readTx is one read transaction (a consistent snapshot).
//
// It is BEGIN … ROLLBACK on a pooled connection rather than a *sql.Tx:
// database/sql gives every Tx, and every Rows inside one, a goroutine
// that waits on the transaction's context and is woken by a channel close
// when it ends. On a list or a thread read those wakeups (an idle thread
// signalled each time) were a quarter of the request's CPU. Queries here
// run under a context that is never cancelled, so no Rows starts one; a
// read is a few milliseconds and finishes even when the client leaves.
func readTx(_ context.Context, db *sql.DB, fn func(tx dbtx) error) error {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return errDefer
	}
	defer conn.Close() //nolint:errcheck
	if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
		return errDefer
	}
	ferr := fn(connTx{conn})
	if _, err := conn.ExecContext(ctx, "ROLLBACK"); err != nil {
		// Never hand a connection still inside a transaction back to the pool.
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		return errDefer
	}
	if ferr != nil {
		return keepWhy(ferr)
	}
	return nil
}

// keepWhy is the deferral a transaction hands back: fn's own when it is
// one (its fixed why reaches the Node wake reason, G360), else errDefer.
func keepWhy(err error) error {
	if errors.Is(err, errDefer) {
		return err
	}
	return errDefer
}

// connTx runs a transaction's statements on its connection.
type connTx struct{ c *sql.Conn }

func (t connTx) Exec(q string, args ...any) (sql.Result, error) {
	return t.c.ExecContext(context.Background(), q, args...)
}
func (t connTx) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return t.c.ExecContext(ctx, q, args...)
}
func (t connTx) Query(q string, args ...any) (*sql.Rows, error) {
	return t.c.QueryContext(context.Background(), q, args...)
}
func (t connTx) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return t.c.QueryContext(ctx, q, args...)
}
func (t connTx) QueryRow(q string, args ...any) *sql.Row {
	return t.c.QueryRowContext(context.Background(), q, args...)
}
func (t connTx) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	return t.c.QueryRowContext(ctx, q, args...)
}

// query is req.query under Express 5's "simple" parser (querystring) for
// the inputs both read the same way; anything else (a repeated key — an
// array in Express —, ';', invalid UTF-8, 1000+ pairs) is ok=false.
func query(r *http.Request) (map[string]string, bool) {
	raw := r.URL.RawQuery
	if strings.Count(raw, "&") >= 999 || strings.Contains(raw, ";") {
		return nil, false
	}
	vals, err := url.ParseQuery(raw)
	if err != nil {
		return nil, false
	}
	out := map[string]string{}
	for k, v := range vals {
		if len(v) != 1 || !utf8.ValidString(k) || !utf8.ValidString(v[0]) {
			return nil, false
		}
		out[k] = v[0]
	}
	return out, true
}

// jsonBody is express.json's object body, or ok=false (defer).
func jsonBody(r *http.Request, body []byte, over bool) (*jsonx.Object, bool) {
	in, ok := httpx.JSONBody(r, body, over)
	if !ok || loneSurrogate.Match(body) {
		return nil, false
	}
	return in, true
}

// ---- reads ---------------------------------------------------------------

// isCronThread is server.ts isCronThread.
func isCronThread(t *jsonx.Object) (bool, error) {
	if jsonx.Truthy(metaField(t, "isCron")) {
		return true, nil
	}
	title, ok := t.Val("title").(string)
	if !ok {
		return false, errDefer // t.title.startsWith: a TypeError in Node
	}
	return strings.HasPrefix(title, "⏰ Cron:"), nil
}

func metaField(t *jsonx.Object, k string) any {
	m := t.Val("metadata")
	if r, ok := m.(jsonx.Raw); ok {
		v, _ := jsonx.RawField(r, k)
		return v
	}
	if meta, ok := jsonx.AsObject(m); ok {
		return meta.Val(k)
	}
	return nil
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	q, ok := query(r)
	if !ok {
		return httpx.ErrDefer
	}
	if ids, has := q["ids"]; has && ids != "" {
		var list []any
		for _, id := range strings.Split(ids, ",") {
			if id != "" {
				list = append(list, id)
			}
		}
		if len(list) == 0 {
			httpx.JSON(w, r, 200, []any{})
			return nil
		}
		if len(list) > 30000 {
			return httpx.ErrDefer // past SQLite's host-parameter limit: Node's 500
		}
		rows, err := threadsTable.AllRaw(db, `WHERE "id" IN (?`+strings.Repeat(", ?", len(list)-1)+`) AND `+botlane.NotLane(""), list...)
		if err != nil {
			return httpx.ErrDefer
		}
		httpx.JSON(w, r, 200, rows)
		return nil
	}

	var out []any
	err = readTx(r.Context(), db, func(tx dbtx) error {
		var rows []any
		var err error
		if q["fields"] == "list" {
			rows, err = listItems(tx)
		} else {
			var sorted bool
			if rows, sorted, err = listRows(tx, threadsTable.Columns()); err == nil && !sorted {
				rows, err = threadsTable.AllRaw(tx, listOrder)
			}
		}
		if err != nil {
			return err
		}
		var mapped map[string]bool
		if q["showExternal"] != "true" {
			if mapped, err = channelThreadIDs(tx); err != nil {
				return err
			}
		}
		out = []any{}
		for _, v := range rows {
			t := v.(*jsonx.Object)
			if jsonx.Truthy(metaField(t, "teamChannel")) || metaField(t, "botLane") != nil || metaField(t, sidechat.Key) != nil {
				continue
			}
			if id, _ := t.Val("id").(string); mapped[id] {
				continue
			}
			cron, err := isCronThread(t)
			if err != nil {
				return err
			}
			// includeCron=true (alma threads --cron): the cron-run threads
			// too, so a plugin can find their ids (Discord: Lutra.x). A run
			// the person wrote in is a chat of theirs: always listed.
			if !cron || q["includeCron"] == "true" || jsonx.Truthy(metaField(t, "cronFollowUp")) {
				out = append(out, t)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if q["delta"] == "1" {
		s.sendList(w, r, out)
		return nil
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

// listItems is getThreadListItems: getAllThreads with metadata minus
// activePath and savedTails (json_remove, when the text is valid JSON).
func listItems(tx dbtx) ([]any, error) {
	cols := strings.Replace(threadsTable.Columns(), `"metadata"`,
		`CASE WHEN json_valid("metadata") THEN json_remove("metadata", '$.activePath', '$.savedTails') ELSE "metadata" END`, 1)
	if out, sorted, err := listRows(tx, cols); err != nil || sorted {
		return out, err
	}
	rows, err := tx.Query(`SELECT ` + cols + ` FROM "chat_threads" ` + listOrder)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []any{}
	for rows.Next() {
		o, err := threadsTable.ScanRaw(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func channelThreadIDs(tx dbtx) (map[string]bool, error) {
	rows, err := tx.Query(`SELECT thread_id FROM channel_mappings WHERE COALESCE(attached, 0) = 0`) // a /continue chat's desktop thread stays listed
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var v any
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		if s, ok := v.(string); ok {
			out[s] = true // a non-text thread_id never equals a string id in a JS Set
		}
	}
	return out, rows.Err()
}

func (s *Service) messages(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	q, ok := query(r)
	if !ok {
		return httpx.ErrDefer
	}
	threadID := router.Param(r, "threadId")
	if q["page"] != "1" {
		rows, err := messagesTable.AllRaw(db, `WHERE "thread_id" = ? ORDER BY "timestamp" ASC`, threadID)
		if err != nil {
			return httpx.ErrDefer
		}
		httpx.JSON(w, r, 200, rows)
		return nil
	}
	limit, offset := 20.0, 0.0
	if v, has := q["limit"]; has {
		limit = jsonx.StringToNumber(v)
	}
	if v, has := q["offset"]; has {
		offset = jsonx.StringToNumber(v)
	}
	if !safeInt(limit) || limit < 1 || limit > 100 || !safeInt(offset) || offset < 0 {
		httpx.Error(w, r, 400, "limit must be 1–100 and offset a nonnegative integer")
		return nil
	}
	var page *jsonx.Object
	notFound := false
	err = readTx(r.Context(), db, func(tx dbtx) error {
		t, err := threadsTable.One(tx, `WHERE "id" = ?`, threadID)
		if err != nil {
			return err
		}
		if t == nil {
			notFound = true
			return nil
		}
		page, err = messagePage(tx, t, threadID, int(offset), int(limit))
		return err
	})
	if err != nil {
		return err
	}
	if notFound {
		httpx.Error(w, r, 404, "Thread not found")
		return nil
	}
	total := int(page.Val("total").(float64))
	next := min(total, int(offset)+int(limit))
	page.Set("offset", offset)
	page.Set("limit", limit)
	page.Set("hasMore", next < total)
	if next < total {
		page.Set("nextOffset", float64(next))
	} else {
		page.Set("nextOffset", nil)
	}
	httpx.JSON(w, r, 200, page)
	return nil
}

func safeInt(f float64) bool {
	return f == float64(int64(f)) && f <= 1<<53-1 && f >= -(1<<53-1)
}

// messagePage is getMessagePageByThreadId (t is the thread's row).
func messagePage(tx dbtx, t *jsonx.Object, threadID string, offset, limit int) (*jsonx.Object, error) {
	page := jsonx.NewObject()
	if path, ok := metaField(t, "activePath").([]any); ok {
		var ids []string
		for _, v := range path {
			if s, ok := v.(string); ok {
				ids = append(ids, s)
			}
		}
		lo, hi := min(offset, len(ids)), min(offset+limit, len(ids))
		pageIDs := ids[lo:hi]
		byID := map[string]any{}
		if len(pageIDs) > 0 {
			args := []any{threadID}
			for _, id := range pageIDs {
				args = append(args, id)
			}
			rows, err := messagesTable.AllRaw(tx, `WHERE "thread_id" = ? AND "id" IN (?`+strings.Repeat(", ?", len(pageIDs)-1)+`)`, args...)
			if err != nil {
				return nil, err
			}
			for _, v := range rows {
				byID[v.(*jsonx.Object).Val("id").(string)] = v
			}
		}
		msgs, missing := []any{}, []any{}
		for _, id := range pageIDs {
			if m, ok := byID[id]; ok {
				msgs = append(msgs, m)
			} else {
				missing = append(missing, id)
			}
		}
		page.Set("messages", msgs)
		page.Set("total", float64(len(ids)))
		page.Set("scope", "active-path")
		page.Set("missingMessageIds", missing)
		return page, nil
	}
	var total int64
	if err := tx.QueryRow(`SELECT count(*) FROM "chat_messages" WHERE "thread_id" = ? AND "parent_tool_call_id" IS NULL`, threadID).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := messagesTable.AllRaw(tx, `WHERE "thread_id" = ? AND "parent_tool_call_id" IS NULL ORDER BY "timestamp" ASC, "id" ASC LIMIT ? OFFSET ?`, threadID, limit, offset)
	if err != nil {
		return nil, err
	}
	page.Set("messages", rows)
	page.Set("total", float64(total))
	page.Set("scope", "stored-versions")
	page.Set("missingMessageIds", []any{})
	return page, nil
}

func (s *Service) subagentMessages(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	rows, err := messagesTable.AllRaw(db, `WHERE "thread_id" = ? AND "parent_tool_call_id" IS NOT NULL ORDER BY "timestamp"`, router.Param(r, "threadId"))
	if err != nil {
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, 200, rows)
	return nil
}

// ---- writes --------------------------------------------------------------

// rawMetadataOK reports whether chat_threads.metadata of id can be parsed
// and written back as Node would (no lone-surrogate escape JSON.parse keeps).
func rawMetadataOK(tx dbtx, id string) (bool, error) {
	var raw sql.NullString
	err := tx.QueryRow(`SELECT "metadata" FROM "chat_threads" WHERE "id" = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return !loneSurrogate.MatchString(raw.String), nil
}

// spreadBase is {...(v || {})} for an object to merge into: ok=false for a
// value whose spread this port does not reproduce (a non-empty string or
// an array spreads its indices).
func spreadBase(v any) (*jsonx.Object, bool) {
	if raw, ok := v.(jsonx.Raw); ok {
		if raw == "{}" {
			return jsonx.NewObject(), true
		}
		parsed, err := jsonx.Parse([]byte(raw))
		if err != nil {
			return nil, false
		}
		v = parsed
	}
	if o, ok := jsonx.AsObject(v); ok {
		return o.Clone(), true
	}
	if !jsonx.Truthy(v) {
		return jsonx.NewObject(), true
	}
	switch v.(type) {
	case bool, float64:
		return jsonx.NewObject(), true // spreading true or a number copies nothing
	}
	return nil, false
}

// spreadInto is {...dst, ...src}.
func spreadInto(dst *jsonx.Object, src any) bool {
	switch x := src.(type) {
	case nil, bool, float64:
		return true
	case string:
		return x == ""
	case *jsonx.Object:
		for _, k := range x.Keys() {
			dst.Set(k, x.Val(k))
		}
		return true
	}
	return false
}

// keepKnownPath is updateThread's activePath guard: an entry with no
// message row in the thread is dropped (path assignment keeps the key's
// place).
func keepKnownPath(tx dbtx, threadID string, meta *jsonx.Object) error {
	path, ok := meta.Val("activePath").([]any)
	if !ok || len(path) == 0 {
		return nil
	}
	rows, err := tx.Query(`SELECT "id" FROM "chat_messages" WHERE "thread_id" = ?`, threadID)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		known[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	kept := []any{}
	var dropped []string
	for _, v := range path {
		if s, ok := v.(string); ok && known[s] {
			kept = append(kept, v)
		} else {
			dropped = append(dropped, jsonx.ToString(v))
		}
	}
	if len(dropped) > 0 {
		log.Printf("[updateThread] Thread %s: refused %d activePath entries with no message row", threadID, len(dropped))
		meta.Set("activePath", kept)
	}
	return nil
}

// updateSet is the SET list of db.update(chatThreads).set(updates): the
// table's properties in column order. A json column takes any value
// (Drizzle JSON.stringifies it; null binds NULL); the others go through
// dbrow.ToDriver.
func updateSet(updates *jsonx.Object) (string, []any, error) {
	var sets []string
	var args []any
	for _, c := range threadsTable.Cols {
		v, ok := updates.Get(c.Key)
		if !ok {
			continue
		}
		var dv any
		if c.Kind == dbrow.JSON && v != nil {
			dv = string(jsonx.Marshal(v))
		} else {
			var err error
			if dv, err = dbrow.ToDriver(c, v); err != nil {
				return "", nil, err
			}
		}
		sets = append(sets, `"`+c.Name+`" = ?`)
		args = append(args, dv)
	}
	return strings.Join(sets, ", "), args, nil
}

func workspaceExists(tx dbtx, id string) (bool, error) {
	var one int
	err := tx.QueryRow(`SELECT 1 FROM "workspaces" WHERE "id" = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// updateRow is databaseService.updateThread(id, updates, {skipUpdatedAt})
// inside tx: nil row, the thread does not exist.
func updateRow(tx dbtx, id string, updates *jsonx.Object, skipUpdatedAt bool) (*jsonx.Object, error) {
	return updateRowArt(tx, id, updates, skipUpdatedAt, "")
}

// updateRowArt is updateRow that makes the artifact workspace turning
// artifacts on needs under artDir (G229); "" leaves that to Node.
func updateRowArt(tx dbtx, id string, updates *jsonx.Object, skipUpdatedAt bool, artDir string) (*jsonx.Object, error) {
	if updates.Has("id") {
		return nil, errDefer // renaming the primary key: RETURNING reads the new id
	}
	existing, err := threadsTable.One(tx, `WHERE "id" = ?`, id)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		plainFast(existing, updates)
	}
	if m, has := updates.Get("metadata"); has && existing != nil {
		ok, err := rawMetadataOK(tx, id)
		if err != nil || !ok {
			return nil, errDefer
		}
		merged, ok := spreadBase(existing.Val("metadata"))
		if !ok || !spreadInto(merged, m) {
			return nil, errDefer
		}
		if err := keepKnownPath(tx, id, merged); err != nil {
			return nil, err
		}
		updates.Set("metadata", merged)
	}
	if updates.Val("enableArtifacts") == true && existing != nil {
		ws, _ := existing.Val("artifactWorkspaceId").(string)
		ok := ws != ""
		if ok {
			if ok, err = workspaceExists(tx, ws); err != nil {
				return nil, err
			}
		}
		if !ok {
			title, named := existing.Val("title").(string)
			if artDir == "" || !named {
				return nil, errDefer // createArtifactWorkspace: a directory and a workspaces row
			}
			ws, err := createArtifactWorkspace(tx, artDir, "Artifacts - "+title) // G229
			if err != nil {
				return nil, err
			}
			updates.Set("artifactWorkspaceId", ws)
		}
	}
	if !skipUpdatedAt {
		updates.Set("updatedAt", dbrow.Now())
	}
	set, args, err := updateSet(updates)
	if err != nil {
		return nil, err
	}
	if set == "" {
		return nil, errDefer // Drizzle: "No values to set"
	}
	res, err := tx.Exec(`UPDATE "chat_threads" SET `+set+` WHERE "id" = ?`, append(args, id)...)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return nil, err
	}
	return threadsTable.One(tx, `WHERE "id" = ?`, id)
}

func (s *Service) update(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	in, ok := jsonBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	db, err := s.writeDB()
	if err != nil {
		return err
	}
	id := router.Param(r, "id")
	skip := jsonx.Truthy(in.Val("skipUpdatedAt"))
	updates := in.Clone()
	updates.Delete("skipUpdatedAt")
	updates.Delete("sidebarPinSlot") // the dedicated sidebar-pin route sets it
	var row *jsonx.Object
	var cascaded []*jsonx.Object
	windowsChanged := false
	if err := writeTx(r.Context(), db, func(tx *sql.Tx) (err error) {
		existing, err := threadsTable.One(tx, `WHERE "id" = ?`, id)
		if err != nil {
			return err
		}
		prevStatus := "inbox"
		if existing != nil {
			prevStatus = metaGtdStatus(existing.Val("metadata"))
		}
		clearManualCascadeProvenance(existing, prevStatus, updates)
		if err := markTitleByUser(tx, id, updates); err != nil {
			return err
		}
		row, err = updateRowArt(tx, id, updates, skip, s.artifactDir())
		if err != nil || row == nil || existing == nil {
			return err
		}
		windowsChanged = chatWindows(existing) != chatWindows(row)
		newStatus := metaGtdStatus(row.Val("metadata"))
		if prevStatus != newStatus {
			cascaded, err = applyLeadStatusCascadeTx(tx, id, prevStatus, newStatus, s.LeadChildren, s.Busy, "")
			if err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if row == nil {
		httpx.Error(w, r, 404, "Thread not found")
		return nil
	}
	s.broadcast(r.Context(), "thread_updated", row)
	if windowsChanged {
		// The ring on a phone follows a window set for this chat, as it does
		// one set on the model.
		s.broadcast(r.Context(), "providers_changed", jsonx.NewObject())
	}
	for _, childRow := range cascaded {
		s.broadcast(r.Context(), "thread_updated", childRow)
	}
	httpx.JSON(w, r, 200, row)
	return nil
}

// chatWindows is the row's own context windows (metadata.contextWindows) as
// stored, "" when it has none.
func chatWindows(row *jsonx.Object) string {
	m, ok := jsonx.AsObject(row.Val("metadata"))
	if !ok || m == nil || !m.Has("contextWindows") {
		return ""
	}
	return string(jsonx.Marshal(m.Val("contextWindows")))
}

// markTitleByUser: a title set through PUT is the person's (a rename,
// `alma thread rename`); auto titles write the row directly. The sidebar's
// filter of chats never renamed reads metadata.titleByUser (Discord: Been).
func markTitleByUser(tx dbtx, id string, updates *jsonx.Object) error {
	t, ok := updates.Val("title").(string)
	if !ok || strings.TrimSpace(t) == "" {
		return nil
	}
	ex, err := threadsTable.One(tx, `WHERE "id" = ?`, id)
	if err != nil || ex == nil || ex.Val("title") == t {
		return err
	}
	meta := jsonx.NewObject()
	if m, has := updates.Get("metadata"); has {
		o, isObj := m.(*jsonx.Object)
		if !isObj {
			return nil
		}
		meta = o.Clone()
	}
	meta.Set("titleByUser", true)
	updates.Set("metadata", meta)
	return nil
}

func (s *Service) sidebarPin(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	in, ok := jsonBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	db, err := s.writeDB()
	if err != nil {
		return err
	}
	// parseSidebarPinSlot: null, or an integer 1..3.
	var slot any
	switch v := in.Val("slot").(type) {
	case nil:
		if !in.Has("slot") {
			httpx.Error(w, r, 400, "slot must be null or an integer from 1 to 3")
			return nil
		}
	case float64:
		if v != float64(int64(v)) || v < 1 || v > 3 {
			httpx.Error(w, r, 400, "slot must be null or an integer from 1 to 3")
			return nil
		}
		slot = int64(v)
	default:
		httpx.Error(w, r, 400, "slot must be null or an integer from 1 to 3")
		return nil
	}
	id := router.Param(r, "id")
	var thread, replaced *jsonx.Object
	var replacedID any
	if err := writeTx(r.Context(), db, func(tx *sql.Tx) error {
		existing, err := threadsTable.One(tx, `WHERE "id" = ?`, id)
		if err != nil || existing == nil {
			return err
		}
		if slot != nil {
			var occ string
			err := tx.QueryRow(`SELECT id FROM chat_threads WHERE sidebar_pin_slot = ? AND id <> ? LIMIT 1`, slot, id).Scan(&occ)
			switch {
			case errors.Is(err, sql.ErrNoRows):
			case err != nil:
				return err
			default:
				replacedID = occ
			}
			if _, err := tx.Exec(`UPDATE chat_threads SET sidebar_pin_slot = NULL WHERE sidebar_pin_slot = ? AND id <> ?`, slot, id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE chat_threads SET sidebar_pin_slot = ? WHERE id = ?`, slot, id); err != nil {
			return err
		}
		if thread, err = threadsTable.One(tx, `WHERE "id" = ?`, id); err != nil {
			return err
		}
		if replacedID != nil {
			// Node reads it right after its transaction; nothing else writes in between.
			replaced, err = threadsTable.One(tx, `WHERE "id" = ?`, replacedID)
		}
		return err
	}); err != nil {
		return err
	}
	if thread == nil {
		httpx.Error(w, r, 404, "Thread not found")
		return nil
	}
	if replaced != nil {
		s.broadcast(r.Context(), "thread_updated", replaced)
	}
	s.broadcast(r.Context(), "thread_updated", thread)
	out := jsonx.NewObject()
	out.Set("thread", thread)
	out.Set("replacedThreadId", replacedID)
	httpx.JSON(w, r, 200, out)
	return nil
}

var efforts = map[string]bool{"off": true, "low": true, "medium": true, "high": true, "xhigh": true, "max": true, "ultra": true, "persistent": true}

// IsValidReasoningEffort reports whether s is a supported reasoning effort level.
func IsValidReasoningEffort(s string) bool { return efforts[s] }

// projectRunDefaults is getProjectRunDefaults(workspaceId): model and
// reasoningEffort from the project's config (nil/"" when unset).
func projectRunDefaults(tx dbtx, wsID string) (model, effort string, err error) {
	model, effort, _, err = projectRunDefaultsFast(tx, wsID)
	return model, effort, err
}

// projectRunDefaultsFast is projectRunDefaults with the project's Fast
// default (defaultFastMode: true) as well.
func projectRunDefaultsFast(tx dbtx, wsID string) (model, effort string, fast bool, err error) {
	if wsID == "" {
		return "", "", false, nil
	}
	var temp any
	var cfg sql.NullString
	err = tx.QueryRow(`SELECT "is_temporary", "project_config" FROM "workspaces" WHERE "id" = ?`, wsID).Scan(&temp, &cfg)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	if t, ok := temp.(int64); !ok || t == 1 {
		if ok {
			return "", "", false, nil // isTemporary
		}
		return "", "", false, errDefer // Drizzle's Number(v) === 1 on another type
	}
	if !cfg.Valid || cfg.String == "" {
		return "", "", false, nil
	}
	if loneSurrogate.MatchString(cfg.String) {
		return "", "", false, errDefer
	}
	v, perr := jsonx.Parse([]byte(cfg.String))
	if perr != nil {
		return "", "", false, errDefer // JSON.parse may disagree on what is invalid
	}
	p, ok := jsonx.AsObject(v)
	if !ok {
		// null throws (caught: no defaults); other primitives and arrays
		// have no defaultModel/defaultReasoningEffort.
		return "", "", false, nil
	}
	if model, err = cleanText(p.Val("defaultModel"), 200); err != nil {
		return "", "", false, err
	}
	if effort, err = cleanText(p.Val("defaultReasoningEffort"), 20); err != nil {
		return "", "", false, err
	}
	return model, effort, p.Val("defaultFastMode") == true, nil
}

// cleanText is projectCard.ts cleanText: a string's trim, cut to max UTF-16
// units (a cut is left to Node: it may split a surrogate pair).
func cleanText(v any, max int) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", nil
	}
	s = jsonx.TrimJS(s)
	if len(utf16.Encode([]rune(s))) > max {
		return "", errDefer
	}
	return s, nil
}

// defaultWorkspace is settings.general.defaultWorkspaceId when it names an
// existing workspace.
func defaultWorkspace(tx dbtx) (string, error) {
	var raw string
	err := tx.QueryRow(`SELECT "settings_data" FROM "app_settings" WHERE "id" = 'default'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if raw == "" {
		return "", nil
	}
	v, perr := jsonx.Parse([]byte(raw))
	if perr != nil {
		return "", errDefer // Node ignores a parse error; Go's decoder may disagree on which
	}
	settings, _ := jsonx.AsObject(v)
	if settings == nil {
		return "", nil
	}
	general, _ := jsonx.AsObject(settings.Val("general"))
	if general == nil {
		return "", nil
	}
	id := general.Val("defaultWorkspaceId")
	if !jsonx.Truthy(id) {
		return "", nil
	}
	sid, ok := id.(string)
	if !ok {
		return "", errDefer // eq(text, number) matches by affinity
	}
	ok, err = workspaceExists(tx, sid)
	if err != nil || !ok {
		return "", err
	}
	return sid, nil
}

// newChatReasoningEffort is settings.chat.newChatReasoningEffort when it names
// a valid reasoning effort level.
func newChatReasoningEffort(tx dbtx) (string, error) {
	var raw string
	err := tx.QueryRow(`SELECT "settings_data" FROM "app_settings" WHERE "id" = 'default'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if raw == "" {
		return "", nil
	}
	v, perr := jsonx.Parse([]byte(raw))
	if perr != nil {
		return "", errDefer // Node ignores a parse error; Go's decoder may disagree on which
	}
	settings, _ := jsonx.AsObject(v)
	if settings == nil {
		return "", nil
	}
	chat, _ := jsonx.AsObject(settings.Val("chat"))
	if chat == nil {
		return "", nil
	}
	s, ok := chat.Val("newChatReasoningEffort").(string)
	if !ok {
		return "", nil
	}
	s = strings.TrimSpace(s)
	if !efforts[s] {
		return "", nil
	}
	return s, nil
}

func (s *Service) create(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	in, ok := jsonBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	db, err := s.writeDB()
	if err != nil {
		return err
	}
	if !jsonx.Truthy(in.Val("title")) {
		httpx.Error(w, r, 400, "Title is required")
		return nil
	}
	title, ok := in.Val("title").(string)
	if !ok {
		return httpx.ErrDefer // a non-string title: Drizzle/better-sqlite3 coercions
	}
	model := ""
	if m := in.Val("model"); jsonx.Truthy(m) {
		if model, ok = m.(string); !ok {
			return httpx.ErrDefer
		}
	}
	artifacts := jsonx.Truthy(in.Val("enableArtifacts"))
	artDir := s.artifactDir()
	if artifacts && artDir == "" {
		return httpx.ErrDefer // createArtifactWorkspace: a directory and a workspaces row
	}
	headless := in.Val("headless") == true && os.Getenv("ALMA_NODE_HEADLESS_THREAD") != "1"
	if in.Val("headless") == true && !headless {
		return httpx.ErrDefer // `alma run`'s thread: Node sets metadata.headless
	}
	effortIn, _ := in.Val("reasoningEffort").(string)
	threadGroup := parseThreadGroup(in.Val("threadGroup"))
	sideChat := parseSideChat(in.Val(sidechat.Key))
	fromLeadID := ""
	if rawFrom, ok := in.Val("fromThreadId").(string); ok {
		if trimmedFrom := strings.TrimSpace(rawFrom); trimmedFrom != "" && s.IsLeadThread != nil && s.IsLeadThread(trimmedFrom) {
			fromLeadID = trimmedFrom
		}
	}

	var row *jsonx.Object
	var createdID string
	if err := writeTx(r.Context(), db, func(tx *sql.Tx) error {
		wsID, _ := in.Val("workspaceId").(string)
		if wsID != "" {
			ok, err := workspaceExists(tx, wsID)
			if err != nil {
				return err
			}
			if !ok {
				log.Printf("[createThread] workspace %s no longer exists; starting the chat without it", wsID)
				wsID = ""
			}
		}
		if wsID == "" && in.Val("noProject") != true {
			var err error
			if wsID, err = defaultWorkspace(tx); err != nil {
				return err
			}
		}
		pModel, pEffort, pFast, err := projectRunDefaultsFast(tx, wsID)
		if err != nil {
			return err
		}
		if model == "" {
			model = pModel
		}
		id := dbrow.NewID()
		createdID = id
		now := dbrow.Now()
		var modelArg, wsArg, artArg any
		if model != "" {
			modelArg = model
		}
		if wsID != "" {
			wsArg = wsID
		}
		enable := 0
		if artifacts {
			// G229: databaseService.createThread's dedicated artifact workspace.
			if artArg, err = createArtifactWorkspace(tx, artDir, "Artifacts - "+title); err != nil {
				return err
			}
			enable = 1
		}
		// Every column, as Drizzle's insert binds it: the given values,
		// the schema defaults (false, 'medium', {}), NULL for the rest.
		if _, err := tx.Exec(`INSERT INTO "chat_threads" ("id", "title", "model", "tools", "tools_compact_view", "prompt_app_id", "workspace_id", "artifact_workspace_id", "is_generating", "is_favorited", "is_favorite_pinned", "favorite_pinned_order", "sidebar_pin_slot", "is_incognito", "enable_artifacts", "parent_thread_id", "reasoning_effort", "fast_mode", "skill_ids", "metadata", "created_at", "updated_at")
			VALUES (?, ?, ?, NULL, NULL, NULL, ?, ?, 0, 0, 0, NULL, NULL, 0, ?, NULL, 'medium', NULL, NULL, '{}', ?, ?)`,
			id, title, modelArg, wsArg, artArg, enable, now, now); err != nil {
			return err
		}
		initial := ""
		if efforts[effortIn] {
			initial = effortIn
		}
		if initial == "" {
			initial = pEffort
		}
		if initial == "" {
			if initial, err = newChatReasoningEffort(tx); err != nil {
				return err
			}
		}
		if (initial != "" && initial != "medium") || pFast {
			// The project's Fast default rides the same write.
			u := jsonx.NewObject()
			if initial != "" && initial != "medium" {
				u.Set("reasoningEffort", initial)
			}
			if pFast {
				u.Set("fastMode", true)
			}
			if row, err = updateRow(tx, id, u, false); err != nil {
				return err
			}
		} else if row, err = threadsTable.One(tx, `WHERE "id" = ?`, id); err != nil {
			return err
		}
		if row == nil {
			return errDefer
		}
		if headless || threadGroup != nil || sideChat != nil || (fromLeadID != "" && fromLeadID != id) {
			// G230: `alma run` asks for a headless thread; grouped thread
			// creation writes metadata.threadGroup on the same row; threads
			// created inside an active Lead stamp metadata.leadParentId.
			u := jsonx.NewObject()
			meta := jsonx.NewObject()
			if headless {
				meta.Set("headless", true)
			}
			if threadGroup != nil {
				meta.Set("threadGroup", threadGroup)
			}
			if sideChat != nil {
				meta.Set(sidechat.Key, sideChat)
				if parent := sidechat.AgentParent(sideChat); parent != "" {
					run, _ := sidechat.Asked(in.Val(sidechat.RecordKey))
					meta.Set(sidechat.RecordKey, sidechat.Record(parent, 0, run))
				}
			}
			if fromLeadID != "" && fromLeadID != id {
				meta.Set("leadParentId", fromLeadID)
			}
			u.Set("metadata", meta)
			if row, err = updateRow(tx, id, u, false); err != nil {
				return err
			}
			if row == nil {
				return errDefer
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if fromLeadID != "" && createdID != "" && fromLeadID != createdID && s.AttachLeadChild != nil {
		s.AttachLeadChild(r.Context(), fromLeadID, createdID)
	}
	if sideChat != nil && s.SideChatCreated != nil {
		s.SideChatCreated(createdID) // before its thread_created: no client lists it
	}
	s.broadcast(r.Context(), "thread_created", row)
	httpx.JSON(w, r, 201, row)
	return nil
}

// parseSideChat is chat_threads.metadata.sideChat: the coding agent's
// session a side chat was opened beside, {host, pane, session, agent, cwd,
// title, away} (package sidechat). nil without a pane.
func parseSideChat(v any) *jsonx.Object {
	o, ok := v.(*jsonx.Object)
	if !ok || o == nil {
		return nil
	}
	out := jsonx.NewRecord(7)
	for _, k := range []string{"host", "pane", "session", "agent", "cwd", "title"} {
		s, _ := o.Val(k).(string)
		s = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, s))
		if s == "" || len(s) > 1024 {
			if k == "pane" {
				return nil
			}
			continue
		}
		out.Set(k, s)
	}
	if o.Val("away") == true { // on another computer, whose files are not here
		out.Set("away", true)
	}
	return out
}

var threadGroupIDRe = lazyre.New(`^[a-zA-Z0-9_-]{1,64}$`)

// parseThreadGroup validates and normalizes {id, name} for chat_threads.metadata.threadGroup.
func parseThreadGroup(v any) *jsonx.Object {
	o, ok := v.(*jsonx.Object)
	if !ok || o == nil {
		return nil
	}
	idStr, _ := o.Val("id").(string)
	nameStr, _ := o.Val("name").(string)
	idStr = strings.TrimSpace(idStr)
	if idStr == "" || !threadGroupIDRe.MatchString(idStr) {
		return nil
	}
	var b strings.Builder
	b.Grow(len(nameStr))
	for _, r := range nameStr {
		if !unicode.IsControl(r) {
			b.WriteRune(r)
		}
	}
	nameStr = strings.TrimSpace(b.String())
	if nameStr == "" {
		return nil
	}
	if utf8.RuneCountInString(nameStr) > 80 {
		n := 0
		for i := range nameStr {
			if n == 80 {
				nameStr = strings.TrimSpace(nameStr[:i])
				break
			}
			n++
		}
	}
	if nameStr == "" {
		return nil
	}
	out := jsonx.NewRecord(2)
	out.Set("id", idStr)
	out.Set("name", nameStr)
	return out
}

func (s *Service) deleteMessage(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.writeDB()
	if err != nil {
		return err
	}
	id := router.Param(r, "messageId")
	var threadID string
	found := false
	if err := writeTx(r.Context(), db, func(tx *sql.Tx) error {
		// getMessageById reads (and JSON.parses) the whole row.
		m, err := messagesTable.One(tx, `WHERE "id" = ?`, id)
		if err != nil || m == nil {
			return err
		}
		found = true
		threadID, _ = m.Val("threadId").(string)
		res, err := tx.Exec(`DELETE FROM "chat_messages" WHERE "id" = ?`, id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return errDefer
		}
		if _, err := tx.Exec(`DELETE FROM gallery_images WHERE message_id = ?`, id); err != nil {
			return err
		}
		// Node logs/swallows these two (FTS or references not set up).
		deleteMessageFTS(r.Context(), tx, id)
		tx.Exec(`DELETE FROM reference_links WHERE message_id = ?`, id) //nolint:errcheck
		_, err = tx.Exec(`UPDATE "chat_threads" SET "updated_at" = ? WHERE "id" = ?`, dbrow.Now(), threadID)
		return err
	}); err != nil {
		return err
	}
	if !found {
		httpx.Error(w, r, 404, "Message not found")
		return nil
	}
	d := jsonx.NewObject()
	d.Set("id", id)
	d.Set("threadId", threadID)
	s.broadcast(r.Context(), "message_deleted", d)
	httpx.NoContent(w)
	return nil
}

type versionInfo struct{ id, slot, createdAt string }

func (s *Service) switchVersion(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	in, ok := jsonBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	db, err := s.writeDB()
	if err != nil {
		return err
	}
	msgID := router.Param(r, "messageId")
	if s.Busy != nil {
		var threadID string
		err := db.QueryRowContext(r.Context(), `SELECT "thread_id" FROM "chat_messages" WHERE "id" = ?`, msgID).Scan(&threadID)
		if err == nil && s.Busy(threadID) {
			log.Printf("[threads-http] thread %s: switch-version deferred to Node (generation running)", threadID)
			return httpx.ErrDefer
		}
	}
	target := ""
	if v := in.Val("toMessageId"); jsonx.Truthy(v) {
		if target, ok = v.(string); !ok {
			return httpx.ErrDefer
		}
	}
	prev := in.Val("direction") == "prev"

	var status int
	var newActive []any
	var thread *jsonx.Object
	if err := writeTx(r.Context(), db, func(tx *sql.Tx) error {
		cur, err := messagesTable.One(tx, `WHERE "id" = ?`, msgID)
		if err != nil {
			return err
		}
		if cur == nil {
			status = 404
			return nil
		}
		threadID := cur.Val("threadId").(string)
		curID := cur.Val("id").(string)
		if target == "" {
			slot, _ := cur.Val("slotId").(string)
			if slot == "" {
				slot = curID
			}
			sibs, err := siblings(tx, threadID, slot)
			if err != nil {
				return err
			}
			idx := -1
			for i, m := range sibs {
				if m.id == curID {
					idx = i
					break
				}
			}
			if idx == -1 {
				status = 400
				return nil
			}
			if prev {
				target = sibs[(idx-1+len(sibs))%len(sibs)].id
			} else {
				target = sibs[(idx+1)%len(sibs)].id
			}
		}
		if newActive, err = selectVersion(tx, threadID, curID, target); err != nil {
			return err
		}
		if newActive == nil {
			status = 500
			return nil
		}
		thread, err = threadsTable.One(tx, `WHERE "id" = ?`, threadID)
		return err
	}); err != nil {
		return err
	}
	switch status {
	case 404:
		httpx.Error(w, r, 404, "Message not found")
		return nil
	case 400:
		httpx.Error(w, r, 400, "Current message not among siblings")
		return nil
	case 500:
		httpx.Error(w, r, 500, "Failed to switch version: Thread not found")
		return nil
	}
	s.broadcast(r.Context(), "thread_updated", thread)
	out := jsonx.NewObject()
	out.Set("activePath", newActive)
	httpx.JSON(w, r, 200, out)
	return nil
}

// siblings is the slot's versions from getMessageVersionInfoByThreadId
// (timestamp order), sorted by createdAt.localeCompare — byte order for
// toISOString() text; any other createdAt is left to Node.
func siblings(tx dbtx, threadID, slot string) ([]versionInfo, error) {
	rows, err := tx.Query(`SELECT "id", "slot_id", "created_at" FROM "chat_messages" WHERE "thread_id" = ? ORDER BY "timestamp" ASC`, threadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []versionInfo
	for rows.Next() {
		var id, created string
		var sl sql.NullString
		if err := rows.Scan(&id, &sl, &created); err != nil {
			return nil, err
		}
		key := sl.String
		if key == "" {
			key = id
		}
		if key != slot {
			continue
		}
		if !strictISO.MatchString(created) {
			return nil, errDefer
		}
		out = append(out, versionInfo{id, sl.String, created})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].createdAt < out[j].createdAt })
	return out, nil
}

// selectVersion is databaseService.selectVersion, its updateThread
// included; nil (no error) when the thread does not exist (Node throws
// "Thread not found").
func selectVersion(tx dbtx, threadID, curID, newID string) ([]any, error) {
	t, err := threadsTable.One(tx, `WHERE "id" = ?`, threadID)
	if err != nil {
		return nil, err
	}
	if t == nil {
		return nil, nil
	}
	ok, err := rawMetadataOK(tx, threadID)
	if err != nil || !ok {
		return nil, errDefer
	}
	meta, ok := spreadBase(t.Val("metadata"))
	if !ok {
		return nil, errDefer
	}
	active := []any{}
	if p, ok := meta.Val("activePath").([]any); ok {
		active = append(active, p...)
	}
	idx := -1
	for i, v := range active {
		if v == curID {
			idx = i
			break
		}
	}
	if idx == -1 {
		return active, nil
	}
	tails, ok := spreadBase(meta.Val("savedTails"))
	if !ok {
		return nil, errDefer
	}
	tails.Set(curID, append([]any{}, active[idx+1:]...))
	restored, _ := tails.Val(newID).([]any)
	newActive := append(append(append([]any{}, active[:idx]...), newID), restored...)
	meta.Set("activePath", newActive)
	meta.Set("savedTails", tails)
	// updateThread(threadId, {metadata: newMeta}): {...existing, ...newMeta}
	// is newMeta (same keys, same order), then the activePath guard.
	merged := meta.Clone()
	merged.Set("activePath", append([]any{}, newActive...))
	u := jsonx.NewObject()
	u.Set("metadata", merged)
	if err := keepKnownPath(tx, threadID, merged); err != nil {
		return nil, err
	}
	u.Set("updatedAt", dbrow.Now())
	set, args, err := updateSet(u)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE "chat_threads" SET `+set+` WHERE "id" = ?`, append(args, threadID)...); err != nil {
		return nil, err
	}
	return newActive, nil
}

// IsCronThread is server.ts isCronThread (an error where Node would throw).
func IsCronThread(t *jsonx.Object) (bool, error) { return isCronThread(t) }

// ProjectRunDefaults is getProjectRunDefaults(workspaceId) for the turn's
// prepare (G7 4.3 step 3 part 3: openrouter's effort). err: Go does not
// read it as Node does (Node's read is the one that counts).
func ProjectRunDefaults(db *sql.DB, wsID string) (model, effort string, err error) {
	return projectRunDefaults(db, wsID)
}

// NewChatReasoningEffort returns settings.chat.newChatReasoningEffort when set
// to a valid reasoning effort level.
func NewChatReasoningEffort(db *sql.DB) (string, error) {
	return newChatReasoningEffort(db)
}
