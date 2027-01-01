package app

import "testing"

func TestUX27PalHit(t *testing.T) {
	kw := []string{"new", "chat", "thread"}
	if palHit("action:new-chat", "New Chat", kw, "newchat") < 0 {
		t.Error("newchat should find New Chat")
	}
	if palHit("action:new-chat", "New Chat", kw, "nwct") < 0 {
		t.Error("letters in order should find New Chat")
	}
	if palHit("action:new-chat", "New Chat", kw, "zzz") >= 0 {
		t.Error("zzz matched")
	}
	if palHit("action:x", "Show line numbers", []string{"line"}, "line") <= palHit("action:y", "Line Wrap", []string{"line"}, "line") {
		t.Error("a label starting with the search should lead")
	}
	if palHit("a", "Debug mode", []string{"developer", "Debug mode"}, "developer") != 5000 {
		t.Error("a keyword-only match should come after label matches")
	}
	rows := []palRow{{value: "a"}, {value: "b"}, {value: "c"}}
	got := palRanked(rows, []int{5000, 1000, 1000})
	if got[0].value != "b" || got[1].value != "c" || got[2].value != "a" {
		t.Errorf("order %v", got)
	}
}
