package herdr

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// trChat writes a chat's transcript line by line as its agent does.
type trChat struct {
	format string
	n      int
	b      strings.Builder
}

func (c *trChat) line(v any) {
	raw, _ := json.Marshal(v)
	c.b.Write(raw)
	c.b.WriteByte('\n')
}

type trMap = map[string]any

const trPixel = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="

// add writes one event: "ask", "reply" with text, or one of trKinds.
func (c *trChat) add(kind, text string) {
	c.n++
	id := fmt.Sprintf("e%d", c.n)
	at := time.Unix(1_790_000_000+int64(c.n), 0).UTC().Format("2006-01-02T15:04:05.000Z")
	big := strings.Repeat("a line of what the tool said, \"user\" and all\n", 1+c.n%40)
	switch c.format {
	case herdrtranscript.Claude:
		row := func(typ string, content any) {
			c.line(trMap{"parentUuid": nil, "isSidechain": false, "sessionId": "x", "type": typ, "uuid": id, "timestamp": at, "message": trMap{"role": typ, "content": content}})
		}
		switch kind {
		case "ask":
			row("user", text)
		case "blocks":
			row("user", []any{trMap{"type": "text", "text": text}, trMap{"type": "image", "source": trMap{"type": "base64", "media_type": "image/png", "data": trPixel}}})
		case "image":
			row("user", []any{trMap{"type": "image", "source": trMap{"type": "base64", "media_type": "image/png", "data": trPixel}}})
		case "queued":
			c.line(trMap{"type": "attachment", "uuid": id, "timestamp": at, "attachment": trMap{"type": "queued_command", "prompt": text}})
		case "notice":
			row("user", "<task-notification>\n<task-id>b1</task-id>\n<tool-use-id>t1</tool-use-id>\n<status>completed</status>\n<summary>Background command \"build\" completed</summary>\n</task-notification>")
		case "summary":
			c.line(trMap{"type": "user", "uuid": id, "timestamp": at, "isCompactSummary": true, "message": trMap{"role": "user", "content": "This session is being continued from a previous conversation. " + text}})
		case "reply":
			row("assistant", []any{trMap{"type": "text", "text": text}})
		case "think":
			row("assistant", []any{trMap{"type": "thinking", "thinking": text}})
		case "call":
			row("assistant", []any{trMap{"type": "tool_use", "id": id, "name": "Bash", "input": trMap{"command": "ls", "description": text}}})
		case "result":
			row("user", []any{trMap{"type": "tool_result", "tool_use_id": "e1", "content": big}})
		}
	case herdrtranscript.Pi:
		row := func(role string, content any) {
			c.line(trMap{"type": "message", "id": id, "parentId": nil, "timestamp": at, "message": trMap{"role": role, "content": content, "toolCallId": "e1", "toolName": "bash"}})
		}
		switch kind {
		case "ask", "queued", "summary", "notice":
			row("user", []any{trMap{"type": "text", "text": text}})
		case "blocks":
			row("user", []any{trMap{"type": "text", "text": text}, trMap{"type": "image", "data": trPixel, "mimeType": "image/png"}})
		case "image":
			row("user", []any{trMap{"type": "image", "data": trPixel, "mimeType": "image/png"}})
		case "reply":
			row("assistant", []any{trMap{"type": "text", "text": text}})
		case "think":
			row("assistant", []any{trMap{"type": "thinking", "thinking": text}})
		case "call":
			row("assistant", []any{trMap{"type": "toolCall", "id": id, "name": "bash", "arguments": trMap{"command": "ls"}}})
		case "result":
			row("toolResult", []any{trMap{"type": "text", "text": big}})
		}
	case herdrtranscript.Codex:
		row := func(payload trMap) { c.line(trMap{"timestamp": at, "type": "response_item", "payload": payload}) }
		said := func(role, typ, text string) trMap {
			return trMap{"type": "message", "role": role, "content": []any{trMap{"type": typ, "text": text}}}
		}
		switch kind {
		case "ask", "queued", "summary", "notice":
			row(said("user", "input_text", text))
			c.line(trMap{"timestamp": at, "type": "event_msg", "payload": trMap{"type": "user_message", "message": text}})
		case "blocks", "image":
			row(trMap{"type": "message", "role": "user", "content": []any{trMap{"type": "input_text", "text": text}, trMap{"type": "input_image", "image_url": "data:image/png;base64," + trPixel}}})
		case "reply":
			row(said("assistant", "output_text", text))
		case "think":
			row(trMap{"type": "reasoning", "summary": []any{trMap{"type": "summary_text", "text": text}}})
		case "call":
			row(trMap{"type": "function_call", "name": "shell", "arguments": `{"command":["ls"]}`, "call_id": id})
		case "result":
			row(trMap{"type": "function_call_output", "call_id": "e1", "output": big})
		}
	}
}

var trFormats = []string{herdrtranscript.Claude, herdrtranscript.Pi, herdrtranscript.Codex}

// trWords are what a user says: tasks, nudges, notes of Alma's own.
var trWords = []string{
	"fix the login page of the shop", "make the search twice as fast, please", "why does the sound stop after a minute?",
	"continue", "继续", "go on", "ok", "Lead mode is on for this conversation. Plan first.", "把设置页的间距调一下，太挤了", "/compact", "   ",
}

func (c *trChat) random(r *rand.Rand, events int) {
	kinds := []string{"result", "result", "result", "call", "call", "think", "reply", "reply", "ask", "ask", "blocks", "image", "queued", "notice", "summary"}
	for range events {
		kind := kinds[r.IntN(len(kinds))]
		if r.IntN(3) == 0 { // long stretches of nothing but work
			for range r.IntN(60) {
				c.add([]string{"call", "result", "think"}[r.IntN(3)], "looking around")
			}
		}
		text := trWords[r.IntN(len(trWords))]
		if kind == "reply" {
			text = []string{"Done: the page is fixed.", "Half of it works.", "  "}[r.IntN(3)]
		}
		c.add(kind, text)
	}
}

func (c *trChat) write(t *testing.T, file string) *herdrtranscript.Transcript {
	t.Helper()
	if err := os.WriteFile(file, []byte(c.b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return &herdrtranscript.Transcript{Path: file, Format: c.format}
}

func trSame(a, b *LatestTurn) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

// TestReadTurnTellsWhatPagesTell: read by its lines, a chat is in the turn
// its pages of items tell, whatever happened in it, and no picture is
// written down for it.
func TestReadTurnTellsWhatPagesTell(t *testing.T) {
	dir := t.TempDir()
	turns, none := map[string]bool{}, 0
	for seed := range uint64(1500) {
		r := rand.New(rand.NewPCG(seed, 536))
		c := &trChat{format: trFormats[seed%3]}
		c.random(r, 1+r.IntN(30))
		if r.IntN(4) == 0 {
			c.b.WriteString(`{"type":"user","uuid":"half","message":{"role":"user","content":"half a li`)
		}
		tr := c.write(t, filepath.Join(dir, "a.jsonl"))
		tr.Images = herdrtranscript.NewImageStore(filepath.Join(dir, "old"))
		want, err := pagedLatestTurn(tr, latestTurnFirstWant, latestTurnStepWant, 1000)
		if err != nil {
			t.Fatal(err)
		}
		tr.Images = herdrtranscript.NewImageStore(filepath.Join(dir, "new"))
		got, err := readTurn(tr)
		if err != nil {
			t.Fatal(err)
		}
		if paged, _ := ReadLatestTurnPages(tr.Words(), latestTurnFirstWant, latestTurnStepWant, 1000); !trSame(got, want) || !trSame(paged, want) {
			t.Fatalf("seed %d: %+v, by pages now %+v, want %+v\n%s", seed, got, paged, want, c.b.String())
		}
		if want == nil {
			none++
		} else {
			turns[want.Text] = true
		}
	}
	if len(turns) < 40 || none == 0 {
		t.Errorf("%d turns, %d chats without: these chats tell too little", len(turns), none)
	}
	if left, _ := os.ReadDir(filepath.Join(dir, "new")); len(left) > 0 {
		t.Errorf("%d pictures written", len(left))
	}
}

// TestWordsAreTheSameItems: a transcript read for its words has the items it
// has, each told and timed as before.
func TestWordsAreTheSameItems(t *testing.T) {
	dir := t.TempDir()
	notices, pictures := 0, 0
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 2))
		c := &trChat{format: trFormats[seed%3]}
		c.random(r, 1+r.IntN(12))
		tr := c.write(t, filepath.Join(dir, "a.jsonl"))
		tr.Images = herdrtranscript.NewImageStore(filepath.Join(dir, "images"))
		for _, limit := range []int{1, 40} {
			full, err := tr.ReadBefore(-1, limit)
			if err != nil {
				t.Fatal(err)
			}
			words, err := tr.Words().ReadBefore(-1, limit)
			if err != nil {
				t.Fatal(err)
			}
			if len(full.Items) != len(words.Items) || full.Start != words.Start {
				t.Fatalf("seed %d: %d items from %d, want %d from %d", seed, len(words.Items), words.Start, len(full.Items), full.Start)
			}
			for i, a := range full.Items {
				b := words.Items[i]
				if a.ID != b.ID || a.Time != b.Time || a.Kind != b.Kind || a.Text != b.Text || len(a.Images) != len(b.Images) {
					t.Fatalf("seed %d: item %d is %+v, want %+v", seed, i, b, a)
				}
				if a.Kind == "notice" {
					notices++
				}
				pictures += len(a.Images)
			}
		}
	}
	if notices == 0 || pictures == 0 {
		t.Errorf("%d notices and %d pictures: these chats tell too little", notices, pictures)
	}
}

// TestReadTurnFixtures: the same for the transcripts real agents wrote.
func TestReadTurnFixtures(t *testing.T) {
	herdrtranscript.SetLenient(true)
	defer herdrtranscript.SetLenient(false)
	seen := 0
	filepath.Walk("../herdrtranscript/testdata/fixtures", func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(p, ".jsonl") {
			return nil
		}
		for _, format := range trFormats {
			tr := &herdrtranscript.Transcript{Path: p, Format: format}
			want, werr := pagedLatestTurn(tr, latestTurnFirstWant, latestTurnStepWant, 1000)
			got, gerr := readTurn(tr)
			if (werr == nil) != (gerr == nil) || !trSame(got, want) {
				t.Errorf("%s as %q: %+v %v, want %+v %v", p, format, got, gerr, want, werr)
			}
			if want != nil {
				seen++
			}
		}
		return nil
	})
	if seen < 10 {
		t.Errorf("only %d fixtures with a turn", seen)
	}
}

// TestStillInTurn: a chat that grew is said to be in the same turn only when
// a read of it all says so, and mostly when it is.
func TestStillInTurn(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.jsonl")
	yes, missed, other := 0, 0, 0
	for seed := range uint64(900) {
		r := rand.New(rand.NewPCG(seed, 1))
		c := &trChat{format: trFormats[seed%3]}
		c.random(r, 1+r.IntN(12))
		tr := c.write(t, file)
		was, err := readTurn(tr)
		if err != nil {
			t.Fatal(err)
		}
		src, _ := turnSourceOf(tr)
		if was == nil || was.Asked == "" {
			continue
		}
		had := keptTurn{Size: src.size, Mod: src.mod, ID: was.ID, Title: "A title", Mark: turnMark(file, src.size)}
		switch r.IntN(4) {
		case 0:
			c.random(r, 1+r.IntN(4))
		case 1: // rewritten
			c = &trChat{format: c.format, n: 100}
			c.random(r, 40)
		default: // at work
			for range 1 + r.IntN(80) {
				c.add([]string{"call", "result", "think", "reply"}[r.IntN(4)], "looking around")
			}
		}
		c.write(t, file)
		src, _ = turnSourceOf(tr)
		now, err := readTurn(tr)
		if err != nil {
			t.Fatal(err)
		}
		still, same := stillInTurn(tr, src, had), now != nil && now.ID == was.ID
		switch {
		case still && !same:
			t.Fatalf("seed %d: said to be in %+v, is in %+v", seed, was, now)
		case still:
			yes++
		case same:
			missed++
		default:
			other++
		}
	}
	if yes < 100 || other < 100 || missed > yes/10 {
		t.Errorf("%d in the same turn, %d of them not seen to be, %d in another", yes+missed, missed, other)
	}
}

// TestStillInTurnNeedsProof: without a name, a mark, or the bytes it stands
// for, the chat is read.
func TestStillInTurnNeedsProof(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.jsonl")
	c := &trChat{format: herdrtranscript.Claude}
	c.add("ask", trWords[0])
	tr := c.write(t, file)
	src, _ := turnSourceOf(tr)
	had := keptTurn{Size: src.size, ID: "e1", Title: "Login page", Mark: turnMark(file, src.size)}
	c.add("result", "")
	c.write(t, file)
	src, _ = turnSourceOf(tr)
	if !stillInTurn(tr, src, had) {
		t.Error("a result more, and not in the turn")
	}
	for name, change := range map[string]func(*keptTurn){
		"no name":     func(k *keptTurn) { k.Title = "" },
		"no mark":     func(k *keptTurn) { k.Mark = "" },
		"other bytes": func(k *keptTurn) { k.Mark = "0123456789abcdef" },
		"shorter now": func(k *keptTurn) { k.Size = src.size + 1 },
	} {
		k := had
		change(&k)
		if stillInTurn(tr, src, k) {
			t.Errorf("%s: said to be in the turn", name)
		}
	}
	if stillInTurn(&ttReader{}, src, had) {
		t.Error("no transcript, and in the turn")
	}
}

// TestLongTurnIsFound: thousands of steps after the ask, the chat is still
// told by it, not by the one it began with.
func TestLongTurnIsFound(t *testing.T) {
	c := &trChat{format: herdrtranscript.Claude}
	c.add("ask", trWords[0])
	c.add("reply", "Fixed.")
	c.add("ask", trWords[1])
	for range 9000 {
		c.add("call", "looking around")
	}
	c.add("reply", "Twice as fast now.")
	tr := c.write(t, filepath.Join(t.TempDir(), "a.jsonl"))
	got, err := readTurn(tr)
	if err != nil || got == nil || got.Asked != trWords[1] || !strings.Contains(got.Text, "Twice as fast") {
		t.Errorf("%+v, %v", got, err)
	}
}

// grow writes c as pane's transcript.
func (r *tkRig) grow(t *testing.T, dir, pane string, c *trChat) {
	t.Helper()
	c.write(t, filepath.Join(dir, pane+".jsonl"))
}

// TestNameWhileAtWork: a chat at work keeps its name through all it does,
// and through a restart, without the model being asked; a new task gets
// its own.
func TestNameWhileAtWork(t *testing.T) {
	dir := t.TempDir()
	c := &trChat{format: herdrtranscript.Claude}
	c.add("ask", trWords[0])
	r := tkStart(t, dir)
	r.grow(t, dir, "a", c)
	if title, asked := r.name("a", "Login page fix", nil); title != "Login page fix" || !asked {
		t.Fatalf("%q, asked %v", title, asked)
	}
	for i := range 20 {
		c.add("call", "looking around")
		c.add("result", "")
		if i%5 == 0 {
			c.add("ask", "continue")
			c.add("reply", "Half of it.")
		}
		r.grow(t, dir, "a", c)
		if i == 10 {
			r = r.restart(dir)
		}
		if title, asked := r.name("a", "Another name", nil); title != "Login page fix" || asked {
			t.Fatalf("step %d: %q, asked %v", i, title, asked)
		}
		file := filepath.Join(dir, "a.jsonl")
		if had, st := r.keep.last(file), int64(c.b.Len()); had.Size != st || had.Mark != turnMark(file, st) {
			t.Fatalf("step %d: kept at %d of %d bytes", i, had.Size, st)
		}
	}
	c.add("ask", trWords[1])
	r.grow(t, dir, "a", c)
	if title, asked := r.name("a", "Faster search", nil); title != "Faster search" || !asked {
		t.Errorf("a new task: %q, asked %v", title, asked)
	}
}

// TestNameComesWhileAtWork: the model's answer names the turn it was asked
// about though the chat went on meanwhile.
func TestNameComesWhileAtWork(t *testing.T) {
	dir := t.TempDir()
	c := &trChat{format: herdrtranscript.Claude}
	c.add("ask", trWords[0])
	r := tkStart(t, dir)
	r.grow(t, dir, "a", c)
	turn, src, err := r.n.latestTurn(c.write(t, filepath.Join(dir, "a.jsonl")), false)
	if err != nil {
		t.Fatal(err)
	}
	was := src
	c.add("result", "")
	r.grow(t, dir, "a", c)
	_, src, _ = r.n.latestTurn(c.write(t, src.path), false)
	r.keep.named(was, turn.ID, "")
	if had := r.keep.last(src.path); had.Unnamed != 0 {
		t.Error("nothing usable was said of less than the turn holds now, and noted")
	}
	r.keep.named(was, turn.ID, "Login page fix")
	if had := r.keep.last(src.path); had.Title != "Login page fix" || had.Size != src.size {
		t.Errorf("kept %+v", had)
	}
}

// TestLatestTurnReadOnce: the tab and the Live Activity asking together read
// a transcript once.
func TestLatestTurnReadOnce(t *testing.T) {
	r := tkStart(t, t.TempDir())
	var at, most atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			done := r.n.alone("a")
			if n := at.Add(1); n > most.Load() {
				most.Store(n)
			}
			time.Sleep(time.Millisecond)
			at.Add(-1)
			done()
		})
	}
	other := r.n.alone("b") // another file isn't held up
	other()
	wg.Wait()
	if most.Load() != 1 || len(r.n.reading) != 0 {
		t.Errorf("%d reads of one file at once, %d still noted", most.Load(), len(r.n.reading))
	}
}

// BenchmarkLatestTurn: a chat an hour into its task, its ask 60 MB back.
func BenchmarkLatestTurn(b *testing.B) {
	c := &trChat{format: herdrtranscript.Claude}
	c.add("ask", trWords[0])
	c.add("reply", "Fixed.")
	c.add("ask", trWords[1])
	big := strings.Repeat("a line of what the tool said\n", 1000)
	for range 2000 {
		c.add("call", "looking around")
		c.line(trMap{"type": "user", "uuid": fmt.Sprint("r", c.n), "message": trMap{"role": "user", "content": []any{trMap{"type": "tool_result", "tool_use_id": "e1", "content": big}}}})
		if c.n%50 == 0 {
			c.add("reply", "Going on.")
		}
	}
	file := filepath.Join(b.TempDir(), "a.jsonl")
	if err := os.WriteFile(file, []byte(c.b.String()), 0o644); err != nil {
		b.Fatal(err)
	}
	tr := &herdrtranscript.Transcript{Path: file, Format: c.format}
	src, _ := turnSourceOf(tr)
	had := keptTurn{Size: src.size - 100_000, ID: "x", Title: "A title"}
	had.Mark = turnMark(file, had.Size)
	b.Logf("%d MB", src.size>>20)
	b.Run("pages", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			pagedLatestTurn(tr, latestTurnFirstWant, latestTurnStepWant, latestTurnMaxPages)
		}
	})
	b.Run("lines", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			readTurn(tr)
		}
	})
	b.Run("grown", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if !stillInTurn(tr, src, had) {
				b.Fatal("not in the turn")
			}
		}
	})
}

// pagedLatestTurn is how a turn was read before readTurn: the oracle.
func pagedLatestTurn(t TurnTailReader, firstWant, stepWant, maxPages int) (*LatestTurn, error) {
	end := int64(-1)
	tailReply := ""
	replyOwnerID := ""
	replyAfterFollowUp := false
	reachedStart := false
	for pageNo := 0; pageNo < maxPages; pageNo++ {
		want := stepWant
		if pageNo == 0 {
			want = firstWant
		}
		page, err := t.ReadBefore(end, want)
		if err != nil {
			return nil, err
		}
		items := page.Items
		u := -1
		for i := len(items) - 1; i >= 0; i-- {
			it := items[i]
			if isAsk(it) {
				if IsAlmaNote(it.Text) {
					// Replies directly after an Alma lead-mode note belong to that note.
					if !replyAfterFollowUp {
						tailReply = ""
						replyOwnerID = ""
					}
					continue
				}
				if IsFollowUpAsk(it.Text) {
					if tailReply != "" {
						replyAfterFollowUp = true
						replyOwnerID = it.ID
					}
					continue
				}
				u = i
				break
			}
			if tailReply == "" && it.Kind == "assistant" && hasText(it) {
				tailReply = jsonx.TrimJS(it.Text)
			}
		}
		if u >= 0 {
			first := u
			for first > 0 && isSubstantiveAsk(items[first-1]) {
				first--
			}
			type ask struct{ id, text string }
			var asks []ask
			for _, it := range items[first : u+1] {
				asks = append(asks, ask{it.ID, StripUploadPaths(jsonx.TrimJS(it.Text))})
			}
			curStart := page.Start
			for extra := pageNo + 1; first == 0 && curStart > 0 && extra < maxPages; extra++ {
				prev, err := t.ReadBefore(curStart, stepWant)
				if err != nil {
					return nil, err
				}
				if prev.Start >= curStart {
					break
				}
				pi := prev.Items
				k := len(pi)
				for k > 0 && isSubstantiveAsk(pi[k-1]) {
					k--
				}
				if k < len(pi) {
					var more []ask
					for _, it := range pi[k:] {
						more = append(more, ask{it.ID, StripUploadPaths(jsonx.TrimJS(it.Text))})
					}
					asks = append(more, asks...)
				}
				first = k
				curStart = prev.Start
				if k > 0 || len(pi) == 0 {
					break
				}
			}
			var texts []string
			for _, a := range asks {
				if a.text != "" {
					texts = append(texts, a.text)
				}
			}
			asked := strings.Join(texts, "\n\n")
			return &LatestTurn{ID: asks[0].id, Text: turnText(asked, tailReply), Asked: asked}, nil
		}
		if page.Start == 0 {
			reachedStart = true
			break
		}
		if end >= 0 && page.Start >= end {
			break
		}
		end = page.Start
	}
	if !reachedStart {
		if hr, ok := t.(TurnHeadReader); ok {
			head, err := hr.ReadHead(firstWant)
			if err != nil {
				return nil, err
			}
			if original := firstSubstantiveTurn(head, tailReply); original != nil {
				return original, nil
			}
		}
	}
	if tailReply != "" && replyOwnerID != "" {
		return &LatestTurn{ID: replyOwnerID, Text: "Agent: " + clipUTF16(tailReply, turnReplyChars), Asked: ""}, nil
	}
	return nil, nil
}
