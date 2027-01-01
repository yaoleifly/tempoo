package archiver

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const schema = `
CREATE TABLE chat_threads (id TEXT PRIMARY KEY, title TEXT, model TEXT, created_at TEXT, updated_at TEXT, is_incognito INTEGER NOT NULL DEFAULT 0, metadata TEXT);
CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, message TEXT, created_at TEXT);
`

func str(s string) *string { return &s }

func TestB54Markdown(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("X", 8*3600)
	t.Cleanup(func() { time.Local = old })

	th := Thread{ID: "t1", Title: str(`a "b"/c`), CreatedAt: "2026-11-12T01:02:03.000Z", UpdatedAt: nil}
	msgs := []Message{
		{Role: "user", Created: "2026-11-12T01:02:03.000Z", Text: str("[System: from telegram\nx]   hello ")},
		{Role: "assistant", Created: "2026-11-12T23:59:00Z", Text: str("hi")},
		{Role: nil, Created: "bad", Text: str("orphan")},
		{Role: int64(7), Created: "2026-11-12T10:00", Text: str("seven")},
		{Role: "user", Created: "x", Text: str("[System: only]  ")},
		{Role: "user", Created: "x", Text: nil},
	}
	got := strings.Join(BuildMarkdown(th, 9, msgs, FormatTime), "\n")
	want := strings.Join([]string{
		"---", "threadId: t1", `title: "a _b__c"`, "createdAt: 2026-11-12T01:02:03.000Z", "updatedAt: null",
		"model: unknown", "messageCount: 9", "---", "",
		"## User (2026-11-12 09:02)", "", "hello", "",
		"## Assistant (2026-11-13 07:59)", "", "hi", "",
		"## null (NaN-NaN-NaN NaN:NaN)", "", "orphan", "",
		"## 7 (2026-11-12 10:00)", "", "seven", "",
	}, "\n")
	if got != want {
		t.Fatalf("markdown\n%s\nwant\n%s", got, want)
	}

	for _, c := range []struct {
		title *string
		want  string
	}{
		{nil, "2026-11-12_Untitled.md"},
		{str(""), "2026-11-12_Untitled.md"},
		{str("  a \t b  "), "2026-11-12_a_b.md"},
		{str("x:y*z?"), "2026-11-12_x_y_z_.md"},
		// 59 units, then a pair cut in half: U+FFFD.
		{str(strings.Repeat("a", 59) + "😀b"), "2026-11-12_" + strings.Repeat("a", 59) + "�.md"},
	} {
		if got := FileName(Thread{Title: c.title, CreatedAt: "2026-11-12T00:00:00Z"}); got != c.want {
			t.Fatalf("%v: %q", c.title, got)
		}
	}
}

func seed(t *testing.T) *sql.DB {
	db := routetest.DB(t, schema)
	ex := func(q string, a ...any) {
		t.Helper()
		if _, err := db.Exec(q, a...); err != nil {
			t.Fatal(err)
		}
	}
	ex(`INSERT INTO chat_threads (id, title, model, created_at, updated_at) VALUES ('t1', 'One', 'p:m', '2026-11-01T00:00:00.000Z', '2026-11-02T00:00:00.000Z'),
		('t2', 'Two', NULL, '2026-11-03T00:00:00.000Z', '2026-11-04T00:00:00.000Z'),
		('t3', '⏰ Cron: daily', NULL, '2026-11-05T00:00:00.000Z', '2026-11-06T00:00:00.000Z'),
		('t4', 'Empty', NULL, '2026-11-05T00:00:00.000Z', '2026-11-06T00:00:00.000Z')`)
	msg := func(id, thread, created, json string) {
		ex(`INSERT INTO chat_messages VALUES (?, ?, ?, ?)`, id, thread, json, created)
	}
	msg("m2", "t1", "2026-11-01T00:00:02.000Z", `{"role":"assistant","parts":[{"type":"reasoning","text":"no"},{"type":"text","text":"a"},{"type":"text","text":"  "},{"type":"text","text":"b"}]}`)
	msg("m1", "t1", "2026-11-01T00:00:01.000Z", `{"role":"user","parts":[{"type":"text","text":"q"}]}`)
	msg("m3", "t1", "2026-11-01T00:00:03.000Z", `not json`)
	msg("m4", "t2", "2026-11-03T00:00:01.000Z", `{"role":"user","parts":[{"type":"text","text":"two"}]}`)
	msg("m5", "t3", "2026-11-05T00:00:01.000Z", `{"role":"user","parts":[{"type":"text","text":"cron"}]}`)
	return db
}

func files(t *testing.T, dir string) []string {
	t.Helper()
	es, _ := os.ReadDir(dir)
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func eventually(t *testing.T, what string, fn func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if fn() {
			return
		}
	}
	t.Fatalf("timed out: %s", what)
}

func TestB54Service(t *testing.T) {
	old := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = old })
	db := seed(t)
	ws := t.TempDir()
	now := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	s := &Service{DB: func() *sql.DB { return db }, Dir: func(context.Context) (string, error) { return ws, nil },
		Now: func() time.Time { return now }, StartupDelay: time.Hour, Interval: time.Hour, Debounce: 20 * time.Millisecond}
	reg := router.New("")
	s.Register(reg)
	arch := filepath.Join(ws, "threads")

	// Before the archiver is up.
	rec, err := routetest.Do(t, reg, "POST", "/api/threads/archive", "")
	if err != nil || rec.Code != 503 || rec.Body.String() != `{"error":"Thread archiver not initialized"}` {
		t.Fatalf("503: %v %d %s", err, rec.Code, rec.Body)
	}
	s.ArchiveThread("t1") // nothing to do yet

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx, nil); close(done) }()
	eventually(t, "started", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.started })

	// A malformed JSON body is express.json's 400.
	if _, err := routetest.Do(t, reg, "POST", "/api/threads/archive", "{"); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("bad body: %v", err)
	}
	rec, err = routetest.Do(t, reg, "POST", "/api/threads/archive", "")
	if err != nil || rec.Code != 200 || rec.Body.String() != `{"message":"Archive triggered"}` {
		t.Fatalf("archive: %v %d %s", err, rec.Code, rec.Body)
	}
	s.Wait()
	if got := strings.Join(files(t, arch), ","); got != ".archive-state.json,2026-11-01_One.md,2026-11-03_Two.md" {
		t.Fatalf("files %s", got)
	}
	b, _ := os.ReadFile(filepath.Join(arch, "2026-11-01_One.md"))
	if want := "---\nthreadId: t1\ntitle: \"One\"\ncreatedAt: 2026-11-01T00:00:00.000Z\nupdatedAt: 2026-11-02T00:00:00.000Z\nmodel: p:m\nmessageCount: 3\n---\n\n" +
		"## User (2026-11-01 00:00)\n\nq\n\n## Assistant (2026-11-01 00:00)\n\na\nb\n"; string(b) != want {
		t.Fatalf("One.md %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(arch, ".archive-state.json")); string(b) != `{"lastArchiveTime":1794268800000}` {
		t.Fatalf("state %s", b)
	}

	// A turn end: written after the debounce; a cron thread never.
	os.Remove(filepath.Join(arch, "2026-11-03_Two.md"))
	db.Exec(`UPDATE chat_messages SET message = '{"role":"user","parts":[{"type":"text","text":"edited"}]}' WHERE id = 'm4'`)
	s.ArchiveThread("t2")
	s.ArchiveThread("t2")
	s.ArchiveThread("t3")
	s.ArchiveThread("nope")
	eventually(t, "t2 archived", func() bool {
		b, _ := os.ReadFile(filepath.Join(arch, "2026-11-03_Two.md"))
		return strings.HasSuffix(string(b), "\n\nedited\n")
	})

	// The updated pass reads only threads past the watermark.
	os.Remove(filepath.Join(arch, "2026-11-01_One.md"))
	os.Remove(filepath.Join(arch, "2026-11-03_Two.md"))
	db.Exec(`UPDATE chat_threads SET updated_at = '2026-11-11T00:00:00.000Z' WHERE id = 't2'`)
	s.goPass(s.archiveUpdated)
	s.Wait()
	if got := strings.Join(files(t, arch), ","); got != ".archive-state.json,2026-11-03_Two.md" {
		t.Fatalf("updated pass %s", got)
	}

	cancel()
	<-done
	s.ArchiveThread("t1")
	rec, _ = routetest.Do(t, reg, "POST", "/api/threads/archive", "")
	if rec.Code != 503 {
		t.Fatalf("after stop %d", rec.Code)
	}

	// A restart reads the watermark back.
	s2 := &Service{DB: s.DB, Dir: s.Dir, StartupDelay: time.Hour, Interval: time.Hour}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	go s2.Run(ctx2, nil)
	eventually(t, "restart", func() bool { s2.mu.Lock(); defer s2.mu.Unlock(); return s2.started })
	s2.mu.Lock()
	last := s2.last
	s2.mu.Unlock()
	if last != 1794268800000 {
		t.Fatalf("last %v", last)
	}
}

// A renamed thread's archive under its old title goes; another thread's
// file of the same day stays (Discord: Freedom).
func TestDropStaleRenamed(t *testing.T) {
	dir := t.TempDir()
	th := Thread{ID: "t1", CreatedAt: "2026-12-03T10:00:00.000Z"}
	put := func(name, id string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("---\nthreadId: "+id+"\ntitle: \"x\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("2026-12-03_WeChat__old.md", "t1")
	put("2026-12-03_WeChat__new.md", "t1")
	put("2026-12-03_Other.md", "t2")
	put("2026-12-03_Prefix.md", "t10")
	DropStale(dir, "2026-12-03_WeChat__new.md", th)
	for name, want := range map[string]bool{"2026-12-03_WeChat__old.md": false, "2026-12-03_WeChat__new.md": true, "2026-12-03_Other.md": true, "2026-12-03_Prefix.md": true} {
		_, err := os.Stat(filepath.Join(dir, name))
		if (err == nil) != want {
			t.Errorf("%s exists=%v, want %v", name, err == nil, want)
		}
	}
}

// A message of tens of MB (a tool's long output) used to end the server in
// the middle of the pass, again two minutes after every restart, as the
// watermark never moved (Discord: 陈硕_Kaige).
func TestArchivesAChatWithAHugeMessage(t *testing.T) {
	old := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = old })
	db := seed(t)
	output := strings.Repeat("0123456789abcdef", 60<<20/16)
	if _, err := db.Exec(`INSERT INTO chat_messages VALUES ('m9', 't1', ?, '2026-11-01T00:00:09.000Z')`,
		`{"role":"assistant","parts":[{"type":"text","text":"before"},{"type":"tool-Bash","output":"`+output+`"},{"type":"text","text":" "},{"type":"text","text":"after"}]}`); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s := &Service{DB: func() *sql.DB { return db }, Now: func() time.Time { return time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC) }}
	s.dir, s.started = dir, true
	s.archiveUpdated()
	if got := strings.Join(files(t, dir), ","); got != ".archive-state.json,2026-11-01_One.md,2026-11-03_Two.md" {
		t.Fatalf("files %s", got)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "2026-11-01_One.md"))
	if want := "## Assistant (2026-11-01 00:00)\n\na\nb\n\n## Assistant (2026-11-01 00:00)\n\nbefore\nafter\n"; !strings.HasSuffix(string(b), want) || !strings.Contains(string(b), "messageCount: 4\n") {
		t.Fatalf("One.md %.600q", b)
	}
}
