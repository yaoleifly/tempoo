package herdr

import (
	"slices"
	"testing"
)

func TestStartArgsFollowSkipPermissions(t *testing.T) {
	defer SetSkipPermissions(false)
	if a := StartArgs("claude"); a != nil {
		t.Fatalf("off: %v", a)
	}
	SetSkipPermissions(true)
	for _, tc := range []struct {
		kind AgentKind
		want []string
	}{
		{"claude", []string{"--dangerously-skip-permissions"}},
		{"codex", []string{"--dangerously-bypass-approvals-and-sandbox"}},
		{"agy", []string{"--dangerously-skip-permissions"}},
		{"omp", []string{"--auto-approve"}},
		{"pi", []string{"--approve"}},
		{"opencode", []string{"--auto"}},
		{"grok", []string{"--always-approve"}},
		{"codebuddy", []string{"--dangerously-skip-permissions"}},
		{"devin", []string{"--permission-mode", "dangerous"}},
		{"hermes", []string{"--yolo"}},
		{"amp", []string{"--dangerously-allow-all"}},
		{"gemini", []string{"--yolo"}},
		{"unknown", nil},
	} {
		if got := StartArgs(tc.kind); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.kind, got, tc.want)
		}
	}
}
