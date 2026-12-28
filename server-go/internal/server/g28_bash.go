package server

// G28a: a Node-less turn's Bash runs in Go. The native Bash block
// (nativeTools.bash) is goNativeBashConfig (electron/server.ts) built
// here: the shell, the environment Node's shellManager gives a child
// (getEnhancedEnv), the `alma` CLI wrapper (getRunningCliDirectory), the
// scratch dir and RTK (rtkNativeConfig). With it the idle driver's turn no
// longer borrows Node's block, so a Bash call does not wake Node. While Node
// is up, each turn Node prepares compares Node's block with Go's
// ([GoBash] lines).
//
// Kill switch: ALMA_NODE_GEN_BASH=1 (the block is Node's again: a Node-less
// turn's Bash runs on Node's tool shell).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/pluginchannels"
	"github.com/yetone/alma/server-go/internal/secrets"
)

// bashBlockInGo: the idle driver's turns get Go's Bash block.
func bashBlockInGo() bool { return os.Getenv("ALMA_NODE_GEN_BASH") != "1" }

// goBashBlock is goNativeBashConfig(threadID).bash: nil with why when Node
// gives none (or Go cannot tell what Node's would be).
func (s *Server) goBashBlock(ctx context.Context, db *sql.DB, threadID string) (*nodebridge.TurnNativeBash, string) {
	win := runtime.GOOS == "windows"
	if win && !winBashInGo() {
		return nil, "windows (ALMA_NODE_WIN_BASH)"
	}
	getenv := s.nodeGetenv
	if win {
		getenv = s.nodeGetenvFold
	}
	if getenv("ALMA_GO_NATIVE_BASH") == "0" {
		return nil, "ALMA_GO_NATIVE_BASH=0"
	}
	if leadThread(threadID) && !leadBashInGo() {
		return nil, "a lead thread (its limit is in Node's gate: ALMA_NODE_LEAD_BASH)"
	}
	if db == nil {
		return nil, "no database"
	}
	list, err := secrets.List(db)
	if err != nil {
		return nil, "secrets: " + err.Error()
	}
	var vals []nodebridge.TurnSecret
	if len(list) > 0 {
		if !secrets.ValuesInGo() {
			return nil, "secrets are set (Node's shellManager injects them)"
		}
		// G332: Go opens them, injects the env ones and masks the output.
		got, why := secrets.Values(db, secrets.Key(getenv("ALMA_SAFE_STORAGE_KEY")))
		if why != "" {
			return nil, "secrets: " + why
		}
		for _, v := range got {
			vals = append(vals, nodebridge.TurnSecret{Name: v.Name, Value: v.Value, Env: v.Env})
		}
	}
	b, why := s.goBashBlockFor(ctx, db, threadID, win)
	if b != nil {
		b.Secrets = vals
	}
	return b, why
}

// goBashBlockFor is goBashBlock's block, without the stored secrets.
func (s *Server) goBashBlockFor(ctx context.Context, db *sql.DB, threadID string, win bool) (*nodebridge.TurnNativeBash, string) {
	if win { // G293
		return s.goBashBlockWin(ctx, db, threadID)
	}
	e, ok := s.nodeProcessEnv()
	if !ok {
		return nil, "Node's process.env is unknown"
	}
	paths, ok := s.nodePaths()
	if !ok {
		return nil, "Node's paths are unknown"
	}
	home := e.get("HOME")
	if home == "" {
		var err error
		if home, err = os.UserHomeDir(); err != nil {
			return nil, "no home dir"
		}
	}
	scratch := bashScratchDir(e, home)
	cliDir := s.bashCliDir(paths.ResourcesPath, paths.Dirname, scratch)
	b := &nodebridge.TurnNativeBash{
		Shell:      posixShell(e),
		ShellArgs:  []string{"-l", "-c"},
		CliDir:     cliDir,
		Env:        bashEnhancedEnv(e, home, cliDir, paths.Dirname, scratch),
		ScratchDir: scratch,
		Rtk:        bashRtk(ctx, db, e, home, paths.ResourcesPath, paths.Dirname),
		ChatID:     bashChatID(ctx, db, threadID),
	}
	return b, ""
}

// bashScratchDir is almaScratchDir(): ALMA_USER_DATA_DIR (else
// ~/.config/alma)/scratch, made when missing; os.tmpdir() when it can't be.
func bashScratchDir(e *orderedEnv, home string) string {
	base := e.get("ALMA_USER_DATA_DIR")
	if base == "" {
		base = filepath.Join(home, ".config", "alma")
	}
	dir := filepath.Join(base, "scratch")
	if os.MkdirAll(dir, 0o777) == nil {
		return dir
	}
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		if v := e.get(k); v != "" {
			if len(v) > 1 && strings.HasSuffix(v, "/") {
				v = v[:len(v)-1]
			}
			return v
		}
	}
	return "/tmp"
}

var (
	bashCliMu  sync.Mutex
	bashCliKey string // runtime + source of the wrapper written
)

// bashCliDir is getRunningCliDirectory(): a wrapper for the running app's
// `alma` CLI in <scratch>/cli-<pid> (Go's pid: the wrapper is this
// process's). "" when the CLI's source is missing or the write fails.
func (s *Server) bashCliDir(resources, dirname, scratch string) string {
	devSource := filepath.Join(dirname, "..", "..", "bin", "alma")
	var bundledSource, bundledRuntime string
	if resources != "" {
		bundledSource = filepath.Join(resources, "cli", "alma")
		bundledRuntime = filepath.Join(resources, "bun", bunExeName())
	}
	packaged := bundledSource != "" && fileExists(bundledSource) && fileExists(bundledRuntime)
	source, rt := devSource, bundledRuntime
	if !packaged {
		source = devSource
		p, err := exec.LookPath(s.nodeBin)
		if err != nil {
			return ""
		}
		if p, err = filepath.Abs(p); err != nil {
			return ""
		}
		if runtime.GOOS != "windows" { // process.execPath is the real path (GetModuleFileName's on win32)
			if p, err = filepath.EvalSymlinks(p); err != nil {
				return ""
			}
		}
		rt = p
	} else {
		source = bundledSource
	}
	if !fileExists(source) {
		return ""
	}
	dir := filepath.Join(scratch, "cli-"+strconv.Itoa(os.Getpid()))
	file := filepath.Join(dir, "alma")
	key := rt + "\x00" + source + "\x00" + dir
	bashCliMu.Lock()
	defer bashCliMu.Unlock()
	cmdFile := ""
	if runtime.GOOS == "windows" {
		cmdFile = filepath.Join(dir, "alma.cmd")
	}
	if bashCliKey == key && fileExists(file) && (cmdFile == "" || fileExists(cmdFile)) {
		return dir
	}
	if err := os.MkdirAll(dir, 0o777); err != nil {
		log.Printf("[Shell] Could not bind running Alma CLI: %v", err)
		return ""
	}
	if err := os.WriteFile(file, []byte(runningCliWrapper(rt, source, !packaged)), 0o700); err != nil {
		log.Printf("[Shell] Could not bind running Alma CLI: %v", err)
		return ""
	}
	_ = os.Chmod(file, 0o700) // writeFileSync's mode applies to a new file only; ours is ours
	// G293: on win32 also the wrapper cmd.exe and PowerShell find.
	if cmdFile != "" {
		if err := os.WriteFile(cmdFile, []byte(runningCliWrapperCmd(rt, source, !packaged)), 0o666); err != nil {
			log.Printf("[Shell] Could not bind running Alma CLI: %v", err)
			return ""
		}
	}
	bashCliKey = key
	return dir
}

// runningCliWrapper is runningCliWrappers(...).posix.
func runningCliWrapper(rt, source string, electron bool) string {
	env := ""
	if electron {
		env = "env ELECTRON_RUN_AS_NODE=1 "
	}
	return "#!/bin/sh\nexec " + env + shellQuoteSingle(rt) + " " + shellQuoteSingle(source) + " \"$@\"\n"
}

// runningCliWrapperCmd is runningCliWrappers(...).windows.
func runningCliWrapperCmd(rt, source string, electron bool) string {
	q := func(v string) string { return `"` + strings.ReplaceAll(v, "%", "%%") + `"` }
	env := ""
	if electron {
		env = "set \"ELECTRON_RUN_AS_NODE=1\"\r\n"
	}
	return "@echo off\r\nsetlocal\r\n" + env + q(rt) + " " + q(source) + " %*\r\n"
}

// bunExeName is the bundled bun's file name on this platform.
func bunExeName() string {
	if runtime.GOOS == "windows" {
		return "bun.exe"
	}
	return "bun"
}

// shellQuoteSingle is runningCli.ts shellQuote.
func shellQuoteSingle(v string) string {
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

var sweptScratch sync.Once

// sweepScratchOnce is shellManager.ts's: entries older than a week go,
// once per run.
func sweepScratchOnce(dir string) {
	sweptScratch.Do(func() {
		ents, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		weekAgo := time.Now().Add(-7 * 24 * time.Hour)
		for _, ent := range ents {
			full := filepath.Join(dir, ent.Name())
			st, err := os.Stat(full)
			if err == nil && st.ModTime().Before(weekAgo) {
				_ = os.RemoveAll(full)
			}
		}
	})
}

var nvmAliasNum = lazyre.New(`\d+`)

// bashDevToolDirs is getCommonDevToolDirs().
func bashDevToolDirs(e *orderedEnv, home string) []string {
	dirs := []string{"/opt/homebrew/bin", "/opt/homebrew/sbin", "/usr/local/bin", "/usr/local/sbin"}
	nvmDir := e.get("NVM_DIR")
	if nvmDir == "" {
		nvmDir = filepath.Join(home, ".nvm")
	}
	versionsDir := filepath.Join(nvmDir, "versions", "node")
	if ents, err := os.ReadDir(versionsDir); err == nil {
		target := ""
		if b, err := os.ReadFile(filepath.Join(nvmDir, "alias", "default")); err == nil {
			if m := nvmAliasNum.FindString(strings.TrimSpace(string(b))); m != "" {
				target = "v" + m
			}
		}
		var versions []string
		for _, ent := range ents {
			if strings.HasPrefix(ent.Name(), "v") {
				versions = append(versions, ent.Name())
			}
		}
		sort.Strings(versions)
		if len(versions) > 0 {
			chosen := ""
			if target != "" {
				for _, v := range versions {
					if strings.HasPrefix(v, target) {
						chosen = v
					}
				}
			}
			if chosen == "" {
				chosen = versions[len(versions)-1]
			}
			dirs = append(dirs, filepath.Join(versionsDir, chosen, "bin"))
		}
	}
	return append(dirs,
		filepath.Join(home, "Library", "Application Support", "fnm", "aliases", "default", "bin"),
		filepath.Join(home, ".local", "share", "fnm", "aliases", "default", "bin"),
		filepath.Join(home, ".volta", "bin"),
		filepath.Join(home, ".asdf", "shims"),
		filepath.Join(home, ".local", "share", "mise", "shims"),
		filepath.Join(home, ".proto", "shims"), filepath.Join(home, ".proto", "bin"),
		filepath.Join(home, ".cargo", "bin"),
		filepath.Join(home, "go", "bin"), "/usr/local/go/bin",
	)
}

// bashEnhancedEnv is { ...getEnhancedEnv(), CI: '1', DEBIAN_FRONTEND:
// 'noninteractive' } on macOS/Linux.
func bashEnhancedEnv(e *orderedEnv, home, cliDir, dirname, scratch string) map[string]string {
	envPath := e.get("PATH")
	have := strings.Split(envPath, ":")
	var add []string
	if cliDir != "" {
		add = append(add, cliDir)
	}
	add = append(add, filepath.Join(home, ".local", "bin"), "/usr/local/bin", filepath.Join(dirname, "..", "..", "bin"))
	add = append(add, bashDevToolDirs(e, home)...)
	var dirs []string
	for _, d := range add {
		if !slices.Contains(have, d) {
			dirs = append(dirs, d)
		}
	}
	enhanced := envPath
	if len(dirs) > 0 {
		enhanced = strings.Join(dirs, ":") + ":" + envPath
	}
	sweepScratchOnce(scratch)
	out := make(map[string]string, len(e.keys)+8)
	for _, k := range e.keys {
		if v, ok := e.m[k]; ok {
			out[k] = v
		}
	}
	out["PATH"] = enhanced
	out["TMPDIR"], out["TMP"], out["TEMP"] = scratch, scratch, scratch
	if p := e.get("API_SERVER_PORT"); p != "" {
		out["ALMA_API_URL"] = "http://localhost:" + p
	}
	out["CI"] = "1"
	out["DEBIAN_FRONTEND"] = "noninteractive"
	return out
}

// bashRtk is rtkNativeConfig() for a local workspace: nil when RTK is off
// (settings advanced.rtkEnabled false) or its binary is not found.
func bashRtk(ctx context.Context, db *sql.DB, e *orderedEnv, home, resources, dirname string) *nodebridge.TurnNativeRtk {
	if !rtkEnabledSetting(ctx, db) {
		return nil
	}
	dir := rtkBinaryDir(home, resources, dirname)
	if dir == "" {
		return nil
	}
	bin := filepath.Join(dir, "rtk")
	dataDir := ""
	if runtime.GOOS == "darwin" {
		dataDir = filepath.Join(home, "Library", "Application Support", "alma")
	} else {
		base := e.get("XDG_DATA_HOME")
		if base == "" {
			base = filepath.Join(home, ".local", "share")
		}
		dataDir = filepath.Join(base, "alma")
	}
	return &nodebridge.TurnNativeRtk{Prefix: shellQuoteSingle(bin) + " ", DBPath: filepath.Join(dataDir, "rtk-tracking.db"), Binary: bin}
}

// rtkEnabledSetting is server.ts's check: advanced.rtkEnabled !== false
// (no row, or a row that does not parse: on).
func rtkEnabledSetting(ctx context.Context, db *sql.DB) bool {
	var raw sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw); err != nil || !raw.Valid || raw.String == "" {
		return true
	}
	v, err := jsonx.Parse([]byte(raw.String))
	if err != nil {
		return true
	}
	o, _ := jsonx.AsObject(v)
	if o == nil {
		return true
	}
	adv, _ := jsonx.AsObject(o.Val("advanced"))
	if adv == nil {
		return true
	}
	return adv.Val("rtkEnabled") != false
}

// rtkBinaryDir is getRtkBinaryDir(): resources/rtk, then the dev
// vendor/rtk/<platform>-<arch>, then the usual install dirs.
func rtkBinaryDir(home, resources, dirname string) string {
	if resources != "" {
		if d := filepath.Join(resources, "rtk"); fileExists(filepath.Join(d, "rtk")) {
			return d
		}
	}
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	if d := filepath.Join(dirname, "..", "..", "vendor", "rtk", runtime.GOOS+"-"+arch); fileExists(filepath.Join(d, "rtk")) {
		return d
	}
	for _, d := range []string{filepath.Join(home, ".local", "bin"), filepath.Join(home, ".cargo", "bin"), "/usr/local/bin", "/opt/homebrew/bin"} {
		if fileExists(filepath.Join(d, "rtk")) {
			return d
		}
	}
	return ""
}

// bashChatID is channelMappingService.getMappingByThreadId(threadId)?.chatId;
// a chat of a plugin's channel by its whole address, which `alma send` and
// `alma cron --deliver-to` take (#512).
func bashChatID(ctx context.Context, db *sql.DB, threadID string) string {
	var platform, chat sql.NullString
	err := db.QueryRowContext(ctx, `SELECT platform, external_chat_id FROM channel_mappings WHERE thread_id = ? AND is_active = 1 LIMIT 1`, threadID).Scan(&platform, &chat)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	if strings.HasPrefix(platform.String, "plugin:") && chat.String != "" {
		return pluginchannels.Address(platform.String, chat.String)
	}
	return chat.String
}

// compareBashBlock logs how Go's block for a turn Node prepared agrees
// with Node's (G28a's shadow). Values of the environment are not logged,
// only the keys that differ (PATH aside).
func (s *Server) compareBashBlock(threadID string, node *nodebridge.TurnNativeBash) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db := s.DB()
	if db == nil {
		return
	}
	if node == nil && leadThread(threadID) {
		return // G222: Node gives a lead none; Go's has the lead's gate
	}
	goB, why := s.goBashBlock(ctx, db, threadID)
	msg := "block agrees with Node's"
	switch {
	case goB == nil && node == nil:
		return
	case goB == nil:
		msg = "Node has a Bash block, Go none (" + why + ")"
	case node == nil && len(goB.Secrets) > 0:
		return // G332: Node keeps a turn with stored secrets on its own shell
	case node == nil:
		msg = "Go has a Bash block, Node none"
	default:
		if d := bashBlockDiff(goB, node); d != "" {
			msg = "block mismatch: " + d
		}
	}
	if prev, ok := bashCompared.Swap(threadID, msg); ok && prev == msg {
		return // said for this thread already
	}
	log.Printf("[GoBash] thread %s: %s", threadID, msg)
}

// bashCompared is each thread's last compareBashBlock outcome.
var bashCompared sync.Map

// bashBlockDiff is what differs between Go's block and Node's, each side's
// own CLI wrapper dir read as the same.
func bashBlockDiff(g, n *nodebridge.TurnNativeBash) string {
	var diffs []string
	norm := func(v string) string {
		if g.CliDir != "" && n.CliDir != "" {
			return strings.ReplaceAll(v, n.CliDir, g.CliDir)
		}
		return v
	}
	if g.Shell != n.Shell {
		diffs = append(diffs, fmt.Sprintf("shell %q vs %q", g.Shell, n.Shell))
	}
	if !slices.Equal(g.ShellArgs, n.ShellArgs) {
		diffs = append(diffs, fmt.Sprintf("shellArgs %q vs %q", g.ShellArgs, n.ShellArgs))
	}
	if (g.CliDir == "") != (n.CliDir == "") {
		diffs = append(diffs, fmt.Sprintf("cliDir %q vs %q", g.CliDir, n.CliDir))
	}
	if g.ScratchDir != n.ScratchDir {
		diffs = append(diffs, fmt.Sprintf("scratchDir %q vs %q", g.ScratchDir, n.ScratchDir))
	}
	if g.ChatID != n.ChatID {
		diffs = append(diffs, "chatId")
	}
	gr, _ := json.Marshal(g.Rtk)
	nr, _ := json.Marshal(n.Rtk)
	if string(gr) != string(nr) {
		diffs = append(diffs, fmt.Sprintf("rtk %s vs %s", gr, nr))
	}
	var keys []string
	for k, v := range g.Env {
		if nv, ok := n.Env[k]; !ok || norm(nv) != v {
			keys = append(keys, k)
		}
	}
	for k := range n.Env {
		// ALMA_LISTEN_PORT is the port Go gave its Node child: a Node-less
		// turn has none (as g22_terminal's env).
		if _, ok := g.Env[k]; !ok && k != "ALMA_LISTEN_PORT" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if k == "PATH" {
			diffs = append(diffs, fmt.Sprintf("env PATH %q vs %q", g.Env[k], norm(n.Env[k])))
			continue
		}
		_, inG := g.Env[k]
		_, inN := n.Env[k]
		switch {
		case !inN:
			diffs = append(diffs, "env "+k+" (Go only)")
		case !inG:
			diffs = append(diffs, "env "+k+" (Node only)")
		default:
			diffs = append(diffs, "env "+k+" (value)")
		}
	}
	return strings.Join(diffs, "; ")
}
