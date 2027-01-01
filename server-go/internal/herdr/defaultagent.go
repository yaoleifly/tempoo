package herdr

// The agent a new herdr chat opens when the task names none: the user's
// coding agent (Settings → chat.coderAgentProviderId), as
// electron/herdr/default-agent.ts and defaultAgentOf in
// electron/herdr/index.ts. Any read or shape that would throw in Node means
// Claude Code. With nothing picked, or a pick herdr can't run, it is Claude
// Code when this computer has it, else the first of Codex, pi and agy that
// it has (a machine with only agy, pi and Codex opened Claude Code, which
// wasn't there; Discord: 纷扰).

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
)

var (
	acpExeSuffix = lazyre.New(`(?i)\.(cmd|exe|ps1)$`)
	acpScope     = lazyre.New(`^@[^/]+/`)
	acpVersion   = lazyre.New(`@[^@]*$`)
)

// acpBase is default-agent.ts's base(): the command's last path part,
// without a Windows launcher suffix, lower-cased.
func acpBase(cmd string) string {
	t := jsTrim(cmd)
	if i := strings.LastIndexAny(t, `\/`); i >= 0 {
		t = t[i+1:]
	}
	return strings.ToLower(acpExeSuffix.ReplaceAllString(t, ""))
}

// herdrAgentForAcpCommand is the herdr agent an ACP command runs, or "".
func herdrAgentForAcpCommand(command string, args []string) string {
	for _, raw := range append([]string{command}, args...) {
		w := acpBase(raw)
		if w == "" {
			continue
		}
		name := acpVersion.ReplaceAllString(acpScope.ReplaceAllString(w, ""), "")
		switch name {
		case "codex", "codex-acp":
			return "codex"
		case "claude", "claude-code-acp", "acp-extension-claude", "claude-agent-acp":
			return "claude"
		case "pi", "pi-acp":
			return "pi"
		case "agy":
			return "agy"
		case "codebuddy", "codebuddy-code":
			return "codebuddy"
		}
	}
	return ""
}

// acpRowAgent is the herdr agent an ACP provider row runs; ok=false where
// Node's spread or trim would throw (defaultAgentOf then says Claude Code).
func acpRowAgent(row *jsonx.Object) (string, bool) {
	command := ""
	switch c := row.Val("acpCommand").(type) {
	case nil:
	case string:
		command = c
	default:
		return "", false
	}
	var args []string
	switch a := row.Val("acpArgs").(type) {
	case nil:
	case string:
		// [...'str'] spreads characters: none is an agent's name.
	case []any:
		for _, v := range a {
			s, ok := v.(string)
			if !ok {
				return "", false
			}
			args = append(args, s)
		}
	default:
		return "", false
	}
	return herdrAgentForAcpCommand(command, args), true
}

// defaultAgent is defaultAgentOf(options) with server.ts's defaultAgent.
func (s *Service) defaultAgent(ctx context.Context) string {
	if s.DB == nil || s.DB() == nil {
		return "claude"
	}
	db := s.DB()
	var raw string
	if err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return installedAgent() // no row: {}
		}
		return "claude" // a failed read throws
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return "claude"
	}
	settings, ok := jsonx.AsObject(v)
	if !ok {
		return "claude"
	}
	chat, _ := jsonx.AsObject(settings.Val("chat"))
	if chat == nil {
		return installedAgent()
	}
	raw2 := chat.Val("coderAgentProviderId")
	if raw2 == nil {
		return installedAgent()
	}
	sel, ok := raw2.(string)
	if !ok {
		return "claude" // a value whose .trim throws
	}
	id := jsTrim(sel)
	if id == "__claude_code__" {
		return "claude"
	}
	if id == "" || id == "__auto__" || id == "__builtin__" {
		return installedAgent()
	}
	row, err := providers.ByID(ctx, db, id)
	if err != nil || row == nil {
		return installedAgent()
	}
	if t, _ := row.Val("type").(string); t != "acp" {
		return installedAgent()
	}
	agent, ok := acpRowAgent(row)
	if !ok {
		return "claude" // a row whose args throw
	}
	if agent == "" {
		return installedAgent()
	}
	return agent
}

// agentInstalled says whether an agent's command is here; tests replace it.
var agentInstalled = agentOnPath

// installedAgent is Claude Code, unless this computer lacks it and has
// Codex, pi or agy.
func installedAgent() string {
	if agentInstalled("claude") {
		return "claude"
	}
	for _, a := range []string{"codex", "pi", "agy"} {
		if agentInstalled(a) {
			return a
		}
	}
	return "claude"
}

var (
	onPathMu    sync.Mutex
	onPathCache = map[string]onPathHit{}
)

type onPathHit struct {
	found bool
	at    time.Time
}

// agentOnPath is default-agent.ts's agentInstalled: the command on PATH or
// in the folders installers use (an app launched from the Dock has a short
// PATH), kept for a minute.
func agentOnPath(agent string) bool {
	onPathMu.Lock()
	defer onPathMu.Unlock()
	if hit, ok := onPathCache[agent]; ok && time.Since(hit.at) < time.Minute {
		return hit.found
	}
	home, _ := os.UserHomeDir()
	pathVar := os.Getenv("PATH")
	if pathVar == "" {
		pathVar = os.Getenv("Path")
	}
	dirs := filepath.SplitList(pathVar)
	if home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".claude", "local"),
			filepath.Join(home, "bin"))
	}
	dirs = append(dirs, "/usr/local/bin", "/opt/homebrew/bin")
	if home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".npm-global", "bin"),
			filepath.Join(home, ".cargo", "bin"),
			filepath.Join(home, ".volta", "bin"))
		dirs = append(dirs, versionBins(filepath.Join(home, ".nvm", "versions", "node"))...)
		dirs = append(dirs, versionBins(filepath.Join(home, ".local", "share", "mise", "installs", "node"))...)
	}
	names := []string{agent}
	if runtime.GOOS == "windows" {
		names = []string{agent + ".exe", agent + ".cmd", agent + ".ps1", agent}
	}
	found := false
	for _, d := range dirs {
		if d == "" {
			continue
		}
		for _, n := range names {
			if _, err := os.Stat(filepath.Join(d, n)); err == nil {
				found = true
				break
			}
		}
		if found {
			break
		}
	}
	onPathCache[agent] = onPathHit{found, time.Now()}
	return found
}

// versionBins is <root>/<version>/bin for each Node version installed
// (nvm, mise): npm-installed agents live there.
func versionBins(root string) []string {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		out = append(out, filepath.Join(root, e.Name(), "bin"))
	}
	return out
}

// skipPermissions is Settings → General's "Start Claude Code and Codex
// without permission prompts" (general.herdrSkipPermissions), off when it
// can't be read.
func (s *Service) skipPermissions(ctx context.Context) bool {
	if s.DB == nil || s.DB() == nil {
		return false
	}
	var raw string
	if err := s.DB().QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw); err != nil {
		return false
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return false
	}
	settings, _ := jsonx.AsObject(v)
	if settings == nil {
		return false
	}
	general, _ := jsonx.AsObject(settings.Val("general"))
	if general == nil {
		return false
	}
	on, _ := general.Val("herdrSkipPermissions").(bool)
	return on
}
