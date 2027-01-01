package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func TestCtContextTrim(t *testing.T) {
	for _, tc := range []struct{ name, before, after, pre, suf string }{
		{"short", "Run ", " now.", "Run", "now."},
		{"none", "", "", "", ""},
		// Cut inside a word: the context starts at the next word, ends at the last whole one.
		{"words",
			"The quick brown fox jumps over the lazy dog and keeps running ",
			" because the farmer opened the gate wide this morning",
			"…over the lazy dog and keeps running ", " because the farmer opened the gate wide…"},
		// Newlines and runs of spaces read as one space.
		{"space", "one\n\ntwo   ", "\tthree", "one two", "three"},
		// CJK breaks anywhere: exactly the window.
		{"cjk", strings.Repeat("险", 10) + strings.Repeat("令", 40), "", "…" + strings.Repeat("令", 40), ""},
	} {
		pre, suf := ctContext([]ui.SelectedText{{Text: tc.before + "SEL" + tc.after, Start: len([]rune(tc.before)), End: len([]rune(tc.before)) + 3}})
		if tc.name == "short" || tc.name == "space" {
			// The space next to the passage stays: it separates words.
			pre, suf = strings.TrimSpace(pre), strings.TrimSpace(suf)
		}
		if pre != tc.pre || suf != tc.suf {
			t.Errorf("%s: got %q / %q, want %q / %q", tc.name, pre, suf, tc.pre, tc.suf)
		}
	}
	// A selection over two paragraphs: context from the first's head and the last's tail.
	pre, suf := ctContext([]ui.SelectedText{{Text: "Alpha beta gamma", Start: 6, End: 16}, {Text: "delta epsilon", Start: 0, End: 5}})
	if pre != "Alpha " || suf != " epsilon" {
		t.Fatalf("multi: %q / %q", pre, suf)
	}
	// Every kept prefix is at most the window plus its ellipsis.
	long := strings.Repeat("a", 200) + " "
	if p := ctPrefix(long, ctContextRunes); len([]rune(p)) > ctContextRunes+1 || !strings.HasPrefix(p, "…a") {
		t.Fatalf("one long word: %q", p)
	}
	if p := ctSuffix(" "+long, ctContextRunes); !strings.HasSuffix(p, "a…") {
		t.Fatalf("one long word after: %q", p)
	}
}

// A passage that shows more than once in its paragraph takes its context
// from the occurrence that was selected (the selection's range), not the
// first, and the jump's mark lands on that occurrence again.
func TestCtCiteRepeatedPassage(t *testing.T) {
	para := "ship it. Then test, and ship it again."
	start := len([]rune("ship it. Then test, and "))
	pre, suf := ctContext([]ui.SelectedText{{Text: para, Start: start, End: start + len([]rune("ship it"))}})
	if pre != "ship it. Then test, and " || suf != " again." {
		t.Fatalf("second occurrence: %q / %q", pre, suf)
	}
	ct := &msgCite{MessageID: "a0", Text: "ship it", Prefix: pre, Suffix: suf}
	hs := ctMarkRanges(para, ctMarkLines(ct), strings.TrimPrefix(ct.Prefix, "…"), ui.RGBA(0, 0, 0, 1))
	if len(hs) != 1 || hs[0].Start != start || hs[0].End != start+7 {
		t.Fatalf("mark on the selected occurrence: %+v", hs)
	}
	// The first occurrence selected: no context before, the mark at 0.
	pre, _ = ctContext([]ui.SelectedText{{Text: para, Start: 0, End: 7}})
	if pre != "" {
		t.Fatalf("first occurrence: %q", pre)
	}
	if hs := ctMarkRanges(para, []string{"ship it"}, pre, ui.RGBA(0, 0, 0, 1)); len(hs) != 1 || hs[0].Start != 0 {
		t.Fatalf("mark on the first: %+v", hs)
	}
}

func TestCtMarkRanges(t *testing.T) {
	bg := ui.RGBA(0, 0, 0, 1)
	text := "Run it. Then run it again to be sure."
	hs := ctMarkRanges(text, []string{"run it"}, "Then ", bg)
	if len(hs) != 1 || hs[0].Start != 13 || hs[0].End != 19 {
		t.Fatalf("context picks the second: %+v", hs)
	}
	if hs := ctMarkRanges("部署部署完成", []string{"完成"}, "", bg); len(hs) != 1 || hs[0].Start != 4 {
		t.Fatalf("runes: %+v", hs)
	}
	if ctMarkRanges("nothing here", []string{"absent"}, "", bg) != nil {
		t.Fatal("marked text that is not there")
	}
}

const ctSrcText = "Moving them is safe. Want me to run it now? It's one command: `robocopy C:\\Windows\\Installer D:\\installer-msp-backup *.msp /MOV` (only the .msp files move; the .msi files and $PatchCache$ stay put)."
const ctSel = "robocopy C:\\Windows\\Installer D:\\installer-msp-backup *.msp /MOV"

// ctSceneCite is the cite a Quote of ctSel in a0 makes, as the pill builds it.
func ctSceneCite(ts *threadState) *n3aReplyTo {
	para := strings.ReplaceAll(ctSrcText, "`", "")
	start := strings.Index(para, ctSel)
	rs := len([]rune(para[:start]))
	return ctBuild(ts, "a0", ctSel, []ui.SelectedText{{Text: para, Start: rs, End: rs + len([]rune(ctSel))}})
}

func ctWithMeta(m api.Message, kv map[string]any) api.Message {
	m.Metadata.Extra = map[string]json.RawMessage{}
	for k, v := range kv {
		b, _ := json.Marshal(v)
		m.Metadata.Extra[k] = b
	}
	return m
}

// ctScene is a thread whose last turn quotes the answer before it; with
// cite false, the turn carries only its replyTo (an older client's send,
// or what an older client reads of a cite).
func ctScene(cite bool) (*App, *threadState) {
	a, ts := liveApp()
	ts.data.Messages = []api.Message{
		mustMsg("u0", "user", "duowan is gone. Uninstall yy for me too.", 0),
		mustMsg("a0", "assistant", ctSrcText, 1),
	}
	rt := ctSceneCite(ts)
	meta := map[string]any{"replyTo": rt}
	if cite {
		meta["cite"] = rt.cite
	}
	ts.data.Messages = append(ts.data.Messages, ctWithMeta(mustMsg("u1", "user", "What is this exactly? Windows updates?", 2), meta))
	return a, ts
}

func ctFrames(tt *ui.Tester, n int) {
	for i := 0; i < n; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
}

func TestCtBubbleAndJump(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	// An old-format turn (replyTo only) still shows its reply quote above the bubble.
	a, _ := ctScene(false)
	tt := ui.NewTester(a.View, 1200, 800)
	ctFrames(tt, 6)
	if !tt.HasText(ctSel) {
		t.Fatalf("old reply quote missing: %q", tt.Texts())
	}
	if err := tt.Click("Quote: " + ctSel); err == nil {
		t.Fatal("an old reply drew a cite card")
	}

	// With its cite: the card in the bubble, context and all; a click jumps to a0 and marks it.
	a, ts := ctScene(true)
	ct := ctUserCite(&ts.data.Messages[2])
	if ct == nil || ct.Prefix == "" || !strings.HasPrefix(ct.Prefix, "…") || !strings.HasSuffix(ct.Suffix, "…") {
		t.Fatalf("cite %+v", ct)
	}
	tt = ui.NewTester(a.View, 1200, 800)
	ctFrames(tt, 6)
	if !tt.HasText(ct.Prefix) {
		t.Fatalf("no context in the bubble: %q", tt.Texts())
	}
	if err := tt.Click("Quote: " + ctSel); err != nil {
		t.Fatalf("no cite card: %v; %q", err, tt.Texts())
	}
	f := a.n3aS().flash
	if f == nil || f.id != "a0" || f.cite == nil {
		t.Fatalf("click did not jump to the source: %+v", f)
	}
	ctFrames(tt, 12)
	if f.start.IsZero() {
		t.Fatal("the source's mark never started")
	}
	// The mark plays out and lets go well within two seconds.
	ctFrames(tt, 120)
	if a.n3aS().flash != nil {
		t.Fatal("the mark never ended")
	}

	// A cite whose source left the thread draws, without a jump.
	ts.data.Messages = ts.data.Messages[2:]
	ctFrames(tt, 4)
	if !tt.HasText(ct.Prefix) {
		t.Fatal("the card went with its source")
	}
	if err := tt.Click("Quote: " + ctSel); err == nil {
		t.Fatal("a cite without its source still offers the jump")
	}
}

func TestCtSendCarriesCite(t *testing.T) {
	a, ts := ctScene(false)
	rt := ctSceneCite(ts)
	s := a.n3aS()
	s.pending["t1"] = rt
	a.n3aReplyTake("t1")
	meta := map[string]any{}
	var opt api.Message
	a.n3aReplyAttach("t1", meta, &opt)
	if meta["cite"] != rt.cite || meta["replyTo"] != rt {
		t.Fatalf("meta %+v", meta)
	}
	b, _ := json.Marshal(meta["replyTo"])
	if strings.Contains(string(b), "prefix") || !strings.Contains(string(b), `"excerpt":"robocopy`) {
		t.Fatalf("replyTo must stay the shape every client knows, its excerpt the passage: %s", b)
	}
	opt.Message.Role = "user"
	if got := ctUserCite(&opt); got == nil || got.Text != ctSel {
		t.Fatalf("optimistic bubble cite %+v", got)
	}
	// An edit keeps the cite with the reply it made.
	rt2 := a.n3aReplyEdit("t1", &opt, &api.Message{Message: api.UIMessage{Role: "user"}})
	if rt2 == nil || rt2.cite == nil || rt2.cite.Text != ctSel {
		t.Fatalf("edit lost the cite: %+v", rt2)
	}
}

func TestCtStripsFFFCAndDiscBullet(t *testing.T) {
	// Stray U+FFFC in selection text, prefix, or suffix never leaks into cite cards.
	bulletText := "\uFFFC当前修复已落在本地工作区，尚未提交或更新 Gerrit Patch Set。"
	parts := []ui.SelectedText{
		{Text: "有几个边界需要说明。", Start: 10, End: 10},
		{Text: bulletText, Start: 0, End: len([]rune(bulletText))},
	}
	pre, suf := ctContext(parts)
	if pre != "" || suf != "" {
		t.Fatalf("expected empty boundary part to be skipped, got pre=%q suf=%q", pre, suf)
	}
	pre2, suf2 := ctContext([]ui.SelectedText{{Text: "\uFFFCbefore \uFFFCSEL\uFFFC after\uFFFC", Start: 9, End: 12}})
	if strings.ContainsRune(pre2, '\uFFFC') || strings.ContainsRune(suf2, '\uFFFC') {
		t.Fatalf("ctContext leaked U+FFFC: pre=%q suf=%q", pre2, suf2)
	}
	if ctFlat("\uFFFChello\uFFFC  world") != "hello world" {
		t.Fatalf("ctFlat leaked U+FFFC: %q", ctFlat("\uFFFChello\uFFFC  world"))
	}
	if got := n3aReplyExcerpt("\uFFFC当前修复"); got != "当前修复" {
		t.Fatalf("n3aReplyExcerpt leaked U+FFFC: %q", got)
	}

	// An unordered list item with inside disc marker (no math/emoji/code objects)
	// registers in objectViews so markdown.PartText turns the disc into "• " instead of U+FFFC.
	var sel ui.TextSelection
	var mdOpts *markdown.Options
	tt := ui.NewTester(func(c *ui.Context) {
		if mdOpts == nil {
			th := markdown.DefaultTheme(c.Theme())
			th.InsideMarkers = true
			o := markdown.Options{Theme: th}
			mdOpts = &o
		}
		markdown.View(c, "有几个边界需要说明。\n\n- 当前修复已落在本地工作区，尚未提交或更新 Gerrit Patch Set。", mdOpts)
		if s, ok := c.TextSelection(); ok {
			sel = s
		}
	}, 600, 300)
	tt.Frame()
	tt.Frame()
	var r ui.Rect
	var ok bool
	for _, cand := range []string{"\uFFFC当前修复已落在本地工作区，尚未提交或更新 Gerrit Patch Set。", "当前修复已落在本地工作区，尚未提交或更新 Gerrit Patch Set。"} {
		if r, ok = tt.Find(cand); ok {
			break
		}
	}
	if !ok {
		t.Fatalf("list item text not found in rendered markdown: %q", tt.Texts())
	}
	tt.Press(r.X+1, r.Y+r.H/2)
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Move(r.X+r.W-1, r.Y+r.H/2)
	tt.Release(r.X+r.W-1, r.Y+r.H/2)
	tt.Frame()
	tt.Frame()
	if len(sel.Parts) == 0 {
		t.Fatalf("dragging over list item selected nothing")
	}
	var segs []string
	for _, p := range sel.Parts {
		segs = append(segs, msgSelPartText(p))
	}
	got := strings.Join(segs, "\n")
	if strings.ContainsRune(got, '\uFFFC') {
		t.Fatalf("msgSelPartText leaked U+FFFC for bullet list item: %q (raw parts: %+v)", got, sel.Parts)
	}
	if !strings.Contains(got, "当前修复已落在本地工作区") {
		t.Fatalf("msgSelPartText lost list item text: %q", got)
	}
	// ctMarkLines strips leading "• " so jump highlight matches the list item paragraph.
	lines := ctMarkLines(&msgCite{Text: got})
	if len(lines) != 1 || strings.HasPrefix(lines[0], "•") {
		t.Fatalf("ctMarkLines kept bullet prefix: %+v", lines)
	}
}

// A passage over a numbered list keeps the numbers, and its paragraphs,
// which don't have them, are still found for the mark.
func TestCtMarkLinesNumbers(t *testing.T) {
	lines := ctMarkLines(&msgCite{Text: "3. First step\n10) Second step\n\u2022 Alpha\n3.14 is not a marker"})
	want := []string{"First step", "Second step", "Alpha", "3.14 is not a marker"}
	if strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Fatalf("ctMarkLines = %q, want %q", lines, want)
	}
}

func TestCtMultiQuoteStackDropAndBubble(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	a, ts := liveApp()
	ts.data.Messages = []api.Message{
		mustMsg("u0", "user", "First user paragraph for testing.", 0),
		mustMsg("a0", "assistant", "First assistant point. Second assistant point.", 1),
	}

	// Quote two passages across messages; second quote stacks instead of overwriting.
	p1 := "First assistant point."
	p2 := "Second assistant point."
	p3 := "First user paragraph"
	a.msgSelQuote(ts, "t1", "a0", p1, []ui.SelectedText{{Text: "First assistant point. Second assistant point.", Start: 0, End: len([]rune(p1))}})
	a.msgSelQuote(ts, "t1", "a0", p2, []ui.SelectedText{{Text: "First assistant point. Second assistant point.", Start: len([]rune(p1)) + 1, End: len([]rune(p1)) + 1 + len([]rune(p2))}})
	// Duplicate quote is ignored.
	a.msgSelQuote(ts, "t1", "a0", p2, []ui.SelectedText{{Text: "First assistant point. Second assistant point.", Start: len([]rune(p1)) + 1, End: len([]rune(p1)) + 1 + len([]rune(p2))}})
	a.msgSelQuote(ts, "t1", "u0", p3, []ui.SelectedText{{Text: "First user paragraph for testing.", Start: 0, End: len([]rune(p3))}})

	rt := a.n3aS().pending["t1"]
	if rt == nil || len(rt.allCites()) != 3 {
		t.Fatalf("expected 3 stacked cites, got %+v", rt)
	}
	// Drop the first cite; primary replyTo syncs to the new first cite (p2).
	a.n3aDropCite("t1", 0)
	rt = a.n3aS().pending["t1"]
	if rt == nil || len(rt.allCites()) != 2 || rt.cite.Text != p2 || rt.Excerpt != p2 {
		t.Fatalf("after drop 0: %+v", rt)
	}

	// Send attaches replyTo, cite (primary), and cites (both).
	a.n3aReplyTake("t1")
	meta := map[string]any{}
	var opt api.Message
	a.n3aReplyAttach("t1", meta, &opt)
	if meta["replyTo"] == nil || meta["cite"] == nil || meta["cites"] == nil {
		t.Fatalf("expected replyTo, cite, and cites in meta: %+v", meta)
	}
	opt.ID = "u1"
	opt.Message.Role = "user"
	opt.Message.Parts = []api.Part{{Type: "text", Text: "Respond to both points."}}
	gotCites := ctUserCites(&opt)
	if len(gotCites) != 2 || gotCites[0].Text != p2 || gotCites[1].Text != p3 || gotCites[1].Role != "user" {
		t.Fatalf("ctUserCites got %+v", gotCites)
	}

	// Rendered user bubble shows both stacked cite cards, and clicking the second jumps to u0.
	ts.data.Messages = append(ts.data.Messages, opt)
	tt := ui.NewTester(a.View, 1200, 800)
	ctFrames(tt, 6)
	if err := tt.Click("Quote: " + p3); err != nil {
		t.Fatalf("second cite card missing: %v; %q", err, tt.Texts())
	}
	if f := a.n3aS().flash; f == nil || f.id != "u0" || f.cite == nil || f.cite.Text != p3 {
		t.Fatalf("second cite click did not jump to u0: %+v", f)
	}

	// Edit preserves all stacked cites.
	rtEdit := a.n3aReplyEdit("t1", &opt, &api.Message{Message: api.UIMessage{Role: "user"}})
	if rtEdit == nil || len(rtEdit.allCites()) != 2 {
		t.Fatalf("edit lost stacked cites: %+v", rtEdit)
	}
}

// Each quote can carry the user's own reply: two or more quotes give every
// card a reply box; the replies alone can send, become numbered lines as the
// text, go out on each cite, and the bubble shows each one under its quote
// instead of the numbered text (Discord: 一个喷嚏是思念).
func TestCtCiteNotes(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	a, ts := liveApp()
	ts.data.Messages = []api.Message{
		mustMsg("a0", "assistant", "Which language? Which database?", 0),
	}
	full := "Which language? Which database?"
	p1, p2 := "Which language?", "Which database?"
	a.msgSelQuote(ts, "t1", "a0", p1, []ui.SelectedText{{Text: full, Start: 0, End: len([]rune(p1))}})
	a.msgSelQuote(ts, "t1", "a0", p2, []ui.SelectedText{{Text: full, Start: len([]rune(p1)) + 1, End: len([]rune(full))}})
	rt := a.n3aS().pending["t1"]
	if rt == nil || len(rt.allCites()) != 2 {
		t.Fatalf("expected 2 cites, got %+v", rt)
	}
	tt := ui.NewTester(a.View, 1200, 800)
	ctFrames(tt, 6)
	if n := strings.Count(strings.Join(tt.Texts(), "\n"), "Reply to this passage…"); n != 2 {
		t.Fatalf("want a reply box under each of 2 quotes, got %d: %q", n, tt.Texts())
	}
	a.draftModel = "p:m" // a model to send with; the test app has none
	if a.pickModel() == "" {
		t.Fatal("no model to send with")
	}
	if a.cmpCanSubmit("t1", "") {
		t.Fatal("two quotes with no text and no replies should not send")
	}
	cites := rt.allCites()
	cites[0].Note = "Go"
	cites[1].Note = "  SQLite "
	if !a.cmpCanSubmit("t1", "") {
		t.Fatal("the replies alone should send")
	}
	if got, want := ctNotesText(cites), "1. Go\n2. SQLite"; got != want {
		t.Fatalf("notes text %q, want %q", got, want)
	}

	a.n3aReplyTake("t1")
	meta := map[string]any{}
	var opt api.Message
	a.n3aReplyAttach("t1", meta, &opt)
	raw, _ := json.Marshal(meta["cites"])
	if !strings.Contains(string(raw), `"note":"Go"`) || !strings.Contains(string(raw), `"note":"SQLite"`) {
		t.Fatalf("cites went out without their replies: %s", raw)
	}
	opt.ID = "u1"
	opt.Message.Role = "user"
	opt.Message.Parts = []api.Part{{Type: "text", Text: ctNotesText(cites)}}
	ts.data.Messages = append(ts.data.Messages, opt)
	tt = ui.NewTester(a.View, 1200, 800)
	ctFrames(tt, 6)
	q, ok := tt.Find("Quote: " + p2)
	if !ok {
		t.Fatalf("no second quote card: %q", tt.Texts())
	}
	n2, ok := tt.Find("SQLite")
	if !ok || n2.Y <= q.Y {
		t.Fatalf("the second reply is not under its quote: %+v %+v", n2, q)
	}
	if tt.HasText("1. Go\n2. SQLite") || tt.HasText("1. Go") {
		t.Fatalf("the numbered text shows as well: %q", tt.Texts())
	}

	// One quote with a reply sends its cite too.
	one := []*msgCite{{MessageID: "a0", Text: p1, Note: "Go"}}
	if !ctSendCites(one) || ctSendCites([]*msgCite{{MessageID: "a0", Text: p1}}) {
		t.Fatal("ctSendCites")
	}
}

// TestCtSecondQuoteTakesTheDraft: quote one passage, answer it in the
// composer, quote a second one, and that answer moves into the first
// passage's own reply box; later quotes leave the composer alone
// (Discord: 一个喷嚏是思念).
func TestCtSecondQuoteTakesTheDraft(t *testing.T) {
	a, ts := liveApp()
	ts.data.Messages = []api.Message{mustMsg("a0", "assistant", "First assistant point. Second assistant point. Third one.", 1)}
	full := "First assistant point. Second assistant point. Third one."
	quote := func(s string) {
		i := strings.Index(full, s)
		a.msgSelQuote(ts, "t1", "a0", s, []ui.SelectedText{{Text: full, Start: len([]rune(full[:i])), End: len([]rune(full[:i])) + len([]rune(s))}})
	}
	quote("First assistant point.")
	a.draft["t1"] = "  Why this one?\n"
	quote("Second assistant point.")
	cites := a.n3aS().pending["t1"].allCites()
	if len(cites) != 2 || cites[0].Note != "Why this one?" || cites[1].Note != "" || a.draft["t1"] != "" {
		t.Fatalf("after the second quote: notes %q/%q, draft %q", cites[0].Note, cites[1].Note, a.draft["t1"])
	}
	a.draft["t1"] = "Overall: fine."
	quote("Third one.")
	cites = a.n3aS().pending["t1"].allCites()
	if len(cites) != 3 || cites[1].Note != "" || a.draft["t1"] != "Overall: fine." {
		t.Fatalf("a third quote moved the overall comment: %+v, draft %q", cites[1], a.draft["t1"])
	}
}
