package threadshttp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/trash"
)

// TestG22DeletedEffectsIdle: while Node is idle a delete's cleanup runs
// here — the chat's orphaned session folder goes to the trash and its row
// goes, the thread's terminals die, thread_deleted is broadcast — and
// Node is not asked; busy Node, the kill switch and a platform with no Go
// trash still ask Node.
func TestG22DeletedEffectsIdle(t *testing.T) {
	db, reg, svc := setupB26(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ALMA_NODE_GEN_LAZY_THREADS", "")
	svc.DataDir = filepath.Join(home, "userData")
	for _, c := range []string{"show_in_list INTEGER DEFAULT 0", "is_worktree INTEGER DEFAULT 0", "is_session INTEGER DEFAULT 0"} {
		exec(t, db, `ALTER TABLE workspaces ADD COLUMN `+c)
	}
	exec(t, db, `CREATE TABLE thread_diff_stats_cache (id TEXT PRIMARY KEY)`)
	node := &b29Node{resp: func(*jsonx.Object) *jsonx.Object { return statusBody(200, map[string]any{"ok": true}) }}
	svc.Node = node.call
	svc.BeginWrite = (&b30Gate{}).begin
	idle := true
	svc.NodeIdle = func() bool { return idle }
	var mu sync.Mutex
	var killed, synced []string
	svc.KillThread = func(id string) { mu.Lock(); killed = append(killed, id); mu.Unlock() }
	svc.ThreadSync = func(_ context.Context, typ string, data any) error {
		mu.Lock()
		synced = append(synced, typ+" "+string(jsonx.Marshal(data)))
		mu.Unlock()
		return nil
	}
	var trashed []string
	trashErr := error(nil)
	old := trashItem
	trashItem = func(p string) error {
		if trashErr != nil {
			return trashErr
		}
		trashed = append(trashed, p)
		return os.RemoveAll(p)
	}
	t.Cleanup(func() { trashItem = old })

	docs := filepath.Join(home, "Documents", "Alma")
	ws := func(id, path string, session, temporary, show, worktree int) {
		t.Helper()
		if path != "" {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		exec(t, db, `INSERT INTO workspaces (id, path, is_session, is_temporary, show_in_list, is_worktree) VALUES (?, ?, ?, ?, ?, ?)`, id, path, session, temporary, show, worktree)
	}
	n := 0
	del := func(ws string) string {
		t.Helper()
		n++
		id := "th" + string(rune('a'+n))
		thread(t, db, id, "T", `{}`)
		exec(t, db, `UPDATE chat_threads SET workspace_id = NULLIF(?, '') WHERE id = ?`, ws, id)
		// For good: a Recently Deleted chat keeps its folder until purged.
		rec, err := routetest.Do(t, reg, "DELETE", "/api/threads/"+id+"?permanent=1", "")
		if err != nil || rec.Code != 204 {
			t.Fatalf("delete %s: %v %d %s", id, err, rec.Code, rec.Body.String())
		}
		return id
	}
	has := func(id string) bool {
		var c int
		if err := db.QueryRow(`SELECT count(*) FROM workspaces WHERE id = ?`, id).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c == 1
	}
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }

	// A session folder no other thread uses: trashed, row gone, in Go.
	sess := filepath.Join(docs, "2026-11-25", "chat")
	ws("s1", sess, 1, 0, 0, 0)
	id := del("s1")
	if exists(sess) || has("s1") || len(trashed) != 1 || trashed[0] != sess {
		t.Fatalf("session: exists=%v row=%v trashed=%v", exists(sess), has("s1"), trashed)
	}
	if node.count() != 0 || len(killed) != 1 || killed[0] != id || len(synced) != 1 || synced[0] != `thread_deleted {"id":"`+id+`"}` {
		t.Fatalf("effects: node=%d killed=%v synced=%v", node.count(), killed, synced)
	}

	// Kept: another thread still uses it, a listed project, a worktree, a
	// plain workspace, a folder outside Alma's roots.
	shared := filepath.Join(docs, "shared")
	ws("s2", shared, 1, 0, 0, 0)
	thread(t, db, "other", "T", `{}`)
	exec(t, db, `UPDATE chat_threads SET artifact_workspace_id = 's2' WHERE id = 'other'`)
	ws("p1", filepath.Join(docs, "proj"), 1, 0, 1, 0)
	ws("w1", filepath.Join(docs, "wt"), 1, 0, 0, 1)
	ws("n1", filepath.Join(docs, "plain"), 0, 0, 0, 0)
	ws("o1", filepath.Join(home, "elsewhere"), 1, 0, 0, 0)
	ws("r1", docs, 1, 0, 0, 0) // the root itself
	for _, w := range []string{"s2", "p1", "w1", "n1", "o1", "r1"} {
		del(w)
		if !has(w) {
			t.Fatalf("%s: row deleted", w)
		}
	}
	if len(trashed) != 1 || node.count() != 0 || len(synced) != 7 {
		t.Fatalf("kept: trashed=%v node=%d synced=%d", trashed, node.count(), len(synced))
	}

	// An incognito folder under userData/workspaces, a session folder under
	// a custom root (~ is home), a session folder already gone (row only).
	tmp := filepath.Join(svc.DataDir, "workspaces", "tmp-1")
	ws("t1", tmp, 0, 1, 0, 0)
	exec(t, db, `INSERT INTO app_settings VALUES ('default', '{"general":{"sessionWorkspaceRoot":" ~/AlmaChats "}}')`)
	custom := filepath.Join(home, "AlmaChats", "x")
	ws("c1", custom, 1, 0, 0, 0)
	ws("g1", "", 1, 0, 0, 0)
	exec(t, db, `UPDATE workspaces SET path = ? WHERE id = 'g1'`, filepath.Join(docs, "gone"))
	for _, w := range []string{"t1", "c1", "g1"} {
		del(w)
		if has(w) {
			t.Fatalf("%s: row kept", w)
		}
	}
	if exists(tmp) || exists(custom) || len(trashed) != 3 {
		t.Fatalf("trashed=%v", trashed)
	}

	// A failed move leaves folder and row, as Node's catch; still Go's.
	trashErr = errors.New("locked")
	f1 := filepath.Join(docs, "locked")
	ws("f1", f1, 1, 0, 0, 0)
	del("f1")
	if !exists(f1) || !has("f1") || node.count() != 0 {
		t.Fatalf("failed move: exists=%v row=%v node=%d", exists(f1), has("f1"), node.count())
	}

	// No Go trash here: Node's op, row and folder left to it.
	trashErr = trash.ErrUnsupported
	u1 := filepath.Join(docs, "unsupported")
	ws("u1", u1, 1, 0, 0, 0)
	id = del("u1")
	if op := node.last(t); node.count() != 1 || op.Val("op") != "deleted" || op.Val("threadId") != id || op.Val("workspaceId") != "u1" || !has("u1") {
		t.Fatalf("unsupported: node=%d", node.count())
	}
	trashErr = nil

	// Recently Deleted: the chat goes to thread_trash and keeps its folder
	// until the entry is purged; the rest of the cleanup still runs here.
	kept := filepath.Join(docs, "2026-11-25", "kept")
	ws("k1", kept, 1, 0, 0, 0)
	thread(t, db, "tk", "Kept", `{}`)
	exec(t, db, `UPDATE chat_threads SET workspace_id = 'k1' WHERE id = 'tk'`)
	if rec, err := routetest.Do(t, reg, "DELETE", "/api/threads/tk", ""); err != nil || rec.Code != 204 {
		t.Fatalf("trash delete: %v %d", err, rec.Code)
	}
	var trashWS string
	if err := db.QueryRow(`SELECT workspace_id FROM thread_trash WHERE thread_id = 'tk'`).Scan(&trashWS); err != nil || trashWS != "k1" {
		t.Fatalf("thread_trash: %q %v", trashWS, err)
	}
	if !exists(kept) || !has("k1") || node.count() != 1 || killed[len(killed)-1] != "tk" {
		t.Fatalf("trashed: exists=%v row=%v node=%d killed=%v", exists(kept), has("k1"), node.count(), killed)
	}
	if _, ok := svc.orphanedChat(context.Background(), db, "k1"); ok {
		t.Fatal("a Recently Deleted chat's folder counted as orphaned")
	}
	exec(t, db, `DELETE FROM thread_trash WHERE thread_id = 'tk'`)
	if p, ok := svc.orphanedChat(context.Background(), db, "k1"); !ok || p != kept {
		t.Fatalf("purged: %q %v", p, ok)
	}

	// Node awake, or the kill switch: Node's op.
	idle = false
	id = del("")
	if op := node.last(t); node.count() != 2 || op.Val("threadId") != id {
		t.Fatalf("awake: node=%d", node.count())
	}
	idle = true
	t.Setenv("ALMA_NODE_GEN_LAZY_THREADS", "1")
	id = del("")
	if op := node.last(t); node.count() != 3 || op.Val("threadId") != id {
		t.Fatalf("kill switch: node=%d", node.count())
	}
}
