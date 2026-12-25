// Package agents is the Go port of the /api/agents routes of
// electron/server.ts (B35): the CLI coding agents found on PATH and
// Alma's own subagent tasks.
//
// The task records stay in Node: taskManager keeps them in memory (loaded
// from tasks.json once, then changed by running subagents), so Go reads
// them through go-bridge(b35) and does the rest itself: the `which` and
// `--version` probes, the filtering, sorting and mapping, the subagent
// messages in the database and the task's JSONL log on disk. Resuming a
// task runs a subagent (an LLM call), so POST .../resume answers only its
// 404 and 409 here and defers everything else.
//
// Anything whose JavaScript behavior is not reproduced defers before a
// byte is written: a lone surrogate, a non-ISO date, a substring cut that
// splits a surrogate pair, a value a mapping would throw on, probe output
// that is not UTF-8 or overflows execFile's maxBuffer. On Windows (G305)
// Node locates the agents with `where` and execFile starts what libuv's
// search finds (winSpawnTarget); kill switch ALMA_NODE_WIN_AGENTS=1.
package agents

import (
	"context"
	"database/sql"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "agents"

// Service serves the group.
type Service struct {
	DB func() *sql.DB // nil until the database is open
	// Tasks is go-bridge(b35) op "list"; Task is op "get".
	Tasks func(ctx context.Context) (string, error)
	Task  func(ctx context.Context, id string) (text string, found bool, err error)
	// Home is os.homedir() (nil: os.UserHomeDir).
	Home func() (string, error)
	// Now is Date.now() (nil: time.Now).
	Now func() time.Time
	// Probe runs one discovery probe (nil: execFile's, see probe).
	Probe func(ctx context.Context, name string, args []string, timeout time.Duration) (stdout []byte, ok, sure bool)
}

// Register adds the group's routes, in Node's order.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/agents", Group, false, s.list)
	r.Handle(http.MethodGet, "/api/agents/tasks/:taskId", Group, false, s.detail)
	r.Handle(http.MethodPost, "/api/agents/tasks/:taskId/resume", Group, false, s.resume)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// loneEscape finds a \uD800-\uDFFF escape JSON.stringify wrote for a lone
// surrogate (one not itself escaped by a backslash before it).
var loneEscape = lazyre.New(`(?i)(^|[^\\])(\\\\)*\\ud[89a-f]`)

// parseRecords decodes the bridge's text; ok is false when it holds
// something a Go string cannot carry.
func parseRecords(text string) (any, bool) {
	if loneEscape.MatchString(text) {
		return nil, false
	}
	v, err := jsonx.Parse([]byte(text))
	if err != nil {
		return nil, false
	}
	return v, true
}

// ---- GET /api/agents ------------------------------------------------------

type agentDef struct{ name, bin, typ, icon string }

var agentDefs = []agentDef{
	{"acpx", "acpx", "orchestrator", "🔗"},
	{"Claude Code", "claude", "coding", "🤖"},
	{"Codex", "codex", "coding", "🧬"},
	{"OpenCode", "opencode", "coding", "💻"},
	{"Pi", "pi", "coding", "🥧"},
}

var lineBreak = lazyre.New(`\r?\n`)

// discover is one agentDefs entry's { ...def, installed, path, version };
// sure is false when Node might have answered differently.
func (s *Service) discover(ctx context.Context, def agentDef) (*jsonx.Object, bool) {
	o := jsonx.NewObject()
	o.Set("name", def.name)
	o.Set("bin", def.bin)
	o.Set("type", def.typ)
	o.Set("icon", def.icon)
	locator := "which"
	if runtime.GOOS == "windows" {
		locator = "where" // G305
	}
	out, ok, sure := s.probe(ctx, locator, []string{def.bin}, 3*time.Second)
	if !sure {
		return nil, false
	}
	if ok {
		bin := lineBreak.Split(jsonx.TrimJS(string(out)), -1)[0]
		if bin != "" {
			if !filepath.IsAbs(bin) || strings.ContainsRune(bin, 0) {
				return nil, false // execFile would look a bare name up on PATH
			}
			version := ""
			target, run := bin, true
			if runtime.GOOS == "windows" {
				target, run = winSpawnTarget(bin)
			}
			if run {
				vout, vok, vsure := s.probe(ctx, target, []string{"--version"}, 5*time.Second)
				if !vsure {
					return nil, false
				}
				if vok {
					version = jsonx.TrimJS(string(vout))
				}
			}
			o.Set("installed", true)
			o.Set("path", bin)
			o.Set("version", version)
			return o, true
		}
	}
	o.Set("installed", false)
	o.Set("path", nil)
	o.Set("version", nil)
	return o, true
}

func (s *Service) probe(ctx context.Context, name string, args []string, timeout time.Duration) ([]byte, bool, bool) {
	if s.Probe != nil {
		return s.Probe(ctx, name, args, timeout)
	}
	return probe(ctx, name, args, timeout)
}

// isRunning is status 'running' | 'created' | 'resumed'.
func isRunning(st any) bool {
	return st == "running" || st == "created" || st == "resumed"
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if (runtime.GOOS == "windows" && os.Getenv("ALMA_NODE_WIN_AGENTS") == "1") || s.Tasks == nil {
		return httpx.ErrDefer
	}
	ctx := r.Context()
	discovered := make([]*jsonx.Object, len(agentDefs))
	sure := make([]bool, len(agentDefs))
	done := make(chan int, len(agentDefs))
	for i, def := range agentDefs {
		go func() {
			discovered[i], sure[i] = s.discover(ctx, def)
			done <- i
		}()
	}
	for range agentDefs {
		<-done
	}
	for _, ok := range sure {
		if !ok {
			return httpx.ErrDefer
		}
	}

	text, err := s.Tasks(ctx)
	if err != nil {
		return httpx.ErrDefer
	}
	v, ok := parseRecords(text)
	if !ok {
		return httpx.ErrDefer
	}
	all, ok := v.([]any)
	if !ok {
		return httpx.ErrDefer
	}
	tasks := make([]*jsonx.Object, 0, len(all))
	for _, t := range all {
		o, ok := t.(*jsonx.Object)
		if !ok {
			return httpx.ErrDefer // the Map holds only parsed objects
		}
		tasks = append(tasks, o)
	}
	nowMs := float64(s.now().UnixMilli())

	running := []any{}
	nRunning, nCompleted, nFailed := 0, 0, 0
	type ranked struct {
		t  *jsonx.Object
		ms float64
	}
	var finished []ranked
	for _, t := range tasks {
		st := t.Val("status")
		switch {
		case isRunning(st):
			nRunning++
			created, ok := dateMs(t, "createdAt")
			if !ok {
				return httpx.ErrDefer
			}
			o := jsonx.NewObject()
			copyKey(o, "id", t, "id")
			copyKey(o, "description", t, "description")
			copyKey(o, "type", t, "subagentType")
			copyKey(o, "model", t, "model")
			copyKey(o, "status", t, "status")
			copyKey(o, "createdAt", t, "createdAt")
			copyKey(o, "updatedAt", t, "updatedAt")
			o.Set("runMinutes", jsRound((nowMs-created)/60000))
			running = append(running, o)
		case st == "completed" || st == "failed":
			if st == "completed" {
				nCompleted++
			} else {
				nFailed++
			}
			ms, ok := dateMs(t, "updatedAt")
			if !ok || math.IsNaN(ms) {
				return httpx.ErrDefer // a NaN comparator: V8's order is its own
			}
			finished = append(finished, ranked{t, ms})
		}
	}
	sort.SliceStable(finished, func(i, j int) bool { return finished[j].ms-finished[i].ms < 0 })
	if len(finished) > 20 {
		finished = finished[:20]
	}
	recent := []any{}
	for _, f := range finished {
		t := f.t
		o := jsonx.NewObject()
		copyKey(o, "id", t, "id")
		copyKey(o, "description", t, "description")
		copyKey(o, "type", t, "subagentType")
		copyKey(o, "model", t, "model")
		copyKey(o, "status", t, "status")
		res, _ := t.Val("result").(*jsonx.Object) // result?.x of a primitive is undefined
		copyKey(o, "success", res, "success")
		copyKey(o, "createdAt", t, "createdAt")
		copyKey(o, "completedAt", res, "completedAt")
		copyKey(o, "error", res, "error")
		recent = append(recent, o)
	}

	disc := make([]any, len(discovered))
	installed := 0
	for i, d := range discovered {
		disc[i] = d
		if d.Val("installed") == true {
			installed++
		}
	}
	stats := jsonx.NewObject()
	stats.Set("totalDiscovered", float64(installed))
	stats.Set("totalRunning", float64(nRunning))
	stats.Set("totalCompleted", float64(nCompleted))
	stats.Set("totalFailed", float64(nFailed))
	out := jsonx.NewObject()
	out.Set("discovered", disc)
	out.Set("running", running)
	out.Set("recent", recent)
	out.Set("stats", stats)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

// copyKey is dst[key] = src[from], left out when src lacks it (undefined).
func copyKey(dst *jsonx.Object, key string, src *jsonx.Object, from string) {
	if src == nil {
		return
	}
	if v, ok := src.Get(from); ok {
		dst.Set(key, v)
	}
}

// jsRound is Math.round, NaN kept (JSON null) and -0 written as 0.
func jsRound(x float64) any {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return nil
	}
	r := math.Floor(x + 0.5)
	if r == 0 {
		r = 0
	}
	return r
}

// isoDate is the toISOString shape (milliseconds optional).
var isoDate = lazyre.New(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{3})?Z$`)

// dateMs is new Date(t[key]).getTime(); ok is false for a value whose
// Date parsing this port does not reproduce.
func dateMs(t *jsonx.Object, key string) (float64, bool) {
	v, present := t.Get(key)
	if !present {
		return math.NaN(), true
	}
	switch x := v.(type) {
	case nil:
		return 0, true
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case float64:
		if math.Abs(x) > 8.64e15 {
			return math.NaN(), true
		}
		return math.Trunc(x), true
	case string:
		if !isoDate.MatchString(x) {
			return 0, false
		}
		tm, err := time.Parse(time.RFC3339Nano, x)
		if err != nil {
			return 0, false
		}
		return float64(tm.UnixMilli()), true
	}
	return 0, false
}

// ---- GET /api/agents/tasks/:taskId ----------------------------------------

// task is getTask(id) through the bridge: nil, true when there is none.
func (s *Service) task(r *http.Request) (*jsonx.Object, bool) {
	if s.Task == nil {
		return nil, false
	}
	text, found, err := s.Task(r.Context(), router.Param(r, "taskId"))
	if err != nil {
		return nil, false
	}
	if !found {
		return nil, true
	}
	v, ok := parseRecords(text)
	if !ok {
		return nil, false
	}
	o, ok := v.(*jsonx.Object)
	return o, ok
}

func (s *Service) detail(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	id := router.Param(r, "taskId")
	t, ok := s.task(r)
	if !ok {
		return httpx.ErrDefer
	}
	if t == nil {
		httpx.Error(w, r, http.StatusNotFound, "Task not found")
		return nil
	}
	dbMsgs, ok := s.dbMessages(id)
	if !ok {
		return httpx.ErrDefer
	}
	diskMsgs, ok := s.diskMessages(id)
	if !ok {
		return httpx.ErrDefer
	}
	var memMsgs []any
	switch m := t.Val("messages").(type) {
	case nil: // task.messages ?? []
	case []any:
		if memMsgs, ok = logMessages(m); !ok {
			return httpx.ErrDefer
		}
	default:
		return httpx.ErrDefer // .map is not a function: Node's 500
	}
	msgs := dbMsgs
	if len(msgs) == 0 {
		msgs = diskMsgs
	}
	if len(msgs) == 0 {
		msgs = memMsgs
	}
	if msgs == nil {
		msgs = []any{}
	}

	o := jsonx.NewObject()
	copyKey(o, "id", t, "id")
	copyKey(o, "description", t, "description")
	switch p := t.Val("prompt").(type) {
	case nil: // prompt?.substring: undefined
	case string:
		cut, ok := utf16Prefix(p, 1000)
		if !ok {
			return httpx.ErrDefer
		}
		o.Set("prompt", cut)
	default:
		return httpx.ErrDefer
	}
	copyKey(o, "type", t, "subagentType")
	copyKey(o, "model", t, "model")
	copyKey(o, "status", t, "status")
	copyKey(o, "result", t, "result")
	copyKey(o, "createdAt", t, "createdAt")
	copyKey(o, "updatedAt", t, "updatedAt")
	out := jsonx.NewObject()
	out.Set("task", o)
	out.Set("messages", msgs)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

// logMessages maps task.messages / the JSONL entries to { role, content:
// content?.substring(0, 2000) ?? ”, createdAt: timestamp }.
func logMessages(in []any) ([]any, bool) {
	out := make([]any, 0, len(in))
	for _, e := range in {
		var src *jsonx.Object
		switch x := e.(type) {
		case nil:
			return nil, false // m.role of null throws
		case *jsonx.Object:
			src = x
		case []any:
			// An array has none of these properties (an index-like key
			// would not match them either).
		}
		m := jsonx.NewObject()
		copyKey(m, "role", src, "role")
		content := ""
		if src != nil {
			switch c := src.Val("content").(type) {
			case nil:
			case string:
				cut, ok := utf16Prefix(c, 2000)
				if !ok {
					return nil, false
				}
				content = cut
			default:
				return nil, false // .substring is not a function
			}
		}
		m.Set("content", content)
		copyKey(m, "createdAt", src, "timestamp")
		out = append(out, m)
	}
	return out, true
}

// diskMessages is getTaskMessages(id) mapped: the JSONL log under
// ~/.config/alma/tasks/logs, [] when it is missing or a line does not parse.
func (s *Service) diskMessages(id string) ([]any, bool) {
	home := os.UserHomeDir
	if s.Home != nil {
		home = s.Home
	}
	h, err := home()
	if err != nil || strings.ContainsRune(id, 0) {
		return nil, false
	}
	// path.join: ".." in the id resolves like filepath.Join's Clean.
	f := filepath.Join(h, ".config", "alma", "tasks", "logs", id+".jsonl")
	data, err := os.ReadFile(f)
	if err != nil {
		if os.IsNotExist(err) || isDirErr(f) {
			return []any{}, true
		}
		return nil, false
	}
	if !utf8.Valid(data) {
		return nil, false
	}
	var entries []any
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" {
			continue
		}
		if loneEscape.MatchString(line) {
			return nil, false
		}
		v, err := jsonx.Parse([]byte(line))
		if err != nil {
			return []any{}, true // JSON.parse threw: getTaskMessages' []
		}
		entries = append(entries, v)
	}
	return logMessages(entries)
}

func isDirErr(f string) bool {
	st, err := os.Stat(f)
	return err == nil && st.IsDir()
}

// dbMessages is the databaseService.getSubagentMessagesByThreadId(id)
// mapping; whatever throws inside Node's try leaves [].
func (s *Service) dbMessages(id string) ([]any, bool) {
	var db *sql.DB
	if s.DB != nil {
		db = s.DB()
	}
	if db == nil {
		return nil, false
	}
	rows, err := db.Query(`select "id", "thread_id", "parent_id", "slot_id", "depth", "parent_tool_call_id", "message", "timestamp", "metadata", "created_at", "updated_at" from "chat_messages" where ("chat_messages"."thread_id" = ? and "chat_messages"."parent_tool_call_id" is not null) order by "chat_messages"."timestamp"`, id)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	type row struct {
		message   any
		createdAt any
	}
	var got []row
	threw := false
	for rows.Next() {
		var c [11]any
		ptrs := make([]any, len(c))
		for i := range c {
			ptrs[i] = &c[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, false
		}
		for _, v := range c {
			switch x := v.(type) {
			case []byte:
				return nil, false // a Buffer
			case string:
				if !utf8.ValidString(x) {
					return nil, false // decoded with U+FFFD
				}
			case int64:
				if x > 1<<53 || x < -(1<<53) {
					return nil, false // not a safe JS number
				}
			}
		}
		// The JSON-mode columns go through JSON.parse; a throw is caught.
		var msg any
		for i, col := range []int{6, 8} {
			switch x := c[col].(type) {
			case nil:
			case string:
				if loneEscape.MatchString(x) {
					return nil, false
				}
				v, err := jsonx.Parse([]byte(x))
				if err != nil {
					threw = true
				}
				if i == 0 {
					msg = v
				}
			default:
				return nil, false
			}
		}
		got = append(got, row{msg, c[9]})
	}
	if err := rows.Err(); err != nil {
		return nil, false
	}
	if threw {
		return []any{}, true
	}
	out := make([]any, 0, len(got))
	for _, g := range got {
		var mo *jsonx.Object
		var parts []any
		switch m := g.message.(type) {
		case nil:
			return []any{}, true // m.message.parts of null throws
		case *jsonx.Object:
			mo = m
			switch p := m.Val("parts").(type) {
			case []any:
				parts = p
			default:
				if jsonx.Truthy(p) {
					return []any{}, true // .filter is not a function
				}
			}
		case string:
			// "...".parts is undefined
		case []any:
			// an array's parts is undefined
		}
		var texts []string
		for _, p := range parts {
			po, ok := p.(*jsonx.Object)
			if !ok || po.Val("type") != "text" {
				continue
			}
			if txt, ok := po.Val("text").(string); ok {
				texts = append(texts, txt)
			}
		}
		content, ok := utf16Prefix(strings.Join(texts, "\n"), 2000)
		if !ok {
			return nil, false
		}
		o := jsonx.NewObject()
		copyKey(o, "role", mo, "role")
		o.Set("content", content)
		o.Set("createdAt", g.createdAt)
		out = append(out, o)
	}
	return out, true
}

// utf16Prefix is s.substring(0, n); ok is false when the cut would split a
// surrogate pair (JavaScript would keep half of it).
func utf16Prefix(s string, n int) (string, bool) {
	units := 0
	for i, r := range s {
		w := 1
		if r >= 0x10000 {
			w = 2
		}
		if units+w > n {
			if units < n {
				return "", false
			}
			return s[:i], true
		}
		units += w
	}
	return s, true
}

// ---- POST /api/agents/tasks/:taskId/resume --------------------------------

// resume answers resumeSubagentTaskById's first three outcomes; the rest
// (the parent thread and message checks, then a subagent run) stays in Node.
func (s *Service) resume(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	t, ok := s.task(r)
	if !ok {
		return httpx.ErrDefer
	}
	if t == nil {
		httpx.Error(w, r, http.StatusNotFound, "Task not found")
		return nil
	}
	if isRunning(t.Val("status")) {
		httpx.Error(w, r, http.StatusConflict, "Task is already running")
		return nil
	}
	// threadId = parentThreadId || mission?.threadId, and the same for the
	// parent message; a mission is looked up in Node.
	if !jsonx.Truthy(t.Val("missionId")) && (!jsonx.Truthy(t.Val("parentThreadId")) || !jsonx.Truthy(t.Val("parentMessageId"))) {
		httpx.Error(w, r, http.StatusConflict, "Resume context is missing for this task")
		return nil
	}
	return httpx.ErrDefer
}
