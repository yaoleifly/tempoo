package app

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// A routine's schedule reads as words in the bot's list.
func TestBotRoutineSchedule(t *testing.T) {
	i18n.SetLanguage("en")
	cases := []struct {
		typ  string
		sch  any
		want string
	}{
		{"every", "1m", "Every minute"},
		{"every", "45m", "Every 45 minutes"},
		{"every", "1h", "Every hour"},
		{"every", "2h", "Every 2 hours"},
		{"every", "3d", "Every 3 days"},
		{"every", "1h30m", "Every 1h30m"},
		{"cron", "0 9 * * *", "Every day at 09:00"},
		{"cron", "30 18 * * 1-5", "Weekdays at 18:30"},
		{"cron", "0 9 * * 1", "0 9 * * 1"},
	}
	for _, c := range cases {
		if got := botRoutineSchedule(api.CronJob{ScheduleType: c.typ, Schedule: c.sch}); got != c.want {
			t.Errorf("%s %v: %q, want %q", c.typ, c.sch, got, c.want)
		}
	}
	at := time.Date(2026, 12, 21, 9, 0, 0, 0, time.Local)
	if got := botRoutineSchedule(api.CronJob{ScheduleType: "at", Schedule: at.UTC().Format(time.RFC3339)}); got != "Once at Dec 21 09:00" {
		t.Errorf("once: %q", got)
	}

	i18n.SetLanguage("ru-RU")
	defer i18n.SetLanguage("en")
	for sch, want := range map[string]string{"5m": "Каждые 5 минут", "2h": "Каждые 2 часа", "21d": "Каждый 21 день"} {
		if got := botRoutineSchedule(api.CronJob{ScheduleType: "every", Schedule: sch}); got != want {
			t.Errorf("ru %s: %q, want %q", sch, got, want)
		}
	}
}

// A new routine wakes its bot and runs in its DM, or on its own and is sent
// to one of the bot's channels; the default agent's has no botId.
// A routine row says what it is, when, its state and when it last ran —
// the list once showed rows with only buttons (yetone 2026-12-20).
func TestBotRoutineRowText(t *testing.T) {
	i18n.SetLanguage("en")
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	next, last := "2026-12-20T15:00:00.000Z", "2026-12-20T10:00:00.000Z"
	on := api.CronJob{ID: "c1", Name: "Morning brief", ScheduleType: "every", Schedule: "1h", Enabled: true, NextRunAt: &next, LastRunAt: &last}
	if got := botRoutineMeta(on, nil, now); got != "Every hour · Next run in about 3 hours · Last run about 2 hours ago" {
		t.Fatalf("on: %q", got)
	}
	off := on
	off.Enabled, off.LastRunAt = false, nil
	if got := botRoutineMeta(off, nil, now); got != "Every hour · Paused · Not run yet" {
		t.Fatalf("off: %q", got)
	}
	if got := botRoutineName(on); got != "Morning brief" {
		t.Fatalf("name: %q", got)
	}
	if got := botRoutineName(api.CronJob{Payload: api.CronJobPayload{AgentTurn: "  Check the inbox\nand tell me"}}); got != "Check the inbox" {
		t.Fatalf("no name: %q", got)
	}
	if got := botRoutineName(api.CronJob{}); got != "Untitled routine" {
		t.Fatalf("nothing: %q", got)
	}
	i18n.SetLanguage("zh")
	defer i18n.SetLanguage("en")
	if got := botRoutineMeta(off, nil, now); !strings.Contains(got, "已暂停") || !strings.Contains(got, "尚未运行") {
		t.Fatalf("zh: %q", got)
	}
}

func TestBotRoutineBody(t *testing.T) {
	now := time.Date(2026, 12, 20, 8, 0, 0, 0, time.Local)
	f := cronNewForm(now)
	f.bot, f.botID = true, "mira"
	f.prompt = "Post the standup summary"
	f.kind, f.clock = "daily", "09:00"
	b, ok := f.body(now)
	if !ok {
		t.Fatal("body not ok")
	}
	pl := b["payload"].(map[string]any)
	if b["executionMode"] != "main" || pl["botId"] != "mira" || pl["agentTurn"] != "Post the standup summary" ||
		pl["timezone"] != ianaZone() || pl["deliverTo"] != nil || pl["threadId"] != nil {
		t.Fatalf("DM body %v", b)
	}
	if b["scheduleType"] != "cron" || b["schedule"] != "0 9 * * *" {
		t.Fatalf("schedule %v %v", b["scheduleType"], b["schedule"])
	}

	f.deliver = cronDeliverKey("feishu", "oc_1")
	f.kind, f.n, f.unit = "every", "2", "h"
	b, _ = f.body(now)
	pl = b["payload"].(map[string]any)
	if b["executionMode"] != "isolated" || pl["deliverTo"] != "oc_1" || pl["deliveryPlatform"] != "feishu" || pl["timezone"] != nil {
		t.Fatalf("channel body %v", b)
	}

	f.botID = "" // the default agent
	b, _ = f.body(now)
	if _, has := b["payload"].(map[string]any)["botId"]; has {
		t.Fatalf("default agent's routine has a botId: %v", b["payload"])
	}

	// A plain scheduled task is as it was.
	g := cronNewForm(now)
	g.prompt = "x"
	b, _ = g.body(now)
	if pl := b["payload"].(map[string]any); b["executionMode"] != "isolated" || pl["botId"] != nil || pl["deliverTo"] != nil {
		t.Fatalf("scheduled task body %v", b)
	}
}

// Editing a routine leaves how it runs alone unless Deliver to changed,
// and a destination reads back into the form.
func TestBotRoutinePatch(t *testing.T) {
	now := time.Date(2026, 12, 20, 8, 0, 0, 0, time.Local)
	j := api.CronJob{ID: "r1", Name: "Digest", ScheduleType: "cron", Schedule: "0 9 * * *", ExecutionMode: "isolated",
		Payload: api.CronJobPayload{AgentTurn: "digest", BotID: "mira", DeliverTo: "oc_1", DeliveryPlatform: "feishu"}}
	f := cronFormFor(j, now)
	f.bot, f.botID = true, "mira"
	if f.deliver != cronDeliverKey("feishu", "oc_1") || f.deliver != f.delivered {
		t.Fatalf("deliver %q / %q", f.deliver, f.delivered)
	}
	p, _ := f.patch(now)
	pl := p["payload"].(map[string]any)
	if _, has := p["executionMode"]; has {
		t.Fatalf("unchanged delivery sent a mode: %v", p)
	}
	if _, has := pl["deliverTo"]; has || pl["timezone"] != ianaZone() {
		t.Fatalf("unchanged delivery payload %v", pl)
	}

	f.deliver = "" // back to the DM
	p, _ = f.patch(now)
	pl = p["payload"].(map[string]any)
	if p["executionMode"] != "main" || pl["deliverTo"] != "" || pl["deliveryPlatform"] != "" {
		t.Fatalf("to DM patch %v", p)
	}
}

// Deliver to offers the DM, then the bot's channels, and keeps a
// destination that is no longer bound.
func TestBotRoutineDeliverOpts(t *testing.T) {
	i18n.SetLanguage("en")
	sc := &cronBotScope{id: "mira", name: "Mira", channels: []api.BotChannelBinding{{Platform: "feishu", ChatID: "oc_1", Name: "产品群"}}}
	opts := cronBotDeliverOpts(sc, "")
	if len(opts) != 2 || opts[0].value != "" || opts[0].label != "1:1 DM with Mira" || opts[1].label != "[Feishu] 产品群" {
		t.Fatalf("opts %+v", opts)
	}
	opts = cronBotDeliverOpts(sc, cronDeliverKey("telegram", "42"))
	if len(opts) != 3 || opts[2].label != "[Telegram] 42" {
		t.Fatalf("unbound kept: %+v", opts)
	}
	sc.isDefault = true
	if opts := cronBotDeliverOpts(sc, ""); opts[0].label != "Main chat" {
		t.Fatalf("default agent: %+v", opts)
	}
	j := api.CronJob{Payload: api.CronJobPayload{DeliverTo: "oc_1", DeliveryPlatform: "feishu"}}
	if d := botRoutineDest(j, sc); d != "[Feishu] 产品群" {
		t.Fatalf("dest %q", d)
	}
	if d := botRoutineDest(api.CronJob{}, sc); d != "" {
		t.Fatalf("DM dest %q", d)
	}
}

func TestBotMemHits(t *testing.T) {
	i18n.SetLanguage("en")
	f := api.BotMemoryHit{Source: "file", Path: "/data/bots/mira/memory/2026-12-19.md", Line: 4, Text: "  standup  moved\nto 10:00 "}
	if botMemHitWhere(f) != "2026-12-19.md:4" || botMemHitText(f) != "standup moved to 10:00" {
		t.Fatalf("file hit %q %q", botMemHitWhere(f), botMemHitText(f))
	}
	m := api.BotMemoryHit{Source: "memory", ID: "m1", Content: "Prefers short replies", Score: .834}
	if botMemHitWhere(m) != "Memory · 83%" || botMemHitText(m) != "Prefers short replies" {
		t.Fatalf("memory hit %q %q", botMemHitWhere(m), botMemHitText(m))
	}
}

// The bot editor's Routines and Memory: the bot's own scheduled routines
// (made, run, switched) and its MEMORY.md, daily notes, people and search.
func TestBotsRoutinesAndMemory(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	memory := "# Mira\n- The team ships on Fridays.\n- Yin prefers short replies.\n"
	sh := newSettingsHarnessWith(t, "bots", 2600, func(w http.ResponseWriter, r *http.Request) bool {
		body, _ := io.ReadAll(r.Body)
		rec := func() {
			mu.Lock()
			calls = append(calls, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery+" "+string(body))
			mu.Unlock()
		}
		memJSON := func() []byte {
			mu.Lock()
			defer mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"dir": "/data/bots/mira", "memoryPath": "/data/bots/mira/MEMORY.md", "memory": memory,
				"notes": []map[string]any{
					{"date": "2026-12-19", "path": "/data/bots/mira/memory/2026-12-19.md", "size": 1843},
					{"date": "2026-12-18", "path": "/data/bots/mira/memory/2026-12-18.md", "size": 912},
					{"date": "2026-12-15", "path": "/data/bots/mira/memory/2026-12-15.md", "size": 2210},
				},
				"people": []map[string]any{{"name": "Yin", "path": "/data/bots/mira/people/yin.md"}, {"name": "Ari", "path": "/data/bots/mira/people/ari.md"}},
			})
			return b
		}
		switch {
		case r.URL.Path == "/api/bots":
			w.Write([]byte(`{"bots":[{"id":"mira","slug":"mira","name":"Mira","enabled":true,"dmThreadId":"dm_mira","soulPath":"/data/bots/mira/SOUL.md",
				"channels":[{"platform":"feishu","chatId":"oc_1","name":"产品群"}]},
				{"id":"alma","slug":"alma","name":"Alma","isDefault":true,"enabled":true}],"proposals":[]}`))
			return true
		case r.URL.Path == "/api/bots/mira/routines":
			next := time.Now().Add(3 * time.Hour).UTC().Format(time.RFC3339)
			last := time.Now().Add(-70 * time.Minute).UTC().Format(time.RFC3339)
			w.Write([]byte(`{"routines":[
				{"id":"r1","name":"Morning standup digest","scheduleType":"cron","schedule":"0 9 * * 1-5","executionMode":"isolated","enabled":true,"nextRunAt":"` + next + `",
				 "payload":{"botId":"mira","agentTurn":"Summarize yesterday's threads","deliverTo":"oc_1","deliveryPlatform":"feishu","timezone":"Asia/Shanghai"}},
				{"id":"r2","name":"Check the release feeds","scheduleType":"every","schedule":"2h","executionMode":"main","enabled":true,"nextRunAt":"` + next + `","lastRunAt":"` + last + `",
				 "payload":{"botId":"mira","agentTurn":"Check the release feeds"}},
				{"id":"r3","name":"Weekly retro notes","scheduleType":"cron","schedule":"0 17 * * 5","executionMode":"main","enabled":false,
				 "payload":{"botId":"mira","agentTurn":"Write the retro"}}]}`))
			return true
		case r.URL.Path == "/api/bots/alma/routines":
			w.Write([]byte(`{"routines":[]}`))
			return true
		case r.URL.Path == "/api/bots/mira/memory":
			if r.Method == http.MethodPut {
				rec()
				var b struct{ Content string }
				json.Unmarshal(body, &b)
				mu.Lock()
				memory = b.Content
				mu.Unlock()
			}
			w.Write(memJSON())
			return true
		case r.URL.Path == "/api/bots/alma/memory":
			w.Write([]byte(`{"dir":"/data","memoryPath":"/data/MEMORY.md","memory":"","notes":[],"people":[]}`))
			return true
		case r.URL.Path == "/api/bots/mira/memory/notes/2026-12-19":
			w.Write([]byte(`{"date":"2026-12-19","content":"# 2026-12-19\n\n- Standup moved to 10:00.\n- Yin asked for the release notes draft."}`))
			return true
		case r.URL.Path == "/api/bots/mira/memory/search":
			rec()
			w.Write([]byte(`{"results":[{"source":"file","path":"/data/bots/mira/memory/2026-12-19.md","line":3,"text":"- Standup moved to 10:00."},
				{"source":"memory","id":"m1","content":"Standups are short and async on Fridays","score":0.81}]}`))
			return true
		case strings.HasPrefix(r.URL.Path, "/api/cron/jobs"):
			rec()
			w.Write([]byte(`{"id":"r9"}`))
			return true
		}
		return false
	})
	sh.a.botsRefresh()
	sh.frames(40)

	// The roster says what each bot runs on; the model menu names an outside
	// agent, which may offer the same model as Alma does.
	mira := "cc:opus"
	sh.a.models = []api.Model{
		{ProviderID: "cc", ProviderType: "acp", ProviderName: "Claude Code (ACP)", ID: "opus", Name: "Opus 5.6"},
		{ProviderID: "sub", ProviderType: "claude-subscription", ProviderName: "Claude Subscription", ID: "claude-opus-5-6", Name: "Opus 5.6"},
	}
	sh.a.defaultModel = "sub:claude-opus-5-6"
	for i := range sh.a.bots.bots {
		if sh.a.bots.bots[i].ID == "mira" {
			sh.a.bots.bots[i].Model = &mira
		}
	}
	sh.a.sw.pages["bots"].(*botsSettingsState).editModel = mira
	sh.frames(2)
	// Once in her row, and twice on the menu: its words, and its name to a
	// screen reader.
	if n := len(sh.tt.FindAll("Claude Code · Opus 5.6")); n != 3 || !sh.tt.HasText("Opus 5.6") {
		t.Errorf("Mira's harness is on the page %d times, want her row and her model: %q", n, sh.tt.Texts())
	}

	for _, s := range []string{"Routines", "New routine", "Morning standup digest", "Check the release feeds", "Weekly retro notes",
		"Memory", "Daily notes", "2026-12-19", "1.8 KB", "People · 2", "Yin", "Ari"} {
		if !sh.tt.HasText(s) {
			t.Errorf("missing %q\ntexts: %q", s, sh.tt.Texts())
		}
	}
	joined := strings.Join(sh.tt.Texts(), "\n")
	for _, s := range []string{"Weekdays at 09:00 · Next run in", "→ [Feishu] 产品群", "Every 2 hours · Next run in", "Last run about 1 hour ago",
		"· Paused · Not run yet"} {
		if !strings.Contains(joined, s) {
			t.Errorf("no %q in %q", s, sh.tt.Texts())
		}
	}
	artThumbShot(t, sh.tt, "bots-routines-memory")

	// Search this bot's memory.
	m := sh.a.sw.pages["bots"].(*botsSettingsState).mem
	m.q = "standup"
	sh.a.botMemSearch(m)
	sh.frames(20)
	for _, s := range []string{"2026-12-19.md:3", "Memory · 81%", "Standups are short and async on Fridays"} {
		if !sh.tt.HasText(s) {
			t.Errorf("search: missing %q\ntexts: %q", s, sh.tt.Texts())
		}
	}
	artThumbShot(t, sh.tt, "bots-memory-search")

	// A daily note opens read-only.
	sh.click(t, "2026-12-19")
	sh.frames(30)
	if !sh.tt.HasText("- Yin asked for the release notes draft.") && !strings.Contains(strings.Join(sh.tt.Texts(), "\n"), "release notes draft") {
		t.Errorf("note not shown: %q", sh.tt.Texts())
	}
	artThumbShot(t, sh.tt, "bots-memory-note")
	// The shade is labelled Close too; the button is drawn last.
	cl := sh.tt.FindAll("Close")
	if len(cl) == 0 {
		t.Fatalf("no Close: %q", sh.tt.Texts())
	}
	sh.tt.ClickAt(cl[len(cl)-1].X+cl[len(cl)-1].W/2, cl[len(cl)-1].Y+cl[len(cl)-1].H/2)
	sh.frames(40)
	if m.note.open {
		t.Fatal("note still open after Close")
	}

	// MEMORY.md saves what was edited.
	m.draft = memory + "- Retro moved to Thursday.\n"
	sh.frames(2)
	sh.click(t, "Save MEMORY.md")
	for i := 0; i < 300 && (m.saving || m.data.Memory != m.draft); i++ {
		sh.frames(1)
	}

	// New routine: Deliver to is the DM unless a channel is picked, and
	// Model / effort fold under Advanced.
	sh.click(t, "New routine")
	sh.frames(30)
	for _, s := range []string{"Deliver to", "1:1 DM with Mira", "Advanced"} {
		if !sh.tt.HasText(s) {
			t.Errorf("dialog: missing %q\ntexts: %q", s, sh.tt.Texts())
		}
	}
	if sh.tt.HasText("Reasoning effort") {
		t.Errorf("effort not folded: %q", sh.tt.Texts())
	}
	rt := sh.a.sw.pages["bots"].(*botsSettingsState).rt
	rt.form.prompt = "Post a summary of the day"
	rt.form.kind, rt.form.clock = "daily", "18:00"
	sh.frames(4)
	artThumbShot(t, sh.tt, "bots-routine-new")
	sh.click(t, "Save")
	for i := 0; i < 300 && rt.edit.open; i++ {
		sh.frames(1)
	}
	if rt.edit.open {
		t.Fatal("routine dialog still open after Save")
	}
	sh.frames(40) // its exit

	// Run now and the switch use the cron API.
	sh.click(t, "Run now")
	sh.frames(40)
	sh.clickSwitch(t, "Weekly retro notes")
	sh.frames(20)

	mu.Lock()
	got := append([]string(nil), calls...)
	mu.Unlock()
	want := []string{
		"GET /api/bots/mira/memory/search?limit=20&q=standup",
		"PUT /api/bots/mira/memory?",
		"POST /api/cron/jobs?",
		"POST /api/cron/jobs/r1/run?",
		"POST /api/cron/jobs/r3/toggle?",
	}
	if len(got) != len(want) {
		t.Fatalf("calls %q", got)
	}
	for i, w := range want {
		if !strings.HasPrefix(got[i], w) {
			t.Errorf("call %d %q, want %q", i, got[i], w)
		}
	}
	if !strings.Contains(got[1], "Retro moved to Thursday") {
		t.Errorf("save body %q", got[1])
	}
	var create map[string]any
	json.Unmarshal([]byte(strings.SplitN(got[2], " ", 3)[2]), &create)
	pl, _ := create["payload"].(map[string]any)
	if create["executionMode"] != "main" || create["schedule"] != "0 18 * * *" || pl["botId"] != "mira" || pl["agentTurn"] != "Post a summary of the day" {
		t.Errorf("create %v", create)
	}
	if !strings.Contains(got[4], `"enabled":true`) {
		t.Errorf("toggle %q", got[4])
	}

	// The default agent has Routines and Memory too.
	st := sh.a.sw.pages["bots"].(*botsSettingsState)
	st.selectedBotID = "alma"
	sh.frames(30)
	if !sh.tt.HasText("No routines yet.") || !sh.tt.HasText("No daily notes yet.") {
		t.Errorf("default agent: %q", sh.tt.Texts())
	}
	if st.rt == nil || st.rt.bot.id != "alma" || !st.rt.bot.isDefault {
		t.Fatalf("default agent scope %+v", st.rt)
	}
	sh.click(t, "New routine")
	sh.frames(30)
	if !sh.tt.HasText("Main chat") {
		t.Errorf("default agent deliver: %q", sh.tt.Texts())
	}
	if st.rt.form.botID != "" || !st.rt.form.bot {
		t.Errorf("default agent form %+v", st.rt.form)
	}
}
