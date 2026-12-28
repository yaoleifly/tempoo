package app

import (
	"bytes"
	"fmt"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
)

// TestBotIMComposerMatchesContentWidth verifies that in a bot DM (including
// Alma's default personal chat) and in a bot room, the composer is never
// narrower than the IM bubble stream above it — and aligns edge-to-edge with
// the stream across every Chat Width setting (standard, wide, narrow, full),
// during window resizes, and during sidebar animations.
func TestBotIMComposerMatchesContentWidth(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	a, ts := liveApp()
	t.Cleanup(a.Close)
	a.botsEnsureMaps()
	dmID := ts.id
	a.bots.bots = []api.BotProfile{{
		ID:         "alma",
		Slug:       "alma",
		Name:       "Alma",
		Color:      "#d97757",
		IsDefault:  true,
		Enabled:    true,
		DmThreadID: &dmID,
	}}
	// More than five user/assistant messages so t2TimelineShown(ts) would be
	// true for chatList; Bot IM has no timeline rail and must not steal 52pt
	// from the composer on the right.
	base := time.Date(2026, 12, 28, 7, 30, 0, 0, time.UTC)
	ts.data.Messages = []api.Message{
		botIMMsgAt(t, "u1", "user", base, map[string]any{"type": "text", "text": "第一轮消息"}),
		botIMMsgAt(t, "a1", "assistant", base.Add(10*time.Second), map[string]any{"type": "text", "text": "第一轮回复"}),
		botIMMsgAt(t, "u2", "user", base.Add(20*time.Second), map[string]any{"type": "text", "text": "第二轮消息"}),
		botIMMsgAt(t, "a2", "assistant", base.Add(30*time.Second), map[string]any{"type": "text", "text": "第二轮回复"}),
		botIMMsgAt(t, "u3", "user", base.Add(40*time.Second), map[string]any{"type": "text", "text": "与 blood 相关的词汇有哪些，我想为我设计的新编程语言起个名字"}),
		botIMMsgAt(t, "a3", "assistant", base.Add(50*time.Second), map[string]any{"type": "text", "text": "直接叫 Blood 其实已经有一门代数效应的语言占坑了，换相关词反而更有味道。按气质挑的话，我最推这几批：Ichor、Heme、Serum、Marrow。"}),
		botIMMsgAt(t, "u4", "user", base.Add(60*time.Second), map[string]any{"type": "text", "text": "就用 Ichor 吧，新建个 Workspace 来实现这个编程语言"}),
	}
	a.sidebarShown = true

	tt := ui.NewTester(a.View, 1600, 900)
	tt.SetDark(true)

	pump := func() {
		for range 6 {
			tt.Frame()
			tt.Advance(50 * time.Millisecond)
		}
		tt.Frame()
	}

	// botIMBubblePaddingX matches botIMBubble's Padding(8, 12) + 1pt border.
	const bubblePadX float32 = 12

	checkEdges := func(label string, exact bool) {
		t.Helper()
		form := a.bzS().composer
		if form.W <= 0 {
			t.Fatalf("%s: composer form bounds not recorded", label)
		}
		asst, ok1 := tt.Find("直接叫 Blood 其实已经有一门代数效应的语言占坑了，换相关词反而更有味道。按气质挑的话，我最推这几批：Ichor、Heme、Serum、Marrow。")
		user, ok2 := tt.Find("就用 Ichor 吧，新建个 Workspace 来实现这个编程语言")
		if !ok1 || !ok2 {
			t.Fatalf("%s: bubbles not found (asst=%v user=%v)", label, ok1, ok2)
		}
		// Assistant bubble outer left edge (accounting for 12pt inner padding + 1pt border)
		// and user bubble outer right edge (12pt inner padding, no border).
		contentL := asst.X - bubblePadX - 1
		contentR := user.X + user.W + bubblePadX
		formL := form.X
		formR := form.X + form.W

		// Composer must never be narrower than the bubble content area on either side.
		if formL > contentL+1.5 {
			t.Errorf("%s: composer left %.2f is inset past assistant bubble left %.2f (narrower by %.2fpt)",
				label, formL, contentL, formL-contentL)
		}
		if formR < contentR-1.5 {
			t.Errorf("%s: composer right %.2f is inset short of user bubble right %.2f (narrower by %.2fpt)",
				label, formR, contentR, contentR-formR)
		}
		if exact {
			if math.Abs(float64(formL-contentL)) > 1.5 {
				t.Errorf("%s: composer left %.2f != content left %.2f", label, formL, contentL)
			}
			if math.Abs(float64(formR-contentR)) > 1.5 {
				t.Errorf("%s: composer right %.2f != content right %.2f", label, formR, contentR)
			}
		}
	}

	for _, tc := range []struct {
		winW      int
		chatWidth string
		exact     bool
	}{
		{1600, "standard", true},
		{1600, "wide", true},
		{1600, "narrow", true},
		{1600, "full", true},
		{1150, "standard", true}, // 14" laptop (~884pt main pane)
		{900, "standard", true},  // narrower than 820+39 (~634pt main pane, still >= 560pt)
		{720, "standard", false}, // cramped pane (~454pt main pane): composer keeps room, never narrower
	} {
		a.settingsTree = map[string]any{"ui": map[string]any{"chatWidth": tc.chatWidth}}
		tt.SetSize(tc.winW, 900)
		pump()
		checkEdges(fmt.Sprintf("%s@%d", tc.chatWidth, tc.winW), tc.exact)
		if tc.winW == 1600 && tc.chatWidth == "standard" {
			if shotPath := os.Getenv("ALMA_BOTIM_WIDTH_SHOT"); shotPath != "" {
				var buf bytes.Buffer
				if err := png.Encode(&buf, tt.Image()); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(shotPath, buf.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
	}

	// Sidebar toggle animation: composer and bubbles stay aligned throughout the slide.
	a.settingsTree = map[string]any{"ui": map[string]any{"chatWidth": "standard"}}
	tt.SetSize(1600, 900)
	pump()
	a.sidebarShown = false
	for i := range 12 {
		tt.Frame()
		checkEdges("sidebar-close-frame", true)
		tt.Advance(16 * time.Millisecond)
		_ = i
	}
	pump()
	checkEdges("sidebar-closed-settled", true)
}

// TestBotRoomComposerMatchesContentWidth verifies a multi-bot room's composer
// aligns with the room's avatar-left and user-bubble-right column edges.
func TestBotRoomComposerMatchesContentWidth(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	a, ts := liveApp()
	t.Cleanup(a.Close)
	a.botsEnsureMaps()
	a.bots.rooms = []api.BotRoom{{
		ThreadID: ts.id,
		Title:    "Design Room",
		Mode:     "group",
		Members: []api.BotRoomMember{
			{BotID: "alma", Slug: "alma", Name: "Alma", Color: "#d97757", Role: "member", Enabled: true},
		},
	}}
	base := time.Date(2026, 12, 28, 7, 30, 0, 0, time.UTC)
	ts.data.Messages = []api.Message{
		botMeta(botIMMsgAt(t, "a1", "assistant", base, map[string]any{"type": "text", "text": "Room reply text"}),
			botAuthorMeta("alma", "alma", "Alma", "#d97757")),
		botIMMsgAt(t, "u1", "user", base.Add(10*time.Second), map[string]any{"type": "text", "text": "Room user message"}),
	}
	a.sidebarShown = true
	a.settingsTree = map[string]any{"ui": map[string]any{"chatWidth": "standard"}}
	tt := ui.NewTester(a.View, 1600, 900)
	for range 6 {
		tt.Frame()
		tt.Advance(50 * time.Millisecond)
	}
	tt.Frame()

	form := a.bzS().composer
	user, ok := tt.Find("Room user message")
	if !ok {
		t.Fatal("room user bubble missing")
	}
	contentR := user.X + user.W + 12
	formR := form.X + form.W
	if math.Abs(float64(formR-contentR)) > 1.5 {
		t.Errorf("room composer right %.2f != user bubble right %.2f", formR, contentR)
	}
	// In standard (820pt) on a 1600pt window, composer width matches the 820pt column.
	if math.Abs(float64(form.W-ccwWidths["standard"])) > 1.5 {
		t.Errorf("room composer width %.2f != standard column %.2f", form.W, ccwWidths["standard"])
	}
}
