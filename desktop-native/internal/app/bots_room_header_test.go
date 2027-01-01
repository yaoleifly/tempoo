package app

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// roomHeadScene is a room as the whole window shows it: the sidebar, the title
// row, the room's own row, the stream and the composer.
type roomHeadScene struct {
	n        int // members, of roomHeadBots
	thinking []string
	paused   string // why, or ""
	budget   float64
	goal     bool
	w, h     int
	dark     bool
	lang     string
	chatW    string // the Chat Width setting, "" its default
	split    bool   // beside another chat
	members  bool   // the members popover is open
	tip      string // the pointer rests on this member
}

var roomHeadBots = []struct{ id, name, color, avatar string }{
	{"alma", "Alma", "#2b2b2e", ""},
	{"designer", "Designer", "#b0637a", "f:cloud:calm"},
	{"product-manager", "Product Manager", "#5b7393", "f:dome:calm"},
	{"aaa", "aaa", "#b5684c", "f:pebble:calm"},
	{"bbb", "bbb", "#a65a6e", "f:drop:calm"},
	{"ccc", "ccc", "#6b6f78", "f:squircle:calm"},
	{"ddd", "ddd", "#54708f", "f:orb:calm"},
	{"eee", "eee", "#4e6a96", "f:shield:calm"},
	{"researcher", "Researcher", "#4b7f6b", "f:cloud:calm"},
	{"writer", "Writer", "#8a6d3b", "f:dome:calm"},
	{"reviewer", "Reviewer", "#7a5c99", "f:drop:calm"},
	{"tester", "Tester", "#5a7d8c", "f:pebble:calm"},
}

const roomHeadModel = "Alma · DeepSeek V4.1 Flash · routing group"

func (s roomHeadScene) build(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	if s.lang == "" {
		s.lang = "zh"
	}
	fxWithLang(t, s.lang)
	t.Setenv("ALMA_NATIVE_PREFS", t.TempDir()+"/ui-prefs.json")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/threads") {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/threads/t-other") {
			// {} would come in as a chat with no name.
			_, _ = w.Write([]byte(`{"id":"t-other","title":"发布说明","workspaceId":"w1","model":"ds:flash","messages":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	a, ts := liveApp()
	t.Cleanup(a.Close)
	a.client = api.NewClient(srv.URL)
	ws := "w1"
	title := "Alma、Designer 和另外 " + strconv.Itoa(s.n-2) + " 位"
	if s.n == 3 {
		title = "Alma、Designer 和 Product Manager"
	}
	a.threads[0].Title, a.threads[0].WorkspaceID, a.threads[0].Model = title, &ws, "ds:flash"
	ts.data.Thread = a.threads[0]
	a.sb.workspaces = []api.Workspace{{ID: ws, Name: "Default", Path: "/w/default"}}
	a.sb.wsAsked = true
	th := "light"
	if s.dark {
		th = "dark"
	}
	a.settingsTree = map[string]any{"general": map[string]any{"theme": th}, "ui": map[string]any{}}
	if s.chatW != "" {
		a.settingsTree["ui"] = map[string]any{"chatWidth": s.chatW}
	}
	a.themeSetting = th
	a.sidebarShown = true
	a.models = []api.Model{{ProviderID: "ds", ProviderType: "openai", ProviderName: "DeepSeek", ID: "flash", Name: "DeepSeek V4.1 Flash · routing group"},
		{ProviderID: "cc", ProviderType: "acp", ProviderName: "Claude Code (ACP)", ID: "opus", Name: "Opus 5.6"}}
	a.defaultModel = "ds:flash"
	a.botsEnsureMaps()
	a.bots.loaded = true
	room := api.BotRoom{ThreadID: a.threads[0].ID, Title: title, Mode: "group"}
	for i, b := range roomHeadBots {
		bot := api.BotProfile{ID: b.id, Slug: b.id, Name: b.name, Color: b.color, Enabled: true, IsDefault: b.id == "alma"}
		m := api.BotRoomMember{BotID: b.id, Slug: b.id, Name: b.name, Color: b.color, Role: "member", Enabled: true,
			Description: "Looks after " + b.name + "'s part of the work"}
		if b.avatar != "" {
			av := b.avatar
			bot.Avatar, m.Avatar = &av, &av
		}
		if b.id == "designer" {
			own := "cc:opus" // one of them on another harness
			bot.Model = &own
		}
		a.bots.bots = append(a.bots.bots, bot)
		if i < s.n {
			room.Members = append(room.Members, m)
		}
	}
	room.Runtime.ThinkingBotIDs = append([]string{}, s.thinking...)
	if len(s.thinking) > 0 {
		id := room.ThreadID
		a.generating[id] = true
		for _, m := range room.Members {
			if m.BotID == s.thinking[0] {
				a.bots.speaking[id] = &api.BotAuthorMeta{BotID: m.BotID, Slug: m.Slug, Name: m.Name, Avatar: m.Avatar, Color: ptr(m.Color)}
			}
		}
		ux50Since[id] = time.Now().Add(-12 * time.Second)
		t.Cleanup(func() { delete(ux50Since, id) })
	}
	if s.paused != "" {
		room.Paused, room.PauseReason = true, &s.paused
	}
	if s.budget > 0 {
		room.BudgetUsd, room.SpentUsd = &s.budget, 0.42
	}
	if s.goal {
		run := "t-run"
		room.Goal = &api.BotGoal{ID: "g1", RoomThreadID: room.ThreadID, Title: "把引用关系做稳", Status: "executing",
			Objective: "每个成员都能看到一条消息回复的是谁，包括只有图片的消息。",
			Tasks: []api.BotGoalTask{
				{ID: "t1", Title: "列出看不到引用的成员", OwnerBotID: "ccc", Status: "done", RunThreadID: &run},
				{ID: "t2", Title: "把引用写进每个成员的上下文", OwnerBotID: "designer", Status: "running", DependsOn: []string{"t1"}, RunThreadID: &run},
				{ID: "t3", Title: "确认新的房间页头", OwnerBotID: "product-manager", Status: "waiting_approval"},
				{ID: "t4", Title: "写发布说明", OwnerBotID: "alma", Status: "todo", DependsOn: []string{"t2", "t3"}},
			}}
	}
	a.bots.rooms = []api.BotRoom{room}
	at := time.Now().Add(-10 * time.Minute)
	say := func(i int, who, text string) api.Message {
		role := "assistant"
		if who == "" {
			role = "user"
		}
		m := botIMMsgAt(t, "m"+strconv.Itoa(i), role, at.Add(time.Duration(i)*20*time.Second), map[string]any{"type": "text", "text": text})
		for _, b := range roomHeadBots {
			if b.id == who {
				raw, _ := json.Marshal(map[string]any{"botId": b.id, "slug": b.id, "name": b.name, "color": b.color, "avatar": b.avatar})
				m = botMeta(m, api.Meta{Extra: map[string]json.RawMessage{"botAuthor": raw}})
			}
		}
		return m
	}
	ts.data.Messages = []api.Message{
		say(1, "", "现在呢"),
		say(2, "alma", "我能看到，你那条「啥」显示是回复 Designer 的。"),
		say(3, "designer", "我这边的情况是：昨天那条「啥」我能看到引用，但刚发的「现在呢」到我这里不带引用，跟 Product Manager 的情况一样。\n\n所以现在收到引用的只有 Alma。"),
		say(4, "product-manager", "我这边也看不到——「现在呢」到我这儿只有发送人和内容。汇总：能看到引用的有 Alma；看不到的有我和 Designer。"),
		say(5, "", "好，那先把引用修好"),
		say(6, "designer", "收到，我先把每个成员看到的内容列出来，再对一遍。"),
	}
	if s.split {
		other := api.Thread{ID: "t-other", Title: "发布说明", WorkspaceID: &ws, Model: "ds:flash"}
		a.threads = append(a.threads, other)
		a.state(other.ID).data = &api.ThreadWithMessages{Thread: other}
		a.cvs.trees = cvSplitInsert(nil, a.current, other.ID, "right")
	}
	a.sbTouch()
	tt := ui.NewTester(a.View, s.w, s.h)
	tt.SetScale(2)
	tt.SetDark(s.dark)
	for i := 0; i < 10; i++ {
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
	}
	settle := func() {
		for i := 0; i < 20; i++ {
			tt.Advance(60 * time.Millisecond)
			tt.Frame()
		}
	}
	if s.members {
		roomHeadPress(t, tt, i18n.T("bots.room.members", ""))
		settle()
	}
	if s.tip != "" {
		r := roomHeadFind(t, tt, s.tip)
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		settle()
	}
	return a, tt
}

// roomHeadFind is where the header's row shows label: the sidebar and the
// stream say a bot's name too.
func roomHeadFind(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	for _, r := range tt.FindAll(label) {
		if r.H > 0 && r.Y >= 40 && r.Y+r.H <= 40+roomBarH+12 && r.X > 200 {
			return r
		}
	}
	t.Fatalf("%q is not in the header: %q", label, tt.Texts())
	return ui.Rect{}
}

func roomHeadPress(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	r := roomHeadFind(t, tt, label)
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
}

// TestRoomHeaderShots draws the room's header as the whole window shows it,
// for the eye (ALMA_E2E_SHOTS keeps the pictures).
func TestRoomHeaderShots(t *testing.T) {
	for _, s := range []struct {
		name string
		roomHeadScene
	}{
		{"8", roomHeadScene{n: 8, w: 1440, h: 860}},
		{"3", roomHeadScene{n: 3, w: 1440, h: 860}},
		{"8-think", roomHeadScene{n: 8, w: 1440, h: 860, thinking: []string{"designer", "ccc"}}},
		{"3-think", roomHeadScene{n: 3, w: 1440, h: 860, thinking: []string{"designer"}}},
		{"8-paused", roomHeadScene{n: 8, w: 1440, h: 860, paused: "Paused by user", budget: 5}},
		{"8-goal", roomHeadScene{n: 8, w: 1440, h: 860, goal: true, budget: 5}},
		{"8-narrow", roomHeadScene{n: 8, w: 860, h: 700}},
		{"3-narrow", roomHeadScene{n: 3, w: 860, h: 700, thinking: []string{"alma"}}},
		{"8-wide", roomHeadScene{n: 8, w: 2000, h: 1000, chatW: "wide", goal: true}},
		{"3-members", roomHeadScene{n: 3, w: 1440, h: 860, members: true}},
		{"8-members", roomHeadScene{n: 8, w: 860, h: 700, members: true}},
		{"8-tip", roomHeadScene{n: 8, w: 1440, h: 860, tip: "Designer"}},
		{"12-split", roomHeadScene{n: 12, w: 1040, h: 700, split: true, thinking: []string{"alma", "tester"}}},
		{"8-stuck", roomHeadScene{n: 8, w: 860, h: 700, paused: "the daily budget of this room is used up, and two of its members could not reach their model"}},
	} {
		for _, dark := range []bool{false, true} {
			s.dark = dark
			_, tt := s.build(t)
			name := "room-head-" + s.name
			if dark {
				name += "-dark"
			}
			botIMShot(t, tt, name+".png")
		}
	}
}

// The header is one row whatever the room holds: its members and its controls
// on one middle line, as wide as the composer under the stream, with what the
// members run on nowhere in it.
func TestRoomHeaderIsOneRow(t *testing.T) {
	long := "the daily budget of this room is used up, and two of its members could not reach their model"
	for name, s := range map[string]roomHeadScene{
		"3 at 1440":        {n: 3, w: 1440, h: 860},
		"8 at 1440":        {n: 8, w: 1440, h: 860, budget: 5, goal: true},
		"8 at 1440 paused": {n: 8, w: 1440, h: 860, paused: "Paused by user", budget: 5},
		"8 at 2000 wide":   {n: 8, w: 2000, h: 1000, chatW: "wide"},
		"8 at 2000 full":   {n: 8, w: 2000, h: 1000, chatW: "full"},
		"8 at 860":         {n: 8, w: 860, h: 700},
		"8 at 860 stuck":   {n: 8, w: 860, h: 700, paused: long},
		"3 at 860 think":   {n: 3, w: 860, h: 700, thinking: []string{"designer"}},
		"12 split":         {n: 12, w: 1040, h: 700, split: true},
	} {
		t.Run(name, func(t *testing.T) {
			a, tt := s.build(t)
			T := i18n.T
			mb := roomHeadFind(t, tt, T("bots.room.members", ""))
			mid := mb.Y + mb.H/2
			on := func(label string) ui.Rect {
				r := roomHeadFind(t, tt, label)
				if y := r.Y + r.H/2; math.Abs(float64(y-mid)) > 1 {
					t.Errorf("%q is centred at %.1f, the row at %.1f", label, y, mid)
				}
				return r
			}
			shown, last := 0, ui.Rect{}
			for _, b := range roomHeadBots[:s.n] {
				seen := false
				for _, r := range tt.FindAll(b.name) {
					seen = seen || r.X > 200 && r.Y > 40 && r.Y < mid && r.Y+r.H > mid
				}
				if !seen {
					break
				}
				shown, last = shown+1, on(b.name)
			}
			if shown < s.n {
				var rest []string
				for _, b := range roomHeadBots[shown:s.n] {
					rest = append(rest, b.name)
				}
				last = on(strings.Join(rest, ", "))
				if !tt.HasText("+" + strconv.Itoa(len(rest))) {
					t.Errorf("%d of %d members are in the row and nothing counts the others: %q", shown, s.n, tt.Texts())
				}
			}
			if s.n == 12 && shown == s.n || s.n < 12 && shown < s.n {
				t.Errorf("%d of %d members are in the row", shown, s.n)
			}
			if last.X+last.W > mb.X {
				t.Errorf("the members end at %.1f, over the controls at %.1f", last.X+last.W, mb.X)
			}
			if s.goal {
				on(T("bots.room.hideGoal", ""))
			}
			if s.budget > 0 {
				on("$0.42 / $5.00")
			}
			end, inset := ui.Rect{}, float32(roomBarIcon)
			if s.paused != "" {
				end, inset = on(T("bots.room.resume", "")), 0
			} else {
				end = on(T("bots.room.pause", ""))
			}
			if s.split {
				return // the composer noted is the other pane's
			}
			form := a.bzS().composer
			first := on(roomHeadBots[0].name)
			if l := first.X + roomBarInset; math.Abs(float64(l-form.X)) > 1 {
				t.Errorf("the first face stands at %.1f, the composer at %.1f", l, form.X)
			}
			if r := end.X + end.W - inset; math.Abs(float64(r-form.X-form.W)) > 1 {
				t.Errorf("the controls end at %.1f, the composer at %.1f", r, form.X+form.W)
			}
			for _, s := range tt.Texts() {
				if !strings.Contains(s, "DeepSeek") && !strings.Contains(s, "Opus") && s != "Default" && s != "Default /" {
					continue
				}
				for _, r := range tt.FindAll(s) {
					if r.X > 270 && r.Y < form.Y-60 {
						t.Errorf("%q is at %.0f,%.0f, over the stream", s, r.X, r.Y)
					}
				}
			}
		})
	}
}

// The row has the members' names while they are few and fit, then their
// faces, then as many faces as fit and one place for the others.
func TestRoomBarFit(t *testing.T) {
	w := func(n int) []float32 {
		out := make([]float32, n)
		for i := range out {
			out[i] = 50
		}
		return out
	}
	for _, c := range []struct {
		n     int
		room  float32
		names bool
		faces int
	}{
		{0, 500, false, 0},
		{1, 500, true, 1},
		{3, 500, true, 3},
		{4, 500, true, 4},
		{3, 200, false, 3}, // the names do not fit
		{5, 900, false, 5},
		{8, 900, false, 8},
		{8, 219, false, 8}, // to the last point
		{8, 218, false, 6}, // six faces and "+2"
		{8, 60, false, 1},
		{8, 0, false, 0}, // never less than the count
	} {
		f := roomBarFitIn(w(c.n), c.room)
		if f.names != c.names || f.faces != c.faces {
			t.Errorf("%d members in %.0f: %+v", c.n, c.room, f)
		}
		if f.w > max(c.room, roomBarCell) {
			t.Errorf("%d members in %.0f are %.0f wide", c.n, c.room, f.w)
		}
	}
}

// The members popover says what every bot runs on, those in the room and
// those that could join; a member's row opens it in Settings.
func TestRoomMembersPopover(t *testing.T) {
	a, tt := roomHeadScene{n: 3, w: 1440, h: 860, members: true}.build(t)
	if a.bots.roomMemberAddOpen == "" {
		t.Fatal("the members button opened nothing")
	}
	for _, want := range []string{i18n.T("bots.room.addToRoom", ""), "Researcher", i18n.T("settings.bots.createBot", "") + "…"} {
		if !tt.HasText(want) {
			t.Errorf("the popover is without %q: %q", want, tt.Texts())
		}
	}
	runs := func(s string) (n int) {
		for _, r := range tt.FindAll(s) {
			if r.Y > 80 && r.X > 700 && r.Y < 720 {
				n++
			}
		}
		return
	}
	// Alma itself on Alma says the model alone.
	if n := runs("DeepSeek V4.1 Flash · routing group"); n != 1 {
		t.Errorf("Alma's model is there %d times", n)
	}
	if n := runs(roomHeadModel); n != len(roomHeadBots)-2 {
		t.Errorf("%q is there %d times, want %d", roomHeadModel, n, len(roomHeadBots)-2)
	}
	if n := runs("Claude Code · Opus 5.6"); n != 1 {
		t.Errorf("Designer's own harness is there %d times", n)
	}
	// The button closes what it opened.
	roomHeadPress(t, tt, i18n.T("bots.room.members", ""))
	tt.Frame()
	if a.bots.roomMemberAddOpen != "" {
		t.Error("a second press on the button leaves the popover open")
	}
	roomHeadPress(t, tt, i18n.T("bots.room.members", ""))
	for i := 0; i < 20; i++ {
		tt.Advance(60 * time.Millisecond)
		tt.Frame()
	}
	var row ui.Rect
	for _, r := range tt.FindAll("Product Manager") {
		if r.Y > 80 && r.X > 700 {
			row = r
		}
	}
	if row.W == 0 {
		t.Fatalf("no row for a member: %q", tt.Texts())
	}
	tt.ClickAt(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()
	if st := pageState[botsSettingsState](&a.sw, "bots"); st.selectedBotID != "product-manager" || a.bots.roomMemberAddOpen != "" {
		t.Errorf("a member's row selected %q, popover %q", st.selectedBotID, a.bots.roomMemberAddOpen)
	}
}

// A face in the row says under the pointer whose it is and what it runs on,
// and opens the bot.
func TestRoomHeaderMemberTip(t *testing.T) {
	a, tt := roomHeadScene{n: 8, w: 1440, h: 860, lang: "en", tip: "Designer"}.build(t)
	for _, want := range []string{"Looks after Designer's part of the work", "Claude Code · Opus 5.6 · set on this bot"} {
		if !tt.HasText(want) {
			t.Errorf("the tip is without %q: %q", want, tt.Texts())
		}
	}
	roomHeadPress(t, tt, "Designer")
	tt.Frame()
	if st := pageState[botsSettingsState](&a.sw, "bots"); st.selectedBotID != "designer" {
		t.Errorf("a click on the face selected %q", st.selectedBotID)
	}
}
