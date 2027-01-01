package acphost

import (
	"sort"
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/remotehosts"
)

// G279c-2e: agentLaunch's SSH branch and acp-remote-launch.ts. An SSH
// project's agent runs on its host over ssh: ACP is JSON-RPC over the
// agent's stdin/stdout, which are the ssh channel's.

// RemoteSSH is the SSH host of a project as agentLaunch uses it.
type RemoteSSH struct {
	// Bin is sshBin(); Args are buildSshArgs(host).
	Bin  string
	Args []string
	// Target is host.sshTarget; Name its display name.
	Target, Name string
}

var remoteEnvNameRE = lazyre.New(`^[A-Za-z_][A-Za-z0-9_]*$`)

// remoteEnvLine is remoteAcpEnvLine: the agent's environment as one line of
// shell, the first thing the script reads from its stdin ("" when there is
// nothing to set). It holds the linked provider's key: on ssh's command line
// every process list showed it, here and on the host.
func remoteEnvLine(env map[string]*string) string {
	keys := make([]string, 0, len(env))
	for k, v := range env {
		if v != nil && remoteEnvNameRE.MatchString(k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return ""
	}
	line := "export"
	for _, k := range keys {
		line += " " + k + "=" + strings.ReplaceAll(remotehosts.Shq(*env[k]), "\n", `'"$alma_nl"'`)
	}
	// A line break inside a value would end the line.
	if strings.Contains(line, "$alma_nl") {
		line = `alma_nl=$(printf '\nx'); alma_nl=${alma_nl%x}; ` + line
	}
	return line + "\n"
}

// remoteAgentScript is remoteAcpAgentScript: the script ssh runs on the
// host. With env, its first line of stdin is remoteEnvLine(env). fd 3
// carries the real stdout past the login profile.
func remoteAgentScript(cwd, command string, args []string, env map[string]*string) string {
	missing := "{ echo " + remotehosts.Shq("alma: the project folder is not on the host: "+cwd) + " >&2; exit 97; }"
	words := make([]string, 0, len(args)+1)
	for _, w := range append([]string{command}, args...) {
		words = append(words, remotehosts.Shq(w))
	}
	run := "exec " + strings.Join(words, " ") + " 1>&3 3>&-"
	prefix := ""
	if remoteEnvLine(env) != "" {
		prefix = `IFS= read -r alma_env && eval "$alma_env"; unset alma_env; `
	}
	return prefix + remotehosts.RemoteCdExpr(cwd) + " || " + missing + "; exec sh -lc " + remotehosts.Shq(run) + " 3>&1 1>&2"
}

// remoteAgentArgs is agentLaunch's ssh argv after the program:
// buildSshArgs, -T, the target and remoteAcpSshCommand(script).
func remoteAgentArgs(r RemoteSSH, script string) []string {
	out := append(append([]string{}, r.Args...), "-T", r.Target)
	return append(out, "sh -c "+remotehosts.Shq(script))
}
