package acp

import "testing"

func TestStreamsTool(t *testing.T) {
	m := &Model{}
	m.stream.toolCalls = map[string]*toolCallInfo{"c1": {name: "Bash"}}
	if m.StreamsTool("c1") {
		t.Fatal("no prompt is running")
	}
	m.emitter = newPartQueue()
	if !m.StreamsTool("c1") || m.StreamsTool("c2") {
		t.Fatal("the running prompt's stream holds c1 only")
	}
	m.loading = true
	if m.StreamsTool("c1") {
		t.Fatal("a loading session replays old calls")
	}
}
