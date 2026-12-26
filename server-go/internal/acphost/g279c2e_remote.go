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

// remoteAgentScript is remoteAcpAgentScript: the script ssh runs on the
// host. fd 3 carries the real stdout past the login profile.
func remoteAgentScript(cwd, command string, args []string, env map[string]*string) string {
	keys := make([]string, 0, len(env))
	for k, v := range env {
		if v != nil && remoteEnvNameRE.MatchString(k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	exports := make([]string, len(keys))
	for i, k := range keys {
		exports[i] = k + "=" + remotehosts.Shq(*env[k])
	}
	missing := "{ echo " + remotehosts.Shq("alma: the project folder is not on the host: "+cwd) + " >&2; exit 97; }"
	words := make([]string, 0, len(args)+1)
	for _, w := range append([]string{command}, args...) {
		words = append(words, remotehosts.Shq(w))
	}
	run := "exec " + strings.Join(words, " ") + " 1>&3 3>&-"
	prefix := ""
	if len(exports) > 0 {
		prefix = "export " + strings.Join(exports, " ") + "; "
	}
	return prefix + remotehosts.RemoteCdExpr(cwd) + " || " + missing + "; exec sh -lc " + remotehosts.Shq(run) + " 3>&1 1>&2"
}

// remoteAgentArgs is agentLaunch's ssh argv after the program:
// buildSshArgs, -T, the target and remoteAcpSshCommand(script).
func remoteAgentArgs(r RemoteSSH, script string) []string {
	out := append(append([]string{}, r.Args...), "-T", r.Target)
	return append(out, "sh -c "+remotehosts.Shq(script))
}
