package app

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestBpgParseCardMetaAndRewriteAssets(t *testing.T) {
	a := &App{client: api.NewClient("http://127.0.0.1:23001")}
	pt := &api.Part{
		Type:       "tool-widgetRenderer",
		ToolCallID: "card_abc_v2",
		State:      "output-available",
		Input:      json.RawMessage(`{"title":"Sugar Frost","description":"New cookie track","html":"<img src=\"./assets/a1b2-track.png\">","cardId":"card_abc","version":2}`),
	}
	in := a.bpgParse("k1", pt)
	if in.title != "Sugar Frost" || in.cardID != "card_abc" || in.version != 2 || in.seamless {
		t.Fatalf("unexpected bpgInput: %+v", in)
	}
	got := a.bpgRewriteCardAssets(in.html, in.cardID)
	want := `<img src="http://127.0.0.1:23001/api/cards/card_abc/assets/a1b2-track.png">`
	if got != want {
		t.Fatalf("rewrote %q, want %q", got, want)
	}
}

func TestBotIMRecognizesWidgetCards(t *testing.T) {
	msg := &api.Message{ID: "m1"}
	msg.Message.Role = "assistant"
	msg.Message.Parts = []api.Part{
		{
			Type:       "tool-widgetRenderer",
			ToolCallID: "card_1_v1",
			State:      "output-available",
			Input:      json.RawMessage(`{"title":"Scene 1","html":"<div>ok</div>","cardId":"card_1","version":1}`),
		},
	}
	if !botIMVisible(msg) {
		t.Fatalf("expected botIMVisible=true for widget-only assistant message")
	}
	if len(botIMWidgets(msg)) != 1 {
		t.Fatalf("expected 1 bot IM widget, got %d", len(botIMWidgets(msg)))
	}
	row := &botIMRow{msg: msg}
	if pct := botIMBodyPct(row); pct != 92 {
		t.Fatalf("botIMBodyPct = %v, want 92", pct)
	}
}

func TestCardSharesOnEventSyncsPublishAndRevoke(t *testing.T) {
	a := &App{}
	a.cardSharesOnEvent(api.Event{
		Type: "card_share_updated",
		Data: json.RawMessage(`{"sourceKey":"card:card_1","slug":"abc12345","revoked":false,"share":{"sourceKey":"card:card_1","slug":"abc12345","shareUrl":"https://share.alma.now/s/abc12345","title":"Scene 1"}}`),
	})
	st := a.cardShares()
	if got := st.shares["card:card_1"]; got == nil || got.ShareURL != "https://share.alma.now/s/abc12345" {
		t.Fatalf("share missing after publish event: %+v", got)
	}
	if len(st.list) != 1 {
		t.Fatalf("list len = %d, want 1", len(st.list))
	}
	a.cardSharesOnEvent(api.Event{
		Type: "card_share_updated",
		Data: json.RawMessage(`{"sourceKey":"card:card_1","slug":"abc12345","revoked":true}`),
	})
	if st.shares["card:card_1"] != nil || len(st.list) != 0 {
		t.Fatalf("share not removed after revoke event: shares=%v list=%v", st.shares, st.list)
	}
}

func TestHdcRewriteLocalAssets(t *testing.T) {
	a := &App{client: api.NewClient("http://127.0.0.1:23001")}
	src := hdcWidgetSrc{pane: "w1:p1", path: "/tmp/demo/card.html"}
	got := a.hdcRewriteLocalAssets(`<img src="./shot.png"><img src="https://cdn.example/x.png">`, src)
	if !strings.Contains(got, "http://127.0.0.1:23001/api/cards/herdr/asset?") || !strings.Contains(got, "shot.png") {
		t.Fatalf("local image not rewritten: %s", got)
	}
	if !strings.Contains(got, "https://cdn.example/x.png") {
		t.Fatalf("remote image modified: %s", got)
	}
}
