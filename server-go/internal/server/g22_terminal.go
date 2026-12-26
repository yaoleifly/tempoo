package server

// G22: the terminal "spec" op (goTerminalBridge.ts spec()) while the lazy
// Node child is idle, so opening a terminal tab or an agent's exec session
// does not boot Node. A Node booted now would answer with:
//   - the workspace (getWorkspaceById) or, for exec, the thread's;
//   - the shell: settings terminal.shell resolved as resolveTerminalShell
//     does (a tab the user opens), else getPosixShell;
//   - the env: its own process.env (the child's environment as Go starts
//     it, after server-entry.ts and server.ts set and delete their keys)
//     through terminalEnv(), then node-pty's PWD and TERM;
//   - the cwd: the workspace path, else its own cwd.
// The session's terminal_created / terminal_closed then go out from Go
// (terminal.Manager.Broadcast) and Node's mirror gets the session once it
// is up (Resync). Only ALMA_LISTEN_PORT, the port a Node child would have
// been given, is not in Go's env; on macOS the env has the
// __CF_USER_TEXT_ENCODING CoreFoundation sets in a Node. G439: Windows too
// (getShellInfo's shell, terminal.shell found with PATHEXT, the cwd
// resolved, no PWD). A remote workspace, an id that is not a string, a
// bundle with no version line, a LANG with a line break, an unreadable
// ~/.CFUserTextEncoding, and on Windows a UNC or relative workspace path
// go to Node, with the reason in the wake. Kill switch ALMA_NODE_GEN_LAZY_TERMSPEC=1 (on Windows also
// ALMA_NODE_WIN_SHELL=1).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	osuser "os/user"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

func (s *Server) termIdle() bool { return s.idleFor("TERMSPEC") }

func (s *Server) termBroadcast(typ string, data any) {
	if err := s.Bridge.ThreadSync(context.Background(), typ, data); err != nil {
		log.Printf("[terminal] %s: %v", typ, err)
	}
}

func (s *Server) termSpecIdle(ctx context.Context, kind string, workspaceID, threadID any) (*jsonx.Object, string) {
	if !s.termIdle() {
		return nil, ""
	}
	win := runtime.GOOS == "windows"
	if win && os.Getenv("ALMA_NODE_WIN_SHELL") == "1" {
		return nil, "windows shell switched off"
	}
	db := s.DB()
	if db == nil {
		return nil, "no database"
	}
	errOut := func(status int, msg string) (*jsonx.Object, string) {
		b := jsonx.NewObject()
		b.Set("error", msg)
		o := jsonx.NewObject()
		o.Set("status", float64(status)) // a JSON number, as routeExec reads it
		o.Set("body", b)
		return o, ""
	}
	wid := workspaceID
	if kind != "create" {
		// execTerminal without a sessionId: the workspace, or the thread's.
		if !jsonx.Truthy(wid) && jsonx.Truthy(threadID) {
			tid, ok := threadID.(string)
			if !ok {
				return nil, "thread id"
			}
			var w sql.NullString
			switch err := db.QueryRowContext(ctx, `SELECT workspace_id FROM chat_threads WHERE id = ?`, tid).Scan(&w); {
			case errors.Is(err, sql.ErrNoRows):
			case err != nil:
				return nil, "thread lookup"
			default:
				if w.Valid {
					wid = w.String
				}
			}
		}
		if !jsonx.Truthy(wid) {
			return errOut(400, "Provide sessionId, workspaceId, or a threadId whose thread has a workspace")
		}
	}
	id, ok := wid.(string)
	if !ok {
		return nil, "workspace id"
	}
	var wsPath string
	var remote sql.NullString
	switch err := db.QueryRowContext(ctx, `SELECT path, remote_host_id FROM workspaces WHERE id = ?`, id).Scan(&wsPath, &remote); {
	case errors.Is(err, sql.ErrNoRows):
		if kind == "create" {
			o := jsonx.NewObject()
			o.Set("notFound", true)
			return o, ""
		}
		return errOut(404, "Workspace "+id+" not found")
	case err != nil:
		return nil, "workspace lookup"
	}
	if remote.Valid && remote.String != "" {
		return nil, "remote workspace" // buildRemoteTerminalArgs: Node's
	}
	nodeEnv := s.nodeProcessEnv
	if win {
		nodeEnv = s.nodeProcessEnvWin
	}
	env, ok := nodeEnv()
	if !ok {
		return nil, "node env"
	}
	var shell, cwd string
	if win {
		// G439: spawn() on win32. The shell is getShellInfo's (G292) and
		// node-pty resolves the cwd; it adds no PWD or TERM of its own.
		info, ok := s.winShellInfo(ctx)
		if !ok {
			return nil, "windows shell settings"
		}
		shell = info.Path
		if kind == "create" {
			shell = getTerminalShell(env, s.terminalShellPref(ctx, db), shell)
		}
		if shell == "" {
			shell = "cmd.exe"
		}
		if cwd, ok = win32ResolveCwd(wsPath); !ok {
			return nil, "workspace path"
		}
	} else {
		if kind == "create" {
			shell = getTerminalShell(env, s.terminalShellPref(ctx, db), userShell(env))
		} else {
			shell = posixShell(env)
		}
		if shell == "" {
			shell = "sh"
		}
		cwd = wsPath
		if cwd == "" {
			wd, err := os.Getwd()
			if err != nil {
				return nil, "working dir"
			}
			if wd, err = filepath.EvalSymlinks(wd); err != nil { // getcwd(3) is physical
				return nil, "working dir"
			}
			cwd = wd
		}
	}
	if !terminalEnv(env) {
		return nil, "lang line break"
	}
	if !win {
		env.set("PWD", cwd)
		env.set("TERM", "xterm-256color")
	}
	pairs := make([]any, 0, len(env.keys))
	for _, k := range env.keys {
		pairs = append(pairs, k+"="+env.m[k])
	}
	spec := jsonx.NewObject()
	spec.Set("file", shell)
	spec.Set("args", []any{})
	spec.Set("cwd", cwd)
	spec.Set("env", pairs)
	o := jsonx.NewObject()
	o.Set("workspaceId", wid)
	o.Set("remote", false)
	o.Set("spec", spec)
	return o, ""
}

// orderedEnv is process.env as Object.keys lists it.
type orderedEnv struct {
	keys []string
	m    map[string]string
}

func (e *orderedEnv) get(k string) string { return e.m[k] }

func (e *orderedEnv) set(k, v string) {
	if _, ok := e.m[k]; !ok {
		e.keys = append(e.keys, k)
	}
	e.m[k] = v
}

func (e *orderedEnv) del(k string) {
	if _, ok := e.m[k]; !ok {
		return
	}
	delete(e.m, k)
	for i, x := range e.keys {
		if x == k {
			e.keys = append(e.keys[:i:i], e.keys[i+1:]...)
			break
		}
	}
}

// nodeDeletedEnv are the keys server.ts reads and deletes at load (its
// top-level `delete process.env.X`, in order; TestNodeDeletedEnvMirrors
// keeps the list in step with electron/server.ts).
var nodeDeletedEnv = []string{
	"ALMA_GO_BRIDGE_SECRET", "ALMA_GO_MCP_URL", "ALMA_GO_CRON_URL",
	"ALMA_GO_HEARTBEAT_URL", "ALMA_GO_TERMINAL_URL", "ALMA_GO_EMAIL_URL",
	"ALMA_GO_PLUGIN_SET_URL", "ALMA_GO_HERDR_CALL_URL",
	"ALMA_GO_SETTINGS_WS_URL", "ALMA_GO_PROVIDERS_WS_URL",
	"ALMA_GO_CLAUDE_SUB_URL", "ALMA_GO_COPILOT_URL",
	"ALMA_GO_REARVIEW_URL", "ALMA_GO_MOBILE_RELAY_URL",
	"ALMA_GO_RELAY_SYNC", "ALMA_GO_TEAM_HOST_URL",
	"ALMA_GO_TELEGRAM_URL", "ALMA_GO_TELEGRAM_BRAIN",
	"ALMA_GO_TELEGRAM_BOT", "ALMA_GO_DISCORD_URL",
	"ALMA_GO_DISCORD_BRAIN", "ALMA_GO_FEISHU_URL",
	"ALMA_GO_FEISHU_BRAIN", "ALMA_GO_FEISHU_BOT", "ALMA_GO_DISCORD_BOT",
	"ALMA_GO_WEIXIN_URL", "ALMA_GO_WEIXIN_BRAIN", "ALMA_GO_WEIXIN_OWNED",
	"ALMA_GO_CRYSTAL_URL", "ALMA_GO_BRIEFS_URL", "ALMA_GO_RECIPES_URL",
	"ALMA_GO_GOAL_URL", "ALMA_GO_PERSONAL_URL",
	"ALMA_GO_MAC_NOTIFICATIONS", "ALMA_GO_ACTIVITY_URL",
	"ALMA_GO_REFS_URL", "ALMA_GO_QUESTIONS_URL",
	"ALMA_GO_TOOL_APPROVAL_URL", "ALMA_GO_SUBAGENT_URL",
	"ALMA_GO_COMPACT_URL", "ALMA_GO_TASKS_URL", "ALMA_GO_TASKS_STORE",
	"ALMA_GO_SHELLS_URL", "ALMA_GO_TOOL_ANALYSIS_URL",
	"ALMA_GO_SKILL_ANALYSIS_URL", "ALMA_GO_PERSONA_URL",
	"ALMA_GO_MOOD_URL", "ALMA_GO_TURN_PROMPT_URL",
	"ALMA_GO_TURN_GUIDE_URL", "ALMA_GO_TURN_PROVIDER_OPTIONS_URL",
	"ALMA_GO_TURN_MAX_OUTPUT_TOKENS_URL",
	"ALMA_GO_TURN_ATTEMPT_COMPLETION_URL", "ALMA_GO_TURN_HISTORY_URL",
	"ALMA_GO_TURN_HUMMINGBIRD_URL", "ALMA_GO_TURN_COMPACT_DECIDE_URL",
	"ALMA_GO_THINKING_LEDGER_URL", "ALMA_GO_PTC_STATS_URL",
	"ALMA_GO_COMPACT_PERSIST_URL", "ALMA_GO_TURN_STOP_GATE_URL",
	"ALMA_GO_TURN_ACTIVITY_URL", "ALMA_GO_TURN_PROMPT_CACHE",
	"ALMA_GO_TURN_THOUGHT_SIGNATURES", "ALMA_GO_TURN_CONTEXTS",
	"ALMA_GO_TURN_MAX_OUTPUT_IN_RUNNER",
	"ALMA_GO_TURN_PROVIDER_OPTIONS_IN_RUNNER",
	"ALMA_GO_TURN_HISTORY_IN_RUNNER", "ALMA_GO_TURN_HISTORY_IMAGES", "ALMA_GO_TURN_HISTORY_FILES",
	"ALMA_GO_TURN_SYSTEM_PROMPT_IN_RUNNER",
	"ALMA_GO_TURN_PRESEND_COMPACT_IN_RUNNER",
	"ALMA_GO_TURN_PRESEND_READ", "ALMA_GO_TURN_ANALYSES",
	"ALMA_GO_TURN_TOOLS", "ALMA_GO_TURN_PROMPT_BODY",
	"ALMA_GO_PREPARE_FRAMES", "ALMA_GO_TURN_TOOL_CATALOG_IN_RUNNER",
	"ALMA_GO_TURN_AI_MODEL", "ALMA_GO_TURN_CHANNEL_URL",
	"ALMA_GO_TURN_SKILLS_URL", "ALMA_GO_TURN_TOOLS_KEYS_URL",
	"ALMA_GO_TURN_TOOLS_CATALOG_URL", "ALMA_GO_TURN_PROJECT_URL",
	"ALMA_GO_TITLE_URL", "ALMA_GO_SLUG_URL", "ALMA_GO_SNAPSHOT_URL",
	"ALMA_GO_WORKTREE_URL", "ALMA_GO_IMAGE_GEN_URL",
	"ALMA_GO_TURN_REFS_URL", "ALMA_GO_TASK_RESOLVE_URL",
	"ALMA_GO_MEMORY_RETRIEVAL_URL", "ALMA_GO_ACP_URL",
	"ALMA_GO_CHROME_RELAY_URL", "ALMA_GO_IAB_HOST_URL",
	"ALMA_GO_ARCHIVE_URL", "ALMA_GO_USAGE_MIGRATION",
	"ALMA_GO_GATEWAY_LIMITS", "ALMA_GO_MEMORY_SLEEP",
	"ALMA_GO_THREAD_AUTO_ARCHIVE", "ALMA_GO_WORKTREE_CLEANUP",
	"ALMA_GO_PLUGIN_UPDATES", "ALMA_GO_SYSTEM_PROXY_URL",
}

// nodeProcessEnv is a booted Node child's process.env: the environment Go
// starts it with (exec's last value of a key wins, in its place), then
// server-entry.ts (ALMA_HEADLESS, the watchdog flag dropped, ALMA_VERSION
// and ALMA_WEB_DIR when unset), then server.ts's deletes. ok=false when the
// version a bundle without "// alma-version:" would set is unknown.
func (s *Server) nodeProcessEnv() (*orderedEnv, bool) {
	all := append(append([]string(nil), s.nodeEnv...), "ALMA_STDIN_WATCHDOG=1")
	last := map[string]int{}
	for i, kv := range all {
		k, _, _ := strings.Cut(kv, "=")
		last[k] = i
	}
	e := &orderedEnv{m: map[string]string{}}
	for i, kv := range all {
		k, v, _ := strings.Cut(kv, "=")
		if last[k] == i {
			e.keys = append(e.keys, k)
			e.m[k] = v
		}
	}
	e.set("ALMA_HEADLESS", "1")
	if e.get("ALMA_STDIN_WATCHDOG") == "1" {
		e.del("ALMA_STDIN_WATCHDOG")
	}
	if e.get("ALMA_VERSION") == "" {
		v := bundleVersion(s.nodeScript)
		if v == "" {
			return nil, false
		}
		e.set("ALMA_VERSION", v)
	}
	if e.get("ALMA_WEB_DIR") == "" {
		p, ok := s.nodePaths()
		if !ok {
			return nil, false
		}
		if p.ResourcesPath != "" {
			if _, err := os.Stat(filepath.Join(p.ResourcesPath, "web", "index.html")); err == nil {
				e.set("ALMA_WEB_DIR", filepath.Join(p.ResourcesPath, "web"))
			}
		}
	}
	for _, k := range nodeDeletedEnv {
		e.del(k)
	}
	// The package launcher's wiring, which headless/self-update.ts reads and
	// deletes when server-entry.ts loads it.
	e.del("ALMA_SERVER_VERSIONS")
	e.del("ALMA_SERVER_HOME")
	// headless/electron-shim.ts's createSafeStorage(process.env) takes the
	// keychain keys out at load (safe-storage.ts takeKey).
	e.del("ALMA_SAFE_STORAGE_KEY")
	e.del("ALMA_SAFE_STORAGE_ELECTRON_KEY")
	e.del("ALMA_SAFE_STORAGE_ELECTRON_CBC_KEY")
	// Daemon markers are consumed at startup by Go and Node (APIServer ctor).
	e.del("ALMA_DAEMON")
	e.del("ALMA_KEYCHAIN_SERVICE")
	if runtime.GOOS == "darwin" && e.get("__CF_USER_TEXT_ENCODING") == "" {
		v, ok := cfUserTextEncoding()
		if !ok {
			return nil, false
		}
		e.set("__CF_USER_TEXT_ENCODING", v)
	}
	return e, true
}

// cfUserTextEncoding is the __CF_USER_TEXT_ENCODING CoreFoundation puts in
// a macOS Node's process.env at load when its parent had none (a Go server
// started from a shell, not from the app): the uid and the account's
// ~/.CFUserTextEncoding (its passwd home, not $HOME). false when that
// file or home can't be read, where CF's fallback is the language's.
func cfUserTextEncoding() (string, bool) {
	uid := os.Getuid()
	u, err := osuser.LookupId(strconv.Itoa(uid))
	if err != nil || u.HomeDir == "" {
		return "", false
	}
	b, err := os.ReadFile(filepath.Join(u.HomeDir, ".CFUserTextEncoding"))
	if err != nil {
		return "", false
	}
	return formatCFUserTextEncoding(uid, string(b))
}

func formatCFUserTextEncoding(uid int, file string) (string, bool) {
	enc, region, ok := strings.Cut(strings.TrimSpace(file), ":")
	if !ok {
		return "", false
	}
	e, err1 := strconv.ParseUint(enc, 0, 32)
	r, err2 := strconv.ParseUint(region, 0, 32)
	if err1 != nil || err2 != nil {
		return "", false
	}
	return fmt.Sprintf("0x%X:0x%X:0x%X", uid, e, r), true
}

var (
	langUTF8   = lazyre.New(`(?i)utf-?8`)
	langPrefix = lazyre.New(`^[a-z]{2,3}_[A-Z]{2}`)
)

// terminalEnv is terminalEnv.ts in place; false for a LANG its regexps
// would read across a line break.
func terminalEnv(e *orderedEnv) bool {
	e.set("TERM", "xterm-256color")
	if e.get("LC_ALL") != "" {
		return true
	}
	ctype := e.get("LC_CTYPE")
	if ctype == "" {
		ctype = e.get("LANG")
	}
	if langUTF8.MatchString(ctype) {
		return true
	}
	lang := "en_US"
	if l := e.get("LANG"); l != "" && langPrefix.MatchString(l) {
		if strings.ContainsAny(l, "\n\r  ") {
			return false
		}
		if i := strings.IndexByte(l, '.'); i >= 0 {
			l = l[:i]
		}
		if i := strings.IndexByte(l, '@'); i >= 0 {
			l = l[:i]
		}
		lang = l
	}
	e.set("LANG", lang+".UTF-8")
	if e.get("LC_CTYPE") != "" {
		e.set("LC_CTYPE", lang+".UTF-8")
	}
	return true
}

// terminalShellPref is configureTerminalShell(settings.terminal.shell).
func (s *Server) terminalShellPref(ctx context.Context, db *sql.DB) string {
	var raw string
	if db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw) != nil {
		return ""
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return ""
	}
	o, _ := jsonx.AsObject(v)
	t, _ := jsonx.AsObject(o.Val("terminal"))
	if t == nil {
		return ""
	}
	p, _ := t.Val("shell").(string)
	return strings.TrimSpace(p)
}

var posixShells = map[string]bool{"bash": true, "zsh": true, "sh": true, "dash": true, "ksh": true, "mksh": true, "oksh": true, "ash": true, "yash": true, "posh": true}

// posixShell is getPosixShell (shellDetector.ts).
func posixShell(e *orderedEnv) string {
	sh := strings.TrimSpace(e.get("SHELL"))
	if sh != "" && posixShells[strings.TrimPrefix(path.Base(strings.TrimRight(sh, "/")), "-")] {
		return sh
	}
	for _, p := range []string{"/bin/bash", "/usr/bin/bash", "/usr/local/bin/bash", "/opt/homebrew/bin/bash"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "/bin/sh"
}

// userShell is getUserShell (shellDetector.ts): the shell a terminal tab a
// person opens runs with no terminal.shell — their own login shell, fish or
// nu included ($SHELL, else the account's), not posixShell's sh-syntax pick
// for the agent's commands, which gave a fish user macOS's bash 3.2
// (Discord: littlepoint).
func userShell(e *orderedEnv) string {
	if sh := strings.TrimSpace(e.get("SHELL")); sh != "" && path.IsAbs(sh) && isExecFile(sh) {
		return sh
	}
	if sh := accountShell(); sh != "" && isExecFile(sh) {
		return sh
	}
	return posixShell(e)
}

var accountShellOnce = sync.OnceValue(func() string {
	u, err := osuser.Current()
	if err != nil {
		return ""
	}
	if runtime.GOOS == "darwin" { // os.userInfo().shell: the directory's UserShell
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "/usr/bin/dscl", ".", "-read", "/Users/"+u.Username, "UserShell").Output()
		if err != nil {
			return ""
		}
		if f := strings.Fields(string(out)); len(f) == 2 && f[0] == "UserShell:" && path.IsAbs(f[1]) {
			return f[1]
		}
		return ""
	}
	b, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return ""
	}
	return passwdShell(string(b), u.Uid)
})

// accountShell is the login shell the account database holds ("" unknown).
func accountShell() string { return accountShellOnce() }

// passwdShell is the shell field of uid's /etc/passwd line.
func passwdShell(passwd, uid string) string {
	for _, line := range strings.Split(passwd, "\n") {
		f := strings.Split(strings.TrimSpace(line), ":")
		if len(f) == 7 && f[2] == uid && path.IsAbs(f[6]) {
			return f[6]
		}
	}
	return ""
}

var (
	warnedShellMu sync.Mutex
	warnedShell   string
	quotedShell   = lazyre.New(`^(["'])(.*)(["'])$`)
)

// getTerminalShell is shellDetector.ts's: terminal.shell when it resolves,
// else def (getInteractiveShell), with a warning once per bad value.
func getTerminalShell(e *orderedEnv, pref, def string) string {
	if pref != "" {
		if hit := resolveTerminalShell(e, pref); hit != "" {
			return hit
		}
		warnedShellMu.Lock()
		if warnedShell != pref {
			warnedShell = pref
			log.Printf("[Terminal] terminal.shell %q was not found or is not executable; using the default shell", pref)
		}
		warnedShellMu.Unlock()
	}
	return def
}

// resolveTerminalShell is shellDetector.ts's on this platform: "" for null.
func resolveTerminalShell(e *orderedEnv, pref string) string {
	p := strings.TrimSpace(pref)
	if m := quotedShell.FindStringSubmatch(p); m != nil && m[1] == m[3] && !strings.ContainsAny(m[2], "\n\r  ") {
		p = m[2]
	}
	if p == "" {
		return ""
	}
	win := runtime.GOOS == "windows"
	get := e.get
	if win {
		get = func(k string) string { return getFold(e, k) } // process.env: names are case-insensitive on win32
	}
	home := get("HOME")
	if home == "" {
		home = get("USERPROFILE")
	}
	if home != "" && (p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)) {
		p = home + p[1:]
	}
	if win {
		return resolveTerminalShellWin(get, p)
	}
	if strings.HasPrefix(p, "/") || strings.Contains(p, "/") {
		if strings.HasPrefix(p, "/") && isExecFile(p) {
			return p
		}
		return ""
	}
	pathVar, ok := e.m["PATH"]
	if !ok {
		pathVar = e.m["Path"]
	}
	for _, dir := range strings.Split(pathVar, ":") {
		if dir == "" {
			continue
		}
		if f := posixJoin(dir, p); isExecFile(f) {
			return f
		}
	}
	return ""
}

// posixJoin is path.posix.join for two non-empty parts.
func posixJoin(a, b string) string {
	j := path.Join(a, b)
	if strings.HasSuffix(b, "/") && !strings.HasSuffix(j, "/") {
		j += "/"
	}
	return j
}

// resolveTerminalShell's win32 half (G439): PATHEXT tried on a name with no
// extension, a path with a separator taken only when absolute, else each
// PATH entry; a hit is any file (isExecutableFile skips X_OK there).
func resolveTerminalShellWin(get func(string) string, p string) string {
	exts := []string{""}
	if win32Extname(p) == "" {
		pe := get("PATHEXT")
		if pe == "" {
			pe = ".COM;.EXE;.BAT;.CMD"
		}
		for _, x := range strings.Split(pe, ";") {
			if x != "" {
				exts = append(exts, strings.ToLower(x))
			}
		}
	}
	try := func(file string) string {
		for _, ext := range exts {
			if isExecFile(file + ext) {
				return file + ext
			}
		}
		return ""
	}
	if win32IsAbs(p) || strings.ContainsAny(p, `/\`) {
		if win32IsAbs(p) {
			return try(p)
		}
		return ""
	}
	for _, dir := range strings.Split(get("PATH"), ";") {
		if dir == "" {
			continue
		}
		if hit := try(win32Join(dir, p)); hit != "" {
			return hit
		}
	}
	return ""
}

func win32Sep(c byte) bool { return c == '/' || c == '\\' }

// win32IsAbs is path.win32.isAbsolute.
func win32IsAbs(p string) bool {
	if p == "" {
		return false
	}
	if win32Sep(p[0]) {
		return true
	}
	return len(p) > 2 && isDriveLetter(p[0]) && p[1] == ':' && win32Sep(p[2])
}

func isDriveLetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

// win32Extname is path.win32.extname.
func win32Extname(p string) string {
	if len(p) >= 2 && isDriveLetter(p[0]) && p[1] == ':' {
		p = p[2:]
	}
	p = strings.TrimRight(p, `/\`)
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		p = p[i+1:]
	}
	if p == ".." {
		return ""
	}
	if i := strings.LastIndexByte(p, '.'); i > 0 {
		return p[i:]
	}
	return ""
}

// win32Join is path.win32.join of a PATH entry and a bare name: joined
// with a backslash, then normalized (filepath.Clean on Windows).
func win32Join(dir, name string) string { return filepath.Clean(dir + `\` + name) }

// win32ResolveCwd is node-pty's path.win32.resolve(workspace.path ||
// process.cwd()) for a drive-absolute path; anything else (UNC, a device
// path, a drive-relative one) is Node's.
func win32ResolveCwd(p string) (string, bool) {
	if p == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", false
		}
		p = wd
	}
	if len(p) < 3 || !isDriveLetter(p[0]) || p[1] != ':' || !win32Sep(p[2]) {
		return "", false
	}
	return filepath.Clean(p), true
}
