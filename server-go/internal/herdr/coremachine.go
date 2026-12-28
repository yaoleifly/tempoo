package herdr

// G70 (PLAN.md): core-machine.ts, herdr-core's other machines as Alma reads
// them. hc lists the terminals of every machine it is connected to
// (`box/t7`), but an agent's session files are on that machine's disk and
// its processes in that machine's process list. The machine is read through
// hc instead: one `machine.exec` look at its Codex processes, its recent
// rollouts, its Claude session files, its pi/omp sessions and its agy
// processes every few seconds, and the transcript itself copied here a
// piece at a time, so the chat reads it as it reads a local one.
// testdata/coremachine-golden.jsonl, which electron/herdr/coremachine.
// golden.test.ts writes from core-machine.ts itself, holds this to Node's
// answers.

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/jsurl"
)

// RemoteAddress is remoteAddress: a terminal ID as a process on `machine`
// knows it (HC_TERMINAL_ID=t7), as this machine's hc addresses it.
func RemoteAddress(machine, id string) string {
	if strings.Contains(id, "/") {
		return id
	}
	return machine + "/" + id
}

// MachineResult is what a line run on a machine gave: its exit code (-1
// for none, a process killed) and what it wrote.
type MachineResult struct {
	Code   int
	Stdout []byte
}

// MachineExec runs a shell line on a machine.
type MachineExec func(machine, line string, timeoutS int) (MachineResult, error)

func machineShq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

const (
	// lookTTLMs is how long one look at a machine is reused.
	lookTTLMs = 5_000
	// lookDays: rollouts written within this many days are listed.
	lookDays = 7
	// piLookDays: pi/omp sessions written within this many days are listed;
	// `pi -c` takes up the last one, however old.
	piLookDays = 30
	// piStartSlackMs: a pi's session file is named for a moment a little
	// before its process is seen to start.
	piStartSlackMs = 2_000
	// piBootMs: how long after it starts a session file pi begins is still
	// its first.
	piBootMs = 30_000
	// pathTTLMs: how long a found transcript path is trusted before looking
	// for a newer one (a resumed Codex goes on in a new file).
	pathTTLMs = 60_000
	// copyChunk is how much of a transcript one copy takes.
	copyChunk = 4 * 1024 * 1024
	// syncMs is how often a transcript is copied again at most.
	syncMs = 800
)

func isJSInt(f float64) bool { return !math.IsInf(f, 0) && !math.IsNaN(f) && f == math.Trunc(f) }

func lookPids(pids []float64) []string {
	var out []string
	for _, p := range pids {
		if isJSInt(p) && p > 0 {
			out = append(out, jsonx.FormatNumber(p))
		}
	}
	return out
}

// LookScript is lookScript: the look at a machine, as one POSIX sh script.
// Every line it prints starts with what it is:
//
//	now <epoch s> / home <dir>
//	P <pid> <etime> <command line and environment>   a Codex process
//	L <lsof -Fpn line>                                what Codex processes have open
//	F <mtime s> <size> <path>                         a recent rollout
//	C\t<pid>\t<config dir>\t<sessions/<pid>.json>     a Claude's session file
//	real <dir> / tmp <dir>                            home's and the temp folder's real paths
//	E <pid> <etime>                                   how long a pi/omp process has run
//	I\t<pid>\t<pi-sessions/<pid>.json>                a pi process's alma-live.ts session file
//	S <mtime s> <size> <path>                         a recent pi/omp session file
//	A <pid> <command line and environment>            an agy process
//	K <pid> <mtime s> <path>                          a presence lock an agy process holds
//	G <mtime s> <size> <path>                         a recent Grok Build session's chat
func LookScript(claudePids, piPids []float64, agy bool) string {
	return LookScriptWithGrok(claudePids, piPids, agy, false)
}

// LookScriptWithGrok is LookScript, optionally also listing recent Grok Build session files.
func LookScriptWithGrok(claudePids, piPids []float64, agy, grok bool) string {
	claude := strings.Join(lookPids(claudePids), " ")
	piList := lookPids(piPids)
	pi := strings.Join(piList, ",")
	piSpace := strings.Join(piList, " ")
	var b strings.Builder
	b.WriteString("export LC_ALL=C\necho \"now $(date +%s)\"\necho \"home $HOME\"\nos=$(uname)\n")
	if pi != "" {
		days := strconv.Itoa(piLookDays)
		b.WriteString(`echo "real $(cd "$HOME" 2>/dev/null && pwd -P)"
echo "tmp $(cd "${TMPDIR:-/tmp}" 2>/dev/null && pwd -P)"
ps -o pid=,etime= -p ` + pi + ` 2>/dev/null | sed 's/^ */E /'
for p in ` + piSpace + `; do
  f="$HOME/.cache/alma/pi-sessions/$p.json"
  [ -r "$f" ] && printf 'I\t%s\t%s\n' "$p" "$(tr '\r\n' '  ' < "$f" 2>/dev/null)"
done
for d in "$HOME/.pi/agent/sessions" "$HOME/.omp/agent/sessions"; do
  [ -d "$d" ] || continue
  if [ "$os" = Darwin ]; then
    find "$d" -name '*.jsonl' -mtime -` + days + ` -exec stat -f 'S %m %z %N' {} + 2>/dev/null
  else
    find "$d" -name '*.jsonl' -mtime -` + days + ` -exec stat -c 'S %Y %s %n' {} + 2>/dev/null
  fi
done
`)
	} else if grok {
		b.WriteString(`echo "real $(cd "$HOME" 2>/dev/null && pwd -P)"
echo "tmp $(cd "${TMPDIR:-/tmp}" 2>/dev/null && pwd -P)"
`)
	}
	if grok {
		days := strconv.Itoa(piLookDays)
		b.WriteString(`gd="${GROK_HOME:-$HOME/.grok}/sessions"
if [ -d "$gd" ]; then
  if [ "$os" = Darwin ]; then
    find "$gd" -name 'chat_history.jsonl' -mtime -` + days + ` -exec stat -f 'G %m %z %N' {} + 2>/dev/null
  else
    find "$gd" -name 'chat_history.jsonl' -mtime -` + days + ` -exec stat -c 'G %Y %s %n' {} + 2>/dev/null
  fi
fi
gt="${GROK_HOME:-$HOME/.grok}/agent-host/projects"
if [ -d "$gt" ]; then
  if [ "$os" = Darwin ]; then
    find "$gt" -path '*/agent-transcripts/*/*.jsonl' ! -path '*/subagents/*' -mtime -` + days + ` -exec stat -f 'G %m %z %N' {} + 2>/dev/null
  else
    find "$gt" -path '*/agent-transcripts/*/*.jsonl' ! -path '*/subagents/*' -mtime -` + days + ` -exec stat -c 'G %Y %s %n' {} + 2>/dev/null
  fi
fi
`)
	}
	if agy {
		b.WriteString(`apids=$(pgrep -f '` + herdrtranscript.AgyCommand + `' 2>/dev/null | tr '\n' ' ')
if [ "$os" = Darwin ]; then
  set -- "$HOME"/.gemini/*/presence/*.lock
  [ -e "$1" ] && apids="$apids $(lsof -t -- "$@" 2>/dev/null | tr '\n' ' ')"
fi
for p in $(echo $apids | tr ' ' '\n' | sort -u); do
  if [ "$os" = Darwin ]; then
    echo "A $p $(ps -ww -E -o command= -p "$p" 2>/dev/null | tr '\n' ' ')"
    lsof -a -p "$p" -Fn 2>/dev/null | grep '^n.*/presence/[^/]*\.lock$' | cut -c2- | while IFS= read -r f; do echo "K $p $(stat -f %m "$f" 2>/dev/null) $f"; done
  else
    echo "A $p $(tr '\0\n' '  ' < /proc/$p/environ 2>/dev/null)"
    for f in /proc/$p/fd/*; do
      t=$(readlink "$f" 2>/dev/null) || continue
      case "$t" in */presence/*.lock) echo "K $p $(stat -c %Y "$t" 2>/dev/null) $t" ;; esac
    done
  fi
done
`)
	}
	days := strconv.Itoa(lookDays)
	b.WriteString(`pids=$(pgrep codex 2>/dev/null | tr '\n' ' ')
if [ -n "$pids" ]; then
  if [ "$os" = Darwin ]; then
    csv=$(echo $pids | tr ' ' ',')
    ps -ww -E -o pid=,etime=,command= -p "$csv" 2>/dev/null | sed 's/^/P /'
    lsof -a -p "$csv" -d 0-999 -Fpn 2>/dev/null | sed 's/^/L /'
  else
    for p in $pids; do
      e=$(ps -o etime= -p "$p" 2>/dev/null | tr -d ' ')
      [ -n "$e" ] || continue
      c=$( (tr '\0\n' '  ' < /proc/$p/cmdline; tr '\0\n' '  ' < /proc/$p/environ) 2>/dev/null)
      echo "P $p $e $c"
      echo "L p$p"
      for f in /proc/$p/fd/*; do
        t=$(readlink "$f" 2>/dev/null) || continue
        case "$t" in */sessions/*/rollout-*.jsonl) echo "L n$t" ;; esac
      done
    done
  fi
fi
d="$HOME/.codex/sessions"
if [ -d "$d" ]; then
  if [ "$os" = Darwin ]; then
    find "$d" -name 'rollout-*.jsonl' -mtime -` + days + ` -exec stat -f 'F %m %z %N' {} + 2>/dev/null
  else
    find "$d" -name 'rollout-*.jsonl' -mtime -` + days + ` -exec stat -c 'F %Y %s %n' {} + 2>/dev/null
  fi
fi
for p in ` + claude + `; do
  for c in "${CLAUDE_CONFIG_DIR:-}" "$HOME/.claude"; do
    if [ -n "$c" ] && [ -f "$c/sessions/$p.json" ]; then
      printf 'C\t%s\t%s\t' "$p" "$c"; tr '\n\t' '  ' < "$c/sessions/$p.json"; echo
      break
    fi
  done
done
`)
	return b.String()
}

// ordMap is a JS Map: insertion order, a key set again keeps its place,
// NaN one key.
type ordMap[K comparable, V any] struct {
	keys []K
	vals []V
	at   map[K]int
	nan  int
}

func newOrdMap[K comparable, V any]() *ordMap[K, V] {
	return &ordMap[K, V]{at: map[K]int{}, nan: -1}
}

func (m *ordMap[K, V]) index(k K) int {
	if k != k {
		return m.nan
	}
	if i, ok := m.at[k]; ok {
		return i
	}
	return -1
}

func (m *ordMap[K, V]) Get(k K) (V, bool) {
	var zero V
	if m == nil {
		return zero, false
	}
	if i := m.index(k); i >= 0 {
		return m.vals[i], true
	}
	return zero, false
}

func (m *ordMap[K, V]) Set(k K, v V) {
	if i := m.index(k); i >= 0 {
		m.vals[i] = v
		return
	}
	if k != k {
		m.nan = len(m.keys)
	} else {
		m.at[k] = len(m.keys)
	}
	m.keys = append(m.keys, k)
	m.vals = append(m.vals, v)
}

// Len is its size.
func (m *ordMap[K, V]) Len() int {
	if m == nil {
		return 0
	}
	return len(m.keys)
}

// Keys is its keys in order.
func (m *ordMap[K, V]) Keys() []K {
	if m == nil {
		return nil
	}
	return m.keys
}

// Each calls fn for each entry in order.
func (m *ordMap[K, V]) Each(fn func(K, V)) {
	if m == nil {
		return
	}
	for i, k := range m.keys {
		fn(k, m.vals[i])
	}
}

// FileStat is a listed file's mtime (ms) and size.
type FileStat struct {
	MtimeMs float64
	Size    float64
}

// ClaudeRemoteSession is a Claude's session file on the machine; Cwd ""
// stands for null.
type ClaudeRemoteSession struct {
	ID, Cwd, Dir string
	HasCwd       bool
}

// PiRemoteSession is what alma-live.ts reported for a pi process; TerminalID
// "" stands for null.
type PiRemoteSession struct {
	ID, TerminalID string
	At             float64
}

// AgyRemote is the conversation an agy process has open and the app data
// folder it is in.
type AgyRemote struct{ ID, Root string }

// MachineLook is MachineLook: what one look at a machine saw.
type MachineLook struct {
	// Skew is its clock minus this one's, in ms.
	Skew  float64
	Home  string
	Codex []herdrtranscript.CodexProcess
	Files *ordMap[string, FileStat]
	// Claude is each Claude process's session file, by pid.
	Claude *ordMap[float64, ClaudeRemoteSession]
	// RealHome and Tmp are home's and the temp folder's real paths; ""
	// when not asked.
	RealHome, Tmp string
	// PiStarts is when each pi/omp process asked about started, on the
	// machine's clock.
	PiStarts *ordMap[float64, float64]
	// PiSessions is each pi process's session reported by alma-live.ts.
	PiSessions *ordMap[float64, PiRemoteSession]
	// PiFiles is the pi/omp session files, on the machine's clock.
	PiFiles *ordMap[string, FileStat]
	// Agy is each terminal (this hc's address) an agy process runs in →
	// the conversation it has open.
	Agy *ordMap[string, AgyRemote]
	// AgyPanes is the terminals an agy process was found in, with a
	// conversation open or not yet.
	AgyPanes []string
	// GrokFiles is recent Grok Build chat_history.jsonl files, on the machine's clock.
	GrokFiles *ordMap[string, FileStat]
}

// JS regex pieces: `.` stops at line terminators (jsDot), `\s` is
// Unicode space (jsSpace).
const (
	jsSp   = `[` + jsSpace + `]`
	jsNoSp = `[^` + jsSpace + `]`
)

var (
	reEtime     = lazyre.New(`^(?:(\d+)-)?(?:(\d+):)?(\d+):(\d+)$`)
	reLookE     = lazyre.New(`^E (\d+)` + jsSp + `+(` + jsNoSp + `+)`)
	reLookS     = lazyre.New(`^S (\d+) (\d+) (` + jsDot + `+)$`)
	reLookA     = lazyre.New(`^A (\d+) ?(` + jsDot + `*)$`)
	reLookTerm  = lazyre.New(`(?:^|` + jsSp + `)HC_TERMINAL_ID=(` + jsNoSp + `+)`)
	reLookK     = lazyre.New(`^K (\d+) (\d*) (` + jsDot + `+)$`)
	reLookP     = lazyre.New(`^P` + jsSp + `+(\d+)` + jsSp + `+(` + jsNoSp + `+)` + jsSp + `(` + jsDot + `*)$`)
	reLookF     = lazyre.New(`^F (\d+) (\d+) (` + jsDot + `+)$`)
	reLookG     = lazyre.New(`^G (\d+) (\d+) (` + jsDot + `+)$`)
	reGrokUUID  = lazyre.New(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	reClaudeSID = lazyre.New(`^[\w-]{8,}$`)
)

// etimeMs is `ps -o etime=`'s `[[dd-]hh:]mm:ss`, in ms; ok false when it
// isn't that.
func etimeMs(raw string) (float64, bool) {
	m := reEtime.FindStringSubmatch(jsonx.TrimJS(raw))
	if m == nil {
		return 0, false
	}
	n := func(s string) float64 {
		if s == "" {
			return 0
		}
		return jsonx.StringToNumber(s)
	}
	d, h, mi, s := n(m[1]), n(m[2]), n(m[3]), n(m[4])
	return (((d*24+h)*60+mi)*60 + s) * 1000, true
}

// posixBase is path.posix.basename.
func posixBase(p string) string {
	end := len(p)
	for end > 0 && p[end-1] == '/' {
		end--
	}
	if end == 0 {
		return ""
	}
	p = p[:end]
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

// posixDir is path.posix.dirname.
func posixDir(p string) string {
	if p == "" {
		return "."
	}
	abs := p[0] == '/'
	end := -1
	matched := true
	for i := len(p) - 1; i >= 1; i-- {
		if p[i] == '/' {
			if !matched {
				end = i
				break
			}
		} else {
			matched = false
		}
	}
	if end == -1 {
		if abs {
			return "/"
		}
		return "."
	}
	if abs && end == 1 {
		return "//"
	}
	return p[:end]
}

// posixJoin is path.posix.join.
func posixJoin(parts ...string) string {
	var keep []string
	for _, p := range parts {
		if p != "" {
			keep = append(keep, p)
		}
	}
	joined := strings.Join(keep, "/")
	if joined == "" {
		return "."
	}
	c := path.Clean(joined)
	if strings.HasSuffix(joined, "/") && c != "/" {
		c += "/"
	}
	return c
}

// ParseLook is parseLook: what LookScript printed on `machine`, read at
// localNow. A Codex process's start is its machine's clock minus how long
// it has run, and its pane is this hc's address for it. isSide says whether
// a rollout is a side thread once its first line is known.
func ParseLook(text, machine string, localNow float64, isSide func(file string) bool) *MachineLook {
	if isSide == nil {
		isSide = func(string) bool { return false }
	}
	remoteNow := localNow
	home := ""
	type proc struct {
		pid     string
		age     float64
		command string
	}
	var procs []proc
	var lsof []string
	files := newOrdMap[string, FileStat]()
	claude := newOrdMap[float64, ClaudeRemoteSession]()
	realHome, tmp := "", ""
	piAges := newOrdMap[float64, float64]()
	piSessions := newOrdMap[float64, PiRemoteSession]()
	piFiles := newOrdMap[string, FileStat]()
	agyPids := newOrdMap[string, string]()
	type lock struct {
		pid  string
		at   float64
		file string
	}
	grokFiles := newOrdMap[string, FileStat]()
	var agyLocks []lock
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "real "):
			realHome = line[5:]
		case strings.HasPrefix(line, "tmp "):
			tmp = line[4:]
		case strings.HasPrefix(line, "E "):
			if m := reLookE.FindStringSubmatch(line); m != nil {
				if age, ok := etimeMs(m[2]); ok {
					piAges.Set(jsonx.StringToNumber(m[1]), age)
				}
			}
		case strings.HasPrefix(line, "S "):
			if m := reLookS.FindStringSubmatch(line); m != nil {
				piFiles.Set(m[3], FileStat{MtimeMs: jsonx.StringToNumber(m[1]) * 1000, Size: jsonx.StringToNumber(m[2])})
			}
		case strings.HasPrefix(line, "G "):
			if m := reLookG.FindStringSubmatch(line); m != nil {
				grokFiles.Set(m[3], FileStat{MtimeMs: jsonx.StringToNumber(m[1]) * 1000, Size: jsonx.StringToNumber(m[2])})
			}
		case strings.HasPrefix(line, "A "):
			if m := reLookA.FindStringSubmatch(line); m != nil {
				if t := reLookTerm.FindStringSubmatch(m[2]); t != nil {
					agyPids.Set(m[1], RemoteAddress(machine, t[1]))
				}
			}
		case strings.HasPrefix(line, "K "):
			if m := reLookK.FindStringSubmatch(line); m != nil {
				at := 0.0
				if m[2] != "" {
					at = jsonx.StringToNumber(m[2])
				}
				agyLocks = append(agyLocks, lock{m[1], at, m[3]})
			}
		case strings.HasPrefix(line, "now "):
			s := jsonx.StringToNumber(line[4:])
			if !math.IsInf(s, 0) && !math.IsNaN(s) && s > 0 {
				remoteNow = s * 1000
			}
		case strings.HasPrefix(line, "home "):
			home = line[5:]
		case strings.HasPrefix(line, "P "):
			if m := reLookP.FindStringSubmatch(line); m != nil {
				if age, ok := etimeMs(m[2]); ok {
					procs = append(procs, proc{m[1], age, m[3]})
				}
			}
		case strings.HasPrefix(line, "L "):
			lsof = append(lsof, line[2:])
		case strings.HasPrefix(line, "F "):
			if m := reLookF.FindStringSubmatch(line); m != nil {
				files.Set(m[3], FileStat{MtimeMs: jsonx.StringToNumber(m[1]) * 1000, Size: jsonx.StringToNumber(m[2])})
			}
		case strings.HasPrefix(line, "I\t"):
			if first := indexFrom(line, '\t', 2); first > 2 {
				pid := jsonx.StringToNumber(line[2:first])
				if s := herdrtranscript.ParsePiPidSession(line[first+1:], pid, remoteNow); s != nil {
					piSessions.Set(pid, PiRemoteSession{ID: s.SessionID, TerminalID: s.TerminalID, At: s.At})
				}
			}
		case strings.HasPrefix(line, "C\t"):
			parts := strings.Split(line, "\t")
			if len(parts) < 4 {
				continue // JSON.parse(undefined) throws
			}
			v, err := jsonx.Parse([]byte(parts[3]))
			if err != nil {
				continue
			}
			j, _ := v.(*jsonx.Object)
			if j == nil {
				continue // null throws; any other value has no sessionId
			}
			sid, ok := j.Val("sessionId").(string)
			if !ok || !reClaudeSID.MatchString(sid) {
				continue
			}
			s := ClaudeRemoteSession{ID: sid, Dir: parts[2]}
			if cwd, ok := j.Val("cwd").(string); ok {
				s.Cwd, s.HasCwd = cwd, true
			}
			claude.Set(jsonx.StringToNumber(parts[1]), s)
		}
	}
	// lsof names an open file by its real path, the listing by $HOME's: a
	// home through a symlink (/tmp on macOS, a moved /home) gave a rollout
	// under two names, and the open one matched nothing listed. A rollout's
	// name carries its thread's id, so the listed file of that name is it.
	listed := map[string]string{}
	for _, file := range files.Keys() {
		listed[posixBase(file)] = file
	}
	named := make([]string, len(lsof))
	for i, l := range lsof {
		named[i] = l
		if !strings.HasPrefix(l, "n") {
			continue
		}
		file := l[1:]
		if _, ok := files.Get(file); ok {
			continue
		}
		if f, ok := listed[posixBase(file)]; ok {
			named[i] = "n" + f
		}
	}
	rollouts := herdrtranscript.ParseLsofRollouts(strings.Join(named, "\n"), isSide)
	var codex []herdrtranscript.CodexProcess
	for _, p := range procs {
		parsed, ok := herdrtranscript.ParseCodexCommand(p.command)
		if !ok {
			continue
		}
		parsed.PaneID = RemoteAddress(machine, parsed.PaneID)
		parsed.Started = remoteNow - p.age
		if r := rollouts[p.pid]; r != "" {
			parsed.Rollout = r
		}
		codex = append(codex, parsed)
	}
	piStarts := newOrdMap[float64, float64]()
	piAges.Each(func(pid, age float64) { piStarts.Set(pid, remoteNow-age) })
	// An agy holding several locks (it moved on without letting the first
	// go) is in the one written last.
	type held struct {
		AgyRemote
		at float64
	}
	agy := newOrdMap[string, held]()
	for _, l := range agyLocks {
		address, ok := agyPids.Get(l.pid)
		id := herdrtranscript.PresenceConversation(l.file)
		if !ok || address == "" || id == "" {
			continue
		}
		had, has := agy.Get(address)
		if !has || l.at > had.at {
			agy.Set(address, held{AgyRemote{id, posixDir(posixDir(l.file))}, l.at})
		}
	}
	look := &MachineLook{
		Skew:       remoteNow - localNow,
		Home:       home,
		Codex:      codex,
		Files:      files,
		Claude:     claude,
		RealHome:   realHome,
		Tmp:        tmp,
		PiStarts:   piStarts,
		PiSessions: piSessions,
		PiFiles:    piFiles,
		Agy:        newOrdMap[string, AgyRemote](),
		GrokFiles:  grokFiles,
	}
	agy.Each(func(a string, h held) { look.Agy.Set(a, h.AgyRemote) })
	seen := map[string]bool{}
	agyPids.Each(func(_ string, a string) {
		if !seen[a] {
			seen[a] = true
			look.AgyPanes = append(look.AgyPanes, a)
		}
	})
	return look
}

func indexFrom(s string, c byte, from int) int {
	if from > len(s) {
		return -1
	}
	if i := strings.IndexByte(s[from:], c); i >= 0 {
		return from + i
	}
	return -1
}

// LookFiles is lookFiles: the listing a look gives, as a folder tree for
// CodexSessionFinder.
func LookFiles(look func() *MachineLook, meta func(file string) (*herdrtranscript.Rollout, bool)) *herdrtranscript.RolloutFiles {
	return &herdrtranscript.RolloutFiles{
		Join: posixJoin,
		List: func(dir string) []string {
			prefix := dir
			if !strings.HasSuffix(dir, "/") {
				prefix += "/"
			}
			var out []string
			seen := map[string]bool{}
			if l := look(); l != nil {
				for _, file := range l.Files.Keys() {
					if strings.HasPrefix(file, prefix) {
						name := strings.SplitN(file[len(prefix):], "/", 2)[0]
						if !seen[name] {
							seen[name] = true
							out = append(out, name)
						}
					}
				}
			}
			return out
		},
		Stat: func(file string) (herdrtranscript.RolloutStat, bool) {
			l := look()
			if l == nil {
				return herdrtranscript.RolloutStat{}, false
			}
			s, ok := l.Files.Get(file)
			return herdrtranscript.RolloutStat{MtimeMs: s.MtimeMs, Size: int64(s.Size)}, ok
		},
		Meta: meta,
	}
}

// SyncCopy is syncCopy: copies a growing text file from a machine to a
// local one, whole lines only, from where the copy ends. A file shorter
// than its copy was replaced: it is copied again from the top.
func SyncCopy(exec MachineExec, machine, remote, local string) error {
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		return err
	}
	for round := 0; round < 16; round++ {
		have := int64(0)
		if st, err := os.Stat(local); err == nil {
			have = st.Size()
		}
		line := fmt.Sprintf(`f=%s; s=$(wc -c < "$f") || exit 3; echo $s; tail -c +%d "$f" | head -c %d`, machineShq(remote), have+1, copyChunk)
		r, err := exec(machine, line, 30)
		if err != nil {
			return err
		}
		if r.Code != 0 {
			code := "null"
			if r.Code >= 0 {
				code = strconv.Itoa(r.Code)
			}
			return fmt.Errorf("copy of %s failed (%s)", remote, code)
		}
		nl := bytes.IndexByte(r.Stdout, '\n')
		head := r.Stdout
		if nl >= 0 {
			head = r.Stdout[:nl]
		} else if len(head) > 0 {
			head = head[:len(head)-1] // subarray(0, -1)
		}
		size := jsonx.StringToNumber(jsonx.DecodeUTF8(head))
		if nl < 0 || math.IsNaN(size) || math.IsInf(size, 0) {
			return fmt.Errorf("copy of %s: no size", remote)
		}
		if size < float64(have) {
			if err := os.WriteFile(local, nil, 0o644); err != nil {
				return err
			}
			continue
		}
		data := r.Stdout[nl+1:]
		end := bytes.LastIndexByte(data, '\n')
		if end >= 0 {
			f, err := os.OpenFile(local, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			if err != nil {
				return err
			}
			_, err = f.Write(data[:end+1])
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		} else if have == 0 {
			if err := os.WriteFile(local, nil, 0o644); err != nil {
				return err
			}
		}
		// Caught up, or the rest is a line still being written.
		if len(data) < copyChunk || end < 0 {
			return nil
		}
	}
	return nil
}

// MirrorPath is mirrorPath: where a remote transcript is copied to.
func MirrorPath(dir, machine, remote string) string {
	sum := sha1.Sum([]byte(remote))
	hash := hex.EncodeToString(sum[:])[:12]
	var safe strings.Builder
	for _, r := range machine {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '.', r == '-':
			safe.WriteRune(r)
		case r > 0xFFFF:
			safe.WriteString("__") // two UTF-16 code units
		default:
			safe.WriteByte('_')
		}
	}
	return filepath.Join(dir, safe.String(), hash+"-"+posixBase(remote))
}

// RemotePiPane is RemotePiPane: a pane on the machine that runs pi or omp,
// as the snapshot has it. "" stands for null; Pid 0 for none.
type RemotePiPane struct {
	PaneID string
	Agent  string
	Cwd    string
	Pid    float64
	Argv   []string
	// Session is agent_session?.value.
	Session string
	// Launched is the session Alma started this pi on (a sleeping chat
	// woken), which its command line no longer says.
	Launched string
	// Ext is the session alma-live.ts reported for this foreground pid.
	Ext string
}

// PiFound is one of PiFind's answers: `<agent>:id:<id>`, or "" to take a
// label that no longer holds off; By is the label's `alma.session.by`.
type PiFound struct{ PaneID, Value, By string }

type inflight struct {
	done chan struct{}
}

type syncState struct {
	at  float64
	run *inflight
}

type pathEntry struct {
	file string
	at   float64
}

type metaEntry struct {
	r *herdrtranscript.Rollout
}

// RemoteMachine is RemoteMachine: one machine hc is connected to.
type RemoteMachine struct {
	Name      string
	exec      MachineExec
	mirrorDir string
	now       func() float64

	mu       sync.Mutex
	look     *MachineLook
	lookedAt float64
	looking  *inflight
	// unreadable: the last look failed; hc can't run a program there
	// (Windows, or an hc too old).
	unreadable bool
	metas      *ordMap[string, metaEntry]
	metaAsked  *ordMap[string, bool]
	paths      map[string]pathEntry
	syncs      map[string]*syncState
	piSeen     *ordMap[string, float64]
	piWatch    float64
	piWatchSet bool

	// Codex finds the thread each of the machine's Codex panes is in.
	Codex *herdrtranscript.CodexSessionFinder
}

// NewRemoteMachine is new RemoteMachine(name, exec, mirrorDir, now); nil
// now is the clock, nil zone local time (Codex's day folders).
func NewRemoteMachine(name string, exec MachineExec, mirrorDir string, now func() float64, zone *time.Location) *RemoteMachine {
	if now == nil {
		now = func() float64 { return float64(time.Now().UnixMilli()) }
	}
	r := &RemoteMachine{
		Name: name, exec: exec, mirrorDir: mirrorDir, now: now,
		metas:     newOrdMap[string, metaEntry](),
		metaAsked: newOrdMap[string, bool](),
		paths:     map[string]pathEntry{},
		syncs:     map[string]*syncState{},
		piSeen:    newOrdMap[string, float64](),
	}
	files := LookFiles(r.currentLook, func(file string) (*herdrtranscript.Rollout, bool) {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.metaLocked(file)
	})
	// The finder joins its home in: the machine's, once known.
	files.Join = func(parts ...string) string {
		if len(parts) > 0 && parts[0] == "" {
			home := "/"
			if l := r.currentLook(); l != nil && l.Home != "" {
				home = l.Home
			}
			return posixJoin(append([]string{home}, parts[1:]...)...)
		}
		return posixJoin(parts...)
	}
	r.Codex = herdrtranscript.NewCodexSessionFinder(herdrtranscript.CodexSessionFinderDeps{
		Home: "/",
		Now: func() float64 {
			skew := 0.0
			if l := r.currentLook(); l != nil {
				skew = l.Skew
			}
			return r.now() + skew
		},
		Processes: func() ([]herdrtranscript.CodexProcess, error) {
			if l := r.currentLook(); l != nil {
				return l.Codex, nil
			}
			return nil, nil
		},
		Threads: func() ([]herdrtranscript.CodexThread, error) { return nil, nil },
		Files:   files,
		Homes:   func() []string { return []string{files.Join("", ".codex")} },
		Zone:    zone,
	})
	return r
}

func (r *RemoteMachine) currentLook() *MachineLook {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.look
}

// Home is the machine's home folder; "" until known.
func (r *RemoteMachine) Home() string {
	if l := r.currentLook(); l != nil {
		return l.Home
	}
	return ""
}

// CodexFind is machine.codex.find(panes, undefined, undefined, held).
func (r *RemoteMachine) CodexFind(panes []herdrtranscript.CodexPane, held map[string]bool) []herdrtranscript.Named {
	return r.Codex.Find(panes, nil, nil, held)
}

// Looked says whether a look has been read.
func (r *RemoteMachine) Looked() bool { return r.currentLook() != nil }

// Unreadable says whether the last look failed.
func (r *RemoteMachine) Unreadable() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.unreadable
}

// ClaudeSession is the session file the Claude process pid wrote.
func (r *RemoteMachine) ClaudeSession(pid float64) (ClaudeRemoteSession, bool) {
	l := r.currentLook()
	if l == nil {
		return ClaudeRemoteSession{}, false
	}
	return l.Claude.Get(pid)
}

// GrokSession finds the newest Grok Build session written in cwd (at or after
// sinceLocal in local ms) on this remote machine.
func (r *RemoteMachine) GrokSession(cwd string, sinceLocal float64) string {
	l := r.currentLook()
	if l == nil || cwd == "" || l.GrokFiles == nil {
		return ""
	}
	since := 0.0
	if sinceLocal > 0 {
		since = sinceLocal + l.Skew
	}
	cwds := []string{cwd}
	addAlt := func(from, to string) {
		if from == "" || to == "" || from == to {
			return
		}
		from = strings.TrimRight(from, "/")
		to = strings.TrimRight(to, "/")
		if cwd == from {
			cwds = append(cwds, to)
		} else if strings.HasPrefix(cwd, from+"/") {
			cwds = append(cwds, to+cwd[len(from):])
		}
	}
	addAlt(l.Home, l.RealHome)
	addAlt(l.RealHome, l.Home)
	addAlt("/tmp", l.Tmp)
	addAlt(l.Tmp, "/tmp")
	addAlt("/var", "/private/var")
	addAlt("/private/var", "/var")
	bestID, bestT, found := "", 0.0, false
	l.GrokFiles.Each(func(file string, st FileStat) {
		sessDir := posixDir(file)
		id := posixBase(sessDir)
		if !reGrokUUID.MatchString(id) {
			return
		}
		project := posixDir(sessDir)
		var ranIn func(cwd string) bool
		if posixBase(project) == "agent-transcripts" {
			// The new place (herdrtranscript/groktranscripts.go).
			if posixBase(file) != id+".jsonl" {
				return
			}
			name := posixBase(posixDir(project))
			ranIn = func(cwd string) bool { return herdrtranscript.GrokProjectOf(name, cwd, false) }
		} else {
			dir, ok := jsurl.DecodeURIComponent(posixBase(project))
			if !ok || dir == "" {
				return
			}
			ranIn = func(cwd string) bool { return herdrtranscript.GrokSameDir(dir, cwd, false) }
		}
		if !slices.ContainsFunc(cwds, ranIn) {
			return
		}
		if st.MtimeMs >= since && (!found || st.MtimeMs > bestT) {
			bestID, bestT, found = id, st.MtimeMs, true
		}
	})
	return bestID
}

// PiSession is piSession: the session a remote pi process reported via
// alma-live.ts, checked against its terminal and its start; "" for none.
func (r *RemoteMachine) PiSession(pid float64, localTerminalID string) string {
	return piSessionIn(r.currentLook(), pid, localTerminalID)
}

func piSessionIn(l *MachineLook, pid float64, localTerminalID string) string {
	if l == nil {
		return ""
	}
	s, ok := l.PiSessions.Get(pid)
	if !ok {
		return ""
	}
	if localTerminalID != "" && s.TerminalID != "" && s.TerminalID != localTerminalID {
		return ""
	}
	if start, ok := l.PiStarts.Get(pid); ok && s.At < start-60_000 {
		return ""
	}
	return s.ID
}

// AgySession is the conversation the agy in a terminal (this hc's
// address) has open, from the last look; "" for none.
func (r *RemoteMachine) AgySession(address string) string {
	l := r.currentLook()
	if l == nil {
		return ""
	}
	a, _ := l.Agy.Get(address)
	return a.ID
}

func truthyNum(f float64) bool { return f != 0 && !math.IsNaN(f) }

// PiFind is piFind: the session each pi/omp pane on the machine is in,
// from that machine's session files, as `<agent>:id:<id>`; "" takes a
// label that no longer holds off. Only changes are given. pi names a
// session's file for the folder and the moment it began: a pi alone in its
// folder is in the session written to last since it started (any, for
// `pi -c`); with two in a folder, each in one begun as it started, or
// later and not as the other did. heldBy(kind, id) is the terminal that
// holds a session, ok false for none.
func (r *RemoteMachine) PiFind(panes []RemotePiPane, heldBy func(kind, id string) (string, bool)) []PiFound {
	if heldBy == nil {
		heldBy = func(string, string) (string, bool) { return "", false }
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	look := r.look
	var mine []*RemotePiPane
	for i := range panes {
		if herdrtranscript.IsPiAgent(panes[i].Agent) && panes[i].Cwd != "" {
			mine = append(mine, &panes[i])
		}
	}
	stillSeen := newOrdMap[string, float64]()
	r.piSeen.Each(func(id string, at float64) {
		for _, p := range mine {
			if p.PaneID == id {
				stillSeen.Set(id, at)
				return
			}
		}
	})
	r.piSeen = stillSeen
	if look == nil || len(mine) == 0 {
		return []PiFound{}
	}
	now := r.now() + look.Skew
	if !r.piWatchSet {
		r.piWatch, r.piWatchSet = now, true
	}
	watched := r.piWatch - piStartSlackMs
	kindOf := func(p *RemotePiPane) string {
		if p.Agent == "omp" {
			return "omp"
		}
		return "pi"
	}
	dirOf := func(p *RemotePiPane) string {
		if kindOf(p) == "omp" {
			home := look.RealHome
			if home == "" {
				home = look.Home
			}
			tmp := look.Tmp
			if tmp == "" {
				tmp = "/tmp"
			}
			return posixJoin(look.Home, ".omp/agent/sessions", herdrtranscript.OmpSessionDirName(p.Cwd, home, tmp, false))
		}
		return posixJoin(look.Home, ".pi/agent/sessions", herdrtranscript.PiSessionDirName(p.Cwd))
	}
	type sfile struct {
		id        string
		at, mtime float64
	}
	filesIn := func(dir string) []sfile {
		var out []sfile
		look.PiFiles.Each(func(file string, s FileStat) {
			if posixDir(file) != dir {
				return
			}
			if f := herdrtranscript.PiSessionFileName(posixBase(file)); f != nil {
				out = append(out, sfile{f.ID, f.At, s.MtimeMs})
			}
		})
		return out
	}
	find := func(files []sfile, id string) *sfile {
		for i := range files {
			if files[i].id == id {
				return &files[i]
			}
		}
		return nil
	}
	startOf := func(p *RemotePiPane) (float64, bool) {
		if !truthyNum(p.Pid) {
			return 0, false
		}
		s, ok := look.PiStarts.Get(p.Pid)
		if !ok || !truthyNum(s) {
			return 0, false
		}
		return s, true
	}
	for _, p := range mine {
		if _, ok := r.piSeen.Get(p.PaneID); !ok {
			r.piSeen.Set(p.PaneID, now)
		}
	}
	out := []PiFound{}
	extByPane := newOrdMap[string, string]()
	for _, p := range mine {
		if !truthyNum(p.Pid) {
			continue
		}
		localID := p.PaneID
		if i := strings.IndexByte(localID, '/'); i >= 0 {
			localID = localID[i+1:]
		}
		ext := p.Ext
		if ext == "" {
			ext = piSessionIn(look, p.Pid, localID)
		}
		if ext == "" {
			continue
		}
		extByPane.Set(p.PaneID, ext)
		if p.Session != ext {
			out = append(out, PiFound{PaneID: p.PaneID, Value: kindOf(p) + ":id:" + ext, By: herdrtranscript.PiExtLabel(p.Pid)})
		}
	}
	claimed := map[string]bool{}
	for i := range panes {
		v, ok := extByPane.Get(panes[i].PaneID)
		if !ok {
			v = panes[i].Session
		}
		if v != "" {
			claimed[v] = true
		}
	}
	ownerOfFor := func(group []*RemotePiPane, at float64) *RemotePiPane {
		var owner *RemotePiPane
		ownerStart := 0.0
		for _, q := range group {
			s, ok := startOf(q)
			if ok && s-piStartSlackMs <= at && at <= s+piBootMs && (owner == nil || s > ownerStart) {
				owner, ownerStart = q, s
			}
		}
		return owner
	}
	sameGroup := func(p, q *RemotePiPane) bool { return q.Cwd == p.Cwd && kindOf(q) == kindOf(p) }
	// ranAt is whether pane q's pi was running when a session was begun at
	// at: from its process's start, or a minute before Alma saw one come up;
	// one there before Alma looked, its start not known, may have begun any.
	ranAt := func(q *RemotePiPane, at float64) bool {
		if s, ok := startOf(q); ok {
			return at >= s-piStartSlackMs
		}
		seen, _ := r.piSeen.Get(q.PaneID)
		return seen <= r.piWatch || at >= seen-60_000
	}
	// Pre-pass: yield guessed labels owned by another live pi pane's boot.
	stolen := map[string]bool{}
	for _, p := range mine {
		if _, ok := extByPane.Get(p.PaneID); ok {
			continue
		}
		had := p.Session
		pinned := p.Launched
		if pinned == "" {
			pinned = herdrtranscript.PiArgvResumeID(kindOf(p), p.Argv)
		}
		if had == "" || pinned == had {
			continue
		}
		var group []*RemotePiPane
		for _, q := range mine {
			if sameGroup(p, q) {
				group = append(group, q)
			}
		}
		if len(group) < 2 {
			continue
		}
		hadFile := find(filesIn(dirOf(p)), had)
		if hadFile == nil {
			continue
		}
		owner := ownerOfFor(group, hadFile.at)
		if owner == nil || owner == p {
			continue
		}
		if ownerExt, ok := extByPane.Get(owner.PaneID); ok && ownerExt != had {
			continue
		}
		myStart, ok := startOf(p)
		iCouldOwn := ok && myStart-piStartSlackMs <= hadFile.at && hadFile.at <= myStart+piBootMs
		if !iCouldOwn {
			stolen[p.PaneID] = true
			delete(claimed, had)
		}
	}
	newest := func(list []sfile) *sfile {
		var a *sfile
		for i := range list {
			if a == nil || list[i].mtime > a.mtime {
				a = &list[i]
			}
		}
		return a
	}
	for _, p := range mine {
		if _, ok := extByPane.Get(p.PaneID); ok {
			continue
		}
		files := filesIn(dirOf(p))
		originalHad := p.Session
		had := originalHad
		if stolen[p.PaneID] {
			had = ""
		}
		var others []*RemotePiPane
		for _, q := range mine {
			if q != p && sameGroup(p, q) {
				others = append(others, q)
			}
		}
		start, hasStart := startOf(p)
		var since float64
		if hasStart {
			since = start - piStartSlackMs
		} else {
			seen, _ := r.piSeen.Get(p.PaneID)
			since = seen - 60_000
		}
		resumes := herdrtranscript.PiResumes(p.Argv)
		// The pane whose pi started last before a session began, within its boot.
		group := append([]*RemotePiPane{p}, others...)
		var hadFile *sfile
		if had != "" {
			hadFile = find(files, had)
		}
		// A session no pi here began as it started may be this one's, but
		// not when another pi here was running then: it may be that one's
		// `/new`.
		ownsFile := func(f sfile) bool {
			if o := ownerOfFor(group, f.at); o != nil {
				return o == p
			}
			if f.id == had {
				return true
			}
			for _, q := range others {
				if ranAt(q, f.at) {
					return false
				}
			}
			return true
		}
		// A pi that has a session moves on only to one of its own: not one
		// another pane was in, though that pane has closed or its pi quit
		// (alone in the folder then, it took that talk as its `/new`), nor,
		// unless it began as this pi started, one not written to since
		// Alma has been watching (an earlier pi's, after a restart), nor
		// one begun before `had` itself was last written to.
		foreign := func(f sfile) bool {
			if had == "" || f.id == had {
				return false
			}
			if holder, ok := heldBy(kindOf(p), f.id); ok {
				return holder != p.PaneID
			}
			if hadFile != nil && f.at < hadFile.mtime-piStartSlackMs {
				return true
			}
			return ownerOfFor(group, f.at) != p && f.at < watched && f.mtime < watched
		}
		var free []sfile
		for _, f := range files {
			if f.id == had || (!claimed[f.id] && !foreign(f)) {
				free = append(free, f)
			}
		}
		// Started here (or with `--session` / `--resume <id>`) on a session,
		// it is in that one, written since or not, until it begins a later one (`/new`).
		pinned := p.Launched
		if pinned == "" {
			pinned = herdrtranscript.PiArgvResumeID(kindOf(p), p.Argv)
		}
		if pinned != "" && (had == "" || had == pinned) {
			from := math.Inf(-1)
			if f := find(files, pinned); f != nil {
				from = f.at
			}
			var later []sfile
			for _, f := range free {
				if f.at > from && f.at >= since && (len(others) == 0 || ownsFile(f)) {
					later = append(later, f)
				}
			}
			id := pinned
			if n := newest(later); n != nil {
				id = n.id
			}
			claimed[id] = true
			if id != originalHad {
				out = append(out, PiFound{PaneID: p.PaneID, Value: kindOf(p) + ":id:" + id})
			}
			continue
		}
		var fits []sfile
		for _, f := range free {
			if len(others) > 0 {
				if f.at >= since && ownsFile(f) {
					fits = append(fits, f)
				}
			} else if resumes || !hasStart || f.at >= since || f.mtime >= since {
				fits = append(fits, f)
			}
		}
		id := ""
		if pick := newest(fits); pick != nil {
			id = pick.id
		} else if hadFile != nil && (resumes || !hasStart || hadFile.mtime >= since || hadFile.at >= since) {
			id = had
		}
		if id != "" {
			claimed[id] = true
		}
		if id == originalHad {
			continue
		}
		v := ""
		if id != "" {
			v = kindOf(p) + ":id:" + id
		}
		out = append(out, PiFound{PaneID: p.PaneID, Value: v})
	}
	return out
}

// hasNowLine is /^now \d+/m.test: ^ follows any JS line terminator.
func hasNowLine(text string) bool {
	for _, seg := range splitJSLines(text) {
		if len(seg) > 4 && strings.HasPrefix(seg, "now ") && seg[4] >= '0' && seg[4] <= '9' {
			return true
		}
	}
	return false
}

// Refresh is refresh: looks at the machine again when the last look is a
// few seconds old. It waits for a look already under way.
func (r *RemoteMachine) Refresh(claudePids, piPids []float64, agy bool) {
	r.RefreshWithGrok(claudePids, piPids, agy, false)
}

// RefreshWithGrok is Refresh, optionally also scanning remote Grok Build sessions.
func (r *RemoteMachine) RefreshWithGrok(claudePids, piPids []float64, agy, grok bool) {
	r.mu.Lock()
	if f := r.looking; f != nil {
		r.mu.Unlock()
		<-f.done
		return
	}
	t := r.now()
	if t-r.lookedAt < lookTTLMs {
		r.mu.Unlock()
		return
	}
	r.lookedAt = t
	f := &inflight{done: make(chan struct{})}
	r.looking = f
	r.mu.Unlock()
	err := r.lookOnce(claudePids, piPids, agy, grok)
	r.mu.Lock()
	r.unreadable = err != nil
	r.looking = nil
	r.mu.Unlock()
	close(f.done)
}

func (r *RemoteMachine) lookOnce(claudePids, piPids []float64, agy, grok bool) error {
	res, err := r.exec(r.Name, LookScriptWithGrok(claudePids, piPids, agy, grok), 15)
	if err != nil {
		return err
	}
	text := jsonx.DecodeUTF8(res.Stdout)
	if !hasNowLine(text) {
		return errors.New("no answer")
	}
	r.mu.Lock()
	r.look = ParseLook(text, r.Name, r.now(), func(file string) bool {
		m, _ := r.metaLocked(file)
		return m != nil && m.Side
	})
	r.mu.Unlock()
	return r.readMetas()
}

// metaLocked is meta(file): the rollout's first line once read (nil when
// it can't be), pending while it is still to be asked for.
func (r *RemoteMachine) metaLocked(file string) (*herdrtranscript.Rollout, bool) {
	if m, ok := r.metas.Get(file); ok {
		return m.r, false
	}
	r.metaAsked.Set(file, true)
	return nil, true
}

var rolloutCollator = collate.New(language.Und)

// readMetas reads the first line of rollouts the finder asked about, and
// of those the Codex processes have open.
func (r *RemoteMachine) readMetas() error {
	r.mu.Lock()
	want := newOrdMap[string, bool]()
	for _, f := range r.metaAsked.Keys() {
		want.Set(f, true)
	}
	if r.look != nil {
		for _, p := range r.look.Codex {
			if p.Rollout != "" {
				want.Set(p.Rollout, true)
			}
		}
	}
	r.metaAsked = newOrdMap[string, bool]()
	var list []string
	for _, f := range want.Keys() {
		if _, ok := r.metas.Get(f); !ok {
			list = append(list, f)
		}
	}
	r.mu.Unlock()
	// Newest first: those are the ones a pane is waiting for.
	sort.SliceStable(list, func(i, j int) bool {
		return rolloutCollator.CompareString(posixBase(list[j]), posixBase(list[i])) < 0
	})
	if len(list) > 24 {
		list = list[:24]
	}
	got := 0
	for _, file := range list {
		res, err := r.exec(r.Name, "head -n 1 "+machineShq(file), 15)
		if err != nil {
			return nil // what was read is kept; the rest waits for the next look
		}
		text := jsonx.DecodeUTF8(res.Stdout)
		// Codex writes the first line in pieces: one not yet whole is asked for again.
		if res.Code != 0 || !strings.HasSuffix(text, "\n") {
			continue
		}
		m := herdrtranscript.ParseRolloutMeta(text[:len(text)-1])
		r.mu.Lock()
		r.metas.Set(file, metaEntry{m})
		r.mu.Unlock()
		got++
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.metas.Len() > 4_000 {
		r.metas = newOrdMap[string, metaEntry]()
	}
	// The processes' open rollouts were left out while their first lines were unknown.
	if got > 0 && r.look != nil {
		r.lookedAt = 0
	}
	return nil
}

var (
	reTranscriptID = lazyre.New(`^[0-9a-fA-F-]{1,80}$`)
)

// newestLine is /^N (.+)$/m's capture: ^ and $ at any JS line terminator.
func newestLine(text string) (string, bool) {
	for _, seg := range splitJSLines(text) {
		if strings.HasPrefix(seg, "N ") && len(seg) > 2 {
			return seg[2:], true
		}
	}
	return "", false
}

func splitJSLines(text string) []string {
	var out []string
	start := 0
	for i, c := range text {
		if jsLineTerminator(c) {
			out = append(out, text[start:i])
			start = i + len(string(c))
		}
	}
	return append(out, text[start:])
}

// TranscriptPath is transcriptPath: the path of an agent session's
// transcript on the machine; "" when it has none.
func (r *RemoteMachine) TranscriptPath(agent, sessionID, claudeDir string) (string, error) {
	if !reTranscriptID.MatchString(sessionID) {
		return "", nil
	}
	key := agent + ":" + sessionID
	r.mu.Lock()
	known, ok := r.paths[key]
	t := r.now()
	if ok && t-known.at < pathTTLMs && (known.file != "" || t-known.at < 10_000) {
		r.mu.Unlock()
		return known.file, nil
	}
	var roots []string
	if agent == "agy" && r.look != nil {
		seen := map[string]bool{}
		r.look.Agy.Each(func(_ string, a AgyRemote) {
			if !seen[a.Root] {
				seen[a.Root] = true
				roots = append(roots, machineShq(a.Root))
			}
		})
	}
	r.mu.Unlock()
	var line string
	switch agent {
	case "codex":
		line = `find "$HOME/.codex/sessions" -type f \( -name 'rollout-*-` + sessionID + `.jsonl' -o -name 'rollout-*-` + sessionID + `_*' -o -name 'rollout-*_` + sessionID + `.jsonl' \) 2>/dev/null`
	case "pi", "omp":
		// omp's sessions are pi's, under its own folder.
		line = `find "$HOME/.pi/agent/sessions" "$HOME/.omp/agent/sessions" -type f -name '*_` + sessionID + `.jsonl' 2>/dev/null`
	case "claude":
		var dirs []string
		if claudeDir != "" {
			dirs = append(dirs, machineShq(claudeDir))
		}
		dirs = append(dirs, `"${CLAUDE_CONFIG_DIR:-$HOME/.claude}"`, `"$HOME/.claude"`)
		line = `for c in ` + strings.Join(dirs, " ") + `; do ls "$c"/projects/*/` + sessionID + `.jsonl 2>/dev/null; done`
	case "agy":
		// In the app data folder its process holds the lock in, or any ~/.gemini/<name>.
		line = `for r in ` + strings.Join(roots, " ") + ` "$HOME"/.gemini/*; do ls "$r/brain/` + strings.ToLower(sessionID) + `/.system_generated/logs/transcript.jsonl" 2>/dev/null; done`
	case "grok":
		line = `for g in "${GROK_HOME:-}" "$HOME/.grok"; do [ -n "$g" ] && ls "$g"/sessions/*/` + sessionID + `/chat_history.jsonl "$g"/agent-host/projects/*/agent-transcripts/` + sessionID + `/` + sessionID + `.jsonl 2>/dev/null; done`
	default:
		return "", nil
	}
	// The one written last.
	res, err := r.exec(r.Name, `set -- $(`+line+`); [ $# -gt 0 ] && ls -t "$@" 2>/dev/null | head -n 1 | sed 's/^/N /'`, 20)
	if err != nil {
		return "", err
	}
	newest, _ := newestLine(jsonx.DecodeUTF8(res.Stdout))
	file := ""
	if newest != "" && strings.HasSuffix(newest, ".jsonl") && strings.Contains(strings.ToLower(newest), strings.ToLower(sessionID)) {
		file = newest
	}
	r.mu.Lock()
	r.paths[key] = pathEntry{file, r.now()}
	r.mu.Unlock()
	return file, nil
}

// Mirror is mirror: the local copy of a transcript on the machine, brought
// up to date (at most every syncMs); "" when the session has no file there.
func (r *RemoteMachine) Mirror(agent, sessionID, claudeDir string) (string, error) {
	remote, err := r.TranscriptPath(agent, sessionID, claudeDir)
	if err != nil || remote == "" {
		return "", err
	}
	if agent == "grok" {
		return r.mirrorGrok(sessionID, remote)
	}
	if agent == "agy" {
		return r.mirrorAgy(remote)
	}
	local := MirrorPath(r.mirrorDir, r.Name, remote)
	r.mu.Lock()
	s := r.syncs[local]
	if s == nil {
		s = &syncState{}
		r.syncs[local] = s
	}
	if s.run == nil && r.now()-s.at >= syncMs {
		s.at = r.now()
		f := &inflight{done: make(chan struct{})}
		s.run = f
		go func() {
			_ = SyncCopy(r.exec, r.Name, remote, local)
			r.mu.Lock()
			s.run = nil
			r.mu.Unlock()
			close(f.done)
		}()
	}
	run := s.run
	r.mu.Unlock()
	if run != nil {
		<-run.done
	}
	if _, err := os.Stat(local); err != nil {
		return "", nil
	}
	return local, nil
}

func (r *RemoteMachine) mirrorAgy(remoteTranscript string) (string, error) {
	remoteDir := posixDir(remoteTranscript)
	localDir := MirrorPath(r.mirrorDir, r.Name, remoteDir)
	localTranscript := filepath.Join(localDir, "transcript.jsonl")
	localFull := filepath.Join(localDir, "transcript_full.jsonl")
	remoteFull := posixJoin(remoteDir, "transcript_full.jsonl")
	r.mu.Lock()
	s := r.syncs[localTranscript]
	if s == nil {
		s = &syncState{}
		r.syncs[localTranscript] = s
	}
	if s.run == nil && r.now()-s.at >= syncMs {
		s.at = r.now()
		f := &inflight{done: make(chan struct{})}
		s.run = f
		go func() {
			// Sync transcript_full.jsonl first so a concurrent reader never sees
			// a newly mirrored compact step before its untruncated copy arrives.
			_ = SyncCopy(r.exec, r.Name, remoteFull, localFull)
			_ = SyncCopy(r.exec, r.Name, remoteTranscript, localTranscript)
			r.mu.Lock()
			s.run = nil
			r.mu.Unlock()
			close(f.done)
		}()
	}
	run := s.run
	r.mu.Unlock()
	if run != nil {
		<-run.done
	}
	if _, err := os.Stat(localTranscript); err != nil {
		return "", nil
	}
	return localTranscript, nil
}

func (r *RemoteMachine) mirrorGrok(sessionID, remoteChat string) (string, error) {
	remoteDir := posixDir(remoteChat)
	localDir := MirrorPath(r.mirrorDir, r.Name, remoteDir)
	localChat := filepath.Join(localDir, posixBase(remoteChat))
	localRewind := filepath.Join(localDir, "rewind_points.jsonl")
	remoteRewind := posixJoin(remoteDir, "rewind_points.jsonl")
	r.mu.Lock()
	s := r.syncs[localChat]
	if s == nil {
		s = &syncState{}
		r.syncs[localChat] = s
	}
	if s.run == nil && r.now()-s.at >= syncMs {
		s.at = r.now()
		f := &inflight{done: make(chan struct{})}
		s.run = f
		go func() {
			_ = SyncCopy(r.exec, r.Name, remoteChat, localChat)
			if posixBase(remoteChat) == "chat_history.jsonl" {
				_ = SyncCopy(r.exec, r.Name, remoteRewind, localRewind)
			}
			r.mu.Lock()
			s.run = nil
			r.mu.Unlock()
			close(f.done)
		}()
	}
	run := s.run
	r.mu.Unlock()
	if run != nil {
		<-run.done
	}
	if _, err := os.Stat(localChat); err != nil {
		return "", nil
	}
	converted, ok := herdrtranscript.GrokHistoryCopyDir(sessionID, localDir, filepath.Join(filepath.Dir(localDir), "grok-converted"))
	if !ok {
		return "", nil
	}
	return converted, nil
}
