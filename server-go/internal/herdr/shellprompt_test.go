package herdr

import (
	"reflect"
	"strings"
	"testing"
)

// prompt.test.ts's "a new shell" in Go, and more.

func TestCommandNotFound(t *testing.T) {
	for _, c := range []struct {
		screen, command string
		want            []string
	}{
		{"yetone@mac2 ~ % pi\nzsh: command not found: pi\nyetone@mac2 ~ % ", "pi", []string{"zsh: command not found: pi"}},
		{"me@box:~$ codex\ncodex: command not found\nme@box:~$ ", "codex", []string{"codex: command not found"}},
		{"$ claude\nsh: 1: claude: not found\n$ ", "claude", []string{"sh: 1: claude: not found"}},
		{"> opencode\nfish: Unknown command: opencode\n> ", "opencode", []string{"fish: Unknown command: opencode"}},
		{"PS C:\\> pi\npi: The term 'pi' is not recognized as a name of a cmdlet, function, script file, or executable program.", "pi",
			[]string{"pi: The term 'pi' is not recognized as a name of a cmdlet, function, script file, or executable program."}},
		{"C:\\>pi\n'pi' is not recognized as an internal or external command,", "pi", []string{"'pi' is not recognized as an internal or external command,"}},
		// Another command missing, or the agent itself saying "not found" about something else.
		{"zsh: command not found: pip\n% ", "pi", []string{}},
		{"% pi\n pi v1.8.0\n Warning: No models available", "pi", []string{}},
		// Any case, ASCII only; \r\n lines.
		{"ZSH: COMMAND NOT FOUND: PI\r\n% ", "pi", []string{"ZSH: COMMAND NOT FOUND: PI"}},
		{"fish: Un\u212anown command: opencode", "opencode", []string{}},
		{"cmd: 'my-agent' is not recognized", "my-agent", []string{"cmd: 'my-agent' is not recognized"}},
	} {
		if got := CommandNotFound(c.screen, c.command); !reflect.DeepEqual(got, c.want) {
			t.Errorf("CommandNotFound(%q, %q) = %q, want %q", c.screen, c.command, got, c.want)
		}
	}
}

func TestArgConflict(t *testing.T) {
	for _, c := range []struct {
		screen string
		want   []string
	}{
		{
			"me@box:~$ codex --dangerously-bypass-approvals-and-sandbox\nerror: the argument '--ask-for-approval <APPROVAL_POLICY>' cannot be used with '--dangerously-bypass-approvals-and-sandbox'\nme@box:~$ ",
			[]string{"error: the argument '--ask-for-approval <APPROVAL_POLICY>' cannot be used with '--dangerously-bypass-approvals-and-sandbox'"},
		},
		{
			"error: the argument '--ask-for-approval <APPROVAL_POLICY>' cannot be used with\n  '--dangerously-bypass-approvals-and-sandbox'\n\nUsage: codex",
			[]string{"error: the argument '--ask-for-approval <APPROVAL_POLICY>' cannot be used with '--dangerously-bypass-approvals-and-sandbox'"},
		},
		{"% codex\nWelcome to Codex", []string{}},
	} {
		if got := ArgConflict(c.screen); !reflect.DeepEqual(got, c.want) {
			t.Errorf("ArgConflict(%q) = %q, want %q", c.screen, got, c.want)
		}
	}
}

func TestShellQuestion(t *testing.T) {
	for screen, want := range map[string]string{
		"Last login: Mon Nov  9\n[oh-my-zsh] Would you like to update? [Y/n] \n\n": "[oh-my-zsh] Would you like to update? [Y/n]",
		"Continue? (y/n): ":        "Continue? (y/n):",
		"Overwrite? [YES/NO]?":     "Overwrite? [YES/NO]?",
		"me@mac app % ":            "",
		"Overwrite? [YE\u017f/NO]": "",
		// Answered: the prompt is the bottom line now.
		"[oh-my-zsh] Would you like to update? [Y/n] n\nme@mac app % ": "",
		"": "",
	} {
		if got := ShellQuestion(screen); got != want {
			t.Errorf("ShellQuestion(%q) = %q, want %q", screen, got, want)
		}
	}
}

func TestLooksLikeShellPrompt(t *testing.T) {
	for _, p := range []string{"me@mac app % ", "user@box:~/app$ ", "❯ ", "➜  app git:(main) ✗ ", "PS C:\\work> ", "root@x:/# ", "λ\u3000x", "╰─ ", "╰── ", "└─ "} {
		if !LooksLikeShellPrompt("Last login: Mon\n" + p) {
			t.Errorf("%q is a prompt", p)
		}
	}
	for _, s := range []string{"Loading nvm...", "", "\n\n", "❯x", "╰────────────────────╯"} {
		if LooksLikeShellPrompt(s) {
			t.Errorf("%q is no prompt", s)
		}
	}
}

func TestStartFailureDetail(t *testing.T) {
	p10kBefore := "╭─ 🥵 │ ~/workspace/projects/app │ on main\n╰─ "
	ompCrash := strings.Join([]string{
		"╭─ 🥵 │ ~/workspace/projects/app │ on main",
		"╰─ omp --auto-approve",
		"963 |   throw new Error(",
		"                 ^",
		"error: Failed to load pi_natives native addon for darwin-arm64.",
		"",
		"Tried:",
		"- /Users/me/.bun/install/global/node_modules/@oh-my-pi/pi-natives-darwin-arm64/pi_natives.darwin-arm64.node: Loaded ...",
		"      at loadNative (/Users/me/.bun/install/global/node_modules/@oh-my-pi/pi-coding-agent/node_modules/@oh-my-pi/pi-natives/native/loader-state.js:963:12)",
		"      at /Users/me/.bun/install/global/node_modules/@oh-my-pi/pi-coding-agent/node_modules/@oh-my-pi/pi-natives/native/index.js:22:24",
		"",
		"Bun v1.4.5 (macOS arm64)",
		"╭─ 🥵 │ ~/workspace/projects/app │ on main        ✘ 1 │ at 17:08:01",
		"╰─ ",
	}, "\n")
	if !StartReturnedToShell(p10kBefore, ompCrash, "omp") {
		t.Fatalf("expected StartReturnedToShell true for omp crash")
	}
	if got := StartFailureDetail(p10kBefore, ompCrash, "omp"); got != "error: Failed to load pi_natives native addon for darwin-arm64." {
		t.Fatalf("omp crash detail = %q", got)
	}

	nodeCrash := strings.Join([]string{
		"me@mac app % pi",
		"node:internal/modules/cjs/loader:1228",
		"  throw err;",
		"  ^",
		"",
		"Error [ERR_MODULE_NOT_FOUND]: Cannot find package '@earendil-works/pi-coding-agent'",
		"    at Function._resolveFilename (node:internal/modules/cjs/loader:1225:15)",
		"Node.js v22.11.0",
		"me@mac app % ",
	}, "\n")
	if !StartReturnedToShell("me@mac app % ", nodeCrash, "pi") {
		t.Fatalf("expected StartReturnedToShell true for node crash")
	}
	if got := StartFailureDetail("me@mac app % ", nodeCrash, "pi"); got != "Error [ERR_MODULE_NOT_FOUND]: Cannot find package '@earendil-works/pi-coding-agent'" {
		t.Fatalf("node crash detail = %q", got)
	}

	starshipBefore := "~/app on main\n❯ "
	pyCrash := strings.Join([]string{
		"~/app on main",
		"❯ hermes",
		"Traceback (most recent call last):",
		`  File "/usr/local/bin/hermes", line 5, in <module>`,
		"ModuleNotFoundError: No module named 'hermes_cli'",
		"~/app on main took 1s",
		"❯ ",
	}, "\n")
	if !StartReturnedToShell(starshipBefore, pyCrash, "hermes") {
		t.Fatalf("expected StartReturnedToShell true for python crash")
	}
	if got := StartFailureDetail(starshipBefore, pyCrash, "hermes"); got != "ModuleNotFoundError: No module named 'hermes_cli'" {
		t.Fatalf("python crash detail = %q", got)
	}

	envErr := "╭─ ~/app\n╰─ omp\nenv: bun: No such file or directory\n╭─ ~/app\n╰─ "
	if got := StartFailureDetail("╭─ ~/app\n╰─ ", envErr, "omp"); got != "env: bun: No such file or directory" {
		t.Fatalf("env err detail = %q", got)
	}

	updating := "me@mac app % claude\nDownloading claude (12 MB)\n"
	if StartReturnedToShell("me@mac app % ", updating, "claude") {
		t.Fatalf("updating screen must not count as returned to shell")
	}
	if got := StartFailureDetail("me@mac app % ", updating, "claude"); got != "Downloading claude (12 MB)" {
		t.Fatalf("updating detail = %q", got)
	}

	if StartReturnedToShell("╭─ ~/app │ on loading\n╰─ ", "╭─ ~/app │ on main\n╰─ ", "omp") {
		t.Fatalf("async p10k redraw must not count as crash")
	}
	if got := StartFailureDetail("╭─ ~/app\n╰─ ", "╭─ ~/app\n╰─ omp\n╭─ ~/app\n╰─ ", "omp"); got != "" {
		t.Fatalf("silent exit detail = %q, want empty", got)
	}
	if StartReturnedToShell("zsh: command not found: pi\nme@box ~ % ", "zsh: command not found: pi\nme@box ~ % ", "pi") {
		t.Fatalf("unchanged screen must not count as returned to shell")
	}
	if got := StartFailureDetail("zsh: command not found: pi\nme@box ~ % ", "zsh: command not found: pi\nme@box ~ % ", "pi"); got != "me@box ~ %" {
		t.Fatalf("unchanged screen detail = %q, want prompt fallback", got)
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"claude":            "claude",
		"--model=opus-4.1":  "--model=opus-4.1",
		"/u/a b":            "'/u/a b'",
		"it's":              `'it'\''s'`,
		"":                  "''",
		"中":                 "'中'",
		"a@b%c+d=e:f,g.h/i": "a@b%c+d=e:f,g.h/i",
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestShellPromptMirrorsNode: the parts of prompt.ts and core-source.ts
// this port follows.
func TestShellPromptMirrorsNode(t *testing.T) {
	src := readNodeSource(t, "prompt.ts")
	for _, want := range []string{
		"while (rows.length && !rows[rows.length - 1].trim()) rows.pop();",
		"return /(\\[(y\\/n|yes\\/no)\\]|\\((y\\/n|yes\\/no)\\))\\s*[:?]?$/i.test(line) ? line : null;",
		"new RegExp(`command not found:\\\\s*${esc}\\\\b`, 'i'),",
		"new RegExp(`\\\\b${esc}:\\\\s*(command )?not found\\\\b`, 'i'),",
		"new RegExp(`unknown command:?\\\\s*['\"]?${esc}\\\\b`, 'i'),",
		"new RegExp(`['\"]${esc}['\"] is not recognized`, 'i'),",
		"new RegExp(`\\\\b${esc}\\\\b.*\\\\bis not recognized as (the name|an internal)`, 'i'),",
		"return /[%$#>❯➜λ»→✗)\\]]$/u.test(line) || /^[➜❯→λ]\\s/u.test(line) || MULTILINE_PROMPT_RE.test(line);",
		"export function startReturnedToShell(before: string, after: string, kind: string): boolean {",
		"export function startFailureDetail(before: string, after: string, kind: string): string {",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("prompt.ts changed: %q gone", want)
		}
	}
	core := readNodeSource(t, "core-source.ts")
	if want := "const shellQuote = (s: string) => (/^[\\w@%+=:,./-]+$/.test(s) ? s : `'${s.replace(/'/g, `'\\\\''`)}'`);"; !strings.Contains(core, want) {
		t.Errorf("core-source.ts changed: %q gone", want)
	}
}
