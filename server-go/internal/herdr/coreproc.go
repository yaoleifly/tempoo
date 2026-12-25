package herdr

// G54 (PLAN.md): core-source.ts's rules about processes, keys and Herdr.app's
// layout that need no herdr-core: `ps` and Windows' process list read
// (ParsePs, ParseWindowsProcesses, WindowsArgv, ParseEtime), a Claude
// command line known (IsClaudeCommand, ClaudeArg), a shell known
// (IsShellTerminal), keys as bytes (RawKeys, AppCursorKeys) and same-named
// spaces folded (FoldSameNamed). testdata/coreproc-golden.jsonl, written by
// electron/herdr/coreproc.golden.test.ts from the TypeScript code, holds
// them to Node's answers.

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// jsSpace is JS's \s as a regexp class body.
const jsSpace = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

// ProcessInfo is core-source.ts ProcessInfo.
type ProcessInfo struct {
	PPID int
	// Start is when it started, in ms.
	Start   float64
	Command string
	// Argv is its words, where the command line quotes them (Windows).
	Argv []string
	// read: Command is known. Only Processes.At looks, for a list whose
	// command lines are read as they are wanted.
	read bool
}

// JSON is the info as Node's object.
func (p ProcessInfo) JSON() *jsonx.Object {
	o := jsonx.NewRecord(4)
	o.Set("ppid", float64(p.PPID))
	o.Set("start", p.Start)
	o.Set("command", p.Command)
	if p.Argv != nil {
		list := make([]any, len(p.Argv))
		for i, a := range p.Argv {
			list[i] = a
		}
		o.Set("argv", list)
	}
	return o
}

// Processes is a Map of processes by pid: first position, last value.
type Processes struct {
	Order []int
	By    map[int]ProcessInfo
	// command reads a process's command line (nil: By has them all).
	command func(pid int) string
}

// At is process pid with its command line, read now if the list came
// without it, and kept.
func (p *Processes) At(pid int) (ProcessInfo, bool) {
	info, ok := p.By[pid]
	if ok && p.command != nil && !info.read {
		info.Command, info.read = p.command(pid), true
		p.By[pid] = info
	}
	return info, ok
}

func (p *Processes) set(pid int, info ProcessInfo) {
	if p.By == nil {
		p.By = map[int]ProcessInfo{}
	}
	if _, ok := p.By[pid]; !ok {
		p.Order = append(p.Order, pid)
	}
	p.By[pid] = info
}

func num(s string) float64 {
	if s == "" {
		return 0
	}
	f, _ := strconv.ParseFloat(s, 64)
	return f
}

// ParseEtime is core-source.ts parseEtime: `ps -o etime=`'s
// `[[dd-]hh:]mm:ss` in ms; ok false when it isn't that.
func ParseEtime(raw string) (float64, bool) {
	s := jsonx.TrimJS(raw)
	d := ""
	if i := strings.IndexByte(s, '-'); i >= 0 {
		if d, s = s[:i], s[i+1:]; !allDigits(d) {
			return 0, false
		}
	}
	h, min, sec := "", "", ""
	i := strings.IndexByte(s, ':')
	if i < 0 {
		return 0, false
	}
	min, sec = s[:i], s[i+1:]
	if j := strings.IndexByte(sec, ':'); j >= 0 {
		if h, min, sec = min, sec[:j], sec[j+1:]; !allDigits(h) {
			return 0, false
		}
	}
	if !allDigits(min) || !allDigits(sec) {
		return 0, false
	}
	return (((num(d)*24+num(h))*60+num(min))*60 + num(sec)) * 1000, true
}

// allDigits is /^\d+$/.
func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

// psFields is /^\s*(\d+)\s+(\d+)\s+(\S+)\s+(.*)$/ (JS's \s, and . without
// line terminators) on one line of `ps -A`. By hand: the list is read again
// every few seconds, a machine has well over a thousand processes, and the
// regexp took 4 µs a line.
func psFields(line string) (pid, ppid, age, command string, ok bool) {
	word := func(from int) (string, int) {
		end := from
		for end < len(line) && !spaceAt(line, end) {
			end++
		}
		return line[from:end], end
	}
	at := skipSpaces(line, 0)
	pid, at = word(at)
	next := skipSpaces(line, at)
	if !allDigits(pid) || next == at {
		return "", "", "", "", false
	}
	ppid, at = word(next)
	if next = skipSpaces(line, at); !allDigits(ppid) || next == at {
		return "", "", "", "", false
	}
	age, at = word(next)
	if next = skipSpaces(line, at); age == "" || next == at {
		return "", "", "", "", false
	}
	command = line[next:]
	if strings.IndexByte(command, '\r') >= 0 || strings.IndexByte(command, '\n') >= 0 || strings.Contains(command, "\u2028") || strings.Contains(command, "\u2029") {
		return "", "", "", "", false
	}
	return pid, ppid, age, command, true
}

// spaceAt reports whether JS's \s matches at s[i].
func spaceAt(s string, i int) bool {
	c := s[i]
	if c < utf8.RuneSelf {
		return c == ' ' || (c >= '\t' && c <= '\r')
	}
	r, _ := utf8.DecodeRuneInString(s[i:])
	return jsonx.IsJSSpace(r)
}

// skipSpaces is where the run of JS spaces starting at s[i] ends.
func skipSpaces(s string, i int) int {
	for i < len(s) && spaceAt(s, i) {
		_, n := utf8.DecodeRuneInString(s[i:])
		i += n
	}
	return i
}

// ParsePs is core-source.ts parsePs: `ps -A`'s pid, parent, age and
// command line.
func ParsePs(out string, now float64) *Processes {
	lines := strings.Count(out, "\n") + 1
	procs := &Processes{By: make(map[int]ProcessInfo, lines), Order: make([]int, 0, lines)}
	for line := range strings.SplitSeq(out, "\n") {
		pid, ppid, age, command, ok := psFields(line)
		if !ok {
			continue
		}
		start := 0.0
		if ms, ok := ParseEtime(age); ok {
			start = now - ms
		}
		procs.set(int(num(pid)), ProcessInfo{PPID: int(num(ppid)), Start: start, Command: command})
	}
	return procs
}

// WindowsArgv is core-source.ts windowsArgv: a Windows command line as its
// words, the way programs read theirs.
func WindowsArgv(line string) []string {
	out := []string{}
	var cur strings.Builder
	has, quoted := false, false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		switch {
		case ch == '\\':
			n := 0
			for i+n < len(line) && line[i+n] == '\\' {
				n++
			}
			if i+n < len(line) && line[i+n] == '"' {
				cur.WriteString(strings.Repeat(`\`, n/2))
				if n%2 == 1 {
					cur.WriteByte('"')
				} else {
					quoted = !quoted
				}
				i += n
			} else {
				cur.WriteString(strings.Repeat(`\`, n))
				i += n - 1
			}
			has = true
		case ch == '"':
			quoted = !quoted
			has = true
		case (ch == ' ' || ch == '\t') && !quoted:
			if has {
				out = append(out, cur.String())
			}
			cur.Reset()
			has = false
		default:
			cur.WriteByte(ch)
			has = true
		}
	}
	if has {
		out = append(out, cur.String())
	}
	return out
}

var digitsRe = lazyre.New(`^\d+$`)

// ParseWindowsProcesses is core-source.ts parseWindowsProcesses: pid,
// parent, start (ms) and command line, tab-separated.
func ParseWindowsProcesses(out string) *Processes {
	procs := &Processes{By: map[int]ProcessInfo{}}
	for _, line := range lineBreak.Split(out, -1) {
		f := strings.Split(line, "\t")
		if len(f) < 2 || !digitsRe.MatchString(f[0]) || !digitsRe.MatchString(f[1]) {
			continue
		}
		start := 0.0
		if len(f) > 2 {
			if n := jsonx.StringToNumber(f[2]); n == n {
				start = n
			}
		}
		command := ""
		if len(f) > 3 {
			command = jsonx.TrimJS(strings.Join(f[3:], "\t"))
		}
		procs.set(int(num(f[0])), ProcessInfo{PPID: int(num(f[1])), Start: start, Command: command, Argv: WindowsArgv(command)})
	}
	return procs
}

// baseName is core-source.ts baseName: a path's last part, Windows' or not.
func baseName(p string) string { return p[strings.LastIndexAny(p, `/\`)+1:] }

var (
	claudeExe     = lazyre.New(`(?i)^claude(?:\.exe)?$`)
	claudeScript  = lazyre.New(`@anthropic-ai[\\/]claude-code[\\/]|[\\/]claude[\\/]versions[\\/][^\\/]+$|claude_(?:local|remote)_launcher\.cjs$`)
	scriptRuntime = lazyre.New(`(?i)^(node|bun|deno)(?:\.exe)?$`)
	jsSpaces      = lazyre.New(`[` + jsSpace + `]+`)
)

// IsClaudeCommand is core-source.ts isClaudeCommand: whether a command line
// is Claude Code's, run directly or by a runtime.
func IsClaudeCommand(command string, argv []string) bool {
	first, second := "", ""
	if len(argv) == 0 {
		first, second = firstWords(jsonx.TrimJS(command))
	} else if first = argv[0]; len(argv) > 1 {
		second = argv[1]
	}
	looks := func(w string) bool { return claudeExe.MatchString(baseName(w)) || claudeScript.MatchString(w) }
	return looks(first) || (scriptRuntime.MatchString(baseName(first)) && looks(second))
}

// firstWords is a command line's first two words.
func firstWords(command string) (first, second string) {
	end := func(from int) int {
		for from < len(command) && !spaceAt(command, from) {
			from++
		}
		return from
	}
	i := end(0)
	j := skipSpaces(command, i)
	return command[:i], command[j:end(j)]
}

// claudeArgRes holds ClaudeArg's pattern for each flag asked for: it is
// asked of every Claude running, every poll.
var claudeArgRes sync.Map // flag → *regexp.Regexp

// ClaudeArg is core-source.ts claudeArg: the session id after flag in a
// Claude command line, "" for none.
func ClaudeArg(command, flag string) string {
	if !strings.Contains(command, flag) {
		return ""
	}
	re, ok := claudeArgRes.Load(flag)
	if !ok {
		re, _ = claudeArgRes.LoadOrStore(flag, regexp.MustCompile(`(?:^|[`+jsSpace+`])`+regexp.QuoteMeta(flag)+`(?:=|[`+jsSpace+`]+)([0-9a-fA-F-]{8,80})(?:[`+jsSpace+`]|$)`))
	}
	if m := re.(*regexp.Regexp).FindStringSubmatch(command); m != nil {
		return m[1]
	}
	return ""
}

var shells = map[string]bool{"zsh": true, "bash": true, "fish": true, "sh": true, "dash": true, "ksh": true, "tcsh": true, "csh": true, "nu": true, "pwsh": true, "powershell": true, "cmd": true}

// programName is core-source.ts programName: no folder, login dash or
// Windows `.exe`.
func programName(p string) string {
	return strings.ToLower(trimExe(strings.TrimPrefix(baseName(p), "-")))
}

// trimExe is s.replace(/\.exe$/i, ""), without a regexp: programName runs
// for every terminal several times a read, and the regexp's replace
// allocated each time.
func trimExe(s string) string {
	// |0x20 folds only the ASCII letters' case: E/e and X/x are the only
	// bytes that give e and x, as (?i) folds them.
	if n := len(s); n >= 4 && s[n-4] == '.' && s[n-3]|0x20 == 'e' && s[n-2]|0x20 == 'x' && s[n-1]|0x20 == 'e' {
		return s[:n-4]
	}
	return s
}

// IsShellTerminal is core-source.ts isShell: a terminal whose foreground
// program is a shell.
func IsShellTerminal(t *jsonx.Object) bool {
	if t == nil {
		return shells[""]
	}
	fg := objOf(t.Val("foreground"))
	name, _ := strAt(fg, "name")
	if name == "" {
		if argv := strsOf(val(fg, "argv")); len(argv) > 0 {
			name = argv[0]
		}
	}
	return shells[programName(name)]
}

var (
	rawKeyBytes = map[string]string{"enter": "\r", "tab": "\t", "backspace": "\x7f", "esc": "\x1b", "escape": "\x1b", "space": " ", "shift+tab": "\x1b[Z"}
	arrowFinals = map[string]string{"up": "A", "down": "B", "right": "C", "left": "D"}
	arrowRe     = lazyre.New(`^((?:(?:ctrl|alt|shift)\+)*)(up|down|left|right)$`)
	ctrlRe      = lazyre.New(`^ctrl\+([a-z])$`)
	decckmRe    = lazyre.New(`\x1b\[\?([0-9;]+)([hl])`)
)

// arrowBytes is core-source.ts arrowBytes; appCursor nil is unknown.
func arrowBytes(name string, appCursor *bool) (string, bool) {
	m := arrowRe.FindStringSubmatch(name)
	if m == nil {
		return "", false
	}
	final := arrowFinals[m[2]]
	n := 1
	if strings.Contains(m[1], "shift+") {
		n++
	}
	if strings.Contains(m[1], "alt+") {
		n += 2
	}
	if strings.Contains(m[1], "ctrl+") {
		n += 4
	}
	if n > 1 {
		return "\x1b[1;" + strconv.Itoa(n) + final, true
	}
	if appCursor == nil {
		return "", false
	}
	if *appCursor {
		return "\x1bO" + final, true
	}
	return "\x1b[" + final, true
}

// RawKeys is core-source.ts rawKeys: the bytes for keys, ok false when one
// of them has no fixed bytes. appCursor nil is a cursor-key mode not known.
func RawKeys(keys any, appCursor *bool) (string, bool) {
	list, _ := keys.([]any)
	if len(list) == 0 {
		return "", false
	}
	var out strings.Builder
	for _, k := range list {
		name := strings.ToLower(jsonx.ToString(k))
		if m := ctrlRe.FindStringSubmatch(name); m != nil {
			out.WriteByte(m[1][0] - 96)
		} else if b, ok := rawKeyBytes[name]; ok {
			out.WriteString(b)
		} else if a, ok := arrowBytes(name, appCursor); ok {
			out.WriteString(a)
		} else {
			return "", false
		}
	}
	return out.String(), true
}

// AppCursorKeys is core-source.ts appCursorKeys: whether a redraw leaves the
// cursor keys in application mode (the last ?1h or ?1l).
func AppCursorKeys(redraw string) bool {
	on := false
	for _, m := range decckmRe.FindAllStringSubmatch(redraw, -1) {
		for _, p := range strings.Split(m[1], ";") {
			if p == "1" {
				on = m[2] == "h"
				break
			}
		}
	}
	return on
}

// FoldSameNamed is core-source.ts foldSameNamed: the spaces with the tabs
// of those sharing a name put into the one of them holding the most (the
// first, on a tie); nil when no name is taken twice.
func FoldSameNamed(spaces []any) []any {
	tabsOf := func(s *jsonx.Object) []any { l, _ := s.Val("tabs").([]any); return l }
	lead := map[string]*jsonx.Object{}
	named := 0
	for _, v := range spaces {
		s := objOf(v)
		if s == nil || !jsonx.Truthy(s.Val("name")) {
			continue
		}
		named++
		k := key(s.Val("name"))
		if l := lead[k]; l == nil || len(tabsOf(s)) > len(tabsOf(l)) {
			lead[k] = s
		}
	}
	if len(lead) == named {
		return nil
	}
	leadOf := func(s *jsonx.Object) *jsonx.Object {
		if jsonx.Truthy(s.Val("name")) {
			return lead[key(s.Val("name"))]
		}
		return s
	}
	out := []any{}
	folded := map[*jsonx.Object]*jsonx.Object{}
	for _, v := range spaces {
		s := objOf(v)
		if s == nil || leadOf(s) != s {
			continue
		}
		c := s.Clone()
		c.Set("tabs", append([]any{}, tabsOf(s)...))
		folded[s] = c
		out = append(out, c)
	}
	for _, v := range spaces {
		s := objOf(v)
		if s == nil {
			continue
		}
		if l := leadOf(s); l != s {
			c := folded[l]
			c.Set("tabs", append(c.Val("tabs").([]any), tabsOf(s)...))
		}
	}
	return out
}
