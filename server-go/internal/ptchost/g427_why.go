package ptchost

// G427: a run_script call forwarded to Node said only "bridge <-" in the
// wake reason (ptchost reaches Node without a nodebridge call to name).
// The forward now names itself: "bridge ptchost (almaTool Bash)".

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

var toolWordRe = lazyre.New(`^[A-Za-z][A-Za-z0-9_]{0,39}$`)

// toolWord is a tool name fit for a wake reason: a built-in or plugin tool
// name as it is, "mcp" for an MCP server's tool (its name holds the
// server's, which the user chose) and "other" for anything else.
func toolWord(name string) string {
	switch {
	case strings.HasPrefix(name, "mcp__"):
		return "mcp"
	case toolWordRe.MatchString(name) && !strings.Contains(name, "__"):
		return name
	}
	return "other"
}
