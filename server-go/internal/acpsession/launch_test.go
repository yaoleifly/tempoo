package acpsession

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func fakeHost(t *testing.T, env map[string]string) Host {
	t.Helper()
	return Host{GOOS: runtime.GOOS, Home: t.TempDir(), Getenv: func(k string) string { return env[k] }, Environ: func() []string {
		var out []string
		for k, v := range env {
			out = append(out, k+"="+v)
		}
		return out
	}}
}

func writeExe(t *testing.T, file string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, content, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestAgyLaunch(t *testing.T) {
	for _, c := range []struct {
		cmd  string
		args []string
		want bool
	}{
		{"/usr/local/bin/agy-acp", nil, true},
		{`C:\Users\me\AppData\Roaming\npm\agy-acp.cmd`, nil, true},
		{"npx", []string{"-y", "agy-acp"}, true},
		{"npx", []string{"-y", "agy-acp@0.5.2"}, true},
		{"npx", []string{"-y", "@google/gemini-cli", "--experimental-acp"}, false},
		{"/usr/local/bin/codex-acp", nil, false},
	} {
		if IsAgyAcpLaunch(c.cmd, c.args) != c.want {
			t.Fatal(c)
		}
	}
	h := fakeHost(t, nil)
	tmp := t.TempDir()
	shim, real := filepath.Join(tmp, "ide", "bin"), filepath.Join(tmp, "real")
	writeExe(t, filepath.Join(shim, "agy"), []byte("#!/usr/bin/env bash\nexec open -a Antigravity \"$@\"\n"))
	writeExe(t, filepath.Join(real, "agy"), []byte{0xcf, 0xfa, 0xed, 0xfe, 0, 0})
	d := h.delim()
	got := h.AgyLaunchOverrides(strings.Join([]string{shim, real, "/usr/bin"}, d), map[string]string{})
	if !reflect.DeepEqual(got, map[string]string{"AGY_BIN": filepath.Join(real, "agy")}) {
		t.Fatal("CLI behind the shim is pinned, PATH whole:", got)
	}
	if got := h.AgyLaunchOverrides(shim+d+"/usr/bin", map[string]string{}); !reflect.DeepEqual(got, map[string]string{h.pathEnvKey(): "/usr/bin"}) {
		t.Fatal("agy-only shim dir dropped when no CLI is on PATH:", got)
	}
	if got := h.AgyLaunchOverrides(real+d+"/usr/bin", map[string]string{}); !reflect.DeepEqual(got, map[string]string{"AGY_BIN": filepath.Join(real, "agy")}) {
		t.Fatal("the CLI agy on PATH is pinned by its full path even with no shim before it:", got)
	}
	// X: @involvements — agy-acp spawns AGY_BIN ?? "agy" through node-pty, and
	// Windows ConPTY never tries "agy.exe" for a bare "agy" ("Internal error:
	// File not found: "), so an agy.exe found on Path is always handed over.
	win := Host{GOOS: "windows", Home: t.TempDir(), Getenv: func(string) string { return "" }}
	winBin := filepath.Join(tmp, "win", "bin")
	writeExe(t, filepath.Join(winBin, "agy.exe"), []byte("MZ\x90\x00"))
	if got := win.AgyLaunchOverrides(winBin+";C:\\Windows", map[string]string{}); !reflect.DeepEqual(got, map[string]string{"AGY_BIN": filepath.Join(winBin, "agy.exe")}) {
		t.Fatal("agy.exe on a Windows Path is pinned:", got)
	}
	if got := h.AgyLaunchOverrides(shim, map[string]string{"AGY_BIN": filepath.Join(real, "agy")}); len(got) != 0 {
		t.Fatal(got)
	}
	if runtime.GOOS != "windows" {
		// Homebrew's antigravity-cli cask (Discord: SleepyJoe): a bash wrapper
		// in /opt/homebrew/bin execs the Caskroom binary, next to node and npx.
		brew, cask := filepath.Join(tmp, "homebrew", "bin"), filepath.Join(tmp, "Caskroom", "antigravity-cli", "1.5.14")
		writeExe(t, filepath.Join(cask, "antigravity"), []byte{0xcf, 0xfa, 0xed, 0xfe, 0x0c, 0})
		writeExe(t, filepath.Join(brew, "agy"), []byte("#!/bin/bash\nexport AGY_CLI_DISABLE_AUTO_UPDATE=\"true\"\nexec \""+filepath.Join(cask, "antigravity")+"\" \"$@\"\n"))
		writeExe(t, filepath.Join(brew, "npx"), []byte("#!/usr/bin/env node\n"))
		if AgyWrapperTarget(filepath.Join(brew, "agy")) != filepath.Join(cask, "antigravity") || AgyWrapperTarget(filepath.Join(shim, "agy")) != "" {
			t.Fatal("wrapper target")
		}
		if got := h.AgyLaunchOverrides(brew+d+"/usr/bin", map[string]string{}); !reflect.DeepEqual(got, map[string]string{"AGY_BIN": filepath.Join(brew, "agy")}) {
			t.Fatal("cask wrapper alone: pinned, PATH untouched:", got)
		}
		if got := h.AgyLaunchOverrides(strings.Join([]string{shim, brew, "/usr/bin"}, d), map[string]string{}); !reflect.DeepEqual(got, map[string]string{"AGY_BIN": filepath.Join(brew, "agy")}) {
			t.Fatal("cask wrapper behind the shim is pinned:", got)
		}
		ide := filepath.Join(tmp, "ide2")
		writeExe(t, filepath.Join(ide, "Electron"), []byte{0xcf, 0xfa, 0xed, 0xfe})
		writeExe(t, filepath.Join(ide, "agy"), []byte("#!/usr/bin/env bash\nELECTRON_RUN_AS_NODE=1 exec \""+filepath.Join(ide, "Electron")+"\" \"$CLI\"\n"))
		if AgyWrapperTarget(filepath.Join(ide, "agy")) != "" {
			t.Fatal("VS Code launcher taken for the CLI")
		}
		shared := filepath.Join(tmp, "shared")
		writeExe(t, filepath.Join(shared, "agy"), []byte("#!/usr/bin/env bash\nexec open -a Antigravity\n"))
		writeExe(t, filepath.Join(shared, "npx"), []byte("#!/usr/bin/env node\n"))
		if got := h.AgyLaunchOverrides(shared+d+"/usr/bin", map[string]string{}); len(got) != 0 {
			t.Fatal("a shim dir with other tools is never dropped:", got)
		}
	}
	writeExe(t, h.DefaultAgyBinaryPath(), []byte{0})
	if got := h.AgyLaunchOverrides(shim, map[string]string{}); !reflect.DeepEqual(got, map[string]string{"AGY_BIN": h.DefaultAgyBinaryPath()}) {
		t.Fatal(got)
	}
	if a := BuiltinAcpAgents["agy-acp"]; a.PackageName != "agy-acp" || a.BinName != "agy-acp" || len(a.DefaultArgs) != 0 {
		t.Fatal(a)
	}
	if !strings.Contains(AcpInstallHint("agy-acp"), "npm install -g agy-acp") || AcpInstallHint("zz") != `Install the "zz" CLI and ensure it is on your PATH` {
		t.Fatal("hint")
	}
}

func TestResolveAcpLaunch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX PATH shapes")
	}
	bin := t.TempDir()
	npmBin := filepath.Join(t.TempDir(), "npm", "bin")
	writeExe(t, filepath.Join(bin, "codex-acp"), []byte("#!/bin/sh\n"))
	writeExe(t, filepath.Join(npmBin, "codex-acp"), []byte("#!/bin/sh\n"))
	writeExe(t, filepath.Join(bin, "claude-code-acp"), []byte("#!/bin/sh\n")) // Zed's, must not shadow the fork
	h := fakeHost(t, map[string]string{"PATH": bin + ":" + npmBin})
	ClearAcpProbeCaches()
	t.Cleanup(ClearAcpProbeCaches)

	if got := h.ResolveAcpLaunch("/opt/x/agent", []string{"--a"}); !reflect.DeepEqual(got, ResolvedAcpLaunch{SpawnableCommand{"/opt/x/agent", []string{"--a"}}, "local", "absolute-path"}) {
		t.Fatal(got)
	}
	if got := h.ResolveAcpLaunch("codex-acp", nil); got.Command != filepath.Join(npmBin, "codex-acp") || got.Source != "path" {
		t.Fatal("npm-managed path preferred:", got)
	}
	if got := h.ResolveAcpLaunch("claude-code-acp", nil); !IsNpxCommand(got.Command) || !reflect.DeepEqual(got.Args, []string{"-y", "acp-extension-claude"}) || got.Launcher != "npx" || got.Source != "npx:acp-extension-claude" {
		t.Fatal(got)
	}
	if got := h.ResolveAcpLaunch("gemini", nil); !reflect.DeepEqual(got.Args, []string{"-y", "@google/gemini-cli", "--experimental-acp"}) {
		t.Fatal(got)
	}
	if got := h.ResolveAcpLaunch("gemini", []string{"--acp"}); !reflect.DeepEqual(got.Args, []string{"-y", "@google/gemini-cli", "--acp"}) {
		t.Fatal(got)
	}
	if got := h.ResolveAcpLaunch("mystery", nil); got.Command != "mystery" || got.Source != "unresolved" {
		t.Fatal(got)
	}
	// Probes are cached: a binary installed later isn't seen until cleared.
	writeExe(t, filepath.Join(bin, "late-agent"), []byte("#!/bin/sh\n"))
	h.ResolveAcpLaunch("later", nil)
	writeExe(t, filepath.Join(bin, "later"), []byte("#!/bin/sh\n"))
	if got := h.ResolveAcpLaunch("later", nil); got.Source != "unresolved" {
		t.Fatal("cache", got)
	}
	ClearAcpProbeCaches()
	if got := h.ResolveAcpLaunch("later", nil); got.Source != "path" {
		t.Fatal(got)
	}
	if AcpInitTimeoutMs("npx") != 90_000 || AcpInitTimeoutMs("local") != 15_000 {
		t.Fatal("timeouts")
	}
}

func TestBuildAcpEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX PATH shapes")
	}
	env := map[string]string{"PATH": "/usr/bin", "CLAUDECODE": "1", "ANTHROPIC_API_KEY": "stray"}
	h := fakeHost(t, env)
	os.MkdirAll(filepath.Join(h.Home, ".local", "bin"), 0o755)
	os.MkdirAll(filepath.Join(h.Home, ".bun", "bin"), 0o755)
	tok, none := "tok", (*string)(nil)
	got := h.BuildAcpEnv("npx", map[string]*string{"ANTHROPIC_AUTH_TOKEN": &tok, "OPENAI_API_KEY": none}, []string{"-y", "acp-extension-claude"})
	cache := filepath.Join(h.Home, ".alma", "npm-cache")
	var dirs []string
	for _, d := range h.acpExtraPathDirs() {
		if fileExists(d) {
			dirs = append(dirs, d)
		}
	}
	want := map[string]string{
		"PATH":             strings.Join(append(dirs, "/usr/bin"), ":"),
		"npm_config_cache": cache, "NPM_CONFIG_CACHE": cache,
		"CLAUDECODE": "", "ANTHROPIC_API_KEY": "", "ANTHROPIC_AUTH_TOKEN": "tok",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
	key := "own"
	got = h.BuildAcpEnv("/x/codex-acp", map[string]*string{"ANTHROPIC_AUTH_TOKEN": &tok, "ANTHROPIC_API_KEY": &key}, nil)
	if got["ANTHROPIC_API_KEY"] != "own" || got["npm_config_cache"] != "" {
		t.Fatal(got)
	}
	// A PATH already holding a dir doesn't get it twice.
	env["PATH"] = filepath.Join(h.Home, ".bun", "bin") + ":/usr/bin"
	if _, v := h.AugmentedAcpPath(); strings.Count(v, filepath.Join(h.Home, ".bun", "bin")) != 1 || !strings.HasPrefix(v, filepath.Join(h.Home, ".local", "bin")+":") {
		t.Fatal(v)
	}
}

func TestResolveSpawnableWindows(t *testing.T) {
	h := Host{GOOS: "windows", Getenv: func(string) string { return "" }}
	if got := h.ResolveSpawnable(`C:\npm\agent.cmd`, []string{"a"}); !reflect.DeepEqual(got, SpawnableCommand{"cmd.exe", []string{"/d", "/s", "/c", "call", `C:\npm\agent.cmd`, "a"}}) {
		t.Fatal(got)
	}
	if got := h.ResolveSpawnable("/c/Users/me/x.exe", nil); got.Command != `C:\Users\me\x.exe` {
		t.Fatal(got)
	}
	if got := h.Msys2PathToWindows("/e/A_software/./b/../c"); got != `E:\A_software\c` {
		t.Fatal(got)
	}
	if got := h.ResolveSpawnable("npx", []string{"-y"}); got.Command != "npx" {
		t.Fatal(got)
	}
	if got := (Host{GOOS: "linux"}).ResolveSpawnable("x.cmd", nil); got.Command != "x.cmd" || got.Args == nil {
		t.Fatal(got)
	}
	if !IsNpxCommand(`C:\Program Files\nodejs\npx.cmd`) || !IsNpxCommand(" npx ") || IsNpxCommand("npm") {
		t.Fatal("npx")
	}
}

// Codex's npx fallback runs the maintained adapter at its latest release:
// a bare spec kept running the deprecated @zed-industries/codex-acp 0.16.0
// out of a stale npx cache, which exits on reasoning effort "max".
func TestResolveAcpLaunchCodexNpxLatest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX PATH shapes")
	}
	h := fakeHost(t, map[string]string{"PATH": t.TempDir()})
	ClearAcpProbeCaches()
	t.Cleanup(ClearAcpProbeCaches)
	if got := h.ResolveAcpLaunch("codex-acp", nil); !IsNpxCommand(got.Command) || !reflect.DeepEqual(got.Args, []string{"-y", "@agentclientprotocol/codex-acp@latest"}) || got.Launcher != "npx" || got.Source != "npx:@agentclientprotocol/codex-acp" {
		t.Fatal(got)
	}
	if hint := BuiltinAcpAgents["codex-acp"].InstallHint; hint != "npm install -g @agentclientprotocol/codex-acp" {
		t.Fatal(hint)
	}
}

// A global install of Zed's deprecated codex-acp has no Fast mode: Alma runs
// the maintained adapter instead (Discord: Sloan).
func TestResolveAcpLaunchSkipsLegacyCodexAcp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlinks")
	}
	root := t.TempDir()
	pkg := filepath.Join(root, "lib", "node_modules", "@zed-industries", "codex-acp", "bin", "codex-acp.js")
	writeExe(t, pkg, []byte("#!/usr/bin/env node\n"))
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(pkg, filepath.Join(bin, "codex-acp")); err != nil {
		t.Fatal(err)
	}
	h := fakeHost(t, map[string]string{"PATH": bin})
	ClearAcpProbeCaches()
	t.Cleanup(ClearAcpProbeCaches)
	if got := h.ResolveAcpLaunch("codex-acp", nil); got.Launcher != "npx" || !reflect.DeepEqual(got.Args, []string{"-y", "@agentclientprotocol/codex-acp@latest"}) {
		t.Fatal(got)
	}
	if !IsLegacyCodexAcp(`C:\npm\node_modules\@zed-industries\codex-acp\node_modules\x\bin\codex-acp.exe`) || IsLegacyCodexAcp(filepath.Join(root, "nope")) {
		t.Fatal("legacy detection")
	}
}

// The npx fallback is spawned by absolute path: a bare "npx" resolves against
// the agent's own env PATH, which agy's shim filtering once emptied of npx.
func TestResolveAcpLaunchNpxAbsolute(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps the bare name for .cmd routing")
	}
	bin := t.TempDir()
	writeExe(t, filepath.Join(bin, "npx"), []byte("#!/usr/bin/env node\n"))
	h := fakeHost(t, map[string]string{"PATH": bin})
	ClearAcpProbeCaches()
	t.Cleanup(ClearAcpProbeCaches)
	got := h.ResolveAcpLaunch("agy-acp", nil)
	if !filepath.IsAbs(got.Command) || filepath.Base(got.Command) != "npx" || got.Launcher != "npx" || !reflect.DeepEqual(got.Args, []string{"-y", "agy-acp"}) {
		t.Fatal(got)
	}
	if !IsAgyAcpLaunch(got.Command, got.Args) {
		t.Fatal("absolute npx still reads as the agy adapter")
	}
}

// The Antigravity CLI's own ACP server (`agy acp`, agy 1.5.1+) runs the CLI
// agy found the adapter's way — the official install first, never the IDE's
// shim (Discord: 思维怪怪).
func TestResolveAcpLaunchNativeAgy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX PATH shapes")
	}
	tmp := t.TempDir()
	shim, real := filepath.Join(tmp, "ide", "bin"), filepath.Join(tmp, "real")
	writeExe(t, filepath.Join(shim, "agy"), []byte("#!/usr/bin/env bash\nexec open -a Antigravity \"$@\"\n"))
	writeExe(t, filepath.Join(real, "agy"), []byte{0xcf, 0xfa, 0xed, 0xfe, 0, 0})
	h := fakeHost(t, map[string]string{"PATH": shim + ":" + real})
	got := h.ResolveAcpLaunch("agy", nil)
	if got.Command == filepath.Join(shim, "agy") || filepath.Base(got.Command) != "agy" || !reflect.DeepEqual(got.Args, []string{"acp"}) || got.Source != "agy-cli" {
		t.Fatal("CLI agy behind the shim, with acp:", got)
	}
	if got := h.ResolveAcpLaunch("agy", []string{"acp", "--sandbox"}); !reflect.DeepEqual(got.Args, []string{"acp", "--sandbox"}) {
		t.Fatal("row args kept:", got)
	}
	official := h.DefaultAgyBinaryPath()
	writeExe(t, official, []byte{0xcf, 0xfa, 0xed, 0xfe, 0, 0})
	if got := h.ResolveAcpLaunch("agy", nil); got.Command != official {
		t.Fatal("official install first:", got)
	}
	if got := h.ResolveAgyCliPath(shim, map[string]string{}); got != official {
		t.Fatal(got)
	}
	if !strings.Contains(AcpInstallHint("agy"), "antigravity.google/cli") {
		t.Fatal(AcpInstallHint("agy"))
	}
}

// Codex's installer adds its folder to the user's PATH in the registry only:
// a running Alma has to find it there (alma-releases #1086: Hubery0228).
func TestAFolderAddedToWindowsPathIsFound(t *testing.T) {
	root := t.TempDir()
	old, codex := filepath.Join(root, "Old"), filepath.Join(root, "OpenAI", "Codex", "bin")
	writeExe(t, filepath.Join(old, "git.exe"), nil)
	writeExe(t, filepath.Join(codex, "codex.EXE"), nil)
	env := map[string]string{"PATH": old, "Path": old}
	fresh := old
	h := Host{GOOS: "windows", Home: t.TempDir(), Getenv: func(k string) string { return env[k] },
		Environ: func() []string { return []string{"Path=" + old} }, FreshPath: func() string { return fresh }}
	if key, p := h.AugmentedAcpPath(); key != "Path" || !strings.HasSuffix(";"+p, ";"+old) {
		t.Fatal(key, p)
	}
	if got := h.commandCandidatesOnPath("codex"); len(got) != 0 {
		t.Fatal(got)
	}

	// Installed: Windows' PATH has one more folder, in front, and spells the
	// old one its own way.
	fresh = codex + ";" + strings.ToUpper(old) + `\;` + codex + ";"
	if _, p := h.AugmentedAcpPath(); !strings.HasSuffix(";"+p, ";"+old+";"+codex) || strings.Count(p, codex) != 1 {
		t.Fatal("the folders Alma started with stay first, the new one follows once:", p)
	}
	if got := h.commandCandidatesOnPath("codex"); len(got) != 1 || got[0] != filepath.Join(codex, "codex.EXE") {
		t.Fatal(got)
	}

	// Without a PATH of its own there is no empty folder in front.
	env = map[string]string{}
	if _, p := h.AugmentedAcpPath(); strings.Contains(";"+p, ";;") || !strings.Contains(p, codex) {
		t.Fatal(p)
	}
	// Off Windows nobody asks.
	h.GOOS, h.FreshPath = "linux", func() string { t.Fatal("asked"); return "" }
	h.AugmentedAcpPath()
}
