package herdrtranscript

// pi-session.ts in Go: pi (and omp) sessions for panes nothing named,
// told from the session files pi names for the folder and the moment each
// began.

import (
	"encoding/json"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodepath"
)

// IsPiAgent is isPiAgent: pi itself or oh-my-pi (omp).
func IsPiAgent(agent string) bool { return agent == "pi" || agent == "omp" }

// OmpSessionAsPi is ompSessionAsPi: an omp session goes out as pi's; false
// when it needs no change.
func OmpSessionAsPi(agent, value string) bool { return agent == "omp" && value != "" }

var reOmpTitle = lazyre.New(`^π(?::` + jsS + `+(` + jsDot + `+)|` + jsS + `+` + jsNS + `(?:` + jsS + `+(` + jsDot + `+))?|:?)$`)

// OmpTitle is ompTitle: an omp pane's terminal title in pi's words; ok
// false when the title is none of omp's.
func OmpTitle(title, cwd string) (string, bool) {
	t := jsonx.TrimJS(title)
	if t == "omp" {
		return "π", true
	}
	m := reOmpTitle.FindStringSubmatch(t)
	if m == nil {
		return "", false
	}
	label := m[1]
	if label == "" {
		label = m[2]
	}
	label = jsonx.TrimJS(label)
	if label == "" {
		return "π", true
	}
	folder := ""
	if cwd != "" {
		folder = nodeBase(strings.TrimRight(cwd, `\/`), runtime.GOOS == "windows")
	}
	if label == folder {
		return "π - " + label, true
	}
	return label, true
}

// nodeBase is path.basename of a path with no trailing separator.
func nodeBase(p string, win bool) string {
	if win {
		if len(p) >= 2 && p[1] == ':' && isDriveLetter(p[0]) {
			p = p[2:]
		}
		return p[strings.LastIndexAny(p, `\/`)+1:]
	}
	return p[strings.LastIndex(p, "/")+1:]
}

func isDriveLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func piSessionDir(home, cwd, agent string) string {
	if agent == "omp" {
		return filepath.Join(home, ".omp", "agent", "sessions", OmpSessionDirName(realOr(cwd), realOr(home), realOr(nodeTmpdir()), runtime.GOOS == "windows"))
	}
	return filepath.Join(home, ".pi", "agent", "sessions", PiSessionDirName(cwd))
}

// realOr is real(): the real path, else the path resolved.
//
// An answer is kept for realOrTTL: a hub read asks again and again for the
// same few folders (home, the temp folder, each omp pane's cwd, five times
// a pane), and each answer walks the path's links, an lstat a folder. An
// answer is at most realOrTTL old, so a link changed shows by the next
// read, as it did when every call walked the path.
func realOr(p string) string {
	now := time.Now()
	realOrMemo.mu.Lock()
	if e, ok := realOrMemo.m[p]; ok && now.Sub(e.at) < realOrTTL {
		realOrMemo.mu.Unlock()
		return e.real
	}
	realOrMemo.mu.Unlock()
	r := realOrUncached(p)
	realOrMemo.mu.Lock()
	if realOrMemo.m == nil || len(realOrMemo.m) >= 256 {
		realOrMemo.m = map[string]realOrSeen{}
	}
	realOrMemo.m[p] = realOrSeen{real: r, at: now}
	realOrMemo.mu.Unlock()
	return r
}

// realOrTTL is under the hub's quickest reread (hubDebounce, 80 ms after
// an event).
const realOrTTL = 50 * time.Millisecond

type realOrSeen struct {
	real string
	at   time.Time
}

var realOrMemo struct {
	mu sync.Mutex
	m  map[string]realOrSeen
}

func realOrUncached(p string) string {
	if r, ok := realpath(p); ok {
		return r
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return abs
}

// nodeTmpdir is os.tmpdir().
func nodeTmpdir() string { return nodepath.Tmpdir(runtime.GOOS, os.Getenv) }

var reDirSeps = lazyre.New(`[/\\:]`)

// OmpSessionDirName is ompSessionDirName: the folder omp keeps cwd's
// sessions in, from real paths: under the temp folder `-tmp-a-b` (looked
// at first), under home `-a-b` (home itself `-`), elsewhere `--a-b--`. win
// is path.win32's rules, else path.posix's.
func OmpSessionDirName(cwd, home, tmp string, win bool) string {
	named := func(prefix, rel string) string {
		e := reDirSeps.ReplaceAllString(rel, "-")
		if e == "" {
			return prefix
		}
		if strings.HasSuffix(prefix, "-") {
			return prefix + e
		}
		return prefix + "-" + e
	}
	if rel, ok := underRoot(tmp, cwd, win); ok {
		return named("-tmp", rel)
	}
	if rel, ok := underRoot(home, cwd, win); ok {
		return named("-", rel)
	}
	return PiSessionDirName(cwd)
}

// underRoot is relative(root, p) when p is root or inside it.
func underRoot(root, p string, win bool) (string, bool) {
	var rel string
	if win {
		rel = win32Relative(root, p)
		if rel != "" && (strings.HasPrefix(rel, "..") || win32IsAbs(rel)) {
			return "", false
		}
	} else {
		rel = posixRelative(root, p)
		if rel != "" && (strings.HasPrefix(rel, "..") || strings.HasPrefix(rel, "/")) {
			return "", false
		}
	}
	return rel, true
}

func posixResolve(p string) string {
	if !strings.HasPrefix(p, "/") {
		wd, _ := os.Getwd()
		p = wd + "/" + p
	}
	return path.Clean(p)
}

// posixRelative is path.posix.relative for the paths here.
func posixRelative(from, to string) string {
	from, to = posixResolve(from), posixResolve(to)
	if from == to {
		return ""
	}
	f, t := strings.Split(strings.Trim(from, "/"), "/"), strings.Split(strings.Trim(to, "/"), "/")
	if from == "/" {
		f = nil
	}
	if to == "/" {
		t = nil
	}
	i := 0
	for i < len(f) && i < len(t) && f[i] == t[i] {
		i++
	}
	var parts []string
	for range f[i:] {
		parts = append(parts, "..")
	}
	parts = append(parts, t[i:]...)
	return strings.Join(parts, "/")
}

// win32Clean is path.win32.resolve for an absolute path with a drive.
func win32Clean(p string) string {
	p = strings.ReplaceAll(p, "/", `\`)
	drive := ""
	if len(p) >= 2 && p[1] == ':' && isDriveLetter(p[0]) {
		drive, p = p[:2], p[2:]
	}
	var parts []string
	for _, s := range strings.Split(p, `\`) {
		switch s {
		case "", ".":
		case "..":
			if len(parts) > 0 {
				parts = parts[:len(parts)-1]
			}
		default:
			parts = append(parts, s)
		}
	}
	return drive + `\` + strings.Join(parts, `\`)
}

func win32IsAbs(p string) bool {
	return strings.HasPrefix(p, `\`) || strings.HasPrefix(p, "/") || len(p) >= 3 && p[1] == ':' && isDriveLetter(p[0]) && (p[2] == '\\' || p[2] == '/')
}

// win32Relative is path.win32.relative for absolute paths with a drive:
// compared without case, the rest in to's own case.
func win32Relative(from, to string) string {
	from, to = win32Clean(from), win32Clean(to)
	lf, lt := strings.ToLower(from), strings.ToLower(to)
	if lf == lt {
		return ""
	}
	split := func(s string) []string {
		parts := strings.Split(strings.TrimRight(s, `\`), `\`)
		return parts
	}
	f, t, tOrig := split(lf), split(lt), split(to)
	if len(f) == 0 || len(t) == 0 || f[0] != t[0] {
		return to // another drive
	}
	i := 0
	for i < len(f) && i < len(t) && f[i] == t[i] {
		i++
	}
	var parts []string
	for range f[i:] {
		parts = append(parts, "..")
	}
	parts = append(parts, tOrig[i:]...)
	return strings.Join(parts, `\`)
}

var reLeadSep = lazyre.New(`^[/\\]`)

// PiSessionDirName is piSessionDirName: `--a-b--`.
func PiSessionDirName(cwd string) string {
	return "--" + reDirSeps.ReplaceAllString(reLeadSep.ReplaceAllString(cwd, ""), "-") + "--"
}

// PiSessionFile is a pi session file's ID and when it began (NaN for a
// date Date.parse refuses), from its name.
type PiSessionFile struct {
	ID   string
	At   float64
	Name string
}

var rePiSessionFile = lazyre.New(`^(\d{4}-\d\d-\d\d)T(\d\d)-(\d\d)-(\d\d)-(\d{3})Z_([0-9A-Za-z_-]+)\.jsonl$`)

// PiSessionFileName is piSessionFileName; nil for any other file.
func PiSessionFileName(n string) *PiSessionFile {
	m := rePiSessionFile.FindStringSubmatch(n)
	if m == nil {
		return nil
	}
	at, ok := parseISODate(m[1] + "T" + m[2] + ":" + m[3] + ":" + m[4] + "." + m[5] + "Z")
	if !ok {
		at = math.NaN()
	}
	return &PiSessionFile{ID: m[6], At: at, Name: n}
}

// piSessionFiles is the session files in dir, in Node's readdir order (by
// name); ok false when dir can't be read.
func piSessionFiles(dir string) ([]PiSessionFile, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	var out []PiSessionFile
	for _, e := range entries {
		if f := PiSessionFileName(e.Name()); f != nil {
			out = append(out, *f)
		}
	}
	return out, true
}

func findPiFile(files []PiSessionFile, id string) *PiSessionFile {
	for i := range files {
		if files[i].ID == id {
			return &files[i]
		}
	}
	return nil
}

// PiSessionsIn is piSessionsIn: the sessions in cwd's folder (File.Name
// left out by callers that need only ID and At).
func PiSessionsIn(home, cwd, agent string) []PiSessionFile {
	files, _ := piSessionFiles(piSessionDir(home, cwd, agent))
	return files
}

// PiSessionIn is piSessionIn: the one session begun in cwd since `since`
// that none in claimed is, else (alone) the one written to last, if
// written to since writtenSince (math.Inf(-1) for any time). "" for none.
func PiSessionIn(home, cwd string, since float64, claimed map[string]bool, alone bool, writtenSince float64, agent string) string {
	dir := piSessionDir(home, cwd, agent)
	files, ok := piSessionFiles(dir)
	if !ok {
		return ""
	}
	var fits, begun []PiSessionFile
	for _, f := range files {
		if !claimed[f.ID] {
			fits = append(fits, f)
			if f.At >= since {
				begun = append(begun, f)
			}
		}
	}
	if len(begun) == 1 {
		return begun[0].ID
	}
	if !alone {
		return ""
	}
	latest, mtime, have := "", 0.0, false
	for _, f := range fits {
		st, err := os.Stat(filepath.Join(dir, f.Name))
		if err != nil {
			continue // gone since the listing
		}
		if m := mtimeMs(st); !have || m > mtime {
			latest, mtime, have = f.ID, m, true
		}
	}
	if have && mtime >= writtenSince {
		return latest
	}
	return ""
}

// PiSessionTouchedSince is piSessionTouchedSince: session id in cwd's
// folder was begun or written to since `since`.
func PiSessionTouchedSince(home, cwd, id string, since float64, agent string) bool {
	dir := piSessionDir(home, cwd, agent)
	files, _ := piSessionFiles(dir)
	f := findPiFile(files, id)
	if f == nil {
		return false
	}
	if f.At >= since {
		return true
	}
	st, err := os.Stat(filepath.Join(dir, f.Name))
	return err == nil && mtimeMs(st) >= since
}

// PiSessionBeganAt is piSessionBeganAt; ok false when its file is gone.
func PiSessionBeganAt(home, cwd, id, agent string) (float64, bool) {
	files, _ := piSessionFiles(piSessionDir(home, cwd, agent))
	if f := findPiFile(files, id); f != nil {
		return f.At, true
	}
	return 0, false
}

// PiSessionWrittenAt is piSessionWrittenAt; ok false when its file is gone.
func PiSessionWrittenAt(home, cwd, id, agent string) (float64, bool) {
	dir := piSessionDir(home, cwd, agent)
	files, _ := piSessionFiles(dir)
	f := findPiFile(files, id)
	if f == nil {
		return 0, false
	}
	st, err := os.Stat(filepath.Join(dir, f.Name))
	if err != nil {
		return 0, false
	}
	return mtimeMs(st), true
}

type ompActivation struct {
	size  int64
	mtime float64
	at    float64
	has   bool
}

var (
	ompMu          sync.Mutex
	ompActivations = map[string]ompActivation{}
)

const (
	ompActivationMark = `"customType":"session_activation"`
	ompActivationTail = 1024 * 1024
)

// OmpActivatedAt is ompActivatedAt: when omp last took up the session in
// file, from its session_activation entries, read again only from where it
// was as the file grows. ok false when it says none or is gone.
func OmpActivatedAt(file string) (float64, bool) {
	ompMu.Lock()
	defer ompMu.Unlock()
	st, err := os.Stat(file)
	if err != nil {
		delete(ompActivations, file)
		return 0, false
	}
	size, mt := st.Size(), mtimeMs(st)
	seen, had := ompActivations[file]
	if had && seen.size == size && seen.mtime == mt {
		return seen.at, seen.has
	}
	grown := had && size > seen.size
	var from int64
	at, has := 0.0, false
	if grown {
		// A line cut where the last read ended is read again whole.
		from = max(0, seen.size-1024)
		at, has = seen.at, seen.has
	} else {
		from = max(0, size-ompActivationTail)
	}
	fh, err := os.Open(file)
	if err != nil {
		if had {
			return seen.at, seen.has
		}
		return 0, false
	}
	buf := make([]byte, size-from)
	n, _ := fh.ReadAt(buf, from)
	fh.Close()
	lines := strings.Split(strings.ToValidUTF8(string(buf[:n]), "�"), "\n")
	if from > 0 {
		lines = lines[1:]
	}
	for _, line := range lines {
		if !strings.Contains(line, ompActivationMark) {
			continue
		}
		var v struct {
			Timestamp json.RawMessage `json:"timestamp"`
		}
		if json.Unmarshal([]byte(line), &v) != nil {
			continue // a line still being written
		}
		var ts string
		if json.Unmarshal(v.Timestamp, &ts) != nil {
			continue
		}
		if t, ok := parseISODate(ts); ok && (!has || t > at) {
			at, has = t, true
		}
	}
	ompActivations[file] = ompActivation{size: size, mtime: mt, at: at, has: has}
	return at, has
}

// OmpActivatedIn is ompActivatedIn: the omp session in cwd's folder taken
// up last since `since`, of those not in claimed; ok false for none.
func OmpActivatedIn(home, cwd string, since float64, claimed map[string]bool) (id string, at float64, ok bool) {
	dir := piSessionDir(home, cwd, "omp")
	files, _ := piSessionFiles(dir)
	for _, f := range files {
		if claimed[f.ID] {
			continue
		}
		file := filepath.Join(dir, f.Name)
		st, err := os.Stat(file)
		if err != nil || mtimeMs(st) < since {
			continue
		}
		if t, has := OmpActivatedAt(file); has && t >= since && (!ok || t > at) {
			id, at, ok = f.ID, t, true
		}
	}
	return id, at, ok
}

var piResumeFlags = map[string]bool{"-c": true, "--continue": true, "-r": true, "--resume": true, "--restore": true, "--session": true, "--session-id": true, "--fork": true}

// PiResumes is piResumes: pi was run to take up an earlier session.
func PiResumes(argv []string) bool {
	for _, a := range argv {
		if piResumeFlags[strings.SplitN(a, "=", 2)[0]] {
			return true
		}
	}
	return false
}

// PiArgvSession is piArgvSession: the session a pi was run in by
// `--session <file>` named the way pi names its own; nil for none.
func PiArgvSession(argv []string) *PiSessionFile {
	for i, a := range argv {
		flag, value, inline := strings.Cut(a, "=")
		if flag != "--session" {
			continue
		}
		if !inline {
			if i+1 >= len(argv) {
				return nil
			}
			value = argv[i+1]
		}
		if value == "" {
			return nil
		}
		return PiSessionFileName(value[strings.LastIndexAny(value, `/\`)+1:])
	}
	return nil
}

var rePiUUID = lazyre.New(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// PiArgvResumeID is piArgvResumeId: explicit session ID passed on a pi or omp
// command line (`--session`, `--session-id`, and for omp `--resume`, `-r`,
// `--restore` with a UUID or session file path); "" when absent.
func PiArgvResumeID(kind string, argv []string) string {
	for i, a := range argv {
		flag, value, inline := strings.Cut(a, "=")
		ok := flag == "--session" || flag == "--session-id" || (kind == "omp" && (flag == "--resume" || flag == "-r" || flag == "--restore"))
		if !ok {
			continue
		}
		if !inline {
			if i+1 >= len(argv) {
				continue
			}
			value = argv[i+1]
		}
		if value == "" || strings.HasPrefix(value, "-") {
			continue
		}
		base := value[strings.LastIndexAny(value, `/\`)+1:]
		if f := PiSessionFileName(base); f != nil {
			return f.ID
		}
		if rePiUUID.MatchString(value) {
			return value
		}
	}
	return ""
}

// PiSessionReport is piSessionReport: herdr's pane.report_agent_session
// for a pi pane's session, taken up ("resume").
func PiSessionReport(paneID, sessionID string, seq float64, agent string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("pane_id", paneID)
	o.Set("source", "herdr:"+agent)
	o.Set("agent", agent)
	o.Set("seq", seq)
	o.Set("agent_session_id", sessionID)
	o.Set("session_start_source", "resume")
	return o
}

// PiReportSeq is piReportSeq: the seq of Alma's report for a pi first seen
// at seenAt, after Alma's last one for that pane.
func PiReportSeq(seenAt, last float64) float64 {
	return math.Max((seenAt-60_000)*1000, last+1)
}

// piSessionKey is a pane's session as herdr has it, by ID.
func piSessionKey(value string) string {
	if f := PiSessionFileName(value[strings.LastIndexAny(value, `/\`)+1:]); f != nil {
		return f.ID
	}
	return value
}

const piSeenSlackMs = 2_000

// UnnamedPiPane is the pane PiSessionFinder looks at; "" for null.
type UnnamedPiPane struct {
	PaneID        string
	Agent         string
	Cwd           string
	ForegroundCwd string
	Session       string // agent_session.value
	// AlmaNamed is alma_named: the session Alma named for this pane, looked
	// at again. The pane has none in the look (Session is ""), but no other
	// pane may take it.
	AlmaNamed string
}

func (p UnnamedPiPane) folder() string {
	if p.ForegroundCwd != "" {
		return p.ForegroundCwd
	}
	return p.Cwd
}

// PiFound is a pane's session PiSessionFinder found.
type PiFound struct {
	PaneID, SessionID, Agent string
}

// JSON is the found entry as TS has it.
func (f PiFound) JSON() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("paneId", f.PaneID)
	o.Set("sessionId", f.SessionID)
	o.Set("agent", f.Agent)
	return o
}

// PiSessionFinder is PiSessionFinder: names the herdr pi panes that have no
// session. Not safe for concurrent use.
type PiSessionFinder struct {
	home      string
	firstSeen map[string]float64
	watchFrom float64
	watching  bool
}

// NewPiSessionFinder is new PiSessionFinder(home); "" for the user's home.
func NewPiSessionFinder(home string) *PiSessionFinder {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return &PiSessionFinder{home: home, firstSeen: map[string]float64{}}
}

// SeenAt is seenAt: when the finder first saw a pane's pi without a session.
func (f *PiSessionFinder) SeenAt(paneID string) (float64, bool) {
	t, ok := f.firstSeen[paneID]
	return t, ok
}

// Find is find(panes, now).
func (f *PiSessionFinder) Find(panes []UnnamedPiPane, now float64) []PiFound {
	var missing []UnnamedPiPane
	for _, p := range panes {
		if IsPiAgent(p.Agent) && p.Session == "" && p.folder() != "" {
			missing = append(missing, p)
		}
	}
	for id := range f.firstSeen {
		in := false
		for _, p := range missing {
			in = in || p.PaneID == id
		}
		if !in {
			delete(f.firstSeen, id)
		}
	}
	if !f.watching {
		f.watchFrom, f.watching = now, true
	}
	if len(missing) == 0 {
		return nil
	}
	// A session Alma named is another pane's too while that pane is looked
	// at again: left out, the next pi in the folder took it.
	claimedBy := map[string]map[string]bool{}
	claim := func(value, paneID string) {
		key := piSessionKey(value)
		if claimedBy[key] == nil {
			claimedBy[key] = map[string]bool{}
		}
		claimedBy[key][paneID] = true
	}
	for _, p := range panes {
		if p.Session != "" {
			claim(p.Session, p.PaneID)
		} else if p.AlmaNamed != "" {
			claim(p.AlmaNamed, p.PaneID)
		}
	}
	for _, p := range missing {
		if _, ok := f.firstSeen[p.PaneID]; !ok {
			f.firstSeen[p.PaneID] = now
		}
	}
	watchFrom := f.watchFrom
	ownerOf := func(agent, cwd string, at float64) string {
		owner, ownerSeen, have, tie := "", 0.0, false, false
		for _, q := range missing {
			seen := f.firstSeen[q.PaneID]
			if q.Agent != agent || q.folder() != cwd || seen <= watchFrom {
				continue
			}
			if at < seen-60_000 || at > seen+piSeenSlackMs {
				continue
			}
			if have && seen == ownerSeen {
				tie = true
			} else if !have || seen < ownerSeen {
				owner, ownerSeen, have, tie = q.PaneID, seen, true, false
			}
		}
		if tie {
			return ""
		}
		return owner
	}
	// ranAt is whether pane q's pi was running when a session was begun at
	// at, so the session may be its `/new`.
	ranAt := func(q UnnamedPiPane, at float64) bool {
		seen := f.firstSeen[q.PaneID]
		return seen <= watchFrom || at >= seen-60_000
	}
	var out []PiFound
	for _, p := range missing {
		agent, cwd := p.Agent, p.folder()
		var peers []UnnamedPiPane
		for _, q := range missing {
			if q.Agent == agent && q.folder() == cwd && q.PaneID != p.PaneID {
				peers = append(peers, q)
			}
		}
		allPeers := 0
		for _, q := range panes {
			if q.Agent == agent && q.folder() == cwd && q.PaneID != p.PaneID {
				allPeers++
			}
		}
		alone := allPeers == 0
		notOwn := make(map[string]bool, len(claimedBy))
		for k, by := range claimedBy {
			for id := range by {
				if id != p.PaneID {
					notOwn[k] = true
					break
				}
			}
		}
		if len(peers) > 0 {
			// Not its own: a session another pi here began as it came up,
			// nor one begun later while another pi here ran, which may be
			// that one's `/new`.
			for _, s := range PiSessionsIn(f.home, cwd, agent) {
				owner := ownerOf(agent, cwd, s.At)
				if owner != "" {
					if owner != p.PaneID {
						notOwn[s.ID] = true
					}
					continue
				}
				for _, q := range peers {
					if ranAt(q, s.At) {
						notOwn[s.ID] = true
						break
					}
				}
			}
		}
		// A pane Alma already named never jumps to a session begun before
		// its own session finished being written (X: @Orz_C).
		if p.AlmaNamed != "" {
			if hadWritten, ok := PiSessionWrittenAt(f.home, cwd, p.AlmaNamed, agent); ok {
				for _, s := range PiSessionsIn(f.home, cwd, agent) {
					if s.ID != p.AlmaNamed && s.At < hadWritten-1_000 {
						notOwn[s.ID] = true
					}
				}
			}
		}
		seen := f.firstSeen[p.PaneID]
		writtenSince := math.Inf(-1)
		if seen > watchFrom {
			writtenSince = seen - 60_000
		}
		id := PiSessionIn(f.home, cwd, seen-60_000, notOwn, alone, writtenSince, agent)
		if id == "" {
			continue
		}
		claim(id, p.PaneID)
		out = append(out, PiFound{PaneID: p.PaneID, SessionID: id, Agent: agent})
	}
	return out
}

var reComposerEdge = lazyre.New(`^[─━═-]{10,}`)

// PiScreenShowsNewSession is piScreenShowsNewSession: pi's screen shows it
// just began a new session (`/new`) with nothing said in it yet.
func PiScreenShowsNewSession(text string) bool {
	lines := strings.Split(text, "\n")
	at := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], "New session started") {
			at = i
			break
		}
	}
	if at < 0 {
		return false
	}
	between := 0
	for _, l := range lines[at+1:] {
		line := jsonx.TrimJS(l)
		if reComposerEdge.MatchString(line) {
			return between <= 2
		}
		if line != "" {
			between++
		}
	}
	return between <= 6
}

var reHeldPi = lazyre.New(`_([0-9a-fA-F-]{8,})\.jsonl$`)

// HeldPiSession is heldPiSession: the session a running pi or omp is in,
// from the files it holds open; ok false for none.
func HeldPiSession(files []string, home string) (id, file string, ok bool) {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	sep := string(filepath.Separator)
	roots := []string{filepath.Join(home, ".pi", "agent", "sessions"), filepath.Join(home, ".omp", "agent", "sessions")}
	for _, f := range files {
		if !strings.HasSuffix(f, ".jsonl") {
			continue
		}
		root := ""
		for _, r := range roots {
			if strings.HasPrefix(f, r+sep) {
				root = r
				break
			}
		}
		if root == "" {
			continue
		}
		rest := strings.Split(f[len(root)+1:], sep)
		if len(rest) != 2 {
			continue
		}
		if m := reHeldPi.FindStringSubmatch(rest[1]); m != nil {
			return m[1], f, true
		}
	}
	return "", "", false
}

// LsofFiles is parseLsofFiles' Map: each process's open files by pid, in
// the order the pids came.
type LsofFiles struct {
	Pids  []float64 // NaN for a pid that is no number
	files map[float64][]string
}

// Files is the open files of pid.
func (l *LsofFiles) Files(pid float64) []string { return l.files[pid] }

// ParseLsofFiles is parseLsofFiles: `lsof -nP -Fpn` output.
func ParseLsofFiles(out string) *LsofFiles {
	l := &LsofFiles{files: map[float64][]string{}}
	nan := false
	pid := 0.0
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "p") {
			pid = jsonx.StringToNumber(line[1:])
			if pid != pid {
				if !nan {
					nan = true
					l.Pids = append(l.Pids, pid)
				}
				continue
			}
			if _, ok := l.files[pid]; !ok {
				l.files[pid] = []string{}
				l.Pids = append(l.Pids, pid)
			}
		} else if strings.HasPrefix(line, "n") && pid != 0 && pid == pid {
			l.files[pid] = append(l.files[pid], line[1:])
		}
	}
	return l
}

type piTitleCached struct {
	stamp string
	title string
}

var piTitleCache = struct {
	mu sync.Mutex
	m  map[string]piTitleCached
}{m: map[string]piTitleCached{}}

const (
	piTitleWholeMax = 512 * 1024
	piTitleHeadRead = 16 * 1024
	piTitleTailRead = 256 * 1024
)

// PiSessionTitle is piSessionTitle: the session's own title from a pi or omp
// .jsonl transcript (line-0 {"type":"title"}, session header title, or the
// latest {"type":"title_change"} / {"type":"session_info"} name), "" when
// untitled or unreadable (X: @Orz_C).
func PiSessionTitle(file string) string {
	if file == "" {
		return ""
	}
	st, err := os.Stat(file)
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	stamp := jsonx.FormatNumber(mtimeMs(st)) + ":" + strconv.FormatInt(st.Size(), 10)
	piTitleCache.mu.Lock()
	if c, ok := piTitleCache.m[file]; ok && c.stamp == stamp {
		piTitleCache.mu.Unlock()
		return c.title
	}
	piTitleCache.mu.Unlock()

	title := readPiSessionTitle(file, st.Size())

	piTitleCache.mu.Lock()
	if len(piTitleCache.m) > 2000 {
		piTitleCache.m = map[string]piTitleCached{}
	}
	piTitleCache.m[file] = piTitleCached{stamp: stamp, title: title}
	piTitleCache.mu.Unlock()
	return title
}

func readPiSessionTitle(file string, size int64) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	var chunks []string
	if size <= piTitleWholeMax {
		b, err := io.ReadAll(f)
		if err != nil {
			return ""
		}
		chunks = append(chunks, string(b))
	} else {
		head := make([]byte, piTitleHeadRead)
		if n, _ := f.ReadAt(head, 0); n > 0 {
			chunks = append(chunks, string(head[:n]))
		}
		tailOff := size - piTitleTailRead
		if tailOff < 0 {
			tailOff = 0
		}
		tail := make([]byte, size-tailOff)
		if n, _ := f.ReadAt(tail, tailOff); n > 0 {
			s := string(tail[:n])
			if tailOff > 0 {
				if nl := strings.IndexByte(s, '\n'); nl >= 0 {
					s = s[nl+1:]
				} else {
					s = ""
				}
			}
			if s != "" {
				chunks = append(chunks, s)
			}
		}
	}
	var headerTitle, latestChange string
	for _, chunk := range chunks {
		for _, line := range strings.Split(chunk, "\n") {
			if !strings.HasPrefix(line, "{") {
				continue
			}
			if !strings.Contains(line, `"title"`) && !strings.Contains(line, `"title_change"`) && !strings.Contains(line, `"session_info"`) {
				continue
			}
			v, err := jsonx.Parse([]byte(line))
			if err != nil {
				continue
			}
			o, ok := jsonx.AsObject(v)
			if !ok {
				continue
			}
			switch o.Val("type") {
			case "title", "session":
				if s, ok := o.Val("title").(string); ok {
					if t := jsonx.TrimJS(s); t != "" {
						headerTitle = t
					}
				}
			case "title_change":
				if s, ok := o.Val("title").(string); ok {
					if t := jsonx.TrimJS(s); t != "" {
						latestChange = t
					}
				}
			case "session_info":
				if s, ok := o.Val("name").(string); ok {
					if t := jsonx.TrimJS(s); t != "" {
						latestChange = t
					}
				}
			}
		}
	}
	if latestChange != "" {
		return latestChange
	}
	return headerTitle
}

var piValueFlags = map[string]bool{
	"-m": true, "--model": true, "--models": true, "--provider": true,
	"--thinking": true, "--effort": true, "--session": true, "--session-id": true,
	"--session-dir": true, "--cwd": true, "-C": true, "--mode": true,
	"-e": true, "--extension": true, "--skill": true, "--add-dir": true,
	"--tools": true, "--system-prompt": true, "--append-system-prompt": true,
	"--api-key": true, "--fork": true, "-r": true, "--resume": true, "--restore": true,
}

const (
	piAskChars    = 160
	piFirstAskMax = 64 * 1024
)

var (
	rePiAskWS       = lazyre.New(`\s+`)
	rePiScriptExt   = lazyre.New(`(?i)\.(js|mjs|cjs|exe)$`)
	rePiPkgPath     = lazyre.New(`[\\/]pi-coding-agent[\\/]`)
	piFirstAskMu    sync.Mutex
	piFirstAskCache = map[string]struct{ stamp, ask string }{}
)

func normPiAsk(text string) string {
	s := strings.TrimSpace(rePiAskWS.ReplaceAllString(text, " "))
	if s == "" {
		return ""
	}
	rs := []rune(s)
	if len(rs) > piAskChars {
		return string(rs[:piAskChars])
	}
	return s
}

// PiArgvPrompt is piArgvPrompt: the initial task prompt passed on a pi/omp
// command line (e.g. `hc run --bg omp "fix bug X"`), normalized for matching
// against a session file's first user message when several child agents boot
// at once in one folder (X: @Orz_C).
func PiArgvPrompt(argv []string) string {
	if len(argv) < 2 {
		return ""
	}
	base := func(a string) string {
		if i := strings.LastIndexAny(a, `/\`); i >= 0 {
			a = a[i+1:]
		}
		return strings.ToLower(rePiScriptExt.ReplaceAllString(a, ""))
	}
	isPiWord := func(a string) bool {
		b := base(a)
		return b == "pi" || b == "omp" || rePiPkgPath.MatchString(a)
	}
	start := -1
	lim := len(argv)
	if lim > 4 {
		lim = 4
	}
	for i := 0; i < lim; i++ {
		if isPiWord(argv[i]) {
			start = i + 1
			break
		}
		b := base(argv[i])
		if b != "node" && b != "bun" && b != "deno" && b != "npx" && b != "bunx" && b != "pnpx" && b != "env" && !strings.HasPrefix(argv[i], "-") {
			break
		}
	}
	if start < 0 || start >= len(argv) {
		return ""
	}
	var words []string
	literal := false
	for i := start; i < len(argv); i++ {
		a := argv[i]
		if !literal {
			if a == "--" {
				literal = true
				continue
			}
			if strings.HasPrefix(a, "-") {
				if !strings.Contains(a, "=") && piValueFlags[a] {
					i++
				}
				continue
			}
		}
		if strings.TrimSpace(a) != "" {
			words = append(words, a)
		}
	}
	if len(words) == 0 {
		return ""
	}
	return normPiAsk(strings.Join(words, " "))
}

// PiFirstAsk is piFirstAsk: the first user message in pi/omp session id in
// cwd, normalized; "" when none yet.
func PiFirstAsk(home, cwd, id, agent string) string {
	dir := piSessionDir(home, cwd, agent)
	files, _ := piSessionFiles(dir)
	f := findPiFile(files, id)
	if f == nil {
		return ""
	}
	file := filepath.Join(dir, f.Name)
	st, err := os.Stat(file)
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	stamp := strconv.FormatFloat(mtimeMs(st), 'g', -1, 64) + ":" + strconv.FormatInt(st.Size(), 10)
	piFirstAskMu.Lock()
	if c, ok := piFirstAskCache[file]; ok && c.stamp == stamp {
		piFirstAskMu.Unlock()
		return c.ask
	}
	piFirstAskMu.Unlock()

	ask := readPiFirstAsk(file, st.Size())

	piFirstAskMu.Lock()
	if len(piFirstAskCache) > 2000 {
		clear(piFirstAskCache)
	}
	piFirstAskCache[file] = struct{ stamp, ask string }{stamp, ask}
	piFirstAskMu.Unlock()
	return ask
}

func readPiFirstAsk(file string, size int64) string {
	fd, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer fd.Close()
	n := size
	if n > piFirstAskMax {
		n = piFirstAskMax
	}
	if n <= 0 {
		return ""
	}
	buf := make([]byte, n)
	got, err := io.ReadFull(fd, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return ""
	}
	for _, line := range strings.Split(string(buf[:got]), "\n") {
		if !strings.HasPrefix(line, "{") || !strings.Contains(line, `"user"`) {
			continue
		}
		v, err := jsonx.Parse([]byte(line))
		if err != nil {
			continue
		}
		o, ok := jsonx.AsObject(v)
		if !ok || o.Val("type") != "message" {
			continue
		}
		m, ok := jsonx.AsObject(o.Val("message"))
		if !ok || m.Val("role") != "user" {
			continue
		}
		var text string
		switch c := m.Val("content").(type) {
		case string:
			text = c
		case []any:
			var parts []string
			for _, b := range c {
				bo, ok := jsonx.AsObject(b)
				if ok && bo.Val("type") == "text" {
					if s, ok := bo.Val("text").(string); ok && s != "" {
						parts = append(parts, s)
					}
				}
			}
			text = strings.Join(parts, "\n")
		}
		if ask := normPiAsk(stripPlainMark(text)); ask != "" {
			return ask
		}
	}
	return ""
}

// SamePiAsk is samePiAsk: whether a session's first user message matches a
// pane's launch prompt.
func SamePiAsk(first, ask string) bool {
	if first == "" || ask == "" {
		return false
	}
	fr, ar := []rune(first), []rune(ask)
	n := len(fr)
	if len(ar) < n {
		n = len(ar)
	}
	minNeed := 12
	if len(ar) < minNeed {
		minNeed = len(ar)
	}
	if n < minNeed {
		return false
	}
	for i := 0; i < n; i++ {
		if fr[i] != ar[i] {
			return false
		}
	}
	return true
}
