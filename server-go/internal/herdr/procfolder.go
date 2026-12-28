package herdr

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// trimWindowsFolder is a folder as Windows keeps it for a process, without
// the slash it ends in (a drive's root has one).
func trimWindowsFolder(dir string) string {
	if len(dir) > 3 {
		return strings.TrimSuffix(dir, `\`)
	}
	return dir
}

// followAgentFolders gives each terminal the folder of the agent in it. On
// Windows hc's foreground is the terminal's shell whatever runs in it, and a
// PowerShell never moves its own process on a cd: a Codex started after one
// was looked for in the folder the terminal had opened in, and its pane said
// no session had started (Discord: suhan, zSaber).
func (s *CoreSource) followAgentFolders(local []*jsonx.Object) {
	if !s.opts.Windows {
		return
	}
	for _, t := range local {
		if !IsShellTerminal(t) {
			continue
		}
		pid, _, ok := s.Claude.AgentUnderShell(t)
		if !ok {
			continue
		}
		dir := s.opts.ProcessFolder(pid)
		fg := objOf(t.Val("foreground"))
		if at, _ := strAt(fg, "cwd"); dir == "" || dir == at || fg == nil {
			continue
		}
		own := fg.Clone() // the terminal is this read's, its foreground is not
		own.Set("cwd", dir)
		t.Set("foreground", own)
	}
}

// codexFolder is the folder a terminal's Codex files its thread under.
func (s *CoreSessions) codexFolder(t *jsonx.Object) string {
	argv := fgArgv(t)
	if shellMayHoldAgent(s.d.Windows, t) {
		if _, a, ok := s.d.Claude.AgentUnderShell(t); ok {
			argv = a
		}
	}
	return herdrtranscript.CodexFolder(cwdOf(t), argv)
}
