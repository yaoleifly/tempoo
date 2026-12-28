package herdr

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// queueClaude is a Claude Code at work with messages in its queue, as 2.1
// does it: ↑ puts them all in the input box and a popAll line for each in
// the session file; with none waiting, it brings up the last message sent.
type queueClaude struct {
	*fakeBackend
	mu     sync.Mutex
	file   string
	queue  []string
	box    string
	last   string
	n      int
	before func() // runs as ↑ comes in
	silent bool   // the session file isn't written
	screen string // in place of the input box
	sent   []string
}

func (b *queueClaude) op(op, content string) {
	b.n++
	l, _ := json.Marshal(map[string]any{"type": "queue-operation", "operation": op,
		"timestamp": time.UnixMilli(int64(b.n)).UTC().Format("2006-01-02T15:04:05.000Z"), "content": content})
	f, _ := os.OpenFile(b.file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	f.Write(append(l, '\n'))
	f.Close()
}

func (b *queueClaude) add(text string) { b.queue = append(b.queue, text); b.op("enqueue", text) }

func (b *queueClaude) absorb() {
	for _, q := range b.queue {
		b.op("remove", q)
		b.last = q
	}
	b.queue = nil
}

func (b *queueClaude) Call(method string, params any, _ time.Duration) (any, error) {
	p, _ := jsonx.AsObject(params)
	b.mu.Lock()
	defer b.mu.Unlock()
	switch method {
	case "agent.prompt":
		text, _ := p.Val("text").(string)
		b.sent = append(b.sent, "prompt "+text)
	case "pane.send_text":
		text, _ := p.Val("text").(string)
		b.sent = append(b.sent, "text")
		if strings.HasPrefix(text, "\x15") {
			b.box = ""
		}
	case "pane.send_keys":
		for _, k := range asAnyList(p.Val("keys")) {
			key, _ := k.(string)
			b.sent = append(b.sent, key)
			if key != "up" {
				continue
			}
			if b.before != nil {
				b.before()
			}
			if len(b.queue) == 0 {
				b.box = b.last
				continue
			}
			b.box = strings.Join(b.queue, "\n")
			if !b.silent {
				for _, q := range b.queue {
					b.op("popAll", q)
				}
			}
			b.queue = nil
		}
	case "pane.read":
		if b.screen != "" {
			return obj("read", obj("text", b.screen)), nil
		}
		box := strings.ReplaceAll(b.box, "\n", "\n  ")
		if strings.Count(box, "\n") > 5 {
			box = "[Pasted text #1 +15 lines]"
		}
		rule := strings.Repeat("─", 40)
		return obj("read", obj("text", "✽ Hashing… (13s)\n\n"+rule+"\n❯ "+box+"\n"+rule+"\n  esc to interrupt")), nil
	}
	return obj(), nil
}

func TestTakeQueued(t *testing.T) {
	long := strings.TrimSuffix(strings.Repeat("a line\n", 16), "\n")
	note := "<hc>t3 is done</hc>"
	for _, c := range []struct {
		name  string
		queue []string
		asked []string // what Alma sent to the pane
		setup func(*queueClaude)
		want  string
		code  string
		sent  []string
	}{
		{name: "one", queue: []string{"fix teh test"}, want: "fix teh test", sent: []string{"up", "text"}},
		{name: "several come back together", queue: []string{"one", "two\nlines", "three"}, want: "one\ntwo\nlines\nthree", sent: []string{"up", "text"}},
		{name: "a long one, whole", queue: []string{long}, want: long, sent: []string{"up", "text"}},
		{name: "a draft in the terminal goes first", queue: []string{"one"}, setup: func(b *queueClaude) { b.box = "half\ntyped" }, want: "one", sent: []string{"text", "up", "text"}},
		{name: "another agent's note still goes", queue: []string{note, "mine"}, want: "mine", sent: []string{"up", "text", "prompt " + note}},
		{name: "taken in before", setup: func(b *queueClaude) { b.last = "sent" }, code: "queue_empty"},
		// ↑ comes a moment late: the last message sent mustn't come back as
		// one that waited, nor stay in the agent's box.
		{name: "taken in meanwhile", queue: []string{"one"}, setup: func(b *queueClaude) { b.before = b.absorb }, code: "queue_empty", sent: []string{"up", "text"}},
		{name: "a file that comes late", queue: []string{"one", "two"}, setup: func(b *queueClaude) { b.silent = true }, want: "one\ntwo", sent: []string{"up", "text"}},
		{name: "an image", queue: []string{"one", "[Image #1] look"}, code: "queue_image"},
		{name: "an image Alma sent", queue: []string{"one", "[Image #4]", "[Image #5] [Image #6]"}, asked: []string{"/u/old.png", "one", `/u/a.png`, `"/u/b c.jpg" /u/d.png`}, want: "one\n/u/a.png\n\"/u/b c.jpg\" /u/d.png", sent: []string{"up", "text"}},
		{name: "an image of another's", queue: []string{"[Image #4]", "[Image #5]"}, asked: []string{"/u/a.png"}, code: "queue_image"},
		{name: "a question up", queue: []string{"one"}, setup: func(b *queueClaude) { b.screen = "Do you want to proceed?\n❯ 1. Yes\n  2. No\n\nEsc to cancel" }, code: "agent_blocked"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := &queueClaude{fakeBackend: snapsClient(jobj(t, `{"panes":[]}`)), file: filepath.Join(t.TempDir(), "s.jsonl")}
			os.WriteFile(b.file, nil, 0o644)
			// One given back before is not what comes back now.
			b.add("older")
			b.op("popAll", "older")
			b.queue = nil
			for _, q := range c.queue {
				b.add(q)
			}
			if c.setup != nil {
				c.setup(b)
			}
			r := NewRuntime(RuntimeOptions{DataDir: t.TempDir(), Old: b, NoCore: true, Home: t.TempDir(),
				Hub: HerdrHubOptions{Present: func(s string) bool { return s == hereSock }, Clock: newFakeClock()}})
			r.Calls.Pause = func(int) {}
			tr := &herdrtranscript.Transcript{Path: b.file, Format: herdrtranscript.Claude}
			for _, a := range c.asked {
				r.agyQueue.prompted("w1:p1", a, r.o.Now())
			}
			back, err := r.takeQueued("w1:p1", tr)
			got := strings.Join(back, "\n")
			code := ""
			if e, ok := err.(*RPCError); ok {
				code = e.Code
			} else if err != nil {
				t.Fatal(err)
			}
			if got != c.want || code != c.code || !slices.Equal(b.sent, c.sent) {
				t.Errorf("got %q, code %q, sent %q; want %q, %q, %q", got, code, b.sent, c.want, c.code, c.sent)
			}
			if b.box != "" && c.sent != nil {
				t.Errorf("left %q in the agent's box", b.box)
			}
			if q, _ := tr.PendingQueue(); c.want != "" && !b.silent && len(q) != 0 {
				t.Errorf("still shown as queued: %v", q)
			}
		})
	}
}

func TestSplitUploads(t *testing.T) {
	for _, c := range []struct {
		in    string
		files []string
		text  string
	}{
		{"fix teh test", nil, "fix teh test"},
		{"/d/uploads/1.png look  at this\ntwo", []string{"/d/uploads/1.png"}, "look  at this\ntwo"},
		{`"/d/uploads/9/a b.pdf" /d/uploads/2.png`, []string{"/d/uploads/9/a b.pdf", "/d/uploads/2.png"}, ""},
		// Words the user wrote stay words.
		{"/etc/hosts is wrong", nil, "/etc/hosts is wrong"},
		{`"quoted" and /d/uploads/1.png`, nil, `"quoted" and /d/uploads/1.png`},
		{`"never closed`, nil, `"never closed`},
		{"\u200b!ls", nil, "!ls"},
		// A passage quoted stands before the files.
		{"> a line\n>\n> more\n\n> two\n\n/d/uploads/1.png why?", []string{"/d/uploads/1.png"}, "> a line\n>\n> more\n\n> two\n\nwhy?"},
		{"> a line\n\n/d/uploads/1.png", []string{"/d/uploads/1.png"}, "> a line"},
		{"> only this", nil, "> only this"},
		{"<pasted_content id=\"1\">\n/d/uploads/1.png one\ntwo\n</pasted_content id=\"1\">", []string{"/d/uploads/1.png"}, "one\ntwo"},
	} {
		if files, text := splitUploads(c.in, "/d/uploads"); !slices.Equal(files, c.files) || text != c.text {
			t.Errorf("%q: %q, %q", c.in, files, text)
		}
	}
}

// A message on its way in and the taking back wait for each other.
func TestPromptGate(t *testing.T) {
	var g promptGate
	sent := g.send("p")
	if _, ok := g.take("p"); ok {
		t.Fatal("taken with a message on its way")
	}
	other, ok := g.take("q")
	if !ok {
		t.Fatal("another pane is not in the way")
	}
	other()
	sent()
	taken, ok := g.take("p")
	if !ok {
		t.Fatal("not taken")
	}
	if _, ok := g.take("p"); ok {
		t.Fatal("taken twice")
	}
	in := make(chan func())
	go func() { in <- g.send("p") }()
	select {
	case <-in:
		t.Fatal("a message went in meanwhile")
	case <-time.After(30 * time.Millisecond):
	}
	taken()
	(<-in)()
	if len(g.panes) != 0 {
		t.Error("kept", len(g.panes))
	}
}

func TestMarkEditable(t *testing.T) {
	q := []herdrtranscript.QueuedMessage{{ID: "a", Text: "one"}, {ID: "b", Text: "two"}}
	markEditable(q, nil)
	if got := jsonx.MarshalString(herdrtranscript.QueueJS(q)); got != `[{"id":"a","text":"one","editable":true},{"id":"b","text":"two","editable":true}]` {
		t.Error(got)
	}
	q = []herdrtranscript.QueuedMessage{{ID: "a", Text: "one"}, {ID: "b", Text: "[Image #2] two"}}
	markEditable(q, nil)
	if q[0].Editable || q[1].Editable {
		t.Error("an image would be lost")
	}
}
