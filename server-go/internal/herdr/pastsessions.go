package herdr

// Past sessions (past-sessions.ts): Claude Code and Codex sessions on disk
// for a herdr workspace's folder that no tab holds now. They show on the
// archived list, so a session begun in a terminal, or closed without
// Archive, opens again in its own workspace instead of a new project and a
// new chat.
//
// Claude keeps a session as <config>/projects/<folder, every character but
// letters and digits as '-'>/<id>.jsonl; Codex keeps its threads, with
// their folder, in the newest state_N.sqlite of its home.

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/store"
)

// PastPerFolder is how many past sessions a folder lists, newest first;
// PastMaxAgeMs how old they may be.
const (
	PastPerFolder = 20
	PastMaxAgeMs  = 60 * 24 * 60 * 60 * 1000
)

const pastPrefix = "past:"

// PastID is pastId: a past session's id on the archived list.
func PastID(agent, session string) string { return pastPrefix + agent + ":" + session }

// IsPastID is isPastId.
func IsPastID(id string) bool { return strings.HasPrefix(id, pastPrefix) }

var (
	pastSpaces = lazyre.New(`[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]+`)
	pastImage  = lazyre.New(`\[Image #\d+\]`)
	// A line cut off by the read: the first "text" string in it.
	pastCutText = lazyre.New(`"text":("(?:[^"\\]|\\[^\n\r\x{2028}\x{2029}])*")`)
	// Who began a Claude session: "cli" for a person, "sdk-…" for a program.
	pastEntrypoint = lazyre.New(`"entrypoint":"([^"]*)"`)
)

// pastOneLine is oneLine(s, 120): one line, cut to 120 UTF-16 units with
// an ellipsis.
func pastOneLine(s string) string {
	const max = 120
	t := jsonx.TrimJS(pastSpaces.ReplaceAllString(s, " "))
	u := utf16.Encode([]rune(t))
	if len(u) <= max {
		return t
	}
	// A cut through a pair leaves half of it, which JSON carries as U+FFFD here.
	return string(utf16.Decode(u[:max-1])) + "…"
}

// claudeUserText is the text of a user line of a Claude session; ok false
// for a tool result, a command or a note meant for the model.
func claudeUserText(o *jsonx.Object) (string, bool) {
	if o.Val("type") != "user" || jsonx.Truthy(o.Val("isMeta")) || jsonx.Truthy(o.Val("isSidechain")) {
		return "", false
	}
	var content any
	if m, ok := jsonx.AsObject(o.Val("message")); ok {
		content = m.Val("content")
	}
	text := ""
	switch c := content.(type) {
	case string:
		text = c
	case []any:
		for _, part := range c {
			p, ok := jsonx.AsObject(part)
			if !ok {
				continue
			}
			if p.Val("type") == "tool_result" {
				return "", false
			}
			if t, isStr := p.Val("text").(string); p.Val("type") == "text" && isStr {
				text += t + " "
			}
		}
	}
	text = jsonx.TrimJS(pastImage.ReplaceAllString(text, ""))
	if text == "" || strings.HasPrefix(text, "<") {
		return "", false
	}
	return text, true
}

// ClaudeSessionHead is what a Claude session was about.
type ClaudeSessionHead struct{ Title, Ask string }

// ParseClaudeSessionHead is parseClaudeSessionHead: the title the session
// was given (/rename, or the one Claude made), else its first ask; ok
// false when it has no ask at all.
func ParseClaudeSessionHead(text string) (ClaudeSessionHead, bool) {
	// A session a program ran (claude -p, the Agent SDK: Alma's own Claude
	// Code ACP chats) is nobody's herdr chat (Discord: xiaoyumuxi).
	if m := pastEntrypoint.FindStringSubmatch(text); m != nil && strings.HasPrefix(m[1], "sdk-") {
		return ClaudeSessionHead{}, false
	}
	ask, title := "", ""
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "{") {
			continue
		}
		v, err := jsonx.Parse([]byte(line))
		o, isObj := jsonx.AsObject(v)
		if err != nil || !isObj {
			// Cut off by the read (an ask with a pasted image runs to megabytes): its text comes before the image.
			if err != nil && ask == "" && strings.Contains(line, `"type":"user"`) && !strings.Contains(line, `"isMeta":true`) && !strings.Contains(line, `"tool_result"`) {
				if m := pastCutText.FindStringSubmatch(line); m != nil {
					if s, err := jsonx.Parse([]byte(m[1])); err == nil {
						if t := jsonx.TrimJS(pastImage.ReplaceAllString(jsonx.ToString(s), "")); t != "" && !strings.HasPrefix(t, "<") {
							ask = t
						}
					}
				}
			}
			continue
		}
		customTitle, isTitle := o.Val("customTitle").(string)
		summary, isSummary := o.Val("summary").(string)
		switch {
		case o.Val("type") == "custom-title" && isTitle:
			title = customTitle
		case o.Val("type") == "summary" && isSummary && title == "":
			title = summary
		case ask == "":
			ask, _ = claudeUserText(o)
		}
	}
	if ask == "" {
		return ClaudeSessionHead{}, false
	}
	if title == "" {
		title = ask
	}
	return ClaudeSessionHead{Title: pastOneLine(title), Ask: pastOneLine(ask)}, true
}

func readHead(file string, n int) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf := make([]byte, n)
	got := 0
	for got < n {
		k, err := f.Read(buf[got:])
		got += k
		if err != nil || k == 0 {
			break
		}
	}
	return strings.ToValidUTF8(string(buf[:got]), "�"), nil
}

// PastSession is one session on disk.
type PastSession struct {
	Agent, Session, Title string
	Updated               float64
}

type pastHead struct {
	mtime float64
	head  ClaudeSessionHead
	ok    bool
}

// pastHeads is what each session file's head said, by its path, while its
// mtime holds.
var (
	pastHeadsMu sync.Mutex
	pastHeads   = map[string]pastHead{}
)

// ClaudePastSessions is claudePastSessions: a folder's Claude sessions,
// newest first.
func ClaudePastSessions(configDirs []string, folder string, now float64, limit int) []PastSession {
	type sessionFile struct {
		file, id string
		mtime    float64
	}
	var files []sessionFile
	for _, dir := range configDirs {
		proj := filepath.Join(dir, "projects", herdrtranscript.ClaudeProjectDir(folder))
		entries, err := os.ReadDir(proj)
		if err != nil {
			continue
		}
		for _, e := range entries {
			n := e.Name()
			if !strings.HasSuffix(n, ".jsonl") {
				continue
			}
			file := filepath.Join(proj, n)
			st, err := os.Stat(file)
			if err != nil {
				continue
			}
			mtime := float64(st.ModTime().UnixNano()) / 1e6
			if !st.Mode().IsRegular() || now-mtime > PastMaxAgeMs {
				continue
			}
			files = append(files, sessionFile{file: file, id: n[:len(n)-6], mtime: mtime})
		}
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].mtime > files[j].mtime })
	out := []PastSession{}
	seen := map[string]bool{}
	for _, f := range files {
		if len(out) >= limit {
			break
		}
		if seen[f.id] {
			continue
		}
		seen[f.id] = true
		pastHeadsMu.Lock()
		h, known := pastHeads[f.file]
		pastHeadsMu.Unlock()
		if !known || h.mtime != f.mtime {
			text, err := readHead(f.file, 64*1024)
			if err != nil {
				continue
			}
			head, ok := ParseClaudeSessionHead(text)
			h = pastHead{mtime: f.mtime, head: head, ok: ok}
			pastHeadsMu.Lock()
			if len(pastHeads) > 5_000 {
				pastHeads = map[string]pastHead{}
			}
			pastHeads[f.file] = h
			pastHeadsMu.Unlock()
		}
		if !h.ok {
			continue
		}
		out = append(out, PastSession{Agent: "claude", Session: f.id, Title: h.head.Title, Updated: jsRound(f.mtime)})
	}
	return out
}

var pastStateDB = lazyre.New(`^state_\d+\.sqlite$`)

// codexStateDB is the newest state_N.sqlite in a Codex home, "" for none.
func codexStateDB(home string) string {
	entries, err := os.ReadDir(home)
	if err != nil {
		return ""
	}
	file, best := "", 0.0
	for _, e := range entries {
		n := e.Name()
		if !pastStateDB.MatchString(n) {
			continue
		}
		if v := jsonx.StringToNumber(n[6 : len(n)-7]); file == "" || v > best {
			file, best = n, v
		}
	}
	if file == "" {
		return ""
	}
	return filepath.Join(home, file)
}

type codexPastRow struct {
	id, cwd, name, title, ask string
	updated                   float64
}

func pastSQLText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	}
	return ""
}

func pastSQLNum(v any) float64 {
	switch x := v.(type) {
	case int64:
		return float64(x)
	case float64:
		return x
	case string:
		return jsonx.StringToNumber(x)
	}
	return 0
}

// Codex can store a Windows cwd with an extended path prefix. Query both
// spellings and group them under the workspace's own path.
func codexFoldersByCwd(folders []string) map[string]string {
	byCwd := make(map[string]string, len(folders))
	for _, folder := range folders {
		switch {
		case winDriveRe.MatchString(folder) && strings.HasPrefix(folder[2:], `\`):
			byCwd[`\\?\`+folder] = folder
		case strings.HasPrefix(folder, `\\`) && !strings.HasPrefix(folder, `\\?\`) && !strings.HasPrefix(folder, `\\.\`):
			byCwd[`\\?\UNC\`+folder[2:]] = folder
		}
	}
	// An exact match wins if both spellings are workspaces.
	for _, folder := range folders {
		byCwd[folder] = folder
	}
	return byCwd
}

// codexPastRows is one home's threads of these folders, newest first.
func codexPastRows(file string, byCwd map[string]string, now float64) ([]codexPastRow, error) {
	db, err := store.OpenReadOnly(file)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	cols, err := db.Query(`PRAGMA table_info(threads)`)
	if err != nil {
		return nil, err
	}
	has := map[string]bool{}
	for cols.Next() {
		var cid, name, typ, notnull, def, pk any
		if err := cols.Scan(&cid, &name, &typ, &notnull, &def, &pk); err != nil {
			cols.Close()
			return nil, err
		}
		has[pastSQLText(name)] = true
	}
	cols.Close()
	if err := cols.Err(); err != nil {
		return nil, err
	}
	col := func(c string) string {
		if has[c] {
			return c
		}
		return "NULL"
	}
	updated := "updated_at * 1000"
	if has["updated_at_ms"] {
		updated = "COALESCE(updated_at_ms, updated_at * 1000)"
	}
	// A side thread (a sub-agent's, a review's: isSideThread) is part of
	// another chat; codex exec runs are nobody's chat.
	side := ""
	if has["thread_source"] {
		side = "AND (thread_source IS NULL OR thread_source NOT IN ('subagent', 'guardian_review', 'memory_consolidation'))"
	}
	own := side
	if has["source"] {
		own = side + " AND (source IS NULL OR (source NOT LIKE '{%' AND source <> 'exec'))"
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(byCwd)), ",")
	q := `SELECT id, cwd, ` + col("name") + ` AS name, ` + col("title") + ` AS title, ` + col("first_user_message") + ` AS ask, ` + updated + ` AS updated
                     FROM threads WHERE archived = 0 ` + own + ` AND cwd IN (` + marks + `) AND ` + updated + ` >= ?
                     ORDER BY ` + updated + ` DESC`
	args := make([]any, 0, len(byCwd)+1)
	for cwd := range byCwd {
		args = append(args, cwd)
	}
	args = append(args, now-PastMaxAgeMs)
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []codexPastRow
	for rows.Next() {
		var id, cwd, name, title, ask, upd any
		if err := rows.Scan(&id, &cwd, &name, &title, &ask, &upd); err != nil {
			return nil, err
		}
		out = append(out, codexPastRow{id: pastSQLText(id), cwd: pastSQLText(cwd), name: pastSQLText(name), title: pastSQLText(title), ask: pastSQLText(ask), updated: pastSQLNum(upd)})
	}
	return out, rows.Err()
}

// CodexPastSessions is codexPastSessions: the Codex threads of these
// folders, newest first, by folder.
func CodexPastSessions(homes, folders []string, now float64, limit int) map[string][]PastSession {
	out := map[string][]PastSession{}
	if len(folders) == 0 {
		return out
	}
	byCwd := codexFoldersByCwd(folders)
	seen := map[string]bool{}
	for _, home := range homes {
		file := codexStateDB(home)
		if file == "" {
			continue
		}
		rows, err := codexPastRows(file, byCwd, now)
		if err != nil {
			continue // this home can't be read
		}
		for _, r := range rows {
			if seen[r.id] {
				continue
			}
			seen[r.id] = true
			folder := byCwd[r.cwd]
			list := out[folder]
			if len(list) >= limit {
				continue
			}
			title := r.name
			if title == "" {
				title = r.title
			}
			if title == "" {
				title = r.ask
			}
			title = pastOneLine(title)
			if title == "" {
				continue
			}
			out[folder] = append(list, PastSession{Agent: "codex", Session: r.id, Title: title, Updated: jsRound(r.updated)})
		}
	}
	return out
}

// PastFolder is a workspace's folder.
type PastFolder struct{ WorkspaceID, Workspace, Folder string }

// PastFinders are where pastChats looks: a folder's Claude sessions, and
// the Codex threads of these folders by folder.
type PastFinders struct {
	Claude func(folder string) []PastSession
	Codex  func(folders []string) map[string][]PastSession
	// Agy is agy's conversations of these folders by folder (nil: none).
	Agy func(folders []string) map[string][]PastSession
}

// PastChats is pastChats: the past sessions of these workspaces as
// archived-list rows (reason past), newest first, leaving out the sessions
// a tab holds now and those already on the list or hidden from it (skip,
// by agent "\n" session).
func PastChats(workspaces []PastFolder, find PastFinders, skip map[string]bool) []*jsonx.Object {
	out := []*jsonx.Object{}
	var order []string
	byFolder := map[string]PastFolder{}
	for _, w := range workspaces {
		if _, had := byFolder[w.Folder]; w.Folder != "" && !had {
			byFolder[w.Folder] = w
			order = append(order, w.Folder)
		}
	}
	codex := find.Codex(order)
	var agy map[string][]PastSession
	if find.Agy != nil {
		agy = find.Agy(order)
	}
	for _, folder := range order {
		w := byFolder[folder]
		sessions := append(append(find.Claude(folder), codex[folder]...), agy[folder]...)
		for _, s := range sessions {
			if skip[s.Agent+"\n"+s.Session] {
				continue
			}
			out = append(out, obj(
				"id", PastID(s.Agent, s.Session),
				"archived_at", s.Updated,
				"reason", "past",
				"workspace_id", w.WorkspaceID,
				"workspace", w.Workspace,
				"folder", folder,
				"tab", "",
				"title", s.Title,
				"agent", s.Agent,
				"session", s.Session,
				"cwd", folder,
				"args", []any{},
				"last_active_at", s.Updated,
			))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return jsonx.ToNumber(out[i].Val("archived_at")) > jsonx.ToNumber(out[j].Val("archived_at"))
	})
	return out
}
