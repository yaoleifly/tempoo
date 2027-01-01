//go:build e2e

package app

// w5: renderers (markdown images, code blocks, mermaid morph,
// reasoning-with-images, the activity rail's hold, orb and anchor, the
// live height floor), the timeline rail's scroll and file chips, end
// resource cards and the @ page's selection toolbar.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// w5PNG is a w×h PNG in two colours, diagonally split.
func w5PNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{56, 132, 255, 255}
			if x*h > y*w {
				c = color.RGBA{255, 168, 64, 255}
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

func w5DataPNG(w, h int) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(w5PNG(w, h))
}

func w5Text(s string) api.Part { return api.Part{Type: "text", Text: s, State: "done"} }
func w5User(id, s string) api.Message {
	return api.Message{ID: id, Message: api.UIMessage{ID: id, Role: "user", Parts: []api.Part{w5Text(s)}}}
}
func w5Asst(id string, meta map[string]any, parts ...api.Part) api.Message {
	m := api.Message{ID: id, Message: api.UIMessage{ID: id, Role: "assistant", Parts: parts}}
	if meta != nil {
		m.Message.Metadata, _ = json.Marshal(meta)
	}
	return m
}

func w5Tool(name, id, state string, in map[string]any) api.Part {
	b, _ := json.Marshal(in)
	return api.Part{Type: "tool-" + name, ToolCallID: id, ToolName: name, State: state, Input: b, Output: json.RawMessage(`{}`)}
}

// w5Set replaces the thread's messages, swapping the data pointer as a
// live write does.
func w5Set(e *artE2E, msgs ...api.Message) {
	ts := e.a.states[e.id]
	nd := *ts.data
	for i := range msgs {
		msgs[i].ThreadID = e.id
	}
	nd.Messages = msgs
	ts.data = &nd
	e.tt.Frame()
}

func w5Shot(t *testing.T, e *artE2E, dark bool, name string) {
	shot(t, e.tt, "w5-"+name+"-"+artScheme(dark))
}

// TestE2EW5Media: an image inside a link and one inside a line of text
// render inline; a big image is annotatable (hover shows Annotate & Edit);
// a relative path joins the workspace; a missing file names its path.
func TestE2EW5Media(t *testing.T) {
	for _, dark := range []bool{false, true} {
		e := artE2ESetup(t, dark)
		if err := os.WriteFile(filepath.Join(e.ws, "pic.png"), w5PNG(160, 110), 0o644); err != nil {
			t.Fatal(err)
		}
		md := "Status [![build](" + w5DataPNG(90, 20) + ")](https://example.com/ci) passing, and a dot ![dot](" + w5DataPNG(14, 14) + ") inline.\n\n" +
			"![chart](" + w5DataPNG(320, 200) + ")\n\n" +
			"Relative:\n\n![rel](./pic.png)\n\n![gone](./missing.png)"
		w5Set(e, w5User("u1", "Show me the images"), w5Asst("a1", nil, w5Text(md)))
		e.idle(1500 * time.Millisecond)
		if _, ok := findContaining(e.tt, "Failed to load:"); !ok {
			t.Fatalf("no failure for the missing image: %v", e.tt.Texts())
		}
		if r, ok := findContaining(e.tt, "Status"); !ok {
			t.Fatalf("no badge line: %v", e.tt.Texts())
		} else if _, ok2 := findContaining(e.tt, "passing"); !ok2 || r.H > 40 {
			t.Fatalf("the badge broke its line: %+v", r)
		}
		w5Shot(t, e, dark, "media")
		// Hover the big image: the Annotate & Edit button fades in.
		if r, ok := findContaining(e.tt, "inline."); ok {
			e.tt.Move(r.X+80, r.Y+r.H+60)
			e.idle(400 * time.Millisecond)
		}
		w5Shot(t, e, dark, "media-hover")
	}
}

// TestE2EW5Code: a block with no language has no header and a corner copy
// button shown on hover; a tall block pins its copy button.
func TestE2EW5Code(t *testing.T) {
	for _, dark := range []bool{false, true} {
		e := artE2ESetup(t, dark)
		var long strings.Builder
		for i := 0; i < 90; i++ {
			fmt.Fprintf(&long, "fmt.Println(\"line %d\")\n", i)
		}
		md := "Plain:\n\n```\nnpm run build && npm test\n```\n\nTall:\n\n```go\n" + long.String() + "```\n\nDone."
		w5Set(e, w5User("u1", "Code please"), w5Asst("a1", nil, w5Text(md)))
		e.idle(1200 * time.Millisecond)
		ts := e.a.states[e.id]
		ts.list.ScrollTo(0, ui.Start)
		e.idle(500 * time.Millisecond)
		r, ok := e.tt.Find("npm run build && npm test")
		if !ok {
			t.Fatalf("no plain block: %v", e.tt.Texts())
		}
		w5Shot(t, e, dark, "code-plain")
		e.tt.Move(r.X+20, r.Y+4)
		e.idle(400 * time.Millisecond)
		w5Shot(t, e, dark, "code-plain-hover")
		// Halfway down the tall block: the copy button stays in view.
		if r, ok := e.tt.Find(`fmt.Println("line 40")`); ok {
			ts.list.ScrollBy(float64(r.Y - 300))
		} else {
			ts.list.ScrollBy(900)
		}
		e.idle(500 * time.Millisecond)
		if _, ok := e.tt.Find(`fmt.Println("line 0")`); ok {
			if r0, _ := e.tt.Find(`fmt.Println("line 0")`); r0.Y > 120 {
				t.Fatalf("did not scroll into the tall block: %+v", r0)
			}
		}
		w5Shot(t, e, dark, "code-sticky")
	}
}

// TestE2EW5Resources: a website resource and a workspace file written by
// a relative path; the file carries the Project badge and a click previews
// it in the dock.
func TestE2EW5Resources(t *testing.T) {
	for _, dark := range []bool{false, true} {
		e := artE2ESetup(t, dark)
		if err := os.WriteFile(filepath.Join(e.ws, "notes.md"), []byte("# Notes\n\nHello from the end card.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		meta := map[string]any{"endResources": []map[string]any{
			{"type": "website", "target": "https://alma.now/docs", "title": "Alma docs", "description": "Guides and reference"},
		}}
		w5Set(e, w5User("u1", "Write notes"), w5Asst("a1", meta,
			w5Tool("Write", "w1", "output-available", map[string]any{"file_path": "notes.md", "content": "# Notes"}),
			w5Text("Wrote the notes.")))
		e.idle(1200 * time.Millisecond)
		if !e.tt.HasText("Alma docs") {
			t.Fatalf("no website card: %v", e.tt.Texts())
		}
		// A relative path shows once the chat's workspace is in.
		e.wait(t, "the row of notes.md", func() bool { return e.tt.HasText("notes.md") })
		r, _ := e.tt.Find("notes.md")
		w5Shot(t, e, dark, "resources")
		e.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		e.idle(300 * time.Millisecond)
		e.wait(t, "the dock previews notes.md", func() bool { return e.tt.HasText("Hello from the end card.") })
		e.idle(800 * time.Millisecond)
		w5Shot(t, e, dark, "resources-preview")
	}
}

// TestE2EW5ResourceLone: one end card (a memory file, which says it is a
// global one) is a row as wide as the reply, and works all along it.
func TestE2EW5ResourceLone(t *testing.T) {
	for _, dark := range []bool{false, true} {
		e := artE2ESetup(t, dark)
		const desc = "今日日记，记录了钥匙串密码存放位置与取法"
		meta := map[string]any{"endResources": []map[string]any{
			{"type": "file", "path": "/Users/u/.alma/memory/2026-11-27.md", "title": "2026-11-27.md", "description": desc},
		}}
		w5Set(e, w5User("u1", "Remember where the password lives"), w5Asst("a1", meta, w5Text("Noted in today's journal.")))
		e.idle(1200 * time.Millisecond)
		title, ok := e.tt.Find("2026-11-27.md")
		if !ok {
			t.Fatalf("no file card: %v", e.tt.Texts())
		}
		if _, ok := findContaining(e.tt, "Global"); !ok {
			t.Fatalf("does not say it is global: %v", e.tt.Texts())
		}
		w5Shot(t, e, dark, "resource-lone")
		row, ok := e.tt.Find("Open 2026-11-27.md")
		if !ok || row.W < 400 {
			t.Fatalf("the row is %+v", row)
		}
		hasCopy := func(x float32) bool {
			e.tt.CloseMenu()
			e.tt.RightClickAt(x, title.Y+title.H/2)
			e.idle(200 * time.Millisecond)
			for _, it := range e.tt.Menu() {
				if strings.Contains(it, "Copy path") {
					return true
				}
			}
			return false
		}
		if !hasCopy(title.X + 4) {
			t.Fatalf("no card menu on the card: %v", e.tt.Menu())
		}
		if !hasCopy(row.X + row.W*.6) {
			t.Fatalf("no menu along the row: %v", e.tt.Menu())
		}
		e.tt.CloseMenu()
	}
}

// TestE2EW5Timeline: past the rail's room the markers scroll with the
// wheel and fade at the ends; a turn's card lists the files it wrote.
func TestE2EW5Timeline(t *testing.T) {
	for _, dark := range []bool{false, true} {
		e := artE2ESetup(t, dark)
		var msgs []api.Message
		for i := 0; i < 120; i++ {
			msgs = append(msgs, w5User(fmt.Sprintf("u%d", i), fmt.Sprintf("Question number %d about the project", i)))
			var parts []api.Part
			if i == 119 {
				for k := 0; k < 8; k++ {
					parts = append(parts, w5Tool("Write", fmt.Sprintf("w%d", k), "output-available", map[string]any{"file_path": fmt.Sprintf("/src/pkg/file_%d.go", k)}))
				}
			}
			parts = append(parts, w5Text(fmt.Sprintf("Answer %d.", i)))
			msgs = append(msgs, w5Asst(fmt.Sprintf("a%d", i), nil, parts...))
		}
		w5Set(e, msgs...)
		e.idle(1500 * time.Millisecond)
		tl := &e.a.w5().tl
		tr := tl.track
		if tr.H <= 0 {
			t.Fatal("no timeline rail")
		}
		// Hover the last marker (the current turn's) for its card.
		e.tt.Move(tr.X+tr.W/2, tr.Y+tr.H-4)
		e.idle(600 * time.Millisecond)
		if !e.tt.HasText("file_0.go") || !e.tt.HasText("+2") {
			t.Fatalf("no file chips: %v", e.tt.Texts())
		}
		w5Shot(t, e, dark, "timeline-card")
		before := tl.scroll
		for k := 0; k < 6; k++ {
			e.tt.Wheel(tr.X+tr.W/2, tr.Y+tr.H/2, 0, -3)
			e.idle(50 * time.Millisecond)
		}
		if tl.scroll >= before {
			t.Fatalf("the wheel did not scroll the rail: %v -> %v", before, tl.scroll)
		}
		w5Shot(t, e, dark, "timeline-wheel")
	}
}

// TestE2EW5Reasoning: reasoning followed by two images is its own block:
// open while it streams, the first image inside it, closed a second after.
func TestE2EW5Reasoning(t *testing.T) {
	for _, dark := range []bool{false, true} {
		e := artE2ESetup(t, dark)
		img1 := api.Part{Type: "file", MediaType: "image/png", URL: w5DataPNG(240, 160), Filename: "a.png"}
		img2 := api.Part{Type: "file", MediaType: "image/png", URL: w5DataPNG(200, 140), Filename: "b.png"}
		reason := api.Part{Type: "reasoning", Text: "Sketching the **layout** first, then the palette.", State: "streaming"}
		e.a.generating[e.id] = true
		w5Set(e, w5User("u1", "Draw two options"), w5Asst("a1", nil, reason, img1, img2))
		e.idle(2200 * time.Millisecond)
		if !e.tt.HasText("Thinking...") {
			t.Fatalf("no streaming trigger: %v", e.tt.Texts())
		}
		if _, ok := findContaining(e.tt, "Sketching the"); !ok {
			t.Fatalf("not open while streaming: %v", e.tt.Texts())
		}
		w5Shot(t, e, dark, "reasoning-open")
		reason.State = "done"
		e.a.generating[e.id] = false
		w5Set(e, w5User("u1", "Draw two options"), w5Asst("a1", nil, reason, img1, img2, w5Text("Here are both.")))
		e.idle(1500 * time.Millisecond)
		if _, ok := findContaining(e.tt, "Sketching the"); ok {
			t.Fatalf("still open a second after: %v", e.tt.Texts())
		}
		if _, ok := findContaining(e.tt, "Thought for"); !ok {
			t.Fatalf("no duration: %v", e.tt.Texts())
		}
		w5Shot(t, e, dark, "reasoning-closed")
	}
}

// TestE2EW5Activity: while a turn runs the rail holds open with the
// "Following the thread" orb under it; a shrink mid-turn keeps the
// message's height; the floor goes when the turn ends.
func TestE2EW5Activity(t *testing.T) {
	for _, dark := range []bool{false, true} {
		e := artE2ESetup(t, dark)
		a := e.a
		a.generating[e.id] = true
		running := []api.Part{
			w5Tool("Read", "r1", "output-available", map[string]any{"file_path": "/src/main.go"}),
			w5Tool("Grep", "g1", "output-available", map[string]any{"pattern": "TODO"}),
			w5Text("Looking through the code base for the remaining work items, one file at a time.\n\nMore detail follows here."),
			w5Tool("Bash", "b1", "output-available", map[string]any{"command": "go test ./..."}),
		}
		w5Set(e, w5User("u1", "Find the TODOs"), w5Asst("a1", nil, running...))
		e.idle(1600 * time.Millisecond)
		if !e.tt.HasText("Following the thread") {
			t.Fatalf("no orb: %v", e.tt.Texts())
		}
		w5Shot(t, e, dark, "activity-orb")
		f := a.w5().floor.m["a1"]
		if f == nil || f.floor <= 0 {
			t.Fatal("no live floor")
		}
		tall := f.floor
		// Shrink mid-turn: the floor holds the height.
		w5Set(e, w5User("u1", "Find the TODOs"), w5Asst("a1", nil, running[0], running[1], running[3]))
		e.idle(300 * time.Millisecond)
		if f := a.w5().floor.m["a1"]; f == nil || f.floor < tall-1 {
			t.Fatalf("floor dropped mid-turn: %+v (was %v)", f, tall)
		}
		w5Shot(t, e, dark, "activity-floor")
		a.generating[e.id] = false
		w5Set(e, w5User("u1", "Find the TODOs"), w5Asst("a1", nil, append(running, w5Text("Found three."))...))
		e.idle(600 * time.Millisecond)
		if f := a.w5().floor.m["a1"]; f != nil {
			t.Fatalf("floor kept after the turn: %+v", f)
		}
		if e.tt.HasText("Following the thread") {
			t.Fatal("orb kept after the turn")
		}
		w5Shot(t, e, dark, "activity-done")
	}
}

// TestE2EW5Mermaid: a streaming diagram's next render morphs from the
// one shown.
func TestE2EW5Mermaid(t *testing.T) {
	for _, dark := range []bool{false, true} {
		e := artE2ESetup(t, dark)
		e.a.generating[e.id] = true
		one := "```mermaid\ngraph TD\n  A[Start] --> B[Build]\n" // still open: streaming
		two := "```mermaid\ngraph TD\n  A[Start] --> B[Build]\n  B --> C[Ship]\n  A --> C\n"
		w5Set(e, w5User("u1", "Diagram"), w5Asst("a1", nil, api.Part{Type: "text", Text: one, State: "streaming"}))
		e.wait(t, "first render", func() bool {
			e.tt.Advance(16 * time.Millisecond)
			for _, r := range e.a.w5().mer.runs {
				if _, ok := w5MerLookup(r.target); ok {
					return true // beautiful-mermaid's render, not the stand-in
				}
			}
			return false
		})
		e.idle(500 * time.Millisecond)
		w5Shot(t, e, dark, "mermaid-1")
		w5Set(e, w5User("u1", "Diagram"), w5Asst("a1", nil, api.Part{Type: "text", Text: two, State: "streaming"}))
		morphed := false
		deadline := time.Now().Add(15 * time.Second)
		for !morphed && time.Now().Before(deadline) {
			e.drain()
			e.tt.Advance(16 * time.Millisecond)
			for _, r := range e.a.w5().mer.runs {
				if !r.start.IsZero() {
					morphed = true
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		if !morphed {
			t.Fatal("the new render did not morph")
		}
		e.tt.Advance(60 * time.Millisecond)
		w5Shot(t, e, dark, "mermaid-morphing")
		e.idle(400 * time.Millisecond)
		w5Shot(t, e, dark, "mermaid-2")
	}
}

// TestE2EW5Select: text selected in the @ page's thread view gets the
// selection toolbar; Mention selection saves the snippet against the
// referenced thread and message.
func TestE2EW5Select(t *testing.T) {
	for _, dark := range []bool{false, true} {
		e := artE2ESetup(t, dark)
		a := e.a
		if !a.cmpSubmit(e.id, "Selectable words in the mentioned thread") {
			t.Fatal("submit")
		}
		e.settle(t, "reply", func() bool {
			ts := a.states[e.id]
			return ts != nil && ts.data != nil && len(ts.data.Messages) >= 2 && !a.generating[e.id]
		})
		userID := a.states[e.id].data.Messages[0].ID
		pl, _ := json.Marshal(map[string]any{"model": "fake:fake-1", "messageCount": 2, "updatedAt": time.Now().UTC().Format(time.RFC3339)})
		r := &api.ArtResolvedRef{Kind: "thread", ID: e.id, URI: "thread:" + e.id, Title: "Dock demo", Payload: pl, Exists: true}
		view := func(c *ui.Context) {
			p := a.palette(c)
			ui.Column(c).Fill().Padding(13).Background(p.Background).Children(func() {
				a.e1MentionActions(c, p, a.artS(), r)
			})
			a.msgChromeOverlay(c, p, a.states[e.id])
		}
		tt := ui.NewTester(view, 480, 600)
		tt.SetScale(2)
		tt.SetDark(dark)
		deadline := time.Now().Add(20 * time.Second)
		for !tt.HasText("Selectable words in the mentioned thread") {
			if time.Now().After(deadline) {
				t.Fatalf("transcript not shown: %v", tt.Texts())
			}
			e.drain()
			tt.Advance(16 * time.Millisecond)
			time.Sleep(8 * time.Millisecond)
		}
		tr, _ := tt.Find("Selectable words in the mentioned thread")
		tt.Press(tr.X+1, tr.Y+tr.H/2)
		tt.Move(tr.X+tr.W/2, tr.Y+tr.H/2)
		tt.Move(tr.X+tr.W-1, tr.Y+tr.H/2)
		tt.Release(tr.X+tr.W-1, tr.Y+tr.H/2)
		for i := 0; i < 10; i++ {
			tt.Advance(16 * time.Millisecond)
		}
		if !tt.HasText("Mention selection") || !tt.HasText("Add as reference") {
			t.Fatalf("no toolbar: %v", tt.Texts())
		}
		if tt.HasText("Translate") {
			t.Fatal("translate offered in the @ page")
		}
		shot(t, tt, "w5-select-"+artScheme(dark))
		// The pointer reaches the pill before it clicks it.
		mr, _ := tt.Find("Mention selection")
		tt.Move(mr.X+mr.W/2, mr.Y+mr.H/2)
		tt.Advance(50 * time.Millisecond)
		if err := tt.Click("Mention selection"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(400 * time.Millisecond)
		for i := 0; i < 20; i++ {
			tt.Advance(16 * time.Millisecond)
		}
		snip := a.msgChrome().snip
		if !snip.open || snip.msgID != userID {
			t.Fatalf("snippet dialog: open=%v msg=%q want %q", snip.open, snip.msgID, userID)
		}
		if src := a.w5SnipSource(snip.text, snip.msgID, "elsewhere"); src != e.id {
			t.Fatalf("snippet source %q, want %q", src, e.id)
		}
		shot(t, tt, "w5-select-dialog-"+artScheme(dark))
	}
}

// TestE2EW5ActivityLiveFold: a click on the live header folds a running
// turn's activity, thinking and all, and a second opens it again; the turn
// keeps running (X: reasoning stayed open with no way to close it).
func TestE2EW5ActivityLiveFold(t *testing.T) {
	for _, dark := range []bool{false, true} {
		e := artE2ESetup(t, dark)
		a := e.a
		a.generating[e.id] = true
		think := "Weighing which of the three modules to read first"
		running := []api.Part{
			{Type: "reasoning", Text: think, State: "done"},
			w5Tool("Read", "r1", "output-available", map[string]any{"file_path": "/src/main.go"}),
			{Type: "reasoning", Text: "Now the tests", State: "streaming"},
		}
		w5Set(e, w5User("u1", "Look around"), w5Asst("a1", nil, running...))
		e.idle(1200 * time.Millisecond)
		if _, ok := findContaining(e.tt, think); !ok {
			t.Fatalf("live run not open: %v", e.tt.Texts())
		}
		if err := e.tt.Click("Collapse activity"); err != nil {
			t.Fatal(err)
		}
		e.idle(800 * time.Millisecond)
		if _, ok := findContaining(e.tt, think); ok {
			t.Fatalf("still open after the click: %v", e.tt.Texts())
		}
		w5Shot(t, e, dark, "activity-live-folded")
		// More streams in: it stays folded.
		w5Set(e, w5User("u1", "Look around"), w5Asst("a1", nil, append(running,
			w5Tool("Grep", "g1", "output-available", map[string]any{"pattern": "TODO"}))...))
		e.idle(600 * time.Millisecond)
		if _, ok := findContaining(e.tt, think); ok {
			t.Fatalf("reopened by the stream: %v", e.tt.Texts())
		}
		if err := e.tt.Click("Expand activity"); err != nil {
			t.Fatal(err)
		}
		e.idle(800 * time.Millisecond)
		if _, ok := findContaining(e.tt, think); !ok {
			t.Fatalf("not open again: %v", e.tt.Texts())
		}
	}
}

// TestE2EW5TurnEndNoJump: a turn that ends folds its activity rail; the
// reply at the end of a long thread stays at the bottom instead of
// jumping up by what folded and dropping back (Discord: tangcuyu).
func TestE2EW5TurnEndNoJump(t *testing.T) {
	e := artE2ESetup(t, false)
	a := e.a
	var msgs []api.Message
	for i := 0; i < 6; i++ {
		msgs = append(msgs, w5User(fmt.Sprintf("u%d", i), "Earlier question"),
			w5Asst(fmt.Sprintf("a%d", i), nil, w5Text(strings.Repeat("An earlier answer that runs on for a while. ", 12))))
	}
	var running []api.Part
	for i := 0; i < 8; i++ {
		running = append(running, w5Tool("Read", fmt.Sprintf("r%d", i), "output-available", map[string]any{"file_path": fmt.Sprintf("/src/f%d.go", i)}))
	}
	running = append(running, w5Text("Working through the files."))
	a.generating[e.id] = true
	w5Set(e, append(msgs, w5User("ul", "Find the TODOs"), w5Asst("al", nil, running...))...)
	e.idle(1600 * time.Millisecond)
	a.generating[e.id] = false
	w5Set(e, append(msgs, w5User("ul", "Find the TODOs"), w5Asst("al", nil, append(running, w5Text("Found three TODOs in all."))...))...)
	var ys []float32
	for el := time.Duration(0); el < 900*time.Millisecond; el += 16 * time.Millisecond {
		e.drain()
		e.tt.Advance(16 * time.Millisecond)
		if r, ok := findContaining(e.tt, "Found three TODOs"); ok {
			ys = append(ys, r.Y)
		}
	}
	if len(ys) == 0 {
		t.Fatalf("no reply: %v", e.tt.Texts())
	}
	end := ys[len(ys)-1]
	for i, y := range ys {
		if y < end-2 {
			t.Fatalf("frame %d: the reply showed at y=%.0f, %.0f above where it ends (%v)", i, y, end-y, ys)
		}
	}
}
