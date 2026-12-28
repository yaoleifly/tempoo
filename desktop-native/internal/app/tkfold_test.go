package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Subagent cards take the Tool calls setting and the turn's Collapse all,
// and a folded turn keeps later cards folded (Discord: kokoro).

const (
	tkfOut1 = "The header uses font-medium everywhere."
	tkfOut2 = "The footer links all point at the docs."
)

func tkfTask(t *testing.T, id, desc, out string) api.Part {
	return rfPart(t, `{"type":"tool-Task","toolCallId":"`+id+`","state":"output-available","input":{"description":"`+desc+`","prompt":"look"},"output":"`+out+`"}`)
}

// tkfChild is a line of the subagent's own transcript: a card with one has
// something to read, so auto keeps it open after it finished.
func tkfChild(t *testing.T, parent, text string) api.Part {
	return rfPart(t, `{"type":"text","text":"`+text+`","state":"done","parentToolCallId":"`+parent+`"}`)
}

func tkfScene(t *testing.T, mode string) (*App, *threadState, *ui.Tester) {
	a, ts := liveApp()
	user := mustMsg("u1", "user", "Audit the page styles", 0)
	asst := mustMsg("a1", "assistant", "", 1)
	asst.Message.Parts = []api.Part{
		rfPart(t, `{"type":"step-start"}`),
		tkfTask(t, "k1", "Audit the header", tkfOut1),
		tkfChild(t, "k1", "Reading the header styles."),
		rfPart(t, `{"type":"text","text":"The audit is done.","state":"done"}`),
	}
	asst = ctWithMeta(asst, map[string]any{"usage": map[string]any{"timeToFirstTokenMs": 1200, "streamingDurationMs": 41800}})
	ts.data.Messages = []api.Message{user, asst}
	a.settingsTree = map[string]any{"ui": map[string]any{"toolCardDefaultExpand": mode}}
	tt := ui.NewTester(a.View, 1100, 820)
	rfFrames(tt, 30)
	return a, ts, tt
}

func TestTkFoldNeverKeepsSubagentFolded(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	_, _, tt := tkfScene(t, "auto")
	if !tt.HasText(tkfOut1) {
		t.Fatalf("auto: the finished card is folded: %q", tt.Texts())
	}
	_, _, tt = tkfScene(t, "never")
	if tt.HasText(tkfOut1) {
		t.Fatal("never: the subagent card opened")
	}
	if !tt.HasText("Audit the header") {
		t.Fatalf("never: the folded card lost its name: %q", tt.Texts())
	}
	// Its header still opens it.
	if err := tt.Click("Audit the header"); err != nil {
		t.Fatal(err)
	}
	rfFrames(tt, 30)
	if !tt.HasText(tkfOut1) {
		t.Fatal("never: a click on the header didn't open the card")
	}
}

func TestTkFoldCollapseAllKeepsLaterCardsFolded(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	a, ts, tt := tkfScene(t, "auto")
	tfHover(t, tt)
	if err := tt.Click("Collapse all"); err != nil {
		t.Fatalf("no Collapse all for a turn whose card is open: %v (%q)", err, tt.Texts())
	}
	rfFrames(tt, 30)
	if tt.HasText(tkfOut1) {
		t.Fatal("Collapse all left the subagent card open")
	}
	// A second subagent arrives in the folded turn.
	m := &ts.data.Messages[1]
	parts := append([]api.Part{}, m.Message.Parts[:3]...)
	parts = append(parts, tkfTask(t, "k2", "Audit the footer", tkfOut2), tkfChild(t, "k2", "Reading the footer links."))
	parts = append(parts, m.Message.Parts[3:]...)
	m.Message.Parts = parts
	rfFrames(tt, 30)
	if !tt.HasText("Audit the footer") {
		t.Fatalf("the new card isn't drawn: %q", tt.Texts())
	}
	if tt.HasText(tkfOut2) {
		t.Fatal("a card that arrived after Collapse all opened")
	}
	tfHover(t, tt)
	if err := tt.Click("Expand all"); err != nil {
		t.Fatalf("no Expand all: %v", err)
	}
	rfFrames(tt, 30)
	if !tt.HasText(tkfOut1) || !tt.HasText(tkfOut2) {
		t.Fatal("Expand all left a subagent card folded")
	}
	_ = a
}
