package herdrtranscript

import (
	"context"
	"database/sql"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// TestAgySessionGolden runs testdata/agysession-cases.json and compares
// each line to testdata/agysession-golden.jsonl, which
// electron/herdr/agysession.golden.test.ts writes from agy-session.ts
// (HERDR_GOLDEN_UPDATE=1). Each case starts with nothing kept, as a fresh
// import of the module does.
func TestAgySessionGolden(t *testing.T) {
	raw, err := os.ReadFile("testdata/agysession-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonx.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	cases := anyList(get(doc, "cases"))
	goldenRaw, err := os.ReadFile("testdata/agysession-golden.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	golden := strings.Split(strings.TrimSuffix(string(goldenRaw), "\n"), "\n")
	if len(golden) != len(cases) {
		t.Fatalf("golden has %d lines, cases %d", len(golden), len(cases))
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	esc := func(s string) string { return strings.Trim(jsonx.MarshalString(s), `"`) }
	t.Cleanup(agyResetForTest)
	for i, raw := range cases {
		dir := filepath.Join(root, "c"+strconv.Itoa(i))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		agyResetForTest()
		line := jsonx.NewObject()
		line.Set("name", get(raw, "name"))
		line.Set("out", agsRun(t, dir, csFill(raw, dir, "@HOME@")))
		got := strings.ReplaceAll(jsonx.MarshalString(line), esc(dir), "@DIR@")
		if got != golden[i] {
			t.Errorf("case %d:\n go: %s\n ts: %s", i, got, golden[i])
		}
	}
}

// agsNum is the driver's num: NaN as "NaN".
func agsNum(n float64) any {
	if math.IsNaN(n) {
		return "NaN"
	}
	return n
}

func agsOpt(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// agsLogSettings is an AgyLogSettings as JSON: {label, mode}, null for none.
func agsLogSettings(s *AgyLogSettings) any {
	if s == nil {
		return nil
	}
	opt := func(p *string) any {
		if p == nil {
			return nil
		}
		return *p
	}
	return obj("label", opt(s.Label), "mode", opt(s.Mode))
}

func agsPairs(ps []AgyPair) []any {
	out := []any{}
	for _, p := range ps {
		out = append(out, []any{p.Key, p.Value})
	}
	return out
}

func agsLook(l AgyLook) *jsonx.Object {
	panes := l.Panes
	if panes == nil {
		panes = []string{}
	}
	return obj("conversations", agsPairs(l.Conversations), "panes", panes)
}

// agsProcs is the driver's new Map(list): a pane named twice keeps its
// first place and its last processes.
func agsProcs(v any) []AgyPaneProcs {
	out := []AgyPaneProcs{}
	for _, e := range anyList(v) {
		pair := anyList(e)
		pp := AgyPaneProcs{Pane: csStr(pair[0]), Procs: []AgyProcess{}}
		for _, p := range anyList(pair[1]) {
			pp.Procs = append(pp.Procs, AgyProcess{Pid: cfNum(get(p, "pid")), Start: cfNum(get(p, "start"))})
		}
		if i := slices.IndexFunc(out, func(x AgyPaneProcs) bool { return x.Pane == pp.Pane }); i >= 0 {
			out[i].Procs = pp.Procs
		} else {
			out = append(out, pp)
		}
	}
	return out
}

func agsGetenv(env any) func(string) string {
	return func(k string) string { return csStr(get(env, k)) }
}

func agsRoots(v any) []string {
	if r := csStrs(v); r != nil {
		return r
	}
	return []string{}
}

func agsRun(t *testing.T, dir string, c any) []any {
	t.Helper()
	out := []any{}
	at := func(ms float64) time.Time { return time.UnixMilli(int64(ms)) }
	for _, step := range anyList(get(c, "steps")) {
		o := step.(*jsonx.Object)
		kind := o.Keys()[0]
		v := o.Val(kind)
		switch kind {
		case "write":
			p := filepath.Join(dir, csStr(get(v, "path")))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(csStr(get(v, "text"))), 0o644); err != nil {
				t.Fatal(err)
			}
			if m, ok := get(v, "mtime").(float64); ok {
				if err := os.Chtimes(p, at(m), at(m)); err != nil {
					t.Fatal(err)
				}
			}
		case "append":
			n := 1
			if r, ok := get(v, "repeat").(float64); ok {
				n = int(r)
			}
			f, err := os.OpenFile(filepath.Join(dir, csStr(get(v, "path"))), os.O_APPEND|os.O_WRONLY, 0o644)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteString(strings.Repeat(csStr(get(v, "text")), n)); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		case "touch":
			m := cfNum(get(v, "mtime"))
			if err := os.Chtimes(filepath.Join(dir, csStr(get(v, "path"))), at(m), at(m)); err != nil {
				t.Fatal(err)
			}
		case "mkdir":
			if err := os.MkdirAll(filepath.Join(dir, csStr(v)), 0o755); err != nil {
				t.Fatal(err)
			}
		case "rm":
			if err := os.RemoveAll(filepath.Join(dir, csStr(v))); err != nil {
				t.Fatal(err)
			}
		case "symlink":
			p := filepath.Join(dir, csStr(get(v, "path")))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(csStr(get(v, "target")), p); err != nil {
				t.Fatal(err)
			}
		case "sql":
			p := filepath.Join(dir, csStr(get(v, "db")))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite3", "file:"+p)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(context.Background(), csStr(get(v, "exec"))); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
		case "presence":
			out = append(out, agsOpt(PresenceConversation(csStr(v))))
		case "paneOf":
			out = append(out, agsOpt(AgyPaneOf(csStr(v))))
		case "ps":
			out = append(out, agsPairs(ParseAgyPs(csStr(v))))
		case "lsof":
			var written func(string) float64
			if m, ok := get(v, "at").(*jsonx.Object); ok {
				written = func(f string) float64 { return cfNum(m.Val(f)) }
			}
			out = append(out, agsPairs(ParseLsofPresence(csStr(get(v, "text")), written)))
		case "dirs":
			out = append(out, AgyDataDirs(csStr(get(v, "home")), agsGetenv(get(v, "env"))))
		case "logPid":
			if n, ok := AgyLogPid(csStr(v)); ok {
				out = append(out, n)
			} else {
				out = append(out, nil)
			}
		case "logConv":
			out = append(out, agsOpt(AgyLogConversation(csStr(v))))
		case "logs":
			out = append(out, agsLook(AgyLookFromLogs(agsProcs(get(v, "panes")), agsRoots(get(v, "roots")))))
		case "logSettings":
			out = append(out, agsLogSettings(AgyLogSettingsOf(csStr(v), nil)))
		case "live":
			out = append(out, agsLogSettings(AgyLiveSettings(filepath.Join(dir, csStr(v)))))
		case "conv":
			goos := map[string]string{"darwin": "darwin", "linux": "linux", "win32": "windows"}[csStr(get(v, "platform"))]
			if goos == "" {
				goos = "freebsd"
			}
			answers := anyList(get(v, "run"))
			calls := []string{}
			now := cfNum(get(v, "now"))
			s := AgyScan{
				GOOS: goos,
				Run: func(name string, args ...string) string {
					line := strings.Join(append([]string{name}, args...), " ")
					calls = append(calls, line)
					for _, a := range answers {
						if pair := anyList(a); csStr(pair[0]) == line {
							return csStr(pair[1])
						}
					}
					return ""
				},
				Proc:   filepath.Join(dir, "noproc"),
				Now:    func() float64 { return now },
				Home:   filepath.Join(dir, "home"),
				Getenv: agsGetenv(get(v, "env")),
			}
			var processes func() []AgyPaneProcs
			if panes := get(v, "panes"); panes != nil {
				processes = func() []AgyPaneProcs { return agsProcs(panes) }
			}
			l := agsLook(AgyConversations(s, processes))
			l.Set("calls", calls)
			out = append(out, l)
		case "transcript":
			out = append(out, agsOpt(FindAgyTranscript(csStr(get(v, "id")), agsRoots(get(v, "roots")))))
		case "time":
			list := []any{}
			for _, x := range anyList(v) {
				list = append(list, agsNum(AgyTime(csStr(x))))
			}
			out = append(out, list)
		case "url":
			win := cfBool(get(v, "win"))
			list := []any{}
			for _, x := range anyList(get(v, "list")) {
				if p, ok := agyFileURLToPath(csStr(x), win); ok {
					list = append(list, p)
				} else {
					list = append(list, "THROW")
				}
			}
			out = append(out, list)
		case "recent":
			list := []any{}
			for _, r := range AgyRecentConversations(agsRoots(v)) {
				ws := r.Workspaces
				if ws == nil {
					ws = []string{}
				}
				list = append(list, obj("id", r.ID, "workspaces", ws, "at", agsNum(r.At)))
			}
			out = append(out, list)
		case "index":
			if e := AgyIndexEntry(csStr(v)); e != nil {
				out = append(out, obj("count", e.Count, "at", e.At))
			} else {
				out = append(out, nil)
			}
		case "guess":
			var panes []AgyGuessPane
			for _, p := range anyList(get(v, "panes")) {
				panes = append(panes, AgyGuessPane{ID: csStr(get(p, "id")), Cwd: csStr(get(p, "cwd")), Since: cfNum(get(p, "since"))})
			}
			var recent []AgyRecent
			for _, r := range anyList(get(v, "recent")) {
				recent = append(recent, AgyRecent{ID: csStr(get(r, "id")), Workspaces: csStrs(get(r, "workspaces")), At: cfNum(get(r, "at"))})
			}
			claimed := get(v, "claimed")
			out = append(out, agsPairs(GuessAgyConversations(panes, recent, func(pane string) map[string]bool {
				m := map[string]bool{}
				for _, id := range csStrs(get(claimed, pane)) {
					m[id] = true
				}
				return m
			})))
		default:
			t.Fatalf("unknown step %s", kind)
		}
	}
	return out
}

// TestAgyLinuxProc is agyConversations on Linux, which the golden can't
// run (its TypeScript reads the real /proc): each agy's pane from its
// environment, its conversation from the newest presence lock among its
// open files, and the lock's app data folder kept for later.
func TestAgyLinuxProc(t *testing.T) {
	agyResetForTest()
	t.Cleanup(agyResetForTest)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := "0a1b2c3d-1111-4222-8333-444455556666"
	c := "C0FFEE00-3333-4444-8555-666677778888"
	data := filepath.Join(dir, "custom")
	lock := func(id string, ms int64) string {
		p := filepath.Join(data, "presence", id+".lock")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, time.UnixMilli(ms), time.UnixMilli(ms)); err != nil {
			t.Fatal(err)
		}
		return p
	}
	proc := filepath.Join(dir, "proc")
	pid := func(n, env string, fds map[string]string) {
		p := filepath.Join(proc, n)
		if err := os.MkdirAll(filepath.Join(p, "fd"), 0o755); err != nil {
			t.Fatal(err)
		}
		if env != "" {
			if err := os.WriteFile(filepath.Join(p, "environ"), []byte(env), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for fd, target := range fds {
			if err := os.Symlink(target, filepath.Join(p, "fd", fd)); err != nil {
				t.Fatal(err)
			}
		}
	}
	pid("101", "TERM=x\x00HERDR_PANE_ID=p1\x00HOME=/u\x00", map[string]string{"0": "/dev/null", "3": lock(a, 1000), "4": lock(c, 5000)})
	pid("102", "HC_TERMINAL_ID=t2\x00", map[string]string{"1": "/dev/null"})
	pid("103", "HOME=/u\x00", map[string]string{"3": lock("d0d0d0d0-4444-4555-8666-777788889999", 9000)})
	pid("104", "", nil)
	var calls []string
	s := AgyScan{
		GOOS: "linux",
		Run: func(name string, args ...string) string {
			calls = append(calls, name+" "+strings.Join(args, " "))
			return "101\n102\n103\n104\n105\n101\n"
		},
		Proc:   proc,
		Home:   filepath.Join(dir, "home"),
		Getenv: func(string) string { return "" },
	}
	l := AgyConversations(s, nil)
	if got := jsonx.MarshalString(agsLook(l)); got != `{"conversations":[["p1","c0ffee00-3333-4444-8555-666677778888"]],"panes":["p1","hc:t2"]}` {
		t.Fatalf("look = %s", got)
	}
	if len(calls) != 1 || calls[0] != "pgrep -f "+AgyCommand {
		t.Fatalf("calls = %q", calls)
	}
	if dirs := AgyDataDirs(s.Home, s.Getenv); !slices.Contains(dirs, data) {
		t.Fatalf("dirs %q lack %s", dirs, data)
	}
}

const agsID = "7b4b53b1-0bb4-4391-b86e-680cea68e587"

func agsWait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func agsLookOf(pairs [][2]string, panes ...string) AgyLook {
	l := AgyLook{}
	for _, p := range pairs {
		l.Conversations = append(l.Conversations, AgyPair{p[0], p[1]})
		if len(panes) == 0 {
			l.Panes = append(l.Panes, p[0])
		}
	}
	l.Panes = append(l.Panes, panes...)
	return l
}

func TestAgySessionsLookAndChange(t *testing.T) {
	var mu sync.Mutex
	answer := agsLookOf([][2]string{{"p1", agsID}})
	var changes atomic.Int32
	s := NewAgySessions(func() { changes.Add(1) }, AgySessionsOpts{
		Look: func() AgyLook {
			mu.Lock()
			defer mu.Unlock()
			return answer
		},
		Every:  5 * time.Millisecond,
		Recent: func() []AgyRecent { return nil },
	})
	s.Panes([]AgyPane{{ID: "p1"}})
	agsWait(t, "p1", func() bool { f, _ := s.Get("p1"); return f == AgyFound{agsID, true} })
	if n := changes.Load(); n != 1 {
		t.Fatalf("changes = %d", n)
	}
	mu.Lock()
	answer = agsLookOf([][2]string{{"p1", "other"}})
	mu.Unlock()
	agsWait(t, "the move", func() bool { f, _ := s.Get("p1"); return f.ID == "other" })
	if n := changes.Load(); n != 2 {
		t.Fatalf("changes = %d", n)
	}
	s.Panes(nil)
	if _, ok := s.Get("p1"); ok {
		t.Fatal("p1 kept")
	}
	if n := changes.Load(); n != 3 {
		t.Fatalf("changes = %d", n)
	}
}

func TestAgySessionsOneLookOneTimer(t *testing.T) {
	var looks, inFlight, most, n atomic.Int32
	var s *AgySessions
	s = NewAgySessions(
		// The hub redecorates the snapshot, which hands the agy panes back.
		func() { s.Panes([]AgyPane{{ID: "p1"}}) },
		AgySessionsOpts{
			Look: func() AgyLook {
				looks.Add(1)
				cur := inFlight.Add(1)
				for {
					m := most.Load()
					if cur <= m || most.CompareAndSwap(m, cur) {
						break
					}
				}
				time.Sleep(time.Millisecond)
				inFlight.Add(-1)
				return agsLookOf([][2]string{{"p1", "c" + strconv.Itoa(int(n.Add(1)))}})
			},
			Every:  5 * time.Millisecond,
			Recent: func() []AgyRecent { return nil },
		})
	s.Panes([]AgyPane{{ID: "p1"}})
	time.Sleep(120 * time.Millisecond)
	s.Panes(nil)
	if m := most.Load(); m != 1 {
		t.Fatalf("%d looks at once", m)
	}
	// A chain that split on each change would have made thousands by now.
	if l := looks.Load(); l >= 40 || l <= 3 {
		t.Fatalf("%d looks", l)
	}
}

func TestAgySessionsFolderFallback(t *testing.T) {
	a := t.TempDir()
	other := "11111111-2222-3333-4444-555555555555"
	s := NewAgySessions(func() {}, AgySessionsOpts{
		// p2's agy is running but has no conversation yet; p1's process is unreadable (Windows).
		Look:  func() AgyLook { return agsLookOf(nil, "p2") },
		Every: time.Second,
		Recent: func() []AgyRecent {
			return []AgyRecent{{ID: agsID, Workspaces: []string{a}, At: 5000}, {ID: other, Workspaces: []string{a}, At: 4000}}
		},
		Now: func() float64 { return 1000 },
	})
	s.Panes([]AgyPane{{ID: "p1", Cwd: a}, {ID: "p2", Cwd: t.TempDir()}, {ID: "p3", Cwd: t.TempDir(), Session: other}})
	agsWait(t, "p1's guess", func() bool { f, _ := s.Get("p1"); return f == AgyFound{agsID, false} })
	if f, ok := s.Get("p2"); ok {
		t.Fatalf("p2 = %+v", f)
	}
	s.Panes(nil)
}

func TestAgySessionsLogIsSure(t *testing.T) {
	agyResetForTest()
	t.Cleanup(agyResetForTest)
	root := t.TempDir()
	a := "0a1b2c3d-0000-4000-8000-000000000001"
	b := "0a1b2c3d-0000-4000-8000-000000000002"
	if err := os.MkdirAll(filepath.Join(root, "log"), 0o755); err != nil {
		t.Fatal(err)
	}
	text := "I1126 19:45:39.700000       1 server.go:2581] Starting language server process with pid 802\r\n" +
		"I1126 19:45:39.716999     252 conversation_manager.go:1282] Streaming conversation " + a + "\r\n"
	if err := os.WriteFile(filepath.Join(root, "log", "cli-1.log"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	var changes atomic.Int32
	s := NewAgySessions(func() { changes.Add(1) }, AgySessionsOpts{
		Look: func() AgyLook {
			return AgyLookFromLogs([]AgyPaneProcs{{Pane: "hc:t1", Procs: []AgyProcess{{Pid: 802}}}}, []string{root})
		},
		Every:  time.Minute,
		Recent: func() []AgyRecent { return nil },
	})
	s.Panes([]AgyPane{{ID: "hc:t1", Cwd: `C:\work`, Session: b}})
	agsWait(t, "the log's answer", func() bool { f, _ := s.Get("hc:t1"); return f == AgyFound{a, true} })
	if n := changes.Load(); n != 1 {
		t.Fatalf("changes = %d", n)
	}
	s.Panes(nil)
}

// agy's index is read again only when it or its write-ahead log changed.
func TestAgyRecentKept(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "conversation_summaries.db")
	db, err := sql.Open("sqlite3", "file:"+file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	run := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(context.Background(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	run("PRAGMA journal_mode=WAL")
	run("CREATE TABLE conversation_summaries (conversation_id TEXT, workspace_uris TEXT, last_modified_time TEXT, step_count INTEGER)")
	add := func(id string) {
		t.Helper()
		run("INSERT INTO conversation_summaries VALUES (?, ?, ?, 3)", "0193a1b2-c3d4-7e5f-8a9b-00000000000"+id, `["file:///w"]`, "2026-12-20 01:02:03")
	}
	look := func() string {
		var ids []string
		for _, r := range AgyRecentConversations([]string{root}) {
			ids = append(ids, r.ID[len(r.ID)-1:])
		}
		slices.Sort(ids)
		return strings.Join(ids, " ")
	}
	old := time.Now().Add(-time.Hour)
	age := func(at time.Time) {
		t.Helper()
		for _, f := range []string{file, file + "-wal"} {
			if err := os.Chtimes(f, at, at); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
	}
	add("a")
	if got := look(); got != "a" { // written just now: not kept
		t.Fatalf("first look = %q", got)
	}
	if _, ok := agyRecents.m[file]; ok {
		t.Fatal("kept an index written a moment ago")
	}
	age(old)
	if got := look(); got != "a" {
		t.Fatalf("old index = %q", got)
	}
	if _, ok := agyRecents.m[file]; !ok {
		t.Fatal("an index at rest wasn't kept")
	}
	// Proof that it is the kept answer: the file says b too, under its old
	// time and size.
	kept := agyRecents.m[file]
	add("b")
	if got := look(); got != "a b" {
		t.Fatalf("after a write to the log = %q", got)
	}
	age(old)
	agyRecents.m[file] = agyRecentKept{dbStampOf(file), dbStampOf(file + "-wal"), kept.list}
	if got := look(); got != "a" {
		t.Fatalf("an unchanged index was read again: %q", got)
	}
	age(old.Add(time.Minute))
	if got := look(); got != "a b" {
		t.Fatalf("after its time moved = %q", got)
	}
}
