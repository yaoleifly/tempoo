package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestHiddenFromThreadList(t *testing.T) {
	pa := "app1"
	cases := []struct {
		name string
		t    api.Thread
		want bool
	}{
		{"plain", api.Thread{ID: "a", Title: "Hello"}, false},
		{"cron meta", api.Thread{ID: "b", Title: "Run", Metadata: json.RawMessage(`{"isCron":true}`)}, true},
		{"cron false", api.Thread{ID: "c", Title: "Run", Metadata: json.RawMessage(`{"isCron":false}`)}, false},
		{"cron run written in", api.Thread{ID: "b2", Title: "Run", Metadata: json.RawMessage(`{"isCron":true,"cronFollowUp":true}`)}, false},
		{"written in, legacy title", api.Thread{ID: "b3", Title: "⏰ Cron: daily", Metadata: json.RawMessage(`{"isCron":true,"cronFollowUp":true}`)}, false},
		{"follow-up without a run", api.Thread{ID: "b4", Title: "⏰ Cron: daily", Metadata: json.RawMessage(`{"cronFollowUp":true}`)}, true},
		{"legacy title", api.Thread{ID: "d", Title: "⏰ Cron: daily"}, true},
		{"team channel", api.Thread{ID: "e", Metadata: json.RawMessage(`{"teamChannel":{"id":"x"}}`)}, true},
		{"team channel off", api.Thread{ID: "e2", Metadata: json.RawMessage(`{"teamChannel":false}`)}, false},
		{"room lane", api.Thread{ID: "e3", Title: "Room lane · Alma · Team", Metadata: json.RawMessage(laneMeta)}, true},
		{"room lane, no team channel", api.Thread{ID: "e4", Metadata: json.RawMessage(`{"botLane":{"botId":"alma","roomThreadId":"r1"}}`)}, true},
		{"room lane off", api.Thread{ID: "e5", Metadata: json.RawMessage(`{"botLane":null}`)}, false},
		{"prompt app", api.Thread{ID: "f", PromptAppID: &pa}, true},
		{"herdr follow-up", api.Thread{ID: "g", Title: "herdr · alma", Metadata: json.RawMessage(`{"personalRun":{"runId":"r","kind":"dispatch","herdrFollowUp":true}}`)}, true},
		{"legacy herdr follow-up", api.Thread{ID: "h", Title: "herdr · alma", Metadata: json.RawMessage(`{"personalRun":{"runId":"r","kind":"dispatch"}}`)}, true},
		{"other dispatch", api.Thread{ID: "i", Title: "Fix the build", Metadata: json.RawMessage(`{"personalRun":{"runId":"r","kind":"dispatch"}}`)}, false},
		{"herdr in a plain title", api.Thread{ID: "j", Title: "herdr · notes"}, false},
	}
	for _, c := range cases {
		if got := hiddenFromThreadList(c.t); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

// laneMeta is what the server gives the hidden thread a bot room's member
// thinks in.
const laneMeta = `{"teamChannel":true,"botLane":{"botId":"alma","roomThreadId":"r1"}}`

// A room lane's thread_created and thread_updated bring no row, and take out
// one that got in; so it is in no list drawn from a.threads: the sidebar,
// Recent Threads, Background, Archived, the unread dot (postmortem 450).
func TestRoomLaneIsInNoList(t *testing.T) {
	for _, meta := range []string{laneMeta, `{"teamChannel":true}`, `{"botLane":{"botId":"alma","roomThreadId":"r1"}}`} {
		a := &App{goneThreads: map[string]bool{}, unread: map[string]bool{}, states: map[string]*threadState{}, generating: map[string]bool{}}
		now := time.Now().UTC().Format(time.RFC3339)
		chat := api.Thread{ID: "chat", Title: "Chat", UpdatedAt: now}
		lane := api.Thread{ID: "lane", Title: "Room lane · Alma · Team", UpdatedAt: now, Metadata: json.RawMessage(meta)}
		check := func(when string) {
			t.Helper()
			if len(a.threads) != 1 || a.threads[0].ID != "chat" {
				t.Fatalf("%s: %s: list = %+v", meta, when, a.threads)
			}
			if got := a.visibleThreads(); len(got) != 1 {
				t.Fatalf("%s: %s: visible = %+v", meta, when, got)
			}
			for _, r := range a.ux6RecentThreads() {
				if r.id == "lane" {
					t.Fatalf("%s: %s: in Recent Threads", meta, when)
				}
			}
			if len(a.bgRunList()) != 0 || len(a.ux38List()) != 0 {
				t.Fatalf("%s: %s: in Background or Archived", meta, when)
			}
		}
		event := func(typ string, th api.Thread) {
			t.Helper()
			data, err := json.Marshal(th)
			if err != nil {
				t.Fatal(err)
			}
			a.handleEvent(api.Event{Type: typ, Data: data})
		}
		event("thread_created", chat)
		event("thread_created", lane)
		check("thread_created")
		event("thread_updated", lane)
		check("thread_updated")
		// One a version before this let in.
		a.threads = append(a.threads, lane)
		event("thread_updated", lane)
		check("a leaked row, updated")

		a.threadsReady = true
		a.unread["lane"] = true
		if a.hasAnyUnread() {
			t.Fatalf("%s: the unread dot is on for a lane", meta)
		}
		a.unread["chat"] = true
		if !a.hasAnyUnread() {
			t.Fatalf("%s: the unread dot is off for a chat", meta)
		}
	}
}

func TestMergeThreadMetaSkipsCron(t *testing.T) {
	a := &App{goneThreads: map[string]bool{}}
	a.mergeThreadMeta(api.Thread{ID: "cron1", Title: "Routine", Metadata: json.RawMessage(`{"isCron":true}`)})
	if len(a.threads) != 0 {
		t.Fatalf("cron run thread inserted into sidebar list: %+v", a.threads)
	}
	a.mergeThreadMeta(api.Thread{ID: "t1", Title: "Chat"})
	if len(a.threads) != 1 {
		t.Fatalf("normal thread not inserted")
	}
}

func TestThreadVisibilityAndFooterListsCachedZeroAlloc(t *testing.T) {
	a := &App{unread: map[string]bool{}, states: map[string]*threadState{}, generating: map[string]bool{}}
	now := time.Now().UTC().Format(time.RFC3339)
	a.threads = []api.Thread{
		{ID: "plain", Title: "Plain", UpdatedAt: now, Metadata: json.RawMessage(`{"gtdStatus":"inbox","teamChannel":false,"isCron":false}`)},
		{ID: "team", Title: "Team", UpdatedAt: now, Metadata: json.RawMessage(`{"teamChannel":{"id":"c1"}}`)},
		{ID: "bg", Title: "Bg", UpdatedAt: now, Metadata: json.RawMessage(`{"personalRun":{"kind":"dispatch"}}`)},
		{ID: "arch", Title: "Arch", UpdatedAt: now, Metadata: json.RawMessage(`{"gtdStatus":"archived"}`)},
		{ID: "snz", Title: "Snz", UpdatedAt: now, Metadata: json.RawMessage(`{"snoozedUntil":"2099-01-01T00:00:00Z","snoozeReason":"usage_limit"}`)},
		{ID: "bad", Title: "Bad", UpdatedAt: now, Metadata: json.RawMessage(`{invalid`)},
	}
	if isTeamChannel(a.threads[0]) || !isTeamChannel(a.threads[1]) || isTeamChannel(a.threads[5]) {
		t.Fatalf("unexpected isTeamChannel results")
	}
	if ux28Until(&a.threads[4]).IsZero() || ux28Reason(&a.threads[4]) != "usage_limit" {
		t.Fatalf("unexpected snooze metadata")
	}
	if len(a.bgRunList()) != 1 || len(a.ux38List()) != 1 {
		t.Fatalf("bg=%d arch=%d", len(a.bgRunList()), len(a.ux38List()))
	}
	// Warm caches, then ensure steady-state calls allocate zero bytes.
	_ = a.bgRunList()
	_ = a.ux38List()
	allocs := testing.AllocsPerRun(50, func() {
		for i := range a.threads {
			_ = hiddenFromThreadList(a.threads[i])
			_ = isTeamChannel(a.threads[i])
			_ = bgRunThread(&a.threads[i])
			_ = ux28Until(&a.threads[i])
		}
		_ = a.bgRunList()
		_ = a.ux38List()
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/run on cached visibility & footer lists, got %.1f", allocs)
	}
}

func TestBumpThreadActivitySkipsTouchWhenPositionAndMinuteUnchanged(t *testing.T) {
	a := &App{goneThreads: map[string]bool{}}
	a.threads = []api.Thread{
		{ID: "top", UpdatedAt: "2026-12-17T12:00:05.000Z"},
		{ID: "old", UpdatedAt: "2026-12-17T11:00:00.000Z"},
	}
	v0 := a.sb.ver
	a.bumpThreadActivity("top", "2026-12-17T12:00:10.000Z")
	if a.sb.ver != v0 || a.threads[0].UpdatedAt != "2026-12-17T12:00:10.000Z" {
		t.Fatalf("same-minute top update bumped ver (%d->%d) or missed timestamp (%s)", v0, a.sb.ver, a.threads[0].UpdatedAt)
	}
	a.bumpThreadActivity("top", "2026-12-17T12:01:02.000Z")
	if a.sb.ver == v0 {
		t.Fatalf("next-minute update did not bump sb.ver")
	}
	v1 := a.sb.ver
	a.bumpThreadActivity("old", "2026-12-17T12:01:05.000Z")
	if a.threads[0].ID != "old" || a.sb.ver == v1 {
		t.Fatalf("expected old to move to top and bump sb.ver: first=%s ver=%d->%d", a.threads[0].ID, v1, a.sb.ver)
	}
}
