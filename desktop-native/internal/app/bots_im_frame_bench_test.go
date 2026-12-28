package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// botIMBenchRoom is a room n messages long, in the shapes a room's thread
// holds: people's short lines, bots' paragraphs with their author's
// metadata, and turns that called tools before they spoke.
func botIMBenchRoom(tb testing.TB, n int) (*App, *threadState) {
	tb.Helper()
	a := New()
	tb.Cleanup(a.Close)
	a.botsEnsureMaps()
	const thread = "th_room_bench"
	a.bots.rooms = []api.BotRoom{{ThreadID: thread, Title: "Room", Mode: "group", Members: []api.BotRoomMember{
		{BotID: "alma", Slug: "alma", Name: "Alma", Color: "#d97757", Role: "member", Enabled: true},
		{BotID: "designer", Slug: "designer", Name: "Designer", Color: "#c084fc", Role: "member", Enabled: true},
	}}}
	ts := a.state(thread)
	ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: thread, Title: "Room"}}
	base := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	para := strings.Repeat("The sidebar (see the second picture) keeps its width; 右边的留白可以再小一点。 ", 12)
	for i := range n {
		m := api.Message{ID: fmt.Sprintf("m%d", i), ThreadID: thread, CreatedAt: base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339Nano)}
		m.Message.ID = m.ID
		if i%3 == 0 {
			m.Message.Role = "user"
			m.Message.Parts = []api.Part{{Type: "text", Text: "收到，那就按这个来"}}
		} else {
			who := []string{"alma", "designer"}[i%2]
			b, _ := json.Marshal(map[string]any{"botId": who, "slug": who, "name": strings.ToUpper(who[:1]) + who[1:], "color": "#d97757"})
			m.Metadata.Extra = map[string]json.RawMessage{"botAuthor": b}
			m.Message.Role = "assistant"
			m.Message.Parts = []api.Part{{Type: "step-start"}, {Type: "reasoning", Text: "thinking about it"}, {Type: "text", Text: para}}
		}
		ts.data.Messages = append(ts.data.Messages, m)
	}
	return a, ts
}

func BenchmarkBotIMRows(b *testing.B) {
	a, ts := botIMBenchRoom(b, 200)
	if got := len(a.botIMRows(ts, ts.data.Messages)); got != 200 {
		b.Fatal(got)
	}
	b.ReportAllocs()
	for b.Loop() {
		a.botIMRows(ts, ts.data.Messages)
	}
}

// BenchmarkUnreadMarks is what the sidebar and its headers ask of the
// unread marks each frame, in an account of 2,000 chats, 60 of them unread.
func BenchmarkUnreadMarks(b *testing.B) {
	a := New()
	b.Cleanup(a.Close)
	for i := range 2000 {
		a.threads = append(a.threads, api.Thread{ID: fmt.Sprintf("mb%020dthread", i)})
	}
	for i := range 60 {
		a.unread[a.threads[i*33].ID] = true
	}
	b.ReportAllocs()
	for b.Loop() {
		n := 0
		for i := range a.threads {
			if a.threadUnread(a.threads[i].ID) {
				n++
			}
		}
		if n != 60 {
			b.Fatal(n)
		}
	}
}
