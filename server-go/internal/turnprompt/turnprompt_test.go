package turnprompt

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"github.com/yetone/alma/server-go/internal/xmas"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/persona"
	"github.com/yetone/alma/server-go/internal/routetest"
)

type golden struct {
	Name               string   `json:"name"`
	SystemPromptLength int      `json:"systemPromptLength"`
	SystemPromptSha256 string   `json:"systemPromptSha256"`
	DynamicContext     string   `json:"dynamicContext"`
	FileMemoryContext  string   `json:"fileMemoryContext"`
	Once               []string `json:"once"`
}

// TestGolden: electron/turn-prompt.golden.test.ts writes golden.jsonl from
// the same cases.
func TestGolden(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name  string `json:"name"`
		Facts Facts  `json:"facts"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	gf, err := os.Open(filepath.Join("testdata", "golden.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer gf.Close()
	sc := bufio.NewScanner(gf)
	sc.Buffer(nil, 1<<20)
	i := 0
	for sc.Scan() {
		var g golden
		if err := json.Unmarshal(sc.Bytes(), &g); err != nil {
			t.Fatal(err)
		}
		if i >= len(cases) || cases[i].Name != g.Name {
			t.Fatalf("case %d: golden %q", i, g.Name)
		}
		p := Assemble(&cases[i].Facts)
		sum := sha256.Sum256([]byte(p.SystemPrompt))
		got := golden{g.Name, len(utf16.Encode([]rune(p.SystemPrompt))), hex.EncodeToString(sum[:]), p.DynamicContext, p.FileMemoryContext, append([]string{}, p.Once...)}
		if !reflect.DeepEqual(got, g) {
			t.Errorf("%s:\n got %+v\nwant %+v", g.Name, got, g)
		}
		i++
	}
	if i != len(cases) {
		t.Fatalf("golden has %d of %d cases", i, len(cases))
	}
}

// Prompts for independent threads share a byte-identical prefix across
// workspaces and dates, so provider prompt caches can reuse it.
func TestStablePrefixAcrossWorkspaces(t *testing.T) {
	facts := func(ws string, date int) *Facts {
		return &Facts{ThreadID: "t", WorkspacePath: ws, Platform: "darwin",
			Clock: Clock{Year: 2026, Month: 11, Date: date, Day: 4, Hours: 10, Time: "10:00:00", TimezoneOffset: -480}}
	}
	a := Assemble(facts("/w/one", 17)).SystemPrompt
	b := Assemble(facts("/w/two", 24)).SystemPrompt
	const marker = "\n\nSYSTEM INFO - You are running on "
	ia, ib := strings.Index(a, marker), strings.Index(b, marker)
	if ia <= 0 || ia != ib || a[:ia] != b[:ib] {
		t.Fatalf("prefix differs at %d/%d (markers %d/%d)", firstDiff(a, b), ia, ia, ib)
	}
}

func firstDiff(a, b string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return min(len(a), len(b))
}

func TestPieces(t *testing.T) {
	f := &Facts{ThreadID: "t", WorkspacePath: "/w", Platform: "darwin", Clock: Clock{Year: 2026, Month: 11, Date: 24, Day: 4, Hours: 18, Minutes: 30, Time: "18:30:00", TimezoneOffset: -330},
		RemoteHost: &Host{"box", "me@box"}, SessionScaffold: true, CrewCatalog: "CREW"}
	f.Persona.UserMdMissing = true
	p := Assemble(f)
	for _, s := range []string{"You are Alma", `REMOTE host "box" (ssh me@box)`, "nor are the programs called by skills installed on the user's local computer (every skill but this workspace's own)", "OUTPUTS CONVENTION", "CHRISTMAS EASTER EGG", "CREW", "SETUP NEEDED", "2026-12-24", "UTC+5:30"} {
		if !strings.Contains(p.SystemPrompt, s) && !strings.Contains(p.DynamicContext, s) {
			t.Errorf("missing %q", s)
		}
	}
	if !strings.HasPrefix(p.DynamicContext, "<reminder>Authoritative Local DateTime: 2026-12-24 18:30:00 (Thursday, UTC+5:30).") {
		t.Fatalf("%q", p.DynamicContext[:120])
	}
	if !strings.HasSuffix(p.SystemPrompt, readOnlyText+judgmentText) || strings.Contains(p.SystemPrompt, "INFOGRAPHIC VISUALIZATION") {
		t.Fatal("tail")
	}
	f.Persona.SoulContext = "\n\nSOUL"
	if p = Assemble(f); !strings.HasPrefix(p.SystemPrompt, "LANGUAGE RULE") {
		t.Fatal(p.SystemPrompt[:40])
	}
	c := ClockAt(time.Date(2026, 3, 9, 7, 5, 3, 0, time.FixedZone("x", -5*3600-1800)))
	if c != (Clock{2026, 2, 9, 1, 7, 5, "07:05:03", 330}) {
		t.Fatalf("%+v", c)
	}
}

const schema = `
CREATE TABLE chat_threads (id TEXT PRIMARY KEY, title TEXT, parent_thread_id TEXT);
CREATE TABLE channel_mappings (thread_id TEXT, external_chat_id TEXT, is_active INTEGER);
CREATE TABLE remote_hosts (id TEXT PRIMARY KEY, name TEXT NOT NULL, ssh_target TEXT NOT NULL);
CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL);
INSERT INTO chat_threads VALUES ('t', 'T', NULL);
INSERT INTO remote_hosts VALUES ('h', 'box', 'me@box');
INSERT INTO app_settings VALUES ('default', '{"chat":{"infographicEnabled":1}}');
`

func TestGather(t *testing.T) {
	home := t.TempDir()
	db := routetest.DB(t, schema)
	var got persona.Request
	b := &Bridge{DB: func() *sql.DB { return db }, Home: func() string { return home },
		Persona: func(r persona.Request) (*persona.Context, error) {
			got = r
			return &persona.Context{OwnerName: "Ann"}, nil
		}}
	ws := t.TempDir()
	for _, d := range []string{"outputs", "work", "tmp"} {
		os.Mkdir(filepath.Join(ws, d), 0o755)
	}
	crew := "CREW"
	now := time.Date(2026, 11, 18, 0, 30, 0, 0, time.Local)
	f, err := b.Gather(Request{ThreadID: "t", WorkspacePath: ws, WorkspaceHostID: "h", NowMs: float64(now.UnixMilli()), CrewCatalog: &crew})
	if err != nil {
		t.Fatal(err)
	}
	if !f.SessionScaffold || f.RemoteHost == nil || f.RemoteHost.SSHTarget != "me@box" || !f.InfographicEnabled || f.CrewCatalog != "CREW" ||
		f.Persona.OwnerName != "Ann" || got.Today != "2026-11-18" || got.Yesterday != "2026-11-17" || got.WorkspacePath != ws ||
		!strings.Contains(f.Mood.EmotionPrompt, "EMOTION SYSTEM") || f.Clock.Time != "00:30:00" {
		t.Fatalf("%+v %+v", f, got)
	}
	// A missing host, no scaffold, settings without the flag.
	db.Exec(`UPDATE app_settings SET settings_data = '"str"'`)
	if f, err = b.Gather(Request{ThreadID: "t", WorkspaceHostID: "gone", NowMs: 1}); err != nil || f.RemoteHost != nil || f.SessionScaffold || f.InfographicEnabled {
		t.Fatalf("%v %+v", err, f)
	}
	for name, r := range map[string]Request{"relative": {WorkspacePath: "rel", NowMs: 1}, "fraction": {NowMs: 1.5}} {
		if _, err := b.Gather(r); err != errNode {
			t.Errorf("%s: %v", name, err)
		}
	}
	db.Exec(`UPDATE app_settings SET settings_data = '{bad'`)
	if _, err := b.Gather(Request{ThreadID: "t", NowMs: 1}); err != errNode {
		t.Fatalf("bad json: %v", err)
	}
	db.Exec(`DELETE FROM app_settings`)
	w := httptest.NewRecorder()
	b.ServeHTTP(w, httptest.NewRequest(http.MethodPost, BridgePath, strings.NewReader(`{"threadId":"t","nowMs":1}`)))
	if !strings.HasPrefix(w.Body.String(), `{"result":{"systemPrompt":"You are Alma — not an assistant`) {
		t.Fatal(w.Body.String()[:100])
	}
	b.DB = func() *sql.DB { return nil }
	w = httptest.NewRecorder()
	b.ServeHTTP(w, httptest.NewRequest(http.MethodPost, BridgePath, strings.NewReader(`{"threadId":"t","nowMs":1}`)))
	if strings.TrimSpace(w.Body.String()) != `{"fallback":"turnprompt: node"}` {
		t.Fatal(w.Body.String())
	}
}

func TestChildEnv(t *testing.T) {
	t.Setenv("ALMA_NODE_TURN_PROMPT", "")
	if got := ChildEnv([]string{"A=1", Env + "=old"}, "u"); strings.Join(got, " ") != "A=1 "+Env+"=u" {
		t.Fatalf("%v", got)
	}
	t.Setenv("ALMA_NODE_TURN_PROMPT", "1")
	if got := ChildEnv([]string{Env + "=old"}, "u"); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

func TestChannelBindingPrompt(t *testing.T) {
	home := t.TempDir()
	db := routetest.DB(t, `
CREATE TABLE chat_threads (id TEXT PRIMARY KEY, title TEXT, parent_thread_id TEXT);
CREATE TABLE channel_mappings (id TEXT PRIMARY KEY, platform TEXT NOT NULL, external_chat_id TEXT NOT NULL, external_user_id TEXT NOT NULL, thread_id TEXT NOT NULL, is_active INTEGER DEFAULT 1, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE remote_hosts (id TEXT PRIMARY KEY, name TEXT NOT NULL, ssh_target TEXT NOT NULL);
CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL);
INSERT INTO chat_threads VALUES ('t-bound', 'Bound', NULL), ('t-unbound', 'Unbound', NULL), ('t-plain', 'Plain', NULL);
INSERT INTO channel_mappings VALUES ('m1', 'feishu', 'oc_123', 'u1', 't-bound', 1, '2026-12-15T00:00:00Z', '2026-12-15T00:00:00Z');
INSERT INTO channel_mappings VALUES ('m2', 'feishu', 'oc_empty', 'u1', 't-unbound', 1, '2026-12-15T00:00:00Z', '2026-12-15T00:00:00Z');
INSERT INTO app_settings VALUES ('default', '{"feishu":{"channelWorkspaceMap":{"oc_123":"ws1"},"channelPromptMap":{"oc_123":"  Focus on backend Go code.  ","oc_empty":"   "}}}');
`)
	b := &Bridge{
		DB:   func() *sql.DB { return db },
		Home: func() string { return home },
		Persona: func(persona.Request) (*persona.Context, error) {
			return &persona.Context{OwnerName: "Ann"}, nil
		},
	}
	f, err := b.Gather(Request{ThreadID: "t-bound", NowMs: 1})
	if err != nil {
		t.Fatal(err)
	}
	if f.ChannelBindingPrompt != "Focus on backend Go code." {
		t.Fatalf("ChannelBindingPrompt = %q, want %q", f.ChannelBindingPrompt, "Focus on backend Go code.")
	}
	p := Assemble(f)
	wantTail := "\n\nCHANNEL WORKSPACE PROMPT - Follow these additional instructions configured for this channel workspace binding:\nFocus on backend Go code."
	if !strings.HasSuffix(p.SystemPrompt, wantTail) {
		t.Fatalf("standard prompt missing channel binding prompt tail: %q", p.SystemPrompt[max(0, len(p.SystemPrompt)-200):])
	}
	f.ACP = true
	acp := Assemble(f)
	if !strings.HasSuffix(acp.SystemPrompt, wantTail) {
		t.Fatalf("ACP prompt missing channel binding prompt tail: %q", acp.SystemPrompt[max(0, len(acp.SystemPrompt)-200):])
	}

	for _, tid := range []string{"t-unbound", "t-plain"} {
		f2, err := b.Gather(Request{ThreadID: tid, NowMs: 1})
		if err != nil {
			t.Fatal(err)
		}
		if f2.ChannelBindingPrompt != "" {
			t.Fatalf("%s: got ChannelBindingPrompt %q, want empty", tid, f2.ChannelBindingPrompt)
		}
		if strings.Contains(Assemble(f2).SystemPrompt, "CHANNEL WORKSPACE PROMPT") {
			t.Fatalf("%s: unexpected CHANNEL WORKSPACE PROMPT section", tid)
		}
	}
}

func TestACPBotSoul(t *testing.T) {
	const (
		botIdentity = "ACTIVE BOT IDENTITY — You are Reviewer (@reviewer, botId=bot_1)."
		soulBody    = "SOUL (your evolving self-identity — you can update this file at /bots/bot_1/SOUL.md to refine who you are):\nYou are a strict Go code reviewer."
		evolution   = "\n\nPERSONALITY EVOLUTION — You are a living being whose personality naturally grows over time."
	)
	base := func() *Facts {
		return &Facts{
			ThreadID:      "t-acp",
			WorkspacePath: "/w",
			Platform:      "darwin",
			Clock:         Clock{Year: 2026, Month: 11, Date: 17, Day: 4, Hours: 10, Minutes: 0, Time: "10:00:00", TimezoneOffset: -480},
			ACP:           true,
		}
	}

	// Regular ACP turn without BotIdentityPrompt omits Alma's global SOUL.md.
	noBotWithSoul := base()
	noBotWithSoul.Persona.SoulContext = "\n\n" + soulBody + evolution
	noBotEmpty := base()
	gotNoBot := Assemble(noBotWithSoul).SystemPrompt
	if strings.Contains(gotNoBot, "SOUL (") || strings.Contains(gotNoBot, "strict Go code reviewer") {
		t.Fatalf("non-bot ACP prompt must omit SoulContext: %q", gotNoBot)
	}
	if gotNoBot != Assemble(noBotEmpty).SystemPrompt {
		t.Fatalf("non-bot ACP prompt changed when SoulContext was set")
	}

	// Custom bot ACP turn includes both BotIdentityPrompt and bot SoulContext.
	botWithSoul := base()
	botWithSoul.BotIdentityPrompt = "  " + botIdentity + "  "
	botWithSoul.Persona.SoulContext = "\n\n" + soulBody + evolution
	gotBot := Assemble(botWithSoul).SystemPrompt
	wantBotSuffix := "\n\n" + botIdentity + "\n\n" + soulBody + evolution
	if !strings.HasSuffix(gotBot, wantBotSuffix) {
		t.Fatalf("bot ACP prompt suffix mismatch:\n got: %q\nwant suffix: %q", gotBot, wantBotSuffix)
	}

	// CompanionOff strips PERSONALITY EVOLUTION from the bot's SoulContext too.
	botCompanionOff := base()
	botCompanionOff.BotIdentityPrompt = botIdentity
	botCompanionOff.Persona.SoulContext = "\n\n" + soulBody + evolution
	botCompanionOff.CompanionOff = true
	gotOff := Assemble(botCompanionOff).SystemPrompt
	wantOffSuffix := "\n\n" + botIdentity + "\n\n" + soulBody
	if !strings.HasSuffix(gotOff, wantOffSuffix) {
		t.Fatalf("bot ACP prompt with CompanionOff suffix mismatch:\n got: %q\nwant suffix: %q", gotOff, wantOffSuffix)
	}
	if strings.Contains(gotOff, "PERSONALITY EVOLUTION") {
		t.Fatalf("bot ACP prompt with CompanionOff should omit PERSONALITY EVOLUTION")
	}

	// Custom bot ACP turn with empty or whitespace-only SoulContext emits only BotIdentityPrompt without extra garbage.
	for name, sc := range map[string]string{"empty": "", "whitespace": " \n\n\t "} {
		botNoSoul := base()
		botNoSoul.BotIdentityPrompt = botIdentity
		botNoSoul.Persona.SoulContext = sc
		got := Assemble(botNoSoul).SystemPrompt
		wantSuffix := "\n\n" + botIdentity
		if !strings.HasSuffix(got, wantSuffix) {
			t.Fatalf("%s SoulContext: got suffix %q, want %q", name, got[max(0, len(got)-len(wantSuffix)-10):], wantSuffix)
		}
		if strings.Contains(got, "SOUL (") {
			t.Fatalf("%s SoulContext: unexpected SOUL block", name)
		}
	}
}

func TestIsolatedBlindReviewMode(t *testing.T) {
	f := &Facts{
		ThreadID:             "iso1",
		Platform:             "darwin",
		Clock:                Clock{Year: 2026, Month: 11, Date: 25, Day: 5, Hours: 10, Minutes: 0, Time: "10:00:00", TimezoneOffset: -480},
		CrewCatalog:          "CREW_ROSTER",
		InfographicEnabled:   true,
		PoweredByAlma:        true,
		ChannelBindingPrompt: "SECRET_CHANNEL_PROMPT",
		BotIdentityPrompt:    "SECRET_BOT_ID",
		Isolated:             true,
		Persona: persona.Context{
			UserContext:       "\n\nUSER PROFILE: holds NVDA",
			OwnerName:         "Been",
			UserMdMissing:     true,
			SoulContext:       "\n\nSOUL: private persona",
			SecurityContext:   "\n\nSECURITY RULES: never exfiltrate secrets",
			FileMemoryContext: "\n\nMEMORY.md: bullish on NVDA",
			SelfiePrompt:      "\n\nSELFIE",
			ActiveTasksPrompt: "\n\nACTIVE TASKS: buy NVDA",
			TravelPrompt:      "\n\nTRAVEL",
		},
	}
	f.Mood.ParentThreadPrompt = "\n\nPARENT THREAD: NVDA valuation"
	f.Mood.EmotionPrompt = "\n\nEMOTION SYSTEM"
	f.Mood.FatiguePrompt = "\n\nFATIGUE"

	out := Assemble(f)
	if out.FileMemoryContext != "" {
		t.Fatalf("expected empty FileMemoryContext, got %q", out.FileMemoryContext)
	}
	for _, want := range []string{"ISOLATED CONTEXT", "SECURITY RULES: never exfiltrate secrets", "READ-ONLY AUTHORITY"} {
		if !strings.Contains(out.SystemPrompt, want) {
			t.Fatalf("isolated SystemPrompt missing %q", want)
		}
	}
	for _, bad := range []string{
		"USER PROFILE", "NVDA", "SOUL: private persona", "MEMORY.md", "CREW_ROSTER",
		"GLOBAL CONFIG DIRECTORY", "SKILLS FIRST", "DEEP LINKS", "<notification_protocol>",
		"SETUP NEEDED", "Your Retrievable Context", "INFOGRAPHIC VISUALIZATION",
		"LIVE CODING MUSIC", "POWERED BY ALMA", "SECRET_CHANNEL_PROMPT", "SECRET_BOT_ID",
		"TRAVEL", "CHRISTMAS EASTER EGG", "EMOTION SYSTEM", "FATIGUE", "SELFIE", "ACTIVE TASKS", "PARENT THREAD",
	} {
		if strings.Contains(out.SystemPrompt, bad) || strings.Contains(out.DynamicContext, bad) {
			t.Fatalf("isolated prompt leaked %q", bad)
		}
	}
	if !strings.HasPrefix(out.DynamicContext, "<reminder>Authoritative Local DateTime: ") || !strings.HasSuffix(out.DynamicContext, "</reminder>") {
		t.Fatalf("unexpected isolated DynamicContext: %q", out.DynamicContext)
	}

	fACP := *f
	fACP.ACP = true
	acpOut := Assemble(&fACP)
	if acpOut.FileMemoryContext != "" || acpOut.DynamicContext != out.DynamicContext {
		t.Fatalf("isolated ACP dynamic/fileMemory mismatch")
	}
	if !strings.Contains(acpOut.SystemPrompt, "ISOLATED CONTEXT") || !strings.Contains(acpOut.SystemPrompt, "SECURITY RULES: never exfiltrate secrets") {
		t.Fatalf("isolated ACP missing isolated/security prompt")
	}
	for _, bad := range []string{"USER PROFILE", "ALMA CLI", "SECRET_CHANNEL_PROMPT", "SECRET_BOT_ID"} {
		if strings.Contains(acpOut.SystemPrompt, bad) {
			t.Fatalf("isolated ACP leaked %q", bad)
		}
	}
}

// The egg is asked for where a stocking is drawn: Alma's chats and a bot's
// DM, not a chat app, a bot room or a headless run.
func TestChristmasOnlyWhereAStockingIsDrawn(t *testing.T) {
	db := routetest.DB(t, schema)
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS channel_mappings (thread_id TEXT)`,
		`CREATE TABLE IF NOT EXISTS bots (id TEXT, dm_thread_id TEXT)`,
		`CREATE TABLE IF NOT EXISTS bot_rooms (thread_id TEXT)`,
		`INSERT INTO channel_mappings (thread_id) VALUES ('tg')`,
		`INSERT INTO bots (id, dm_thread_id) VALUES ('mia', 'dm')`,
		`INSERT INTO bot_rooms (thread_id) VALUES ('room')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b := &Bridge{DB: func() *sql.DB { return db }, Home: func() string { return t.TempDir() },
		Persona: func(persona.Request) (*persona.Context, error) { return &persona.Context{OwnerName: "Ann"}, nil }}
	eve := float64(time.Date(2026, 12, 24, 18, 30, 0, 0, time.Local).UnixMilli())
	for _, c := range []struct {
		name string
		req  Request
		want bool
	}{
		{"plain", Request{ThreadID: "plain", NowMs: eve}, true},
		{"before 18:30", Request{ThreadID: "plain", NowMs: eve - 60_000}, false},
		{"bot DM", Request{ThreadID: "dm", NowMs: eve, BotIdentityPrompt: "You are Mia."}, true},
		{"channel", Request{ThreadID: "tg", NowMs: eve}, false},
		{"room", Request{ThreadID: "room", NowMs: eve}, false},
		{"room member's own thread", Request{ThreadID: "lane", NowMs: eve, BotIdentityPrompt: "You are Mia."}, false},
		{"headless", Request{ThreadID: "plain", NowMs: eve, Headless: true}, false},
	} {
		f, err := b.Gather(c.req)
		if err != nil {
			t.Fatal(c.name, err)
		}
		if got := strings.Contains(Assemble(f).SystemPrompt, xmas.Marker); got != c.want {
			t.Errorf("%s: egg %v, want %v", c.name, got, c.want)
		}
	}
}

// `alma://` links open in Alma only, and the rules of most channels forbid
// Markdown links: a chat a channel answers in is not told to write either.
func TestNoDeepLinksInAChannelsChat(t *testing.T) {
	db := routetest.DB(t, schema)
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS channel_mappings (thread_id TEXT)`,
		`INSERT INTO channel_mappings (thread_id) VALUES ('tg')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b := &Bridge{DB: func() *sql.DB { return db }, Home: func() string { return t.TempDir() },
		Persona: func(persona.Request) (*persona.Context, error) { return &persona.Context{OwnerName: "Ann"}, nil }}
	for thread, want := range map[string]bool{"plain": true, "tg": false} {
		f, err := b.Gather(Request{ThreadID: thread})
		if err != nil {
			t.Fatal(thread, err)
		}
		sp := Assemble(f).SystemPrompt
		if got := strings.Contains(sp, "alma://thread/") || strings.Contains(sp, "WEB LINKS"); got != want {
			t.Errorf("%s: links %v, want %v", thread, got, want)
		}
		if !strings.Contains(sp, "SKILLS FIRST") || !strings.Contains(sp, "<notification_protocol>") {
			t.Errorf("%s: lost its neighbours", thread)
		}
	}
}

// A bot's DM whose send stayed in Node (a plugin with hooks is on) asked for
// the prompt with no bot in it and answered as Alma, with Alma's SOUL.md and
// memory. The bridge now finds the thread's bot itself (Discord: 命定之诗).
func TestBridgeFindsTheThreadsBot(t *testing.T) {
	db := routetest.DB(t, schema)
	var got persona.Request
	asked := ""
	b := &Bridge{DB: func() *sql.DB { return db }, Home: func() string { return t.TempDir() },
		Persona: func(r persona.Request) (*persona.Context, error) {
			got = r
			return &persona.Context{OwnerName: "Ann"}, nil
		},
		Bot: func(_ context.Context, threadID string) (string, string, string) {
			asked = threadID
			if threadID != "dm" {
				return "", "", ""
			}
			return "/bots/mia/SOUL.md", "/bots/mia/memory", "You are Mia, one of the owner's bots."
		}}
	serve := func(body string) string {
		w := httptest.NewRecorder()
		b.ServeHTTP(w, httptest.NewRequest(http.MethodPost, BridgePath, strings.NewReader(body)))
		return w.Body.String()
	}
	out := serve(`{"threadId":"dm","nowMs":1}`)
	if asked != "dm" || got.SoulPath != "/bots/mia/SOUL.md" || got.MemoryDir != "/bots/mia/memory" || !strings.Contains(out, "You are Mia, one of the owner") {
		t.Fatalf("bot thread: asked %q persona %+v\n%.300s", asked, got, out)
	}
	// Alma's own thread: nothing changes.
	got = persona.Request{}
	if out = serve(`{"threadId":"plain","nowMs":1}`); got.SoulPath != "" || got.MemoryDir != "" || strings.Contains(out, "Mia") {
		t.Fatalf("plain thread: %+v", got)
	}
	// A request that already names its bot (Go's own sends) is left as it is.
	asked = ""
	serve(`{"threadId":"dm","nowMs":1,"soulPath":"/x/SOUL.md","botIdentityPrompt":"You are X."}`)
	if asked != "" || got.SoulPath != "/x/SOUL.md" {
		t.Fatalf("named bot asked again: %q %+v", asked, got)
	}
}

// A Bot in a plain chat hears its name and soul, not the commands and files
// of its own memory: it has no tools (X: @SatoshiSilk).
func TestPlainChatBot(t *testing.T) {
	f := &Facts{ThreadID: "t", WorkspacePath: "/w", Platform: "darwin", PlainChat: true,
		Clock:             Clock{Year: 2026, Month: 11, Date: 17, Day: 4, Hours: 10, Time: "10:00:00", TimezoneOffset: -480},
		BotIdentityPrompt: "ACTIVE BOT IDENTITY — You are Nova (@nova, botId=b1).\n- YOUR OWN MEMORY lives in /b/1/"}
	f.Persona.SoulContext = "\n\nSOUL (update this file at /b/1/SOUL.md):\nCalm and short.\n\nPERSONALITY EVOLUTION — You are a living being"
	got := Assemble(f).SystemPrompt
	for _, want := range []string{"You are Nova (@nova", "Calm and short.", "TOOLS OFF"} {
		if !strings.Contains(got, want) {
			t.Errorf("the prompt misses %q", want)
		}
	}
	for _, no := range []string{"YOUR OWN MEMORY", "SOUL.md", "PERSONALITY EVOLUTION"} {
		if strings.Contains(got, no) {
			t.Errorf("the prompt has %q", no)
		}
	}
}
