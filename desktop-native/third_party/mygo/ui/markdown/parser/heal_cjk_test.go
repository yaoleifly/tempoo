package parser

import "testing"

func TestHealTrimsUnclosedCJKMarkers(t *testing.T) {
	if got := trimTrailingMarkers("这是**"); got != "这是" {
		t.Fatalf("expected CJK trailing ** to be trimmed, got %q", got)
	}
	if got := trimTrailingMarkers("中文~~"); got != "中文" {
		t.Fatalf("expected CJK trailing ~~ to be trimmed, got %q", got)
	}
	// ASCII word-internal underscores must still stay untouched.
	if got := trimTrailingMarkers("foo_"); got != "foo_" {
		t.Fatalf("expected ASCII trailing _ after letter to stay untouched, got %q", got)
	}
}
