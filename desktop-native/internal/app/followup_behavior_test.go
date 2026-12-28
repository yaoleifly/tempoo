package app

import "testing"

// chat.followUpBehavior: the send key queues (default) or steers a
// running reply, ⌘↩ (steerOnce) does the other, QuickChat always steers.
func TestFollowUpBehavior(t *testing.T) {
	a, _ := liveApp()
	a.cmpInit()
	steers := func(flip bool) bool {
		a.cmp.steerOnce = flip
		defer func() { a.cmp.steerOnce = false }()
		return a.cmpFollowUpSteers()
	}
	for _, tc := range []struct {
		name         string
		tree         map[string]any
		enter, cmdCR bool
	}{
		{"unset", nil, false, true},
		{"queue", map[string]any{"chat": map[string]any{"followUpBehavior": "queue"}}, false, true},
		{"steer", map[string]any{"chat": map[string]any{"followUpBehavior": "steer"}}, true, false},
		{"junk", map[string]any{"chat": map[string]any{"followUpBehavior": 3.0}}, false, true},
	} {
		a.settingsTree = tc.tree
		if got := steers(false); got != tc.enter {
			t.Errorf("%s: Enter steers=%v, want %v", tc.name, got, tc.enter)
		}
		if got := steers(true); got != tc.cmdCR {
			t.Errorf("%s: ⌘↩ steers=%v, want %v", tc.name, got, tc.cmdCR)
		}
		// A coding agent's chat has its own (TestAgentFollowUpBehavior):
		// Steer here stopped the agent there (yetone/alma#393).
		if a.hdcInterrupts(false, true) || !a.hdcInterrupts(true, true) {
			t.Errorf("%s: the setting changed Enter in an agent's chat", tc.name)
		}
		if a.followUpSteerDefault() != tc.enter {
			t.Errorf("%s: the streaming button's label disagrees with Enter", tc.name)
		}
	}
	a.qw.quick = true
	a.settingsTree = nil
	if !steers(false) || !steers(true) {
		t.Error("QuickChat did not steer")
	}
	if settingsDefaults["chat.followUpBehavior"] != "queue" {
		t.Errorf("default %v", settingsDefaults["chat.followUpBehavior"])
	}
	if settingsDefaults["chat.agentFollowUpBehavior"] != "agent" {
		t.Errorf("agents' default %v", settingsDefaults["chat.agentFollowUpBehavior"])
	}
	found := 0
	for _, p := range settingsResetPaths["chat"] {
		if p == "chat.followUpBehavior" || p == "chat.agentFollowUpBehavior" {
			found++
		}
	}
	if found != 2 {
		t.Error("Restore defaults leaves a follow-up setting")
	}
}

// chat.agentFollowUpBehavior: Enter hands a working agent the message
// (default) or stops its turn first, ⌘Enter does the other, and nothing
// stops an idle one.
func TestAgentFollowUpBehavior(t *testing.T) {
	a, _ := liveApp()
	for _, tc := range []struct {
		name  string
		value any
		enter bool
	}{
		{"unset", nil, false},
		{"agent", "agent", false},
		{"stop", "stop", true},
		{"junk", 3.0, false},
	} {
		chat := map[string]any{}
		if tc.value != nil {
			chat["agentFollowUpBehavior"] = tc.value
		}
		a.settingsTree = map[string]any{"chat": chat}
		if a.hdcInterrupts(false, true) != tc.enter || a.hdcInterrupts(true, true) == tc.enter {
			t.Errorf("%s: Enter stops=%v, ⌘Enter stops=%v", tc.name, a.hdcInterrupts(false, true), a.hdcInterrupts(true, true))
		}
		if a.hdcInterrupts(false, false) || a.hdcInterrupts(true, false) {
			t.Errorf("%s: an idle agent was stopped", tc.name)
		}
		if a.followUpSteerDefault() {
			t.Errorf("%s: it steers Alma's own chats", tc.name)
		}
	}
}
