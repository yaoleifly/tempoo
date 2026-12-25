package acpsession

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// acp-context-window.ts: the context window of a model Alma runs through an
// ACP agent. The order: the user's override; what the agent reported for this
// provider + model on a finished turn; a long-context marker → 1M; the
// catalog; for Claude Code, the window configured for Claude Code; nothing.

const (
	LongContextWindow = 1_000_000
	// ImplausibleWindow is contextLimits.ts IMPLAUSIBLE_WINDOW.
	ImplausibleWindow = 16_000_000
)

var claudeCodeWindowEnv = []string{"CLAUDE_CODE_MAX_CONTEXT_TOKENS", "CLAUDE_CODE_AUTO_COMPACT_WINDOW"}

// ContextWindowKey is acpContextWindowKey.
func ContextWindowKey(providerID, modelID string) string { return providerID + ":" + modelID }

var claudeCodeSpawnRE = lazyre.New(`(?i)claude-(?:code|agent)-acp|acp-extension-claude`)

// IsClaudeCodeAcp is isClaudeCodeAcp.
func IsClaudeCodeAcp(acpCommand string, acpArgs []string) bool {
	if acpCommand == "claude-code-acp" {
		return true
	}
	return claudeCodeSpawnRE.MatchString(strings.Join(append([]string{acpCommand}, acpArgs...), " "))
}

var oneMRE = lazyre.New(`(?i)\b1m\b`)

// HasLongContextMarker is hasLongContextMarker.
func HasLongContextMarker(modelID, description string) bool {
	return oneMRE.MatchString(modelID) || oneMRE.MatchString(description)
}

// ReportedWindowFromSessionUpdate is reportedWindowFromSessionUpdate: the
// window in a usage_update. From Claude Code's agent only the end-of-turn
// one (carrying cost) counts, the mid-stream ones can be its 200K
// placeholder; another agent's size is taken without cost, as pi-acp leaves
// cost out on a free model (Discord: ajia).
func ReportedWindowFromSessionUpdate(update any, claudeCode bool) (int, bool) {
	u, ok := rec(update)
	if !ok || u["sessionUpdate"] != "usage_update" {
		return 0, false
	}
	if c, present := u["cost"]; claudeCode && (!present || c == nil) {
		return 0, false
	}
	size, ok := u["size"].(float64)
	if !ok || math.IsNaN(size) || math.IsInf(size, 0) || size < 1000 || size > ImplausibleWindow {
		return 0, false
	}
	return int(math.Floor(size)), true
}

func parseWindow(v any) (int, bool) {
	n := math.NaN()
	switch x := v.(type) {
	case float64:
		n = x
	case string:
		s := strings.ReplaceAll(jsTrim(x), "_", "")
		if s == "" {
			n = 0 // Number('') is 0
		} else if f, err := strconv.ParseFloat(s, 64); err == nil {
			n = f
		}
	}
	if math.IsNaN(n) || math.IsInf(n, 0) || n < 1000 || n > ImplausibleWindow {
		return 0, false
	}
	return int(math.Floor(n)), true
}

var settingsCache struct {
	sync.Mutex
	file     string
	mtime    time.Time
	settings map[string]any
}

// readClaudeSettings is readClaudeSettings: Claude Code's user
// settings.json as an object ({} when missing, unreadable or not an
// object), cached by file and mtime. Callers only read it.
func readClaudeSettings(file string) map[string]any {
	st, err := os.Stat(file)
	if err != nil {
		return map[string]any{}
	}
	settingsCache.Lock()
	defer settingsCache.Unlock()
	if settingsCache.settings != nil && settingsCache.file == file && settingsCache.mtime.Equal(st.ModTime()) {
		return settingsCache.settings
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return map[string]any{}
	}
	var parsed map[string]any
	if json.Unmarshal(b, &parsed) != nil || parsed == nil {
		return map[string]any{}
	}
	settingsCache.file, settingsCache.mtime, settingsCache.settings = file, st.ModTime(), parsed
	return parsed
}

// objectAt is objectAt: v when it is a JSON object, else {}.
func objectAt(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func readClaudeSettingsEnv(file string) map[string]any {
	return objectAt(readClaudeSettings(file)["env"])
}

// ClaudeCodeConfiguredContextWindow is claudeCodeConfiguredContextWindow:
// the process environment first, then the env block of Claude Code's user
// settings.json ($CLAUDE_CONFIG_DIR or ~/.claude).
func ClaudeCodeConfiguredContextWindow(getenv func(string) (string, bool), homeDir string) (int, bool) {
	dir, _ := getenv("CLAUDE_CONFIG_DIR")
	dir = jsTrim(dir)
	if dir == "" {
		dir = filepath.Join(homeDir, ".claude")
	}
	settingsEnv := readClaudeSettingsEnv(filepath.Join(dir, "settings.json"))
	for _, name := range claudeCodeWindowEnv {
		if v, ok := getenv(name); ok {
			if w, ok := parseWindow(v); ok {
				return w, true
			}
		}
		if w, ok := parseWindow(settingsEnv[name]); ok {
			return w, true
		}
	}
	return 0, false
}

// ContextWindowInput is AcpContextWindowInput.
type ContextWindowInput struct {
	ProviderID, ModelID, Description string
	IsClaudeCode                     bool
	Declared, UserOverride           int
}

// ResolveContextWindow is resolveAcpContextWindow; reported is
// getReportedContextWindow.
func ResolveContextWindow(in ContextWindowInput, reported func(key string) (int, bool)) (int, bool) {
	if in.UserOverride > 0 {
		return in.UserOverride, true
	}
	if reported != nil {
		if w, ok := reported(ContextWindowKey(in.ProviderID, in.ModelID)); ok && w > 0 {
			return w, true
		}
	}
	if in.IsClaudeCode && HasLongContextMarker(in.ModelID, in.Description) {
		return LongContextWindow, true
	}
	if in.Declared > 0 {
		return in.Declared, true
	}
	if in.IsClaudeCode {
		home, _ := os.UserHomeDir()
		return ClaudeCodeConfiguredContextWindow(os.LookupEnv, home)
	}
	return 0, false
}
