package app

import (
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Discord (xiaoyumuxi): a BashOutput row names the shell it reads.
func TestMsgShellCmdNamesTheShell(t *testing.T) {
	m := &api.Message{}
	m.Message.Parts = []api.Part{
		{Type: "tool-Bash", ToolCallID: "c1", State: "output-available",
			Input:  []byte(`{"command":"pnpm dev","description":"Start dev server","run_in_background":true}`),
			Output: []byte(`{"bash_id":"sh-1","command":"pnpm dev","description":"Start dev server","background":true}`)},
		{Type: "tool-Bash", ToolCallID: "c2", State: "output-available",
			Input:  []byte(`{"command":"sleep 99"}`),
			Output: []byte(`{"bash_id":"sh-2","background":true}`)},
	}
	new(App).msgNoteShells(m)
	read := func(id string) msgRowLabel {
		return msgRowFor(&api.Part{Type: "tool-BashOutput", State: "output-available", Input: []byte(`{"bash_id":"` + id + `"}`)})
	}
	if r := read("sh-1"); r.object != "Start dev server" {
		t.Fatalf("sh-1 object = %q", r.object)
	}
	if r := read("sh-2"); r.object != "sleep 99" {
		t.Fatalf("sh-2 object = %q", r.object)
	}
	if r := read("sh-9"); r.object == "" || r.object == "sleep 99" {
		t.Fatalf("unknown shell object = %q", r.object)
	}
}
