package herdr

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func chatItem(kind, text string) *herdrtranscript.Item {
	return &herdrtranscript.Item{ID: text, Kind: kind, Text: text}
}

func TestChatContentSearch(t *testing.T) {
	// Keeps the user's and the agent's words, not tools or thinking.
	got := ChatMessages([]*herdrtranscript.Item{chatItem("user", "fix the\n  login bug"), chatItem("thinking", "hmm"), chatItem("tool", "ls"), chatItem("assistant", "Done.")})
	if !slices.Equal(got, []string{"fix the login bug", "Done."}) {
		t.Fatal(got)
	}
	// The newest message holding every word, any case or accent.
	messages := []string{"the Café menu is broken", "later: the cafe MENU works now"}
	for _, c := range []struct{ q, want string }{
		{"cafe menu", "later: the cafe MENU works now"},
		{"café broken", "the Café menu is broken"},
		{"menu pizza", ""},
		{"   ", ""},
	} {
		if s, ok := FindInMessages(messages, c.q, 90); s != c.want || ok != (c.want != "") {
			t.Errorf("%q: %q %v", c.q, s, ok)
		}
	}
	// A long message cut down to the words around the match.
	long := strings.Repeat("a", 200) + " needle " + strings.Repeat("b", 200)
	s, _ := FindInMessages([]string{long}, "needle", 60)
	if !strings.HasPrefix(s, "…") || !strings.HasSuffix(s, "…") || !strings.Contains(s, "needle") || utf8.RuneCountInString(s) > 62 {
		t.Fatal(s)
	}
	// A message capped at 4000 UTF-16 units.
	if got := ChatMessages([]*herdrtranscript.Item{chatItem("user", strings.Repeat("x", 5000))}); len(got[0]) != 4000 {
		t.Fatal(len(got[0]))
	}
	// Read again only once the file changed.
	var x ChatTextIndex
	reads := 0
	read := func() ([]*herdrtranscript.Item, error) {
		reads++
		return []*herdrtranscript.Item{chatItem("user", "read "+string(rune('0'+reads)))}, nil
	}
	for _, c := range []struct {
		mtime, size int64
		want        string
	}{{1, 10, "read 1"}, {1, 10, "read 1"}, {2, 12, "read 2"}} {
		if got, _ := x.Messages("/a", c.mtime, c.size, read); !slices.Equal(got, []string{c.want}) {
			t.Fatal(got, c.want)
		}
	}
	x.Keep(map[string]bool{})
	if got, _ := x.Messages("/a", 2, 12, read); !slices.Equal(got, []string{"read 3"}) {
		t.Fatal(got)
	}
	if snip, ok, _ := x.Find("/a", 2, 12, read, "READ", 90); !ok || snip != "read 3" || reads != 3 {
		t.Fatal(snip, ok, reads)
	}
	if Fold("Ünïcödé") != "unicode" || Fold("ABC") != "abc" {
		t.Fatal(Fold("Ünïcödé"))
	}
}

func TestSearchRoute(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	conf := filepath.Join(home, ".claude")
	transcript := filepath.Join(conf, "projects", "-w", rtSession+".jsonl")
	os.MkdirAll(filepath.Dir(transcript), 0o755)
	lines := `{"type":"user","uuid":"u1","timestamp":"2026-12-09T01:00:00.000Z","cwd":"/w","message":{"role":"user","content":"Fix the login bug in the auth form"}}
{"type":"assistant","uuid":"a1","timestamp":"2026-12-09T01:00:01.000Z","message":{"role":"assistant","content":[{"type":"text","text":"Looking at the Café form."}]}}
`
	if err := os.WriteFile(transcript, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	snap := jobj(t, `{"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"claude","cwd":"/w","agent_session":{"agent":"claude","kind":"id","value":"`+rtSession+`"}},
		{"pane_id":"w1:p2","tab_id":"w1:t1","workspace_id":"w1","agent":null,"cwd":"/w"}]}`)
	clock := newFakeClock()
	timers := &runtimeTimers{}
	r := NewRuntime(RuntimeOptions{
		DataDir:         dir,
		Old:             snapsClient(snap),
		NoCore:          true,
		Hub:             HerdrHubOptions{Present: func(s string) bool { return s == hereSock }, Home: home, Clock: clock},
		Now:             func() float64 { return 1_800_000_000_000 },
		After:           timers.after,
		Every:           timers.everyMs,
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            noLsof,
		ClaudeProcesses: noClaudes,
		ClaudeDirs:      func() []string { return []string{conf} },
		CodexHomes:      func() []string { return nil },
		Finders:         func(o SessionNamersOptions) SessionNamersOptions { return o },
	})
	r.Calls.Pause = func(int) {}
	r.Calls.Ps = func() string { return "" }
	r.Calls.Kill = func(float64, string) {}
	r.Start()
	t.Cleanup(r.Stop)
	clock.Advance(2e9)
	r.Listener.Wait()
	reg := router.New("")
	s := &Service{DataDir: dir, Hub: newHub().hub, Runtime: r}
	s.Register(reg)

	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/search?q=a", "", 200), `{"hits":[]}`)
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/search?q=cafe+form", "", 200), `{"hits":[{"pane":"w1:p1","snippet":"Looking at the Café form."}]}`)
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/search?q=%20login%20BUG%20", "", 200), `{"hits":[{"pane":"w1:p1","snippet":"Fix the login bug in the auth form"}]}`)
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/search?q=pizza", "", 200), `{"hits":[]}`)

	src := readNodeSource(t, "index.ts")
	for _, line := range []string{
		"app.get('/api/herdr/search', async (req: Request, res: Response) => {",
		"if (q.length < 2) return res.json({ hits: [] });",
		"res.json({ hits: await svc.searchChats(q.slice(0, 200)) });",
		"res.json({ hits: [], error: { code: 'search_failed', message: err instanceof Error ? err.message : String(err) } });",
		"const panes = ((this.hub.currentSnapshot() as { panes?: PaneSession[] } | null)?.panes ?? []).filter(p => p.agent && !this.remoteAddress(p.pane_id));",
		"const snippet = this.chatText.find(found.transcript.path, stat.mtimeMs, stat.size, () => found.transcript.readBefore(-1, 300).items, query);",
		"if (hits.length < limit) this.chatText.keep(paths);",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("index.ts no longer has %q", line)
		}
	}
	cs := readNodeSource(t, "content-search.ts")
	for _, line := range []string{
		"const MESSAGE_CAP = 4000;",
		"return NON_ASCII_RE.test(text) ? text.normalize('NFD').replace(/\\p{M}/gu, '').toLowerCase() : text.toLowerCase();",
		"const at = folded.length === text.length ? folded.indexOf(firstTerm) : 0;",
		"const start = Math.max(0, at - Math.floor(width / 3));",
		"return (start > 0 ? '…' : '') + text.slice(start, end).trim() + (end < text.length ? '…' : '');",
	} {
		if !strings.Contains(cs, line) {
			t.Errorf("content-search.ts no longer has %q", line)
		}
	}
}

// TestChatTextIndexDrops: the texts go once nobody searches, and a search
// after that reads them again.
func TestChatTextIndexDrops(t *testing.T) {
	var x ChatTextIndex
	reads := 0
	read := func() ([]*herdrtranscript.Item, error) {
		reads++
		return []*herdrtranscript.Item{{Kind: "user", Text: "Größe  one"}, {Kind: "assistant", Text: ""}, {Kind: "assistant", Text: "two\nWörter"}, {Kind: "user", Text: "three"}}, nil
	}
	find := func(q, want string) {
		t.Helper()
		if got, _, err := x.Find("/a", 1, 1, read, q, 90); err != nil || got != want {
			t.Errorf("Find(%q) = %q, %v; want %q", q, got, err, want)
		}
	}
	find("grosse", "")
	find("große", "Größe one")
	find("worter two", "two Wörter")
	find("three", "three")
	find("one two", "") // not in one message
	if reads != 1 {
		t.Fatalf("read %d times", reads)
	}
	x.drop()
	if len(x.files) != 0 {
		t.Fatal("still held")
	}
	if find("three", "three"); reads != 2 {
		t.Fatalf("read %d times, want 2", reads)
	}
}
