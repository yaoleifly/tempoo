package herdr

// Resting terminals: a sleeping chat's shell goes too.
//
// Sleep quits a chat's agent and keeps its tab, so the tab's terminal goes
// on running the login shell it started in, with everything the shell's
// prompt keeps beside it (powerlevel10k's gitstatusd, ~35 MB each). A
// person with hundreds of sleeping chats had hundreds of those, ~20 GB,
// and herdr-core starts every kept terminal's shell again at once when it
// restarts (`recover_kept`): the computer froze.
//
// A sleeping chat that has sat unused for a while has its shell replaced,
// in place, by the rest script: a POSIX sh (~2 MB) that waits for a line.
// The terminal, its address, its tab and its pane id stay as they were, so
// no client sees a difference. A line typed into it (the wake's Enter, or a
// person's in the terminal) runs the shell again; agent.start wakes a
// resting shell first. The script tells herdr-core how to start it again
// (OSC 7577, hc 0.1.23), so a core restart brings back the rest, not a
// login shell; an older core gives a shell, and the next sweep rests it.
// The rest still holds the terminal's pty, and a computer has few
// (macOS: 511); ptyroom.go archives sleeping chats to keep some free.

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// restAsks is a shell's bottom line when the shell waits on something
// other than a command: zsh's "correct 'gti' to 'git' [nyae]?", or a line
// that goes on ("dquote>", "heredoc>", bash's ">").
var restAsks = lazyre.New(`\[nyae\]\??$|^[a-z ]*>$`)

// RestScriptName is the rest script's file name; a terminal running it is
// resting (IsRestingTerminal).
const RestScriptName = "alma-rest.sh"

// RestScript is the rest script. Its arguments are the shell to run again;
// --typed first: it was typed at that shell, whose line it clears.
const RestScript = `# Alma: a sleeping chat's terminal, resting. Its shell and what the
# shell kept running are gone; a line typed here starts the shell again.
# The OSC 7577 reports tell herdr-core to start this again, not a shell,
# after a restart, and to forget it once the shell is back.
if [ "${1:-}" = --typed ]; then
	shift
	printf '\r\033[1A\033[2K'
fi
report() {
	[ -n "${OSC7577_TOKEN:-}" ] || return 0
	body="pid=$$:time=$(date +%s):$1"
	if command -v sha256sum >/dev/null 2>&1; then
		mac=$(printf '%s:%s' "$body" "$OSC7577_TOKEN" | sha256sum)
	else
		mac=$(printf '%s:%s' "$body" "$OSC7577_TOKEN" | shasum -a 256)
	fi
	printf '\033]7577;%s:mac=%s\033\\' "$body" "${mac%% *}"
}
enc() { printf '%s' "$1" | base64 | tr -d '\r\n'; }
argv="$(enc /bin/sh),$(enc "$0")"
for a in "$@"; do argv="$argv,$(enc "$a")"; done
report "argv=$argv:cwd=$(enc "$PWD")" 2>/dev/null
IFS= read -r _ || :
report clear=1 2>/dev/null
exec "$@"
`

// EnsureRestScript writes the rest script into dir (when it isn't there as
// it should be) and answers its path.
func EnsureRestScript(dir string) (string, error) {
	file := filepath.Join(dir, RestScriptName)
	if have, err := os.ReadFile(file); err == nil && bytes.Equal(have, []byte(RestScript)) {
		return file, nil
	}
	if err := writeWhole(file, "rest", []byte(RestScript)); err != nil {
		return "", err
	}
	return file, nil
}

func foregroundArgv(t *jsonx.Object) []string {
	fg := objOf(t.Val("foreground"))
	argv := strsOf(val(fg, "argv"))
	if len(argv) == 0 {
		if name, _ := strAt(fg, "name"); name != "" {
			argv = []string{name}
		}
	}
	return argv
}

// IsRestingTerminal is whether the terminal runs the rest script.
func IsRestingTerminal(t *jsonx.Object) bool {
	if t == nil {
		return false
	}
	for _, a := range foregroundArgv(t) {
		if baseName(a) == RestScriptName {
			return true
		}
	}
	return false
}

// restShell is the command line that runs the terminal's shell again: its
// foreground's, a login dash (`-zsh`) as -l. Nil for none to run.
func restShell(t *jsonx.Object) []string {
	argv := foregroundArgv(t)
	if len(argv) == 0 || argv[0] == "" || !shells[programName(argv[0])] {
		return nil
	}
	if strings.HasPrefix(argv[0], "-") {
		return append([]string{argv[0][1:], "-l"}, argv[1:]...)
	}
	return append([]string(nil), argv...)
}

// Rest puts a chat's idle shell to rest (see the top), and answers whether
// it did now. A terminal on another machine, on Windows, already resting,
// running anything but a shell, or whose shell is busy or asks something
// is left as it is.
func (s *CoreSource) Rest(pane, script string) (bool, error) {
	if s.opts.Windows || MachineOf(pane) != "" || script == "" {
		return false, nil
	}
	t, err := s.shellNow(pane, false)
	if err != nil {
		return false, err
	}
	if st := val(t, "state"); jsonx.Truthy(st) && st != "live" {
		return false, nil
	}
	if IsRestingTerminal(t) || !IsShellTerminal(t) || s.Claude.AgentOf(t) != "" {
		return false, nil
	}
	shell := restShell(t)
	if shell == nil {
		return false, nil
	}
	// A shell at rest: its screen stays as it is, and asks nothing.
	before, ok := s.screenText(pane)
	if !ok || ShellQuestion(before) != "" || restAsks.MatchString(jsTrim(lastLine(before))) {
		return false, nil
	}
	s.sleep(1_000)
	if after, ok := s.screenText(pane); !ok || after != before {
		return false, nil
	}
	// Ctrl+U drops whatever was left typed on the line; the space keeps
	// the line out of the shell's history.
	line := "\x15 exec /bin/sh " + shellQuote(script) + " --typed"
	for _, a := range shell {
		line += " " + shellQuote(a)
	}
	if err := s.typeInto(pane, line+"\r", t); err != nil {
		return false, err
	}
	for waited := 0; waited < 5_000; waited += pollMS {
		s.sleep(pollMS)
		if now, err := s.terminal(pane); err == nil && IsRestingTerminal(now) {
			return true, nil
		}
	}
	return false, &RPCError{Code: "invalid_state", Message: "pane " + coreID(pane) + " didn't rest"}
}

// WakeShell runs a resting terminal's shell again (the Enter its rest
// script waits for) and waits for it; answers whether the pane was resting.
func (s *CoreSource) WakeShell(pane string) (bool, error) {
	t, err := s.terminal(pane)
	if err != nil {
		return false, err
	}
	if !IsRestingTerminal(t) {
		return false, nil
	}
	if err := s.typeInto(pane, "\r", t); err != nil {
		return true, err
	}
	for waited := 0; waited < 10_000; waited += pollMS {
		s.sleep(pollMS)
		now, err := s.terminal(pane)
		if err == nil && !IsRestingTerminal(now) && IsShellTerminal(now) {
			return true, nil
		}
	}
	return true, &RPCError{Code: "invalid_state", Message: "pane " + coreID(pane) + " is not an available shell: its shell didn't start again"}
}
