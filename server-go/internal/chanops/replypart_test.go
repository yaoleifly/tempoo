package chanops

import "testing"

// Several NO_REPLY of one turn went to a Telegram group as
// "NO_REPLYNO_REPLYNO_REPLY", and one before an answer went out with it
// (Discord: doraemon). The same cases as electron/channels/bridgeEvents.test.ts.
func TestReplyPart(t *testing.T) {
	type step struct {
		message string
		chunks  []string // the first opens a part
		want    string
	}
	for name, steps := range map[string][]step{
		"before and after an answer": {
			{"a1", []string{"NO", "_REPLY"}, "NO_REPLY"},
			{"a1", []string{"Here ", "it is."}, "Here it is."},
			{"a1", []string{"NO_", "REPLY"}, "Here it is."},
			{"a2", []string{"NO_REPLY"}, "Here it is."},
			{"a2", []string{" Bye."}, "Here it is. Bye."},
		},
		"nothing else": {
			{"a1", []string{"NO_REPLY"}, "NO_REPLY"},
			{"a2", []string{"NO_REPLY"}, "NO_REPLY"},
			{"a3", []string{"NO_REPLY"}, "NO_REPLY"},
		},
		"a sentence that names it": {
			{"a1", []string{"NO_REPLY", " keeps me silent."}, "NO_REPLY keeps me silent."},
			{"a1", []string{"NO_REPLY"}, "NO_REPLY keeps me silent."},
			{"a1", []string{" Yes."}, "NO_REPLY keeps me silent. Yes."},
		},
	} {
		var p ReplyPart
		reply := ""
		for i, s := range steps {
			for j, c := range s.chunks {
				reply = p.Add(reply, s.message, c, j == 0)
			}
			if reply != s.want {
				t.Errorf("%s, step %d: %q, want %q", name, i, reply, s.want)
			}
		}
	}
}

func TestReplyPartFrame(t *testing.T) {
	var p ReplyPart
	reply := p.AddFrame("", "a1", []string{"NO_REPLY", "One.", "NO_REPLY"}, 0)
	if reply != "One." {
		t.Fatalf("a whole message: %q", reply)
	}
	// The deltas brought "NO_" of the next one.
	reply = p.Add(reply, "a2", "NO_", true)
	reply = p.AddFrame(reply, "a2", []string{"NO_REPLY", " Two."}, len("NO_"))
	if reply != "One. Two." {
		t.Fatalf("a message the deltas began: %q", reply)
	}
	// The bridge put another text in its place.
	if reply = p.Add("Early.", "a2", " More.", false); reply != "Early. More." {
		t.Fatalf("after another text: %q", reply)
	}
}

func TestJoinParts(t *testing.T) {
	for _, c := range []struct {
		in   []string
		want string
	}{
		{[]string{"NO_REPLY", "Here it is."}, "Here it is."},
		{[]string{"One.", "NO_REPLY", "Two."}, "One.\nTwo."},
		{[]string{"NO_REPLY", "**NO_REPLY**\n"}, "NO_REPLY"},
		{[]string{"Say NO_REPLY to stay silent."}, "Say NO_REPLY to stay silent."},
		{nil, ""},
	} {
		if got := JoinParts(c.in); got != c.want {
			t.Errorf("JoinParts(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
