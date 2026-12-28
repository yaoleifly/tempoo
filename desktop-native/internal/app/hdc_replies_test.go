package app

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestHdcLastTurn(t *testing.T) {
	items := []herdr.ChatItem{
		{ID: "u1", Kind: herdr.KindUser, Text: "fix the login"},
		{ID: "a1", Kind: herdr.KindAssistant, Text: "Looking."},
		{ID: "t1", Kind: herdr.KindTool},
		{ID: "a2", Kind: herdr.KindAssistant, Text: "Fixed. Want me to push it?"},
		{ID: "r1", Kind: herdr.KindRecap, Text: "recap"},
	}
	if id, reply, ask := hdcLastTurn(items); id != "a2" || reply != "Fixed. Want me to push it?" || ask != "fix the login" {
		t.Fatalf("got %q %q %q", id, reply, ask)
	}
	if id, _, _ := hdcLastTurn(append(items, herdr.ChatItem{ID: "u2", Kind: herdr.KindUser, Text: "push"})); id != "" {
		t.Fatal("the user spoke since: no turn to answer")
	}
	if id, _, _ := hdcLastTurn([]herdr.ChatItem{{ID: "a", Kind: herdr.KindAssistant, Text: "half", Streaming: true}}); id != "" {
		t.Fatal("a reply still being written is no turn yet")
	}
}

func TestHdcRepliesParse(t *testing.T) {
	got, made, off := hdcRepliesParse(map[string]any{"replies": []any{"Push it", " ", 3}, "made": true})
	if !reflect.DeepEqual(got, []string{"Push it"}) || !made || off {
		t.Fatalf("made: %q %v %v", got, made, off)
	}
	if _, made, off := hdcRepliesParse(map[string]any{"replies": []any{}, "made": false, "reason": "off"}); made || !off {
		t.Fatal("off")
	}
	if _, made, off := hdcRepliesParse(map[string]any{"replies": []any{}, "made": false, "reason": "no_model"}); made || off {
		t.Fatal("no_model falls back")
	}
}

// The first suggestion is the empty box's placeholder in an agent's chat
// too, and Tab puts it in to send or change (X: @eiyuuzaki2333).
func TestHdcSuggestionGhost(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	for _, dark := range []bool{false, true} {
		a := New()
		p := theme.Light()
		if dark {
			p = theme.Dark()
		}
		s := &hdcState{panes: map[string]*hdcPaneSt{}, drafts: map[string]*hdcDraft{}}
		ps := &hdcPaneSt{key: "h:p1", sel: &hdcSel{Pane: herdr.ChatPane{ID: "p1", Agent: "claude", AgentStatus: "idle"}}}
		ps.suggestion, ps.replies = "Run the  tests\nagain", []string{"Push it"}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(p.Background).Padding(24).Children(func() {
				ui.Box(c.Key("above")).Grow(1)
				a.hdcComposer(c, p, s, ps, herdr.ChatState{})
			})
		}, 640, 260)
		d := s.draft(ps.key)
		d.text, d.focus = "", true // the light round's draft is kept
		for i := 0; i < 40; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
		if _, ok := tt.Find("Push it"); !ok || tt.HasText("Run the tests again") || tt.HasText("Run the  tests") {
			t.Fatalf("the box shows the first and the chips the others: %q", tt.Texts())
		}
		artThumbShot(t, tt, "hdc-ghost-"+map[bool]string{false: "light", true: "dark"}[dark])
		tt.Key(0, ui.KeyTab)
		tt.Frame()
		if d.text != "Run the tests again" {
			t.Fatalf("Tab left the draft %q", d.text)
		}
		// Words in the box now: Tab is the field's again, and the chips go.
		tt.Key(0, ui.KeyTab)
		tt.Frame()
		if d.text != "Run the tests again" && !strings.HasPrefix(d.text, "Run the tests again") {
			t.Fatalf("a second Tab changed it to %q", d.text)
		}
	}
	d := &hdcDraft{}
	if g := hdcGhost(d, []string{"Push it"}); g != "Push it" {
		t.Errorf("ghost %q", g)
	}
	if hdcGhost(d, nil) != "" || hdcGhost(&hdcDraft{text: "x"}, []string{"Push it"}) != "" || hdcGhost(&hdcDraft{edit: "m1"}, []string{"Push it"}) != "" {
		t.Error("a ghost without a suggestion, over a draft, or while a sent message is edited")
	}
}
