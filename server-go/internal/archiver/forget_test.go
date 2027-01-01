package archiver

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/trash"
)

// archive is a file the archiver wrote for a chat, under dir.
func archive(t *testing.T, dir, id, title, created string) string {
	t.Helper()
	th := Thread{ID: id, Title: &title, CreatedAt: created, UpdatedAt: &created}
	text := "secret of " + id
	md := strings.Join(BuildMarkdown(th, 1, []Message{{Role: "user", Created: created, Text: &text}}, FormatTime), "\n")
	name := FileName(th)
	write(t, filepath.Join(dir, name), md)
	return name
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func markdown(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	for _, n := range files(t, dir) {
		if strings.HasSuffix(n, ".md") {
			out = append(out, n)
		}
	}
	return strings.Join(out, ",")
}

func must(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

// up is a started archiver over seed's chats, its passes run by the test.
func up(t *testing.T) (*Service, *sql.DB, string) {
	t.Helper()
	db := seed(t)
	dir := t.TempDir()
	s := &Service{DB: func() *sql.DB { return db }, Debounce: 5 * time.Millisecond,
		Now: func() time.Time { return time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC) }}
	s.dir, s.started = dir, true
	t.Cleanup(func() { s.Stop(); s.Wait() })
	return s, db, dir
}

const lane = `{"botLane":{"botId":"b","roomThreadId":"t1"}}`

// An incognito chat and a bot room's lane are written on no path: the
// updated pass, a full rebuild, a turn's end.
func TestPrivateChatsAreNotArchived(t *testing.T) {
	s, db, dir := up(t)
	must(t, db, `UPDATE chat_threads SET is_incognito = 1 WHERE id = 't1'`)
	must(t, db, `UPDATE chat_threads SET metadata = ? WHERE id = 't2'`, lane)
	must(t, db, `INSERT INTO chat_threads (id, title, created_at, updated_at, metadata) VALUES ('t5', 'Open', '2026-11-07T00:00:00.000Z', '2026-11-07T00:00:00.000Z', '{"x":1}')`)
	must(t, db, `INSERT INTO chat_messages VALUES ('m6', 't5', '{"role":"user","parts":[{"type":"text","text":"open"}]}', '2026-11-07T00:00:01.000Z')`)
	for name, pass := range map[string]func(){"updated": s.archiveUpdated, "all": s.archiveAll} {
		os.Remove(filepath.Join(dir, "2026-11-07_Open.md"))
		s.last = 0
		pass()
		s.Wait()
		if got := markdown(t, dir); got != "2026-11-07_Open.md" {
			t.Fatalf("%s: %s", name, got)
		}
	}
	os.Remove(filepath.Join(dir, "2026-11-07_Open.md"))
	for _, id := range []string{"t1", "t2", "t5"} {
		s.ArchiveThread(id)
	}
	eventually(t, "the open chat", func() bool { return markdown(t, dir) == "2026-11-07_Open.md" })
	time.Sleep(50 * time.Millisecond)
	s.Wait()
	if got := markdown(t, dir); got != "2026-11-07_Open.md" {
		t.Fatalf("turn end: %s", got)
	}
}

// A chat made incognito after it was archived loses its file: by the
// broadcast, by the end of its next turn, or in the next pass.
func TestIncognitoSwitchedOnLater(t *testing.T) {
	for name, tell := range map[string]func(*Service){
		"broadcast": func(s *Service) {
			s.Observe([]byte(`{"type":"thread_updated","data":{"id":"t1","title":"One","isIncognito":true},"timestamp":"x"}`))
		},
		"turn end": func(s *Service) { s.ArchiveThread("t1") },
		"pass":     func(s *Service) { s.archiveUpdated() },
	} {
		t.Run(name, func(t *testing.T) {
			s, db, dir := up(t)
			s.archiveUpdated()
			if got := markdown(t, dir); got != "2026-11-01_One.md,2026-11-03_Two.md" {
				t.Fatal(got)
			}
			must(t, db, `UPDATE chat_threads SET is_incognito = 1, updated_at = '2026-11-11T00:00:00.000Z' WHERE id = 't1'`)
			tell(s)
			eventually(t, "removed", func() bool { return markdown(t, dir) == "2026-11-03_Two.md" })
		})
	}
}

// Only a deletion and incognito switched on are acted on, from the frame's
// own fields and not from words in a title.
func TestObserve(t *testing.T) {
	s, _, dir := up(t)
	s.archiveUpdated()
	const both = "2026-11-01_One.md,2026-11-03_Two.md"
	for _, f := range []string{
		`{"type":"thread_updated","data":{"id":"t1","title":"\"isIncognito\":true","isIncognito":false}}`,
		`{"type":"thread_updated","data":{"id":"gone","metadata":{"isIncognito":true},"isIncognito":false}}`,
		`{"type":"message_delta","data":{"id":"t1","text":"{\"type\":\"thread_deleted\""}}`,
		`{"type":"thread_deleted"`, `{"type":"thread_deleted","data":null}`, `{"type":"thread_deleted","data":{"id":7}}`, ``,
	} {
		s.Observe([]byte(f))
	}
	if s.gone != nil || s.forgetting {
		t.Fatalf("taken: %v", s.gone)
	}
	// Still in the database: not deleted, whatever was said.
	s.Observe([]byte(`{"type":"thread_deleted","data":{"id":"t1"}}`))
	s.Wait()
	if got := markdown(t, dir); got != both {
		t.Fatal(got)
	}
}

// A deleted chat loses its archives under every name; the other chats' and
// the user's own Markdown stay. A chat back from Recently Deleted keeps its
// file, and is written again when it is gone.
func TestDeletedChat(t *testing.T) {
	s, db, dir := up(t)
	s.archiveUpdated()
	archive(t, dir, "t1", "An older name", "2026-11-01T00:00:00.000Z")
	archive(t, dir, "t1", "two\nlines", "2026-11-01T00:00:00.000Z")
	write(t, filepath.Join(dir, "2026-11-08_notes.md"), "---\nthreadId: t1\ntitle: \"mine\"\n---\nabout that chat\n")
	write(t, filepath.Join(dir, "notes.md"), "threadId: t1\n")
	keep := "2026-11-03_Two.md,2026-11-08_notes.md,notes.md"

	must(t, db, `DELETE FROM chat_threads WHERE id = 't1'`)
	s.Observe([]byte(`{"type":"thread_deleted","data":{"id":"t1"}}`))
	s.Wait()
	if got := markdown(t, dir); got != keep {
		t.Fatal(got)
	}

	// Restored: its updated_at is behind the watermark, so it is asked for.
	must(t, db, `INSERT INTO chat_threads (id, title, created_at, updated_at) VALUES ('t1', 'One', '2026-11-01T00:00:00.000Z', '2026-11-02T00:00:00.000Z')`)
	s.archiveUpdated()
	if got := markdown(t, dir); got != keep {
		t.Fatal(got)
	}
	s.ArchiveThread("t1")
	eventually(t, "restored", func() bool { return markdown(t, dir) == "2026-11-01_One.md,"+keep })
	s.Forget("t1") // a removal that comes late
	s.Wait()
	if got := markdown(t, dir); got != "2026-11-01_One.md,"+keep {
		t.Fatal(got)
	}
}

// A chat deleted while its archive waits, or is being made, gets none.
func TestDeletedBeforeTheWrite(t *testing.T) {
	s, db, dir := up(t)
	s.Debounce = time.Hour
	s.ArchiveThread("t1")
	th, err := s.thread("t1") // read, not written yet
	if err != nil || th == nil {
		t.Fatal(err)
	}
	must(t, db, `DELETE FROM chat_threads WHERE id = 't1'`)
	s.Forget("t1")
	s.Wait()
	if len(s.pending) != 0 {
		t.Fatal("still pending")
	}
	if ok, err := s.write(th); ok || err != nil {
		t.Fatalf("write: %v %v", ok, err)
	}
	if got := markdown(t, dir); got != "" {
		t.Fatal(got)
	}
}

// Chats deleted while the server comes up are taken once the archiver runs,
// and a removal asked for before the end is done before it.
func TestForgetBeforeTheStartAndAtTheEnd(t *testing.T) {
	s, _, _ := up(t)
	s.started, s.StartupDelay, s.Interval = false, time.Hour, time.Hour
	ws := t.TempDir()
	dir := filepath.Join(ws, "threads")
	s.Dir = func(context.Context) (string, error) { return ws, nil }
	for _, id := range []string{"x1", "x2"} {
		archive(t, dir, id, id, "2026-11-01T00:00:00.000Z")
	}
	s.Forget("x1", "")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx, nil); close(done) }()
	eventually(t, "x1 removed", func() bool { return markdown(t, dir) == "2026-11-01_x2.md" })
	s.Wait()
	s.files.Lock()
	s.Forget("x2")
	cancel()
	<-done
	s.files.Unlock()
	s.Wait()
	if got := markdown(t, dir); got != "" {
		t.Fatal(got)
	}
}

// A database that cannot be read is no reason to remove anything.
func TestNoDatabase(t *testing.T) {
	s, db, dir := up(t)
	s.archiveUpdated()
	archive(t, dir, "gone", "gone", "2026-11-01T00:00:00.000Z")
	before := markdown(t, dir)
	db.Close()
	s.sweep()
	s.archiveUpdated()
	s.ArchiveThread("t1")
	time.Sleep(50 * time.Millisecond)
	s.Wait()
	if got := markdown(t, dir); got != before {
		t.Fatal(got)
	}
}

// What earlier versions left: private chats and the ones this database
// remembers go for good; one it does not know goes to the trash from this
// Alma's own folder, made since the database was, and stays anywhere else.
func TestSweep(t *testing.T) {
	const created = "2026-11-08T00:00:00.000Z"
	for _, own := range []bool{true, false} {
		s, db, dir := up(t)
		var trashed []string
		trashFile = func(p string) error { trashed = append(trashed, filepath.Base(p)); return os.Remove(p) }
		t.Cleanup(func() { trashFile = trash.File })
		must(t, db, `CREATE TABLE workspaces (id TEXT, created_at TEXT)`)
		must(t, db, `INSERT INTO workspaces VALUES ('w', '2026-11-05T00:00:00.000Z')`)
		must(t, db, `CREATE TABLE thread_trash (thread_id TEXT)`)
		must(t, db, `CREATE TABLE usage_records (thread_id TEXT)`)
		must(t, db, `INSERT INTO thread_trash VALUES ('deleted')`)
		must(t, db, `INSERT INTO usage_records VALUES ('purged')`)
		must(t, db, `UPDATE chat_threads SET is_incognito = 1 WHERE id = 't1'`)
		must(t, db, `UPDATE chat_threads SET metadata = ? WHERE id = 't4'`, lane)
		must(t, db, `INSERT INTO chat_threads (id, title, created_at, updated_at) VALUES ('t2b', 'Two', '2026-11-03T00:00:00.000Z', '2026-11-04T00:00:00.000Z')`)
		if own {
			s.OwnDir = t.TempDir()
			dir = filepath.Join(s.OwnDir, "threads")
			s.dir = dir
		}
		for _, id := range []string{"t1", "t2", "t3", "t4", "deleted", "purged", "unknown"} {
			archive(t, dir, id, id, created)
		}
		archive(t, dir, "older", "older", "2026-11-04T23:59:59.000Z")
		write(t, filepath.Join(dir, "2026-11-08_mine.md"), "---\nthreadId: deleted\n---\n")
		s.sweep()
		want := "2026-11-04_older.md,2026-11-08_mine.md,2026-11-08_t2.md,2026-11-08_t3.md"
		if !own {
			want += ",2026-11-08_unknown.md"
		}
		if got := markdown(t, dir); got != want {
			t.Fatalf("own %v: %s", own, got)
		}
		if got := strings.Join(trashed, ","); got != map[bool]string{true: "2026-11-08_unknown.md"}[own] {
			t.Fatalf("own %v trashed: %s", own, got)
		}
	}
}

// Another folder was chosen after the default one had archives: they are
// cleared there too.
func TestDefaultFolderToo(t *testing.T) {
	s, db, dir := up(t)
	s.OwnDir = t.TempDir()
	own := filepath.Join(s.OwnDir, "threads")
	archive(t, dir, "t1", "One", "2026-11-01T00:00:00.000Z")
	archive(t, own, "t1", "One", "2026-11-01T00:00:00.000Z")
	archive(t, own, "t2", "Two", "2026-11-03T00:00:00.000Z")
	must(t, db, `DELETE FROM chat_threads WHERE id = 't1'`)
	s.Forget("t1")
	s.Wait()
	if a, b := markdown(t, dir), markdown(t, own); a != "" || b != "2026-11-03_Two.md" {
		t.Fatalf("%q %q", a, b)
	}
}

// Node's half of the bridge.
func TestServeNodeForget(t *testing.T) {
	s, db, dir := up(t)
	s.archiveUpdated()
	must(t, db, `DELETE FROM chat_threads`)
	for body, code := range map[string]int{
		`{"op":"forget","threadIds":["t1",5,"t2"]}`: 200,
		`{"op":"thread","threadId":"t1"}`:           200,
		`{"op":"forget"}`:                           400,
		`{"op":"thread"}`:                           400,
		`{"op":"else"}`:                             400,
		`{`:                                         400,
	} {
		w := httptest.NewRecorder()
		s.ServeNode(w, httptest.NewRequest("POST", NodeBridgePath, strings.NewReader(body)))
		if w.Code != code {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	s.Wait()
	if got := markdown(t, dir); got != "" {
		t.Fatal(got)
	}
}
