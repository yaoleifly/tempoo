package herdrtranscript

// G61: the reads and parsers of electron/herdr/codex-session.ts that its
// CodexSessionFinder is built on: a rollout's first line (session_meta)
// and first ask, Codex's thread registry (state_N.sqlite), and the `ps -E`
// and `lsof -Fpn` lines that name the pane and rollout of each running
// Codex. The finder itself comes next (G62). Date.parse is read for the
// forms Codex and ps write (an ISO date-time with a zone, ps's lstart);
// any other text is NaN here.

import (
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/store"
)

// CodexProcess is a running Codex inside a herdr pane (codex-session.ts
// CodexProcess). Daemon is Codex 0.165+'s app-server daemon, which is no
// pane's Codex: PaneID is the pane its hooks speak for. External is a Codex
// outside herdr (Codex Desktop's app-server) with Rollout open, one of these
// for each it has open: it has no PaneID.
type CodexProcess struct {
	PaneID   string
	Started  float64
	Resume   string
	Rollout  string
	Resumed  bool
	Home     string
	Daemon   bool
	External bool
}

// JSON is the process as Node builds it.
func (p CodexProcess) JSON() *jsonx.Object { return p.json(true) }

func (p CodexProcess) json(started bool) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("paneId", p.PaneID)
	if p.Resume != "" {
		o.Set("resume", p.Resume)
	}
	if p.Resumed {
		o.Set("resumed", true)
	}
	if p.Home != "" {
		o.Set("home", p.Home)
	}
	if p.Daemon {
		o.Set("daemon", true)
	}
	if p.External {
		o.Set("external", true)
	}
	if started {
		o.Set("started", p.Started)
	}
	if p.Rollout != "" {
		o.Set("rollout", p.Rollout)
	}
	return o
}

// Rollout is the thread a rollout file begins (codex-session.ts Rollout).
type Rollout struct {
	ID         string
	Cwd        string
	Started    float64
	Written    float64
	HasWritten bool
	TUI        bool
	Exec       bool
	Side       bool
	File       string
}

// JSON is the rollout as Node builds it.
func (r *Rollout) JSON() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("id", r.ID)
	o.Set("cwd", r.Cwd)
	o.Set("started", r.Started)
	o.Set("tui", r.TUI)
	o.Set("exec", r.Exec)
	if r.Side {
		o.Set("side", true)
	}
	if r.HasWritten {
		o.Set("written", r.Written)
	}
	if r.File != "" {
		o.Set("file", r.File)
	}
	return o
}

// CodexThread is a thread in Codex's own registry.
type CodexThread struct {
	ID       string
	Cwd      string
	Created  float64
	Updated  float64
	Archived bool
	Side     bool
	// Title is the name Codex shows it under; Node reads none.
	Title string
}

// JSON is the thread as Node builds it.
func (t CodexThread) JSON() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("id", t.ID)
	o.Set("cwd", t.Cwd)
	o.Set("created", t.Created)
	o.Set("updated", t.Updated)
	o.Set("archived", t.Archived)
	if t.Side {
		o.Set("side", true)
	}
	return o
}

var (
	seenMu    sync.Mutex
	seenHomes []string
	reHomeOf  = lazyre.New(`^(` + jsDot + `*)[\\/]sessions[\\/]`)
)

// NoteCodexHomes is noteCodexHomes: the Codex homes these processes use,
// kept so their sessions are looked for there (SeenCodexHomes).
func NoteCodexHomes(procs []CodexProcess) {
	seenMu.Lock()
	defer seenMu.Unlock()
	add := func(d string) {
		abs, err := filepath.Abs(d)
		if err != nil {
			return
		}
		for _, h := range seenHomes {
			if h == abs {
				return
			}
		}
		seenHomes = append(seenHomes, abs)
	}
	for _, p := range procs {
		if p.Home != "" && filepath.IsAbs(p.Home) {
			add(p.Home)
		}
		if p.Rollout != "" {
			if m := reHomeOf.FindStringSubmatch(p.Rollout); m != nil && m[1] != "" {
				add(m[1])
			}
		}
	}
	if len(seenHomes) > 32 {
		seenHomes = nil
	}
}

// SeenCodexHomes is codex-session.ts seenHomes, in the order they were seen,
// and the homes of the person's further logins.
func SeenCodexHomes() []string {
	seenMu.Lock()
	defer seenMu.Unlock()
	return append(append([]string(nil), seenHomes...), accountCodexHomes()...)
}

// CodexThreadsIn is codexThreadsIn: the threads of the registry in each
// Codex home, nil when none has one (or none can be read).
func CodexThreadsIn(homes []string) []CodexThread {
	var out []CodexThread
	for _, dir := range homes {
		list, err := registryThreads(dir)
		if err == nil && list != nil {
			out = append(out, list...)
		}
	}
	return out
}

var reStateDB = lazyre.New(`^state_\d+\.sqlite$`)

// registryThreads is the threads table of the newest state_N.sqlite in one
// Codex home folder: nil without one or when the table is empty, an error
// where better-sqlite3 throws.
func registryThreads(dir string) ([]CodexThread, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil
	}
	file, best := "", 0.0
	for _, e := range entries {
		n := e.Name()
		if !reStateDB.MatchString(n) {
			continue
		}
		if v := jsonx.StringToNumber(n[6 : len(n)-7]); file == "" || v > best {
			file, best = n, v
		}
	}
	if file == "" {
		return nil, nil
	}
	db, err := store.OpenReadOnly(filepath.Join(dir, file))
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
		var cid, notnull, pk any
		var name, typ, def any
		if err := cols.Scan(&cid, &name, &typ, &notnull, &def, &pk); err != nil {
			cols.Close()
			return nil, err
		}
		if s, ok := name.(string); ok {
			has[s] = true
		}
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
	rows, err := db.Query(`SELECT id, cwd, COALESCE(created_at_ms, created_at * 1000) AS created, COALESCE(updated_at_ms, updated_at * 1000) AS updated, archived, ` +
		col("source") + ` AS source, ` + col("thread_source") + ` AS thread_source, ` + col("name") + ` AS name, ` + col("title") + ` AS title FROM threads`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CodexThread
	for rows.Next() {
		var id, cwd, created, updated, archived, source, threadSource, name, title any
		if err := rows.Scan(&id, &cwd, &created, &updated, &archived, &source, &threadSource, &name, &title); err != nil {
			return nil, err
		}
		th := RegistryThread(sqlText(id), sqlText(cwd), sqlNum(created), sqlNum(updated), sqlTruthy(archived), source, threadSource)
		if th.Title = threadTitle(name); th.Title == "" {
			th.Title = threadTitle(title)
		}
		out = append(out, th)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// An empty table registers nothing, so it can't vouch against a rollout either.
	return out, nil
}

func sqlText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	}
	return ""
}

func sqlNum(v any) float64 {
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

func sqlTruthy(v any) bool {
	switch x := v.(type) {
	case int64:
		return x != 0
	case float64:
		return x != 0 && x == x
	case string:
		return x != ""
	case []byte:
		return true
	}
	return false
}

// threadTitle is as much of a thread's name as a terminal's title can show:
// an unnamed one is its first message, which may be pages long.
func threadTitle(v any) string {
	s := sqlText(v)
	if len(s) > 400 {
		s = s[:400]
	}
	return strings.Clone(oneLine(strings.ToValidUTF8(s, "")))
}

// RegistryThread is registryThread: a row of Codex's threads table. The
// registry keeps a subagent's source as its JSON.
func RegistryThread(id, cwd string, created, updated float64, archived bool, source, threadSource any) CodexThread {
	if s, ok := source.(string); ok && strings.HasPrefix(s, "{") {
		if v, err := jsonx.Parse([]byte(s)); err == nil {
			source = v
		}
	}
	return CodexThread{ID: id, Cwd: cwd, Created: created, Updated: updated, Archived: archived, Side: IsSideThread(source, threadSource)}
}

// IsSideThread is isSideThread: a thread Codex runs beside the person's
// chat (its approval reviewer, a subagent, memory consolidation).
func IsSideThread(source, threadSource any) bool {
	if o, ok := source.(*jsonx.Object); ok && o != nil && (o.Has("subagent") || o.Has("internal")) {
		return true
	}
	ts, _ := threadSource.(string)
	return ts == "subagent" || ts == "guardian_review" || ts == "memory_consolidation"
}

var (
	sideMu       sync.Mutex
	sideRollouts = map[string]bool{}
)

// IsSideRollout is isSideRollout: a rollout Codex writes for a side thread,
// remembered once its first line could be read.
func IsSideRollout(file string) bool {
	sideMu.Lock()
	known, ok := sideRollouts[file]
	sideMu.Unlock()
	if ok {
		return known
	}
	meta := ReadMeta(file)
	if meta == nil {
		return false
	}
	sideMu.Lock()
	if len(sideRollouts) > 2_000 {
		sideRollouts = map[string]bool{}
	}
	sideRollouts[file] = meta.Side
	sideMu.Unlock()
	return meta.Side
}

// readHead is fs.readSync of up to n bytes from the start of a file.
func readHead(file string, n int) ([]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	got, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	return buf[:got], nil
}

// ReadMeta is readMeta: the thread a rollout's first line describes (the
// line carries Codex's whole system prompt, so 512 KB of it is read).
func ReadMeta(file string) *Rollout {
	b, err := readHead(file, 512*1024)
	if err != nil {
		return nil
	}
	text := jsonx.DecodeUTF8(b)
	end := strings.IndexByte(text, '\n')
	if end < 0 {
		return nil
	}
	return ParseRolloutMeta(text[:end])
}

// ReadFirstAsk is readFirstAsk: the person's first message in a rollout,
// from its first 2 MB; ok=false when there is none yet.
func ReadFirstAsk(file string) (string, bool) {
	b, err := readHead(file, 2*1024*1024)
	if err != nil {
		return "", false
	}
	return ParseFirstAsk(jsonx.DecodeUTF8(b))
}

// ParseFirstAsk is parseFirstAsk: a user_message event, or the first user
// message item that is not the AGENTS.md or environment context Codex puts
// ahead of it.
func ParseFirstAsk(text string) (string, bool) {
	lines := strings.Split(text, "\n")
	// The last line may be cut short.
	if !strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}
	for _, raw := range lines {
		if !strings.Contains(raw, `"user`) {
			continue
		}
		v, err := jsonx.Parse([]byte(raw))
		if err != nil {
			continue
		}
		line, _ := v.(*jsonx.Object)
		if line == nil {
			continue
		}
		p, _ := line.Val("payload").(*jsonx.Object)
		if p == nil {
			continue
		}
		typ := line.Val("type")
		if typ == "event_msg" && p.Val("type") == "user_message" {
			if m, ok := p.Val("message").(string); ok && trim(m) != "" {
				return m, true
			}
		}
		if typ == "response_item" && p.Val("type") == "message" && p.Val("role") == "user" {
			content, ok := p.Val("content").([]any)
			if !ok {
				continue
			}
			var b strings.Builder
			for _, c := range content {
				if o, ok := c.(*jsonx.Object); ok && o != nil && o.Val("type") == "input_text" {
					if t := o.Val("text"); t != nil {
						b.WriteString(jsonx.ToString(t))
					}
				}
			}
			said := trim(b.String())
			if said == "" || strings.HasPrefix(said, "<") || strings.HasPrefix(said, "# AGENTS.md instructions") {
				continue
			}
			return said, true
		}
	}
	return "", false
}

// ParseRolloutMeta is parseRolloutMeta: a rollout's first line (its
// session_meta) as the thread it begins; nil when it is none.
func ParseRolloutMeta(text string) *Rollout {
	v, err := jsonx.Parse([]byte(text))
	if err != nil {
		return nil
	}
	line, _ := v.(*jsonx.Object)
	if line == nil || line.Val("type") != "session_meta" {
		return nil
	}
	p, _ := line.Val("payload").(*jsonx.Object)
	if p == nil {
		return nil
	}
	originator, hasOrig := p.Val("originator").(string)
	id, _ := p.Val("id").(string)
	cwd, _ := p.Val("cwd").(string)
	ts, _ := p.Val("timestamp").(string)
	started, ok := parseISODate(ts)
	if id == "" || cwd == "" || !ok {
		return nil
	}
	source := p.Val("source")
	return &Rollout{
		ID:      id,
		Cwd:     cwd,
		Started: started,
		// Before Codex named its TUI codex-tui, the TUI wrote codex_cli_rs.
		TUI:  source != "exec" && (!hasOrig || strings.HasPrefix(originator, "codex-tui") || originator == "codex_cli_rs"),
		Exec: (hasOrig && strings.HasPrefix(originator, "codex_exec")) || source == "exec",
		Side: IsSideThread(source, p.Val("thread_source")),
	}
}

var (
	rePsLine = lazyre.New(`^` + jsS + `*(\d+) (` + jsDot + `{24})` + jsS + `+(` + jsDot + `*)$`)
	reLstart = lazyre.New(`^[A-Z][a-z]{2} ([A-Z][a-z]{2}) ([ \d]\d) (\d{2}):(\d{2}):(\d{2}) (\d{4})$`)
	months   = map[string]time.Month{"Jan": 1, "Feb": 2, "Mar": 3, "Apr": 4, "May": 5, "Jun": 6, "Jul": 7, "Aug": 8, "Sep": 9, "Oct": 10, "Nov": 11, "Dec": 12}
)

// parseLstart is Date.parse of ps's lstart ("Sat Oct 31 01:08:22 2026"),
// a local time in zone.
func parseLstart(s string, zone *time.Location) (float64, bool) {
	m := reLstart.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	mon, ok := months[m[1]]
	if !ok {
		return 0, false
	}
	n := func(x string) int {
		v := 0
		for _, c := range strings.TrimLeft(x, " ") {
			v = v*10 + int(c-'0')
		}
		return v
	}
	day, hh, mm, ss := n(m[2]), n(m[3]), n(m[4]), n(m[5])
	if day < 1 || day > 31 || hh > 23 || mm > 59 || ss > 59 {
		return 0, false
	}
	t := time.Date(n(m[6]), mon, day, hh, mm, ss, 0, zone)
	return float64(t.UnixMilli()), true
}

// ParseCodexPs is parseCodexPs: macOS's `ps -ww -E -o
// pid=,lstart=,command=` as the Codex TUIs in panes, with the rollout each
// has open (by PID). zone is the computer's (time.Local).
func ParseCodexPs(text string, rollouts map[string]string, zone *time.Location) []CodexProcess {
	var out []CodexProcess
	for _, line := range strings.Split(text, "\n") {
		// lstart is a fixed 24 characters; macOS's ps pads its column to 28.
		m := rePsLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		started, ok := parseLstart(m[2], zone)
		if !ok {
			continue
		}
		p, found := ParseCodexCommand(m[3])
		if !found {
			p, found = ParseCodexDaemon(m[3])
		}
		if !found {
			continue
		}
		p.Started = started
		p.Rollout = rollouts[m[1]]
		out = append(out, p)
	}
	return out
}

// ParseExternalCodexPs is parseExternalCodexPs: the same `ps` lines as the
// Codexes outside herdr, by every rollout each has open (by PID).
func ParseExternalCodexPs(text string, open map[string][]string, zone *time.Location) []CodexProcess {
	var out []CodexProcess
	for _, line := range strings.Split(text, "\n") {
		m := rePsLine.FindStringSubmatch(line)
		if m == nil || len(open[m[1]]) == 0 {
			continue
		}
		if started, ok := parseLstart(m[2], zone); ok {
			out = append(out, externalCodex(m[3], started, open[m[1]])...)
		}
	}
	return out
}

// externalCodex is externalCodex: a Codex outside herdr, once for each
// rollout it has open; none for a pane's Codex. Nor for a managed daemon,
// whatever its environment: it runs the threads of panes' TUIs too.
func externalCodex(command string, started float64, open []string) []CodexProcess {
	if _, ok := ParseCodexCommand(command); ok || reDaemon.MatchString(command) {
		return nil
	}
	var out []CodexProcess
	for _, file := range open {
		out = append(out, CodexProcess{Started: started, Rollout: file, External: true})
	}
	return out
}

// ParseLsofOpenRollouts is parseLsofOpenRollouts: `lsof -Fpn` as PID → every
// rollout it has open.
func ParseLsofOpenRollouts(text string) map[string][]string {
	out := map[string][]string{}
	pid := ""
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "p") {
			pid = line[1:]
		} else if strings.HasPrefix(line, "n") && pid != "" && isRollout(line[1:]) {
			out[pid] = append(out[pid], line[1:])
		}
	}
	return out
}

// ParseLsofRollouts is parseLsofRollouts: `lsof -Fpn` as PID → the rollout
// it has open. isSide nil is IsSideRollout.
func ParseLsofRollouts(text string, isSide func(string) bool) map[string]string {
	if isSide == nil {
		isSide = IsSideRollout
	}
	out := map[string]string{}
	pid := ""
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "p") {
			pid = line[1:]
		} else if strings.HasPrefix(line, "n") && pid != "" && isRollout(line[1:]) {
			setNewer(out, pid, line[1:], isSide)
		}
	}
	return out
}

// setNewer keeps the newest of a process's open rollouts (their names start
// with when they began); a side thread's never counts.
func setNewer(out map[string]string, pid, file string, isSide func(string) bool) {
	if isSide(file) {
		return
	}
	had, ok := out[pid]
	if !ok || had == "" || lessUTF16(path.Base(had), path.Base(file)) {
		out[pid] = file
	}
}

// lessUTF16 is JS a < b: by UTF-16 code units.
func lessUTF16(a, b string) bool {
	x, y := utf16.Encode([]rune(a)), utf16.Encode([]rune(b))
	for i := 0; i < len(x) && i < len(y); i++ {
		if x[i] != y[i] {
			return x[i] < y[i]
		}
	}
	return len(x) < len(y)
}

var reRollout = lazyre.New(`/sessions/` + jsDot + `*/rollout-[^/]*\.jsonl$`)

// isRollout is reRollout.test(file), the regexp only for a path that ends
// in .jsonl and has a sessions folder.
func isRollout(file string) bool {
	return strings.HasSuffix(file, ".jsonl") && strings.Contains(file, "/sessions/") && reRollout.MatchString(file)
}

var (
	reAppServer = lazyre.New(`^` + jsS + `*` + jsNS + `*codex` + jsS + `+app-server(?:` + jsS + `|$)`)
	reDaemon    = lazyre.New(`^` + jsS + `*` + jsNS + `*codex` + jsS + `+app-server` + jsS + `(?:` + jsDot + `*` + jsS + `)?--managed-daemon(?:` + jsS + `|$)`)
	// JS's /i, spelt out: Go's (?i) also folds ſ to s and K (Kelvin) to k.
	reResumeID = lazyre.New(`(?:^|` + jsS + `)[Rr][Ee][Ss][Uu][Mm][Ee]` + jsS + `+([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})(?:` + jsS + `|$)`)
	reResume   = lazyre.New(`(?:^|` + jsS + `)resume(?:` + jsS + `|$)`)
)

// ParseCodexCommand is parseCodexCommand: the pane and resumed thread in a
// Codex command line followed by its environment. Codex 0.165+'s
// app-server daemon is no pane's Codex (ParseCodexDaemon).
func ParseCodexCommand(command string) (CodexProcess, bool) {
	// Each regexp only for a line with what it must find.
	if strings.Contains(command, "app-server") && reAppServer.MatchString(command) {
		return CodexProcess{}, false
	}
	pane, ok := envValue(command, "HERDR_PANE_ID=", "HC_TERMINAL_ID=")
	if !ok {
		return CodexProcess{}, false
	}
	p := CodexProcess{PaneID: pane}
	if h, ok := envValue(command, "CODEX_HOME="); ok {
		p.Home = h
	}
	if !hasFoldResume(command) {
		return p, true
	}
	if r := reResumeID.FindStringSubmatch(command); r != nil {
		p.Resume = r[1]
	} else if strings.Contains(command, "resume") && reResume.MatchString(command) {
		p.Resumed = true
	}
	return p, true
}

// ParseCodexDaemon is parseCodexDaemon: Codex 0.165+'s app-server daemon
// (`codex app-server --managed-daemon`) with the pane whose environment it
// kept. Its pid-update-loop helper is left out.
func ParseCodexDaemon(command string) (CodexProcess, bool) {
	if !strings.Contains(command, "--managed-daemon") || !reDaemon.MatchString(command) {
		return CodexProcess{}, false
	}
	pane, ok := envValue(command, "HERDR_PANE_ID=", "HC_TERMINAL_ID=")
	if !ok {
		return CodexProcess{}, false
	}
	return CodexProcess{PaneID: pane, Daemon: true}, true
}
