package acpsession

// acp-claude-executable.ts: which Claude Code binary the Claude ACP adapter
// runs. The adapter's pinned SDK bundles an older Claude Code; when the
// user's own `claude` on the agent's PATH is at least as new, the adapter is
// pointed at it through CLAUDE_CODE_EXECUTABLE. Never older: the SDK speaks
// its bundled CLI's stream-json protocol.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	ClaudeAdapterPackage = "acp-extension-claude"
	// FallbackBundledClaudeCodeVersion: acp-extension-claude@0.54.3 →
	// claude-agent-sdk@0.3.197 → Claude Code 2.1.197. Bump with the adapter.
	FallbackBundledClaudeCodeVersion = "2.1.197"
)

var claudeVersionRE = lazyre.New(`(\d+)\.(\d+)\.(\d+)`)

// ParseClaudeVersion is parseClaudeVersion: the first X.Y.Z, or "".
func ParseClaudeVersion(s string) string {
	m := claudeVersionRE.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	return m[1] + "." + m[2] + "." + m[3]
}

// CompareClaudeVersions is compareClaudeVersions (numeric X.Y.Z).
func CompareClaudeVersions(a, b string) int {
	split := func(v string) [3]float64 {
		p := ParseClaudeVersion(v)
		if p == "" {
			p = "0.0.0"
		}
		var out [3]float64
		for i, s := range strings.Split(p, ".") {
			out[i], _ = strconv.ParseFloat(s, 64)
		}
		return out
	}
	pa, pb := split(a), split(b)
	for i := range 3 {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// ClaudeCliProbe is a found CLI; Version "" means unreadable.
type ClaudeCliProbe struct {
	Path    string
	Version string
}

// ClaudeExecutableDecision: Executable is set only for cli-newer / cli-same.
type ClaudeExecutableDecision struct {
	Executable string
	Reason     string
}

// DecideClaudeCodeExecutable is decideClaudeCodeExecutable.
func DecideClaudeCodeExecutable(userOverride string, cli *ClaudeCliProbe, bundledVersion string) ClaudeExecutableDecision {
	switch {
	case userOverride != "":
		return ClaudeExecutableDecision{Reason: "user-override"}
	case cli == nil:
		return ClaudeExecutableDecision{Reason: "no-cli"}
	case cli.Version == "":
		return ClaudeExecutableDecision{Reason: "cli-version-unknown"}
	}
	switch c := CompareClaudeVersions(cli.Version, bundledVersion); {
	case c < 0:
		return ClaudeExecutableDecision{Reason: "cli-older"}
	case c > 0:
		return ClaudeExecutableDecision{cli.Path, "cli-newer"}
	}
	return ClaudeExecutableDecision{cli.Path, "cli-same"}
}

var winShimNameRE = lazyre.New(`(?i)\.(cmd|exe|ps1|bat)$`)

func baseNameNoExt(p string) string {
	return strings.ToLower(winShimNameRE.ReplaceAllString(lastPathSegment(p), ""))
}

// ClaudeAdapterLaunchKind is how a resolved launch runs the Claude adapter.
type ClaudeAdapterLaunchKind struct {
	Kind string // "local" | "npx"
	Bin  string
}

var driveAbsRE = lazyre.New(`(?i)^[a-z]:[\\/]`)

// ClaudeAdapterLaunch is claudeAdapterLaunch, or nil for another agent.
func ClaudeAdapterLaunch(command string, args []string) *ClaudeAdapterLaunchKind {
	all := append([]string{command}, args...)
	for _, p := range all {
		if baseNameNoExt(p) == ClaudeAdapterPackage && (filepath.IsAbs(p) || strings.HasPrefix(p, "/") || driveAbsRE.MatchString(p)) {
			return &ClaudeAdapterLaunchKind{Kind: "local", Bin: p}
		}
	}
	npx, spec := false, false
	for _, p := range all {
		npx = npx || baseNameNoExt(p) == "npx"
	}
	for _, a := range args {
		spec = spec || a == ClaudeAdapterPackage || strings.HasPrefix(a, ClaudeAdapterPackage+"@")
	}
	if npx && spec {
		return &ClaudeAdapterLaunchKind{Kind: "npx"}
	}
	return nil
}

func readJSONObject(file string) map[string]any {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	return m
}

func sdkClaudeCodeVersionFrom(dir string) string {
	for range 12 {
		if pkg := readJSONObject(filepath.Join(dir, "node_modules", "@anthropic-ai", "claude-agent-sdk", "package.json")); pkg != nil {
			s, _ := pkg["claudeCodeVersion"].(string)
			return ParseClaudeVersion(s)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

var cmdShimExtRE = lazyre.New(`(?i)\.(cmd|ps1|bat)$`)

func (h Host) adapterPackageDir(bin string) string {
	if cmdShimExtRE.MatchString(bin) || h.win() {
		beside := filepath.Join(filepath.Dir(bin), "node_modules", ClaudeAdapterPackage)
		if fileExists(filepath.Join(beside, "package.json")) {
			return beside
		}
	}
	real, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return ""
	}
	dir := filepath.Dir(real)
	for range 6 {
		if pkg := readJSONObject(filepath.Join(dir, "package.json")); pkg != nil && pkg["name"] == ClaudeAdapterPackage {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

// BundledClaudeCodeVersion is bundledClaudeCodeVersion: a local install's
// SDK, or the newest across the npx cache; npxCacheDir "" means Alma's.
func (h Host) BundledClaudeCodeVersion(launch ClaudeAdapterLaunchKind, npxCacheDir string) (version, source string) {
	if launch.Kind == "local" {
		if dir := h.adapterPackageDir(launch.Bin); dir != "" {
			if v := sdkClaudeCodeVersionFrom(dir); v != "" {
				return v, dir
			}
		}
	} else {
		if npxCacheDir == "" {
			npxCacheDir = h.AcpNpmCacheDir()
		}
		root := filepath.Join(npxCacheDir, "_npx")
		names, _ := readDirNames(root)
		best := ""
		for _, e := range names {
			pkg := filepath.Join(root, e, "node_modules", ClaudeAdapterPackage)
			if !fileExists(filepath.Join(pkg, "package.json")) {
				continue
			}
			if v := sdkClaudeCodeVersionFrom(pkg); v != "" && (best == "" || CompareClaudeVersions(v, best) > 0) {
				best = v
			}
		}
		if best != "" {
			return best, root
		}
	}
	return FallbackBundledClaudeCodeVersion, "fallback"
}

var (
	cmdShimTargetRE = lazyre.New(`(?i)%~?dp0%?\\([^"\r\n]+?\.(?:exe|js|mjs|cjs))"`)
	nodeExeRE       = lazyre.New(`(?i)(^|\\)node\.exe$`)
)

// NpmCmdShimTarget is npmCmdShimTarget: what an npm .cmd shim runs.
func NpmCmdShimTarget(shimFile, content string) string {
	target := ""
	for _, m := range cmdShimTargetRE.FindAllStringSubmatch(content, -1) {
		if !nodeExeRE.MatchString(m[1]) {
			target = m[1]
		}
	}
	if target == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(shimFile), target)
}

var agentSDKPathRE = lazyre.New(`(?i)[\\/]@anthropic-ai[\\/]claude-agent-sdk[^\\/]*[\\/]`)

// isNotUsersClaude: Alma's own copies (app bundle, ~/.alma) or another
// SDK's bundled binary.
func (h Host) isNotUsersClaude(file string) bool {
	real := file
	if r, err := filepath.EvalSymlinks(file); err == nil {
		real = r
	}
	norm := func(p string) string {
		a, err := filepath.Abs(p)
		if err != nil {
			a = p
		}
		return strings.ToLower(a) + string(filepath.Separator)
	}
	r := norm(real)
	owned := []string{filepath.Join(h.Home, ".alma")}
	if h.ResourcesPath != "" {
		owned = append(owned, h.ResourcesPath)
	}
	for _, d := range owned {
		// Both sides resolved: a home under a symlink (macOS /var is
		// /private/var) still owns its ~/.alma.
		rd := d
		if x, err := filepath.EvalSymlinks(d); err == nil {
			rd = x
		}
		if strings.HasPrefix(r, norm(d)) || strings.HasPrefix(r, norm(rd)) {
			return true
		}
	}
	return agentSDKPathRE.MatchString(real)
}

func (h Host) isExecutableFile(file string) bool {
	st, err := os.Stat(file)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	return h.win() || st.Mode()&0o111 != 0
}

// FindUserClaudeCli is findUserClaudeCli: the first user claude on
// pathValue as a path the SDK can spawn without a shell, or "".
func (h Host) FindUserClaudeCli(pathValue string) string {
	names := []string{"claude"}
	if h.win() {
		names = []string{"claude.exe", "claude.cmd"}
	}
	for _, dir := range splitNonEmpty(pathValue, h.delim()) {
		for _, name := range names {
			c := filepath.Join(dir, name)
			if !h.isExecutableFile(c) {
				continue
			}
			target := c
			if strings.HasSuffix(name, ".cmd") {
				b, err := os.ReadFile(c)
				if err != nil {
					continue
				}
				if target = NpmCmdShimTarget(c, string(b)); target == "" || !fileExists(target) {
					continue
				}
			}
			if h.isNotUsersClaude(target) {
				continue
			}
			return target
		}
	}
	return ""
}

const (
	versionProbeTimeout = 5 * time.Second
	// mise/asdf shims don't change when the tool behind them upgrades.
	versionCacheTTL = 10 * time.Minute
)

type versionEntry struct {
	version string
	at      time.Time
}

var (
	versionMu       sync.Mutex
	versionCache    = map[string]versionEntry{}
	versionInflight = map[string]chan struct{}{}
)

// ClearClaudeVersionCache is clearClaudeVersionCache (a test seam).
func ClearClaudeVersionCache() {
	versionMu.Lock()
	defer versionMu.Unlock()
	versionCache = map[string]versionEntry{}
	versionInflight = map[string]chan struct{}{}
}

func fileFingerprint(file string) string {
	parts := []string{file}
	for _, s := range []func(string) (os.FileInfo, error){os.Stat, os.Lstat} {
		if st, err := s(file); err == nil {
			parts = append(parts, fmt.Sprintf("%d:%d", st.ModTime().UnixNano(), st.Size()))
		} else {
			parts = append(parts, "-")
		}
	}
	return strings.Join(parts, "|")
}

var jsScriptRE = lazyre.New(`(?i)\.(m?js|cjs)$`)

func (h Host) runVersion(file, pathValue string) string {
	command, args := file, []string{"--version"}
	if jsScriptRE.MatchString(file) {
		command, args = "node", []string{file, "--version"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), versionProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, command, args...)
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(k, "PATH") || k == "CLAUDECODE" || k == "CLAUDE_CODE_ENTRYPOINT" {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env, "PATH="+pathValue, "CLAUDECODE=", "CLAUDE_CODE_ENTRYPOINT=")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return ParseClaudeVersion(string(out))
}

// ProbeClaudeCliVersion is probeClaudeCliVersion: `claude --version`,
// cached per path + mtime and deduped while in flight.
func (h Host) ProbeClaudeCliVersion(file, pathValue string) string {
	key := fileFingerprint(file)
	for {
		versionMu.Lock()
		if e, ok := versionCache[key]; ok && time.Since(e.at) < versionCacheTTL {
			versionMu.Unlock()
			return e.version
		}
		if ch, ok := versionInflight[key]; ok {
			versionMu.Unlock()
			<-ch
			continue
		}
		ch := make(chan struct{})
		versionInflight[key] = ch
		versionMu.Unlock()
		v := h.runVersion(file, pathValue)
		versionMu.Lock()
		versionCache[key] = versionEntry{v, time.Now()}
		delete(versionInflight, key)
		versionMu.Unlock()
		close(ch)
		return v
	}
}

// ClaudeExecutableOptions are claudeCodeExecutableOverrides's opts.
type ClaudeExecutableOptions struct {
	Env          map[string]string
	PathValue    *string
	NpxCacheDir  string
	ProbeVersion func(file, pathValue string) string
	Log          func(format string, a ...any)
}

// ClaudeCodeExecutableOverrides is claudeCodeExecutableOverrides: env that
// makes the Claude adapter run the user's Claude Code when it is at least as
// new as the bundled one; {} otherwise.
func (h Host) ClaudeCodeExecutableOverrides(command string, args []string, o ClaudeExecutableOptions) (out map[string]string) {
	out = map[string]string{}
	logf := o.Log
	if logf == nil {
		logf = log.Printf
	}
	defer func() {
		if r := recover(); r != nil {
			logf("[ACP] Could not choose a Claude Code executable, using the adapter-bundled one: %v", r)
			out = map[string]string{}
		}
	}()
	launch := ClaudeAdapterLaunch(command, args)
	if launch == nil {
		return out
	}
	override := o.Env["CLAUDE_CODE_EXECUTABLE"]
	if override == "" {
		override = h.getenv("CLAUDE_CODE_EXECUTABLE")
	}
	if override != "" {
		logf("[ACP] Claude Code executable: user-set CLAUDE_CODE_EXECUTABLE=%s", override)
		return out
	}
	var pathValue string
	if o.PathValue != nil {
		pathValue = *o.PathValue
	} else {
		_, pathValue = h.AugmentedAcpPath()
	}
	cliPath := h.FindUserClaudeCli(pathValue)
	probe := o.ProbeVersion
	if probe == nil {
		probe = h.ProbeClaudeCliVersion
	}
	version := ""
	var cli *ClaudeCliProbe
	if cliPath != "" {
		version = probe(cliPath, pathValue)
		cli = &ClaudeCliProbe{cliPath, version}
	}
	bundled, source := h.BundledClaudeCodeVersion(*launch, o.NpxCacheDir)
	d := DecideClaudeCodeExecutable("", cli, bundled)
	or := func(s, d string) string {
		if s == "" {
			return d
		}
		return s
	}
	logf("[ACP] Claude Code executable: %s (%s; cli=%s@%s, bundled=%s from %s)", or(d.Executable, "adapter-bundled"), d.Reason, or(cliPath, "none"), or(version, "?"), bundled, source)
	if d.Executable != "" {
		out["CLAUDE_CODE_EXECUTABLE"] = d.Executable
	}
	return out
}
