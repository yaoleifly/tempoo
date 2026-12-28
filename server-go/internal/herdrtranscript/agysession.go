package herdrtranscript

// agy-session.ts in Go: which Antigravity (agy) conversation each herdr
// pane is in. A running agy keeps `<app data>/presence/<id>.lock` open,
// which lsof (macOS) or /proc (Linux) shows; on Windows the log each agy
// process writes under `<app data>/log/` names its pid and the
// conversations it went into. A pane no process names gets its folder's
// newest conversation from agy's index (conversation_summaries.db).

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/macproc"
	"github.com/yetone/alma/server-go/internal/jsurl"
	"github.com/yetone/alma/server-go/internal/store"
)

// AgyCommand is AGY_COMMAND: an agy process's command line (pgrep -f), by
// any of the names herdr knows it by, as a word of its own.
const AgyCommand = `(^|/)(agy|antigravity|antigravity-cli)( |$)`

const agyUUID = `[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`

var (
	agyUUIDRe      = lazyre.New(`^` + agyUUID + `$`)
	agyPresenceRe  = lazyre.New(`[\\/]presence[\\/]([^\\/]+)\.lock$`)
	agyPsRe        = lazyre.New(`^` + jsS + `*(\d+)` + jsS + `+(` + jsDot + `*)$`)
	agyLogPidRe    = lazyre.New(`Starting language server process with pid (\d+)`)
	agyLogStreamRe = lazyre.New(`\] [Ss][Tt][Rr][Ee][Aa][Mm][Ii][Nn][Gg] [Cc][Oo][Nn][Vv][Ee][Rr][Ss][Aa][Tt][Ii][Oo][Nn] (` + agyUUID + `)\b`)
	agyLogLabelRe  = lazyre.New(`Propagating selected model override to backend: label="([^"\n]*)"`)
	agyLogModeRe   = lazyre.New(`\] SetCycleMode called: ?([^\r\n]*)`)
	agyTimeRe      = lazyre.New(`^(\d{4}-\d\d-\d\dT?` + jsS + `?\d\d:\d\d:\d\d)(\.\d+)?(` + jsDot + `*)$`)
)

// AgyPair is one entry of a JS Map, kept in insertion order.
type AgyPair struct{ Key, Value string }

func agySetPair(ps []AgyPair, k, v string) []AgyPair {
	for i := range ps {
		if ps[i].Key == k {
			ps[i].Value = v
			return ps
		}
	}
	return append(ps, AgyPair{k, v})
}

func agyPairGet(ps []AgyPair, k string) (string, bool) {
	for _, p := range ps {
		if p.Key == k {
			return p.Value, true
		}
	}
	return "", false
}

// AgyRoot is agyRoot: the CLI's app data folder.
func AgyRoot(home string) string { return filepath.Join(home, ".gemini", "antigravity-cli") }

// seenRoots is the app data folders seen in the locks agy processes hold.
var agySeen struct {
	mu    sync.Mutex
	roots []string
}

func agyNoteRoot(root string) {
	agySeen.mu.Lock()
	defer agySeen.mu.Unlock()
	for _, r := range agySeen.roots {
		if r == root {
			return
		}
	}
	agySeen.roots = append(agySeen.roots, root)
}

func agyHome(home string) string {
	if home != "" {
		return home
	}
	h, _ := os.UserHomeDir()
	return h
}

// AgyDataDirs is agyDataDirs: the environment's app data folders, the
// CLI's, every <gemini>/<name> with conversations, and those agy processes
// were seen using. home "" is the user's; getenv nil is os.Getenv.
func AgyDataDirs(home string, getenv func(string) string) []string {
	if getenv == nil {
		getenv = os.Getenv
	}
	gemini := getenv("ANTIGRAVITY_GEMINI_DIR")
	if gemini == "" {
		gemini = filepath.Join(agyHome(home), ".gemini")
	}
	dirs := []string{getenv("ANTIGRAVITY_APP_DATA_DIR"), getenv("JETSKI_APP_DATA_DIR"), filepath.Join(gemini, "antigravity-cli")}
	// Which entries are folders stands while gemini is unchanged: this is
	// asked for every agy pane on every read.
	folder := func(name string) bool {
		fi, err := os.Lstat(filepath.Join(gemini, name))
		return err == nil && fi.IsDir()
	}
	for _, name := range dirMatches(gemini, "folders", folder) {
		dir := filepath.Join(gemini, name)
		if exists(filepath.Join(dir, "brain")) || exists(filepath.Join(dir, "presence")) {
			dirs = append(dirs, dir)
		}
	}
	agySeen.mu.Lock()
	dirs = append(dirs, agySeen.roots...)
	agySeen.mu.Unlock()
	out := []string{}
	seen := map[string]bool{}
	for _, d := range dirs {
		if d != "" && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// PresenceConversation is presenceConversation: the conversation a
// presence lock names, "" when the path is not one.
func PresenceConversation(file string) string {
	if !strings.HasSuffix(file, ".lock") {
		return "" // what agyPresenceRe ends with: most open files go no further
	}
	m := agyPresenceRe.FindStringSubmatch(file)
	if m == nil || !agyUUIDRe.MatchString(m[1]) {
		return ""
	}
	return strings.ToLower(m[1])
}

// AgyPaneOf is agyPaneOf: the pane a command line and environment name
// (HC_TERMINAL_ID as herdr-core's "hc:" id, else HERDR_PANE_ID), "" for none.
func AgyPaneOf(command string) string {
	if v, ok := envValue(command, "HC_TERMINAL_ID="); ok {
		return "hc:" + v
	}
	if v, ok := envValue(command, "HERDR_PANE_ID="); ok {
		return v
	}
	return ""
}

// ParseAgyPs is parseAgyPs: `ps -ww -E -o pid=,command=` output as PID →
// pane.
func ParseAgyPs(text string) []AgyPair {
	var out []AgyPair
	for _, line := range strings.Split(text, "\n") {
		m := agyPsRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if pane := AgyPaneOf(m[2]); pane != "" {
			out = agySetPair(out, m[1], pane)
		}
	}
	return out
}

// agyMtime is mtime: a file's mtimeMs, 0 when it can't be read.
func agyMtime(file string) float64 {
	fi, err := os.Stat(file)
	if err != nil {
		return 0
	}
	return mtimeMs(fi)
}

// ParseLsofPresence is parseLsofPresence: `lsof -Fpn` output as PID → the
// conversation whose lock it holds, the one written last (writtenAt, nil
// for the file's mtime) when it holds several.
func ParseLsofPresence(text string, writtenAt func(string) float64) []AgyPair {
	if writtenAt == nil {
		writtenAt = agyMtime
	}
	type held struct {
		id string
		at float64
	}
	var order []string
	best := map[string]held{}
	pid := ""
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "p") {
			pid = line[1:]
		} else if strings.HasPrefix(line, "n") && pid != "" {
			file := line[1:]
			id := PresenceConversation(file)
			if id == "" {
				continue
			}
			agyNoteRoot(hostDirname(hostDirname(file)))
			at := writtenAt(file)
			had, ok := best[pid]
			if !ok {
				order = append(order, pid)
			}
			if !ok || at > had.at {
				best[pid] = held{id, at}
			}
		}
	}
	out := make([]AgyPair, 0, len(order))
	for _, p := range order {
		out = append(out, AgyPair{p, best[p].id})
	}
	return out
}

// AgyLook is what a look at the running agy processes found: pane → the
// conversation its process has open, and every pane an agy process was
// found in.
type AgyLook struct {
	Conversations []AgyPair
	Panes         []string
}

// Conversation is the pane's conversation, when its process named one.
func (l AgyLook) Conversation(pane string) (string, bool) {
	return agyPairGet(l.Conversations, pane)
}

// HasPane reports an agy process found in the pane.
func (l AgyLook) HasPane(pane string) bool {
	for _, p := range l.Panes {
		if p == pane {
			return true
		}
	}
	return false
}

func (l *AgyLook) addPane(pane string) {
	if !l.HasPane(pane) {
		l.Panes = append(l.Panes, pane)
	}
}

func (l *AgyLook) setConversation(pane, id string) {
	l.Conversations = agySetPair(l.Conversations, pane, id)
}

// agyPresenceLocks is presenceLocks: the presence locks in the app data
// folders, newest first, 500 at most.
func agyPresenceLocks(roots []string) []string {
	type lock struct {
		file string
		at   float64
	}
	var locks []lock
	for _, root := range roots {
		dir := filepath.Join(root, "presence")
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			file := filepath.Join(dir, e.Name())
			if PresenceConversation(file) != "" {
				locks = append(locks, lock{file, agyMtime(file)})
			}
		}
	}
	sort.SliceStable(locks, func(i, j int) bool { return locks[i].at > locks[j].at })
	if len(locks) > 500 {
		locks = locks[:500]
	}
	out := make([]string, len(locks))
	for i, l := range locks {
		out[i] = l.file
	}
	return out
}

// AgyProcess is a process in an agy pane: its pid, and when it started (ms,
// 0 when unknown).
type AgyProcess struct{ Pid, Start float64 }

// AgyPaneProcs is one entry of agyLookFromLogs' panes: the processes in a pane.
type AgyPaneProcs struct {
	Pane  string
	Procs []AgyProcess
}

// AgyLogPid is agyLogPid: the pid an agy log's first line names.
func AgyLogPid(head string) (float64, bool) {
	m := agyLogPidRe.FindStringSubmatch(head)
	if m == nil {
		return 0, false
	}
	return jsonx.StringToNumber(m[1]), true
}

// AgyLogConversation is agyLogConversation: the conversation an agy log
// last went into, "" for none. text is the log's bytes as latin1 is.
func AgyLogConversation(text string) string {
	all := agyLogStreamRe.FindAllStringSubmatch(text, -1)
	if len(all) == 0 {
		return ""
	}
	return strings.ToLower(all[len(all)-1][1])
}

// AgyLogSettings is AgyLogSettings: what an agy process last set, as its
// log says: its model's name ("Gemini 4 Neon (High)") and the mode
// Shift+Tab cycled it to ("" for the default); nil for not said.
type AgyLogSettings struct {
	Label, Mode *string
}

// AgyLogSettingsOf is agyLogSettings: the model and mode text (whole lines
// of a log, as latin1 is) sets last, over into.
func AgyLogSettingsOf(text string, into *AgyLogSettings) *AgyLogSettings {
	if into == nil {
		into = &AgyLogSettings{}
	}
	for _, m := range agyLogLabelRe.FindAllStringSubmatch(text, -1) {
		into.Label = ptr(decode([]byte(m[1])))
	}
	for _, m := range agyLogModeRe.FindAllStringSubmatch(text, -1) {
		into.Mode = ptr(trim(m[1]))
	}
	return into
}

type agyLogState struct {
	AgyLogSettings
	pid, born float64
	read      int64
	id        string
	tail      string
}

// agyLogs is each log read so far.
var agyLogs = struct {
	mu sync.Mutex
	m  map[string]*agyLogState
}{m: map[string]*agyLogState{}}

// agyLogNow is agyLogNow: reads what was added to a log since the last
// look, and gives the conversation it names now.
func agyLogNow(file string, lg *agyLogState) string {
	// A log that has not grown is not opened: nearly every one is of an agy
	// long gone, and a chat asks about all of them every two seconds. (On
	// Windows the size of a file still open may lag until it is opened.)
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(file); err != nil || fi.Size() <= lg.read {
			return lg.id
		}
	}
	f, err := os.Open(file)
	if err != nil {
		return lg.id
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() <= lg.read {
		return lg.id
	}
	buf := make([]byte, min(256*1024, fi.Size()-lg.read))
	for {
		n, err := f.ReadAt(buf, lg.read)
		if n <= 0 {
			break
		}
		lg.read += int64(n)
		// A line cut by the read is finished by the next one.
		text := lg.tail + string(buf[:n])
		nl := strings.LastIndexByte(text, '\n')
		if id := AgyLogConversation(text[:nl+1]); id != "" {
			lg.id = id
		}
		AgyLogSettingsOf(text[:nl+1], &lg.AgyLogSettings)
		rest := text[nl+1:]
		if len(rest) > 4096 {
			rest = rest[len(rest)-4096:]
		}
		lg.tail = rest
		if err != nil {
			break
		}
	}
	return lg.id
}

// AgyLookFromLogs is agyLookFromLogs: each pane's conversation from the
// newest log of a process in it, begun after the process started.
func AgyLookFromLogs(panes []AgyPaneProcs, roots []string) AgyLook {
	out := AgyLook{}
	type who struct {
		pane  string
		start float64
	}
	owner := map[float64]who{}
	for _, pp := range panes {
		for _, p := range pp.Procs {
			owner[p.Pid] = who{pp.Pane, p.Start}
		}
	}
	if len(owner) == 0 {
		return out
	}
	agyLogs.mu.Lock()
	defer agyLogs.mu.Unlock()
	type pick struct {
		file string
		born float64
	}
	var order []string
	best := map[string]pick{}
	looked := map[string][]os.DirEntry{}
	for _, root := range roots {
		dir := filepath.Join(root, "log")
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		looked[dir] = ents
		for _, e := range ents {
			if !strings.HasSuffix(e.Name(), ".log") {
				continue
			}
			file := filepath.Join(dir, e.Name())
			lg := agyLogOf(file)
			if lg == nil {
				continue
			}
			w, ok := owner[lg.pid]
			// A pid Windows gave again: the log is an earlier process's.
			if !ok || (w.start != 0 && !math.IsNaN(w.start) && lg.born < w.start-60_000) {
				continue
			}
			had, ok := best[w.pane]
			if !ok {
				order = append(order, w.pane)
			}
			if !ok || lg.born > had.born {
				best[w.pane] = pick{file, lg.born}
			}
		}
	}
	for _, pane := range order {
		out.addPane(pane)
		if id := agyLogNow(best[pane].file, agyLogs.m[best[pane].file]); id != "" {
			out.setConversation(pane, id)
		}
	}
	agyLogsForget(looked)
	return out
}

// agyLogsForget drops the logs that are gone from the folders just listed
// (agyLogs held locked). Dropping them all at a count made a folder with
// more logs than that read again from the start at every look.
func agyLogsForget(looked map[string][]os.DirEntry) {
	n := 0
	for _, ents := range looked {
		n += len(ents)
	}
	if len(agyLogs.m) <= n {
		return
	}
	here := make(map[string]bool, n)
	for dir, ents := range looked {
		for _, e := range ents {
			here[filepath.Join(dir, e.Name())] = true
		}
	}
	for file := range agyLogs.m {
		if _, ok := looked[filepath.Dir(file)]; ok && !here[file] {
			delete(agyLogs.m, file)
		}
	}
}

// agyLogOf is agyLogOf: the log's entry in agyLogs (held locked), made
// on the first look; nil until its first line names its pid.
func agyLogOf(file string) *agyLogState {
	if lg := agyLogs.m[file]; lg != nil {
		if lg.pid < 0 {
			return nil
		}
		return lg
	}
	head, born, ok := agyLogHead(file)
	if !ok {
		return nil
	}
	pid, found := AgyLogPid(head)
	// Not written yet: looked at again next time.
	if !found {
		if strings.Contains(head, "\n") {
			agyLogs.m[file] = &agyLogState{pid: -1, born: born}
		}
		return nil
	}
	lg := &agyLogState{pid: pid, born: born}
	agyLogs.m[file] = lg
	return lg
}

// AgyLiveSettings is agyLiveSettings: the model and mode the agy in a
// conversation set last, from the newest log (by name) whose process is in
// it now; nil when none is. The logs sit in the app data folder whose
// brain/ holds the transcript.
func AgyLiveSettings(transcript string) *AgyLogSettings {
	logs := filepath.Dir(transcript)
	id := strings.ToLower(filepath.Base(filepath.Dir(filepath.Dir(logs))))
	if !agyUUIDRe.MatchString(id) {
		return nil
	}
	dir := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(logs)))), "log")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".log") {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	agyLogs.mu.Lock()
	defer agyLogs.mu.Unlock()
	var out *AgyLogSettings
	for _, name := range names {
		file := filepath.Join(dir, name)
		lg := agyLogOf(file)
		if lg == nil || agyLogNow(file, lg) != id {
			continue
		}
		out = &AgyLogSettings{Label: lg.Label, Mode: lg.Mode}
		break
	}
	agyLogsForget(map[string][]os.DirEntry{dir: ents})
	return out
}

// agyLogHead is a log's first KiB (as latin1) and when it was begun: its
// birth time when the file system keeps one, never after its mtime.
func agyLogHead(file string) (string, float64, bool) {
	f, err := os.Open(file)
	if err != nil {
		return "", 0, false
	}
	defer f.Close()
	buf := make([]byte, 1024)
	n, err := f.ReadAt(buf, 0)
	if err != nil && n == 0 && !errors.Is(err, io.EOF) {
		return "", 0, false
	}
	fi, err := f.Stat()
	if err != nil {
		return "", 0, false
	}
	born := mtimeMs(fi)
	if b := fileBirthMs(f, fi); b > 0 {
		born = math.Min(b, born)
	}
	return string(buf[:n]), born, true
}

// AgyScan is what AgyConversations reads: the OS, the commands it runs
// (pgrep, lsof, ps), /proc, the clock, and the home and environment the
// app data folders are found from.
type AgyScan struct {
	GOOS   string
	Run    func(name string, args ...string) string
	Proc   string
	Now    func() float64
	Home   string
	Getenv func(string) string
	// Held is whether a process holds a lock on file (ok false: can't
	// tell). nil: lsof is asked about every lock file.
	Held func(file string) (held, ok bool)
}

func (s AgyScan) withDefaults() AgyScan {
	if s.GOOS == "" {
		s.GOOS = runtime.GOOS
	}
	if s.Run == nil {
		s.Run = runAgyCommand
		if s.Held == nil {
			s.Held = lockHeld
		}
	}
	if s.Proc == "" {
		s.Proc = "/proc"
	}
	if s.Now == nil {
		s.Now = func() float64 { return float64(time.Now().UnixMilli()) }
	}
	return s
}

// runAgyCommand is agyConversations' stdout: 3s, 16 MiB, what was printed
// even when the command failed, as UTF-8 text.
func runAgyCommand(name string, args ...string) string {
	if name == "lsof" {
		if text, ok := LsofOpenFiles(args); ok {
			return capText(text, 16*1024*1024)
		}
	}
	if name == "pgrep" {
		if text, ok := macproc.Grep(args); ok {
			return text
		}
	}
	if name == "ps" {
		if text, ok := psEachPid(args, func(a []string) string { return runAgyCommand(name, a...) }); ok {
			return capText(text, 16*1024*1024)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var out capBuffer
	out.max = 16 * 1024 * 1024
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = &out
	_ = cmd.Run()
	return decode(out.b.Bytes())
}

// lockScan is the agys found by the locks they hold, and when they were
// looked for: asking lsof who holds every lock goes through every process
// on the Mac, so that is done once a minute.
var agyLockScan struct {
	mu   sync.Mutex
	at   float64
	pids []string
}

const agyLockScanMs = 60_000

// AgyConversations is agyConversations: the running agy processes in herdr
// panes, macOS and Linux by the lock each holds, Windows by each one's log
// given the processes in each agy pane (processes nil: none known).
func AgyConversations(s AgyScan, processes func() []AgyPaneProcs) AgyLook {
	s = s.withDefaults()
	out := AgyLook{}
	if s.GOOS == "windows" {
		if processes == nil {
			return out
		}
		return AgyLookFromLogs(processes(), AgyDataDirs(s.Home, s.Getenv))
	}
	if s.GOOS != "darwin" && s.GOOS != "linux" {
		return out
	}
	var pids []string
	addPid := func(p string) {
		for _, x := range pids {
			if x == p {
				return
			}
		}
		pids = append(pids, p)
	}
	for _, p := range strings.Split(s.Run("pgrep", "-f", AgyCommand), "\n") {
		if p != "" {
			addPid(p)
		}
	}
	if s.GOOS == "linux" {
		bestPid := map[string]int{}
		for _, pid := range pids {
			s.linuxPid(pid, &out, bestPid)
		}
		return out
	}
	now := s.Now()
	agyLockScan.mu.Lock()
	if now-agyLockScan.at > agyLockScanMs {
		agyLockScan.at = now
		agyLockScan.mu.Unlock()
		var found []string
		if locks := s.locksToAsk(agyPresenceLocks(AgyDataDirs(s.Home, s.Getenv)), pids); len(locks) > 0 {
			for _, p := range ParseLsofPresence(s.Run("lsof", append([]string{"-Fpn", "--"}, locks...)...), nil) {
				found = append(found, p.Key)
			}
		}
		agyLockScan.mu.Lock()
		agyLockScan.pids = found
	}
	for _, p := range agyLockScan.pids {
		addPid(p)
	}
	agyLockScan.mu.Unlock()
	if len(pids) == 0 {
		return out
	}
	list := strings.Join(pids, ",")
	held := ParseLsofPresence(s.Run("lsof", "-a", "-p", list, "-d", "0-999", "-Fpn"), nil)
	bestPid := map[string]int{}
	for _, p := range ParseAgyPs(s.Run("ps", "-ww", "-E", "-o", "pid=,command=", "-p", list)) {
		out.addPane(p.Value)
		if id, ok := agyPairGet(held, p.Key); ok && id != "" {
			n, err := strconv.Atoi(p.Key)
			if err != nil || n <= 0 {
				n = math.MaxInt
			}
			if had, ok := bestPid[p.Value]; !ok || n < had {
				bestPid[p.Value] = n
				out.setConversation(p.Value, id)
			}
		}
	}
	return out
}

// locksToAsk is the presence locks lsof has to be asked about: the ones
// somebody holds and none of pids (the agys known by name) has open. An agy
// holds the lock of its conversation for as long as it runs, so the kernel
// says in microseconds that nobody holds the rest; lsof went through every
// file of every process on the Mac for the same answer, 0.2 s of CPU.
func (s AgyScan) locksToAsk(locks, pids []string) []string {
	if s.Held == nil || len(locks) == 0 {
		return locks
	}
	known := map[string]bool{}
	if len(pids) > 0 {
		for _, line := range strings.Split(s.Run("lsof", "-a", "-p", strings.Join(pids, ","), "-d", "0-999", "-Fpn"), "\n") {
			if m := agyPresenceRe.FindStringSubmatch(line); m != nil {
				known[strings.ToLower(m[1])] = true
			}
		}
	}
	var ask []string
	for _, file := range locks {
		m := agyPresenceRe.FindStringSubmatch(file)
		mine := m != nil && known[strings.ToLower(m[1])]
		held, ok := s.Held(file)
		if !ok || mine && !held {
			return locks // it doesn't lock them after all, or nobody can tell
		}
		if held && !mine {
			ask = append(ask, file)
		}
	}
	return ask
}

// linuxPid is one pgrep pid on Linux: its pane from /proc/PID/environ, and
// the lock among its open files written last.
func (s AgyScan) linuxPid(pid string, out *AgyLook, bestPid map[string]int) {
	dir := s.Proc + "/" + pid
	env, err := os.ReadFile(dir + "/environ")
	if err != nil {
		return
	}
	pane := AgyPaneOf(strings.ReplaceAll(decode(env), "\x00", " "))
	if pane == "" {
		return
	}
	out.addPane(pane)
	fds, err := os.ReadDir(dir + "/fd")
	if err != nil {
		return
	}
	best, bestAt := "", 0.0
	for _, fd := range fds {
		raw, err := os.Readlink(dir + "/fd/" + fd.Name())
		if err != nil {
			continue
		}
		target := decode([]byte(raw))
		id := PresenceConversation(target)
		if id == "" {
			continue
		}
		agyNoteRoot(hostDirname(hostDirname(target)))
		at := agyMtime(target)
		if best == "" || at > bestAt {
			best, bestAt = id, at
		}
	}
	if best != "" {
		n, err := strconv.Atoi(pid)
		if err != nil || n <= 0 {
			n = math.MaxInt
		}
		if had, ok := bestPid[pane]; !ok || n < had {
			bestPid[pane] = n
			out.setConversation(pane, best)
		}
	}
}

// FindAgyTranscript is findAgyTranscript: the transcript agy writes for a
// conversation in whichever of roots has one (nil: AgyDataDirs), "" for none.
func FindAgyTranscript(id string, roots []string) string {
	if !agyUUIDRe.MatchString(id) {
		return ""
	}
	if roots == nil {
		roots = AgyDataDirs("", nil)
	}
	for _, root := range roots {
		file := filepath.Join(root, "brain", strings.ToLower(id), ".system_generated", "logs", "transcript.jsonl")
		if exists(file) {
			return file
		}
	}
	return ""
}

// AgyRecent is a conversation in agy's index: the folders it works in and
// when it last moved.
type AgyRecent struct {
	ID         string
	Workspaces []string
	At         float64
}

// AgyTime is agyTime: Date.parse of agy's timestamps
// (`2026-11-17 09:19:47.570789+00:00`), NaN when they don't read. A
// separator that is whitespace other than a space takes V8's legacy
// parser, modelled for zone words (Z, UT, UTC, GMT, the US zones) and
// numeric offsets; anything else there is NaN here (see PLAN.md, G69).
func AgyTime(text string) float64 {
	m := agyTimeRe.FindStringSubmatch(jsonx.TrimJS(text))
	if m == nil {
		return math.NaN()
	}
	m1, frac, tail := m[1], m[2], m[3]
	if len(frac) > 4 {
		frac = frac[:4]
	}
	num := func(s string) int { n, _ := strconv.Atoi(s); return n }
	y, mo, d := num(m1[0:4]), num(m1[5:7]), num(m1[8:10])
	clock := m1[len(m1)-8:]
	hh, mi, ss := num(clock[0:2]), num(clock[3:5]), num(clock[6:8])
	ms := 0
	if frac != "" {
		digits := (frac[1:] + "00")[:3]
		ms = num(digits)
	}
	sep := m1[10 : len(m1)-8]
	if mo < 1 || mo > 12 || d < 1 || d > 31 || hh > 24 || mi > 59 || ss > 59 || (hh == 24 && (mi != 0 || ss != 0 || ms != 0)) {
		return math.NaN()
	}
	var offset float64 // minutes east of UTC
	switch {
	case sep == "T" || sep == " ":
		if tail == "" {
			tail = "Z"
		}
		off, ok := agyES5Zone(tail)
		if !ok {
			return math.NaN()
		}
		offset = off
	case sep == "" || sep[0] == 'T':
		return math.NaN() // no separator, "TT", T and whitespace
	default:
		if sep == "\u2028" || sep == "\u2029" {
			return math.NaN()
		}
		switch {
		case y >= 100:
		case y >= 50:
			y += 1900
		case y >= 32 || y == 0:
			y += 2000
		default:
			return math.NaN() // read as a day or month by V8: not modelled
		}
		if tail == "" {
			tail = "Z"
		}
		if frac == "" {
			r, _ := utf8.DecodeRuneInString(tail)
			if !jsonx.IsJSSpace(r) && r != 'Z' && r != 'z' && r != '+' && r != '-' {
				return math.NaN()
			}
		}
		off, ok := agyLegacyZone(tail)
		if !ok {
			return math.NaN()
		}
		offset = off
	}
	days := agyDaysFromCivil(y, mo) + float64(d-1)
	return days*86_400_000 + float64(((hh*60+mi)*60+ss)*1000+ms) - offset*60_000
}

// agyES5Zone is the zone of V8's ES5 date-time form: Z, z, ±HH:MM or
// ±HHMM, hours to 23 and minutes to 59; minutes east of UTC.
func agyES5Zone(z string) (float64, bool) {
	if z == "Z" || z == "z" {
		return 0, true
	}
	if len(z) != 5 && len(z) != 6 || (z[0] != '+' && z[0] != '-') {
		return 0, false
	}
	digits := z[1:]
	if len(z) == 6 {
		if z[3] != ':' {
			return 0, false
		}
		digits = z[1:3] + z[4:]
	}
	for i := 0; i < 4; i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, false
		}
	}
	h, m := int(digits[0]-'0')*10+int(digits[1]-'0'), int(digits[2]-'0')*10+int(digits[3]-'0')
	if h > 23 || m > 59 {
		return 0, false
	}
	off := float64(h*60 + m)
	if z[0] == '-' {
		off = -off
	}
	return off, true
}

var agyUSZones = map[string]float64{
	"est": -5 * 60, "edt": -4 * 60, "cst": -6 * 60, "cdt": -5 * 60,
	"mst": -7 * 60, "mdt": -6 * 60, "pst": -8 * 60, "pdt": -7 * 60,
}

// agyLegacyZone is what follows the time in V8's legacy parser, as far as
// it is modelled: whitespace and commas, the zone words, and numeric
// offsets (±H, ±HH, ±HMM, ±HHMM, and hours:minutes), the last one read
// winning. Anything else (AM/PM, month names, parentheses, a bare number)
// is not: V8 reads most of those as local time, which depends on the host.
func agyLegacyZone(tail string) (float64, bool) {
	offset, zoned := 0.0, false
	for i := 0; i < len(tail); {
		r, size := utf8.DecodeRuneInString(tail[i:])
		switch {
		case jsonx.IsJSSpace(r) || r == ',':
			i += size
		case r < 0x80 && unicode.IsLetter(r):
			j := i
			for j < len(tail) && (tail[j] >= 'a' && tail[j] <= 'z' || tail[j] >= 'A' && tail[j] <= 'Z') {
				j++
			}
			if j < len(tail) && tail[j] >= 0x80 {
				return 0, false
			}
			word := strings.ToLower(tail[i:j])
			switch word {
			case "z", "ut", "utc", "gmt":
				offset = 0
			default:
				off, ok := agyUSZones[word]
				if !ok {
					return 0, false
				}
				offset = off
			}
			zoned = true
			i = j
		case r == '+' || r == '-':
			j := i + 1
			for j < len(tail) && tail[j] >= '0' && tail[j] <= '9' {
				j++
			}
			n := j - i - 1
			colon := j < len(tail) && tail[j] == ':'
			if n == 0 || n > 4 && !colon || n > 9 {
				return 0, false
			}
			v, _ := strconv.Atoi(tail[i+1 : j])
			h, m := v, 0
			if n > 2 {
				h, m = v/100, v%100
			}
			if colon {
				h, m = v, 0 // hours, however many digits: +0130:00 is 130 hours
				k := j + 1
				for k < len(tail) && tail[k] >= '0' && tail[k] <= '9' {
					k++
				}
				if k-j-1 > 2 {
					return 0, false
				}
				if k > j+1 {
					m, _ = strconv.Atoi(tail[j+1 : k])
					if m > 59 {
						return 0, false
					}
				}
				j = k
			}
			offset = float64(h*60 + m)
			if r == '-' {
				offset = -offset
			}
			zoned = true
			i = j
		default:
			return 0, false
		}
	}
	return offset, zoned
}

// agyDaysFromCivil is the days from 1970-01-01 to the first of the month.
func agyDaysFromCivil(y, m int) float64 {
	if m <= 2 {
		y--
	}
	era := y / 400
	if y < 0 && y%400 != 0 {
		era = (y - 399) / 400
	}
	yoe := y - era*400
	mp := (m + 9) % 12
	doy := (153*mp + 2) / 5
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return float64(era*146097 + doe - 719468)
}

// agyColString is String(column) for a value better-sqlite3 gives.
func agyColString(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case int64:
		return jsonx.FormatNumber(float64(x))
	case float64:
		return jsonx.FormatNumber(x)
	case string:
		return decode([]byte(x))
	case []byte:
		return decode(x)
	}
	return ""
}

// AgyRecentConversations is agyRecentConversations: the conversations
// with any steps in each app data folder's conversation_summaries.db.
func AgyRecentConversations(roots []string) []AgyRecent {
	out := []AgyRecent{}
	for _, root := range roots {
		file := filepath.Join(root, "conversation_summaries.db")
		if !exists(file) {
			continue
		}
		out = append(out, agyRecents.in(file)...)
	}
	return out
}

// agyRecents keeps what each conversation_summaries.db said while it and
// its write-ahead log are as they were: opening one costs a SQLite of its
// own, its schema read and every row, and the panes are looked at every few
// seconds.
var agyRecents = agyRecentCache{m: map[string]agyRecentKept{}}

type agyRecentCache struct {
	mu sync.Mutex
	m  map[string]agyRecentKept
}

type agyRecentKept struct {
	db, wal dbStamp
	list    []AgyRecent // shared, never written
}

// dbStamp is a file's time and size; the zero one, no file.
type dbStamp struct{ mod, size int64 }

func dbStampOf(file string) dbStamp {
	fi, err := os.Stat(file)
	if err != nil {
		return dbStamp{}
	}
	return dbStamp{fi.ModTime().UnixNano(), fi.Size()}
}

func (c *agyRecentCache) in(file string) []AgyRecent {
	now := time.Now()
	db, wal := dbStampOf(file), dbStampOf(file+"-wal")
	c.mu.Lock()
	kept, ok := c.m[file]
	c.mu.Unlock()
	if ok && kept.db == db && kept.wal == wal {
		return kept.list
	}
	list, ok := agyRecentIn(file)
	// Written a moment ago, it may be written again within the same tick of
	// the file system's clock: the next look reads it again.
	settled := now.UnixNano()-max(db.mod, wal.mod) > int64(dirRacy)
	c.mu.Lock()
	if ok && settled {
		c.m[file] = agyRecentKept{db, wal, list}
	} else {
		delete(c.m, file)
	}
	c.mu.Unlock()
	return list
}

// agyRecentIn is what file says, and whether all of it was read.
func agyRecentIn(file string) (out []AgyRecent, ok bool) {
	db, err := store.OpenReadOnly(file)
	if err != nil {
		return out, false
	}
	defer db.Close()
	rows, err := db.QueryContext(context.Background(), "SELECT +conversation_id, +workspace_uris, +last_modified_time, typeof(conversation_id), typeof(workspace_uris), typeof(last_modified_time) FROM conversation_summaries WHERE step_count > 0")
	if err != nil {
		return out, false
	}
	defer rows.Close()
	for rows.Next() {
		var id, uris, at any
		var idKind, urisKind, atKind string
		if err := rows.Scan(&id, &uris, &at, &idKind, &urisKind, &atKind); err != nil {
			return out, false
		}
		if !agyUUIDRe.MatchString(agyColString(id)) {
			continue
		}
		parsed, err := jsonx.Parse([]byte(agyColString(uris)))
		if err != nil {
			continue
		}
		workspaces := []string{}
		if list, ok := parsed.([]any); ok {
			for _, u := range list {
				if s, ok := u.(string); ok && strings.HasPrefix(s, "file:") {
					if p, ok := agyFileURLToPath(s, runtime.GOOS == "windows"); ok {
						workspaces = append(workspaces, p)
					}
				}
			}
		}
		// A Buffer id has no toLowerCase, and a non-string time no trim:
		// either throws, which ends this database.
		if idKind != "text" || atKind != "text" {
			return out, true
		}
		out = append(out, AgyRecent{ID: strings.ToLower(agyColString(id)), Workspaces: workspaces, At: AgyTime(agyColString(at))})
	}
	return out, rows.Err() == nil
}

// agyFileURLToPath is url.fileURLToPath of a "file:" string: (path, true),
// or false where Node throws. Hosts other than "", localhost (in any case,
// percent-encoded or not) and, on Windows, plain ASCII names are taken as
// throwing; Node's IDNA mapping of other hosts is not modelled.
func agyFileURLToPath(u string, win bool) (string, bool) {
	// The URL parser drops trailing C0 controls and spaces, and every tab
	// and newline.
	u = strings.TrimRightFunc(u, func(r rune) bool { return r <= 0x20 })
	u = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(u)
	if !strings.HasPrefix(u, "file:") {
		return "", false
	}
	rest := u[len("file:"):]
	slash := func(c byte) bool { return c == '/' || c == '\\' }
	host := ""
	path := rest
	switch {
	case len(rest) >= 2 && slash(rest[0]) && slash(rest[1]):
		r2 := rest[2:]
		end := strings.IndexAny(r2, `/\?#`)
		if end < 0 {
			end = len(r2)
		}
		buf := r2[:end]
		if agyDriveLetter(buf) {
			path = r2 // the drive letter is the path's first segment
			break
		}
		h, ok := agyFileHost(buf, win)
		if !ok {
			return "", false
		}
		host = h
		path = r2[end:]
		if path != "" && slash(path[0]) {
			path = path[1:]
		}
	case len(rest) >= 1 && slash(rest[0]):
		path = rest[1:]
	}
	pathname := agyURLPath(path)
	for i := 0; i+2 < len(pathname); i++ {
		if pathname[i] != '%' {
			continue
		}
		third := pathname[i+2] | 0x20
		if pathname[i+1] == '2' && third == 'f' || win && pathname[i+1] == '5' && third == 'c' {
			return "", false
		}
	}
	if !win {
		if host != "" {
			return "", false
		}
		return jsurl.DecodeURIComponent(pathname)
	}
	p, ok := jsurl.DecodeURIComponent(strings.ReplaceAll(pathname, "/", `\`))
	if !ok {
		return "", false
	}
	if host != "" {
		return `\\` + host + p, true
	}
	if len(p) < 3 || p[2] != ':' || (p[1]|0x20) < 'a' || (p[1]|0x20) > 'z' {
		return "", false
	}
	return p[1:], true
}

func agyDriveLetter(s string) bool {
	return len(s) == 2 && (s[0]|0x20) >= 'a' && (s[0]|0x20) <= 'z' && (s[1] == ':' || s[1] == '|')
}

// agyFileHost is a file URL's host as Node's hostname has it: "" for
// localhost.
func agyFileHost(buf string, win bool) (string, bool) {
	if buf == "" {
		return "", true
	}
	var b []byte
	for i := 0; i < len(buf); i++ {
		if buf[i] == '%' && i+2 < len(buf) {
			if h, ok := agyUnhex(buf[i+1]); ok {
				if l, ok := agyUnhex(buf[i+2]); ok {
					b = append(b, h<<4|l)
					i += 2
					continue
				}
			}
		}
		b = append(b, buf[i])
	}
	for _, c := range b {
		if c >= 0x80 {
			return "", false // IDNA: not modelled
		}
	}
	host := strings.ToLower(string(b))
	if host == "localhost" {
		return "", true
	}
	if !win {
		return host, true // any other host throws on POSIX
	}
	labels := strings.Split(strings.TrimSuffix(host, "."), ".")
	last := labels[len(labels)-1]
	if last == "" || strings.HasPrefix(last, "0x") || strings.Trim(last, "0123456789") == "" {
		return "", false // an IPv4 address: not modelled
	}
	for _, c := range []byte(host) {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_') {
			return "", false
		}
	}
	for _, l := range labels {
		if strings.HasPrefix(l, "xn--") {
			return "", false
		}
	}
	return host, true
}

func agyUnhex(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// agyURLPath is the URL parser's path state for a file URL, serialized:
// segments split at / and \ until ? or #, "." and ".." (or their %2e
// spellings) folded, a first drive letter kept, each segment
// percent-encoded with the path set.
func agyURLPath(in string) string {
	var segs []string
	isSingle := func(s string) bool { return s == "." || strings.EqualFold(s, "%2e") }
	isDouble := func(s string) bool {
		switch strings.ToLower(s) {
		case "..", ".%2e", "%2e.", "%2e%2e":
			return true
		}
		return false
	}
	var buf strings.Builder
	for i := 0; ; {
		c := -1
		if i < len(in) {
			c = int(in[i])
		}
		if c == -1 || c == '/' || c == '\\' || c == '?' || c == '#' {
			seg := buf.String()
			buf.Reset()
			slash := c == '/' || c == '\\'
			switch {
			case isDouble(seg):
				if !(len(segs) == 1 && len(segs[0]) == 2 && (segs[0][0]|0x20) >= 'a' && (segs[0][0]|0x20) <= 'z' && segs[0][1] == ':') && len(segs) > 0 {
					segs = segs[:len(segs)-1]
				}
				if !slash {
					segs = append(segs, "")
				}
			case isSingle(seg):
				if !slash {
					segs = append(segs, "")
				}
			default:
				if len(segs) == 0 && agyDriveLetter(seg) {
					seg = seg[:1] + ":"
				}
				segs = append(segs, seg)
			}
			if !slash {
				break
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(in[i:])
		if r < 0x80 && size == 1 && !agyPathEncode(byte(r)) {
			buf.WriteByte(byte(r))
		} else {
			var enc [4]byte
			n := utf8.EncodeRune(enc[:], r) // invalid UTF-8 is U+FFFD, as a USVString
			for _, b := range enc[:n] {
				buf.WriteString("%" + strings.ToUpper(strconv.FormatInt(int64(b)>>4, 16)) + strings.ToUpper(strconv.FormatInt(int64(b)&15, 16)))
			}
		}
		i += size
	}
	return "/" + strings.Join(segs, "/")
}

// agyPathEncode is the URL path percent-encode set, for ASCII.
func agyPathEncode(c byte) bool {
	return c < 0x20 || c == 0x7f || strings.IndexByte(" \"#<>?`{}", c) >= 0
}

// AgyIndex is a conversation's step count and when it last moved.
type AgyIndex struct{ Count, At float64 }

// AgyIndexEntry is agyIndexEntry: what agy's index (and its metadata cache,
// whichever changed last) says of a transcript's conversation; nil for none.
func AgyIndexEntry(transcript string) *AgyIndex {
	logs := hostDirname(transcript)
	win := runtime.GOOS == "windows"
	conversation := nodeBasename(hostDirname(hostDirname(logs)), win)
	root := hostDirname(hostDirname(hostDirname(hostDirname(logs))))
	if !agyUUIDRe.MatchString(conversation) {
		return nil
	}
	file := filepath.Join(root, "conversation_summaries.db")
	if !exists(file) {
		return nil
	}
	db, err := store.OpenReadOnly(file)
	if err != nil {
		return nil
	}
	defer db.Close()
	var count, at any
	err = db.QueryRowContext(context.Background(), "SELECT +step_count, +last_modified_time FROM conversation_summaries WHERE lower(conversation_id) = ? LIMIT 1", strings.ToLower(conversation)).Scan(&count, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return agyMetaEntry(root, conversation)
	}
	if err != nil {
		return nil
	}
	var n float64
	switch x := count.(type) {
	case int64:
		n = float64(x)
	case float64:
		n = x
	default:
		return agyMetaEntry(root, conversation)
	}
	atText := ""
	if at != nil {
		atText = agyColString(at)
	}
	indexed := &AgyIndex{Count: n, At: AgyTime(atText)}
	if math.IsNaN(indexed.At) || indexed.At == 0 {
		indexed.At = 0
	}
	if meta := agyMetaEntry(root, conversation); meta != nil && meta.At > indexed.At {
		return meta
	}
	return indexed
}

type agyTitleEntry struct {
	title string
	at    float64
}

type agyMetaCached struct {
	stamp  string
	byID   map[string]AgyIndex
	titles map[string]agyTitleEntry
}

var agyMeta = struct {
	mu sync.Mutex
	m  map[string]*agyMetaCached
}{m: map[string]*agyMetaCached{}}

func agyMetaLoad(root string) *agyMetaCached {
	file := filepath.Join(root, "cache", "conversation_metadata.json")
	fi, err := os.Stat(file)
	if err != nil {
		return nil
	}
	stamp := jsonx.FormatNumber(mtimeMs(fi)) + ":" + strconv.FormatInt(fi.Size(), 10)
	agyMeta.mu.Lock()
	defer agyMeta.mu.Unlock()
	c := agyMeta.m[file]
	if c == nil || c.stamp != stamp {
		byID, titles := agyMetaRead(file)
		c = &agyMetaCached{stamp: stamp, byID: byID, titles: titles}
		if len(agyMeta.m) >= 64 {
			agyMeta.m = map[string]*agyMetaCached{}
		}
		agyMeta.m[file] = c
	}
	return c
}

// agyMetaEntry is agyMetaEntry: what cache/conversation_metadata.json says
// of a conversation (NumSteps, UpdatedAt), read again when it changes.
func agyMetaEntry(root, conversation string) *AgyIndex {
	c := agyMetaLoad(root)
	if c == nil {
		return nil
	}
	if v, ok := c.byID[agyLower(conversation)]; ok {
		return &v
	}
	return nil
}

func agyMetaRead(file string) (map[string]AgyIndex, map[string]agyTitleEntry) {
	byID := map[string]AgyIndex{}
	titles := map[string]agyTitleEntry{}
	b, err := os.ReadFile(file)
	if err != nil {
		return byID, titles
	}
	doc, err := jsonx.Parse([]byte(decode(b)))
	if err != nil || doc == nil {
		return byID, titles
	}
	all := get(doc, "conversations")
	each := func(id string, c any) {
		summary, ok := get(c, "summary").(*jsonx.Object)
		if !ok || summary == nil {
			return
		}
		text := ""
		if v, has := summary.Get("UpdatedAt"); has && v != nil {
			text = jsonx.ToString(v)
		}
		at := AgyTime(text)
		if math.IsNaN(at) || at < 0 {
			at = 0
		}
		key := agyLower(id)
		if title, ok := get(summary, "Title").(string); ok {
			if trimmed := jsonx.TrimJS(title); trimmed != "" {
				titles[key] = agyTitleEntry{title: trimmed, at: at}
			}
		}
		count, ok := get(summary, "NumSteps").(float64)
		if !ok {
			return
		}
		if at > 0 {
			byID[key] = AgyIndex{Count: count, At: at}
		}
	}
	switch all := all.(type) {
	case *jsonx.Object:
		if all != nil {
			for _, k := range all.Keys() {
				each(k, all.Val(k))
			}
		}
	case []any:
		for i, c := range all {
			each(strconv.Itoa(i), c)
		}
	}
	return byID, titles
}

type agyDBTitlesCached struct {
	stamp  string
	titles map[string]agyTitleEntry
}

var agyDBTitles = struct {
	mu sync.Mutex
	m  map[string]*agyDBTitlesCached
}{m: map[string]*agyDBTitlesCached{}}

func agyDBStamp(file string) (string, bool) {
	fi, err := os.Stat(file)
	if err != nil {
		return "", false
	}
	stamp := jsonx.FormatNumber(mtimeMs(fi)) + ":" + strconv.FormatInt(fi.Size(), 10)
	if wal, err := os.Stat(file + "-wal"); err == nil {
		stamp += "|" + jsonx.FormatNumber(mtimeMs(wal)) + ":" + strconv.FormatInt(wal.Size(), 10)
	}
	return stamp, true
}

func agyDBTitleMap(root string) map[string]agyTitleEntry {
	file := filepath.Join(root, "conversation_summaries.db")
	stamp, ok := agyDBStamp(file)
	if !ok {
		return nil
	}
	agyDBTitles.mu.Lock()
	c := agyDBTitles.m[file]
	if c != nil && c.stamp == stamp {
		agyDBTitles.mu.Unlock()
		return c.titles
	}
	agyDBTitles.mu.Unlock()

	titles := map[string]agyTitleEntry{}
	if db, err := store.OpenReadOnly(file); err == nil {
		rows, err := db.QueryContext(context.Background(), "SELECT +conversation_id, +title, +last_modified_time FROM conversation_summaries WHERE title IS NOT NULL AND title != ''")
		if err == nil {
			for rows.Next() {
				var id, title, at any
				if rows.Scan(&id, &title, &at) != nil {
					break
				}
				idStr := agyColString(id)
				if !agyUUIDRe.MatchString(idStr) {
					continue
				}
				t := jsonx.TrimJS(agyColString(title))
				if t == "" {
					continue
				}
				ts := AgyTime(agyColString(at))
				if math.IsNaN(ts) || ts < 0 {
					ts = 0
				}
				titles[agyLower(idStr)] = agyTitleEntry{title: t, at: ts}
			}
			_ = rows.Close()
		}
		_ = db.Close()
	}

	agyDBTitles.mu.Lock()
	if len(agyDBTitles.m) > 64 {
		agyDBTitles.m = map[string]*agyDBTitlesCached{}
	}
	agyDBTitles.m[file] = &agyDBTitlesCached{stamp: stamp, titles: titles}
	agyDBTitles.mu.Unlock()
	return titles
}

// AgySessionTitle is agySessionTitle: the title Antigravity gave conversation
// id in conversation_summaries.db or cache/conversation_metadata.json
// (whichever was updated last), "" when untitled or unknown (X: @Orz_C).
func AgySessionTitle(id string, roots []string) string {
	id = jsonx.TrimJS(id)
	if !agyUUIDRe.MatchString(id) {
		return ""
	}
	key := agyLower(id)
	best := agyTitleEntry{}
	consider := func(e agyTitleEntry, ok bool) {
		if !ok || e.title == "" {
			return
		}
		if best.title == "" || e.at > best.at {
			best = e
		}
	}
	for _, root := range roots {
		if m := agyDBTitleMap(root); m != nil {
			e, ok := m[key]
			consider(e, ok)
		}
		if c := agyMetaLoad(root); c != nil {
			e, ok := c.titles[key]
			consider(e, ok)
		}
	}
	return best.title
}

// agyLower is String.prototype.toLowerCase as far as file names go: a
// dotted capital I becomes i and a combining dot, a capital sigma ending a
// word ς.
func agyLower(s string) string {
	if !strings.ContainsAny(s, "İΣ") {
		return strings.ToLower(s)
	}
	rs := []rune(s)
	var b strings.Builder
	for i, r := range rs {
		switch r {
		case 'İ':
			b.WriteString("i\u0307")
		case 'Σ':
			before := i > 0 && unicode.IsLetter(rs[i-1])
			after := i+1 < len(rs) && unicode.IsLetter(rs[i+1])
			if before && !after {
				b.WriteRune('ς')
			} else {
				b.WriteRune('σ')
			}
		default:
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// agyFolderKey is folderKey: a folder as compared, links resolved, no
// trailing separator, case folded on Windows and macOS.
func agyFolderKey(p string) string {
	r := p
	if rp, ok := realpath(p); ok {
		r = rp
	}
	if abs, err := filepath.Abs(r); err == nil {
		r = abs
	}
	r = strings.TrimRight(r, `\/`)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return agyLower(r)
	}
	return r
}

// AgyGuessPane is an agy pane no process names: its folder, and since when
// it has run agy.
type AgyGuessPane struct {
	ID, Cwd string
	Since   float64
}

// GuessAgyConversations is guessAgyConversations: each pane's newest
// conversation in its folder that moved since the pane started running
// agy and that claimed(pane) doesn't hold. Two panes in one folder get none.
func GuessAgyConversations(panes []AgyGuessPane, recent []AgyRecent, claimed func(pane string) map[string]bool) []AgyPair {
	keys := map[string]string{}
	key := func(p string) string {
		k, ok := keys[p]
		if !ok {
			k = agyFolderKey(p)
			keys[p] = k
		}
		return k
	}
	var out []AgyPair
	for i, p := range panes {
		here := key(p.Cwd)
		shared := false
		for j, o := range panes {
			if j != i && key(o.Cwd) == here {
				shared = true
				break
			}
		}
		if shared {
			continue
		}
		taken := claimed(p.ID)
		var best *AgyRecent
		for k := range recent {
			r := &recent[k]
			if taken[r.ID] || !(r.At >= p.Since-5_000) {
				continue
			}
			in := false
			for _, w := range r.Workspaces {
				if key(w) == here {
					in = true
					break
				}
			}
			if !in {
				continue
			}
			if best == nil || r.At > best.At {
				best = r
			}
		}
		if best != nil {
			out = agySetPair(out, p.ID, best.ID)
		}
	}
	return out
}

// AgyPane is an agy pane in the snapshot: its folder, and the session it
// shows now ("" for none).
type AgyPane struct{ ID, Cwd, Session string }

// AgyFound is a pane's conversation, and whether its own process said so
// (Sure) or it was guessed from its folder.
type AgyFound struct {
	ID   string
	Sure bool
}

// AgySessionsOpts are AgySessions' look (AgyConversations), how often it
// looks (4s), agy's index (AgyRecentConversations) and clock.
type AgySessionsOpts struct {
	Look   func() AgyLook
	Every  time.Duration
	Recent func() []AgyRecent
	Now    func() float64
	// Spawn runs a look (nil: a goroutine); After is setTimeout and answers
	// clearTimeout (nil: time.AfterFunc).
	Spawn func(func())
	After func(d time.Duration, f func()) (stop func())
}

// AgySessions is AgySessions: the pane → conversation map, kept up to date
// while agy panes exist by a look every few seconds, with Changed called
// when it moves. Only ever one look in flight and one timer.
type AgySessions struct {
	changed func()
	look    func() AgyLook
	every   time.Duration
	recent  func() []AgyRecent
	now     func() float64
	spawn   func(func())
	after   func(d time.Duration, f func()) func()

	mu      sync.Mutex
	m       *omap[AgyFound]
	running bool
	timer   func() // the next look's clearTimeout; nil for none
	gen     int
	wanted      []AgyPane
	since       map[string]float64
	everClaimed *omap[string]
}

// NewAgySessions is new AgySessions(changed, ...).
func NewAgySessions(changed func(), o AgySessionsOpts) *AgySessions {
	s := &AgySessions{changed: changed, look: o.Look, every: o.Every, recent: o.Recent, now: o.Now, spawn: o.Spawn, after: o.After, m: newOmap[AgyFound](), since: map[string]float64{}, everClaimed: newOmap[string]()}
	if s.look == nil {
		s.look = func() AgyLook { return AgyConversations(AgyScan{}, nil) }
	}
	if s.every == 0 {
		s.every = 4 * time.Second
	}
	if s.recent == nil {
		s.recent = func() []AgyRecent { return AgyRecentConversations(AgyDataDirs("", nil)) }
	}
	if s.now == nil {
		s.now = func() float64 { return float64(time.Now().UnixMilli()) }
	}
	if s.spawn == nil {
		s.spawn = func(f func()) { go f() }
	}
	if s.after == nil {
		s.after = func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, f)
			return func() { t.Stop() }
		}
	}
	return s
}

// Get is the pane's conversation, when one is known.
func (s *AgySessions) Get(pane string) (AgyFound, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m.get(pane)
}

// Panes is called with each snapshot's agy panes: looks while there are
// any, stops when there are none.
func (s *AgySessions) Panes(panes []AgyPane) {
	s.mu.Lock()
	s.wanted = panes
	now := s.now()
	ids := map[string]bool{}
	for _, p := range panes {
		ids[p.ID] = true
		if _, ok := s.since[p.ID]; !ok {
			s.since[p.ID] = now
		}
	}
	for id := range s.since {
		if !ids[id] {
			delete(s.since, id)
		}
	}
	if len(panes) == 0 {
		if s.timer != nil {
			s.timer()
		}
		s.timer = nil
		had := len(s.m.keys) > 0
		if had {
			s.m = newOmap[AgyFound]()
		}
		s.mu.Unlock()
		if had {
			s.changed()
		}
		return
	}
	start := s.timer == nil && !s.running
	if start {
		s.running = true
	}
	s.mu.Unlock()
	if start {
		s.spawn(s.run)
	}
}

// fire is the timer's tick, unless the timer was replaced or stopped.
func (s *AgySessions) fire(gen int) {
	s.mu.Lock()
	if s.timer == nil || s.gen != gen || s.running {
		s.mu.Unlock()
		return
	}
	s.timer = nil
	if len(s.wanted) == 0 {
		s.mu.Unlock()
		return
	}
	s.running = true
	s.mu.Unlock()
	s.run()
}

// run is one look (running already set), then the next one timed.
func (s *AgySessions) run() {
	var next *omap[AgyFound]
	func() {
		defer func() {
			if recover() != nil {
				s.mu.Lock()
				next = s.m
				s.mu.Unlock()
			}
		}()
		next = s.resolve(s.look())
	}()
	s.mu.Lock()
	// The panes went while looking: Panes(nil) has cleared the map already.
	if len(s.wanted) == 0 {
		s.running = false
		s.mu.Unlock()
		return
	}
	same := len(next.keys) == len(s.m.keys)
	if same {
		for _, k := range next.keys {
			had, ok := s.m.get(k)
			if !ok || had != next.m[k] {
				same = false
				break
			}
		}
	}
	s.m = next
	s.mu.Unlock()
	if !same {
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[herdr] agy sessions: %v", r)
				}
			}()
			s.changed()
		}()
	}
	s.mu.Lock()
	s.running = false
	if len(s.wanted) > 0 && s.timer == nil {
		s.gen++
		gen := s.gen
		s.timer = s.after(s.every, func() { s.fire(gen) })
	}
	s.mu.Unlock()
}

func (s *AgySessions) resolve(look AgyLook) *omap[AgyFound] {
	next := newOmap[AgyFound]()
	s.mu.Lock()
	for _, c := range look.Conversations {
		next.set(c.Key, AgyFound{c.Value, true})
		s.everClaimed.set(c.Value, c.Key)
	}
	wanted := s.wanted
	for _, p := range wanted {
		if p.Session != "" {
			s.everClaimed.set(p.Session, p.ID)
		}
	}
	if len(s.everClaimed.keys) > 500 {
		drop := len(s.everClaimed.keys) - 500
		for _, k := range s.everClaimed.keys[:drop] {
			delete(s.everClaimed.m, k)
		}
		s.everClaimed.keys = s.everClaimed.keys[drop:]
	}
	everClaimed := make(map[string]string, len(s.everClaimed.m))
	for k, v := range s.everClaimed.m {
		everClaimed[k] = v
	}
	since := map[string]float64{}
	for k, v := range s.since {
		since[k] = v
	}
	s.mu.Unlock()
	// A pane no agy process names: its folder's newest conversation, only
	// when no other live agy pane shares the folder.
	wantedKeys := map[string]string{}
	for _, p := range wanted {
		if p.Cwd != "" {
			wantedKeys[p.ID] = agyFolderKey(p.Cwd)
		}
	}
	var open []AgyPane
	for _, p := range wanted {
		if _, ok := look.Conversation(p.ID); look.HasPane(p.ID) || ok || p.Cwd == "" {
			continue
		}
		here := wantedKeys[p.ID]
		shared := false
		for _, o := range wanted {
			if o.ID != p.ID && wantedKeys[o.ID] == here {
				shared = true
				break
			}
		}
		if !shared {
			open = append(open, p)
		}
	}
	if len(open) == 0 {
		return next
	}
	recent := func() (r []AgyRecent) {
		defer func() {
			if recover() != nil {
				r = nil
			}
		}()
		return s.recent()
	}()
	claimed := func(pane string) map[string]bool {
		out := map[string]bool{}
		for _, k := range next.keys {
			if k != pane {
				out[next.m[k].ID] = true
			}
		}
		for _, p := range wanted {
			if p.ID != pane && p.Session != "" {
				out[p.Session] = true
			}
		}
		for id, owner := range everClaimed {
			if owner != pane {
				out[id] = true
			}
		}
		return out
	}
	guess := make([]AgyGuessPane, len(open))
	for i, p := range open {
		at, ok := since[p.ID]
		if !ok {
			at = s.now()
		}
		guess[i] = AgyGuessPane{ID: p.ID, Cwd: p.Cwd, Since: at}
	}
	for _, g := range GuessAgyConversations(guess, recent, claimed) {
		next.set(g.Key, AgyFound{g.Value, false})
	}
	return next
}

// agyResetForTest forgets what the module keeps between calls, as a fresh
// import of agy-session.ts has nothing.
func agyResetForTest() {
	agySeen.mu.Lock()
	agySeen.roots = nil
	agySeen.mu.Unlock()
	agyLogs.mu.Lock()
	agyLogs.m = map[string]*agyLogState{}
	agyLogs.mu.Unlock()
	agyLockScan.mu.Lock()
	agyLockScan.at, agyLockScan.pids = 0, nil
	agyLockScan.mu.Unlock()
	agyMeta.mu.Lock()
	agyMeta.m = map[string]*agyMetaCached{}
	agyMeta.mu.Unlock()
}
