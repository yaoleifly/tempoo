package app

import (
	"bytes"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The reasoning as T3Code shows it (X, 2026-11-17: "the reasoning stays
// open and I can't tell how to close it"): open while the model thinks,
// folded to "Thought for Ns" as soon as the answer starts, and its header
// opens and closes it at any time.

const rfThought = "Sketching the layout first, then the palette."

func rfPart(t *testing.T, raw string) api.Part {
	t.Helper()
	var p api.Part
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func rfFrames(tt *ui.Tester, n int) {
	for i := 0; i < n; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
}

// rfSave saves the frame to $REASONING_SHOTS, when set.
func rfSave(t *testing.T, tt *ui.Tester, name string) {
	dir := os.Getenv("REASONING_SHOTS")
	if dir == "" {
		return
	}
	var b bytes.Buffer
	if err := png.Encode(&b, tt.Image()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".png"), b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReasoningFoldsWhenAnswerStarts(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	for _, dark := range []bool{false, true} {
		scheme := map[bool]string{false: "light", true: "dark"}[dark]
		a, ts := liveApp()
		a.generating["t1"] = true
		user := mustMsg("u1", "user", "Design the settings page", 0)
		asst := mustMsg("a1", "assistant", "", 1)
		asst.Message.Parts = []api.Part{rfPart(t, `{"type":"reasoning","text":"`+rfThought+`","state":"streaming"}`)}
		asst.CreatedAt = time.Now().Add(-12 * time.Second).UTC().Format(time.RFC3339Nano)
		ts.data.Messages = []api.Message{user, asst}
		tt := ui.NewTester(a.View, 900, 640)
		tt.SetScale(2)
		tt.SetDark(dark)
		rfFrames(tt, 30)

		// The live header carries the turn's clock (mg_roll.go).
		if all := strings.Join(tt.Texts(), ""); !regexp.MustCompile(`Thinking\d{2,3}s`).MatchString(all) {
			t.Fatalf("%s: the live header has no clock: %q", scheme, tt.Texts())
		}

		// Thinking: open, and its header closes it.
		if !tt.HasText(rfThought) {
			t.Fatalf("%s: the live thinking is not shown: %q", scheme, tt.Texts())
		}
		rfSave(t, tt, "alma-thinking-live-expanded-"+scheme)
		if err := tt.Click("Collapse activity"); err != nil {
			t.Fatalf("%s: the live header does not toggle: %v", scheme, err)
		}
		rfFrames(tt, 30)
		if tt.HasText(rfThought) {
			t.Fatalf("%s: the live thinking stayed open after its header was clicked", scheme)
		}
		if err := tt.Click("Expand activity"); err != nil {
			t.Fatalf("%s: the closed live header does not reopen: %v", scheme, err)
		}
		rfFrames(tt, 30)
		if !tt.HasText(rfThought) {
			t.Fatalf("%s: the live thinking did not reopen", scheme)
		}

		// The answer starts while the turn still runs: the thinking folds
		// to one line that says how long it took.
		m := &ts.data.Messages[1]
		m.Message.Parts = []api.Part{
			rfPart(t, `{"type":"reasoning","text":"`+rfThought+`","state":"done","reasoningDurationMs":4200}`),
			rfPart(t, `{"type":"text","text":"Here is the page, section by section.","state":"streaming"}`),
		}
		nd := *ts.data
		ts.data = &nd
		rfFrames(tt, 40)
		if tt.HasText(rfThought) {
			t.Fatalf("%s: the thinking stayed open once the answer started", scheme)
		}
		if !tt.HasText("Thought") || !tt.HasText("for 4s") {
			t.Fatalf("%s: no \"Thought for 4s\" line: %q", scheme, tt.Texts())
		}
		rfSave(t, tt, "alma-thought-collapsed-"+scheme)
		if err := tt.Click("Expand activity"); err != nil {
			t.Fatalf("%s: the folded line does not open: %v", scheme, err)
		}
		rfFrames(tt, 40)
		if !tt.HasText(rfThought) {
			t.Fatalf("%s: the folded thinking did not open", scheme)
		}
		rfSave(t, tt, "alma-thought-expanded-"+scheme)
		if err := tt.Click("Collapse activity"); err != nil {
			t.Fatal(err)
		}
		rfFrames(tt, 40)
		if tt.HasText(rfThought) {
			t.Fatalf("%s: the thinking did not close again", scheme)
		}
	}
}

// Fold thinking (Settings) keeps live thinking folded to one header line
// until opened by hand (X: huangqiqiqiqiqi); clicking the header opens
// and closes it again.
func TestReasoningAutoCollapseSetting(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	a, ts := liveApp()
	a.settingsTree = map[string]any{"chat": map[string]any{"autoCollapseReasoning": true}}
	a.generating["t1"] = true
	asst := mustMsg("a1", "assistant", "", 1)
	asst.Message.Parts = []api.Part{rfPart(t, `{"type":"reasoning","text":"`+rfThought+`","state":"streaming"}`)}
	ts.data.Messages = []api.Message{mustMsg("u1", "user", "Design it", 0), asst}
	tt := ui.NewTester(a.View, 900, 640)
	rfFrames(tt, 30)
	if tt.HasText(rfThought) {
		t.Fatalf("auto-collapse: live thinking was not collapsed: %q", tt.Texts())
	}
	if err := tt.Click("Expand activity"); err != nil {
		t.Fatalf("auto-collapse: no header to open live thinking: %v (%q)", err, tt.Texts())
	}
	rfFrames(tt, 30)
	if !tt.HasText(rfThought) {
		t.Fatal("auto-collapse: the header did not open the live thinking")
	}
	if err := tt.Click("Collapse activity"); err != nil {
		t.Fatal(err)
	}
	rfFrames(tt, 30)
	if tt.HasText(rfThought) {
		t.Fatal("auto-collapse: the header did not fold the live thinking again")
	}
}

// A bot's message in a room keeps its live thinking folded with the setting
// off: in a relay each bot thinks in turn, and every one laid its thinking
// out (yetone, room "all"). Its header still opens it.
func TestReasoningRoomBotFoldsWhileLive(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	a, ts := liveApp()
	a.generating["t1"] = true
	asst := mustMsg("a1", "assistant", "", 1)
	asst.Message.Parts = []api.Part{rfPart(t, `{"type":"reasoning","text":"`+rfThought+`","state":"streaming"}`)}
	if err := json.Unmarshal([]byte(`{"botAuthor":{"botId":"bot_pm","slug":"pm","name":"PM"}}`), &asst.Metadata); err != nil {
		t.Fatal(err)
	}
	ts.data.Messages = []api.Message{mustMsg("u1", "user", "Say it one character at a time", 0), asst}
	tt := ui.NewTester(a.View, 900, 640)
	rfFrames(tt, 30)
	if tt.HasText(rfThought) {
		t.Fatalf("room bot: live thinking was laid out: %q", tt.Texts())
	}
	if err := tt.Click("Expand activity"); err != nil {
		t.Fatalf("room bot: no header to open the thinking: %v (%q)", err, tt.Texts())
	}
	rfFrames(tt, 30)
	if !tt.HasText(rfThought) {
		t.Fatal("room bot: the header did not open the live thinking")
	}
}

// With auto-collapse on, a turn that calls tools shows only the tool step
// running now: the first tool call used to lay out the whole thinking and
// every tool until the turn ended (Discord: Freedom, #869); the thinking
// before it stays folded (Discord: 光明). When a second thinking phase starts
// after the tool finishes, it folds again unless opened by hand.
func TestReasoningAutoCollapseWithTools(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	a, ts := liveApp()
	a.settingsTree = map[string]any{"chat": map[string]any{"autoCollapseReasoning": true}}
	a.generating["t1"] = true
	asst := mustMsg("a1", "assistant", "", 1)
	asst.Message.Parts = []api.Part{
		rfPart(t, `{"type":"step-start"}`),
		rfPart(t, `{"type":"reasoning","text":"`+rfThought+`","state":"done","reasoningDurationMs":3000}`),
		rfPart(t, `{"type":"tool-Grep","toolCallId":"g1","state":"input-available","input":{"pattern":"needle-pattern"}}`),
	}
	ts.data.Messages = []api.Message{mustMsg("u1", "user", "Find it", 0), asst}
	tt := ui.NewTester(a.View, 900, 640)
	rfFrames(tt, 30)
	if tt.HasText(rfThought) {
		t.Fatalf("auto-collapse: a tool call laid the thinking out: %q", tt.Texts())
	}
	if !tt.HasText("needle-pattern") {
		t.Fatalf("auto-collapse with tools: the tool running now is hidden: %q", tt.Texts())
	}
	// Tool finishes and a second thinking phase streams: thinking folds again.
	const rfThought2 = "Comparing the matches before answering."
	m := &ts.data.Messages[1]
	m.Message.Parts = []api.Part{
		rfPart(t, `{"type":"step-start"}`),
		rfPart(t, `{"type":"reasoning","text":"`+rfThought+`","state":"done","reasoningDurationMs":3000}`),
		rfPart(t, `{"type":"tool-Grep","toolCallId":"g1","state":"output-available","input":{"pattern":"needle-pattern"},"output":"ok"}`),
		rfPart(t, `{"type":"reasoning","text":"`+rfThought2+`","state":"streaming"}`),
	}
	nd := *ts.data
	ts.data = &nd
	rfFrames(tt, 30)
	if tt.HasText(rfThought2) {
		t.Fatalf("auto-collapse: follow-up live thinking was not collapsed: %q", tt.Texts())
	}

	// Restore live tool phase to verify header toggle folds & opens it.
	a, ts = liveApp()
	a.settingsTree = map[string]any{"chat": map[string]any{"autoCollapseReasoning": true}}
	a.generating["t1"] = true
	asst = mustMsg("a1", "assistant", "", 1)
	asst.Message.Parts = []api.Part{
		rfPart(t, `{"type":"step-start"}`),
		rfPart(t, `{"type":"reasoning","text":"`+rfThought+`","state":"done","reasoningDurationMs":3000}`),
		rfPart(t, `{"type":"tool-Grep","toolCallId":"g1","state":"input-available","input":{"pattern":"needle-pattern"}}`),
	}
	ts.data.Messages = []api.Message{mustMsg("u1", "user", "Find it", 0), asst}
	tt = ui.NewTester(a.View, 900, 640)
	rfFrames(tt, 30)
	if err := tt.Click("Collapse activity"); err != nil {
		t.Fatalf("auto-collapse with tools: no header to fold it: %v (%q)", err, tt.Texts())
	}
	rfFrames(tt, 30)
	if tt.HasText("needle-pattern") {
		t.Fatalf("auto-collapse with tools: the header did not fold the activity: %q", tt.Texts())
	}
	if err := tt.Click("Expand activity"); err != nil {
		t.Fatalf("auto-collapse with tools: no header to open it: %v (%q)", err, tt.Texts())
	}
	rfFrames(tt, 30)
	if !tt.HasText(rfThought) && !tt.HasText("needle-pattern") {
		t.Fatalf("auto-collapse with tools: the header did not open the activity: %q", tt.Texts())
	}
}

// An agent's thinking in a herdr chat: open while it is what the agent is
// on, "Thought for Ns" once anything follows, and its line toggles it.
const (
	hfThought = "Sketching the layout first.\nThen the palette."
	hfPreview = "Sketching the layout first. Then the palette."
)

func TestHdcThinkingFolds(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	t0 := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	user := herdr.ChatItem{ID: "u1", Kind: herdr.KindUser, Text: "Fix the build", Time: t0}
	think := herdr.ChatItem{ID: "k1", Kind: herdr.KindThinking, Text: hfThought, Time: t0.Add(7 * time.Second)}
	reply := herdr.ChatItem{ID: "r1", Kind: herdr.KindAssistant, Text: "Done.", Time: t0.Add(9 * time.Second)}

	for _, dark := range []bool{false, true} {
		scheme := map[bool]string{false: "light", true: "dark"}[dark]
		ps := &hdcPaneSt{open: map[string]bool{}, sel: &hdcSel{Pane: herdr.ChatPane{AgentStatus: "working"}}}
		ps.citeItems = []herdr.ChatItem{user, think}
		view := func(c *ui.Context) {
			p := theme.For(dark)
			c.SetTheme(p.UI())
			ui.Column(c).Fill().Padding(19.5).Background(p.Background).Children(func() {
				it := ps.citeItems[1]
				hdcThinking(c, p, ps, &it, nil, false)
			})
		}
		tt := ui.NewTester(view, 420, 160)
		tt.SetScale(2)
		tt.SetDark(dark)
		rfFrames(tt, 20)
		if !tt.HasText("Thinking") || !tt.HasText(hfThought) {
			t.Fatalf("%s: the live thinking is not open: %q", scheme, tt.Texts())
		}
		rfSave(t, tt, "herdr-thinking-live-expanded-"+scheme)

		// The reply came: folded, with its time.
		ps.citeItems = []herdr.ChatItem{user, think, reply}
		rfFrames(tt, 90)
		// Folded is the one line: no part of the thinking shows under it.
		if !tt.HasText("Thought for 7s") || tt.HasText(hfThought) || tt.HasText(hfPreview) {
			t.Fatalf("%s: not folded to just \"Thought for 7s\": %q", scheme, tt.Texts())
		}
		rfSave(t, tt, "herdr-thought-collapsed-"+scheme)
		if err := tt.Click("Thought for 7s"); err != nil {
			t.Fatal(err)
		}
		rfFrames(tt, 90)
		if !tt.HasText(hfThought) {
			t.Fatalf("%s: the line did not open the thinking", scheme)
		}
		rfSave(t, tt, "herdr-thought-expanded-"+scheme)
		if err := tt.Click("Thought for 7s"); err != nil {
			t.Fatal(err)
		}
		rfFrames(tt, 90)
		if tt.HasText(hfThought) {
			t.Fatalf("%s: the line did not close the thinking", scheme)
		}

		// Closed by hand while live, it stays closed.
		ps = &hdcPaneSt{open: map[string]bool{}, sel: &hdcSel{Pane: herdr.ChatPane{AgentStatus: "working"}}}
		ps.citeItems = []herdr.ChatItem{user, think}
		tt = ui.NewTester(view, 420, 160)
		rfFrames(tt, 20)
		if err := tt.Click("Thinking"); err != nil {
			t.Fatal(err)
		}
		rfFrames(tt, 90)
		if tt.HasText(hfThought) {
			t.Fatalf("%s: the live thinking did not close by hand", scheme)
		}
	}
}

func TestHdcThinkingAutoCollapse(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	t0 := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	user := herdr.ChatItem{ID: "u1", Kind: herdr.KindUser, Text: "Fix the build", Time: t0}
	think := herdr.ChatItem{ID: "k1", Kind: herdr.KindThinking, Text: hfThought, Time: t0.Add(7 * time.Second)}
	ps := &hdcPaneSt{open: map[string]bool{}, sel: &hdcSel{Pane: herdr.ChatPane{AgentStatus: "working"}}}
	ps.citeItems = []herdr.ChatItem{user, think}
	view := func(c *ui.Context) {
		p := theme.For(false)
		c.SetTheme(p.UI())
		ui.Column(c).Fill().Padding(19.5).Background(p.Background).Children(func() {
			it := ps.citeItems[1]
			hdcThinking(c, p, ps, &it, nil, true)
		})
	}
	tt := ui.NewTester(view, 420, 160)
	rfFrames(tt, 20)
	if !tt.HasText("Thinking") || tt.HasText(hfThought) {
		t.Fatalf("herdr auto-collapse: live thinking was not folded: %q", tt.Texts())
	}
	if err := tt.Click("Thinking"); err != nil {
		t.Fatal(err)
	}
	rfFrames(tt, 90)
	if !tt.HasText(hfThought) {
		t.Fatalf("herdr auto-collapse: clicking Thinking did not open it: %q", tt.Texts())
	}
	if err := tt.Click("Thinking"); err != nil {
		t.Fatal(err)
	}
	rfFrames(tt, 90)
	if tt.HasText(hfThought) {
		t.Fatalf("herdr auto-collapse: clicking Thinking did not close it: %q", tt.Texts())
	}
}
