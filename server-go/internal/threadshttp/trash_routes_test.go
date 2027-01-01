package threadshttp

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/store"
)

// TrashIndexForTest (the real msgindex) and TrashMigrateForTest (the real
// schema) are set by trash_index_ext_test.go: msgindex imports this
// package (through refs), and schema imports msgindex, so only an external
// test package can import them.
var (
	TrashIndexForTest   *TrashIndex
	TrashMigrateForTest func(path string) error
)

// trashFixture is a Service on the real schema, with its broadcasts
// recorded and the trash a stub.
type trashFixture struct {
	db      *sql.DB
	reg     *router.Registry
	svc     *Service
	mu      sync.Mutex
	synced  []string
	trashed []string
}

func newTrashFixture(t *testing.T) *trashFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), store.DBFile)
	if TrashMigrateForTest == nil || TrashIndexForTest == nil {
		t.Fatal("trash_index_ext_test.go sets TrashMigrateForTest and TrashIndexForTest")
	}
	if err := TrashMigrateForTest(path); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f := &trashFixture{db: db, reg: router.New("")}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, k := range []string{"LIST", "RESTORE", "PURGE", "SWEEP"} {
		t.Setenv("ALMA_NODE_TRASH_"+k, "")
	}
	f.svc = &Service{DB: func() *sql.DB { return db }, DataDir: filepath.Join(home, "userData"),
		ThreadSync: func(_ context.Context, typ string, data any) error {
			f.mu.Lock()
			f.synced = append(f.synced, typ+" "+jsonx.MarshalString(data))
			f.mu.Unlock()
			return nil
		}}
	f.svc.TrashIndex = TrashIndexForTest
	Register(f.reg, f.svc)
	old, oldSup := trashItem, trashSupported
	trashItem = func(p string) error { f.trashed = append(f.trashed, p); return os.RemoveAll(p) }
	trashSupported = true
	t.Cleanup(func() { trashItem, trashSupported = old, oldSup })
	return f
}

func (f *trashFixture) entry(t *testing.T, id, ws, deletedAt, payload string) {
	t.Helper()
	var w any
	if ws != "" {
		w = ws
	}
	exec(t, f.db, `INSERT INTO thread_trash (thread_id, title, workspace_id, artifact_workspace_id, message_count, deleted_at, payload) VALUES (?, ?, ?, NULL, 2, ?, ?)`,
		id, "T "+id, w, deletedAt, payload)
}

func (f *trashFixture) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := f.db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestTrashList: newest first, expiresAt 30 days on, keys in Node's
// order; a deleted_at Go would not read as Date.parse does, and the kill
// switch, are Node's.
func TestTrashList(t *testing.T) {
	f := newTrashFixture(t)
	f.entry(t, "a", "", "2026-01-02T00:00:00.000Z", "{}")
	f.entry(t, "b", "", "2026-11-20T10:11:12.345Z", "{}")
	f.entry(t, "c", "", "2025-12-31T23:59:59.999Z", "{}")
	got := jsonx.MarshalString(routetest.Want(t, f.reg, "GET", "/api/trash/threads", "", 200))
	want := `{"threads":[{"id":"b","title":"T b","messageCount":2,"deletedAt":"2026-11-20T10:11:12.345Z","expiresAt":"2026-12-20T10:11:12.345Z"},` +
		`{"id":"a","title":"T a","messageCount":2,"deletedAt":"2026-01-02T00:00:00.000Z","expiresAt":"2026-02-01T00:00:00.000Z"},` +
		`{"id":"c","title":"T c","messageCount":2,"deletedAt":"2025-12-31T23:59:59.999Z","expiresAt":"2026-01-30T23:59:59.999Z"}]}`
	if got != want {
		t.Fatalf("list\n got %s\nwant %s", got, want)
	}
	t.Setenv("ALMA_NODE_TRASH_LIST", "1")
	if _, err := routetest.Do(t, f.reg, "GET", "/api/trash/threads", ""); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("kill switch: %v", err)
	}
	t.Setenv("ALMA_NODE_TRASH_LIST", "")
	for _, at := range []string{"2026-02-30T00:00:00.000Z", "2026-01-02 00:00:00", "2026-01-02T00:00:00Z"} {
		exec(t, f.db, `UPDATE thread_trash SET deleted_at = ? WHERE thread_id = 'a'`, at)
		if _, err := routetest.Do(t, f.reg, "GET", "/api/trash/threads", ""); !errors.Is(err, httpx.ErrDefer) {
			t.Fatalf("%s: %v", at, err)
		}
	}
	exec(t, f.db, `DELETE FROM thread_trash`)
	if got := jsonx.MarshalString(routetest.Want(t, f.reg, "GET", "/api/trash/threads", "", 200)); got != `{"threads":[]}` {
		t.Fatal(got)
	}
}

const trashAt = "2026-02-01T00:00:00.000Z"

// trashPayload is what snapshotThreadToTrash writes for thread `id`,
// with a workspace, an artifact workspace and a prompt app, a column the
// schema no longer has, two messages (one with an alma:// reference), a
// stray row of another thread and side-table rows.
func trashPayload(id, ws, aws, app string) string {
	return `{"version":1,"tables":{"chat_threads":[{"id":"` + id + `","title":"Restored <b>","model":"p:m","is_generating":1,"reasoning_effort":"high",` +
		`"metadata":"{\"a\":1}","created_at":"` + trashAt + `","updated_at":"` + trashAt + `","workspace_id":` + ws + `,"artifact_workspace_id":` + aws + `,` +
		`"prompt_app_id":` + app + `,"dropped_column":"x","is_favorited":0}],` +
		`"chat_messages":[{"id":"` + id + `-m1","thread_id":"` + id + `","parent_id":null,"depth":0,"message":"{\"id\":\"` + id + `-m1\",\"role\":\"user\",\"parts\":[{\"type\":\"text\",\"text\":\"see @[N](alma://thread/zz) ok\"}]}","timestamp":"` + trashAt + `","metadata":"{}","created_at":"` + trashAt + `","updated_at":"` + trashAt + `","gone":1},` +
		`{"id":"` + id + `-m2","thread_id":"` + id + `","parent_id":"` + id + `-m1","depth":1,"message":"{\"id\":\"` + id + `-m2\",\"role\":\"assistant\",\"parts\":[{\"type\":\"text\",\"text\":\"answer\"}]}","timestamp":"` + trashAt + `","metadata":null,"created_at":"` + trashAt + `","updated_at":"` + trashAt + `"},` +
		`{"id":"stray-m","thread_id":"other","depth":0,"message":"{}","timestamp":"` + trashAt + `","created_at":"` + trashAt + `","updated_at":"` + trashAt + `"}],` +
		`"turn_contexts":[{"message_id":"` + id + `-m1","thread_id":"` + id + `","memory":"mem","dynamic":{"k":[1,true]},"created_at":"` + trashAt + `"}],` +
		`"reference_links":[{"id":900,"from_uri":"alma://thread/` + id + `/message/` + id + `-m1","to_uri":"alma://thread/old","to_kind":"thread","label":"Old","thread_id":"` + id + `","message_id":"` + id + `-m1","slot_id":null,"role":"assistant","source":"message","created_at":"` + trashAt + `"}],` +
		`"reference_snippets":[],"usage_records":[]}}`
}

// TestTrashRestore: the rows come back (columns the schema lacks dropped,
// a deleted workspace or prompt app detached, is_generating 0, the
// other thread's stray row left out), the entry goes, each message's FTS
// entry and reference links are rebuilt (role 'user', as Node indexes the
// stored string), its gallery rows deleted, and thread_created carries
// the row the answer returns. Again: 404; a live thread of that id: 409.
func TestTrashRestore(t *testing.T) {
	f := newTrashFixture(t)
	exec(t, f.db, `INSERT INTO workspaces (id, path, name, created_at, updated_at) VALUES ('ws-live', '/tmp/x', 'x', ?, ?)`, trashAt, trashAt)
	f.entry(t, "r1", "ws-live", trashAt, trashPayload("r1", `"ws-live"`, `"ws-gone"`, `"app-gone"`))
	// A gallery row the restored message left behind (foreign keys off on
	// one connection: its message is not there yet).
	conn, err := f.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`PRAGMA foreign_keys = OFF`,
		`INSERT INTO gallery_images (id, message_id, thread_id, thread_title, part_index, media_type, created_at) VALUES ('r1-m2-0', 'r1-m2', 'r1', 'T', 0, 'image/png', '` + trashAt + `')`,
		`PRAGMA foreign_keys = ON`} {
		if _, err := conn.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	conn.Close()
	var archived []string
	f.svc.ArchiveSoon = func(id string) { archived = append(archived, id) }
	got := routetest.Obj(t, f.reg, "POST", "/api/trash/threads/r1/restore", "", 200)
	if len(archived) != 1 || archived[0] != "r1" { // its archive went with the delete
		t.Fatalf("archived %v", archived)
	}
	var ws, aws, app sql.NullString
	var gen int
	var title, meta string
	if err := f.db.QueryRow(`SELECT workspace_id, artifact_workspace_id, prompt_app_id, is_generating, title, metadata FROM chat_threads WHERE id = 'r1'`).Scan(&ws, &aws, &app, &gen, &title, &meta); err != nil {
		t.Fatal(err)
	}
	if ws.String != "ws-live" || aws.Valid || app.Valid || gen != 0 || title != "Restored <b>" || meta != `{"a":1}` {
		t.Fatalf("thread row: %v %v %v %d %q %q", ws, aws, app, gen, title, meta)
	}
	if n := f.count(t, `SELECT count(*) FROM chat_messages WHERE thread_id = 'r1'`); n != 2 {
		t.Fatalf("messages %d", n)
	}
	if n := f.count(t, `SELECT count(*) FROM chat_messages WHERE id = 'stray-m'`); n != 0 {
		t.Fatal("the stray row was restored")
	}
	var depth any
	f.db.QueryRow(`SELECT depth FROM chat_messages WHERE id = 'r1-m2'`).Scan(&depth) //nolint:errcheck
	if depth != int64(1) {
		t.Fatalf("depth %T %v", depth, depth)
	}
	var dyn string
	f.db.QueryRow(`SELECT dynamic FROM turn_contexts WHERE message_id = 'r1-m1'`).Scan(&dyn) //nolint:errcheck
	if dyn != `{"k":[1,true]}` {
		t.Fatalf("turn_contexts.dynamic %q", dyn)
	}
	if n := f.count(t, `SELECT count(*) FROM thread_trash`); n != 0 {
		t.Fatal("entry kept")
	}
	if n := f.count(t, `SELECT count(*) FROM messages_fts WHERE thread_id = 'r1'`); n != 2 {
		t.Fatalf("fts rows %d", n)
	}
	if n := f.count(t, `SELECT count(*) FROM gallery_images WHERE message_id = 'r1-m2'`); n != 0 {
		t.Fatal("gallery row kept")
	}
	rows, err := f.db.Query(`SELECT to_uri, role FROM reference_links WHERE message_id = 'r1-m1' ORDER BY to_uri`)
	if err != nil {
		t.Fatal(err)
	}
	var links []string
	for rows.Next() {
		var u, r string
		rows.Scan(&u, &r) //nolint:errcheck
		links = append(links, u+" "+r)
	}
	rows.Close()
	if strings.Join(links, ",") != "alma://thread/zz user" {
		t.Fatalf("links %v", links)
	}
	var row *jsonx.Object
	tx, _ := f.db.Begin()
	row, _ = threadsTable.One(tx, `WHERE "id" = ?`, "r1")
	tx.Rollback() //nolint:errcheck
	want := `{"thread":` + jsonx.MarshalString(row) + `}`
	if jsonx.MarshalString(got) != want || len(f.synced) != 1 || f.synced[0] != "thread_created "+jsonx.MarshalString(row) {
		t.Fatalf("answer %s\nwant %s\nsynced %v", jsonx.MarshalString(got), want, f.synced)
	}
	if got := jsonx.MarshalString(routetest.Want(t, f.reg, "POST", "/api/trash/threads/r1/restore", "", 404)); got != `{"error":"Deleted thread not found"}` {
		t.Fatal(got)
	}
	f.entry(t, "r1", "", trashAt, trashPayload("r1", "null", "null", "null"))
	if got := jsonx.MarshalString(routetest.Want(t, f.reg, "POST", "/api/trash/threads/r1/restore", "", 409)); got != `{"error":"A thread with this id already exists"}` {
		t.Fatal(got)
	}
	if n := f.count(t, `SELECT count(*) FROM thread_trash`); n != 1 || len(f.synced) != 1 {
		t.Fatal("409 wrote")
	}
}

// TestTrashRestoreDefers: what Go does not read as Node does is Node's,
// and nothing is written: an assistant message that may carry a gallery
// image, a payload that is not snapshotThreadToTrash's shape, a message
// that is not a string, a lone surrogate, an insert that fails (a message
// id another thread has), CJK under the jieba kill switch, the kill
// switch, no message index wired.
func TestTrashRestoreDefers(t *testing.T) {
	f := newTrashFixture(t)
	base := trashPayload("d1", "null", "null", "null")
	exec(t, f.db, `INSERT INTO chat_threads (id, title, created_at, updated_at) VALUES ('live', 'L', ?, ?)`, trashAt, trashAt)
	exec(t, f.db, `INSERT INTO chat_messages (id, thread_id, depth, message, timestamp, created_at, updated_at) VALUES ('d1-m2', 'live', 0, '{}', ?, ?, ?)`, trashAt, trashAt, trashAt)
	cases := map[string]string{
		"image":     strings.Replace(base, `{\"type\":\"text\",\"text\":\"answer\"}`, `{\"type\":\"file\",\"mediaType\":\"image/png\",\"url\":\"data:x\"}`, 1),
		"not json":  `{"version":1,`,
		"tables":    `{"version":1,"tables":[1]}`,
		"rows":      `{"version":1,"tables":{"chat_messages":{"a":1}}}`,
		"null row":  `{"version":1,"tables":{"chat_threads":[{"id":"d1","title":"x","created_at":"a","updated_at":"b"}],"chat_messages":[null]}}`,
		"message":   strings.Replace(base, `"message":"{\"id\":\"d1-m1`, `"message":{"x":1},"m":"{\"id\":\"d1-m1`, 1),
		"surrogate": strings.Replace(base, `answer`, `\\ud800`, 1),
		"insert":    strings.Replace(base, `"stray-m"`, `"stray-x"`, 1), // d1-m2 is live's
		"cjk":       strings.Replace(base, `answer`, `你好世界`, 1),
		"kill":      trashPayload("d1", "null", "null", "null"),
		"no index":  trashPayload("d1", "null", "null", "null"),
	}
	for name, p := range cases {
		exec(t, f.db, `DELETE FROM thread_trash`)
		f.entry(t, "d1", "", trashAt, p)
		switch name {
		case "cjk":
			t.Setenv("ALMA_NODE_JIEBA", "1")
		case "kill":
			t.Setenv("ALMA_NODE_TRASH_RESTORE", "1")
		case "no index":
			f.svc.TrashIndex = nil
		}
		if name != "insert" {
			exec(t, f.db, `UPDATE chat_messages SET id = 'parked' WHERE id = 'd1-m2'`)
		} else {
			exec(t, f.db, `UPDATE chat_messages SET id = 'd1-m2' WHERE id = 'parked'`)
		}
		rec, err := routetest.Do(t, f.reg, "POST", "/api/trash/threads/d1/restore", "")
		if !errors.Is(err, httpx.ErrDefer) {
			t.Fatalf("%s: %v %d %s", name, err, rec.Code, rec.Body.String())
		}
		if f.count(t, `SELECT count(*) FROM chat_threads WHERE id = 'd1'`) != 0 || f.count(t, `SELECT count(*) FROM thread_trash`) != 1 ||
			f.count(t, `SELECT count(*) FROM messages_fts WHERE thread_id = 'd1'`) != 0 || len(f.synced) != 0 {
			t.Fatalf("%s wrote", name)
		}
		t.Setenv("ALMA_NODE_JIEBA", "")
		t.Setenv("ALMA_NODE_TRASH_RESTORE", "")
		f.svc.TrashIndex = TrashIndexForTest
	}
}

// TestTrashPurge: the entry goes (204), then the chat's own folder to the
// trash with its row; a missing entry is 404; where Go has no trash an
// entry with a folder is Node's, untouched; the kill switch.
func TestTrashPurge(t *testing.T) {
	f := newTrashFixture(t)
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, "Documents", "Alma", "2026-11-26", "chat")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	exec(t, f.db, `INSERT INTO workspaces (id, path, name, is_session, show_in_list, created_at, updated_at) VALUES ('s1', ?, 'c', 1, 0, ?, ?)`, dir, trashAt, trashAt)
	f.entry(t, "p0", "", trashAt, "{}")
	f.entry(t, "p1", "s1", trashAt, "{}")
	var forgot []string
	f.svc.ArchiveForget = func(ids ...string) { forgot = append(forgot, ids...) }
	routetest.Want(t, f.reg, "DELETE", "/api/trash/threads/p0", "", 204)
	if got := jsonx.MarshalString(routetest.Want(t, f.reg, "DELETE", "/api/trash/threads/p0", "", 404)); got != `{"error":"Deleted thread not found"}` {
		t.Fatal(got)
	}
	trashSupported = false
	if _, err := routetest.Do(t, f.reg, "DELETE", "/api/trash/threads/p1", ""); !errors.Is(err, httpx.ErrDefer) || f.count(t, `SELECT count(*) FROM thread_trash`) != 1 {
		t.Fatalf("no Go trash: %v", err)
	}
	trashSupported = true
	t.Setenv("ALMA_NODE_TRASH_PURGE", "1")
	if _, err := routetest.Do(t, f.reg, "DELETE", "/api/trash/threads/p1", ""); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("kill switch: %v", err)
	}
	t.Setenv("ALMA_NODE_TRASH_PURGE", "")
	routetest.Want(t, f.reg, "DELETE", "/api/trash/threads/p1", "", 204)
	if _, err := os.Stat(dir); !os.IsNotExist(err) || len(f.trashed) != 1 || f.trashed[0] != dir || f.count(t, `SELECT count(*) FROM workspaces WHERE id = 's1'`) != 0 {
		t.Fatalf("folder: %v %v", err, f.trashed)
	}
	if f.count(t, `SELECT count(*) FROM thread_trash`) != 0 || len(f.synced) != 0 {
		t.Fatal("entries")
	}
	if got := strings.Join(forgot, ","); got != "p0,p1" { // the archives go with them, once each
		t.Fatalf("archives %s", got)
	}
}

// TestTrashSweep: entries deleted over 30 days before go, with their
// folders, and the log line Node writes; younger ones stay. Where Go has
// no trash an expired entry with a folder stays for Node. RunTrashSweep
// sweeps only while Node is idle, and not under its kill switch.
func TestTrashSweep(t *testing.T) {
	f := newTrashFixture(t)
	buf := captureLog(t)
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, "Documents", "Alma", "old")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	exec(t, f.db, `INSERT INTO workspaces (id, path, name, is_session, show_in_list, created_at, updated_at) VALUES ('s1', ?, 'c', 1, 0, ?, ?)`, dir, trashAt, trashAt)
	f.entry(t, "old", "", "2026-10-27T11:59:59.999Z", "{}")
	f.entry(t, "edge", "", "2026-10-27T12:00:00.000Z", "{}")
	f.entry(t, "young", "", "2026-11-20T00:00:00.000Z", "{}")
	f.entry(t, "oldws", "s1", "2026-01-01T00:00:00.000Z", "{}")
	var forgot []string
	f.svc.ArchiveForget = func(ids ...string) { forgot = append(forgot, ids...) }
	trashSupported = false
	if n, err := f.svc.SweepTrash(context.Background(), now); n != 1 || err != nil {
		t.Fatalf("no Go trash: %d %v", n, err)
	}
	trashSupported = true
	if n, err := f.svc.SweepTrash(context.Background(), now); n != 1 || err != nil {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if got := strings.Join(forgot, ","); got != "old,oldws" {
		t.Fatalf("archives %s", got)
	}
	var left []string
	rows, _ := f.db.Query(`SELECT thread_id FROM thread_trash ORDER BY thread_id`)
	for rows.Next() {
		var id string
		rows.Scan(&id) //nolint:errcheck
		left = append(left, id)
	}
	rows.Close()
	if strings.Join(left, ",") != "edge,young" || len(f.trashed) != 1 || f.trashed[0] != dir {
		t.Fatalf("left %v trashed %v", left, f.trashed)
	}
	if c := strings.Count(buf.String(), "[ThreadTrash] purged 1 chat(s) deleted over 30 days ago"); c != 2 {
		t.Fatalf("log %q", buf.String())
	}

	f.entry(t, "old2", "", "2020-01-01T00:00:00.000Z", "{}")
	ready := func(context.Context) error { return nil }
	run := func(idle bool) {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { f.svc.RunTrashSweep(ctx, ready, func() bool { return idle }); close(done) }()
		deadline := time.Now().Add(2 * time.Second)
		for idle && f.count(t, `SELECT count(*) FROM thread_trash WHERE thread_id = 'old2'`) != 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		cancel()
		<-done
	}
	run(false)
	t.Setenv("ALMA_NODE_TRASH_SWEEP", "1")
	run(true)
	if f.count(t, `SELECT count(*) FROM thread_trash WHERE thread_id = 'old2'`) != 1 {
		t.Fatal("swept while Node was busy or under the kill switch")
	}
	t.Setenv("ALMA_NODE_TRASH_SWEEP", "")
	run(true)
	if f.count(t, `SELECT count(*) FROM thread_trash WHERE thread_id = 'old2'`) != 0 {
		t.Fatal("not swept while Node was idle")
	}
}
