package herdrtranscript

// OpenCode's sessions as a chat: opencode-history.ts in Go.
//
// OpenCode keeps no transcript file: every session is rows in its SQLite
// database, ~/.local/share/opencode/opencode.db. OpenCode 2 writes
// session_v2 and session_message (one row per user message, per assistant
// step with its reasoning, text and tool calls in content, and per idle);
// OpenCode 1 wrote session, message and part. The rows are read into
// Claude Code's transcript lines, written to a copy the chat follows as it
// follows Claude Code's file:
//
//	user message      → a user line with the text
//	reasoning / text  → an assistant line with a thinking / text block
//	tool call         → an assistant line with a tool_use block, under the
//	                    name and input of Claude Code's matching tool
//	tool result       → a user line with a tool_result block
//	step error        → an informational error line (a notice)
//
// The copy only grows: a line is added once what it says is final (a text
// when the step goes on past it or ends, a result when the call finished),
// so the byte offsets the chat holds stay good.

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodepath"
	"github.com/yetone/alma/server-go/internal/store"
)

// OpencodeLine is a line of an OpenCode session's copy.
type OpencodeLine = CopyLine

// OpencodeDataDir is opencodeDataDir: $XDG_DATA_HOME/opencode (env,
// trimmed, when absolute), else home/.local/share/opencode, on every
// system.
func OpencodeDataDir(env, home string) string {
	xdg := jsonx.TrimJS(env)
	if xdg != "" && nodepath.IsAbs(xdg) {
		return filepath.Join(xdg, "opencode")
	}
	return filepath.Join(home, ".local", "share", "opencode")
}

// OpencodeDb is opencodeDb: the database in OpenCode's data folder.
func OpencodeDb(dir string) string { return filepath.Join(dir, "opencode.db") }

var reOpencodeSession = lazyre.New(`^ses_[A-Za-z0-9]+$`)

// ocConn is open()'s better-sqlite3 handle: one read-only connection with
// a 200 ms busy timeout.
type ocConn struct {
	db *sql.DB
	c  *sql.Conn
}

func ocOpen(path string) *ocConn {
	db, err := store.OpenReadOnly(path)
	if err != nil {
		return nil
	}
	ctx := context.Background()
	c, err := db.Conn(ctx)
	if err != nil {
		db.Close()
		return nil
	}
	if _, err := c.ExecContext(ctx, "PRAGMA busy_timeout = 200"); err != nil {
		c.Close()
		db.Close()
		return nil
	}
	return &ocConn{db: db, c: c}
}

func (c *ocConn) close() {
	c.c.Close()
	c.db.Close()
}

func (c *ocConn) hasTable(name string) (bool, error) {
	rows, err := c.c.QueryContext(context.Background(), "SELECT 1 FROM sqlite_master WHERE type='table' AND name=?", name)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	found := rows.Next()
	return found, rows.Err()
}

func (c *ocConn) hasColumn(table, col string) bool {
	rows, err := c.all("PRAGMA table_info(" + table + ")")
	if err != nil {
		return false
	}
	for _, r := range rows {
		if len(r) > 1 && ocString(r[1]) == col {
			return true
		}
	}
	return false
}

// all is Statement.all(): every row, each column as better-sqlite3 gives
// it (nil, int64, float64, string, []byte).
func (c *ocConn) all(query string, args ...any) ([][]any, error) {
	rows, err := c.c.QueryContext(context.Background(), query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out [][]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		out = append(out, vals)
	}
	return out, rows.Err()
}

// ocString is String(v) of a column's value, "" for NULL (the empty default
// the TypeScript gives the directory; ids are text columns).
func ocString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []byte:
		return decode(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return jsonx.FormatNumber(x)
	case time.Time:
		return x.Format(time.RFC3339Nano)
	}
	return ""
}

// ocParse is JSON.parse(column): NULL parses as null, a number as itself,
// text and blobs as their UTF-8; ok=false when it throws.
func ocParse(v any) (any, bool) {
	var text string
	switch x := v.(type) {
	case nil:
		return nil, true
	case int64:
		return float64(x), true
	case float64:
		if math.IsInf(x, 0) || math.IsNaN(x) {
			return nil, false // "Infinity"
		}
		return x, true
	case string:
		text = decode([]byte(x))
	case []byte:
		text = decode(x)
	default:
		text = ocString(v)
	}
	p, err := jsonx.Parse([]byte(text))
	if err != nil {
		return nil, false
	}
	return p, true
}

var errOcTime = errors.New("Invalid time value")

// ocISO is iso(): new Date(ms).toISOString() for a finite number, else
// undefined; err when toISOString throws (beyond ±8.64e15 ms), which
// leaves the whole session unread, as the TypeScript's catch does.
func ocISO(v any) (any, error) {
	ms, ok := v.(float64)
	if !ok || math.IsInf(ms, 0) || math.IsNaN(ms) {
		return undef, nil
	}
	s, err := jsISOString(ms)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// jsISOString is new Date(ms).toISOString(): it throws (err) for a time
// that is not finite or past ±8.64e15 ms; years past 9999 or before 0 are
// written with a sign and six digits.
func jsISOString(ms float64) (string, error) {
	if math.IsInf(ms, 0) || math.IsNaN(ms) || math.Abs(ms) > 8.64e15 {
		return "", errOcTime
	}
	t := time.UnixMilli(int64(math.Trunc(ms))).UTC()
	y := t.Year()
	var year string
	switch {
	case y >= 0 && y <= 9999:
		year = ocPad(y, 4)
	case y < 0:
		year = "-" + ocPad(-y, 6)
	default:
		year = "+" + ocPad(y, 6)
	}
	return year + t.Format("-01-02T15:04:05.000Z"), nil
}

func ocPad(n, w int) string {
	s := strconv.Itoa(n)
	for len(s) < w {
		s = "0" + s
	}
	return s
}

// OpencodeTool is opencodeTool: an OpenCode tool call under the name and
// input of Claude Code's matching tool, which the clients know how to
// draw. Keys whose value is undefined are left out, as JSON.stringify
// leaves them.
func OpencodeTool(name string, a *jsonx.Object) (string, *jsonx.Object) {
	file := orDefault(orDefault(getU(a, "path"), getU(a, "filePath")), getU(a, "file_path"))
	or2 := func(x, y string, def any) any { return orDefault(orDefault(getU(a, x), getU(a, y)), def) }
	switch name {
	case "bash", "shell":
		return "Bash", obj("command", getU(a, "command"), "description", getU(a, "description"), "timeout", getU(a, "timeout"))
	case "read":
		return "Read", obj("file_path", file, "offset", getU(a, "offset"), "limit", getU(a, "limit"))
	case "write":
		return "Write", obj("file_path", file, "content", getU(a, "content"))
	case "edit":
		return "Edit", obj("file_path", file, "old_string", or2("oldString", "old_string", ""), "new_string", or2("newString", "new_string", ""), "replace_all", getU(a, "replaceAll"))
	case "multiedit":
		edits := []any{}
		if list, ok := get(a, "edits").([]any); ok {
			for _, e := range list {
				o := grokObj(e)
				edits = append(edits, obj(
					"old_string", orDefault(orDefault(getU(o, "oldString"), getU(o, "old_string")), ""),
					"new_string", orDefault(orDefault(getU(o, "newString"), getU(o, "new_string")), "")))
			}
		}
		return "MultiEdit", obj("file_path", file, "edits", edits)
	case "glob":
		return "Glob", obj("pattern", getU(a, "pattern"), "path", getU(a, "path"))
	case "grep":
		return "Grep", obj("pattern", getU(a, "pattern"), "path", getU(a, "path"), "glob", orDefault(getU(a, "include"), getU(a, "glob")))
	case "list", "ls":
		return "Bash", obj("command", jsonx.TrimJS("ls "+grokStr(get(a, "path"))))
	case "webfetch":
		return "WebFetch", obj("url", getU(a, "url"), "prompt", getU(a, "prompt"))
	case "websearch":
		return "WebSearch", obj("query", getU(a, "query"))
	case "todowrite":
		todos, ok := get(a, "todos").([]any)
		if !ok {
			todos = []any{}
		}
		return "TodoWrite", obj("todos", todos)
	case "task":
		return "Task", obj("description", getU(a, "description"), "prompt", getU(a, "prompt"), "subagent_type", orDefault(getU(a, "subagent_type"), getU(a, "subagentType")))
	case "skill":
		return "Skill", obj("skill", orDefault(getU(a, "name"), getU(a, "skill")))
	}
	return name, a
}

// ocToolOutput is toolOutput: OpenCode 2's content blocks, or OpenCode 1's
// output (else its error).
func ocToolOutput(state *jsonx.Object) string {
	if list, ok := get(state, "content").([]any); ok {
		var texts []string
		for _, c := range list {
			o := grokObj(c)
			if is(o, "type", "text") {
				texts = append(texts, grokStr(get(o, "text")))
			}
		}
		return strings.Join(texts, "\n")
	}
	if s := grokStr(get(state, "output")); s != "" {
		return s
	}
	return grokStr(get(state, "error"))
}

// ocEmit is the TypeScript's Emitter: the lines of one session.
type ocEmit struct {
	out     []CopyLine
	session string
	cwd     string
}

func (e *ocEmit) push(key string, head []any, at any, tail ...any) {
	kv := append(append([]any{}, head...), "uuid", key, "timestamp", at, "sessionId", e.session, "cwd", orUndef(e.cwd))
	e.out = append(e.out, CopyLine{Key: key, Line: obj(append(kv, tail...)...)})
}

func (e *ocEmit) user(key string, at any, text string) {
	if jsonx.TrimJS(text) == "" {
		return
	}
	e.push(key, []any{"type", "user"}, at, "message", obj("role", "user", "content", text))
}

func (e *ocEmit) assistant(key string, at any, model ocModel, block *jsonx.Object) {
	tail := []any{"message", obj("role", "assistant", "model", model.id, "content", []any{block})}
	if model.provider != "" {
		tail = append(tail, "provider", model.provider)
	}
	if model.variant != "" {
		tail = append(tail, "effort", model.variant)
	}
	e.push(key, []any{"type", "assistant"}, at, tail...)
}

// switched is the session put on a model: a line for the settings
// (readAgentSettings), not shown in the chat.
func (e *ocEmit) switched(key string, at any, model ocModel) {
	if id, _ := model.id.(string); id == "" || model.provider == "" {
		return
	}
	e.push(key, []any{"type", "system", "subtype", "model_switched"}, at, "model", model.id, "provider", model.provider, "effort", model.variant)
}

// ocModel is the model a message ran on: id is undefined when unknown, and
// variant "" when none was chosen.
type ocModel struct {
	id                any
	provider, variant string
}

// ocModelOf is modelOf: OpenCode 2's {id, providerID, variant}.
func ocModelOf(v any) ocModel {
	o := grokObj(v)
	m := ocModel{id: orUndef(grokStr(get(o, "id"))), provider: grokStr(get(o, "providerID")), variant: grokStr(get(o, "variant"))}
	if m.variant == "default" {
		m.variant = ""
	}
	return m
}

func (e *ocEmit) result(key string, at any, id, text string, failed bool) {
	block := obj("type", "tool_result", "tool_use_id", id, "content", text)
	if failed {
		block.Set("is_error", true)
	}
	e.push(key, []any{"type", "user"}, at, "message", obj("role", "user", "content", []any{block}))
}

func (e *ocEmit) error(key string, at any, text string) {
	if jsonx.TrimJS(text) == "" {
		return
	}
	e.push(key, []any{"type", "system", "subtype", "informational", "level", "error"}, at, "content", text)
}

// tool is one tool call: its use as soon as its input is whole, its result
// once it finished.
func (e *ocEmit) tool(key string, at any, model ocModel, id, name string, state *jsonx.Object, doneAt any) {
	status := grokStr(get(state, "status"))
	if id == "" || status == "pending" || status == "streaming" || status == "" {
		return
	}
	tname, input := OpencodeTool(name, grokObj(get(state, "input")))
	e.assistant(key+":use", at, model, obj("type", "tool_use", "id", id, "name", tname, "input", input))
	// A command that exited non-zero is a failed call, as Claude Code's Bash reads.
	exit, isNum := get(grokObj(get(state, "metadata")), "exit").(float64)
	failed := status == "error" || (isNum && exit != 0)
	if status == "completed" || status == "error" {
		e.result(key+":result", orDefault(doneAt, at), id, ocToolOutput(state), failed)
	}
}

func ocErrorText(v any) string {
	o := grokObj(v)
	if s := grokStr(get(grokObj(get(o, "data")), "message")); s != "" {
		return s
	}
	if s := grokStr(get(o, "message")); s != "" {
		return s
	}
	return grokStr(get(o, "name"))
}

func ocFileNames(files any) []string {
	list, ok := files.([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, f := range list {
		o := grokObj(f)
		for _, k := range []string{"filename", "name", "path", "url"} {
			if s := grokStr(get(o, k)); s != "" {
				out = append(out, s)
				break
			}
		}
	}
	return out
}

func ocEnded(t, d *jsonx.Object) bool {
	_, done := get(t, "completed").(float64)
	return done || jsonx.Truthy(get(d, "error"))
}

// ocV2 is v2Lines: OpenCode 2's rows of a session, session_message and
// (OpenCode 2.4+ part_rows) session_part.
func ocV2(c *ocConn, id string, e *ocEmit) error {
	rows, err := c.all("SELECT id, type, data FROM session_message WHERE session_id = ? ORDER BY seq", id)
	if err != nil {
		return err
	}
	partsByMsg := map[string][]*jsonx.Object{}
	if hasParts, err := c.hasTable("session_part"); err == nil && hasParts {
		partRows, err := c.all("SELECT message_id, type, call_id, data FROM session_part WHERE session_id = ? ORDER BY message_id, ordinal", id)
		if err != nil {
			return err
		}
		for _, pr := range partRows {
			parsed, ok := ocParse(pr[3])
			if !ok {
				continue
			}
			mid := ocString(pr[0])
			po := grokObj(parsed)
			if grokStr(get(po, "type")) == "" {
				if pt := ocString(pr[1]); pt != "" {
					po = po.Clone()
					po.Set("type", pt)
				}
			}
			if is(po, "type", "tool") && grokStr(get(po, "id")) == "" {
				if cid := ocString(pr[2]); cid != "" {
					po = po.Clone()
					po.Set("id", cid)
				}
			}
			partsByMsg[mid] = append(partsByMsg[mid], po)
		}
	}
	// What the session began on: a chat started on a model says so before
	// its first message.
	begun, at, err := ocStartModel(c, id, rows)
	if err != nil {
		return err
	}
	e.switched(id+":model", at, begun)
	for _, r := range rows {
		parsed, ok := ocParse(r[2])
		if !ok {
			continue
		}
		rid := ocString(r[0])
		typ, _ := r[1].(string)
		d := grokObj(parsed)
		tm := grokObj(get(d, "time"))
		at, err := ocISO(get(tm, "created"))
		if err != nil {
			return err
		}
		if typ == "user" {
			var parts []string
			if s := grokStr(get(d, "text")); s != "" {
				parts = append(parts, s)
			}
			for _, f := range ocFileNames(get(d, "files")) {
				parts = append(parts, "["+f+"]")
			}
			e.user(rid, at, strings.Join(parts, "\n"))
			continue
		}
		if typ == "model-switched" {
			e.switched(rid, at, ocModelOf(get(d, "model")))
			continue
		}
		if typ != "assistant" {
			continue
		}
		model := ocModelOf(get(d, "model"))
		var content []*jsonx.Object
		if pr := partsByMsg[rid]; len(pr) > 0 {
			content = append(content, pr...)
		}
		if list, ok := get(d, "content").([]any); ok {
			for _, x := range list {
				content = append(content, grokObj(x))
			}
		}
		ended := ocEnded(tm, d)
		for i, ci := range content {
			key := rid + ":" + strconv.Itoa(i)
			final := ended || i < len(content)-1
			ct := grokObj(get(ci, "time"))
			when, err := ocISO(get(ct, "created"))
			if err != nil {
				return err
			}
			when = orDefault(when, at)
			switch t := get(ci, "type"); t {
			case "text", "reasoning":
				text := grokStr(get(ci, "text"))
				if !final || jsonx.TrimJS(text) == "" {
					continue
				}
				if t == "text" {
					e.assistant(key, when, model, obj("type", "text", "text", text))
				} else {
					e.assistant(key, when, model, obj("type", "thinking", "thinking", text))
				}
			case "tool":
				done, err := ocISO(get(ct, "completed"))
				if err != nil {
					return err
				}
				e.tool(key, when, model, grokStr(get(ci, "id")), grokStr(get(ci, "name")), grokObj(get(ci, "state")), done)
			}
		}
		if errv := get(d, "error"); jsonx.Truthy(errv) {
			done, err := ocISO(get(tm, "completed"))
			if err != nil {
				return err
			}
			e.error(rid+":error", orDefault(done, at), ocErrorText(errv))
		}
	}
	return nil
}

// ocStartModel is startModel: the model a session began on: what its first
// switch left, else the one it is on (none in databases without the column).
func ocStartModel(c *ocConn, id string, rows [][]any) (m ocModel, at any, err error) {
	for _, r := range rows {
		if typ, _ := r[1].(string); typ == "model-switched" {
			v, _ := ocParse(r[2])
			d := grokObj(v)
			at, err = ocISO(get(grokObj(get(d, "time")), "created"))
			return ocModelOf(get(d, "previous")), at, err
		}
	}
	cols, err := c.all("SELECT name FROM pragma_table_info('session_v2') WHERE name IN ('model', 'time_created')")
	if err != nil || len(cols) < 2 {
		return ocModel{}, nil, err
	}
	now, err := c.all("SELECT model, time_created FROM session_v2 WHERE id = ?", id)
	if err != nil || len(now) == 0 {
		return ocModel{}, nil, err
	}
	v, _ := ocParse(now[0][0])
	made, _ := ocParse(now[0][1])
	at, err = ocISO(made)
	return ocModelOf(v), at, err
}

type ocPart struct {
	id string
	d  *jsonx.Object
}

// ocV1 is v1Lines: OpenCode 1's rows of a session, message and its parts.
func ocV1(c *ocConn, id string, e *ocEmit) error {
	messages, err := c.all("SELECT id, data FROM message WHERE session_id = ? ORDER BY time_created, id", id)
	if err != nil {
		return err
	}
	parts, err := c.all("SELECT id, message_id, data FROM part WHERE session_id = ? ORDER BY id", id)
	if err != nil {
		return err
	}
	byMessage := map[string][]ocPart{}
	for _, p := range parts {
		v, ok := ocParse(p[2])
		if !ok {
			continue
		}
		mid := ocString(p[1])
		key := "null" // String(null)
		if p[0] != nil {
			key = ocString(p[0])
		}
		byMessage[mid] = append(byMessage[mid], ocPart{id: key, d: grokObj(v)})
	}
	for _, m := range messages {
		parsed, ok := ocParse(m[1])
		if !ok {
			continue
		}
		mid := ocString(m[0])
		d := grokObj(parsed)
		tm := grokObj(get(d, "time"))
		at, err := ocISO(get(tm, "created"))
		if err != nil {
			return err
		}
		list := byMessage[mid]
		role, _ := get(d, "role").(string)
		if role == "user" {
			var texts []string
			var files []any
			for _, p := range list {
				if is(p.d, "type", "text") && !jsonx.Truthy(get(p.d, "synthetic")) {
					texts = append(texts, grokStr(get(p.d, "text")))
				}
				if is(p.d, "type", "file") {
					files = append(files, p.d)
				}
			}
			for _, f := range ocFileNames(files) {
				texts = append(texts, "["+f+"]")
			}
			e.user(mid, at, strings.Join(texts, "\n"))
			continue
		}
		if role != "assistant" {
			continue
		}
		model := ocModel{id: orUndef(grokStr(get(d, "modelID"))), provider: grokStr(get(d, "providerID"))}
		ended := ocEnded(tm, d)
		for i, p := range list {
			final := ended || i < len(list)-1
			pt := grokObj(get(p.d, "time"))
			when, err := ocISO(get(pt, "start"))
			if err != nil {
				return err
			}
			when = orDefault(when, at)
			switch t := get(p.d, "type"); t {
			case "text", "reasoning":
				text := grokStr(get(p.d, "text"))
				if !final || jsonx.TrimJS(text) == "" || jsonx.Truthy(get(p.d, "synthetic")) {
					continue
				}
				if t == "text" {
					e.assistant(p.id, when, model, obj("type", "text", "text", text))
				} else {
					e.assistant(p.id, when, model, obj("type", "thinking", "thinking", text))
				}
			case "tool":
				state := grokObj(get(p.d, "state"))
				done, err := ocISO(get(grokObj(get(state, "time")), "end"))
				if err != nil {
					return err
				}
				e.tool(p.id, when, model, grokStr(get(p.d, "callID")), grokStr(get(p.d, "tool")), state, done)
			}
		}
		if errv := get(d, "error"); jsonx.Truthy(errv) {
			done, err := ocISO(get(tm, "completed"))
			if err != nil {
				return err
			}
			e.error(mid+":error", orDefault(done, at), ocErrorText(errv))
		}
	}
	return nil
}

// ocDirectory is `SELECT directory FROM <table> WHERE id = ?`: found=false
// when no row has the id.
func (c *ocConn) directory(table, id string) (dir string, found bool, err error) {
	rows, err := c.all("SELECT directory FROM "+table+" WHERE id = ?", id)
	if err != nil || len(rows) == 0 {
		return "", false, err
	}
	return ocString(rows[0][0]), true, nil
}

// OpencodeLines is opencodeLines: a session's chat as transcript lines,
// oldest first; ok=false when the database has no such session (or can't
// be read).
func OpencodeLines(db, id string) ([]OpencodeLine, bool) {
	if !reOpencodeSession.MatchString(id) {
		return nil, false
	}
	c := ocOpen(db)
	if c == nil {
		return nil, false
	}
	defer c.close()
	read := func(table string, lines func(*ocConn, string, *ocEmit) error) ([]OpencodeLine, bool, error) {
		dir, found, err := c.directory(table, id)
		if err != nil || !found {
			return nil, false, err
		}
		e := &ocEmit{session: id, cwd: dir, out: []CopyLine{}}
		if err := lines(c, id, e); err != nil {
			return nil, false, err
		}
		return e.out, true, nil
	}
	has, err := c.hasTable("session_v2")
	if err != nil {
		return nil, false
	}
	if has {
		out, found, err := read("session_v2", ocV2)
		if err != nil {
			return nil, false
		}
		if found {
			return out, true
		}
	}
	for _, t := range []string{"session", "message", "part"} {
		has, err := c.hasTable(t)
		if err != nil || !has {
			return nil, false
		}
	}
	out, found, err := read("session", ocV1)
	if err != nil || !found {
		return nil, false
	}
	return out, true
}

// OpencodeWinDir is opencodeWinDir: a Windows folder as OpencodeSessionIn
// compares it, no \\?\ prefix, backslashes, A-Z in lower case, no trailing
// backslash.
func OpencodeWinDir(cwd string) string {
	d := strings.ReplaceAll(jsonx.TrimJS(cwd), "/", `\`)
	if strings.HasPrefix(d, `\\?\UNC\`) {
		d = `\\` + d[8:]
	} else if strings.HasPrefix(d, `\\?\`) {
		d = d[4:]
	}
	d = nodepath.Win32Normalize(d)
	d = strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, d)
	return strings.TrimRight(d, `\`)
}

func ocNum(v any) float64 {
	switch x := v.(type) {
	case int64:
		return float64(x)
	case float64:
		return x
	}
	return math.NaN()
}

// OpencodeSessionCandidate is one top-level non-archived session in a folder.
type OpencodeSessionCandidate struct {
	ID          string
	Title       string
	TimeUpdated float64
}

// OpencodeTitleMatches reports whether an OpenCode terminal title
// ("OC | <title>", truncated at 40 chars with "…") matches a session title.
func OpencodeTitleMatches(paneTitle, sessionTitle string) bool {
	want, cut := opencodeTitle(paneTitle)
	have := strings.TrimSpace(sessionTitle)
	if want == "" || have == "" {
		return false
	}
	if cut {
		return strings.HasPrefix(have, want)
	}
	return have == want
}

// opencodeTitle is the session title in a terminal's title, "" when it has
// none, and whether it is cut: only the title's beginning.
func opencodeTitle(paneTitle string) (title string, cut bool) {
	trimmed := strings.TrimSpace(paneTitle)
	if !strings.HasPrefix(trimmed, "OC | ") {
		return "", false
	}
	want := strings.TrimSpace(trimmed[5:])
	for _, end := range []string{"…", "..."} {
		if strings.HasSuffix(want, end) {
			return strings.TrimSuffix(want, end), true
		}
	}
	return want, false
}

func ocPosixDirs(cwd string) []string {
	dir := posixResolve(cwd)
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != "" && real != dir {
		return []string{dir, real}
	}
	return []string{dir}
}

// OpencodeSessionsIn returns all top-level non-archived OpenCode sessions in
// cwd updated at or after since (ms), newest first.
func OpencodeSessionsIn(db, cwd string, win bool, since float64) []OpencodeSessionCandidate {
	if cwd == "" {
		return nil
	}
	var args []any
	where := "directory = ?"
	if win {
		args = append(args, OpencodeWinDir(cwd))
		where = `rtrim(lower(replace(directory, '/', '\')), '\') = ?`
	} else {
		dirs := ocPosixDirs(cwd)
		for _, d := range dirs {
			args = append(args, d)
		}
		if len(dirs) > 1 {
			where = "directory IN (?, ?)"
		}
	}
	return ocSessionsWhere(db, where, args, since)
}

// OpencodeSessionsTitled returns the sessions of every folder that a
// terminal's title names (OpencodeTitleMatches), newest first.
func OpencodeSessionsTitled(db, paneTitle string) []OpencodeSessionCandidate {
	want, cut := opencodeTitle(paneTitle)
	if want == "" {
		return nil
	}
	where, args := "trim(title) = ?", []any{want}
	if cut {
		where, args = "substr(ltrim(title), 1, ?) = ?", []any{utf8.RuneCountInString(want), want}
	}
	var out []OpencodeSessionCandidate
	for _, c := range ocSessionsWhere(db, where, args, 0) {
		if OpencodeTitleMatches(paneTitle, c.Title) {
			out = append(out, c)
		}
	}
	return out
}

// ocSessionsWhere is the top-level non-archived sessions of a condition
// updated at or after since (ms), newest first.
func ocSessionsWhere(db, where string, args []any, since float64) []OpencodeSessionCandidate {
	c := ocOpen(db)
	if c == nil {
		return nil
	}
	defer c.close()
	args = append(args, since)
	byID := map[string]OpencodeSessionCandidate{}
	order := []string{}
	query := func(table string) error {
		has, err := c.hasTable(table)
		if err != nil || !has {
			return err
		}
		titleExpr := "'' AS title"
		if c.hasColumn(table, "title") {
			titleExpr = "title"
		}
		rows, err := c.all("SELECT id, "+titleExpr+", time_updated AS t FROM "+table+" WHERE "+where+" AND parent_id IS NULL AND time_archived IS NULL AND time_updated >= ? ORDER BY time_updated DESC", args...)
		if err != nil {
			return err
		}
		for _, r := range rows {
			id := ocString(r[0])
			if id == "" {
				continue
			}
			title := ocString(r[1])
			t := ocNum(r[2])
			if math.IsNaN(t) || math.IsInf(t, 0) {
				t = 0
			}
			prev, exists := byID[id]
			if !exists {
				order = append(order, id)
				byID[id] = OpencodeSessionCandidate{ID: id, Title: title, TimeUpdated: t}
			} else if t > prev.TimeUpdated {
				if title == "" {
					title = prev.Title
				}
				byID[id] = OpencodeSessionCandidate{ID: id, Title: title, TimeUpdated: t}
			} else if prev.Title == "" && title != "" {
				prev.Title = title
				byID[id] = prev
			}
		}
		return nil
	}
	if err := query("session_v2"); err != nil {
		return nil
	}
	if err := query("session"); err != nil {
		return nil
	}
	out := make([]OpencodeSessionCandidate, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].TimeUpdated > out[j].TimeUpdated
	})
	return out
}

// OpencodeSessionIn is opencodeSessionIn: the session OpenCode most
// recently worked on in cwd, for a pane whose OpenCode doesn't report its
// session to herdr. Subagents' and archived sessions are left out, and so
// are those last worked on before since (ms). win compares folders as on
// Windows (however herdr writes them).
func OpencodeSessionIn(db, cwd string, win bool, since float64) (string, bool) {
	list := OpencodeSessionsIn(db, cwd, win, since)
	if len(list) == 0 {
		return "", false
	}
	return list[0].ID, true
}
// OpencodeCopiesDir is where the copies are written.
func OpencodeCopiesDir() string { return filepath.Join(nodeTmpdir(), "alma-opencode-history") }

var (
	// ocMu holds the caches and the watching connections, and a copy
	// while it is brought up to date: the TypeScript does each call in
	// one go.
	ocMu       sync.Mutex
	ocStamps   jsMapCache[string]       // the database's state each copy was last brought up to, by file
	ocWatchers jsMapCache[*ocConn]      // a connection held open on each database
	ocSeen     jsMapCache[*copyWritten] // what each copy has, by file
	ocInDir     jsMapCache[ocFound]     // OpencodeSessionFor's lookups
	ocListInDir jsMapCache[ocFoundList] // OpencodeSessionsFor's lookups
)

type ocFound struct {
	stamp string
	id    string
	ok    bool
}

type ocFoundList struct {
	stamp string
	list  []OpencodeSessionCandidate
}
// ocDataVersion is dataVersion: SQLite's own count of the writes other
// connections made, as one held connection sees it (PRAGMA data_version).
// The files' times and sizes alone may not move with a write: the WAL
// OpenCode reuses from its start after a checkpoint keeps its size, and a
// time can lag the write.
func ocDataVersion(db string) string {
	c, ok := ocWatchers.get(db)
	if !ok {
		c = ocOpen(db)
		if c == nil {
			return "-"
		}
		ocWatchers.set(db, c)
		if _, old, ok := ocWatchers.trimTo(8); ok {
			old.close()
		}
	}
	var n int64
	if err := c.c.QueryRowContext(context.Background(), "PRAGMA data_version").Scan(&n); err != nil {
		ocWatchers.del(db)
		c.close()
		return "-"
	}
	return strconv.FormatInt(n, 10)
}

func ocDBStamp(db string) (string, bool) {
	st := func(f string) string {
		fi, err := os.Stat(f)
		if err != nil {
			return "-"
		}
		return strconv.FormatUint(fileIno(fi), 10) + ":" + jsonx.FormatNumber(mtimeMs(fi)) + ":" + strconv.FormatInt(fi.Size(), 10)
	}
	main := st(db)
	if main == "-" {
		if c, ok := ocWatchers.get(db); ok {
			ocWatchers.del(db)
			c.close()
		}
		return "", false
	}
	return main + "/" + st(db+"-wal") + "/" + ocDataVersion(db), true
}

// OpencodeHistoryCopy is opencodeHistoryCopy: a transcript-shaped copy of
// an OpenCode session, brought up to date (the lines it lacks are added at
// its end); ok=false when the database has no such session or the copy
// can't be written.
func OpencodeHistoryCopy(id, db, dir string) (string, bool) {
	if !reOpencodeSession.MatchString(id) {
		return "", false
	}
	ocMu.Lock()
	defer ocMu.Unlock()
	file := filepath.Join(dir, id+".jsonl")
	// The database, as of its last write: unchanged since the last copy, nothing to read.
	stamp, ok := ocDBStamp(db)
	if !ok {
		return "", false
	}
	if s, ok := ocStamps.get(file); ok && s == stamp && exists(file) {
		return file, true
	}
	lines, ok := OpencodeLines(db, id)
	if !ok {
		return "", false
	}
	ocStamps.set(file, stamp)
	ocStamps.trim()
	if !syncCopy(file, dir, lines, &ocSeen) {
		return "", false
	}
	return file, true
}

// IsOpencodeCopy is isOpencodeCopy: whether transcript is such a copy.
func IsOpencodeCopy(transcript string) bool {
	return strings.HasPrefix(nodepath.Resolve(transcript), nodepath.Resolve(OpencodeCopiesDir())+string(filepath.Separator))
}

// OpencodeSessionFor is opencodeSessionFor: OpencodeSessionIn on this OS,
// read again only when the database has changed.
func OpencodeSessionFor(cwd string, since float64, db string) (string, bool) {
	if cwd == "" {
		return "", false
	}
	ocMu.Lock()
	defer ocMu.Unlock()
	stamp, ok := ocDBStamp(db)
	if !ok {
		return "", false
	}
	key := db + "\x00" + cwd + "\x00" + jsonx.FormatNumber(since)
	if known, ok := ocInDir.get(key); ok && known.stamp == stamp {
		return known.id, known.ok
	}
	id, found := OpencodeSessionIn(db, cwd, runtime.GOOS == "windows", since)
	ocInDir.set(key, ocFound{stamp: stamp, id: id, ok: found})
	ocInDir.trim()
	return id, found
}

// OpencodeSessionsFor is opencodeSessionsFor: OpencodeSessionsIn on this OS,
// read again only when the database has changed.
func OpencodeSessionsFor(cwd string, since float64, db string) []OpencodeSessionCandidate {
	if cwd == "" {
		return nil
	}
	ocMu.Lock()
	defer ocMu.Unlock()
	stamp, ok := ocDBStamp(db)
	if !ok {
		return nil
	}
	key := db + "\x00" + cwd + "\x00" + jsonx.FormatNumber(since)
	if known, ok := ocListInDir.get(key); ok && known.stamp == stamp {
		return known.list
	}
	list := OpencodeSessionsIn(db, cwd, runtime.GOOS == "windows", since)
	ocListInDir.set(key, ocFoundList{stamp: stamp, list: list})
	ocListInDir.trim()
	return list
}

// OpencodeSessionsNamed is opencodeSessionsNamed: OpencodeSessionsTitled,
// read again only when the database has changed.
func OpencodeSessionsNamed(paneTitle, db string) []OpencodeSessionCandidate {
	if want, _ := opencodeTitle(paneTitle); want == "" {
		return nil
	}
	ocMu.Lock()
	defer ocMu.Unlock()
	stamp, ok := ocDBStamp(db)
	if !ok {
		return nil
	}
	key := db + "\x00\x00" + paneTitle
	if known, ok := ocListInDir.get(key); ok && known.stamp == stamp {
		return known.list
	}
	list := OpencodeSessionsTitled(db, paneTitle)
	ocListInDir.set(key, ocFoundList{stamp: stamp, list: list})
	ocListInDir.trim()
	return list
}

// OpencodeTabStarts is OpencodeTabStarts: when each pane's agent (OpenCode,
// or Grok Build) was first seen, the fence OpencodeSessionFor reads a
// pane's session after. A pane already running it when Alma started (seen
// within settle of born) has no fence: its session may be one it resumed
// and has not written to since.
type OpencodeTabStarts struct {
	mu                  sync.Mutex
	seen                jsMapCache[float64]
	gone                map[string]float64
	born, settle, slack float64
	kind                string
}

// tabStartsLapse is how long a pane may show no agent at all and keep its
// fence: herdr misses a running agent for a look now and then (a sleeping
// or redrawn pane, a Windows console's process list), and a fence moved
// to that moment hid the chat the agent was in until it wrote again
// (Discord: lingran). Another agent, or none for longer, starts afresh.
const tabStartsLapse = 20_000

// NewOpencodeTabStarts is `new OpencodeTabStarts(born, settle, slack,
// kind)`; the TypeScript's defaults are now, 15000, 2000 and "opencode".
func NewOpencodeTabStarts(born, settle, slack float64, kind string) *OpencodeTabStarts {
	return &OpencodeTabStarts{born: born, settle: settle, slack: slack, kind: kind}
}

// Since is since(): the fence for a pane, in ms; 0 when it isn't this
// agent's (its next one starts afresh). agent "" is null.
func (s *OpencodeTabStarts) Since(paneID, agent string, now float64) float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if agent != s.kind {
		if _, had := s.seen.get(paneID); had && agent == "" {
			if s.gone == nil {
				s.gone = map[string]float64{}
			}
			if _, was := s.gone[paneID]; !was {
				if len(s.gone) >= 256 {
					clear(s.gone)
				}
				s.gone[paneID] = now
			}
			return 0
		}
		s.seen.del(paneID)
		delete(s.gone, paneID)
		return 0
	}
	if at, was := s.gone[paneID]; was {
		delete(s.gone, paneID)
		if now-at > tabStartsLapse {
			s.seen.del(paneID)
		}
	}
	t, ok := s.seen.get(paneID)
	if !ok {
		t = now - s.slack
		if now-s.born < s.settle {
			t = 0
		}
		s.seen.set(paneID, t)
		s.seen.trimTo(256)
	}
	return t
}
