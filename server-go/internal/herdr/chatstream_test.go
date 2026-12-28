package herdr

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// chatRig is a Runtime whose snapshot the test changes, and a chat
// stream's messages as they are sent.
type chatRig struct {
	t     *testing.T
	r     *Runtime
	s     *Service
	clock *fakeClock

	mu   sync.Mutex
	snap *jsonx.Object
	now  float64
	got  []string
}

func newChatRig(t *testing.T, home string, claudeDirs []string, snap *jsonx.Object) *chatRig {
	t.Helper()
	g := &chatRig{t: t, clock: newFakeClock(), snap: snap, now: isoMs(t, "2026-12-01T10:00:00.000Z")}
	b := &fakeBackend{socket: hereSock, sockets: []string{hereSock}, snap: func(*fakeBackend) (*jsonx.Object, error) {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.snap, nil
	}}
	dir := t.TempDir()
	timers := &runtimeTimers{}
	g.r = NewRuntime(RuntimeOptions{
		DataDir:         dir,
		Old:             b,
		NoCore:          true,
		Hub:             HerdrHubOptions{Present: func(s string) bool { return s == hereSock }, Home: home, Clock: g.clock},
		Now:             g.nowMs,
		After:           timers.after,
		Every:           timers.everyMs,
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            noLsof,
		ClaudeProcesses: noClaudes,
		ClaudeDirs:      func() []string { return claudeDirs },
		CodexHomes:      func() []string { return nil },
		Finders:         func(o SessionNamersOptions) SessionNamersOptions { return o },
	})
	g.r.Calls.Pause = func(int) {}
	g.r.Calls.Ps = func() string { return "" }
	g.r.Calls.Kill = func(float64, string) {}
	g.r.Start()
	t.Cleanup(g.r.Stop)
	g.clock.Advance(2e9)
	g.r.Listener.Wait()
	g.s = &Service{DataDir: dir, Hub: newHub().hub, Runtime: g.r}
	g.s.chat.models = &herdrtranscript.ModelReader{Alive: func(int) bool { return false }, Now: time.Now}
	return g
}

func (g *chatRig) nowMs() float64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.now
}

func (g *chatRig) advance(ms float64) {
	g.mu.Lock()
	g.now += ms
	g.mu.Unlock()
}

// setSnap has herdr answer snap, and waits for the runtime to have its
// first pane's session.
func (g *chatRig) setSnap(snap *jsonx.Object) {
	g.t.Helper()
	g.mu.Lock()
	g.snap = snap
	g.mu.Unlock()
	p := objOf(asAnyList(snap.Val("panes"))[0])
	id, _ := p.Val("pane_id").(string)
	want := jsonx.MarshalString(p.Val("agent_session"))
	deadline := time.Now().Add(10 * time.Second)
	for {
		g.clock.Advance(2e9)
		g.r.Listener.Wait()
		got := "null"
		if now := g.r.PaneSession(id); now != nil {
			got = jsonx.MarshalString(now.Val("agent_session"))
		}
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			g.t.Fatalf("the runtime never took the snapshot: %s", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (g *chatRig) send(m *jsonx.Object) {
	g.mu.Lock()
	g.got = append(g.got, jsonx.MarshalString(m))
	g.mu.Unlock()
}

// take is the messages sent since the last take.
func (g *chatRig) take() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := g.got
	g.got = nil
	return out
}

func (g *chatRig) want(want ...string) {
	g.t.Helper()
	got := g.take()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		g.t.Fatalf("sent\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func (g *chatRig) open(pane, from string) *ChatStream {
	g.t.Helper()
	c, closed := g.s.OpenChatStream(pane, from, g.send)
	if closed != nil {
		g.t.Fatalf("closed %+v", closed)
	}
	g.t.Cleanup(c.Stop)
	return c
}

func wantClose(t *testing.T, got *ChatClose, code int, reason string) {
	t.Helper()
	if got == nil || got.Code != code || got.Reason != reason {
		t.Fatalf("close %+v, want %d %q", got, code, reason)
	}
}

func sizeOf(t *testing.T, file string) string {
	t.Helper()
	return strconv.FormatInt(fileSize(t, file), 10)
}

// itemsFrom is what a fresh reader gives from offset: the items message's.
func itemsFrom(t *testing.T, file, format string, offset int64) string {
	t.Helper()
	items, _, err := (&herdrtranscript.Transcript{Path: file, Format: format}).ReadFrom(offset, map[string]*herdrtranscript.Item{})
	if err != nil {
		t.Fatal(err)
	}
	return jsonx.MarshalString(herdrtranscript.ItemsJS(items))
}

func TestChatStreamClaude(t *testing.T) {
	home := t.TempDir()
	conf := filepath.Join(home, ".claude")
	file := filepath.Join(conf, "projects", "-x", rtSession+".jsonl")
	writeRows(t, file, rewindClaudeRows[:4]...)
	paneJSON := func(session string) string {
		s := `{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"claude","agent_status":"working","cwd":"/w"`
		if session != "" {
			s += `,"agent_session":{"agent":"claude","kind":"id","value":"` + session + `"}`
		}
		return s + `}`
	}
	g := newChatRig(t, home, []string{conf}, jobj(t, `{"panes":[`+paneJSON(rtSession)+`]}`))

	if _, closed := g.s.OpenChatStream("w9:p9", "", g.send); closed == nil || closed.Code != 4404 || closed.Reason != "pane_not_found" {
		t.Fatalf("%+v", closed)
	}
	g.want()

	// Opened: a tick at once, and the pane counts as viewed.
	c := g.open("w1:p1", "")
	c.waitModels()
	g.want(`{"type":"tick","end":0}`)
	if !g.r.Use.Viewed("w1:p1") {
		t.Fatal("not viewed")
	}

	// The first tick: everything so far, then the queue and the settings
	// with the models.
	ta := &herdrtranscript.Transcript{Path: file, Format: "claude"}
	st, err := ta.AgentSettings()
	if err != nil {
		t.Fatal(err)
	}
	mc, err := (&herdrtranscript.ModelReader{Alive: func(int) bool { return false }, Now: time.Now}).Get(file, rtSession, st.Cwd)
	if err != nil {
		t.Fatal(err)
	}
	var models any
	if mc != nil {
		models = mc.JS()
	}
	end := sizeOf(t, file)
	if c.Tick() != nil {
		t.Fatal("closed")
	}
	g.want(
		`{"type":"items","items":`+itemsFrom(t, file, "claude", 0)+`,"end":`+end+`}`,
		`{"type":"queued","queued":[]}`,
		`{"type":"settings","settings":`+jsonx.MarshalString(st.JS(models))+`}`,
	)
	// Nothing new: nothing sent, the queue not looked at again.
	c.Tick()
	g.want()

	// Appended lines go out alone; the queue and settings are as they were.
	n, _ := strconv.ParseInt(end, 10, 64)
	appendRows(t, file, rewindClaudeRows[4:]...)
	end = sizeOf(t, file)
	c.Tick()
	g.want(`{"type":"items","items":` + itemsFrom(t, file, "claude", n) + `,"end":` + end + `}`)

	// Ten quiet seconds: a tick says the link is alive.
	g.advance(9_999)
	c.Tick()
	g.want()
	g.advance(1)
	c.Tick()
	g.want(`{"type":"tick","end":` + end + `}`)

	// An offset past the end follows from the end; a bad one from the top.
	c2 := g.open("w1:p1", "99999999999999999999999")
	g.want(`{"type":"tick","end":` + end + `}`)
	c2.Stop()
	c3 := g.open("w1:p1", " -5")
	g.want(`{"type":"tick","end":0}`)
	c3.Stop()
	c4 := g.open("w1:p1", "12abc")
	g.want(`{"type":"tick","end":12}`)
	c4.Stop()

	// A pane whose session is unknown for a moment (across /clear) keeps a
	// Claude stream.
	g.setSnap(jobj(t, `{"panes":[`+paneJSON("")+`]}`))
	if c.Tick() != nil {
		t.Fatal("closed")
	}
	g.want()

	// The file got shorter: replaced, the client starts over.
	if err := os.Truncate(file, 10); err != nil {
		t.Fatal(err)
	}
	wantClose(t, c.Tick(), 1000, "transcript replaced")
	g.want(`{"type":"session_changed","session_id":"` + rtSession + `"}`)
	c.Stop()
	if g.r.Use.Viewed("w1:p1") {
		t.Fatal("still viewed")
	}

	// Another session in the pane.
	writeRows(t, file, rewindClaudeRows...)
	g.setSnap(jobj(t, `{"panes":[`+paneJSON(rtSession)+`]}`))
	c5 := g.open("w1:p1", end)
	g.want(`{"type":"tick","end":` + end + `}`)
	g.setSnap(jobj(t, `{"panes":[`+paneJSON("9a8b7c6d-0000-4000-8000-000000000001")+`]}`))
	wantClose(t, c5.Tick(), 1000, "session changed")
	g.want(`{"type":"session_changed","session_id":"9a8b7c6d-0000-4000-8000-000000000001"}`)
}

func TestChatStreamPi(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const sid = "0b1c2d3e-4f50-4617-8899-aabbccddeeff"
	file := filepath.Join(home, ".pi", "agent", "sessions", "--w--", "2026-12-01T10-00-00-000Z_"+sid+".jsonl")
	rows := []string{
		`{"type":"session","version":3,"id":"` + sid + `","timestamp":"2026-12-01T10:00:00.000Z","cwd":"/w"}`,
		`{"type":"message","id":"u1","parentId":null,"timestamp":"2026-12-01T10:00:01.000Z","message":{"role":"user","content":[{"type":"text","text":"hi"},{"type":"text","text":"there"}],"timestamp":1764583201000}}`,
	}
	writeRows(t, file, rows...)
	live := filepath.Join(home, ".cache", "alma", "pi-live", sid+".json")
	writeLive := func(text string) {
		t.Helper()
		os.MkdirAll(filepath.Dir(live), 0o755)
		body := `{"at":1764583202500,"message":{"role":"assistant","content":[{"type":"text","text":` + jsonx.MarshalString(text) + `}],"timestamp":1764583202000}}`
		if err := os.WriteFile(live, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeLive("thinking")
	pane := func(session bool) *jsonx.Object {
		s := `{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"pi","agent_status":"working","cwd":"/w"`
		if session {
			s += `,"agent_session":{"agent":"pi","kind":"id","value":"` + sid + `"}`
		}
		return jobj(t, `{"panes":[`+s+`}]}`)
	}
	g := newChatRig(t, home, nil, pane(true))
	tr := &herdrtranscript.Transcript{Path: file, Format: "pi"}
	liveItems := func(text string) string {
		m := jobj(t, `{"role":"assistant","content":[{"type":"text","text":`+jsonx.MarshalString(text)+`}],"timestamp":1764583202000}`)
		items := tr.ParsePiLive(m)
		if len(items) == 0 {
			t.Fatal("no live items")
		}
		s := jsonx.MarshalString(herdrtranscript.ItemsJS(items))
		if !strings.HasSuffix(s, `"streaming":true}]`) {
			t.Fatal(s)
		}
		return s
	}

	// The reply being written goes out at once, after the tick.
	c := g.open("w1:p1", "")
	g.want(`{"type":"tick","end":0}`, `{"type":"items","items":`+liveItems("thinking")+`,"end":0}`)

	// The file's lines; the live file has not moved, so it isn't sent again.
	end := sizeOf(t, file)
	st, err := tr.AgentSettings()
	if err != nil {
		t.Fatal(err)
	}
	c.Tick()
	g.want(
		`{"type":"items","items":`+itemsFrom(t, file, "pi", 0)+`,"end":`+end+`}`,
		`{"type":"queued","queued":[]}`,
		`{"type":"settings","settings":`+jsonx.MarshalString(st.JS(nil))+`}`,
	)
	// More of the reply.
	writeLive("thinking harder")
	c.Tick()
	g.want(`{"type":"items","items":` + liveItems("thinking harder") + `,"end":` + end + `}`)

	// The reply finished: its line, and the live file left behind is never replayed.
	n, _ := strconv.ParseInt(end, 10, 64)
	appendRows(t, file, `{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-12-01T10:00:03.000Z","message":{"role":"assistant","content":[{"type":"text","text":"done"}],"timestamp":1764583202000}}`)
	writeLive("done")
	end = sizeOf(t, file)
	c.Tick()
	got := g.take()
	if len(got) == 0 || got[0] != `{"type":"items","items":`+itemsFrom(t, file, "pi", n)+`,"end":`+end+`}` {
		t.Fatal(got)
	}
	for _, m := range got {
		if strings.Contains(m, "streaming") {
			t.Fatal(got)
		}
	}

	// A pi run anew in the pane has no session yet: the stream starts over.
	g.setSnap(pane(false))
	wantClose(t, c.Tick(), 1000, "session changed")
	g.want(`{"type":"session_changed","session_id":null}`)

	// An omp session file under ~/.omp/agent/sessions is followed live too.
	ompFile := filepath.Join(home, ".omp", "agent", "sessions", "-w-proj", "2026-12-01T10-00-00-000Z_"+sid+".jsonl")
	if f := (&ChatStream{r: g.r, t: &herdrtranscript.Transcript{Path: ompFile, Format: "pi"}}).piLiveFollow(); f == nil {
		t.Fatal("did not follow omp session")
	}

	// A copy of another machine's pi session (not under ~/.pi or ~/.omp) has no live follow.
	if f := (&ChatStream{r: g.r, t: &herdrtranscript.Transcript{Path: filepath.Join(home, "copies", "x_"+sid+".jsonl"), Format: "pi"}}).piLiveFollow(); f != nil {
		t.Fatal("followed a copy")
	}
}

func TestChatSessionLeft(t *testing.T) {
	for _, c := range []struct {
		format, followed string
		current          any
		known, want      bool
	}{
		{"claude", "a", "a", true, false},
		{"claude", "a", "b", true, true},
		{"claude", "a", nil, true, false},
		{"claude", "a", "", true, false},
		{"pi", "a", nil, true, true},
		{"pi", "a", nil, false, false},
		{"pi", "a", "a", true, false},
		{"codex", "1", float64(1), true, true},
		{"codex", "a", nil, true, false},
	} {
		if got := ChatSessionLeft(c.format, c.followed, c.current, c.known); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
	if !ChatSessionLeft("codex", "a", nil, true, true) {
		t.Errorf("expected ChatSessionLeft=true for codex when explicitlyLeft and current is nil")
	}
	if ChatSessionLeft("codex", "a", nil, false, true) {
		t.Errorf("expected ChatSessionLeft=false when pane is unknown")
	}
	if ChatSessionLeft("codex", "a", "a", true, true) {
		t.Errorf("expected ChatSessionLeft=false while current still matches followed")
	}
}

func TestChatStreamCodexLeftEmitsSessionChanged(t *testing.T) {
	home := t.TempDir()
	sid := "0199a000-0000-7000-8000-000000000099"
	rollout := filepath.Join(home, ".codex", "sessions", "2026", "12", "16", "rollout-2026-12-16T00-00-00-"+sid+".jsonl")
	writeRows(t, rollout,
		`{"timestamp":"2026-12-16T00:00:00.000Z","type":"session_meta","payload":{"id":"`+sid+`","cwd":"/w","originator":"codex-tui"}}`,
		`{"timestamp":"2026-12-16T00:00:01.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}}`,
	)
	withSession := jobj(t, `{"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"codex","agent_status":"idle","cwd":"/w","agent_session":{"agent":"codex","kind":"id","value":"`+sid+`"}}]}`)
	withoutSession := jobj(t, `{"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"codex","agent_status":"idle","cwd":"/w"}]}`)

	end := sizeOf(t, rollout)
	g := newChatRig(t, home, nil, withSession)
	g.r.codex = herdrtranscript.NewCodexSessionFinder(herdrtranscript.CodexSessionFinderDeps{Home: home})
	c := g.open("w1:p1", end)
	g.want(`{"type":"tick","end":` + end + `}`)

	// Temporary miss without NoteLeft keeps the stream alive.
	g.setSnap(withoutSession)
	if cl := c.Tick(); cl != nil {
		t.Fatalf("unexpected close on temporary codex session miss: %+v", cl)
	}
	for _, msg := range g.take() {
		if strings.Contains(msg, `"session_changed"`) {
			t.Fatalf("unexpected session_changed on temporary miss: %s", msg)
		}
	}

	// Explicit /new (NoteLeft) immediately emits session_changed so clients clear stale messages.
	g.r.codex.NoteLeft("w1:p1", sid, 1_000)
	wantClose(t, c.Tick(), 1000, "session changed")
	g.want(`{"type":"session_changed","session_id":null}`)
}

func TestChatStreamNodeSource(t *testing.T) {
	src := readNodeSource(t, "index.ts")
	for _, line := range []string{
		"let offset = Math.max(0, Number.parseInt(url.searchParams.get('from') ?? '0', 10) || 0);",
		"if (initStat !== null && offset > initStat.size) offset = initStat.size;",
		"const seed = transcript.readBefore(offset, 40).items;",
		"if (chatSessionLeft(transcript.format, sessionId, current, svc.hasPane(pane), left)) {",
		"const ownFile = agy && isAgyHistoryCopy(transcript.path) && ++agyCopyTicks % AGY_INDEX_TICKS === 0 && findAgyTranscript(sessionId) !== null;",
		"if ((now !== null && now.size < offset) || replacedIno || pathMoved || (agy && agyRewound()) || ownFile) {",
		"branch = transcript.agyRewindAfter(offset) && offset > 0 ? '?' : transcript.agyBranch();",
		"if (agents.size > 0 && ++agentTicks % AGENT_CHECK_TICKS === 0) {",
		"if (++modelTicks % MODEL_CHECK_TICKS === 0) checkModels();",
		"if (Date.now() - lastSent >= CHAT_TICK_MS) send({ type: 'tick', end: offset });",
		"if (tools.size > 200) for (const [k, v] of tools) if (v.tool?.done) tools.delete(k);",
		"send({ type: 'tick', end: offset });",
		"return id && roots.some(r => transcript.path.startsWith(r)) ? new PiLiveFollow(transcript.path, id) : null;",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("index.ts no longer has %q", line)
		}
	}
	for _, c := range []struct{ name, value string }{
		{"STREAM_POLL_MS", strconv.Itoa(streamPollMS)},
		{"AGENT_CHECK_TICKS", strconv.Itoa(agentCheckTicks)},
		{"MODEL_CHECK_TICKS", strconv.Itoa(modelCheckTicks)},
		{"AGY_INDEX_TICKS", strconv.Itoa(agyIndexTicks)},
		{"CHAT_TICK_MS", "10_000"},
		{"PING_MS", "20_000"},
	} {
		if !strings.Contains(src, "const "+c.name+" = "+c.value+";") {
			t.Errorf("index.ts %s is not %s", c.name, c.value)
		}
	}
	tsrc := readNodeSource(t, "transcript.ts")
	if !strings.Contains(tsrc, "return this.parsePi(Buffer.from(line), null).map(item => ({ ...item, streaming: true }));") {
		t.Error("transcript.ts parsePiLive changed")
	}
}

func TestChatStreamAgyRewound(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, ".gemini", "antigravity-cli", "brain", agySession, ".system_generated", "logs", "transcript.jsonl")
	writeRows(t, file, agyRows...)
	g := newChatRig(t, home, nil, jobj(t, `{"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"agy","agent_status":"idle","cwd":"/w","agent_session":{"agent":"agy","kind":"id","value":"`+agySession+`"}}]}`))

	c := g.open("w1:p1", "")
	g.want(`{"type":"tick","end":0}`)
	end := sizeOf(t, file)
	if c.Tick() != nil {
		t.Fatal("closed")
	}
	if got := g.take(); len(got) != 2 || got[0] != `{"type":"items","items":`+itemsFrom(t, file, "agy", 0)+`,"end":`+end+`}` {
		t.Fatal(got)
	}
	for range agyIndexTicks {
		if c.Tick() != nil {
			t.Fatal("closed")
		}
	}
	g.want()

	// agy rewound to before the second message: a step again from 2 is
	// another branch, and the client reloads to drop the abandoned one.
	appendRows(t, file, agyRow(2, "USER_INPUT", "2026-11-30T10:03:00Z", "b.txt, smaller"))
	wantClose(t, c.Tick(), 1000, "transcript replaced")
	g.want(`{"type":"session_changed","session_id":"` + agySession + `"}`)
	c.Stop()

	// Rewound between the client's page and its stream: the page is the
	// old branch, so the first tick sends it back.
	c2 := g.open("w1:p1", end)
	g.want(`{"type":"tick","end":` + end + `}`)
	wantClose(t, c2.Tick(), 1000, "transcript replaced")
	g.want(`{"type":"session_changed","session_id":"` + agySession + `"}`)
	c2.Stop()

	// A page read on the new branch follows it.
	now := sizeOf(t, file)
	c3 := g.open("w1:p1", now)
	g.want(`{"type":"tick","end":` + now + `}`)
	for range agyIndexTicks + 1 {
		if closed := c3.Tick(); closed != nil {
			t.Fatalf("%+v", closed)
		}
	}
}

func TestChatStreamAgyLateFullUpgrade(t *testing.T) {
	home := t.TempDir()
	logsDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", agySession, ".system_generated", "logs")
	file := filepath.Join(logsDir, "transcript.jsonl")
	fullFile := filepath.Join(logsDir, "transcript_full.jsonl")

	compact := agyRow(1, "PLANNER_RESPONSE", "2026-12-15T10:00:01Z", "_spool\n\n<truncated 2740 bytes>\nfall through")
	fullText := "_spool\n\n" + strings.Repeat("expanded code line\n", 150) + "fall through"
	full := agyRow(1, "PLANNER_RESPONSE", "2026-12-15T10:00:01Z", fullText)

	writeRows(t, file, agyRow(0, "USER_INPUT", "2026-12-15T10:00:00Z", "<USER_REQUEST>\nexplain\n</USER_REQUEST>"), compact)
	g := newChatRig(t, home, nil, jobj(t, `{"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"agy","agent_status":"idle","cwd":"/w","agent_session":{"agent":"agy","kind":"id","value":"`+agySession+`"}}]}`))

	c := g.open("w1:p1", "")
	defer c.Stop()
	g.want(`{"type":"tick","end":0}`)
	if c.Tick() != nil {
		t.Fatal("closed")
	}
	first := g.take()
	if len(first) == 0 || !strings.Contains(first[0], "<truncated 2740 bytes>") {
		t.Fatalf("expected initial truncated item, got %v", first)
	}

	// Late-arriving transcript_full.jsonl upgrades agy:1 in place on the next tick.
	writeRows(t, fullFile, full)
	if c.Tick() != nil {
		t.Fatal("closed")
	}
	upgraded := g.take()
	if len(upgraded) != 1 || !strings.Contains(upgraded[0], `"id":"agy:1"`) || !strings.Contains(upgraded[0], "expanded code line") || strings.Contains(upgraded[0], "<truncated") {
		t.Fatalf("expected upgraded full agy:1 item, got %v", upgraded)
	}
	// Already resolved: subsequent ticks emit nothing.
	if c.Tick() != nil {
		t.Fatal("closed")
	}
	g.want()
}

func TestChatStreamTodosPushAndDedup(t *testing.T) {
	home := t.TempDir()
	conf := filepath.Join(home, ".claude")
	file := filepath.Join(conf, "projects", "-x", rtSession+".jsonl")
	writeRows(t, file, `{"type":"user","uuid":"u1","timestamp":"2026-12-01T10:00:00Z","cwd":"/w","message":{"role":"user","content":"start"}}`)
	g := newChatRig(t, home, []string{conf}, jobj(t, `{"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"claude","agent_status":"working","cwd":"/w","agent_session":{"agent":"claude","kind":"id","value":"`+rtSession+`"}}]}`))

	c := g.open("w1:p1", sizeOf(t, file))
	c.waitModels()
	g.want(`{"type":"tick","end":` + sizeOf(t, file) + `}`)

	// Append a TodoWrite tool_use: stream emits items followed by a todos update.
	appendRows(t, file, `{"type":"assistant","uuid":"a1","timestamp":"2026-12-01T10:00:01Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"td1","name":"TodoWrite","input":{"todos":[{"content":"Step A","status":"in_progress"},{"content":"Step B","status":"pending"}]}}]}}`)
	if c.Tick() != nil {
		t.Fatal("closed")
	}
	msgs := g.take()
	wantTodos := `{"type":"todos","todos":[{"content":"Step A","status":"in_progress"},{"content":"Step B","status":"pending"}]}`
	foundTodos := false
	for _, m := range msgs {
		if m == wantTodos {
			foundTodos = true
		}
	}
	if !foundTodos {
		t.Fatalf("expected todos push %s in %v", wantTodos, msgs)
	}

	// Tool result for the same TodoWrite does not re-emit identical todos.
	appendRows(t, file, `{"type":"user","uuid":"u2","timestamp":"2026-12-01T10:00:02Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"td1","content":"ok"}]}}`)
	if c.Tick() != nil {
		t.Fatal("closed")
	}
	for _, m := range g.take() {
		if strings.Contains(m, `"type":"todos"`) {
			t.Fatalf("unexpected duplicate todos push: %s", m)
		}
	}

	// Explicit clear (with tool_result completing it) pushes an empty todos array.
	appendRows(t, file,
		`{"type":"assistant","uuid":"a2","timestamp":"2026-12-01T10:00:03Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"td2","name":"TodoWrite","input":{"todos":[]}}]}}`,
		`{"type":"user","uuid":"u3","timestamp":"2026-12-01T10:00:04Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"td2","content":"cleared"}]}}`,
	)
	if c.Tick() != nil {
		t.Fatal("closed")
	}
	cleared := false
	for _, m := range g.take() {
		if m == `{"type":"todos","todos":[]}` {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("expected cleared todos push")
	}
}
