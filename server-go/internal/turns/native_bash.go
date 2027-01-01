package turns

// Native Bash, BashOutput and KillShell (go-bridge(turns): bash.ts,
// bashOutput.ts, killShell.ts, shellManager.ts). Node sends the shell it
// resolved (TurnNativeTools.Bash) only for a local bash shell with no stored
// secrets: secrets are injected into the environment and redacted from the
// output by Node's process-local store, so a thread with any keeps Bash there.
//
// Go spawns and supervises the shell itself — timeouts, the 90s stall guard,
// auto-promotion to the background after 60s, the 200k background buffer,
// BashOutput's bounded wait, KillShell's escalation — with Node's result
// shapes and texts. Node keeps what is Node's: the approval prompt (asked only
// when quickLocalAnalysis would not wave the command through), the live
// output's broadcast, the queued injected parts, background-task resume, PR
// detection and BashOutput's JS RegExp filter, each one /turn/bash op.
//
// Shells live in a process-wide registry, so a later turn's BashOutput finds
// a shell an earlier turn started; an id Go does not own goes to Node.

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/jsurl"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// BashBridge is the Node side of native Bash (*nodebridge.Client).
type BashBridge interface {
	TurnBash(ctx context.Context, req nodebridge.TurnBashRequest) (*nodebridge.TurnBashResponse, error)
}

// nativeToolError is a native tool's own failure: the model reads Msg as the
// tool's error, as it would Node's throw (no fallback to Node). Aborted: the
// turn was stopped while Node held the call.
type nativeToolError struct {
	Msg     string
	Aborted bool
}

func (e *nativeToolError) Error() string { return e.Msg }

const (
	bashOutputLimit         = 200_000 // shellManager.ts OUTPUT_LIMIT
	bashDefaultTimeoutMs    = 120_000 // bash.ts DEFAULT_FOREGROUND_TIMEOUT_MS
	bashAutoPromoteMs       = 60_000  // bash.ts AUTO_PROMOTE_MS
	bashAutoPromotedMaxMs   = 600_000 // bash.ts AUTO_PROMOTED_MAX_MS
	bashStallMs             = 90_000
	bashStallCheckMs        = 10_000
	bashForceKillMs         = 5_000
	bashExitGraceMs         = 2_000
	bashStreamThrottleMs    = 50
	bashOutputDefaultWaitMs = 30_000
	modelOutputBudget       = 30_000 // outputBudget.ts MODEL_OUTPUT_BUDGET
)

// Timings tests shorten.
var (
	bashAutoPromote = time.Duration(bashAutoPromoteMs) * time.Millisecond
	// An auto-promoted command runs this long in all, not unbounded: nobody
	// asked for it in the background (Discord: 烟尘锁清秋, a promoted grep over
	// OneDrive ran on for 10+ minutes after its scheduled turn ended).
	bashAutoPromotedMax = time.Duration(bashAutoPromotedMaxMs) * time.Millisecond
	bashStall           = time.Duration(bashStallMs) * time.Millisecond
	bashStallCheck      = time.Duration(bashStallCheckMs) * time.Millisecond
	bashForceKill       = time.Duration(bashForceKillMs) * time.Millisecond
	bashExitGrace       = time.Duration(bashExitGraceMs) * time.Millisecond
	// bashKillGiveUp: how long a command that was force-killed may take to
	// go; past it the call returns without it (a process stuck in the
	// kernel outlives taskkill, and the call waited on it for good).
	bashKillGiveUp = 5 * time.Second
	// rtkRewriteWait bounds `rtk rewrite` as the caller sees it, and
	// rtkStuckFor is how long rtk is left out after one did not answer.
	rtkRewriteWait = 3 * time.Second
	rtkStuckFor    = 10 * time.Minute
)

// ---------------------------------------------------------------------------
// JS regular expressions: \s and \S are JS whitespace, wider than RE2's.

const jsSpaceClass = `\t\n\v\f\r \x{a0}\x{feff}\x{2028}\x{2029}\p{Zs}`

func jsRe(src string) *lazyre.Regexp {
	var b strings.Builder
	inClass := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if c == '\\' && i+1 < len(src) {
			n := src[i+1]
			i++
			switch {
			case n == 's' && inClass:
				b.WriteString(jsSpaceClass)
			case n == 's':
				b.WriteString("[" + jsSpaceClass + "]")
			case n == 'S' && !inClass:
				b.WriteString("[^" + jsSpaceClass + "]")
			default:
				b.WriteByte(c)
				b.WriteByte(n)
			}
			continue
		}
		if c == '[' && !inClass {
			inClass = true
		} else if c == ']' && inClass {
			inClass = false
		}
		b.WriteByte(c)
	}
	return lazyre.New(b.String())
}

func jsRes(srcs ...string) []*lazyre.Regexp {
	out := make([]*lazyre.Regexp, len(srcs))
	for i, s := range srcs {
		out[i] = jsRe(s)
	}
	return out
}

// ---------------------------------------------------------------------------
// bash-analyzer.ts quickLocalAnalysis: Go skips Node's approval gate only
// where it answers "no permission needed"; everything else (a dangerous
// command, or one it cannot decide and the AI analysis would) asks Node.

var bashSafeRes = jsRes(
	`^ls(\s|$)`, `^pwd(\s|$)`, `^cat(\s|$)`, `^head(\s|$)`, `^tail(\s|$)`, `^wc(\s|$)`, `^du(\s|$)`, `^df(\s|$)`, `^file\s`, `^stat\s`,
	`^date(\s|$)`, `^cal(\s|$)`, `^uptime(\s|$)`, `^whoami(\s|$)`, `^id(\s|$)`, `^groups(\s|$)`, `^hostname(\s|$)`, `^uname(\s|$)`,
	`^env$`, `^cd(\s|$)`, `^(exit|true|false|sleep|test)(\s|$)`, `^printenv(\s|$)`, `^which\s`, `^whereis\s`, `^type\s`, `^echo\s`, `^printf\s`, `^grep\s`, `^egrep\s`, `^fgrep\s`,
	bashSortSafe, bashUniqSafe, `^cut\s`, `^tr\s`, `^diff\s`, `^comm\s`,
	`^git\s+status(\s|$)`, `^git\s+log(\s|$)`, `^git\s+diff(\s|$)`, `^git\s+branch(\s|$)`, `^git\s+show(\s|$)`, `^git\s+remote\s+-v(\s*\d*[<>]|$)`,
	`^npm\s+list(\s|$)`, `^npm\s+ls(\s|$)`, `^pnpm\s+list(\s|$)`, `^pnpm\s+ls(\s|$)`,
	`^node\s+--version(\s|$)`, `^node\s+-v(\s|$)`, `^python\s+--version(\s|$)`, `^python3?\s+-V(\s|$)`,
	`^cargo\s+--version(\s|$)`, `^rustc\s+--version(\s|$)`, `^ps(\s|$)`, `^pgrep\s`, `^jobs(\s|$)`,
	// Alma's own commands that only look (Discord: humorce).
	`^alma\s+(--version|help|status|models)$`,
	`^alma\s+browser\s+(status|tabs|help|snapshot|read|text|wait|console)(\s|$)`,
	`^alma\s+(agent|bot|cron|memory|project|room|skill)\s+list(\s|$)`,
	`^alma\s+(bot|plan|project)\s+show(\s|$)`,
	`^alma\s+(plan|room)\s+status(\s|$)`,
	`^alma\s+(memory|messages)\s+search(\s|$)`,
	`^alma\s+project\s+current(\s|$)`,
	`^alma\s+thread\s+info(\s|$)`,
)

// sort and uniq can write a file or run a program, so only the options that
// can't are listed; uniq takes one file, its second one is written.
const (
	bashSortSafe = `^sort(?:\s+(?:-[bCcdfghiMmnRrsuVz]*(?:k\s*[\w.,]+|t\s*(?:'[^']*'|"[^"$` + "`" + `\\]*"|\$'\\t'|[^\s"'$` + "`" + `\\]+))?|--(?:reverse|unique|numeric-sort|human-numeric-sort|version-sort|general-numeric-sort|month-sort|random-sort|ignore-case|stable|check)|'[^'-][^']*'|"[^"$` + "`" + `\\-][^"$` + "`" + `\\]*"|[^-\s"'$` + "`" + `\\{*?\[][^\s"'$` + "`" + `\\{]*))*$`
	bashUniqSafe = `^uniq(?:\s+(?:-(?:[cdDiuz]+(?:[fsw]\s*\d+)?|[fsw]\s*\d+)|--(?:count|repeated|all-repeated|unique|ignore-case)))*(?:\s+(?:'[^'-][^']*'|"[^"$` + "`" + `\\-][^"$` + "`" + `\\]*"|[^-\s"'$` + "`" + `\\{*?\[<>0-9][^\s"'$` + "`" + `\\{<>]*))?(?:\s*\d*(?:>>?|<)\s*(?:'[^']*'|"[^"$` + "`" + `\\]*"|[^\s"'$` + "`" + `\\{<>]+))*$`
)

// bashUnsureRes is UNSURE_COMMAND_PATTERNS: safe by name, but the arguments
// are more than they look: the shell writes git's options out itself, or a
// variable's index runs a command.
var bashUnsureRes = jsRes(`^git\s.*(\$'|\{[^}]*(,|\.\.))`, "^(printf|test)\\s.*-v.*(`|\\$\\()")

// bashDangerRes is DANGEROUS_COMMAND_PATTERNS.
var bashDangerRes = jsRes(
	`^rm\s`, `^sudo\s`, `^su(\s|$)`, `^chmod\s`, `^chown\s`, `^kill\s`, `^killall\s`, `^pkill\s`,
	`^git\s+push(\s|$)`, `^git\s+commit(\s|$)`, `^git\s+add(\s|$)`, `^git\s+checkout(\s|$)`, `^git\s+merge(\s|$)`,
	`^git\s+rebase(\s|$)`, `^git\s+reset(\s|$)`,
	`^git\s+branch\s+(.*\s)?(-[a-zA-Z]*[dDmMcCf][a-zA-Z]*|--delete|--move|--copy|--force)(\s|$)`,
	`^git\s+(log|diff|show)\s.*--ou`, // git takes a shortened --output
	`^sort\s+(.*\s)?(-[a-zA-Z]*o|--o)`,
	`^npm\s+install(\s|$)`, `^npm\s+i(\s|$)`, `^pnpm\s+install(\s|$)`, `^pnpm\s+i(\s|$)`, `^pnpm\s+add\s`,
	`^yarn\s+install(\s|$)`, `^yarn\s+add\s`, `^pip\s+install\s`, `^brew\s+install\s`, `^apt\s+install\s`, `^apt-get\s+install\s`,
)

var (
	bashRedirectRe = jsRe(`>>?&?\s*["']?([^"'\s|&;><]+)["']?`)
	bashSedRe      = jsRe(`\bsed\s+(?:-[^i\s]*\s+)*-i(?:\.[^\s]*)?\s+(?:["'][^"']*["']\s+)*["']?([^"'\s|&;><]+)["']?\s*$`)
)

// bashHarmlessRedirectRe is HARMLESS_REDIRECT: redirections that write no
// file (2>&1, >&2, 2>&-, anything to /dev/null, /dev/stdout, /dev/stderr),
// taken off before the redirection rules look (Discord: flydreamu2).
var bashHarmlessRedirectRe = jsRe(`(?:\d+|&)?>>?(?:&(?:\d+|-)|\s*\/dev\/(?:null|stdout|stderr))(\s|$|[;|&)])`)

// bashWithoutHarmlessRedirects is withoutHarmlessRedirects.
func bashWithoutHarmlessRedirects(command string) string {
	return bashHarmlessRedirectRe.ReplaceAllString(command, " ${1}")
}

func bashWriteTargets(command string) []string {
	var targets []string
	for _, m := range bashRedirectRe.FindAllStringSubmatch(command, -1) {
		targets = append(targets, m[1])
	}
	if m := bashSedRe.FindStringSubmatch(command); m != nil && m[1] != "" {
		targets = append(targets, m[1])
	}
	return targets
}

// bashWritesInWorkspace is areAllWriteTargetsInWorkspace: every target in
// the workspace, or absolute and in one of the project's additional
// folders (extra, G449).
func bashWritesInWorkspace(command, root string, extra []string) bool {
	targets := bashWriteTargets(command)
	if len(targets) == 0 {
		return false
	}
	for _, t := range targets {
		if bashPathInWorkspace(t, root) {
			continue
		}
		in := false
		if bashPathIsAbs(t) {
			for _, r := range extra {
				if bashPathInWorkspace(t, r) {
					in = true
					break
				}
			}
		}
		if !in {
			return false
		}
	}
	return true
}

// bashSkipsGate: quickLocalAnalysis returns needsPermission: false; extra
// is the project's additional folders.
func bashSkipsGate(command, root string, extra []string) bool {
	return bashLocalRule(command, root, extra) == bashRuleRun
}

// ---------------------------------------------------------------------------
// rtkBridge.ts maybeApplyRtk / isRtkPrefixed for a bash shell.

var (
	rtkCompoundRe = lazyre.New("[|&;`$(){}]")
	rtkAssignRe   = lazyre.New(`^[A-Za-z_]\w*=`)
	rtkWordRe     = jsRe(`\S+`)
	rtkBinaries   = map[string]bool{"git": true, "npm": true, "pnpm": true, "yarn": true, "bun": true, "cargo": true, "grep": true, "rg": true,
		"find": true, "fd": true, "ls": true, "tree": true, "cat": true, "tsc": true, "eslint": true, "vitest": true, "jest": true,
		"pytest": true, "curl": true, "wget": true, "docker": true, "pip": true}
)

// rtkFirstWord is firstInvocationWord: the first word after VAR=value
// assignments, and its byte offset.
func rtkFirstWord(cmd string) (string, int, bool) {
	pos := 0
	for {
		loc := rtkWordRe.FindStringIndex(cmd[pos:])
		if loc == nil {
			return "", 0, false
		}
		w := cmd[pos+loc[0] : pos+loc[1]]
		if !rtkAssignRe.MatchString(w) {
			return w, pos + loc[0], true
		}
		if strings.ContainsAny(w, `"'\`) {
			return "", 0, false
		}
		pos += loc[1]
	}
}

func rtkApply(cfg *nodebridge.TurnNativeRtk, command string) string {
	if cfg == nil || cfg.Prefix == "" || rtkStuck() {
		return command
	}
	t := jsTrim(command)
	if t == "" || rtkCompoundRe.MatchString(t) {
		return command
	}
	w, i, ok := rtkFirstWord(t)
	if !ok || strings.ContainsAny(w, `/\`) || !rtkBinaries[w] || (cfg.PowerShell && i > 0) {
		return command
	}
	return t[:i] + cfg.Prefix + t[i:]
}

func rtkPrefixed(cfg *nodebridge.TurnNativeRtk, command string) bool {
	if cfg == nil || cfg.Prefix == "" {
		return false
	}
	t := jsTrim(command)
	if strings.HasPrefix(t, cfg.Prefix) {
		return true
	}
	if cfg.PowerShell {
		return false
	}
	_, i, ok := rtkFirstWord(t)
	return ok && strings.HasPrefix(t[i:], cfg.Prefix)
}

// rtkBridge.ts applyRtk: rtkApply's prefix for one simple invocation;
// otherwise `rtk rewrite`'s version of the command after a shell function
// that points its bare `rtk` at Alma's binary. Only rtkApply's whole-command
// prefix makes the result exact (native.go); a rewrite's output is still
// cleaned as usual.
func rtkApplyFull(cfg *nodebridge.TurnNativeRtk, command string) string {
	if simple := rtkApply(cfg, command); simple != command {
		return simple
	}
	if cfg == nil || cfg.Prefix == "" || cfg.Binary == "" || cfg.PowerShell || rtkStuck() {
		return command
	}
	if strings.TrimSpace(command) == "" || utf16Len(command) > rtkRewriteMaxChars {
		return command
	}
	if rw, ok := rtkRewrite(cfg.Binary, command); ok {
		return "rtk() { " + cfg.Prefix + `"$@"; }` + "\n" + rw
	}
	return command
}

const (
	rtkRewriteMaxChars = 8000
	rtkRewriteCacheMax = 256
)

var (
	rtkRewriteMu    sync.Mutex
	rtkRewriteCache = map[string]rtkRewriteHit{}
	rtkRewriteOrder []string
	rtkMentionRe    = lazyre.New(`(^|[\s;&|(])rtk\s`)
	// rtkRewriteRun runs `rtk rewrite -- command`: its exit code and stdout
	// (a test stands in for the binary).
	rtkRewriteRun = func(binary, command string) (int, string) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "rewrite", "--", command)
		rtkHideWindow(cmd)
		// A child of rtk's holding stdout kept Output waiting after the kill.
		cmd.WaitDelay = 500 * time.Millisecond
		out, err := cmd.Output()
		code := 0
		if err != nil {
			var ee *exec.ExitError
			if !errors.As(err, &ee) {
				return -1, ""
			}
			code = ee.ExitCode()
		}
		return code, string(out)
	}
)

type rtkRewriteHit struct {
	out string
	ok  bool
}

// rtkRewrite is rtkBridge.ts rtkRewrite: the rewrite on exit 0 (allow) or
// 3 (ask, the default); 1 (no rewrite) and 2 (deny) keep the command.
func rtkRewrite(binary, command string) (string, bool) {
	rtkRewriteMu.Lock()
	if h, ok := rtkRewriteCache[command]; ok {
		rtkRewriteMu.Unlock()
		return h.out, h.ok
	}
	rtkRewriteMu.Unlock()
	code, out, ok := rtkRewriteBounded(binary, command)
	if !ok {
		return "", false
	}
	text := strings.TrimSuffix(strings.TrimSuffix(out, "\n"), "\r")
	h := rtkRewriteHit{}
	if (code == 0 || code == 3) && strings.TrimSpace(text) != "" && text != command && rtkMentionRe.MatchString(text) {
		h = rtkRewriteHit{out: text, ok: true}
	}
	rtkRewriteMu.Lock()
	if _, ok := rtkRewriteCache[command]; !ok {
		if len(rtkRewriteOrder) >= rtkRewriteCacheMax {
			delete(rtkRewriteCache, rtkRewriteOrder[0])
			rtkRewriteOrder = rtkRewriteOrder[1:]
		}
		rtkRewriteOrder = append(rtkRewriteOrder, command)
	}
	rtkRewriteCache[command] = h
	rtkRewriteMu.Unlock()
	return h.out, h.ok
}

var (
	rtkStuckMu    sync.Mutex
	rtkStuckUntil time.Time
)

// rtkStuck: an `rtk rewrite` did not answer lately, so rtk — its rewrite
// and its prefix — is left out of commands for a while. A hung rtk had
// every Bash call wait on it for good: echo and pwd too, in every thread,
// until Alma restarted (Discord: cgyy).
func rtkStuck() bool {
	rtkStuckMu.Lock()
	defer rtkStuckMu.Unlock()
	return time.Now().Before(rtkStuckUntil)
}

// rtkRewriteBounded is rtkRewriteRun with an answer within rtkRewriteWait
// whatever rtk does: false (and rtk left out for rtkStuckFor) when it has
// none by then; the run finishes on its own.
func rtkRewriteBounded(binary, command string) (int, string, bool) {
	type res struct {
		code int
		out  string
	}
	ch := make(chan res, 1)
	go func() {
		code, out := rtkRewriteRun(binary, command)
		ch <- res{code, out}
	}()
	t := time.NewTimer(rtkRewriteWait)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.code, r.out, true
	case <-t.C:
		rtkStuckMu.Lock()
		rtkStuckUntil = time.Now().Add(rtkStuckFor)
		rtkStuckMu.Unlock()
		log.Printf("[bash] rtk rewrite did not answer in %v: commands run without rtk for %v", rtkRewriteWait, rtkStuckFor)
		return 0, "", false
	}
}

// ---------------------------------------------------------------------------
// outputBudget.ts

func utf16Slice(u []uint16) string { return string(utf16.Decode(u)) }

// utf16Prefix is s.slice(0, n).
func utf16Prefix(s string, n int) string {
	u := 0
	for i, r := range s {
		w := 1
		if r >= 0x10000 {
			w = 2
		}
		if u+w > n {
			return s[:i]
		}
		u += w
	}
	return s
}

// clipOutputForModel keeps the first 30% and the last 70% of the budget.
func clipOutputForModel(text string) (string, int) {
	n := utf16Len(text)
	if n <= modelOutputBudget {
		return text, 0
	}
	headBudget := modelOutputBudget * 3 / 10
	tailBudget := modelOutputBudget - headBudget
	u := utf16.Encode([]rune(text))
	head := utf16Slice(u[:headBudget])
	middle := utf16Slice(u[headBudget : n-tailBudget])
	tail := utf16Slice(u[n-tailBudget:])
	elided := n - headBudget - tailBudget
	lines := strings.Count(middle, "\n")
	marker := "\n\n... [" + strconv.Itoa(elided) + " characters (" + strconv.Itoa(lines) + " lines) elided from the middle of this output — " +
		"only the first " + strconv.Itoa(headBudget) + " and last " + strconv.Itoa(tailBudget) + " characters are shown. " +
		"Re-run with grep/head/tail/sed, or redirect to a file and Read the part you need, if the middle matters.] ...\n\n"
	return head + marker + tail, elided
}

func bufferOverflowNotice(stream string) string {
	return "... [this command has produced more than " + strconv.Itoa(bashOutputLimit) + " characters of " + stream + "; " +
		"everything before this point was dropped by the shell buffer and cannot be recovered. " +
		"Re-run redirecting output to a file if you need the beginning.] ...\n\n"
}

// ---------------------------------------------------------------------------
// Processes.

type bashSpawn struct {
	file string
	args []string
	cwd  string
	env  []string
	kind string // getShellInfo().type; "" is bash
	// redact masks the stored secrets out of the output (G332).
	redact func(string) string
}

// label is buildShellSpawn's `${path} (type: ${type})`.
func (sp bashSpawn) label() string {
	if sp.kind == "" {
		return sp.file + " (type: bash)"
	}
	return sp.file + " (type: " + sp.kind + ")"
}

// shellQuote is runningCli.ts shellQuote.
func shellQuote(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }

// newBashSpawn is buildShellSpawn's local branch.
func newBashSpawn(cfg *nodebridge.TurnNativeBash, root, command string, extra map[string]string) bashSpawn {
	switch {
	case cfg.CliDir == "":
	case cfg.ShellType == "powershell": // bindRunningCli's PowerShell line
		command = "$env:PATH = '" + strings.ReplaceAll(cfg.CliDir, "'", "''") + ";' + $env:PATH; " + command
	default:
		command = "export PATH=" + shellQuote(bashPathEntry(cfg.CliDir)) + `:"$PATH"; ` + command
	}
	args := append(append([]string(nil), cfg.ShellArgs...), command)
	env := make(map[string]string, len(cfg.Env)+len(extra)+len(cfg.Secrets))
	// G332: buildShellSpawn's env is {...getEnvSecrets(), ...getEnhancedEnv(extraEnv), CI, DEBIAN_FRONTEND}.
	for _, sec := range cfg.Secrets {
		if sec.Env {
			env[sec.Name] = sec.Value
		}
	}
	for k, v := range cfg.Env {
		env[k] = v
	}
	for k, v := range extra {
		env[k] = v
	}
	kind := cfg.ShellType
	if kind == "bash" {
		kind = ""
	}
	sp := bashSpawn{file: cfg.Shell, args: args, cwd: resolveBashCwd(root, cfg.ScratchDir), env: bashEnvList(env), kind: kind}
	if len(cfg.Secrets) > 0 {
		vals := cfg.Secrets
		sp.redact = func(text string) string { return redactStoredSecrets(vals, text) }
	}
	return sp
}

// resolveBashCwd is resolveSpawnCwd.
func resolveBashCwd(root, scratch string) string {
	if _, err := os.Stat(root); err == nil {
		return root
	}
	if os.MkdirAll(root, 0o755) == nil {
		if _, err := os.Stat(root); err == nil {
			return root
		}
	}
	return scratch
}

const (
	bashStdout = 0
	bashStderr = 1
)

// bashProc is one spawned shell, in its own process group, stdin at EOF.
// Its output goes to onData (swapped when a foreground command is promoted);
// closed is Node's 'close': the process exited and both pipes reached EOF.
type bashProc struct {
	cmd   *exec.Cmd
	start time.Time

	mu         sync.Mutex
	onData     func(stream int, text string)
	redact     func(string) string // shellManager's redactChunk (G332)
	onClose    func()
	closedFlag bool

	exitCode *int   // nil when a signal ended it
	signal   string // "SIGTERM", …
	exited   chan struct{}
	closed   chan struct{}
}

func startBashProc(sp bashSpawn, onData func(int, string)) (*bashProc, error) {
	if !bashNativeSupported {
		return nil, errors.New("native bash is not supported on this platform")
	}
	// stdin is a pipe already at EOF, as Node's (child.stdin.end()): a
	// prompt reads EOF, and the shell sees a pipe, not the null device.
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	inW.Close()
	defer inR.Close()
	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return nil, err
	}
	cmd := exec.Command(sp.file, sp.args...)
	if app := bashAppPath(sp); app != "" {
		cmd.Path, cmd.Err = app, nil // libuv's search_path, not Go's LookPath
	}
	cmd.Dir = sp.cwd
	cmd.Env = sp.env
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = errW
	cmd.SysProcAttr = bashSysProcAttr(sp)
	if err := cmd.Start(); err != nil {
		outR.Close()
		outW.Close()
		errR.Close()
		errW.Close()
		return nil, err
	}
	outW.Close()
	errW.Close()
	bashAfterStart(cmd.Process)
	p := &bashProc{cmd: cmd, start: time.Now(), onData: onData, redact: sp.redact, exited: make(chan struct{}), closed: make(chan struct{})}
	var wg sync.WaitGroup
	wg.Add(2)
	go p.read(outR, bashStdout, &wg)
	go p.read(errR, bashStderr, &wg)
	go func() {
		_ = cmd.Wait()
		if ps := cmd.ProcessState; ps != nil {
			if sig := bashSignalName(ps); sig != "" {
				p.signal = sig
			} else {
				c := ps.ExitCode()
				p.exitCode = &c
			}
		}
		close(p.exited)
		wg.Wait()
		p.mu.Lock()
		p.closedFlag = true
		h := p.onClose
		p.mu.Unlock()
		close(p.closed)
		if h != nil {
			h()
		}
	}()
	return p, nil
}

// decodeBashOutput reads a program's output: UTF-8, or — on Windows, line by
// line — the system code page a native program wrote in; bytes that are
// neither come out as Node's Buffer#toString gives them.
func decodeBashOutput(b []byte) string {
	if utf8.Valid(b) {
		return jsurl.DecodeUTF8(b)
	}
	if t, ok := bashDecodeCodepage(b); ok {
		return t
	}
	if bytes.IndexByte(b, '\n') < 0 {
		return jsurl.DecodeUTF8(b)
	}
	var sb strings.Builder
	for len(b) > 0 {
		line := b
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			line = b[:i+1]
		}
		b = b[len(line):]
		if !utf8.Valid(line) {
			if t, ok := bashDecodeCodepage(line); ok {
				sb.WriteString(t)
				continue
			}
		}
		sb.WriteString(jsurl.DecodeUTF8(line))
	}
	return sb.String()
}

// utf8Complete: the length of b's prefix that ends on a whole character (an
// incomplete trailing sequence waits for the next read).
func utf8Complete(b []byte) int {
	for i := len(b) - 1; i >= 0 && i >= len(b)-3; i-- {
		c := b[i]
		if c < 0x80 {
			return len(b)
		}
		if c >= 0xC0 {
			if utf8.FullRune(b[i:]) {
				return len(b)
			}
			return i
		}
	}
	return len(b)
}

func (p *bashProc) read(r *os.File, stream int, wg *sync.WaitGroup) {
	defer wg.Done()
	defer r.Close()
	buf := make([]byte, 64*1024)
	var pending []byte
	deliver := func(b []byte) {
		if len(b) == 0 {
			return
		}
		// Buffer#toString / StringDecoder: one U+FFFD per maximal invalid
		// subpart (a non-UTF-8 code page's bytes come out as Node's do).
		text := decodeBashOutput(b)
		if p.redact != nil {
			text = p.redact(text)
		}
		p.mu.Lock()
		if h := p.onData; h != nil {
			h(stream, text)
		}
		p.mu.Unlock()
	}
	for {
		n, err := r.Read(buf)
		if n > 0 {
			data := append(pending, buf[:n]...)
			cut := utf8Complete(data)
			if !utf8.Valid(data[:cut]) {
				if c, ok := bashCodepageCut(data); ok {
					cut = c
				}
			}
			deliver(data[:cut])
			pending = append([]byte(nil), data[cut:]...)
		}
		if err != nil {
			// What is still held is the start of a character the output
			// ended inside (`head -c` cuts through one): it has nothing to
			// decode to, so it is left out rather than shown as U+FFFD
			// (Discord: WuSix).
			return
		}
	}
}

func (p *bashProc) kill(sig syscall.Signal) {
	if p.cmd.Process != nil {
		bashKillTree(p.cmd.Process, sig)
	}
}

// ---------------------------------------------------------------------------
// Background shells.

type bashShell struct {
	id, command, description string
	threadID                 string
	proc                     *bashProc
	start                    time.Time
	notify                   BashBridge

	mu                 sync.Mutex
	stdout, stderr     string
	outLen, errLen     int // UTF-16 units
	outTrunc, errTrunc bool
	readOut, readErr   int
	finished           bool
	end                time.Time
	exitCode           *int
	signal             string
	timedOut           bool
	killRequested      bool
	timers             []*time.Timer
	done               chan struct{}
}

var bashShells = struct {
	sync.Mutex
	m map[string]*bashShell
}{m: map[string]*bashShell{}}

// bashUUID is crypto.randomUUID().
func bashUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func getBashShell(id string) *bashShell {
	bashShells.Lock()
	defer bashShells.Unlock()
	return bashShells.m[id]
}

// appendWithLimit keeps the last OUTPUT_LIMIT UTF-16 units.
func appendWithLimit(text string, n int, chunk string) (string, int, bool) {
	total := n + utf16Len(chunk)
	if total <= bashOutputLimit {
		return text + chunk, total, false
	}
	v := utf16From(text+chunk, total-bashOutputLimit)
	return v, utf16Len(v), true
}

func (s *bashShell) append(stream int, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var trunc bool
	if stream == bashStdout {
		s.stdout, s.outLen, trunc = appendWithLimit(s.stdout, s.outLen, text)
		s.outTrunc = s.outTrunc || trunc
	} else {
		s.stderr, s.errLen, trunc = appendWithLimit(s.stderr, s.errLen, text)
		s.errTrunc = s.errTrunc || trunc
	}
}

// startBashBackground is startBackgroundCommand.
func startBashBackground(sp bashSpawn, command, description, threadID string, b BashBridge, timeout time.Duration) (*bashShell, error) {
	var s *bashShell
	var mu sync.Mutex
	mu.Lock()
	p, err := startBashProc(sp, func(stream int, text string) {
		mu.Lock()
		sh := s
		mu.Unlock()
		if sh != nil {
			sh.append(stream, text)
		}
	})
	if err != nil {
		mu.Unlock()
		return nil, &nativeToolError{Msg: fmt.Sprintf("Failed to start shell %q (cwd: %s): %s", sp.label(), sp.cwd, spawnErrorText(sp.file, err))}
	}
	s = newBashShell(p, command, description, threadID, b, "", "", timeout)
	p.mu.Lock()
	p.onData = s.append
	closedAlready := p.closedFlag
	if !closedAlready {
		p.onClose = s.finalize
	}
	p.mu.Unlock()
	mu.Unlock()
	if closedAlready {
		s.finalize()
	}
	return s, nil
}

// newBashShell registers a running process as a background shell (startBackgroundCommand / registerAsBackground).
func newBashShell(p *bashProc, command, description, threadID string, notify BashBridge, stdout, stderr string, timeout time.Duration) *bashShell {
	s := &bashShell{id: bashUUID(), command: command, description: description, threadID: threadID, proc: p, start: p.start, notify: notify,
		stdout: stdout, stderr: stderr, outLen: utf16Len(stdout), errLen: utf16Len(stderr), done: make(chan struct{})}
	s.outTrunc = s.outLen >= bashOutputLimit
	s.errTrunc = s.errLen >= bashOutputLimit
	if timeout > 0 {
		s.timers = append(s.timers, time.AfterFunc(timeout, func() {
			s.mu.Lock()
			if s.finished {
				s.mu.Unlock()
				return
			}
			s.timedOut = true
			s.mu.Unlock()
			p.kill(syscall.SIGTERM)
			s.forceKillLater()
		}))
	}
	bashShells.Lock()
	bashShells.m[s.id] = s
	bashShells.Unlock()
	// Node's shellManager does not hold Go's shells: "shell-start" and
	// "shell-end" let it count the thread's running ones (run-status, which
	// `alma thread wait` polls, reads a thread with one as busy).
	if threadID != "" {
		bashNotify(notify, nodebridge.TurnBashRequest{Op: "shell-start", ID: s.id, ThreadID: threadID})
	}
	return s
}

func (s *bashShell) forceKillLater() {
	t := time.AfterFunc(bashForceKill, func() {
		s.mu.Lock()
		finished := s.finished
		s.mu.Unlock()
		if !finished {
			s.proc.kill(syscall.SIGKILL)
		}
	})
	s.mu.Lock()
	s.timers = append(s.timers, t)
	s.mu.Unlock()
}

// finalize is finalizeShell, at the process's close.
func (s *bashShell) finalize() {
	s.mu.Lock()
	s.finished = true
	s.end = time.Now()
	s.exitCode = s.proc.exitCode
	s.signal = s.proc.signal
	for _, t := range s.timers {
		t.Stop()
	}
	s.timers = nil
	if s.threadID != "" && !s.killRequested {
		ok := s.exitCode != nil && *s.exitCode == 0 && s.signal == "" && !s.timedOut
		tailSrc := s.stdout
		if tailSrc == "" {
			tailSrc = s.stderr
		}
		tail := jsTrim(tailSrc)
		if n := utf16Len(tail); n > 200 {
			tail = utf16From(tail, n-200)
		}
		c := jsjson.NewObject()
		c.Set("threadId", s.threadID)
		c.Set("kind", "shell")
		c.Set("id", s.id)
		c.Set("label", utf16Prefix(s.command, 80))
		c.Set("ok", ok)
		if tail != "" {
			c.Set("summary", tail)
		}
		c.Set("fullyRead", s.readOut == s.outLen && s.readErr == s.errLen)
		c.Set("killed", s.signal != "" || s.timedOut)
		// Queued under the lock: a BashOutput that sees the shell finished
		// queues its 'consumed' after this.
		bashNotify(s.notify, nodebridge.TurnBashRequest{Op: "done", Completion: c})
	}
	// After "done": Node has the resume pending before the shell stops counting.
	if s.threadID != "" {
		bashNotify(s.notify, nodebridge.TurnBashRequest{Op: "shell-end", ID: s.id, ThreadID: s.threadID})
	}
	s.mu.Unlock()
	close(s.done)
}

type bashSnapshot struct {
	stdout, stderr     string
	outTrunc, errTrunc bool
	running            bool
	exitCode           *int
	signal             string
	startedAt          string
	finishedAt         string
	timedOut           bool
}

func (s *bashShell) snapshot() bashSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := bashSnapshot{stdout: s.stdout, stderr: s.stderr, outTrunc: s.outTrunc, errTrunc: s.errTrunc, running: !s.finished,
		exitCode: s.exitCode, signal: s.signal, startedAt: jsISOTime(s.start), timedOut: s.timedOut}
	if s.finished {
		snap.finishedAt = jsISOTime(s.end)
	}
	return snap
}

// KillShells kills every running shell Go started (server shutdown).
func KillShells() {
	bashShells.Lock()
	shells := make([]*bashShell, 0, len(bashShells.m))
	for _, s := range bashShells.m {
		shells = append(shells, s)
	}
	bashShells.Unlock()
	for _, s := range shells {
		s.mu.Lock()
		running := !s.finished
		s.killRequested = true
		s.mu.Unlock()
		if running {
			s.proc.kill(syscall.SIGTERM)
		}
	}
}

// bashNotify queues a fire-and-forget op (done, consumed, pr) in order.
var bashNotifyQ = struct {
	sync.Mutex
	q    []func()
	kick chan struct{}
	once sync.Once
	// pending: queued or being delivered (BashNotifyPending).
	pending int
}{kick: make(chan struct{}, 1)}

// BashNotifyPending: a shell notice has not reached Node yet. Its delivery
// starts Node, which then holds what run-status counts (the shell, the
// resume its "done" makes pending), so Go does not answer for it.
func BashNotifyPending() bool {
	bashNotifyQ.Lock()
	defer bashNotifyQ.Unlock()
	return bashNotifyQ.pending > 0
}

func bashNotify(b BashBridge, req nodebridge.TurnBashRequest) {
	if b == nil {
		return
	}
	bashNotifyQueue(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = bashFeedCall(ctx, b, req)
	})
}

// shellFeed: a background shell's start or end, which Node only counts
// (trackGoBackgroundShell); Go counts its own and hands the running ones
// to a Node that wakes later (G28b).
func shellFeed(op string) bool { return op == "shell-start" || op == "shell-end" }

// bashFeedCall sends a shell feed on Node's TurnBashFeed (G252f: the
// parker's state feed) where b is Node's bridge; anything else is TurnBash.
func bashFeedCall(ctx context.Context, b BashBridge, req nodebridge.TurnBashRequest) (*nodebridge.TurnBashResponse, error) {
	if f, ok := b.(interface {
		TurnBashFeed(context.Context, nodebridge.TurnBashRequest) (*nodebridge.TurnBashResponse, error)
	}); ok && shellFeed(req.Op) {
		return f.TurnBashFeed(ctx, req)
	}
	return b.TurnBash(ctx, req)
}

// NotifyBash is bashNotify for the server's resume (G28b): the op takes its
// place in the queue behind the shells' own notices.
func NotifyBash(b BashBridge, req nodebridge.TurnBashRequest) { bashNotify(b, req) }

// HandShellsTo (G28b) tells Node, once it is up, of the running shells Go
// counted alone while it was idle: a "shell-start" each, sent in the queue
// only if the shell still runs by then (one that ended first had its
// "shell-end" go ahead of it).
func HandShellsTo(b BashBridge) {
	if b == nil {
		return
	}
	bashShells.Lock()
	var all []*bashShell
	for _, s := range bashShells.m {
		if s.threadID != "" {
			all = append(all, s)
		}
	}
	bashShells.Unlock()
	for _, s := range all {
		bashNotifyQueue(func() {
			s.mu.Lock()
			running := !s.finished
			s.mu.Unlock()
			if !running {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, _ = b.TurnBash(ctx, nodebridge.TurnBashRequest{Op: "shell-start", ID: s.id, ThreadID: s.threadID})
		})
	}
}

func bashNotifyQueue(f func()) {
	bashNotifyQ.once.Do(func() { go bashNotifyWorker() })
	bashNotifyQ.Lock()
	bashNotifyQ.pending++
	bashNotifyQ.q = append(bashNotifyQ.q, f)
	bashNotifyQ.Unlock()
	select {
	case bashNotifyQ.kick <- struct{}{}:
	default:
	}
}

func bashNotifyWorker() {
	for range bashNotifyQ.kick {
		for {
			bashNotifyQ.Lock()
			if len(bashNotifyQ.q) == 0 {
				bashNotifyQ.Unlock()
				break
			}
			f := bashNotifyQ.q[0]
			bashNotifyQ.q = bashNotifyQ.q[1:]
			bashNotifyQ.Unlock()
			f()
			bashNotifyQ.Lock()
			bashNotifyQ.pending--
			bashNotifyQ.Unlock()
		}
	}
}

// ---------------------------------------------------------------------------
// Foreground.

// bashSteerPoll is how often a foreground Bash command checks for a queued
// steering message (mirrors taskSteerPoll).
var bashSteerPoll = 250 * time.Millisecond

const bashOutputSteered = "The user sent a new message while you were waiting for this shell, so the wait ended early. The command is still running in the background. Read the user's new message and respond to it now; call BashOutput again later if you still need its output, or KillShell to stop it."

type bashFgOpts struct {
	timeout   time.Duration
	explicit  bool // an explicit timeout: no stall guard, no time-based auto-promotion
	command   string
	threadID  string
	notify    BashBridge
	onStream  func(stream int, text string)
	onPromote func() // the streamer stops before the shell is registered
	steered   func() bool
}

type bashFgResult struct {
	stdout, stderr  string
	exitCode        int
	durationMs      float64
	timedOut        bool
	promoted        *bashShell
	promotedBySteer bool
}

// runBashForeground is runForegroundCommand.
func runBashForeground(ctx context.Context, sp bashSpawn, o bashFgOpts) (*bashFgResult, error) {
	var out, errs strings.Builder
	var lastOutput atomic.Int64
	lastOutput.Store(time.Now().UnixNano())
	streaming := true
	p, err := startBashProc(sp, func(stream int, text string) {
		lastOutput.Store(time.Now().UnixNano())
		if stream == bashStdout {
			out.WriteString(text)
		} else {
			errs.WriteString(text)
		}
		if streaming && o.onStream != nil {
			o.onStream(stream, text)
		}
	})
	if err != nil {
		return nil, &nativeToolError{Msg: fmt.Sprintf("Failed to start shell %q (cwd: %s): %s", sp.label(), sp.cwd, spawnErrorText(sp.file, err))}
	}

	var timedOut, stalled, aborted, gaveUp bool
	var forceKill, exitGrace, giveUp <-chan time.Time
	deadline := time.Now().Add(o.timeout)
	timeoutT := time.NewTimer(o.timeout)
	defer timeoutT.Stop()
	var stallC, promoteC, steerC <-chan time.Time
	if !o.explicit {
		tick := time.NewTicker(bashStallCheck)
		defer tick.Stop()
		stallC = tick.C
		pt := time.NewTimer(bashAutoPromote)
		defer pt.Stop()
		promoteC = pt.C
	}
	if o.steered != nil {
		st := time.NewTicker(bashSteerPoll)
		defer st.Stop()
		steerC = st.C
	}
	done := ctx.Done()
	exited := p.exited
	startKill := func() {
		p.kill(syscall.SIGTERM)
		forceKill = time.After(bashForceKill)
	}
	promoteToBg := func(desc string, bySteer bool) (*bashFgResult, bool) {
		if aborted || timedOut || stalled {
			return nil, false
		}
		p.mu.Lock()
		if p.closedFlag {
			p.mu.Unlock()
			return nil, false
		}
		streaming = false
		var bgTimeout time.Duration
		if bySteer && o.explicit {
			if rem := time.Until(deadline); rem > 0 {
				bgTimeout = rem
			}
		} else if !o.explicit {
			bgTimeout = max(time.Millisecond, bashAutoPromotedMax-time.Since(p.start))
		}
		s := newBashShell(p, o.command, desc, o.threadID, o.notify, out.String(), errs.String(), bgTimeout)
		p.onData = s.append
		p.onClose = s.finalize
		p.mu.Unlock()
		return &bashFgResult{promoted: s, promotedBySteer: bySteer}, true
	}
loop:
	for {
		select {
		case <-p.closed:
			break loop
		case <-exited:
			exited = nil
			exitGrace = time.After(bashExitGrace)
		case <-exitGrace:
			break loop
		case <-giveUp:
			gaveUp = true
			break loop
		case <-timeoutT.C:
			timedOut = true
			startKill()
		case <-stallC:
			if time.Since(time.Unix(0, lastOutput.Load())) > bashStall {
				stalled = true
				startKill()
				stallC = nil
			}
		case <-done:
			done = nil
			if !aborted {
				aborted = true
				startKill()
			}
		case <-forceKill:
			forceKill = nil
			p.kill(syscall.SIGKILL)
			giveUp = time.After(bashKillGiveUp)
		case <-promoteC:
			promoteC = nil
			desc := "[auto-promoted to background after " + jsjson.FormatNumber(jsRound(time.Since(p.start).Seconds())) + "s]"
			if res, ok := promoteToBg(desc, false); ok {
				return res, nil
			}
		case <-steerC:
			if !o.steered() {
				continue
			}
			desc := "[moved to background on user steer after " + jsjson.FormatNumber(jsRound(time.Since(p.start).Seconds())) + "s]"
			if res, ok := promoteToBg(desc, true); ok {
				return res, nil
			}
		}
	}
	p.mu.Lock()
	p.onData = nil
	stdout, stderr := out.String(), errs.String()
	p.mu.Unlock()
	if stalled {
		stderr += "\n[alma] Process killed: no output for 90s (likely waiting for interactive input that cannot be provided)"
	}
	if aborted {
		stderr += "\n[alma] Process killed: the caller aborted (generation stopped or the requesting sandbox timed out)"
	}
	if gaveUp {
		stderr += "\n[alma] The process did not exit after it was killed; this call returned without it"
	}
	code := 1
	select {
	case <-p.exited:
	default:
	}
	if p.exitCode != nil && isClosedChan(p.exited) {
		code = *p.exitCode
	} else if timedOut {
		code = 124
	} else if stalled || aborted {
		code = 125
	}
	return &bashFgResult{stdout: stdout, stderr: stderr, exitCode: code, durationMs: jsRound(float64(time.Since(p.start).Microseconds()) / 1000),
		timedOut: timedOut || stalled || aborted}, nil
}

func isClosedChan(c chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

func spawnErrorText(file string, err error) string {
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
		return "spawn " + file + " ENOENT"
	}
	return err.Error()
}

// bashStreamer is bash.ts's 50ms throttle of the live output.
type bashStreamer struct {
	mu       sync.Mutex
	out, err strings.Builder
	kick     chan struct{}
	stop     chan struct{}
	done     chan struct{}
	send     func(stdout, stderr string)
}

func newBashStreamer(send func(stdout, stderr string)) *bashStreamer {
	s := &bashStreamer{kick: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}), send: send}
	go s.run()
	return s
}

func (s *bashStreamer) push(stream int, text string) {
	s.mu.Lock()
	if stream == bashStdout {
		s.out.WriteString(text)
	} else {
		s.err.WriteString(text)
	}
	s.mu.Unlock()
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

func (s *bashStreamer) flush() {
	s.mu.Lock()
	o, e := s.out.String(), s.err.String()
	s.out.Reset()
	s.err.Reset()
	s.mu.Unlock()
	if o != "" || e != "" {
		s.send(o, e)
	}
}

func (s *bashStreamer) run() {
	defer close(s.done)
	for {
		select {
		case <-s.kick:
			t := time.NewTimer(bashStreamThrottleMs * time.Millisecond)
			select {
			case <-t.C:
			case <-s.stop:
				t.Stop()
				s.flush()
				return
			}
			s.flush()
		case <-s.stop:
			s.flush()
			return
		}
	}
}

// close flushes what is buffered and waits for it to be sent.
func (s *bashStreamer) close() {
	close(s.stop)
	<-s.done
}

// ---------------------------------------------------------------------------
// The tools.

var prURLRe = lazyre.New(`https://github\.com/[^/]+/[^/]+/pull/(\d+)`)

func bashBackgroundResult(s *bashShell, notice string) *jsjson.Object {
	o := jsjson.NewObject()
	o.Set("bash_id", s.id)
	o.Set("command", s.command)
	o.Set("description", s.description)
	o.Set("background", true)
	o.Set("startedAt", jsISOTime(s.start))
	o.Set("status", "running")
	o.Set("completed", false)
	o.Set("notice", notice)
	return o
}

// bashGate is the approval gate (bashApprovalGate): Go's (bash_gate.go)
// when the turn allows it, else Node's, unless quickLocalAnalysis waves the
// command through.
func (t *turn) bashGate(ctx context.Context, b BashBridge, command, root, toolCallID string) error {
	if bashSkipsGate(command, root, t.bashExtraRoots(ctx, root)) {
		return nil
	}
	why := "gate off"
	if t.bashGateInGo() {
		err := t.bashGateGo(ctx, b, command, root, toolCallID)
		if !errors.Is(err, errBashGateNode) {
			return err
		}
		why = "gate"
		if w := nodeWhyOf(err); w != "" {
			why += ": " + w
		}
	}
	if t.nodeLess() {
		return fallbackBecause(why) // G28a: Node's gate has no turn here; Node runs the call
	}
	resp, err := b.TurnBash(ctx, nodebridge.TurnBashRequest{Op: "gate", TurnID: t.p.TurnID, ToolCallID: toolCallID, Command: command, Cwd: root})
	if err != nil {
		if ctx.Err() != nil {
			return &nativeToolError{Msg: "Generation stopped"}
		}
		return &nativeToolError{Msg: err.Error()}
	}
	if d, ok := decodeOrNil(resp.ApprovalDecision).(*jsjson.Object); ok && d != nil {
		t.mu.Lock()
		t.approvals[toolCallID] = d
		t.mu.Unlock()
	}
	if resp.Aborted {
		return &nativeToolError{Msg: "Generation stopped", Aborted: true}
	}
	if resp.Error != "" {
		return &nativeToolError{Msg: resp.Error}
	}
	return nil
}

func (t *turn) bashEnd(ctx context.Context, b BashBridge, toolCallID string) {
	c, cancel := context.WithTimeout(ctx, bridgeCallTimeout)
	defer cancel()
	if resp, err := b.TurnBash(c, nodebridge.TurnBashRequest{Op: "end", TurnID: t.p.TurnID, ToolCallID: toolCallID}); err == nil {
		t.setInjected(resp.InjectedParts)
	}
}

func (t *turn) messageStorageID() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.storageID
}

// nativeBash is bash.ts execute. remote is set in a remote (ssh) workspace
// (native_remote_bash.go): it builds the ssh spawn, and cfg is nil.
func (t *turn) nativeBash(ctx context.Context, b BashBridge, cfg *nodebridge.TurnNativeBash, root string, in *jsjson.Object, toolCallID string,
	remote func(command string) bashSpawn) (any, error) {
	spawn := func(command string, extra map[string]string) bashSpawn {
		return newBashSpawn(cfg, root, command, extra)
	}
	if remote != nil {
		// buildShellSpawn's remote branch forwards no ALMA_* extras.
		spawn = func(command string, _ map[string]string) bashSpawn { return remote(command) }
	}
	command := in.GetString("command")
	description := in.GetString("description")
	var explicit float64
	if v, ok := in.Get("timeout_ms"); ok {
		if n, ok := v.(float64); ok && n > 0 {
			explicit = n
		}
	}
	// G222: a lead chat's own shell runs only `alma` and text filters
	// (bash.ts leadBashGate, before the approval gate; a subagent's is not
	// the chat's).
	if t.bashCtx == nil && t.r.LeadBash != nil {
		if d := t.r.LeadBash(t.p.ThreadID, command); d != "" {
			return nil, &nativeToolError{Msg: d}
		}
	}
	bg, _ := in.Get("run_in_background")
	if bg == true && t.nodeLess() && t.bashCtx == nil && t.r.BgShells == nil {
		// G28a: a background shell's completion resumes the thread from
		// Node's shell bookkeeping; Node runs it unless Go keeps that
		// (G28b, Runner.BgShells).
		return nil, fallbackBecause("background shell")
	}
	if err := t.bashGate(ctx, b, command, root, toolCallID); err != nil {
		return nil, err
	}
	// threadID resumes the thread when a shell finishes (a subagent's shells
	// do not: bash.ts resumeThreadId); envThread and envMessage are the tool
	// context's thread and message (ALMA_THREAD_ID, ALMA_MESSAGE_ID, PRs).
	threadID, envThread, envMessage := t.p.ThreadID, t.p.ThreadID, t.messageStorageID()
	if c := t.bashCtx; c != nil {
		threadID, envThread, envMessage = "", c.ThreadID, c.MessageID
	}

	if bg == true {
		s, err := startBashBackground(spawn(command, nil), command, description, threadID, b, time.Duration(explicit)*time.Millisecond)
		if err != nil {
			return nil, err
		}
		return bashBackgroundResult(s, "Started in the background — it is RUNNING and has NOT finished. "+
			`Do not report it as complete; use BashOutput with bash_id="`+s.id+`" to wait for its output and confirm it has exited. `+
			"BashOutput waits up to 30s by default; use block=false only for progress checks. Do not rapidly poll or use TaskOutput for a shell. "+
			"If no other work remains, you may end the turn; completion will resume this thread."), nil
	}

	extra := map[string]string{}
	effective := command
	if remote == nil && envThread != "" {
		extra["ALMA_THREAD_ID"] = envThread
		if envMessage != "" {
			extra["ALMA_MESSAGE_ID"] = envMessage
		}
		if toolCallID != "" {
			extra["ALMA_TOOL_CALL_ID"] = toolCallID
		}
		if cfg.ChatID != "" && !t.sentFromApp() {
			extra["ALMA_CHAT_ID"] = cfg.ChatID
		}
	}
	// RTK is off in a remote workspace (rtkBridge.ts: getWorkspaceHostId()).
	if remote == nil {
		effective = rtkApplyFull(cfg.Rtk, command)
		if effective != command || rtkPrefixed(cfg.Rtk, effective) {
			extra["RTK_DB_PATH"] = cfg.Rtk.DBPath
		}
	}
	timeout := float64(bashDefaultTimeoutMs)
	if explicit > 0 {
		timeout = explicit
	}
	streamer := newBashStreamer(func(stdout, stderr string) {
		t.resetWatchdog()
		c, cancel := context.WithTimeout(t.ctx, bridgeCallTimeout)
		defer cancel()
		_, _ = b.TurnBash(c, nodebridge.TurnBashRequest{Op: "stream", TurnID: t.p.TurnID, ToolCallID: toolCallID, Stdout: stdout, Stderr: stderr})
	})
	var fgSteered func() bool
	if t.bashCtx == nil && !(t.nodeLess() && t.r.BgShells == nil) {
		if sp := t.steerPending(); sp != nil {
			fgSteered = func() bool { return !t.isAborted() && sp() }
		}
	}
	res, err := runBashForeground(ctx, spawn(effective, extra), bashFgOpts{
		timeout: time.Duration(timeout) * time.Millisecond, explicit: explicit > 0, command: effective, threadID: threadID, notify: b,
		onStream: streamer.push, steered: fgSteered,
	})
	streamer.close()
	if err != nil {
		return nil, err
	}
	defer t.bashEnd(ctx, b, toolCallID)
	if s := res.promoted; s != nil {
		if res.promotedBySteer {
			return bashBackgroundResult(s, "The user sent a new message while this command was running, so it was moved to the background to let you read and respond to the user now. "+
				`It is STILL RUNNING (bash_id="`+s.id+`") and has NOT finished — do NOT tell the user it completed. `+
				`Read the user's new message first; if you need to stop this command call KillShell(shell_id="`+s.id+`"), or call BashOutput(bash_id="`+s.id+`") later to check its output.`), nil
		}
		return bashBackgroundResult(s, "This command was not given a `timeout_ms`, exceeded "+strconv.Itoa(bashAutoPromoteMs/1000)+"s, and was automatically moved to the background. "+
			"It is STILL RUNNING and has NOT finished — do NOT tell the user it completed. "+
			"It is stopped once it has run "+strconv.Itoa(bashAutoPromotedMaxMs/60_000)+" minutes in all; work that needs longer belongs in run_in_background. "+
			`Wait using BashOutput with bash_id="`+s.id+`" (default bounded blocking read, not rapid polling or TaskOutput) to read its output and confirm it has exited; `+
			"only report completion once BashOutput shows the process has actually exited. "+
			"To block until it is done instead of polling, run a waiting command WITH an explicit `timeout_ms` — an explicit limit is honoured in the foreground and is not promoted."), nil
	}
	if remote == nil && res.exitCode == 0 && prURLRe.MatchString(res.stdout+"\n"+res.stderr) {
		req := nodebridge.TurnBashRequest{Op: "pr", Stdout: res.stdout, Stderr: res.stderr, Cwd: root, ThreadID: envThread}
		if h := t.r.BashPR; h != nil {
			// G30: Go detects and persists it; what Go leaves goes to Node.
			go func() {
				c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				if !h(c, req) {
					bashNotify(b, req)
				}
			}()
		} else {
			bashNotify(b, req)
		}
	}
	stdout, outElided := clipOutputForModel(res.stdout)
	stderr, errElided := clipOutputForModel(res.stderr)
	o := jsjson.NewObject()
	o.Set("stdout", stdout)
	o.Set("stderr", stderr)
	o.Set("stdoutComplete", outElided == 0)
	o.Set("stderrComplete", errElided == 0)
	o.Set("exitCode", float64(res.exitCode))
	o.Set("durationMs", res.durationMs)
	o.Set("timedOut", res.timedOut)
	o.Set("cwd", root)
	o.Set("background", false)
	return o, nil
}

// nativeBashOutput is bashOutput.ts execute; errNativeFallback for a shell
// Go does not own.
func (t *turn) nativeBashOutput(ctx context.Context, b BashBridge, in *jsjson.Object) (any, error) {
	id := in.GetString("bash_id")
	s := getBashShell(id)
	if s == nil {
		return nil, errNativeFallback
	}
	block := true
	if v, ok := in.Get("block"); ok && v == false {
		block = false
	}
	wait := float64(bashOutputDefaultWaitMs)
	if v, ok := in.Get("timeout"); ok {
		if n, ok := v.(float64); ok {
			wait = n
		}
	}
	if !block {
		wait = 0
	}
	if ctx.Err() != nil {
		return nil, &nativeToolError{Msg: "This operation was aborted"}
	}
	steeredCut := false
	if wait > 0 {
		s.mu.Lock()
		finished := s.finished
		s.mu.Unlock()
		if !finished {
			var waitSteered func() bool
			if t.bashCtx == nil {
				if sp := t.steerPending(); sp != nil {
					waitSteered = func() bool { return !t.isAborted() && sp() }
				}
			}
			steeredCut = waitUnlessSteered(ctx, waitSteered, func(c context.Context) {
				timer := time.NewTimer(time.Duration(wait) * time.Millisecond)
				defer timer.Stop()
				select {
				case <-s.done:
				case <-timer.C:
				case <-c.Done():
				}
			})
			if ctx.Err() != nil {
				return nil, &nativeToolError{Msg: "This operation was aborted"}
			}
		}
	}
	snap := s.snapshot()
	outText, errText := snap.stdout, snap.stderr
	if filter := in.GetString("filter"); filter != "" {
		if texts, ok := bashFilterGo(filter, outText, errText); ok {
			outText, errText = texts[0], texts[1] // G30: Go's, no Node
		} else {
			c, cancel := context.WithTimeout(ctx, bridgeCallTimeout)
			resp, err := b.TurnBash(c, nodebridge.TurnBashRequest{Op: "filter", Filter: filter, Texts: []string{outText, errText}})
			cancel()
			if err != nil {
				return nil, fallbackBecause("output filter")
			}
			if resp.Error != "" {
				return nil, &nativeToolError{Msg: resp.Error}
			}
			if len(resp.Texts) != 2 {
				return nil, fallbackBecause("output filter")
			}
			outText, errText = resp.Texts[0], resp.Texts[1]
		}
	}
	prepare := func(raw string, overflowed bool, stream string) (string, bool) {
		clipped, elided := clipOutputForModel(raw)
		prefix := ""
		if overflowed {
			prefix = bufferOverflowNotice(stream)
		}
		return prefix + clipped, !overflowed && elided == 0
	}
	stdout, outComplete := prepare(outText, snap.outTrunc, "stdout")
	stderr, errComplete := prepare(errText, snap.errTrunc, "stderr")
	s.mu.Lock()
	s.readOut, s.readErr = s.outLen, s.errLen
	s.mu.Unlock()
	if !snap.running {
		bashNotify(b, nodebridge.TurnBashRequest{Op: "consumed", ID: id})
	}
	o := jsjson.NewObject()
	o.Set("bash_id", id)
	o.Set("stdout", stdout)
	o.Set("stderr", stderr)
	o.Set("stdoutTruncated", !outComplete)
	o.Set("stderrTruncated", !errComplete)
	o.Set("running", snap.running)
	if snap.exitCode != nil {
		o.Set("exitCode", float64(*snap.exitCode))
	} else {
		o.Set("exitCode", nil)
	}
	if snap.signal != "" {
		o.Set("signal", snap.signal)
	} else {
		o.Set("signal", nil)
	}
	o.Set("startedAt", snap.startedAt)
	if snap.finishedAt != "" {
		o.Set("finishedAt", snap.finishedAt)
	} else {
		o.Set("finishedAt", nil)
	}
	o.Set("timedOut", snap.timedOut)
	if steeredCut && snap.running {
		o.Set("steered", true)
		o.Set("notice", bashOutputSteered)
	}
	return o, nil
}

// nativeKillShell is killShell.ts execute (shellManager.ts killShell).
func nativeKillShell(in *jsjson.Object) (any, error) {
	id := in.GetString("shell_id")
	s := getBashShell(id)
	if s == nil {
		return nil, errNativeFallback
	}
	o := jsjson.NewObject()
	o.Set("shell_id", id)
	s.mu.Lock()
	if s.finished {
		sig := s.signal
		s.mu.Unlock()
		o.Set("killed", false)
		if sig != "" {
			o.Set("signal", sig)
		} else {
			o.Set("signal", nil)
		}
		return o, nil
	}
	escalate := s.killRequested
	s.killRequested = true
	s.mu.Unlock()
	sig, name := syscall.SIGTERM, "SIGTERM"
	if escalate {
		sig, name = syscall.SIGKILL, "SIGKILL"
	}
	s.proc.kill(sig)
	s.forceKillLater()
	o.Set("killed", true)
	o.Set("signal", name)
	return o, nil
}

// RunningBackgroundShells is countRunningBackgroundShells for Go's own
// shells (goBackgroundShells: "shell-start" to "shell-end"), for run-status
// while Node is idle.
func RunningBackgroundShells(threadID string) int {
	bashShells.Lock()
	all := make([]*bashShell, 0, len(bashShells.m))
	for _, s := range bashShells.m {
		if s.threadID == threadID {
			all = append(all, s)
		}
	}
	bashShells.Unlock()
	n := 0
	for _, s := range all {
		s.mu.Lock()
		if !s.finished {
			n++
		}
		s.mu.Unlock()
	}
	return n
}

// redactStoredSecrets is secretsService.redactSecretValues (G332): each
// value of 6 or more UTF-16 units, in the table's order, replaced by
// [REDACTED:NAME].
func redactStoredSecrets(vals []nodebridge.TurnSecret, text string) string {
	if text == "" {
		return text
	}
	for _, s := range vals {
		if len(utf16.Encode([]rune(s.Value))) < 6 {
			continue
		}
		if strings.Contains(text, s.Value) {
			text = strings.ReplaceAll(text, s.Value, "[REDACTED:"+s.Name+"]")
		}
	}
	return text
}
