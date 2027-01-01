package herdr

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// queueAgy is an agy at work with messages waiting, as 1.6.4 does it: ↑ puts
// them all in the input box, with none waiting the last message sent. ⌃U and
// ⌃K each take what is on their side of the caret, which stands at the end
// of the first line.
type queueAgy struct {
	*fakeBackend
	mu     sync.Mutex
	queue  []string
	box    string
	last   string
	chat   []string
	cut    int      // rows are cut to this many characters
	high   int      // rows the box shows at most
	before func()   // runs as ↑ comes in
	screen string   // in place of the input box
	tasks  []string // of its background tasks
	sent   []string
}

// agyTasksShown is two background tasks as 1.6.4 lists them under the box.
var agyTasksShown = []string{"  ● [17:30:03] bash ./two.sh running", "  ● [17:29:06] bash ./build.sh running"}

// absorb is the agent taking in what waits, as one message.
func (b *queueAgy) absorb() {
	b.last = strings.Join(b.queue, "\n")
	b.chat = append(b.chat, b.last)
	b.queue = nil
}

func (b *queueAgy) draw() string {
	var out []string
	for _, m := range b.chat {
		out = append(out, "> "+strings.ReplaceAll(m, "\n", "\n  "), "", "● Bash(sleep 40)", "")
	}
	out = append(out, "⣽ Running command...")
	for i, q := range b.queue {
		row, more, _ := strings.Cut(q, "\n")
		if len(row) > b.cut {
			row = row[:b.cut] + "..."
		} else if more != "" {
			row += "..."
		}
		if i == len(b.queue)-1 {
			row += " (alt+m to send immediately)"
		}
		out = append(out, "▸ "+row)
	}
	rule := strings.Repeat("─", 40)
	box := strings.Split(b.box, "\n")
	if len(box) > b.high {
		box = append([]string{"↑ 9 more lines"}, box[len(box)-b.high:]...)
	}
	foot := "esc to cancel"
	if len(b.queue) > 0 {
		foot = "Press up to edit queued messages"
	}
	out = append(out, rule, "> "+strings.Join(box, "\n  "), rule)
	if len(b.tasks) > 0 {
		out = append(append(out, b.tasks...), rule)
		foot += "   accept-edits · 1 task(s) · /tasks"
	}
	return strings.Join(append(out, "  "+foot), "\n")
}

func (b *queueAgy) Call(method string, params any, _ time.Duration) (any, error) {
	p, _ := jsonx.AsObject(params)
	b.mu.Lock()
	defer b.mu.Unlock()
	switch method {
	case "pane.send_text":
		text, _ := p.Val("text").(string)
		b.sent = append(b.sent, "text")
		first, rest, _ := strings.Cut(b.box, "\n")
		if strings.Contains(text, "\x15") {
			first = ""
		}
		if n := strings.Count(text, "\x0b"); n > 2*strings.Count(rest, "\n") {
			rest = ""
		}
		b.box = strings.TrimSuffix(first+"\n"+rest, "\n")
	case "pane.send_keys":
		for _, k := range asAnyList(p.Val("keys")) {
			key, _ := k.(string)
			b.sent = append(b.sent, key)
			if key != "up" || b.box != "" {
				continue
			}
			if b.before != nil {
				b.before()
			}
			if b.box = strings.Join(b.queue, "\n"); len(b.queue) == 0 {
				b.box = b.last
			}
			b.queue = nil
		}
	case "pane.read":
		if b.screen != "" {
			return obj("read", obj("text", b.screen)), nil
		}
		return obj("read", obj("text", b.draw())), nil
	}
	return obj(), nil
}

func TestTakeAgyQueue(t *testing.T) {
	long := strings.TrimSuffix(strings.Repeat("a line\n", 30), "\n")
	wide := "a message much wider than the row that agy keeps for it"
	for _, c := range []struct {
		name  string
		queue []string
		asked []string
		setup func(*queueAgy)
		want  []string
		code  string
		sent  []string
	}{
		{name: "one", queue: []string{"fix teh test"}, want: []string{"fix teh test"}, sent: []string{"up", "text"}},
		{name: "several", queue: []string{"one", "two\nlines", "three"}, asked: []string{"two\nlines"}, want: []string{"one", "two\nlines", "three"}, sent: []string{"up", "text"}},
		{name: "wider than its row", queue: []string{wide}, asked: []string{wide}, want: []string{wide}, sent: []string{"up", "text"}},
		{name: "more than the box shows", queue: []string{long}, asked: []string{long}, want: []string{long}, sent: []string{"up", "text"}},
		{name: "typed in the terminal and cut", queue: []string{wide}, code: "queue_cut"},
		{name: "another agent's note", queue: []string{"<hc>done</hc>", "mine"}, code: "queue_cut"},
		{name: "a draft in the terminal goes first", queue: []string{"one"}, setup: func(b *queueAgy) { b.box = "half typed" }, want: []string{"one"}, sent: []string{"text", "up", "text"}},
		{name: "taken in before", setup: func(b *queueAgy) { b.last = "sent" }, code: "queue_empty"},
		{name: "taken in meanwhile", queue: []string{"one", "two"}, setup: func(b *queueAgy) { b.before = b.absorb }, code: "queue_empty", sent: []string{"up", "text"}},
		// The same words said before are no sign of it.
		{name: "said before", queue: []string{"go on"}, setup: func(b *queueAgy) { b.chat = []string{"go on"} }, want: []string{"go on"}, sent: []string{"up", "text"}},
		{name: "with tasks in the background", queue: []string{"one", "two"}, setup: func(b *queueAgy) { b.tasks = agyTasksShown; b.box = "half typed" }, want: []string{"one", "two"}, sent: []string{"text", "up", "text"}},
		{name: "a question up", queue: []string{"one"}, setup: func(b *queueAgy) { b.screen = "Do you want to run this?\n> 1. Yes\n  2. No\n\nesc to cancel" }, code: "agent_blocked"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := &queueAgy{fakeBackend: snapsClient(jobj(t, `{"panes":[]}`)), queue: c.queue, cut: 24, high: 20}
			if c.setup != nil {
				c.setup(b)
			}
			r := NewRuntime(RuntimeOptions{DataDir: t.TempDir(), Old: b, NoCore: true, Home: t.TempDir(),
				Hub: HerdrHubOptions{Present: func(s string) bool { return s == hereSock }, Clock: newFakeClock()}})
			r.Calls.Pause = func(int) {}
			for _, a := range c.asked {
				r.agyQueue.prompted("w1:p1", a, r.o.Now())
			}
			got, err := r.takeQueued("w1:p1", &herdrtranscript.Transcript{Format: herdrtranscript.Agy})
			code := ""
			if e, ok := err.(*RPCError); ok {
				code = e.Code
			} else if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, c.want) || code != c.code || !slices.Equal(b.sent, c.sent) {
				t.Errorf("got %q, code %q, sent %q; want %q, %q, %q", got, code, b.sent, c.want, c.code, c.sent)
			}
			if b.box != "" && c.sent != nil {
				t.Errorf("left %q in the agent's box", b.box)
			}
		})
	}
}

func TestAgyQueueEditable(t *testing.T) {
	for _, c := range []struct {
		name  string
		rows  []string
		asked []string
		want  bool
	}{
		{"whole rows", []string{"▸ one", "▸ two"}, nil, true},
		{"one cut", []string{"▸ one", "▸ two and..."}, nil, false},
		{"cut, and known", []string{"▸ one", "▸ two and..."}, []string{"two and three"}, true},
		{"a note among them", []string{"▸ one", "▸ <hc from=\"w1:p2\">done</hc>", "▸ two"}, nil, false},
		{"a note cut before its end", []string{"▸ one", "▸ <hc from=\"w1:p2\">all of...", "▸ two"}, nil, false},
		{"on their way in", []string{"▸ one", "  ⎿  Sending to agent..."}, nil, false},
	} {
		q, ok := AgyQueuedOn(agyWaiting("", c.rows...), c.asked)
		if !ok || len(q) == 0 {
			t.Fatal(c.name, q, ok)
		}
		for _, m := range q {
			if m.Editable != c.want {
				t.Errorf("%s: %+v", c.name, m)
			}
		}
	}
}
