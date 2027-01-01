package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// botIMPic is a data: URL image and the bytes it carries, so a test can seed
// the image cache the way a fetched picture lands (narrow_layout_test.go).
func botIMPic(t *testing.T) (string, []byte) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 640, 300))
	for y := 0; y < 300; y++ {
		for x := 0; x < 640; x++ {
			img.Set(x, y, color.RGBA{uint8(x / 3), 110, 200, 255})
		}
	}
	var pb bytes.Buffer
	if err := png.Encode(&pb, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(pb.Bytes()), pb.Bytes()
}

// botIMMsg builds a message row: parts as raw JSON, as the server sends them.
func botIMMsgAt(t *testing.T, id, role string, at time.Time, parts ...map[string]any) api.Message {
	t.Helper()
	m := api.Message{ID: id, ThreadID: "th", CreatedAt: at.UTC().Format(time.RFC3339Nano)}
	m.Message.ID, m.Message.Role = id, role
	for _, p := range parts {
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var pt api.Part
		if err := json.Unmarshal(b, &pt); err != nil {
			t.Fatal(err)
		}
		m.Message.Parts = append(m.Message.Parts, pt)
	}
	return m
}

// botAuthorMeta is metadata.botAuthor for a room member.
func botAuthorMeta(botID, slug, name, color string) api.Meta {
	b, _ := json.Marshal(map[string]any{"botId": botID, "slug": slug, "name": name, "color": color})
	return api.Meta{Extra: map[string]json.RawMessage{"botAuthor": b}}
}

// botIMTester renders a room's or a DM's stream with the speaking capsule
// over the composer, in light or dark, as the main pane lays them out. The
// shot's frame is 760x420 at scale 2 (1520x840); a taller one holds every row
// so the assertions can be about all of them.
func botIMTester(t *testing.T, a *App, ts *threadState, dark, banner bool, h int) *ui.Tester {
	t.Helper()
	p := theme.Light()
	if dark {
		p = theme.Dark()
	}
	tt := ui.NewTester(func(c *ui.Context) {
		col := ui.Column(c).Grow(1).Background(p.Background)
		col.Children(func() {
			if banner {
				a.botRoomBanner(c, p, ts)
			}
			a.botIMChat(c, p, ts)
			comp := ui.Column(c).Shrink(0).Padding(0, 9.1, 9.75, 9.75)
			comp.Children(func() {
				a.botTypingBanner(c, p, ts)
				ui.Box(c).Height(62).Radius(16).Background(p.Card).Border(1, p.Border)
			})
		})
	}, 760, h)
	tt.SetScale(2)
	tt.SetDark(dark)
	return tt
}

// botIMPump draws frames until the stream has settled (a list measures its
// rows, an image cache entry lands).
func botIMPump(tt *ui.Tester) {
	for i := 0; i < 8; i++ {
		tt.Frame()
		tt.Advance(100 * time.Millisecond)
	}
	tt.Frame()
}

// botIMShot writes the frame to $ALMA_E2E_SHOTS/name, when it is set.
func botIMShot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("ALMA_E2E_SHOTS")
	if dir == "" {
		return
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, tt.Image()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// botRoomFixture is a three-bot room whose thread holds what a room's turn
// leaves behind: the user's picture, a bot's thinking and tool calls, a
// tool-only message, two bubbles of one group, a ten-minute silence and a
// message the next day.
func botRoomFixture(t *testing.T) (*App, *threadState, string, string) {
	t.Helper()
	a := New()
	a.botsEnsureMaps()
	const thread = "th_room_im"
	a.bots.rooms = []api.BotRoom{{
		ThreadID: thread,
		Title:    "Alma, Designer and Product Manager",
		Mode:     "group",
		Members: []api.BotRoomMember{
			{BotID: "alma", Slug: "alma", Name: "Alma", Color: "#d97757", Role: "member", Enabled: true},
			{BotID: "designer", Slug: "designer", Name: "Designer", Color: "#c084fc", Role: "member", Enabled: true},
			{BotID: "product-manager", Slug: "product-manager", Name: "Product Manager", Color: "#60a5fa", Role: "member", Enabled: true},
		},
	}}
	// The three think at once, Designer the longest.
	a.bots.rooms[0].Runtime.ThinkingBotIDs = []string{"designer", "alma", "product-manager"}
	a.generating[thread] = true
	a.bots.speaking[thread] = &api.BotAuthorMeta{BotID: "designer", Slug: "designer", Name: "Designer", Color: ptr("#c084fc")}
	ux50Since[thread] = time.Now().Add(-95 * time.Second)
	t.Cleanup(func() {
		delete(ux50Since, thread)
		delete(a.generating, thread)
		a.Close()
	})

	url, data := botIMPic(t)
	src, err := ui.DecodeImage(data)
	if err != nil {
		t.Fatal(err)
	}
	a.msgState().media.pics = map[string]*cvTeamPic{url: {src: src, data: data}}

	base := time.Date(2026, 12, 20, 15, 41, 0, 0, time.UTC)
	ts := a.state(thread)
	ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: thread, Title: "Room"}}
	ts.data.Messages = []api.Message{
		botIMMsgAt(t, "u1", "user", base,
			map[string]any{"type": "text", "text": "看看这张图"},
			map[string]any{"type": "file", "mediaType": "image/png", "url": url, "filename": "shot.png"}),
		botMeta(botIMMsgAt(t, "b1", "assistant", base.Add(10*time.Second),
			map[string]any{"type": "reasoning", "text": "WIDTH_THE_USER_WANTS"},
			map[string]any{"type": "tool-Bash", "toolCallId": "t1", "state": "output-available",
				"input": map[string]any{"command": "TOOL_COMMAND_TEXT"}, "output": "TOOL_OUTPUT_TEXT"},
			map[string]any{"type": "text", "text": "@Alma 这张图是不是太宽"}), botAuthorMeta("designer", "designer", "Designer", "#c084fc")),
		botMeta(botIMMsgAt(t, "b2", "assistant", base.Add(25*time.Second),
			map[string]any{"type": "step-start"},
			map[string]any{"type": "reasoning", "text": "TOOL_ONLY_THOUGHT"},
			map[string]any{"type": "tool-Read", "toolCallId": "t2", "state": "output-available",
				"input": map[string]any{"file_path": "TOOL_ONLY_PATH"}, "output": "TOOL_ONLY_OUTPUT"},
		), botAuthorMeta("alma", "alma", "Alma", "#d97757")),
		botMeta(botIMMsgAt(t, "b3", "assistant", base.Add(40*time.Second),
			map[string]any{"type": "text", "text": "我贴一下细节"}), botAuthorMeta("designer", "designer", "Designer", "#c084fc")),
		botMeta(botIMMsgAt(t, "b4", "assistant", base.Add(12*time.Minute),
			map[string]any{"type": "text", "text": "我来补一版"}), botAuthorMeta("alma", "alma", "Alma", "#d97757")),
		botIMMsgAt(t, "u2", "user", base.Add(13*time.Minute),
			map[string]any{"type": "text", "text": "收到，辛苦"},
			map[string]any{"type": "file", "mediaType": "application/pdf", "url": "data:application/pdf;base64,JVBERi0=", "filename": "report.pdf"}),
		botMeta(botIMMsgAt(t, "b5", "assistant", base.Add(26*time.Hour),
			map[string]any{"type": "text", "text": "已经改好了"}), botAuthorMeta("alma", "alma", "Alma", "#d97757")),
	}
	return a, ts, url, thread
}

// botMeta sets a message's metadata.
func botMeta(m api.Message, meta api.Meta) api.Message {
	m.Metadata = meta
	return m
}

func ptr[T any](v T) *T { return &v }

// TestBotRoomIMStream: a bot room reads as a chat of bubbles — no reasoning,
// no tool cards, no step list, no activity bar, no per-message time — with a
// centered separator only where the conversation paused, and the speaking
// capsule as the frame's only timer. ALMA_E2E_SHOTS keeps light and dark.
func TestBotRoomIMStream(t *testing.T) {
	clock := regexp.MustCompile(`^\d+:\d\d$`)
	base := time.Date(2026, 12, 20, 15, 41, 0, 0, time.UTC)
	wantSep := czTimeHM(base.Add(12 * time.Minute).Local())
	daySep := czTimeHM(base.Add(26 * time.Hour).Local())
	for _, dark := range []bool{false, true} {
		// The shot is the pane at 1520x840; the assertions are made on a
		// frame tall enough to build every row.
		shot, shotTS, _, _ := botRoomFixture(t)
		st := botIMTester(t, shot, shotTS, dark, true, 420)
		botIMPump(st)
		botIMShot(t, st, map[bool]string{false: "room-im-light.png", true: "room-im-dark.png"}[dark])

		a, ts, _, _ := botRoomFixture(t)
		tt := botIMTester(t, a, ts, dark, false, 760)
		botIMPump(tt)

		texts := tt.Texts()
		joined := strings.Join(texts, "\n")
		// The capsule: everyone thinking, as a group chat says who is
		// typing, and the turn's clock, once.
		if want := i18n.T("bots.thinkingMore", "", "a", "Designer", "n", 2); !tt.HasText(want) {
			t.Errorf("dark=%v: capsule missing %q: %q", dark, want, texts)
		}
		if n := tt.FindAll("+2"); len(n) != 0 {
			t.Errorf("dark=%v: a +N queue button is back: %q", dark, texts)
		}
		clocks := 0
		for _, s := range texts {
			if clock.MatchString(s) {
				clocks++
			}
		}
		if clocks != 1 {
			t.Errorf("dark=%v: %d timers on screen, want 1 (%q)", dark, clocks, texts)
		}
		// Nothing of a turn's machinery shows.
		for _, bad := range []string{"WIDTH_THE_USER_WANTS", "TOOL_COMMAND_TEXT", "TOOL_OUTPUT_TEXT",
			"TOOL_ONLY_THOUGHT", "TOOL_ONLY_PATH", "TOOL_ONLY_OUTPUT", "Thought", "Thinking...", "Bash", "Read"} {
			// The bubbles' hover toolbar (bots_im_actions.go) has a Read
			// aloud; a Read tool card would show "Read" on its own.
			if strings.Contains(strings.ReplaceAll(joined, i18n.T("chat.messageMenu.readAloud", "Read aloud"), ""), bad) {
				t.Errorf("dark=%v: %q reached the stream: %q", dark, bad, texts)
			}
		}
		// The messages themselves show, mentions inline in their bubble.
		for _, want := range []string{"看看这张图", "@Alma 这张图是不是太宽", "我贴一下细节", "我来补一版", "收到，辛苦", "已经改好了", "report.pdf"} {
			if !tt.HasText(want) {
				t.Errorf("dark=%v: message %q missing: %q", dark, want, texts)
			}
		}
		// One separator: the twelve-minute pause, and one for the new day.
		seps := 0
		for _, s := range texts {
			if s == wantSep {
				seps++
			}
		}
		if seps != 1 {
			t.Errorf("dark=%v: %d separators for the %s pause, want 1 (%q)", dark, seps, wantSep, texts)
		}
		if !tt.HasText(daySep) {
			t.Errorf("dark=%v: no separator for the new day (%q): %q", dark, daySep, texts)
		}
		// Avatar and name on a group's head only: Designer's two bubbles 30
		// seconds apart share one.
		if n := len(tt.FindAll("Designer")); n != 1 {
			t.Errorf("dark=%v: %d Designer name rows, want 1 (a group shows it once)", dark, n)
		}
		if n := len(tt.FindAll("Alma")); n != 2 {
			t.Errorf("dark=%v: %d Alma name rows, want 2 (one per group): %q", dark, n, texts)
		}
		// The image is in a bubble, inside the list, no wider than the bubble.
		imgs := tt.FindAll("Image")
		if len(imgs) != 1 {
			t.Errorf("dark=%v: %d images, want 1", dark, len(imgs))
		} else if w := imgs[0].W / 2; w > 760*botIMMaxPct/100 {
			t.Errorf("dark=%v: image %.0f wide, past the bubble's %d%%", dark, w, botIMMaxPct)
		}
	}
}

func TestBotDMRoutineChips(t *testing.T) {
	at := time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC)
	msg := func(id, role, text, personal string) api.Message {
		t.Helper()
		m := botIMMsgAt(t, id, role, at, map[string]any{"type": "text", "text": text})
		m.Metadata = api.Meta{Extra: map[string]json.RawMessage{"personal": json.RawMessage(personal)}}
		return m
	}
	a, ts := botIMDMFixture(t,
		msg("u1", "user", "Check the forecast and trail conditions every morning.",
			`{"type":"routine","title":"Request","threadId":"th_request"}`),
		msg("b1", "assistant", "Sunny this morning with a light breeze.",
			`{"type":"routine","title":"Morning forecast","jobId":"j1","threadId":"th_forecast"}`),
		msg("b2", "assistant", "I couldn't finish “Trail conditions”: the request timed out.",
			`{"type":"message","kind":"routine","status":"failed","title":"Trail conditions","runId":"r2","jobId":"j2","threadId":"th_trail"}`),
	)
	tt := botIMTester(t, a, ts, false, false, 310)
	a.generating[ts.id] = true
	botIMPump(tt)
	if !tt.HasText("Cron: Morning forecast") || tt.HasText("Cron: Trail conditions") || tt.HasText("Cron: Request") {
		t.Errorf("only the earlier reply should have a chip while streaming: %q", tt.Texts())
	}

	delete(a.generating, ts.id)
	botIMPump(tt)
	botIMShot(t, tt, "bot-dm-routine-chips.png")
	if tt.HasText("Cron: Request") {
		t.Error("the user's bubble has a run chip")
	}
	if err := tt.Click("Cron: Trail conditions"); err != nil {
		t.Fatal(err)
	}
	botIMPump(tt)
	if got := a.cvRoute(); got != "th_trail" {
		t.Errorf("opened %q, want th_trail", got)
	}
}

// TestBotDMIMStream: a bot DM is the same stream without avatars or names —
// the thread already says who is talking — and the capsule still speaks.
func TestBotDMIMStream(t *testing.T) {
	clock := regexp.MustCompile(`^\d+:\d\d$`)
	dm := "th_bot_dm_im"
	for _, dark := range []bool{false, true} {
		a := New()
		a.botsEnsureMaps()
		a.bots.bots = []api.BotProfile{{ID: "designer", Slug: "designer", Name: "Designer", Color: "#c084fc",
			DmThreadID: &dm, Enabled: true}}
		a.generating[dm] = true
		a.bots.speaking[dm] = &api.BotAuthorMeta{BotID: "designer", Slug: "designer", Name: "Designer", Color: ptr("#c084fc")}
		ux50Since[dm] = time.Now().Add(-12 * time.Second)
		t.Cleanup(func() {
			delete(ux50Since, dm)
			delete(a.generating, dm)
			a.Close()
		})
		base := time.Date(2026, 12, 20, 15, 41, 0, 0, time.Local)
		ts := a.state(dm)
		ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: dm, Title: "Designer"}}
		ts.data.Messages = []api.Message{
			botIMMsgAt(t, "u1", "user", base, map[string]any{"type": "text", "text": "在吗"}),
			// A DM reply carries no botAuthor: the thread's bot wrote it.
			botIMMsgAt(t, "b1", "assistant", base.Add(4*time.Second),
				map[string]any{"type": "reasoning", "text": "DM_THOUGHT_TEXT"},
				map[string]any{"type": "tool-Bash", "toolCallId": "t1", "state": "output-available",
					"input": map[string]any{"command": "DM_TOOL_TEXT"}, "output": "DM_TOOL_OUTPUT"},
				map[string]any{"type": "text", "text": "在的，说吧"}),
			botIMMsgAt(t, "b2", "assistant", base.Add(90*time.Second), map[string]any{"type": "text", "text": "随时都行"}),
			botIMMsgAt(t, "u2", "user", base.Add(20*time.Minute), map[string]any{"type": "text", "text": "好"}),
		}
		tt := botIMTester(t, a, ts, dark, false, 420)
		botIMPump(tt)
		botIMShot(t, tt, map[bool]string{false: "bot-dm-light.png", true: "bot-dm-dark.png"}[dark])

		texts := tt.Texts()
		joined := strings.Join(texts, "\n")
		for _, want := range []string{"在吗", "在的，说吧", "随时都行", "好"} {
			if !tt.HasText(want) {
				t.Errorf("dark=%v: message %q missing: %q", dark, want, texts)
			}
		}
		for _, bad := range []string{"DM_THOUGHT_TEXT", "DM_TOOL_TEXT", "DM_TOOL_OUTPUT", "Thought", "Thinking...", "Bash"} {
			if strings.Contains(joined, bad) {
				t.Errorf("dark=%v: %q reached the DM stream: %q", dark, bad, texts)
			}
		}
		// No name row in a DM — the only place the name shows is the capsule.
		if n := len(tt.FindAll("Designer")); n != 0 {
			t.Errorf("dark=%v: %d Designer name rows in a DM, want 0", dark, n)
		}
		if want := i18n.T("bots.thinking", "", "name", "Designer"); !tt.HasText(want) {
			t.Errorf("dark=%v: capsule missing %q: %q", dark, want, texts)
		}
		clocks := 0
		for _, s := range texts {
			if clock.MatchString(s) {
				clocks++
			}
		}
		if clocks != 1 {
			t.Errorf("dark=%v: %d timers on screen, want 1 (%q)", dark, clocks, texts)
		}
		// The same-day pause draws one separator, and no bubble does.
		if n := len(tt.FindAll(czTimeHM(base.Add(20 * time.Minute)))); n != 1 {
			t.Errorf("dark=%v: %d separators for the pause, want 1 (%q)", dark, n, texts)
		}
	}
}

// TestBotCapsuleNamesEveryThinker: a room whose members think at once names
// them all in one capsule with one timer, and has no queue to cycle.
func TestBotCapsuleNamesEveryThinker(t *testing.T) {
	a, ts, _, _ := botRoomFixture(t)
	tt := botIMTester(t, a, ts, false, false, 420)
	botIMPump(tt)

	// Three members think at once: the capsule names the longest one and
	// counts the rest, the way a group chat says who is typing.
	if want := i18n.T("bots.thinkingMore", "", "a", "Designer", "n", 2); !tt.HasText(want) {
		t.Fatalf("capsule does not name the thinkers %q: %q", want, tt.Texts())
	}
	// Nobody waits behind anybody, so there is nothing to cycle through.
	if tt.HasText("+2") {
		t.Fatalf("capsule still carries a +N: %q", tt.Texts())
	}
	// One timer in the capsule, none on the chips (no room banner here).
	clock := regexp.MustCompile(`^\d+:\d\d$`)
	clocks := 0
	for _, s := range tt.Texts() {
		if clock.MatchString(s) {
			clocks++
		}
	}
	if clocks != 1 {
		t.Errorf("%d timers on screen, want 1 (%q)", clocks, tt.Texts())
	}
}

// TestBotIMThreadKind: the IM stream takes bot rooms and bot DMs, and leaves
// every other thread on the chat list.
func TestBotIMThreadKind(t *testing.T) {
	a, ts, _, thread := botRoomFixture(t)
	dm := "th_bot_dm_kind"
	a.bots.bots = []api.BotProfile{{ID: "designer", Slug: "designer", Name: "Designer", DmThreadID: &dm, Enabled: true}}
	cases := []struct {
		id   string
		want bool
	}{
		{thread, true},
		{dm, true},
		{ts.id + "-other", false},
		{"", false},
	}
	for _, c := range cases {
		if got := a.botIMThread(c.id); got != c.want {
			t.Errorf("botIMThread(%q) = %v, want %v", c.id, got, c.want)
		}
	}
}

// TestBotIMRows: the stream's rows — which messages draw, how they group, and
// where the time separators fall.
func TestBotIMRows(t *testing.T) {
	a, ts, _, _ := botRoomFixture(t)
	rows := a.botIMRows(ts, ts.data.Messages)
	// Seven messages, but the tool-only one draws no row.
	if len(rows) != 6 {
		t.Fatalf("%d rows, want 6: %+v", len(rows), rows)
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.msg.ID
	}
	wantIDs := []string{"u1", "b1", "b3", "b4", "u2", "b5"}
	for i := range wantIDs {
		if ids[i] != wantIDs[i] {
			t.Fatalf("rows %v, want %v", ids, wantIDs)
		}
	}
	// u1..b4: u1 opens the stream (no separator, no air above).
	if rows[0].gap != 0 || rows[0].sep != "" || !rows[0].head || !rows[0].tail {
		t.Errorf("u1 row: %+v", rows[0])
	}
	// b1 and b3 are Designer's, 30 seconds apart: one group, 4px inside.
	if !rows[1].head || rows[1].tail || rows[2].head || !rows[2].tail {
		t.Errorf("Designer's group: %+v %+v", rows[1], rows[2])
	}
	if rows[2].gap != botIMInsideGap {
		t.Errorf("inside a group: gap %.0f, want %d", rows[2].gap, botIMInsideGap)
	}
	// b4 comes 11 minutes after b3: a new group, 16px above, and the pause's
	// separator.
	if !rows[3].head || rows[3].gap != botIMGroupGap || rows[3].sep == "" {
		t.Errorf("after the pause: %+v", rows[3])
	}
	// u2 is a minute later and another sender: a new group, no separator.
	if !rows[4].head || rows[4].gap != botIMGroupGap || rows[4].sep != "" {
		t.Errorf("u2: %+v", rows[4])
	}
	// b5 is the next day: a separator of its own.
	if rows[5].sep == "" {
		t.Errorf("the next day drew no separator: %+v", rows[5])
	}
	if rows[5].sep == rows[3].sep {
		t.Errorf("both separators read %q", rows[5].sep)
	}
}

func TestBotIMDMDaySeparator(t *testing.T) {
	midnight := time.Date(2027, 1, 1, 0, 0, 0, 0, time.Local)
	nextDay := midnight.AddDate(0, 0, 1)
	reply := func(id string, at time.Time) api.Message {
		return botIMMsgAt(t, id, "assistant", at, map[string]any{"type": "text", "text": id})
	}
	a, ts := botIMDMFixture(t,
		reply("before", midnight.Add(-time.Minute)),
		reply("midnight", midnight),
		reply("after", midnight.Add(time.Minute)),
		reply("tomorrow", nextDay),
	)
	rows := a.botIMRows(ts, ts.data.Messages)
	if len(rows) != 4 {
		t.Fatalf("%d rows, want 4", len(rows))
	}
	for i, want := range []string{"", czDayHM(midnight, true), "", czDayHM(nextDay, true)} {
		if rows[i].sep != want {
			t.Errorf("row %d separator = %q, want %q", i, rows[i].sep, want)
		}
	}
	if !rows[0].tail || !rows[1].head || rows[1].gap != botIMGroupGap || rows[1].tail || rows[2].head {
		t.Errorf("only midnight should split the three replies a minute apart: %+v", rows[:3])
	}
}

// TestBotIMMarkdownAndSilence: a member's reply written in Markdown renders
// as Markdown in its bubble — a table as a table, code and links without
// their marks — and a member that answered "(no output)" draws no row, as
// the chat list hides it. Before, a Researcher's table showed as '| a | b |'
// runs and a Designer's bubble read "(no output)" (Discord: xssuper).
func TestBotIMMarkdownAndSilence(t *testing.T) {
	for _, dark := range []bool{false, true} {
		a, ts, _, _ := botRoomFixture(t)
		at := time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC)
		ts.data.Messages = append(ts.data.Messages,
			botMeta(botIMMsgAt(t, "s1", "assistant", at,
				map[string]any{"type": "text", "text": "(no output)"}), botAuthorMeta("designer", "designer", "Designer", "#c084fc")),
			botMeta(botIMMsgAt(t, "m1", "assistant", at.Add(time.Second),
				map[string]any{"type": "text", "text": "查了下 [官方 scope](https://example.com/scopes)，要 `vehicle_cmds`：\n\n| Scope | 作用 |\n|---|---|\n| openid | 登录 |\n| vehicle_cmds | 控车 |"}),
				botAuthorMeta("researcher", "researcher", "Researcher", "#60a5fa")),
		)
		rows := a.botIMRows(ts, ts.data.Messages)
		for _, r := range rows {
			if r.msg.ID == "s1" {
				t.Fatal("the (no output) reply drew a row")
			}
		}
		tt := botIMTester(t, a, ts, dark, false, 1400)
		botIMPump(tt)
		joined := strings.Join(tt.Texts(), "\n")
		if strings.Contains(joined, "no output") {
			t.Errorf("dark=%v: (no output) shows: %q", dark, joined)
		}
		for _, bad := range []string{"| Scope", "|---", "`vehicle_cmds`", "](https://"} {
			if strings.Contains(joined, bad) {
				t.Errorf("dark=%v: raw Markdown %q shows: %q", dark, bad, joined)
			}
		}
		for _, want := range []string{"Scope", "作用", "openid", "控车", "vehicle_cmds", "官方 scope"} {
			if !strings.Contains(joined, want) {
				t.Errorf("dark=%v: %q missing: %q", dark, want, joined)
			}
		}
		// Plain words with a mention keep the inline accent path.
		if !tt.HasText("@Alma 这张图是不是太宽") {
			t.Errorf("dark=%v: the mention bubble changed: %q", dark, joined)
		}
	}
}

// botIMStockReply is the bot DM reply @MindfulReturn's screenshot showed as
// typed: bold runs against CJK punctuation, a pipe table, two lists under
// bold labels, and a model's stray "</p>" on a line of its own at the end.
const botIMStockReply = "哥，**10:29 实时**数据（盘中，非收盘）：\n\n" +
	"| 股票 | 数量 | 成本价 | 现价 | 今日涨跌 | 市值 | 浮动盈亏 | 今日市值变动 |\n" +
	"|---|---|---|---|---|---|---|---|\n" +
	"| 300395 菲利华 | 2,200 | 66.32 | 65.48 | -0.67% | 144,056 | **-1,848（-1.27%）** | -968 |\n" +
	"| 603986 兆易创新 | 700 | 229.35 | 222.74 | -1.32% | 155,918 | **-4,627（-2.88%）** | -2,093 |\n" +
	"| 688008 澜起科技 | 1,100 | 151.05 | 146.48 | -0.62% | 161,128 | **-5,027（-3.03%）** | -1,012 |\n\n" +
	"**汇总**\n" +
	"- 持仓市值 **461,102**，成本 **472,604**，浮动亏损 **-11,502（-2.43%）**\n" +
	"- 现金 **388,945.61**，净值 **850,047.61**\n" +
	"- 相对本金 100 万：**-14.99%**，距 110 万目标 **249,952.39**\n\n" +
	"**今早两笔卖出的实际盈亏**（已实现，含手续费）：\n" +
	"- 盐湖股份 6700 股 23.81 买 → 23.82 卖：**-124.47**（基本平进平出，手续费吃掉）\n" +
	"- 合计已实现 **-5,057.28**\n\n" +
	"**看盘一句**：三只芯片/材料票全在阴跌，留着子弹等 10:32 的确认轮看会不会换到更强的票。\n\n" +
	"</p>"

// TestBotDMMarkdownReply: a bot DM's reply in Markdown renders as the chat
// list renders it — bold without its asterisks, the table as a table, the
// lists as lists — and the stray "</p>" a model closed it with is HTML that
// draws nothing, as in any other chat. Before, the IM bubble drew all of it
// as typed (X: @MindfulReturn). ALMA_E2E_SHOTS keeps bot-dm-markdown-*.png.
func TestBotDMMarkdownReply(t *testing.T) {
	if !botIMMarkdownRe.MatchString("好的，明天见\n\n</p>") {
		t.Error("a reply whose only markup is a stray </p> reads as plain text")
	}
	if botIMMarkdownRe.MatchString("@Alma 这张图是不是太宽 a<b 1 < 2 > 0") {
		t.Error("plain words with a mention and comparisons read as Markdown")
	}
	dm := "th_bot_dm_md"
	for _, dark := range []bool{false, true} {
		a := New()
		a.botsEnsureMaps()
		a.bots.bots = []api.BotProfile{{ID: "trader", Slug: "trader", Name: "盯盘", Color: "#60a5fa",
			DmThreadID: &dm, Enabled: true}}
		t.Cleanup(a.Close)
		base := time.Date(2026, 12, 22, 10, 29, 0, 0, time.UTC)
		ts := a.state(dm)
		ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: dm, Title: "盯盘"}}
		ts.data.Messages = []api.Message{
			botIMMsgAt(t, "u1", "user", base, map[string]any{"type": "text", "text": "现在怎么样"}),
			// A DM reply carries no botAuthor: the thread's bot wrote it.
			botIMMsgAt(t, "b1", "assistant", base.Add(20*time.Second), map[string]any{"type": "text", "text": botIMStockReply}),
		}
		tt := botIMTester(t, a, ts, dark, false, 1100)
		botIMPump(tt)
		botIMShot(t, tt, map[bool]string{false: "bot-dm-markdown-light.png", true: "bot-dm-markdown-dark.png"}[dark])

		texts := tt.Texts()
		joined := strings.Join(texts, "\n")
		for _, bad := range []string{"**", "| 股票", "|---", "</p>", "<p", "- 持仓", "- 现金"} {
			if strings.Contains(joined, bad) {
				t.Errorf("dark=%v: raw Markdown %q shows: %q", dark, bad, texts)
			}
		}
		// Table cells are texts of their own; bold and list text keep their words.
		for _, want := range []string{"股票", "今日市值变动", "300395 菲利华", "-1,848（-1.27%）", "汇总", "持仓市值", "461,102", "看盘一句", "现在怎么样"} {
			if !strings.Contains(joined, want) {
				t.Errorf("dark=%v: %q missing: %q", dark, want, texts)
			}
		}
		if !tt.HasText("股票") || !tt.HasText("688008 澜起科技") {
			t.Errorf("dark=%v: the table's cells are not cells of their own: %q", dark, texts)
		}
		// The whole table fits its bubble: a sideways wheel over it moves
		// nothing. Before, the bubble stopped at 72%, the table scrolled
		// inside it and its last column showed cut to "-96".
		head, ok := tt.Find("股票")
		if !ok {
			t.Fatalf("dark=%v: the table's header is not drawn", dark)
		}
		for _, dx := range []float32{240, -240} {
			tt.Wheel(head.X+head.W/2, head.Y+head.H/2, dx, 0)
			botIMPump(tt)
			if r, ok := tt.Find("股票"); !ok || r.X != head.X {
				t.Errorf("dark=%v: the table scrolls sideways in its bubble (%v → %v): its columns are cut", dark, head, r)
				break
			}
		}
	}
}

// TestBotDMSeveralTexts: a reply with tools between its Markdown texts draws
// each text with a state of its own. They had one key, which a Tester panics
// on, and in the app the second took the first's hover and selection.
func TestBotDMSeveralTexts(t *testing.T) {
	dm := "th_bot_dm_texts"
	a := New()
	a.botsEnsureMaps()
	a.bots.bots = []api.BotProfile{{ID: "trader", Slug: "trader", Name: "盯盘", Color: "#60a5fa", DmThreadID: &dm, Enabled: true}}
	t.Cleanup(a.Close)
	base := time.Date(2026, 12, 22, 10, 29, 0, 0, time.UTC)
	ts := a.state(dm)
	ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: dm, Title: "盯盘"}}
	ts.data.Messages = []api.Message{
		botIMMsgAt(t, "u1", "user", base, map[string]any{"type": "text", "text": "现在怎么样"}),
		botIMMsgAt(t, "b1", "assistant", base.Add(20*time.Second),
			map[string]any{"type": "text", "text": "**开头**\n\n第一段\n\n第二段"},
			map[string]any{"type": "tool-Bash", "toolCallId": "t1", "state": "output-available", "input": map[string]any{"command": "ls"}, "output": "ok"},
			map[string]any{"type": "text", "text": "第三段\n\n**结尾**"}),
	}
	tt := botIMTester(t, a, ts, false, false, 700)
	botIMPump(tt)
	var y [3]float32
	for i, want := range []string{"第一段", "第二段", "第三段"} {
		r, ok := tt.Find(want)
		if !ok {
			t.Fatalf("%q missing: %q", want, tt.Texts())
		}
		y[i] = r.Y
	}
	// Two texts of one bubble stand as far apart as two paragraphs of one.
	if in, between := y[1]-y[0], y[2]-y[1]; between < in-1 || between > in+1 {
		t.Errorf("paragraphs are %.1f apart, texts %.1f", in, between)
	}
}

// TestBotDMApprovalCard: a bot's tool that waits for permission shows its
// card under the DM's stream, though the stream draws no tool rows, and the
// card's answers work there (Discord: ekozhan).
func TestBotDMApprovalCard(t *testing.T) {
	dm := "th_bot_dm_appr"
	a := New()
	a.botsEnsureMaps()
	a.bots.bots = []api.BotProfile{{ID: "designer", Slug: "designer", Name: "Designer", Color: "#c084fc",
		DmThreadID: &dm, Enabled: true}}
	t.Cleanup(a.Close)
	base := time.Date(2026, 12, 22, 14, 26, 0, 0, time.UTC)
	ts := a.state(dm)
	ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: dm, Title: "Designer"}}
	ts.data.Messages = []api.Message{
		botIMMsgAt(t, "u1", "user", base, map[string]any{"type": "text", "text": "看下桌面"}),
		botIMMsgAt(t, "b1", "assistant", base.Add(3*time.Second),
			map[string]any{"type": "tool-Bash", "toolCallId": "tc-dm", "state": "approval-requested",
				"input": map[string]any{"command": "ls ~/Desktop"}}),
	}
	s := a.msgPending()
	s.approvals = []api.ApprovalRequest{
		{RequestID: "req-dm", ThreadID: dm, Metadata: map[string]any{"toolCallId": "tc-dm"}},
		{RequestID: "req-other", ThreadID: "another", Metadata: map[string]any{"toolCallId": "tc-x"}},
	}
	tt := botIMTester(t, a, ts, false, false, 620)
	botIMPump(tt)
	botIMShot(t, tt, "bot-dm-approval.png")
	deny := "Tool permission required"
	if n := len(tt.FindAll(deny)); n != 1 {
		t.Fatalf("%d approval cards in the DM, want 1: %q", n, tt.Texts())
	}
	s.approvals = nil
	botIMPump(tt)
	if tt.HasText(deny) {
		t.Fatalf("an answered approval keeps its card: %q", tt.Texts())
	}
}

// TestBotDMVoiceCapsule: a bot's reply read aloud, and a voice note it sent
// with no text at all, show their capsules in the DM's bubbles (Discord:
// October).
func TestBotDMVoiceCapsule(t *testing.T) {
	dm := "th_bot_dm_voice"
	a := New()
	a.botsEnsureMaps()
	a.bots.bots = []api.BotProfile{{ID: "designer", Slug: "designer", Name: "Designer", Color: "#c084fc",
		DmThreadID: &dm, Enabled: true}}
	t.Cleanup(a.Close)
	base := time.Date(2026, 12, 22, 2, 25, 0, 0, time.UTC)
	ts := a.state(dm)
	ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: dm, Title: "Designer"}}
	ts.data.Messages = []api.Message{
		botIMMsgAt(t, "u1", "user", base, map[string]any{"type": "text", "text": "发个语音"}),
		vcWithVoice(botIMMsgAt(t, "b1", "assistant", base.Add(4*time.Second),
			map[string]any{"type": "text", "text": "好的，听这个"}), "/api/gallery/cache/attachment-b1.m4a", 4000),
		vcWithVoice(botIMMsgAt(t, "b2", "assistant", base.Add(9*time.Second)), "/api/gallery/cache/attachment-b2.m4a", 7000),
	}
	tt := botIMTester(t, a, ts, false, false, 520)
	botIMPump(tt)
	botIMShot(t, tt, "bot-dm-voice.png")
	if !tt.HasText("好的，听这个") {
		t.Fatalf("the reply's text is missing: %q", tt.Texts())
	}
	if n := len(tt.FindAll("Play")); n != 2 {
		t.Fatalf("%d voice capsules in the DM, want 2 (a voice-only note is a row too): %q", n, tt.Texts())
	}
	for _, d := range []string{"0:04", "0:07"} {
		if !tt.HasText(d) {
			t.Errorf("capsule %s missing: %q", d, tt.Texts())
		}
	}
}

// TestBotIMHidesMachineRows: what the chat list hides draws no bubble in the
// stream either — Alma's reminder to keep a promise (a personalNudge user
// message, which showed as "[System: Your last message told the user you
// would do something…" in the user's bubble: Discord: junjie), a
// compaction's summary and indicator, a system notice.
func TestBotIMHidesMachineRows(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	text := func(s string) map[string]any { return map[string]any{"type": "text", "text": s, "state": "done"} }
	flag := func(k string) api.Meta {
		return api.Meta{Extra: map[string]json.RawMessage{k: json.RawMessage("true")}}
	}
	nudge := botIMMsgAt(t, "n", "user", at, text("[System: Your last message told the user you would do something. Do it now…]"))
	nudge.Metadata = flag("personalNudge")
	sum := botIMMsgAt(t, "s", "user", at, text("Summary of the conversation so far"))
	sum.Metadata = flag("isCompactionSummary")
	ind := botIMMsgAt(t, "i", "assistant", at, text("---\n**Context Compacted**"))
	ind.Metadata = flag("isCompactionIndicator")
	sys := botIMMsgAt(t, "y", "system", at, text("a notice"))
	// Startup recovery's envelope drew as the user's bubble in a bot DM
	// (yetone, 12-22): the marked row, and an old one known by its text.
	rec := botIMMsgAt(t, "r", "user", at, text(recoveryEnvelope))
	rec.Metadata = api.Meta{Extra: map[string]json.RawMessage{"source": json.RawMessage(`"recovery"`), "isRecoveryInjected": json.RawMessage("true")}}
	old := botIMMsgAt(t, "o", "user", at, text("[System: The app was restarted mid-task. 1 interrupted subagent(s) were resumed]"))
	for _, m := range []api.Message{nudge, sum, ind, sys, rec, old} {
		if botIMVisible(&m) {
			t.Errorf("%s (%s) draws a bubble", m.ID, m.Message.Parts[0].Text)
		}
	}
	if u := botIMMsgAt(t, "u", "user", at, text("hi")); !botIMVisible(&u) {
		t.Error("the user's own message draws no bubble")
	}
	if q := botIMMsgAt(t, "q", "user", at, text("why did I see [System: The app was restarted mid-task")); !botIMVisible(&q) {
		t.Error("the user quoting the envelope draws no bubble")
	}
}

// TestBotIMFileOpens: a file in a bubble opens as the chat list's file card
// does — a gallery file previews on a click (its tooltip says so), a data:
// file has the Download button. Before, the chip did nothing (Discord: fan).
func TestBotIMFileOpens(t *testing.T) {
	a, ts, _, _ := botRoomFixture(t)
	t.Cleanup(a.Close)
	ts.data.Messages = append(ts.data.Messages, botMeta(botIMMsgAt(t, "b6", "assistant", time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC),
		map[string]any{"type": "text", "text": "文件在这"},
		map[string]any{"type": "file", "mediaType": "application/pdf", "url": "/api/gallery/cache/attachment-brief.pdf", "filename": "brief.pdf"}),
		botAuthorMeta("alma", "alma", "Alma", "#d97757")))
	tt := botIMTester(t, a, ts, false, false, 900)
	botIMPump(tt)
	if _, ok := tt.Find("Download file"); !ok {
		t.Error("the data: file has no Download button")
	}
	r, ok := tt.Find("brief.pdf")
	if !ok {
		t.Fatal("the gallery file draws no chip")
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	for i := 0; i < 12; i++ {
		tt.Advance(100 * time.Millisecond)
	}
	if _, ok := tt.Find("Preview in sidebar"); !ok {
		t.Error("hovering the gallery file shows no Preview in sidebar: the chip is not a button")
	}
}

// botIMBubbleWidth is the width, in device pixels, of the bubble around the
// text r (in points, at scale k): the run of non-canvas pixels on r's middle
// line.
func botIMBubbleWidth(img *image.RGBA, r ui.Rect, k float32, bg color.RGBA) int {
	y := int((r.Y + r.H/2) * k)
	at := func(x int) color.RGBA { return img.RGBAAt(x, y) }
	l := int(r.X*k) - 1
	for l > 0 && at(l) != bg {
		l--
	}
	rt := int((r.X+r.W)*k) + 1
	for rt < img.Bounds().Dx()-1 && at(rt) != bg {
		rt++
	}
	return rt - l - 1
}

// TestBotRoomIMBubbleWidth: one-character replies get bubbles of one width,
// whoever sent them and whether or not the bubble heads its group. A group's
// first bubble used to stretch to the sender's name, so "了" from Product
// Manager sat in a bubble far wider than "笑" from aaa (yetone, 2026-12-22).
func TestBotRoomIMBubbleWidth(t *testing.T) {
	for _, dark := range []bool{false, true} {
		a := New()
		a.botsEnsureMaps()
		const thread = "th_room_width"
		a.bots.rooms = []api.BotRoom{{ThreadID: thread, Title: "Room", Mode: "group"}}
		t.Cleanup(a.Close)
		ts := a.state(thread)
		ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: thread, Title: "Room"}}
		base := time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)
		pm := botAuthorMeta("product-manager", "product-manager", "Product Manager", "#60a5fa")
		say := []struct {
			id, text string
			by       api.Meta
		}{
			{"m1", "爻", botAuthorMeta("aaa", "aaa", "aaa", "#f97316")},
			{"m2", "光", botAuthorMeta("ccc", "ccc", "ccc", "#94a3b8")},
			{"m3", "笑", botAuthorMeta("designer", "designer", "Designer", "#c084fc")},
			{"m4", "了", pm},
			{"m5", "姐", pm}, // the same group: no name line over it
		}
		long := strings.Repeat("一个很长的回复会在气泡里换行，", 12)
		ts.data.Messages = []api.Message{botIMMsgAt(t, "u1", "user", base, map[string]any{"type": "text", "text": "一个字一个字地说"})}
		for i, s := range say {
			ts.data.Messages = append(ts.data.Messages, botMeta(botIMMsgAt(t, s.id, "assistant", base.Add(time.Duration(i+1)*time.Second),
				map[string]any{"type": "text", "text": s.text}), s.by))
		}
		ts.data.Messages = append(ts.data.Messages, botMeta(botIMMsgAt(t, "m6", "assistant", base.Add(time.Minute),
			map[string]any{"type": "text", "text": long}), botAuthorMeta("aaa", "aaa", "aaa", "#f97316")))
		tt := botIMTester(t, a, ts, dark, false, 760)
		botIMPump(tt)
		botIMShot(t, tt, map[bool]string{false: "room-width-light.png", true: "room-width-dark.png"}[dark])
		img := tt.Image()
		var bg color.RGBA
		if r, ok := tt.Find("爻"); ok {
			bg = img.RGBAAt(img.Bounds().Dx()-8, int((r.Y+r.H/2)*2))
		}
		name, ok := tt.Find("Product Manager")
		if !ok {
			t.Fatalf("dark=%v: no Product Manager name line: %q", dark, tt.Texts())
		}
		widths := map[string]int{}
		for _, s := range say {
			r, ok := tt.Find(s.text)
			if !ok {
				t.Fatalf("dark=%v: %q missing: %q", dark, s.text, tt.Texts())
			}
			widths[s.text] = botIMBubbleWidth(img, r, 2, bg)
		}
		want := widths["爻"]
		if float32(want) >= name.W*2 {
			t.Errorf("dark=%v: a one-character bubble is %dpx, not narrower than the name %q (%.0fpt)", dark, want, "Product Manager", name.W)
		}
		// A long reply still wraps inside the bubble's 72%.
		if r, ok := tt.Find(long); !ok {
			t.Errorf("dark=%v: the long reply is missing: %q", dark, tt.Texts())
		} else if r.W > 760*botIMMaxPct/100 || r.H < 2*botIMTextSize*botIMTextLH {
			t.Errorf("dark=%v: the long reply is %.0fx%.0f, want wrapped inside %d%% of 760", dark, r.W, r.H, botIMMaxPct)
		}
		for _, s := range say {
			if d := widths[s.text] - want; d < -2 || d > 2 {
				t.Errorf("dark=%v: %q's bubble is %dpx, %q's %dpx; all: %v", dark, s.text, widths[s.text], "爻", want, widths)
			}
		}
	}
}

// The capsule names the step a bot's turn is on: the running command, the
// file it reads; nothing while it thinks or writes (Discord: fan).
func TestBotTypingStep(t *testing.T) {
	a := New()
	t.Cleanup(a.Close)
	ts := a.state("th_typing_step")
	base := time.Date(2026, 12, 22, 21, 0, 0, 0, time.UTC)
	set := func(parts ...map[string]any) {
		ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: "th_typing_step"}}
		ts.data.Messages = []api.Message{
			botIMMsgAt(t, "u1", "user", base, map[string]any{"type": "text", "text": "hi"}),
			botIMMsgAt(t, "a1", "assistant", base.Add(time.Second), parts...),
		}
	}
	set(map[string]any{"type": "reasoning", "text": "x"},
		map[string]any{"type": "tool-Bash", "toolCallId": "t1", "state": "input-available",
			"input": map[string]any{"command": "git   status"}})
	if got := a.botTypingStep(ts); !strings.Contains(got, "git status") || !strings.HasPrefix(got, "Running") {
		t.Fatalf("bash: %q", got)
	}
	set(map[string]any{"type": "tool-Read", "toolCallId": "t2", "state": "input-available",
		"input": map[string]any{"file_path": "/a/b/c/main.go"}}, map[string]any{"type": "step-start"})
	if got := a.botTypingStep(ts); !strings.Contains(got, "main.go") {
		t.Fatalf("read: %q", got)
	}
	set(map[string]any{"type": "tool-Read", "toolCallId": "t2", "state": "output-available",
		"input": map[string]any{"file_path": "main.go"}}, map[string]any{"type": "text", "text": "done"})
	if got := a.botTypingStep(ts); got != "" {
		t.Fatalf("writing: %q", got)
	}
	ts.data.Messages = ts.data.Messages[:1]
	if got := a.botTypingStep(ts); got != "" {
		t.Fatalf("no reply yet: %q", got)
	}
}

// TestBotIMAttemptCompletion verifies that bot DM / personal main thread
// bubbles render Gemini tool-AttemptCompletion results (plain text, markdown
// and wide tables), matching Android/iOS Bot IM and n3aPlainText, while still
// hiding "(no output)" sentinels.
func TestBotIMAttemptCompletion(t *testing.T) {
	a := New()
	t.Cleanup(a.Close)
	a.botsEnsureMaps()
	const thread = "th_dm_ac"
	a.bots.bots = []api.BotProfile{{ID: "alma", Slug: "alma", Name: "Alma", Color: "#d97757", DmThreadID: ptr(thread)}}

	base := time.Date(2026, 12, 26, 11, 41, 0, 0, time.UTC)
	onlyAC := botIMMsgAt(t, "a1", "assistant", base.Add(10*time.Second),
		map[string]any{"type": "reasoning", "text": "INTERNAL_THOUGHT_HIDDEN"},
		map[string]any{"type": "tool-Bash", "toolCallId": "t1", "state": "output-available",
			"input": map[string]any{"command": "echo hi"}, "output": "hi"},
		map[string]any{"type": "tool-AttemptCompletion", "toolCallId": "t2", "state": "output-available",
			"input": map[string]any{"result": "Final answer inside AttemptCompletion."}})
	withNarration := botIMMsgAt(t, "a2", "assistant", base.Add(20*time.Second),
		map[string]any{"type": "text", "text": "Checked the logs."},
		map[string]any{"type": "tool-AttemptCompletion", "toolCallId": "t3", "state": "output-available",
			"input": map[string]any{}, "output": map[string]any{"success": true, "result": "All checks passed."}})
	withTable := botIMMsgAt(t, "a3", "assistant", base.Add(30*time.Second),
		map[string]any{"type": "tool-AttemptCompletion", "toolCallId": "t4", "state": "output-available",
			"input": map[string]any{"result": "| ColA | ColB |\n|---|---|\n| 1 | 2 |"}})
	silentAC := botIMMsgAt(t, "a4", "assistant", base.Add(40*time.Second),
		map[string]any{"type": "tool-AttemptCompletion", "toolCallId": "t5", "state": "output-available",
			"input": map[string]any{"result": "(no output)"}})
	dupAC := botIMMsgAt(t, "a5", "assistant", base.Add(50*time.Second),
		map[string]any{"type": "text", "text": "Already said once."},
		map[string]any{"type": "tool-AttemptCompletion", "toolCallId": "t6", "state": "output-available",
			"input": map[string]any{"result": "Already said once."}})

	if !botIMVisible(&onlyAC) {
		t.Fatalf("AttemptCompletion-only reply was dropped by botIMVisible")
	}
	if botIMVisible(&silentAC) {
		t.Fatalf("silent AttemptCompletion reply should remain hidden")
	}
	if pct := botIMBodyPct(&botIMRow{msg: &withTable}); pct != 100 {
		t.Fatalf("table inside AttemptCompletion got body pct %v, want 100", pct)
	}

	ts := a.state(thread)
	ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: thread, Title: "Alma"}}
	ts.data.Messages = []api.Message{
		botIMMsgAt(t, "u1", "user", base, map[string]any{"type": "text", "text": "status?"}),
		onlyAC,
		withNarration,
		silentAC,
		dupAC,
	}

	tt := botIMTester(t, a, ts, false, false, 760)
	botIMPump(tt)
	texts := tt.Texts()
	joined := strings.Join(texts, "\n")

	for _, want := range []string{"Final answer inside AttemptCompletion.", "Checked the logs.", "All checks passed.", "Already said once."} {
		if !tt.HasText(want) {
			t.Errorf("expected %q in rendered Bot IM stream, got: %q", want, texts)
		}
	}
	if n := strings.Count(joined, "Already said once."); n != 1 {
		t.Errorf("duplicate AttemptCompletion rendered %d times, want 1: %q", n, texts)
	}
	if strings.Contains(joined, "INTERNAL_THOUGHT_HIDDEN") {
		t.Errorf("reasoning text leaked into Bot IM stream: %q", texts)
	}
	if strings.Contains(joined, "(no output)") {
		t.Errorf("silent sentinel leaked into Bot IM stream: %q", texts)
	}
}
