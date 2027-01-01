package herdr

import "testing"

func TestAgentModelSwitchUnified(t *testing.T) {
	cases := []struct {
		agent     string
		wantOK    bool
		modelArg  string
		wantModel string
		effortArg string
		wantEff   string
	}{
		{"claude", true, "opus", "/model opus", "high", "/effort high"},
		{"codex", true, "gpt-5.6", "/model gpt-5.6", "high", "/model --reasoning=high"},
		{"agy", true, "gemini-4-neon-high", "/model gemini-4-neon-high", "xhigh", "/effort xhigh"},
		{"pi", true, "anthropic/claude-opus-5-5", "/model anthropic/claude-opus-5-5", "high", "/thinking high"},
		{"omp", true, "anthropic/claude-opus-5-5", "/switch anthropic/claude-opus-5-5", "xhigh", "/effort xhigh"},
		{"grok", true, "grok-4.7", "/model grok-4.7", "high", "/effort high"},
		{"codebuddy", true, "custom-local:m1", "/model custom-local:m1", "max", "/effort max"},
		{"opencode", true, "anthropic/claude-opus-5-5", "/model anthropic/claude-opus-5-5", "high", "/effort high"},
		{"amp", false, "", "", "", ""},
	}
	for _, tc := range cases {
		spec, ok := AgentModelSwitch(tc.agent)
		if ok != tc.wantOK {
			t.Errorf("AgentModelSwitch(%q) ok=%v, want %v", tc.agent, ok, tc.wantOK)
			continue
		}
		if !ok {
			continue
		}
		if got := spec.ModelCommand(tc.modelArg); got != tc.wantModel {
			t.Errorf("%s ModelCommand(%q) = %q, want %q", tc.agent, tc.modelArg, got, tc.wantModel)
		}
		if got := spec.EffortCommand(tc.effortArg); got != tc.wantEff {
			t.Errorf("%s EffortCommand(%q) = %q, want %q", tc.agent, tc.effortArg, got, tc.wantEff)
		}
	}
}

func TestCommandOpensScreenInChatModelSwitches(t *testing.T) {
	for _, tc := range []struct {
		agent, cmd string
		want       bool
	}{
		{"pi", "/model anthropic/claude-opus-5-5", false},
		{"pi", "/thinking high", false},
		{"omp", "/switch anthropic/claude-opus-5-5", false},
		{"omp", "/effort xhigh", false},
		{"grok", "/model grok-4.7", false},
		{"grok", "/effort high", false},
		{"grok", "/help", true},
		{"opencode", "/model anthropic/claude-opus-5-5", false},
		{"opencode", "/effort default", false},
		{"opencode", "/model", true},
		{"opencode", "/models", true},
	} {
		p := ChatPane{Agent: tc.agent}
		if got := p.CommandOpensScreen(tc.cmd); got != tc.want {
			t.Errorf("CommandOpensScreen(%q, %q) = %v, want %v", tc.agent, tc.cmd, got, tc.want)
		}
	}
}

func TestParseSnapshotPaneHealthAndDisconnectedRestart(t *testing.T) {
	raw := []byte(`{
		"version": "herdr-core",
		"workspaces": [{"workspace_id": "w1", "label": "app"}],
		"tabs": [{"tab_id": "t1", "workspace_id": "w1", "number": 1}],
		"panes": [{
			"pane_id": "hc:t2x",
			"workspace_id": "w1",
			"tab_id": "t1",
			"agent": "codex",
			"agent_status": "blocked",
			"blocked_kind": "disconnected",
			"disconnected": {
				"agent": "codex",
				"session_id": "sess-99",
				"command": "codex resume sess-99",
				"reason": "Disconnected from this task."
			}
		},{
			"pane_id": "hc:t3x",
			"workspace_id": "w1",
			"tab_id": "t1",
			"agent": "codex",
			"agent_status": "blocked",
			"blocked_kind": "usage_limit",
			"usage_limit": {
				"message": "You've hit your usage limit.",
				"reset_text": "3:06 PM",
				"reset_at": 1797318360000
			},
			"scheduled_resume": {
				"send_at": 1797318390000,
				"text": "Continue"
			}
		}]
	}`)
	snap := ParseSnapshotJSON(raw)
	p1 := snap.FindPane("hc:t2x")
	if p1 == nil || p1.Disconnected == nil || p1.Disconnected.SessionID != "sess-99" {
		t.Fatalf("disconnected pane not parsed: %+v", p1)
	}
	if !PaneOpensAsChat(*p1) || !PaneCanRestart(*p1) {
		t.Errorf("disconnected pane must stay chat-capable and resumable")
	}
	p2 := snap.FindPane("hc:t3x")
	if p2 == nil || p2.UsageLimit == nil || p2.UsageLimit.ResetText != "3:06 PM" || p2.ScheduledResume == nil {
		t.Fatalf("usage_limit / scheduled_resume not parsed: %+v", p2)
	}
}
