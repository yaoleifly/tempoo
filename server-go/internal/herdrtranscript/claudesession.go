package herdrtranscript

// G59: the rest of electron/herdr/claude-session.ts (live.go has samePath,
// liveClaudeSessions and parseClaudeSessionFile) and transcript.ts's
// transcript finders: the reads herdr-core's session finding
// (core-source.ts findSessions, claudeShown) and the herdr command line's
// Claude panes (index.ts ClaudeSessionFinder) are built on. The regular
// expressions use JS's \s and `.` (jsS, jsDot), so a name padded with a
// no-break space or holding a line separator reads as in Node.

import (
	"context"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/macproc"
)

const (
	jsS   = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`
	jsNS  = `[^\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`
	jsDot = `[^\n\r\x{2028}\x{2029}]`
)

// ParseSessionFile is parseClaudeSessionFile: nil when no object reads.
func ParseSessionFile(text string) *jsonx.Object {
	o, ok := parseSessionFile(text)
	if !ok {
		return nil
	}
	return o
}

// ClaudeConfigDirs is claudeConfigDirs(home, extra, envDir), and the folders
// of the person's further logins.
func ClaudeConfigDirs(home string, extra []string, envDir string) []string {
	dirs := append([]string{envDir, filepath.Join(home, ".claude")}, extra...)
	return uniqNonEmpty(append(dirs, accountClaudeDirs()...))
}

func uniqNonEmpty(list []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, d := range list {
		if d != "" && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// UnnamedPane is UnnamedPane: the herdr pane fields the finders read. An
// empty string is a missing or null field (every one is read with ||).
type UnnamedPane struct {
	PaneID, Agent, Cwd, ForegroundCwd string
	// Session is agent_session?.value.
	Session string
}

func (p UnnamedPane) folder() string {
	if p.ForegroundCwd != "" {
		return p.ForegroundCwd
	}
	return p.Cwd
}

// Named is a pane and the session Alma names for it.
type Named struct{ PaneID, SessionID string }

// JSON is { paneId, sessionId }.
func (n Named) JSON() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("paneId", n.PaneID)
	o.Set("sessionId", n.SessionID)
	return o
}

// ClaudeSessionsByFolder is claudeSessionsByFolder: Claude panes without a
// session, each with the one live Claude in its folder that no other pane
// has.
func ClaudeSessionsByFolder(panes []UnnamedPane, live []LiveClaude) []Named {
	claimed := map[string]bool{}
	for _, p := range panes {
		if p.Session != "" {
			claimed[p.Session] = true
		}
	}
	var free []LiveClaude
	for _, s := range live {
		if !claimed[s.ID] {
			free = append(free, s)
		}
	}
	// A Map by pane id: a repeated id keeps its first place, with the last list.
	var order []string
	fits := map[string][]LiveClaude{}
	for _, p := range panes {
		if p.Agent != "claude" || p.Session != "" {
			continue
		}
		here := SamePath(p.folder())
		var list []LiveClaude
		for _, s := range free {
			if SamePath(s.Cwd) == here {
				list = append(list, s)
			}
		}
		if _, ok := fits[p.PaneID]; !ok {
			order = append(order, p.PaneID)
		}
		fits[p.PaneID] = list
	}
	out := []Named{}
	for _, paneID := range order {
		list := fits[paneID]
		if len(list) != 1 {
			continue
		}
		id := list[0].ID
		taken := false
		for _, other := range order {
			if other == paneID {
				continue
			}
			for _, s := range fits[other] {
				if s.ID == id {
					taken = true
				}
			}
		}
		if !taken {
			out = append(out, Named{paneID, id})
		}
	}
	return out
}

// ClaudeSessionByPids is claudeSessionByPids: the live Claude among a
// pane's foreground processes.
func ClaudeSessionByPids(pids []int, live []LiveClaude) string {
	for _, pid := range pids {
		for _, l := range live {
			if l.PID != 0 && l.PID == pid {
				return l.ID
			}
		}
	}
	return ""
}

// ClaudeSessionReport is claudeSessionReport: herdr's
// pane.report_agent_session for a Claude pane's session. nowMs is Date.now().
func ClaudeSessionReport(paneID, sessionID string, nowMs float64) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("pane_id", paneID)
	o.Set("source", "herdr:claude")
	o.Set("agent", "claude")
	o.Set("seq", nowMs*1_000_000)
	o.Set("agent_session_id", sessionID)
	o.Set("session_start_source", "resume")
	return o
}

// ClaudeSessionFinderDeps is ClaudeSessionFinderDeps.
type ClaudeSessionFinderDeps struct {
	// ConfigDirs is the folders Claude keeps its state in.
	ConfigDirs func(ctx context.Context) []string
	// PaneProcesses is the pids of a pane's foreground (pane.process_info).
	PaneProcesses func(ctx context.Context, paneID string) ([]int, error)
	// TranscriptWritten is when Claude last wrote the session's transcript
	// (ms); ok=false when it has written none. cwd "" is undefined.
	TranscriptWritten func(sessionID, cwd string, dirs []string) (float64, bool)
	Alive             func(pid int) bool
	Now               func() time.Time
}

// claudeRecheck is RECHECK_MS.
const claudeRecheck = 15_000

// ClaudeSessionFinder is ClaudeSessionFinder: names, and keeps named, the
// sessions of the herdr command line's Claude panes that herdr's hook did
// not. Find is called by one poll at a time.
type ClaudeSessionFinder struct {
	Deps      ClaudeSessionFinderDeps
	named     map[string]string
	checkedAt map[string]float64
}

func (f *ClaudeSessionFinder) written(id string, p UnnamedPane, dirs []string) (float64, bool) {
	return f.Deps.TranscriptWritten(id, p.folder(), dirs)
}

func (f *ClaudeSessionFinder) candidate(p UnnamedPane, dirs []string, live []LiveClaude, now float64) bool {
	value := p.Session
	if value == "" || f.named[p.PaneID] == value {
		return true
	}
	if now-f.checkedAt[p.PaneID] < claudeRecheck {
		return false
	}
	f.checkedAt[p.PaneID] = now
	in := false
	for _, s := range live {
		if s.ID == value {
			in = true
		}
	}
	_, has := f.written(value, p, dirs)
	return !in || !has
}

// Find is find(allPanes).
func (f *ClaudeSessionFinder) Find(ctx context.Context, all []UnnamedPane) []Named {
	if f.named == nil {
		f.named, f.checkedAt = map[string]string{}, map[string]float64{}
	}
	clock := time.Now
	if f.Deps.Now != nil {
		clock = f.Deps.Now
	}
	now := float64(clock().UnixMilli())
	var panes []UnnamedPane
	ids := map[string]bool{}
	for _, p := range all {
		if p.Agent == "claude" {
			panes = append(panes, p)
			ids[p.PaneID] = true
		}
	}
	for id := range f.named {
		if !ids[id] {
			delete(f.named, id)
		}
	}
	for id := range f.checkedAt {
		if !ids[id] {
			delete(f.checkedAt, id)
		}
	}
	out := []Named{}
	if len(panes) == 0 {
		return out
	}
	dirs := f.Deps.ConfigDirs(ctx)
	live := LiveSessions(dirs, f.Deps.Alive)
	if len(live) == 0 {
		return out
	}
	var candidates []UnnamedPane
	for _, p := range panes {
		if f.candidate(p, dirs, live, now) {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) == 0 {
		return out
	}
	give := func(paneID, id string) {
		f.named[paneID] = id
		out = append(out, Named{paneID, id})
	}
	// By process: certain.
	byPid := map[string]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range candidates {
		wg.Add(1)
		go func(p UnnamedPane) {
			defer wg.Done()
			pids, err := f.Deps.PaneProcesses(ctx, p.PaneID)
			if err != nil {
				pids = nil
			}
			if id := ClaudeSessionByPids(pids, live); id != "" {
				mu.Lock()
				byPid[p.PaneID] = id
				mu.Unlock()
			}
		}(p)
	}
	wg.Wait()
	for _, p := range candidates {
		id, value := byPid[p.PaneID], p.Session
		if id == "" || id == value {
			continue
		}
		if value != "" && f.named[p.PaneID] != value {
			// Not Alma's own naming: moved on only to a session written since.
			was, wasOK := f.written(value, p, dirs)
			is, isOK := f.written(id, p, dirs)
			if wasOK && (!isOK || is < was) {
				continue
			}
		}
		give(p.PaneID, id)
	}
	// By folder: a guess, only where the session can't be anyone else's.
	view := make([]UnnamedPane, len(panes))
	for i, p := range panes {
		if id := byPid[p.PaneID]; id != "" {
			p.Session = id
		}
		view[i] = p
	}
	for _, n := range ClaudeSessionsByFolder(view, live) {
		if f.named[n.PaneID] != n.SessionID {
			give(n.PaneID, n.SessionID)
		}
	}
	return out
}

// ClaudeJob is ClaudeJob: a background job of Claude Code's, from
// `<config>/jobs/<short>/state.json`. "" is a null name or cwd.
type ClaudeJob struct {
	Short, SessionID, Name, Cwd string
	UpdatedAt                   float64
}

// JSON is the job as the TypeScript object.
func (j ClaudeJob) JSON() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("short", j.Short)
	o.Set("sessionId", j.SessionID)
	o.Set("name", nullable(j.Name))
	o.Set("cwd", nullable(j.Cwd))
	o.Set("updatedAt", j.UpdatedAt)
	return o
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ClaudeJobs is claudeJobs(configDir). A name or cwd that is an empty
// string reads as null: claudeShownSession tests both for truth only.
func ClaudeJobs(configDir string) []ClaudeJob {
	entries, err := os.ReadDir(filepath.Join(configDir, "jobs"))
	if err != nil {
		return nil
	}
	var out []ClaudeJob
	for _, e := range entries {
		short := e.Name()
		b, err := os.ReadFile(filepath.Join(configDir, "jobs", short, "state.json"))
		if err != nil {
			continue
		}
		v, ok := parseJSONString(jsonx.DecodeUTF8(b))
		j, isObj := v.(*jsonx.Object)
		if !ok || !isObj || j == nil {
			continue
		}
		id, ok := j.Val("sessionId").(string)
		if !ok || !reSessionID.MatchString(id) {
			continue
		}
		job := ClaudeJob{Short: short, SessionID: id}
		job.Name, _ = j.Val("name").(string)
		job.Cwd, _ = j.Val("cwd").(string)
		switch u := j.Val("updatedAt").(type) {
		case string:
			if t, ok := parseISODate(u); ok {
				job.UpdatedAt = t
			}
		case float64:
			job.UpdatedAt = u
		}
		out = append(out, job)
	}
	return out
}

var reISODate = lazyre.New(`^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2})(?:\.(\d{1,9}))?)?(Z|[+-]\d{2}:\d{2})$`)

// parseISODate is Date.parse for the ISO date-times with a zone Claude
// Code writes (toISOString's); any other form reads as NaN, i.e. 0.
func parseISODate(s string) (float64, bool) {
	m := reISODate.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	n := func(i int) int {
		v := 0
		for _, c := range m[i] {
			v = v*10 + int(c-'0')
		}
		return v
	}
	mon, day, hh, mm, ss := n(2), n(3), n(4), n(5), n(6)
	if mon < 1 || mon > 12 || day < 1 || day > 31 || hh > 24 || mm > 59 || ss > 59 {
		return 0, false
	}
	ms := 0
	if m[7] != "" {
		ms = n(7)
		for i := len(m[7]); i < 3; i++ {
			ms *= 10
		}
		for i := len(m[7]); i > 3; i-- {
			ms /= 10
		}
	}
	if hh == 24 && (mm|ss|ms) != 0 {
		return 0, false
	}
	// V8 takes any day up to 31 and rolls it into the next month:
	// 2026-02-29 is March 1, 2026-02-30 March 2 (time.Date does the same).
	t := time.Date(n(1), time.Month(mon), day, hh, mm, ss, ms*1e6, time.UTC)
	if z := m[8]; z != "Z" {
		d := time.Duration((int(z[1]-'0')*10+int(z[2]-'0'))*60+int(z[4]-'0')*10+int(z[5]-'0')) * time.Minute
		if z[0] == '+' {
			t = t.Add(-d)
		} else {
			t = t.Add(d)
		}
	}
	return float64(t.UnixMilli()), true
}

var (
	reBorderName = lazyre.New(`^` + jsS + `*─{3,} (` + jsDot + `+?) ─{1,3}` + jsS + `*$`)
	reBorderEnd  = lazyre.New(`^(` + jsDot + `*?) ─{1,3}` + jsS + `*$`)
	rePrompt     = lazyre.New(`^` + jsS + `*❯`)
	reBorderHead = lazyre.New(`^` + jsS + `*─{3,} (` + jsDot + `+?)` + jsS + `*$`)
	reRuleEnd    = lazyre.New(`─` + jsS + `*$`)
	reRuleStart  = lazyre.New(`^` + jsS + `*─{3,} `)
)

// ClaudeBorderTitle is claudeBorderTitle: the name on the composer's top
// border, the last such line on screen; "" when none.
func ClaudeBorderTitle(screen string) string {
	title := ""
	lines := strings.Split(screen, "\n")
	at := func(i int) string {
		if i < 0 || i >= len(lines) {
			return ""
		}
		return lines[i]
	}
	for i, line := range lines {
		if m := reBorderName.FindStringSubmatch(line); m != nil {
			if name := jsonx.TrimJS(m[1]); name != "" && !strings.Contains(name, "─") {
				title = name
				continue
			}
		}
		end := reBorderEnd.FindStringSubmatch(line)
		if end == nil || !rePrompt.MatchString(at(i+1)) {
			continue
		}
		body := end[1]
		if prev := reBorderHead.FindStringSubmatch(at(i - 1)); prev != nil && !reRuleEnd.MatchString(prev[1]) {
			body = prev[1] + " " + body
		}
		if loc := reRuleStart.FindStringIndex(body); loc != nil {
			body = body[loc[1]:]
		}
		if body = jsonx.TrimJS(body); body != "" && !strings.Contains(body, "─") {
			title = body
		}
	}
	return title
}

// nameKey is nameKey: a name without the spaces a terminal pads or wraps.
func nameKey(s string) string {
	return strings.Map(func(r rune) rune {
		if jsonx.IsJSSpace(r) {
			return -1
		}
		return r
	}, s)
}

// namesJob is namesJob: whether a job named name is the one the border
// shows as title (cut with "…" when long).
func namesJob(name, title string) bool {
	if name == "" {
		return false
	}
	n, t := nameKey(name), nameKey(title)
	if n == t {
		return true
	}
	return strings.HasSuffix(t, "…") && len(t) > len("…") && strings.HasPrefix(n, strings.TrimSuffix(t, "…"))
}

// ShownFile is the session file claudeShownSession reads: "" is a null
// cwd or parkedJobId.
type ShownFile struct{ SessionID, Cwd, ParkedJobID string }

// ClaudeShownSession is claudeShownSession: the session on screen in a
// Claude whose session file names SessionID and ParkedJobID.
func ClaudeShownSession(file ShownFile, jobs []ClaudeJob, title string, hasTranscript func(id string) bool) string {
	if file.ParkedJobID == "" {
		return file.SessionID
	}
	parked := -1
	for i, j := range jobs {
		if j.Short == file.ParkedJobID {
			parked = i
			break
		}
	}
	if title != "" {
		here := ""
		if file.Cwd != "" {
			here = SamePath(file.Cwd)
		}
		var near []int
		for i, j := range jobs {
			if here == "" || j.Cwd == "" || SamePath(j.Cwd) == here {
				near = append(near, i)
			}
		}
		var named []int
		for _, i := range near {
			if jobs[i].Name != "" && nameKey(jobs[i].Name) == nameKey(title) {
				named = append(named, i)
			}
		}
		if len(named) == 0 {
			for _, i := range near {
				if namesJob(jobs[i].Name, title) {
					named = append(named, i)
				}
			}
		}
		pick := -1
		for _, i := range named {
			if parked >= 0 && i == parked {
				pick = parked
			}
		}
		if pick < 0 && len(named) > 0 {
			sort.SliceStable(named, func(a, b int) bool { return jobs[named[a]].UpdatedAt > jobs[named[b]].UpdatedAt })
			pick = named[0]
		}
		if pick >= 0 {
			return jobs[pick].SessionID
		}
	}
	if parked >= 0 && hasTranscript(jobs[parked].SessionID) {
		return jobs[parked].SessionID
	}
	return file.SessionID
}

var reValidSession = lazyre.New(`^[0-9a-fA-F-]+$`)

// ValidSessionID is validSessionId.
func ValidSessionID(id string) bool {
	return len(id) > 0 && len(id) <= 80 && reValidSession.MatchString(id)
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// claudeProjectDir is cwd.replace(/[^A-Za-z0-9]/g, '-'), per UTF-16 unit.
func claudeProjectDir(cwd string) string {
	var b strings.Builder
	for _, r := range cwd {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r > 0xFFFF:
			b.WriteString("--")
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

// FindClaudeTranscript is findClaudeTranscript(id, cwd, home, extra) with
// envDir as process.env.CLAUDE_CONFIG_DIR; "" for none.
func FindClaudeTranscript(id, cwd, home string, extra []string, envDir string) string {
	if !ValidSessionID(id) {
		return ""
	}
	var roots []string
	for _, d := range append([]string{envDir, filepath.Join(home, ".claude")}, extra...) {
		if d != "" {
			roots = append(roots, filepath.Join(d, "projects"))
		}
	}
	roots = uniqNonEmpty(roots)
	if cwd != "" {
		for _, root := range roots {
			if p := filepath.Join(root, claudeProjectDir(cwd), id+".jsonl"); exists(p) {
				return p
			}
		}
	}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if p := filepath.Join(root, e.Name(), id+".jsonl"); exists(p) {
				return p
			}
		}
	}
	return ""
}

// ClaudeTranscriptIn is the session's file in one config folder, whatever
// project it is of; "" for none.
func ClaudeTranscriptIn(dir, id string) string {
	if !ValidSessionID(id) {
		return ""
	}
	root := filepath.Join(dir, "projects")
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if p := filepath.Join(root, e.Name(), id+".jsonl"); exists(p) {
			return p
		}
	}
	return ""
}

// realpath is fs.realpathSync (resolved against the working folder).
func realpath(p string) (string, bool) {
	if p == "" {
		return "", false
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", false
	}
	r, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", false
	}
	return r, true
}

// FindPiTranscript is findPiTranscript(kind, value, home): the session
// file pi (or omp) writes; "" for none.
func FindPiTranscript(kind, value, home string) string {
	roots := []string{filepath.Join(home, ".pi", "agent", "sessions"), filepath.Join(home, ".omp", "agent", "sessions")}
	if kind == "path" || filepath.IsAbs(value) {
		p, ok := realpath(value)
		if !ok || !strings.HasSuffix(p, ".jsonl") {
			return ""
		}
		for _, root := range roots {
			if r, ok := realpath(root); ok && strings.HasPrefix(p, r+string(filepath.Separator)) {
				return p
			}
		}
		return ""
	}
	if !ValidSessionID(value) {
		return ""
	}
	// A session's file, once found, is where it stays: checked with a stat
	// rather than a look through every session folder (one per working
	// folder pi was used in). Folders listed are kept while unchanged
	// (dircache.go).
	suffix := "_" + value + ".jsonl"
	known := home + "\x00" + value
	if p, ok := piFound.get(known); ok {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p
		}
		piFound.drop(known)
	}
	mine := func(f string) bool { return strings.HasSuffix(f, suffix) }
	for _, root := range roots {
		for _, d := range readDirNames(root) {
			if files := dirMatches(filepath.Join(root, d), "pi\x00"+suffix, mine); len(files) > 0 {
				p := filepath.Join(root, d, files[0])
				if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
					piFound.put(known, p)
				}
				return p
			}
		}
	}
	// A folder of the user's own (`--session-dir`, PI_CODING_AGENT_DIR): the
	// pi in it said where its file is.
	if p := reportedPiFile(value, home); p != "" {
		piFound.put(known, p)
		return p
	}
	return ""
}

// mtimeMs is fs.Stats.mtimeMs.
func mtimeMs(fi os.FileInfo) float64 {
	t := fi.ModTime()
	return float64(t.Unix())*1e3 + float64(t.Nanosecond())/1e6
}

// FindCodexTranscript is findCodexTranscript(id) over the Codex homes
// codexHomes gives (CodexHomes): the newest rollout of the session.
func FindCodexTranscript(id string, homes []string) string {
	file, packed := FindCodexRecord(id, homes)
	if packed {
		return ""
	}
	return file
}

// FindCodexRecord is FindCodexTranscript that also gives a rollout Codex
// has packed (codexpacked.go), when the session has no other.
func FindCodexRecord(id string, homes []string) (file string, packed bool) {
	if !ValidSessionID(id) {
		return "", false
	}
	// Folders listed once and kept while unchanged (dircache.go). Codex
	// starts a rollout in today's folder: the newest year, month and two
	// days are looked at every time, the ones before them now and then.
	list := func(dir string, newest bool) *dirListing {
		if newest {
			return listing(dir)
		}
		return quietListing(dir)
	}
	dashed, under, underEnd := "-"+id+".jsonl", "-"+id+"_", "_"+id+".jsonl"
	mine := func(f string) bool {
		f = strings.TrimSuffix(f, codexPacked)
		return strings.HasPrefix(f, "rollout-") && strings.HasSuffix(f, ".jsonl") &&
			(strings.HasSuffix(f, dashed) || strings.Contains(f, under) || strings.HasSuffix(f, underEnd))
	}
	key := "codex\x00" + id
	best, bestAt, found := "", 0.0, false
	for _, h := range homes {
		root := filepath.Join(h, "sessions")
		years := list(root, true).all()
		newestYear := newestDir(years)
		for yi, y := range years {
			thisYear := yi == newestYear
			months := list(filepath.Join(root, y), thisYear).all()
			newestMonth := newestDir(months)
			for mi, m := range months {
				thisMonth := thisYear && mi == newestMonth
				days := list(filepath.Join(root, y, m), thisMonth).all()
				newestDay := newestDir(days)
				for di, d := range days {
					dir := filepath.Join(root, y, m, d)
					lately := thisMonth && di >= newestDay-1
					for _, f := range list(dir, lately).matches(key, mine) {
						// Codex packs and unpacks in place, and a kept
						// listing may hold the name from before it did.
						file, zst := filepath.Join(dir, strings.TrimSuffix(f, codexPacked)), false
						fi, err := os.Stat(file)
						if err != nil {
							file, zst = file+codexPacked, true
							if fi, err = os.Stat(file); err != nil {
								continue
							}
						}
						at := mtimeMs(fi)
						if !found || (packed && !zst) || (packed == zst && (at > bestAt || (at == bestAt && file > best))) {
							best, bestAt, packed, found = file, at, zst, true
						}
					}
				}
			}
		}
	}
	return best, packed
}

// CodexHomes is codex-session.ts codexHomes(home, env) with seen as its
// seenHomes and osHome as os.homedir(): CODEX_HOME, ~/.codex, and those
// Codexes in panes were seen using; another home is only its own.
func CodexHomes(home, osHome, codexHome string, seen []string) []string {
	own := filepath.Join(home, ".codex")
	if home != osHome {
		return []string{own}
	}
	var out []string
	for _, d := range append([]string{codexHome, own}, seen...) {
		if d == "" {
			continue
		}
		if abs, err := filepath.Abs(d); err == nil {
			out = append(out, abs)
		}
	}
	return uniqNonEmpty(out)
}

var (
	reEnvConfigDir = lazyre.New(`(?:^|` + jsS + `)CLAUDE_CONFIG_DIR=(/` + jsNS + `*)`)
	reEnvHome      = lazyre.New(`(?:^|` + jsS + `)HOME=(/` + jsNS + `*)`)
)

// ClaudeConfigDirOf is claudeConfigDirOf: the folder Claude keeps its
// projects in, from a space-joined environment; "" for none.
func ClaudeConfigDirOf(env string) string {
	if m := reEnvConfigDir.FindStringSubmatch(env); m != nil && m[1] != "" {
		return m[1]
	}
	if m := reEnvHome.FindStringSubmatch(env); m != nil && m[1] != "" {
		return path.Join(m[1], ".claude")
	}
	return ""
}

// ClaudeProcessConfigDirs is claudeProcessConfigDirsAsync: the config
// folders of the Claude Code processes running now, from their environment
// (`ps -E` on macOS, /proc on Linux; elsewhere none).
func ClaudeProcessConfigDirs(ctx context.Context) []string {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return nil
	}
	var run func(name string, args ...string) string
	run = func(name string, args ...string) string {
		if name == "pgrep" {
			if text, ok := macproc.Grep(args); ok {
				return text
			}
		}
		if name == "ps" {
			if text, ok := psEachPid(args, func(a []string) string { return run(name, a...) }); ok {
				if len(text) > 16*1024*1024 {
					return ""
				}
				return text
			}
		}
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		out, _ := exec.CommandContext(c, name, args...).Output() // ps fails when a pid is gone, yet prints the rest
		if len(out) > 16*1024*1024 {
			return ""
		}
		return decode(out)
	}
	var pids []string
	for _, p := range strings.Split(run("pgrep", "-f", "claude"), "\n") {
		if p != "" {
			pids = append(pids, p)
		}
	}
	if len(pids) == 0 {
		return nil
	}
	var envs []string
	if runtime.GOOS == "darwin" {
		envs = strings.Split(run("ps", "-ww", "-E", "-o", "command=", "-p", strings.Join(pids, ",")), "\n")
	} else {
		for _, pid := range pids {
			if b, err := os.ReadFile("/proc/" + pid + "/environ"); err == nil {
				envs = append(envs, strings.ReplaceAll(decode(b), "\x00", " "))
			}
		}
	}
	var dirs []string
	for _, e := range envs {
		dirs = append(dirs, ClaudeConfigDirOf(e))
	}
	return uniqNonEmpty(dirs)
}

// ClaudeProjectDir is past-sessions.ts claudeProjectDir: Claude's folder
// name for a project, every character but letters and digits as '-'.
func ClaudeProjectDir(folder string) string { return claudeProjectDir(folder) }
