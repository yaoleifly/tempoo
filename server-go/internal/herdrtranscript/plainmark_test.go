package herdrtranscript

import "testing"

// A message sent with PlainMark in front is shown as the person typed it.
func TestPlainMarkIsNotShown(t *testing.T) {
	const sent, typed = "\u200b!766\n文本", "!766\n文本"
	if it := userItem("a", "", sent, nil); it == nil || it.Kind != "user" || it.Text != typed {
		t.Errorf("userItem = %+v, want the text %q", it, typed)
	}
	if got := AgyUserText("<USER_REQUEST>\n" + sent + "\n</USER_REQUEST>"); got != typed {
		t.Errorf("AgyUserText = %q, want %q", got, typed)
	}
	for _, s := range []string{"\u200bhello", "!ls", "", "\u200b"} {
		if got := stripPlainMark(s); got != s {
			t.Errorf("stripPlainMark(%q) = %q, want it as it is", s, got)
		}
	}
}
