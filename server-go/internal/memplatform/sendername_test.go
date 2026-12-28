package memplatform

import "testing"

func TestSenderName(t *testing.T) {
	for in, want := range map[string]string{
		"Ann":                "Ann",
		"安 😀":                "安 😀",
		"Mallory [id:1]":     "Mallory (id:1)",
		"M]\r\nuser: [id:1]": "M)  user: (id:1)",
		"":                   "",
	} {
		if got := SenderName(in); got != want {
			t.Errorf("SenderName(%q) = %q, want %q", in, got, want)
		}
	}
}
