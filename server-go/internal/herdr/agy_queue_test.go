package herdr

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// agyWaiting is agy 1.6.4's screen with a command running and rows waiting,
// a draft in the box.
func agyWaiting(draft string, rows ...string) string {
	rule := strings.Repeat("─", 62)
	return "\n> Read-only test\n\n▸ Thought for 6s, 1.2k tokens\n  I will wait first.\n\n● Bash(sleep 40)\n\n⣽ Running command...\n└ Tip: Use /agents to open the panel.\n" +
		strings.Join(rows, "\n") + "\n" + rule + "\n>" + draft + "\n" + rule + "\n  Press up to edit queued messages     accept-edits · Gemini 4 Neon\n\n"
}

func queueTexts(q []herdrtranscript.QueuedMessage) (out []string) {
	for _, m := range q {
		out = append(out, m.Text)
	}
	return out
}

func TestAgyQueuedOn(t *testing.T) {
	const key = " (alt+m to send immediately)"
	q, ok := AgyQueuedOn(agyWaiting("", "▸ First extra: write KIWI once.", "▸ Second extra: write MANGO once."+key), nil)
	if !ok || !reflect.DeepEqual(queueTexts(q), []string{"First extra: write KIWI once.", "Second extra: write MANGO once."}) {
		t.Fatal(q, ok)
	}
	if q[0].SendKeys != nil || !reflect.DeepEqual(q[1].SendKeys, []string{"alt+m"}) || q[0].ID == q[1].ID {
		t.Fatal(q)
	}
	if got := jsonx.MarshalString(herdrtranscript.QueueJS(q[1:])); got != `[{"id":"`+q[1].ID+`","text":"Second extra: write MANGO once.","send_keys":["alt+m"],"editable":true}]` {
		t.Fatal(got)
	}

	// The last line is cut further for the key; another message after it
	// gives it its room back, and it is the same message still.
	one, _ := AgyQueuedOn(agyWaiting("", "▸ Extra 7: a ..."+key), nil)
	two, _ := AgyQueuedOn(agyWaiting("", "▸ Extra 7: a longer message that the narrow screen ...", "▸ x"+key), nil)
	if one[0].ID != two[0].ID || one[0].Text != "Extra 7: a…" || two[0].Text != "Extra 7: a longer message that the narrow screen…" {
		t.Fatal(one, two)
	}

	// What Alma sent is whole again, each message once.
	asked := []string{"Extra 7: a longer message\nthat has two lines", "Extra 7: a longer message\nthat has three\nlines", "not here"}
	q, _ = AgyQueuedOn(agyWaiting("", "▸ Extra 7: a longer message...", "▸ Extra 7: a longer...", "▸ typed in the terminal..."+key), asked)
	if !reflect.DeepEqual(queueTexts(q), []string{asked[0], asked[1], "typed in the terminal…"}) {
		t.Fatal(q)
	}

	// With a draft in the box the key would send the draft too; on their way
	// already, there is nothing to press.
	q, _ = AgyQueuedOn(agyWaiting(" a draft", "▸ First"+key), nil)
	if len(q) != 1 || q[0].Text != "First" || q[0].SendKeys != nil {
		t.Fatal(q)
	}
	q, ok = AgyQueuedOn(agyWaiting("", "▸ First", "▸ Second", "  ⎿  Sending to agent..."), nil)
	if !ok || !reflect.DeepEqual(queueTexts(q), []string{"First", "Second"}) || q[1].SendKeys != nil {
		t.Fatal(q, ok)
	}

	// Background tasks are listed under the box.
	rule := strings.Repeat("─", 62)
	tasks := func(foot string) string { return strings.Join(agyTasksShown, "\n") + "\n" + rule + "\n  " + foot }
	for draft, keys := range map[string][]string{"": {"alt+m"}, " a draft": nil} {
		screen := strings.Replace(agyWaiting(draft, "▸ First", "▸ Second"+key), "  Press up", tasks("Press up"), 1)
		q, ok = AgyQueuedOn(screen, nil)
		if !ok || !reflect.DeepEqual(queueTexts(q), []string{"First", "Second"}) || !q[1].Editable || !reflect.DeepEqual(q[1].SendKeys, keys) {
			t.Fatal(draft, q, ok)
		}
	}
	if q, ok = AgyQueuedOn("  done\n"+rule+"\n>\n"+rule+"\n"+tasks("? for shortcuts    2 task(s) · /tasks"), nil); len(q) != 0 || !ok {
		t.Fatal(q, ok)
	}

	// Subagents, swarm status, and overflow rows under the box are skipped too.
	subagents := "  ● Swarm(Cards)  9 posts\n  ● Agent(worker: ui)  Running · 1m\n  ↓ 1 more\n" + rule + "\n  Press up"
	screen := strings.Replace(agyWaiting("", "▸ First", "▸ Second"+key), "  Press up", subagents, 1)
	if q, ok = AgyQueuedOn(screen, nil); !ok || !reflect.DeepEqual(queueTexts(q), []string{"First", "Second"}) || !q[1].Editable || !reflect.DeepEqual(q[1].SendKeys, []string{"alt+m"}) {
		t.Fatal("subagents panel:", q, ok)
	}

	// Nothing waits: a thought above the box is not a message.
	if q, ok = AgyQueuedOn("▸ Thought for 6s\n"+rule+"\n>\n"+rule+"\n? for shortcuts", nil); len(q) != 0 || !ok {
		t.Fatal(q, ok)
	}
	// A question in the box's place says nothing of the queue.
	for _, screen := range []string{"", "Do you want to run this?\n> 1. Yes\n  2. No\n\nesc to cancel"} {
		if q, ok = AgyQueuedOn(screen, nil); len(q) != 0 || ok {
			t.Fatal(screen, q, ok)
		}
	}
}

func TestChatStreamAgyQueue(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, ".gemini", "antigravity-cli", "brain", agySession, ".system_generated", "logs", "transcript.jsonl")
	writeRows(t, file, agyRows...)
	g := newChatRig(t, home, nil, jobj(t, `{"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"agy","agent_status":"working","cwd":"/w","agent_session":{"agent":"agy","kind":"id","value":"`+agySession+`"}}]}`))
	screen, reads := "", 0
	g.r.Sources.Readers.Call = func(method string, _ any, _ time.Duration) (any, error) {
		if method != "pane.read" {
			t.Errorf("called %s", method)
		}
		reads++
		return obj("read", obj("text", screen)), nil
	}
	long := "Extra: after this one, write MANGO once\nand then stop"
	g.r.Calls.Prompted("w1:p1", long)

	c := g.open("w1:p1", "")
	tick := func(ms float64) []string {
		t.Helper()
		g.advance(ms)
		g.take()
		if c.Tick() != nil {
			t.Fatal("closed")
		}
		if c.agyQueueDone != nil {
			<-c.agyQueueDone
		}
		var out []string
		for _, m := range g.take() {
			if strings.Contains(m, `"type":"queued"`) {
				out = append(out, m)
			}
		}
		return out
	}
	screen = agyWaiting("", "▸ Extra: after ... (alt+m to send immediately)")
	got := tick(1000)
	if len(got) != 1 || !strings.Contains(got[0], `write MANGO once\nand then stop","send_keys":["alt+m"]`) {
		t.Fatal(got)
	}
	// The same rows again say nothing, and the ticks between don't look.
	if got = tick(streamPollMS); len(got) != 0 || reads != 1 {
		t.Fatal(got, reads)
	}
	if got = tick(1000); len(got) != 0 || reads != 2 {
		t.Fatal(got, reads)
	}
	// A question on top of it: what waited waits on.
	screen = "Do you want to run this?\n> 1. Yes\n\nesc to cancel"
	if got = tick(1000); len(got) != 0 || reads != 3 {
		t.Fatal(got, reads)
	}
	if q, ok := g.r.agyQueued("w1:p1", 0); !ok || len(q) != 1 {
		t.Fatal(q, ok)
	}
	// Taken in.
	rule := strings.Repeat("─", 44)
	screen = "● Bash(sleep 40)\n\n⣽ Running command...\n" + rule + "\n>\n" + rule + "\nesc to cancel"
	if got = tick(1000); len(got) != 1 || got[0] != `{"type":"queued","queued":[]}` {
		t.Fatal(got, reads)
	}
}
