package herdrtranscript

import (
	"crypto/sha1"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/jsurl"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodepath"
)

// grok-history.ts: Grok Build's sessions as a chat.
//
// Grok Build (`grok`) keeps each session in its own folder,
// `~/.grok/sessions/<the folder it ran in, URL-encoded>/<session id>/`:
// `chat_history.jsonl` holds the conversation in OpenAI's chat shape,
// `summary.json` its folder and title, and `rewind_points.jsonl` when each
// prompt was sent. The lines are read into Claude Code's transcript lines,
// written to a copy the chat follows as it follows Claude Code's file; the
// copy only grows, so the byte offsets the chat holds stay good. Newer
// versions may keep a session in a second place (groktranscripts.go).

// CopyLine is one transcript line of a copy (Grok's, OpenCode's) and what
// it stands for: Key is the same however often the session is read.
type CopyLine struct {
	Key  string
	Line *jsonx.Object
}

// GrokLine is a line of a Grok Build session's copy.
type GrokLine = CopyLine

// GrokHome is grokHome: $GROK_HOME (env, trimmed) when absolute, else
// home/.grok.
func GrokHome(env, home string) string {
	if g := jsonx.TrimJS(env); g != "" && nodepath.IsAbs(g) {
		return g
	}
	return filepath.Join(home, ".grok")
}

// GrokSessionsDir is grokSessionsDir(home).
func GrokSessionsDir(home string) string { return filepath.Join(home, "sessions") }

var reGrokSessionID = lazyre.New(`^(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// grokObj is the TypeScript's obj(): an object, else an empty one.
func grokObj(v any) *jsonx.Object {
	if o, ok := v.(*jsonx.Object); ok && o != nil {
		return o
	}
	return jsonx.NewObject()
}

// grokStr is str(): a string, else "".
func grokStr(v any) string {
	s, _ := v.(string)
	return s
}

// grokArgs is args(): an object as is (an array as {}), else the string
// parsed, {} when it is not an object's JSON.
func grokArgs(raw any) *jsonx.Object {
	switch raw.(type) {
	case *jsonx.Object, []any:
		return grokObj(raw)
	}
	v, err := jsonx.Parse([]byte(grokStr(raw)))
	if err != nil {
		return jsonx.NewObject()
	}
	return grokObj(v)
}

// GrokTool is grokTool: a Grok Build tool call under the name and input of
// Claude Code's matching tool. Keys whose value is undefined are left out,
// as JSON.stringify leaves them.
func GrokTool(name string, a *jsonx.Object) (string, *jsonx.Object) {
	switch name {
	case "run_terminal_command":
		return "Bash", obj("command", getU(a, "command"), "description", getU(a, "description"))
	case "read_file":
		return "Read", obj("file_path", orDefault(getU(a, "target_file"), getU(a, "file_path")), "offset", getU(a, "offset"), "limit", getU(a, "limit"))
	case "write":
		return "Write", obj("file_path", getU(a, "file_path"), "content", getU(a, "content"))
	case "search_replace":
		return "Edit", obj("file_path", getU(a, "file_path"), "old_string", orDefault(getU(a, "old_string"), ""), "new_string", orDefault(getU(a, "new_string"), ""), "replace_all", getU(a, "replace_all"))
	case "list_dir":
		return "Bash", obj("command", jsonx.TrimJS("ls "+grokStr(a.Val("target_directory"))))
	case "grep":
		return "Grep", obj("pattern", getU(a, "pattern"), "path", orDefault(getU(a, "path"), undef), "glob", orDefault(getU(a, "glob"), undef))
	case "todo_write":
		todos, ok := a.Val("todos").([]any)
		if !ok {
			todos = []any{}
		}
		return "TodoWrite", obj("todos", todos)
	case "web_fetch":
		return "WebFetch", obj("url", getU(a, "url"))
	case "web_search":
		return "WebSearch", obj("query", getU(a, "query"))
	case "ask_user_question":
		return "AskUserQuestion", obj("questions", getU(a, "questions"))
	case "spawn_subagent":
		return "Agent", obj("description", getU(a, "description"), "prompt", getU(a, "prompt"))
	// The names in the sessions its agent host writes (groktranscripts.go).
	case "Shell":
		return "Bash", obj("command", getU(a, "command"), "description", getU(a, "description"))
	case "Read":
		return "Read", obj("file_path", orDefault(getU(a, "file_path"), getU(a, "path")), "offset", getU(a, "offset"), "limit", getU(a, "limit"))
	case "Write":
		return "Write", obj("file_path", orDefault(getU(a, "file_path"), getU(a, "path")), "content", orDefault(getU(a, "content"), getU(a, "contents")))
	case "StrReplace":
		return "Edit", obj("file_path", orDefault(getU(a, "file_path"), getU(a, "path")), "old_string", orDefault(getU(a, "old_string"), ""), "new_string", orDefault(getU(a, "new_string"), ""), "replace_all", getU(a, "replace_all"))
	case "List", "LS":
		return "Bash", obj("command", jsonx.TrimJS("ls "+grokStr(orDefault(getU(a, "path"), getU(a, "target_directory")))))
	case "Delete":
		return "Bash", obj("command", jsonx.TrimJS("rm "+grokStr(getU(a, "path"))))
	case "Glob":
		return "Glob", obj("pattern", orDefault(getU(a, "pattern"), getU(a, "glob_pattern")), "path", orDefault(getU(a, "path"), getU(a, "target_directory")))
	case "WebSearch":
		return "WebSearch", obj("query", orDefault(getU(a, "query"), getU(a, "search_term")))
	case "Task":
		return "Agent", obj("description", getU(a, "description"), "prompt", getU(a, "prompt"))
	case "AskQuestion":
		list, _ := a.Val("questions").([]any)
		questions := []any{}
		for _, raw := range list {
			q := grokObj(raw)
			questions = append(questions, obj("question", orDefault(getU(q, "question"), getU(q, "prompt")), "options", getU(q, "options")))
		}
		return "AskUserQuestion", obj("questions", questions)
	}
	return name, a
}

// grokTextOf is textOf(): a string, or the text parts joined by newlines,
// an image as `[image]`.
func grokTextOf(content any) string {
	if s, ok := content.(string); ok {
		return s
	}
	list, ok := content.([]any)
	if !ok {
		return ""
	}
	var parts []string
	for _, c := range list {
		o := grokObj(c)
		t := ""
		switch grokStr(o.Val("type")) {
		case "text":
			t = grokStr(o.Val("text"))
		case "image_url", "image":
			t = "[image]"
		}
		if t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n")
}

var (
	reGrokQuery    = lazyre.New(`<user_query>\n?([\s\S]*?)\n?</user_query>`)
	reGrokReminder = lazyre.New(`<system-reminder>[\s\S]*?</system-reminder>`)
)

// GrokUserText is grokUserText: what the person typed, from a user line;
// ok=false for the lines Grok adds itself (its `<user_info>` and rules,
// skill and server reminders).
func GrokUserText(o *jsonx.Object) (string, bool) {
	if jsonx.Truthy(o.Val("synthetic_reason")) {
		return "", false
	}
	raw := grokTextOf(o.Val("content"))
	if q := reGrokQuery.FindStringSubmatch(raw); q != nil {
		t := jsonx.TrimJS(q[1])
		return t, t != ""
	}
	if strings.HasPrefix(strings.TrimLeftFunc(raw, jsonx.IsJSSpace), "<user_info>") {
		return "", false
	}
	t := jsonx.TrimJS(reGrokReminder.ReplaceAllLiteralString(raw, ""))
	return t, t != ""
}

// grokPromptTimes is promptTimes(): when each prompt was sent, by its index.
func grokPromptTimes(dir string) map[float64]string {
	out := map[float64]string{}
	b, err := os.ReadFile(filepath.Join(dir, "rewind_points.jsonl"))
	if err != nil {
		return out
	}
	for _, l := range strings.Split(decode(b), "\n") {
		if jsonx.TrimJS(l) == "" {
			continue
		}
		v, err := jsonx.Parse([]byte(l))
		if err != nil {
			continue
		}
		o := grokObj(v)
		idx, ok1 := o.Val("prompt_index").(float64)
		at, ok2 := o.Val("created_at").(string)
		if ok1 && ok2 {
			out[idx] = at // -0 and 0 are one key, as in a Map
		}
	}
	return out
}

func grokSummaryOf(dir string) *jsonx.Object {
	b, err := os.ReadFile(filepath.Join(dir, "summary.json"))
	if err != nil {
		return jsonx.NewObject()
	}
	v, err := jsonx.Parse([]byte(decode(b)))
	if err != nil {
		return jsonx.NewObject()
	}
	return grokObj(v)
}

// GrokLines is grokLines: a session folder's chat as transcript lines,
// oldest first; ok=false when it has no chat_history.jsonl to read.
func GrokLines(dir string) ([]GrokLine, bool) {
	b, err := os.ReadFile(filepath.Join(dir, "chat_history.jsonl"))
	if err != nil {
		return grokTranscriptLines(dir)
	}
	buf := decode(b)
	summary := grokSummaryOf(dir)
	info := grokObj(summary.Val("info"))
	session := grokStr(info.Val("id"))
	if session == "" {
		session = nodeBasename(dir, runtime.GOOS == "windows")
	}
	cwd := orUndef(grokStr(info.Val("cwd")))
	times := grokPromptTimes(dir)
	var at any = orUndef(grokStr(summary.Val("created_at")))
	out := []GrokLine{}
	seen := map[string]int{}
	// A line is whole once its newline is written; the one still being written waits.
	var whole []string
	if end := strings.LastIndexByte(buf, '\n'); end >= 0 {
		whole = strings.Split(buf[:end], "\n")
	}
	for _, raw := range whole {
		if jsonx.TrimJS(raw) == "" {
			continue
		}
		v, err := jsonx.Parse([]byte(raw))
		if err != nil {
			continue
		}
		o := grokObj(v)
		// The same line twice ("ok" sent twice) is two lines: keyed by its text and how often it came.
		sum := sha1.Sum([]byte(raw))
		h := hex.EncodeToString(sum[:])[:16]
		n := seen[h]
		seen[h] = n + 1
		key := session + ":" + h + ":" + strconv.Itoa(n)
		line := func(typ, k string, message *jsonx.Object) *jsonx.Object {
			return obj("type", typ, "uuid", k, "timestamp", at, "sessionId", session, "cwd", cwd, "message", message)
		}
		assistant := func(k string, block *jsonx.Object) {
			msg := obj("role", "assistant", "model", orUndef(grokStr(o.Val("model_id"))), "content", []any{block})
			out = append(out, GrokLine{Key: k, Line: line("assistant", k, msg)})
		}
		switch grokStr(o.Val("type")) {
		case "user":
			if idx, ok := o.Val("prompt_index").(float64); ok {
				if t, ok := times[idx]; ok {
					at = t
				}
			}
			if text, ok := GrokUserText(o); ok {
				out = append(out, GrokLine{Key: key, Line: line("user", key, obj("role", "user", "content", text))})
			}
		case "reasoning":
			summary, _ := o.Val("summary").([]any)
			var parts []string
			for _, s := range summary {
				if t := grokStr(grokObj(s).Val("text")); t != "" {
					parts = append(parts, t)
				}
			}
			text := strings.Join(parts, "\n\n")
			if jsonx.TrimJS(text) != "" {
				assistant(key, obj("type", "thinking", "thinking", text))
			}
		case "assistant":
			if text := grokTextOf(o.Val("content")); jsonx.TrimJS(text) != "" {
				assistant(key+":text", obj("type", "text", "text", text))
			}
			calls, _ := o.Val("tool_calls").([]any)
			for _, raw := range calls {
				c := grokObj(raw)
				id := grokStr(c.Val("id"))
				if id == "" {
					continue
				}
				fn := grokObj(c.Val("function"))
				name := grokStr(c.Val("name"))
				if name == "" {
					name = grokStr(fn.Val("name"))
				}
				tn, input := GrokTool(name, grokArgs(orDefault(getU(c, "arguments"), getU(fn, "arguments"))))
				assistant(key+":"+id, obj("type", "tool_use", "id", id, "name", tn, "input", input))
			}
		case "tool_result", "tool":
			id := grokStr(o.Val("tool_call_id"))
			if id == "" {
				break
			}
			block := obj("type", "tool_result", "tool_use_id", id, "content", grokTextOf(o.Val("content")))
			if o.Val("is_error") == true {
				block.Set("is_error", true)
			}
			out = append(out, GrokLine{Key: key, Line: line("user", key, obj("role", "user", "content", []any{block}))})
		}
	}
	return out, true
}

// grokDecodeDir is decodeDir(): a session folder's name decoded into the
// folder Grok ran in; ok=false where decodeURIComponent throws.
func grokDecodeDir(name string) (string, bool) { return jsurl.DecodeURIComponent(name) }

var (
	reGrokTrailingBackslashes = lazyre.New(`\\+$`)
	reGrokTrailingSlashes     = lazyre.New(`/+$`)
)

// GrokSameDir is grokSameDir: two folders compared as Grok's are. On
// Windows without `\\?\`, backslashes, lower case; never a trailing
// separator. (A capital sigma lowers to σ here where JS picks ς at a
// word's end; the dotted capital I is lowered as JS lowers it.)
func GrokSameDir(a, b string, win bool) bool {
	if win {
		w := func(d string) string {
			x := strings.ReplaceAll(jsonx.TrimJS(d), "/", `\`)
			if strings.HasPrefix(x, `\\?\UNC\`) {
				x = `\\` + x[8:]
			} else if strings.HasPrefix(x, `\\?\`) {
				x = x[4:]
			}
			x = strings.ReplaceAll(nodepath.Win32Normalize(x), "İ", "i̇")
			return reGrokTrailingBackslashes.ReplaceAllLiteralString(strings.ToLower(x), "")
		}
		return w(a) == w(b)
	}
	p := func(d string) string {
		x := reGrokTrailingSlashes.ReplaceAllLiteralString(posixResolve(d), "")
		if x == "" {
			return "/"
		}
		return x
	}
	return p(a) == p(b)
}

// GrokSessionDir is grokSessionDir: the folder of a session, found among
// all of Grok's.
func GrokSessionDir(id, sessions string) (string, bool) {
	if !reGrokSessionID.MatchString(id) {
		return "", false
	}
	old := ""
	projects, _ := readdirNames(sessions)
	for _, p := range projects {
		dir := filepath.Join(sessions, p, id)
		if _, err := os.Stat(filepath.Join(dir, "chat_history.jsonl")); err == nil {
			old = dir
			break
		}
	}
	dir := grokNewer(old, grokTranscriptDir(id, sessions))
	return dir, dir != ""
}

// readdirNames is fs.readdirSync: the names, sorted as libuv sorts them.
func readdirNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names, nil
}

// GrokSessionIn is grokSessionIn: the session Grok most recently wrote to
// in cwd, for a pane whose Grok doesn't report its session to herdr. Those
// last written before since (ms) are left out.
func GrokSessionIn(cwd string, since float64, sessions string, win bool) (string, bool) {
	for _, c := range GrokSessionsIn(cwd, sessions, win) {
		if c.Written >= since {
			return c.ID, true
		}
	}
	return "", false
}

// GrokSessionCandidate is one of Grok's sessions in a folder, with when its
// chat_history.jsonl was last written (ms).
type GrokSessionCandidate struct {
	ID      string
	Written float64
}

// GrokSessionsIn is grokSessionsIn: Grok's sessions in cwd, the most
// recently written first.
func GrokSessionsIn(cwd, sessions string, win bool) []GrokSessionCandidate {
	if cwd == "" {
		return nil
	}
	projects, _ := readdirNames(sessions)
	cwds := []string{cwd}
	realCwd := ""
	if !win {
		if r, err := filepath.EvalSymlinks(cwd); err == nil && r != "" && !GrokSameDir(r, cwd, false) {
			realCwd = r
			cwds = append(cwds, r)
		}
	}
	var out []GrokSessionCandidate
	for _, p := range projects {
		dir, ok := grokDecodeDir(p)
		if !ok || dir == "" {
			continue
		}
		if !GrokSameDir(dir, cwd, win) && (realCwd == "" || !GrokSameDir(dir, realCwd, false)) {
			continue
		}
		ids, err := readdirNames(filepath.Join(sessions, p))
		if err != nil {
			continue
		}
		for _, id := range ids {
			if !reGrokSessionID.MatchString(id) {
				continue
			}
			fi, err := os.Stat(filepath.Join(sessions, p, id, "chat_history.jsonl"))
			if err != nil {
				continue
			}
			out = append(out, GrokSessionCandidate{ID: id, Written: mtimeMs(fi)})
		}
	}
	// A session in both places counts once, by its later write.
	for _, c := range grokTranscriptsIn(cwds, sessions, win) {
		if i := slices.IndexFunc(out, func(o GrokSessionCandidate) bool { return o.ID == c.ID }); i >= 0 {
			out[i].Written = max(out[i].Written, c.Written)
		} else {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Written > out[j].Written })
	return out
}

// GrokSessionsFor is grokSessionsFor: GrokSessionsIn on this OS, looked up
// again at most every two seconds per folder.
func GrokSessionsFor(cwd, sessions string, now float64) []GrokSessionCandidate {
	if cwd == "" {
		return nil
	}
	key := sessions + "\x00" + cwd
	grokMu.Lock()
	known, ok := grokListed.get(key)
	grokMu.Unlock()
	if ok && now-known.at < 2000 {
		return known.list
	}
	list := GrokSessionsIn(cwd, sessions, runtime.GOOS == "windows")
	grokMu.Lock()
	grokListed.set(key, grokList{at: now, list: list})
	grokListed.trim()
	grokMu.Unlock()
	return list
}

type grokList struct {
	at   float64
	list []GrokSessionCandidate
}

// GrokSessionTitle returns the session_summary recorded in a Grok Build
// session's summary.json, or "" when absent.
func GrokSessionTitle(id, sessions string) string {
	src, ok := GrokSessionDir(id, sessions)
	if !ok {
		return ""
	}
	return jsonx.TrimJS(grokStr(grokSummaryOf(src).Val("session_summary")))
}

// GrokCopiesDir is grokCopiesDir: where the copies are written.
func GrokCopiesDir() string { return filepath.Join(nodeTmpdir(), "alma-grok-history") }

// jsMapCache is a Map the TypeScript trims to 64 entries by deleting its
// first key: setting a key it has keeps the key's place.
type jsMapCache[V any] struct {
	keys []string
	vals map[string]V
}

func (m *jsMapCache[V]) get(k string) (V, bool) {
	v, ok := m.vals[k]
	return v, ok
}

func (m *jsMapCache[V]) set(k string, v V) {
	if m.vals == nil {
		m.vals = map[string]V{}
	}
	if _, ok := m.vals[k]; !ok {
		m.keys = append(m.keys, k)
	}
	m.vals[k] = v
}

// trim deletes the first key once there are more than 64.
func (m *jsMapCache[V]) trim() { m.trimTo(64) }

// trimTo deletes the first key once there are more than n, and gives it.
func (m *jsMapCache[V]) trimTo(n int) (string, V, bool) {
	var zero V
	if len(m.keys) <= n {
		return "", zero, false
	}
	k := m.keys[0]
	v := m.vals[k]
	delete(m.vals, k)
	m.keys = m.keys[1:]
	return k, v, true
}

// del is Map.delete.
func (m *jsMapCache[V]) del(k string) {
	if _, ok := m.vals[k]; !ok {
		return
	}
	delete(m.vals, k)
	for i, x := range m.keys {
		if x == k {
			m.keys = append(m.keys[:i:i], m.keys[i+1:]...)
			break
		}
	}
}

// copyWritten is what a copy has: its size when last seen and the keys of
// its lines.
type copyWritten struct {
	size int
	keys map[string]bool
}

var (
	// grokMu holds the copies' caches, and a copy while it is brought up
	// to date: the TypeScript does each call in one go.
	grokMu     sync.Mutex
	grokStamps jsMapCache[string]       // each session's files as last read, by copy
	grokSeen   jsMapCache[*copyWritten] // what each copy has, by file
	grokInDir  jsMapCache[grokFound]    // grokSessionFor's lookups
	grokListed jsMapCache[grokList]     // grokSessionsFor's lookups
)

type grokFound struct {
	at float64
	id string
	ok bool
}

func grokStampOf(dir string) (string, bool) {
	st := func(f string) string {
		fi, err := os.Stat(filepath.Join(dir, f))
		if err != nil {
			return "-"
		}
		return jsonx.FormatNumber(mtimeMs(fi)) + ":" + strconv.FormatInt(fi.Size(), 10)
	}
	chat := st("chat_history.jsonl")
	if chat == "-" {
		chat = st(grokIDOf(dir) + ".jsonl")
	}
	if chat == "-" {
		return "", false
	}
	return chat + "/" + st("rewind_points.jsonl"), true
}

// copyKeysOf is keysOf: what the copy file has, read again only when its
// size changed since seen; nil when it can't be read.
func copyKeysOf(file string, seen *jsMapCache[*copyWritten]) *copyWritten {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	if known, ok := seen.get(file); ok && known.size == len(b) {
		return known
	}
	keys := map[string]bool{}
	for _, line := range strings.Split(decode(b), "\n") {
		if line == "" {
			continue
		}
		v, err := jsonx.Parse([]byte(line))
		if err != nil {
			continue
		}
		if k, ok := get(v, "uuid").(string); ok {
			keys[k] = true
		}
	}
	out := &copyWritten{size: len(b), keys: keys}
	seen.set(file, out)
	seen.trim()
	return out
}

// syncCopy brings a copy up to lines: written whole (through a temp file)
// when it can't be read, else the lines it lacks added at its end.
func syncCopy(file, dir string, lines []CopyLine, seen *jsMapCache[*copyWritten]) bool {
	have := copyKeysOf(file, seen)
	if have == nil {
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return false
		}
		var b strings.Builder
		for i, l := range lines {
			if i > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(jsonx.MarshalString(l.Line))
		}
		text := b.String()
		if text != "" {
			text += "\n"
		}
		tmp := file + "." + strconv.Itoa(os.Getpid()) + ".tmp"
		if err := os.WriteFile(tmp, []byte(text), 0o666); err != nil {
			return false
		}
		return os.Rename(tmp, file) == nil
	}
	var add []CopyLine
	for _, l := range lines {
		if !have.keys[l.Key] {
			add = append(add, l)
		}
	}
	if len(add) == 0 {
		return true
	}
	var b strings.Builder
	for _, l := range add {
		b.WriteString(jsonx.MarshalString(l.Line))
		b.WriteByte('\n')
	}
	text := b.String()
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o666)
	if err != nil {
		return false
	}
	_, werr := f.WriteString(text)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		return false
	}
	for _, l := range add {
		have.keys[l.Key] = true
	}
	have.size += len(text)
	return true
}

// GrokHistoryCopy is grokHistoryCopy: a transcript-shaped copy of a Grok
// Build session, brought up to date (the lines it lacks are added at its
// end); ok=false when Grok has no such session or the copy can't be
// written.
func GrokHistoryCopy(id, sessions, dir string) (string, bool) {
	src, ok := GrokSessionDir(id, sessions)
	if !ok {
		return "", false
	}
	return GrokHistoryCopyDir(id, src, dir)
}

// GrokHistoryCopyDir converts a Grok Build session directory (local or
// mirrored from a remote machine) into a Claude-format transcript copy in dir.
func GrokHistoryCopyDir(id, src, dir string) (string, bool) {
	if id == "" || src == "" || dir == "" {
		return "", false
	}
	if !exists(filepath.Join(src, "chat_history.jsonl")) {
		dir = filepath.Join(dir, "agent-host") // a session in both places has a copy of each
	}
	grokMu.Lock()
	defer grokMu.Unlock()
	file := filepath.Join(dir, id+".jsonl")
	stamp, ok := grokStampOf(src)
	if !ok {
		return "", false
	}
	if s, ok := grokStamps.get(file); ok && s == stamp && exists(file) {
		return file, true
	}
	lines, ok := GrokLines(src)
	if !ok {
		return "", false
	}
	grokStamps.set(file, stamp)
	grokStamps.trim()
	if !syncCopy(file, dir, lines, &grokSeen) {
		return "", false
	}
	return file, true
}

// GrokSessionFor is grokSessionFor: GrokSessionIn on this OS, looked up
// again at most every two seconds per folder.
func GrokSessionFor(cwd string, since float64, sessions string, now float64) (string, bool) {
	if cwd == "" {
		return "", false
	}
	key := sessions + "\x00" + cwd + "\x00" + jsonx.FormatNumber(since)
	grokMu.Lock()
	known, ok := grokInDir.get(key)
	grokMu.Unlock()
	if ok && now-known.at < 2000 {
		return known.id, known.ok
	}
	id, found := GrokSessionIn(cwd, since, sessions, runtime.GOOS == "windows")
	grokMu.Lock()
	grokInDir.set(key, grokFound{at: now, id: id, ok: found})
	grokInDir.trim()
	grokMu.Unlock()
	return id, found
}
