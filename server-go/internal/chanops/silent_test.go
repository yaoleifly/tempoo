package chanops

import "testing"

func TestIsSilentReply(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"NO_REPLY", true},
		{"  NO_REPLY\n", true},
		{"no_reply", true},
		{"`NO_REPLY`", true},
		{"**NO_REPLY**", true},
		{"[NO_REPLY]", true},
		{"(NO_REPLY)", true},
		{"（NO_REPLY）", true},
		{"【NO_REPLY】", true},
		{"NO_REPLY.", true},
		{"NO_REPLY。", true},
		{"SILENT_REPLY", true},
		{"NO_REPLYNO_REPLYNO_REPLY", true},
		{"NO_REPLY\n\n**NO_REPLY**", true},
		{"", false},
		{"   ", false},
		{"I returned NO_REPLY", false},
		{"NO_REPLY — actually wait", false},
		{"NO_REPLY_EXTRA", false},
		{"NO_REPLYNO_REPLY_EXTRA", false},
		{"NO_REPLYHello", false},
		{"好", false},
	}
	for _, tc := range cases {
		if got := IsSilentReply(tc.in); got != tc.want {
			t.Errorf("IsSilentReply(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestIsEmptyStreamError(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"LLM returned empty response after multiple retries. Please try again.", true},
		{"LLM_EMPTY_STREAM", true},
		{"Error: 401 Unauthorized", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsEmptyStreamError(tc.in); got != tc.want {
			t.Errorf("IsEmptyStreamError(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}
