package herdrtranscript

import (
	"bytes"
	_ "embed"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// pi-live.ts: pi's session identity and reply while it streams, through the
// Alma-managed pi extension (alma-live.ts), which writes
// ~/.cache/alma/pi-sessions/<pid>.json and ~/.cache/alma/pi-live/<id>.json.

// PiLiveExtensionName is PI_LIVE_EXTENSION_NAME.
const PiLiveExtensionName = "alma-live.ts"

// PiLiveMarker is PI_LIVE_MARKER: a copy without it is the user's own.
const PiLiveMarker = "// alma-managed-extension: Alma keeps this file up to date. Copy it under another name to keep your changes."

// PiExtLabelPrefix is PI_EXT_LABEL_PREFIX, on `alma.session.by`.
const PiExtLabelPrefix = "pi-ext:"

// PiLiveExtension is PI_LIVE_EXTENSION, the extension's source as the TS
// template literal evaluates it (the golden checks they are the same).
//
//go:embed pilive_extension.txt
var PiLiveExtension string

var (
	rePiValidID   = lazyre.New(`^[A-Za-z0-9._-]+$`)
	rePiExtPid    = lazyre.New(`^[1-9]\d*$`)
	rePiPidFile   = lazyre.New(`^([1-9]\d*)\.json$`)
	rePiSessionID = lazyre.New(`_([A-Za-z0-9._-]+)\.jsonl$`)
	rePiDoneItem  = lazyre.New(`^pi:(\d+)(?::|$)`)
)

// piPruneAgeMs is PRUNE_AGE_MS: older <pid>.json files whose pid is gone go.
const piPruneAgeMs = 24 * 60 * 60 * 1000

// maxSafeInteger is Number.MAX_SAFE_INTEGER.
const maxSafeInteger = 1<<53 - 1

func homeOr(home string) string {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return home
}

// PiLiveDir is piLiveDir: one file per session with the message being written.
func PiLiveDir(home string) string {
	return filepath.Join(homeOr(home), ".cache", "alma", "pi-live")
}

// PiSessionsDir is piSessionsDir: one file per live pi TUI process.
func PiSessionsDir(home string) string {
	return filepath.Join(homeOr(home), ".cache", "alma", "pi-sessions")
}

// PiExtLabel is piExtLabel: `alma.session.by` for a session pid reported.
func PiExtLabel(pid float64) string { return PiExtLabelPrefix + jsonx.FormatNumber(pid) }

// PiExtPidOf is piExtPidOf: the pid in `pi-ext:<pid>`; false for any other label.
func PiExtPidOf(label string) (float64, bool) {
	if !strings.HasPrefix(label, PiExtLabelPrefix) {
		return 0, false
	}
	raw := label[len(PiExtLabelPrefix):]
	if !rePiExtPid.MatchString(raw) {
		return 0, false
	}
	n, _ := strconv.ParseFloat(raw, 64) // all digits: a range error is +Inf
	if n > maxSafeInteger {
		return 0, false
	}
	return n, true
}

// PiPidSession is PiPidSession; "" stands for null.
type PiPidSession struct {
	Pid         float64
	SessionID   string
	SessionFile string
	Cwd         string
	TerminalID  string
	At          float64
}

// JSON is the session as JSON.stringify writes it.
func (s *PiPidSession) JSON() any {
	if s == nil {
		return nil
	}
	o := jsonx.NewObject()
	o.Set("pid", s.Pid)
	o.Set("sessionId", s.SessionID)
	str := func(v string) any {
		if v == "" {
			return nil
		}
		return v
	}
	o.Set("sessionFile", str(s.SessionFile))
	o.Set("cwd", str(s.Cwd))
	o.Set("terminalId", str(s.TerminalID))
	o.Set("at", s.At)
	return o
}

func isJSInteger(f float64) bool { return !math.IsInf(f, 0) && f == math.Trunc(f) }

// ParsePiPidSession is parsePiPidSession: nil when malformed or another pid's.
func ParsePiPidSession(raw string, expectedPid, fallbackAt float64) *PiPidSession {
	if !isJSInteger(expectedPid) || expectedPid <= 0 {
		return nil
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return nil
	}
	j, _ := v.(*jsonx.Object)
	if j == nil {
		return nil
	}
	if pid, ok := j.Val("pid").(float64); !ok || pid != expectedPid {
		return nil
	}
	id, ok := j.Val("sessionId").(string)
	if !ok || !rePiValidID.MatchString(id) {
		return nil
	}
	str := func(k string) string { s, _ := j.Val(k).(string); return s }
	at := fallbackAt
	if f, ok := j.Val("at").(float64); ok && isFinite(f) {
		at = f
	}
	return &PiPidSession{Pid: expectedPid, SessionID: id, SessionFile: str("sessionFile"), Cwd: str("cwd"), TerminalID: str("terminalId"), At: at}
}

type piPidCached struct {
	stamp   string
	session *PiPidSession
}

var (
	piPidMu    sync.Mutex
	piPidCache = map[string]piPidCached{}
)

func fileStamp(fi os.FileInfo) string {
	return jsonx.FormatNumber(mtimeMs(fi)) + ":" + strconv.FormatInt(fi.Size(), 10)
}

// PiPidSessionOpts is readPiPidSession's opts; a nil StartedAt is none.
type PiPidSessionOpts struct {
	Home       string
	TerminalID string
	StartedAt  *float64
}

// ReadPiPidSession is readPiPidSession: the session pi process pid reported,
// nil for one from another terminal or written before the process started
// (a recycled pid).
func ReadPiPidSession(pid float64, opts PiPidSessionOpts) *PiPidSession {
	if !isJSInteger(pid) || pid <= 0 {
		return nil
	}
	file := filepath.Join(PiSessionsDir(opts.Home), jsonx.FormatNumber(pid)+".json")
	fi, err := os.Stat(file)
	piPidMu.Lock()
	if err != nil {
		delete(piPidCache, file)
		piPidMu.Unlock()
		return nil
	}
	stamp := fileStamp(fi)
	var session *PiPidSession
	if c, ok := piPidCache[file]; ok && c.stamp == stamp {
		session = c.session
	} else {
		if raw, err := os.ReadFile(file); err == nil {
			session = ParsePiPidSession(decode(raw), pid, mtimeMs(fi))
		}
		piPidCache[file] = piPidCached{stamp, session}
		if len(piPidCache) > 512 {
			clear(piPidCache)
		}
	}
	piPidMu.Unlock()
	if session == nil {
		return nil
	}
	if opts.TerminalID != "" && session.TerminalID != "" && session.TerminalID != opts.TerminalID {
		return nil
	}
	if opts.StartedAt != nil && isFinite(*opts.StartedAt) && session.At < *opts.StartedAt-60_000 {
		return nil
	}
	return session
}

// piPidAlive is defaultPidAlive: process.kill(pid, 0), which throws (so
// "dead") for a pid that is not a 32-bit integer.
func piPidAlive(pid float64) bool {
	if pid != float64(int32(pid)) {
		return false
	}
	return pidAlive(int(pid))
}

// PruneDeadPiSessions is pruneDeadPiSessions: removes pi-sessions/<pid>.json
// files older than a day whose pid is gone. A nil alive is process.kill(pid, 0).
func PruneDeadPiSessions(home string, now float64, alive func(pid float64) bool) {
	if alive == nil {
		alive = piPidAlive
	}
	dir := PiSessionsDir(home)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		m := rePiPidFile.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		pid, _ := strconv.ParseFloat(m[1], 64)
		file := filepath.Join(dir, e.Name())
		fi, err := os.Stat(file)
		if err != nil || now-mtimeMs(fi) < piPruneAgeMs {
			continue
		}
		if !alive(pid) {
			// unlinkSync: never a folder (os.Remove would take an empty one).
			if lfi, err := os.Lstat(file); err != nil || lfi.IsDir() {
				continue
			}
			if os.Remove(file) == nil {
				piPidMu.Lock()
				delete(piPidCache, file)
				piPidMu.Unlock()
			}
		}
	}
}

// reportedPiFile is the session file of pi session id, as the pi that has it
// open reported it (alma-live.ts), when it is there; "" for none.
func reportedPiFile(id, home string) string {
	for _, name := range readDirNames(PiSessionsDir(home)) {
		pid, err := strconv.ParseFloat(strings.TrimSuffix(name, ".json"), 64)
		if err != nil || !strings.HasSuffix(name, ".json") {
			continue
		}
		s := ReadPiPidSession(pid, PiPidSessionOpts{Home: home})
		if s == nil || s.SessionID != id || !filepath.IsAbs(s.SessionFile) || !strings.HasSuffix(s.SessionFile, "_"+id+".jsonl") {
			continue
		}
		if fi, err := os.Stat(s.SessionFile); err == nil && fi.Mode().IsRegular() {
			return s.SessionFile
		}
	}
	return ""
}

// PiExtensionsDir is piExtensionsDir: pi's extensions folder, when pi is installed.
func PiExtensionsDir(home string) (string, bool) {
	agent := filepath.Join(homeOr(home), ".pi", "agent")
	if _, err := os.Stat(agent); err != nil {
		return "", false
	}
	return filepath.Join(agent, "extensions"), true
}

// OmpExtensionsDir is ompExtensionsDir: omp's extensions folder, when omp is installed.
func OmpExtensionsDir(home string) (string, bool) {
	agent := filepath.Join(homeOr(home), ".omp", "agent")
	if _, err := os.Stat(agent); err != nil {
		return "", false
	}
	return filepath.Join(agent, "extensions"), true
}

// PiLiveExtensionDirs is piLiveExtensionDirs: extensions folders for all
// installed pi-family agents (pi and omp).
func PiLiveExtensionDirs(home string) []string {
	var out []string
	if d, ok := PiExtensionsDir(home); ok {
		out = append(out, d)
	}
	if d, ok := OmpExtensionsDir(home); ok {
		out = append(out, d)
	}
	return out
}

func syncPiLiveExtensionIn(dir string, on bool) (string, bool) {
	if dir == "" {
		return "", false
	}
	file := filepath.Join(dir, PiLiveExtensionName)
	var cur string
	has := false
	if _, err := os.Stat(file); err == nil {
		raw, err := os.ReadFile(file)
		if err != nil {
			return "", false
		}
		cur, has = decode(raw), true
	}
	if has && !strings.Contains(cur, PiLiveMarker) {
		return "", false // the user's own now
	}
	if !on {
		if !has {
			return "", false
		}
		if os.Remove(file) != nil {
			return "", false
		}
		return file, true
	}
	if has && cur == PiLiveExtension {
		return "", false
	}
	if os.MkdirAll(dir, 0o777) != nil || os.WriteFile(file, []byte(PiLiveExtension), 0o666) != nil {
		return "", false // a folder we may not write: the chat shows replies once they are done
	}
	return file, true
}

// SyncPiLiveExtension is syncPiLiveExtension: writes the extension into pi's
// extensions folder (on) or takes Alma's copy away; a copy without the marker
// is the user's and stays. The file when it was written or removed.
func SyncPiLiveExtension(on bool, home string) (string, bool) {
	dir, ok := PiExtensionsDir(home)
	if !ok {
		return "", false
	}
	return syncPiLiveExtensionIn(dir, on)
}

// SyncPiLiveExtensions is syncPiLiveExtensions: writes the extension into
// every installed pi-family extensions folder (pi and omp) or removes Alma's copies.
func SyncPiLiveExtensions(on bool, home string) []string {
	var out []string
	for _, dir := range PiLiveExtensionDirs(home) {
		if f, ok := syncPiLiveExtensionIn(dir, on); ok {
			out = append(out, f)
		}
	}
	return out
}

// nodeBasename is path.basename: trailing separators go first.
func nodeBasename(p string, win bool) string {
	seps := "/"
	if win {
		seps = `\/`
	}
	return nodeBase(strings.TrimRight(p, seps), win)
}

// PiSessionIDOf is piSessionIdOf: the id ending a pi session file's name.
func PiSessionIDOf(file string) (string, bool) {
	m := rePiSessionID.FindStringSubmatch(nodeBasename(file, runtime.GOOS == "windows"))
	if m == nil {
		return "", false
	}
	return m[1], true
}

// PiLive is readPiLive's answer: when the extension wrote it, pi's
// assistant message so far, and the file's mtimeMs.
type PiLive struct {
	At      float64
	Message *jsonx.Object
	MtimeMs float64
}

func piLiveFile(sessionID, home string) string {
	return filepath.Join(PiLiveDir(home), sessionID+".json")
}

// ReadPiLive is readPiLive: the session's message being written, nil when none.
func ReadPiLive(sessionID, home string) *PiLive {
	file := piLiveFile(sessionID, home)
	fi, err := os.Stat(file)
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	v, err := jsonx.Parse([]byte(decode(raw)))
	if err != nil {
		return nil
	}
	j, _ := v.(*jsonx.Object)
	if j == nil {
		return nil
	}
	m, _ := j.Val("message").(*jsonx.Object)
	if m == nil {
		return nil
	}
	if role, _ := m.Val("role").(string); role != "assistant" {
		return nil
	}
	if ts, ok := m.Val("timestamp").(float64); !ok || !isJSInteger(ts) || math.Abs(ts) > maxSafeInteger {
		return nil
	}
	at := mtimeMs(fi)
	if f, ok := j.Val("at").(float64); ok {
		at = f
	}
	return &PiLive{At: at, Message: m, MtimeMs: mtimeMs(fi)}
}

func piLiveFollowStamp(sessionID, home string) (string, bool) {
	fi, err := os.Stat(piLiveFile(sessionID, home))
	if err != nil {
		return "", false
	}
	return strconv.FormatUint(fileIno(fi), 10) + ":" + fileStamp(fi), true
}

// PiLiveStamp is piLiveStamp: the file's change time and size; false when
// no message is being written.
func PiLiveStamp(sessionID, home string) (string, bool) {
	fi, err := os.Stat(piLiveFile(sessionID, home))
	if err != nil {
		return "", false
	}
	return fileStamp(fi), true
}

// PiLiveMtime is piLiveMtime.
func PiLiveMtime(sessionID, home string) (float64, bool) {
	fi, err := os.Stat(piLiveFile(sessionID, home))
	if err != nil {
		return 0, false
	}
	return mtimeMs(fi), true
}

// piTailBytes is TAIL_BYTES: covers multi-MB toolResult screenshot lines.
const piTailBytes = 8 * 1024 * 1024

func tailHas(file string, needles []string) bool {
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		return false
	}
	size := fi.Size()
	n := min(size, piTailBytes)
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, size-n); err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	for _, needle := range needles {
		if bytes.Contains(buf, []byte(needle)) {
			return true
		}
	}
	return false
}

// PiLiveFollow is PiLiveFollow: one chat stream's view of the message pi is
// writing, nothing for a message the session file already has finished.
type PiLiveFollow struct {
	file, sessionID, home string

	mu      sync.Mutex
	seen    string
	hasSeen bool
	done    map[string]bool
	checked map[string]bool
}

// NewPiLiveFollow is new PiLiveFollow(file, sessionId, home).
func NewPiLiveFollow(file, sessionID, home string) *PiLiveFollow {
	return &PiLiveFollow{file: file, sessionID: sessionID, home: home, done: map[string]bool{}, checked: map[string]bool{}}
}

// Finished is finished: takes note of the finished messages among the ids
// of the items the stream sent.
func (f *PiLiveFollow) Finished(ids []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range ids {
		if m := rePiDoneItem.FindStringSubmatch(id); m != nil {
			f.done[m[1]] = true
		}
	}
}

// NextPiLive is PiLiveFollow.next: the items parse gives for the message
// being written when its file moved; nil otherwise.
func NextPiLive[T any](f *PiLiveFollow, parse func(message *jsonx.Object) []T) []T {
	f.mu.Lock()
	stamp, ok := piLiveFollowStamp(f.sessionID, f.home)
	if !ok || (f.hasSeen && stamp == f.seen) {
		f.mu.Unlock()
		return nil
	}
	f.seen, f.hasSeen = stamp, true
	live := ReadPiLive(f.sessionID, f.home)
	if live == nil {
		f.mu.Unlock()
		return nil
	}
	ts := jsonx.FormatNumber(live.Message.Val("timestamp").(float64))
	if f.done[ts] {
		f.mu.Unlock()
		return nil
	}
	if !f.checked[ts] {
		f.checked[ts] = true
		if tailHas(f.file, []string{`"timestamp":` + ts + `,`, `"timestamp":` + ts + `}`}) {
			f.done[ts] = true
			f.mu.Unlock()
			return nil
		}
	}
	f.mu.Unlock()
	items := parse(live.Message)
	if len(items) == 0 {
		return nil
	}
	return items
}
