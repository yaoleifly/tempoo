package app

import (
	"slices"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// Recruit opens on the role the barracks is filtered to (Discord: jym).
func TestLgRecruitRole(t *testing.T) {
	for in, want := range map[string]string{"all": "eng", "": "eng", "rev": "rev", "sco": "sco", "cmd": "cmd", "eng": "eng", "x": "eng"} {
		if got := lgRecruitRole(in); got != want {
			t.Fatalf("lgRecruitRole(%q) = %q, want %q", in, got, want)
		}
	}
}

// An empty or still-loading models answer is asked for again; a full one
// stands (Discord: jym — omp's list never came, nor any on a remote computer).
func TestLgLaunchStale(t *testing.T) {
	if !lgLaunchStale(herdr.AgentLaunch{}) || !lgLaunchStale(herdr.AgentLaunch{Models: []herdr.AgentModelOption{{ID: "m"}}, Loading: true}) {
		t.Fatal("an empty or loading answer stands")
	}
	if lgLaunchStale(herdr.AgentLaunch{Models: []herdr.AgentModelOption{{ID: "m"}}}) {
		t.Fatal("a full answer is asked again")
	}
}

func TestLgAgentIncludesOpenCode(t *testing.T) {
	if got := lgAgent("opencode"); got != "OpenCode" {
		t.Fatalf("lgAgent(opencode) = %q, want OpenCode", got)
	}
	if !slices.Contains(lgAgentOpts(), selOpt{"opencode", "OpenCode"}) {
		t.Fatalf("lgAgentOpts() missing OpenCode: %v", lgAgentOpts())
	}
}
