package herdr

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestParseClaudeSessionHead(t *testing.T) {
	long := strings.Repeat("长", 130)
	for _, c := range []struct {
		name, text, title, ask string
		ok                     bool
	}{
		{"first ask", `{"type":"user","message":{"content":"  fix   the\nbuild "}}`, "fix the build", "fix the build", true},
		{"no ask", `{"type":"summary","summary":"S"}` + "\n" + `{"type":"assistant","message":{"content":"hi"}}`, "", "", false},
		{"summary", `{"type":"summary","summary":"Build fix"}` + "\n" + `{"type":"user","message":{"content":"fix it"}}`, "Build fix", "fix it", true},
		{"custom title wins", `{"type":"custom-title","customTitle":"Mine"}` + "\n" + `{"type":"summary","summary":"Theirs"}` + "\n" + `{"type":"user","message":{"content":"ask"}}`, "Mine", "ask", true},
		{"last custom title", `{"type":"custom-title","customTitle":"A"}` + "\n" + `{"type":"custom-title","customTitle":"B"}` + "\n" + `{"type":"user","message":{"content":"ask"}}`, "B", "ask", true},
		{"meta, commands and tool results skipped",
			`{"type":"user","isMeta":true,"message":{"content":"meta"}}` + "\n" +
				`{"type":"user","message":{"content":"<command-name>/clear</command-name>"}}` + "\n" +
				`{"type":"user","isSidechain":true,"message":{"content":"side"}}` + "\n" +
				`{"type":"user","message":{"content":[{"type":"text","text":"x"},{"type":"tool_result","content":"r"}]}}` + "\n" +
				`{"type":"user","message":{"content":[{"type":"text","text":"see"},{"type":"image"},{"type":"text","text":"[Image #1] this"}]}}`,
			"see this", "see this", true},
		{"image only", `{"type":"user","message":{"content":"[Image #2]"}}`, "", "", false},
		{"cut off", `{"type":"user","message":{"content":[{"type":"text","text":"look \"here\" [Image #1]"},{"type":"image","source":{"data":"AAAA`, `look "here"`, `look "here"`, true},
		{"cut off meta", `{"type":"user","isMeta":true,"message":{"content":[{"type":"text","text":"no"},{"type":"image","source":{"data":"AAAA`, "", "", false},
		{"long", `{"type":"user","message":{"content":"` + long + `"}}`, strings.Repeat("长", 119) + "…", strings.Repeat("长", 119) + "…", true},
		{"crlf", `{"type":"user","message":{"content":"a"}}` + "\r\n", "a", "a", true},
		{"terminal", `{"type":"user","entrypoint":"cli","message":{"content":"mine"}}`, "mine", "mine", true},
		{"agent sdk (Alma's ACP)", `{"type":"user","entrypoint":"sdk-ts","message":{"content":"System: You are writing a context checkpoint"}}`, "", "", false},
		{"claude -p", `{"type":"queue-operation"}` + "\n" + `{"type":"user","entrypoint":"sdk-cli","message":{"content":"x"}}`, "", "", false},
	} {
		head, ok := ParseClaudeSessionHead(c.text)
		if ok != c.ok || head.Title != c.title || head.Ask != c.ask {
			t.Errorf("%s: %+v %v", c.name, head, ok)
		}
	}
}

func writeSession(t *testing.T, file, ask string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	text := `{"type":"summary","summary":"s"}` + "\n"
	if ask != "" {
		text = `{"type":"user","message":{"content":"` + ask + `"}}` + "\n"
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func TestClaudePastSessions(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	folder := "/Users/u/my.proj"
	proj := func(dir string) string { return filepath.Join(dir, "projects", "-Users-u-my-proj") }
	now := float64(1_800_000_000_000)
	at := func(ago float64) time.Time { return time.UnixMilli(int64(now - ago)) }
	writeSession(t, filepath.Join(proj(a), "s1.jsonl"), "one", at(3_000))
	writeSession(t, filepath.Join(proj(a), "s2.jsonl"), "two", at(1_000))
	writeSession(t, filepath.Join(proj(a), "s3.jsonl"), "", at(500))                // no ask
	writeSession(t, filepath.Join(proj(a), "old.jsonl"), "old", at(PastMaxAgeMs+1)) // too old
	writeSession(t, filepath.Join(proj(b), "s1.jsonl"), "one again", at(2_000))     // the same session
	writeSession(t, filepath.Join(proj(b), "s4.jsonl"), "four", at(4_000))
	writeSession(t, filepath.Join(proj(b), "notes.txt"), "x", at(10))
	if err := os.MkdirAll(filepath.Join(proj(a), "dir.jsonl"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := ClaudePastSessions([]string{a, filepath.Join(a, "missing"), b}, folder, now, PastPerFolder)
	var line []string
	for _, s := range got {
		line = append(line, s.Session+"="+s.Title+"@"+jsonx.FormatNumber(now-s.Updated))
	}
	if strings.Join(line, " ") != "s2=two@1000 s1=one again@2000 s4=four@4000" {
		t.Fatalf("sessions %v", line)
	}
	if got := ClaudePastSessions([]string{a, b}, folder, now, 2); len(got) != 2 {
		t.Fatalf("limit %d", len(got))
	}
	// A file written again is read again.
	writeSession(t, filepath.Join(proj(a), "s2.jsonl"), "two, again", at(900))
	if got := ClaudePastSessions([]string{a}, folder, now, 1); len(got) != 1 || got[0].Title != "two, again" {
		t.Fatalf("after a write %+v", got)
	}
}

func codexStateFile(t *testing.T, file, schema string, rows ...[]any) {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		marks := strings.TrimSuffix(strings.Repeat("?,", len(r)), ",")
		if _, err := db.Exec(`INSERT INTO threads VALUES (`+marks+`)`, r...); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCodexPastSessions(t *testing.T) {
	now := float64(1_800_000_000_000)
	h1, h2, empty := t.TempDir(), t.TempDir(), t.TempDir()
	full := `CREATE TABLE threads (id TEXT, cwd TEXT, name TEXT, title TEXT, first_user_message TEXT, updated_at INTEGER, updated_at_ms INTEGER, archived INTEGER, source TEXT, thread_source TEXT)`
	// An older state file is not read.
	codexStateFile(t, filepath.Join(h1, "state_2.sqlite"), full, []any{"old", "/w", "Old", nil, nil, 0, now - 10, 0, nil, nil})
	codexStateFile(t, filepath.Join(h1, "state_10.sqlite"), full,
		[]any{"t1", "/w", "Named", "Titled", "ask", 0, now - 5_000, 0, "cli", nil},
		[]any{"t2", "/w", nil, "Titled", "ask", 0, now - 1_000, 0, nil, nil},
		[]any{"t3", "/w", nil, nil, "  the   ask ", 1_799_999_990, nil, 0, "vscode", nil},
		[]any{"t4", "/w", nil, nil, nil, 0, now - 100, 0, nil, nil},                 // no title
		[]any{"t5", "/w", "Archived", nil, nil, 0, now - 100, 1, nil, nil},          // archived
		[]any{"t6", "/w", "Sub", nil, nil, 0, now - 100, 0, nil, "subagent"},        // a side thread
		[]any{"t7", "/w", "Exec", nil, nil, 0, now - 100, 0, "exec", nil},           // codex exec
		[]any{"t8", "/w", "Json", nil, nil, 0, now - 100, 0, `{"subagent":1}`, nil}, // a sub-agent's
		[]any{"t9", "/w", "Old", nil, nil, 0, now - PastMaxAgeMs - 1, 0, nil, nil},  // too old
		[]any{"t10", "/x", "Other", nil, nil, 0, now - 100, 0, nil, nil},            // another folder
		[]any{"t11", "/v", "V", nil, nil, 0, now - 200, 0, nil, nil},
	)
	// An older schema: no updated_at_ms, source or thread_source; t2 was seen already.
	codexStateFile(t, filepath.Join(h2, "state_1.sqlite"), `CREATE TABLE threads (id TEXT, cwd TEXT, title TEXT, updated_at INTEGER, archived INTEGER)`,
		[]any{"t2", "/w", "Again", 1_799_999_999, 0},
		[]any{"u1", "/w", "From two", 1_799_999_998, 0},
	)
	if err := os.WriteFile(filepath.Join(empty, "state_3.sqlite"), []byte("not a database"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := CodexPastSessions([]string{empty, h1, h2, filepath.Join(h1, "missing")}, []string{"/w", "/v"}, now, PastPerFolder)
	show := func(l []PastSession) string {
		var out []string
		for _, s := range l {
			out = append(out, s.Session+"="+s.Title+"@"+jsonx.FormatNumber(now-s.Updated))
		}
		return strings.Join(out, " ")
	}
	// Each home's threads newest first, one home after another.
	if s := show(got["/w"]); s != "t2=Titled@1000 t1=Named@5000 t3=the ask@10000 u1=From two@2000" {
		t.Fatalf("/w %s", s)
	}
	if s := show(got["/v"]); s != "t11=V@200" || len(got) != 2 {
		t.Fatalf("/v %s (%d folders)", s, len(got))
	}
	if got := CodexPastSessions([]string{h1}, []string{"/w"}, now, 1); show(got["/w"]) != "t2=Titled@1000" {
		t.Fatalf("limit %s", show(got["/w"]))
	}
	if got := CodexPastSessions([]string{h1}, nil, now, 1); len(got) != 0 {
		t.Fatal("no folders")
	}
}

func TestCodexPastSessionsWindowsPaths(t *testing.T) {
	const drive = `C:\work\app`
	const extended = `\\?\C:\work\app`
	const share = `\\server\share\app`
	home := t.TempDir()
	codexStateFile(t, filepath.Join(home, "state_5.sqlite"), `CREATE TABLE threads (id TEXT, cwd TEXT, title TEXT, updated_at INTEGER, archived INTEGER)`,
		[]any{"older", drive, "Older", 100, 0},
		[]any{"plain", drive, "Plain", 101, 0},
		[]any{"extended", extended, "Extended", 102, 0},
		[]any{"network", `\\?\UNC\server\share\app`, "Network", 103, 0},
		[]any{"other", `\\?\C:\work\app2`, "Other", 104, 0},
	)
	got := CodexPastSessions([]string{home}, []string{drive, share}, 105_000, 2)
	if list := got[drive]; len(list) != 2 || list[0].Session != "extended" || list[1].Session != "plain" {
		t.Errorf("drive sessions (shared limit): %+v", list)
	}
	if list := got[share]; len(list) != 1 || list[0].Session != "network" || len(got) != 2 {
		t.Errorf("sessions by workspace: %+v", got)
	}
	exact := CodexPastSessions([]string{home}, []string{extended, drive}, 105_000, 1)
	if len(exact[extended]) != 1 || exact[extended][0].Session != "extended" || len(exact[drive]) != 1 || exact[drive][0].Session != "plain" {
		t.Errorf("exact workspace matches: %+v", exact)
	}
}

func TestPastChats(t *testing.T) {
	var asked []string
	chats := PastChats(
		[]PastFolder{{"w1", "One", "/a"}, {"w2", "Two", "/b"}, {"w3", "Again", "/a"}, {"w4", "None", ""}},
		PastFinders{
			Claude: func(f string) []PastSession {
				if f == "/a" {
					return []PastSession{{"claude", "c1", "C one", 300}, {"claude", "c2", "C two", 100}}
				}
				return []PastSession{{"claude", "c3", "C three", 300}}
			},
			Codex: func(fs []string) map[string][]PastSession {
				asked = fs
				return map[string][]PastSession{"/b": {{"codex", "x1", "X one", 200}}}
			},
		},
		map[string]bool{"claude\nc2": true},
	)
	if strings.Join(asked, ",") != "/a,/b" {
		t.Fatalf("codex asked %v", asked)
	}
	var ids []string
	for _, c := range chats {
		ids = append(ids, jsonx.ToString(c.Val("id")))
	}
	if strings.Join(ids, " ") != "past:claude:c1 past:claude:c3 past:codex:x1" {
		t.Fatalf("ids %v", ids)
	}
	if got := jsonx.MarshalString(chats[2]); got != `{"id":"past:codex:x1","archived_at":200,"reason":"past","workspace_id":"w2","workspace":"Two","folder":"/b","tab":"","title":"X one","agent":"codex","session":"x1","cwd":"/b","args":[],"last_active_at":200}` {
		t.Fatalf("row %s", got)
	}
	if !IsPastID("past:codex:x1") || IsPastID("abc") {
		t.Fatal("IsPastID")
	}
}

// The archived count holds the past sessions of the workspaces' folders on
// this computer, those a tab holds or just opened again left out.
func TestRuntimeArchivedCount(t *testing.T) {
	dir, home, conf, codex := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	folder := t.TempDir()
	proj := filepath.Join(conf, "projects", strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, folder))
	now := float64(1_800_000_000_000)
	writeSession(t, filepath.Join(proj, rtSession+".jsonl"), "held by a tab", time.UnixMilli(int64(now-1000)))
	writeSession(t, filepath.Join(proj, "s-past.jsonl"), "past", time.UnixMilli(int64(now-2000)))
	codexCwd := folder
	if winDriveRe.MatchString(folder) {
		codexCwd = `\\?\` + folder
	}
	codexStateFile(t, filepath.Join(codex, "state_1.sqlite"), `CREATE TABLE threads (id TEXT, cwd TEXT, title TEXT, updated_at INTEGER, archived INTEGER)`,
		[]any{"x1", codexCwd, "codex past", int64(now/1000) - 3, 0})
	snap := jobj(t, `{"workspaces":[{"workspace_id":"w1","label":"w"},{"workspace_id":"w2","label":"gone"}],
		"tabs":[{"tab_id":"w1:t1","workspace_id":"w1"},{"tab_id":"w2:t1","workspace_id":"w2"}],
		"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"claude","cwd":`+jsonx.MarshalString(folder)+`,"agent_session":{"agent":"claude","kind":"id","value":"`+rtSession+`"}},
		{"pane_id":"w2:p1","tab_id":"w2:t1","workspace_id":"w2","cwd":"/no/such/folder"}]}`)
	clock := newFakeClock()
	timers := &runtimeTimers{}
	nowMs := now
	r := NewRuntime(RuntimeOptions{
		DataDir:         dir,
		Old:             snapsClient(snap),
		NoCore:          true,
		Hub:             HerdrHubOptions{Present: func(s string) bool { return s == hereSock }, Home: home, Clock: clock},
		Now:             func() float64 { return nowMs },
		After:           timers.after,
		Every:           timers.everyMs,
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            noLsof,
		ClaudeProcesses: noClaudes,
		ClaudeDirs:      func() []string { return []string{conf} },
		CodexHomes:      func() []string { return []string{codex} },
		Finders:         func(o SessionNamersOptions) SessionNamersOptions { return o },
	})
	if n := r.ArchivedCount(); n != 0 {
		t.Fatalf("before a snapshot %d", n)
	}
	r.Start()
	defer r.Stop()
	clock.Advance(2 * time.Second)
	r.Listener.Wait()
	// Cached half a minute.
	if n := r.ArchivedCount(); n != 0 {
		t.Fatalf("cached %d", n)
	}
	nowMs += 30_000
	var ids []string
	for _, c := range r.PastChats() {
		ids = append(ids, jsonx.ToString(c.Val("id"))+"/"+jsonx.ToString(c.Val("workspace_id")))
	}
	if strings.Join(ids, " ") != "past:claude:s-past/w1 past:codex:x1/w1" {
		t.Fatalf("past %v", ids)
	}
	// One just opened again stays off the list for two minutes.
	r.NotePastReopened(r.PastChats()[0])
	if n := r.ArchivedCount(); n != 1 {
		t.Fatalf("after reopening %d", n)
	}
	nowMs += 120_001
	var told []string
	_, leave := r.Hub.Join(func(m *jsonx.Object) {
		if m.Val("type") == "archived" {
			told = append(told, jsonx.MarshalString(m))
		}
	})
	defer leave()
	r.ArchiveChanged()
	if strings.Join(told, " ") != `{"type":"archived","count":2}` {
		t.Fatalf("told %v", told)
	}
	// A session on the list is not a past one too.
	r.Archive.Hide("codex", "x1")
	r.ArchiveChanged()
	if told[len(told)-1] != `{"type":"archived","count":1}` {
		t.Fatalf("after hiding %v", told)
	}
}

func TestPastSessionsMirrorNode(t *testing.T) {
	src := readNodeSource(t, "past-sessions.ts")
	for _, line := range []string{
		"export const PAST_PER_FOLDER = 20;",
		"export const PAST_MAX_AGE_MS = 60 * 24 * 60 * 60 * 1000;",
		"const PREFIX = 'past:';",
		"return folder.replace(/[^a-zA-Z0-9]/g, '-');",
		"function oneLine(s: string, max = 120): string {\n    const t = s.replace(/\\s+/g, ' ').trim();\n    return t.length > max ? `${t.slice(0, max - 1)}…` : t;",
		"if (o.type !== 'user' || o.isMeta || o.isSidechain) return null;",
		"if (p?.type === 'tool_result') return null;",
		"text = text.replace(/\\[Image #\\d+\\]/g, '').trim();",
		"if (!ask && /\"type\":\"user\"/.test(line) && !/\"isMeta\":true|\"tool_result\"/.test(line)) {",
		"const m = /\"text\":(\"(?:[^\"\\\\]|\\\\.)*\")/.exec(line);",
		"if (o.type === 'custom-title' && typeof o.customTitle === 'string') title = o.customTitle;",
		"else if (o.type === 'summary' && typeof o.summary === 'string' && !title) title = o.summary;",
		"return { title: oneLine(title || ask), ask: oneLine(ask) };",
		"if (!st.isFile() || now - st.mtimeMs > PAST_MAX_AGE_MS) continue;",
		"head = parseClaudeSessionHead(readHead(f.file, 64 * 1024));",
		"if (heads.size > 5_000) heads.clear();",
		".sort((a, b) => Number(b.slice(6, -7)) - Number(a.slice(6, -7)))[0];",
		"const updated = cols.has('updated_at_ms') ? 'COALESCE(updated_at_ms, updated_at * 1000)' : 'updated_at * 1000';",
		"const side = cols.has('thread_source') ? \"AND (thread_source IS NULL OR thread_source NOT IN ('subagent', 'guardian_review', 'memory_consolidation'))\" : '';",
		"const own = cols.has('source') ? `${side} AND (source IS NULL OR (source NOT LIKE '{%' AND source <> 'exec'))` : side;",
		"FROM threads WHERE archived = 0 ${own} AND cwd IN (${cwds.map(() => '?').join(',')}) AND ${updated} >= ?",
		"const title = oneLine(r.name || r.title || r.ask || '');",
		"for (const w of workspaces) if (w.folder && !byFolder.has(w.folder)) byFolder.set(w.folder, w);",
		"if (skip.has(`${s.agent}\\n${s.session}`)) continue;",
		"return out.sort((a, b) => b.archived_at - a.archived_at);",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("past-sessions.ts no longer has %q", line)
		}
	}
	idx := readNodeSource(t, "index.ts")
	for _, line := range []string{
		"if (this.pastCache && now - this.pastCache.at < 30_000) return this.pastCache.chats;",
		"if (now - at > 120_000) this.reopenedPast.delete(key);",
		"if (agent && p.agent_session?.value) skip.add(`${agent}\\n${p.agent_session.value}`);",
		".filter(w => !!w.folder && path.isAbsolute(w.folder) && fs.existsSync(w.folder))",
		"return this.archive.count() + this.pastChats().length;",
		"this.pastCache = null;\n        this.hub.notify({ type: 'archived', count: this.archivedCount() });",
	} {
		if !strings.Contains(idx, line) {
			t.Errorf("index.ts no longer has %q", line)
		}
	}
}
