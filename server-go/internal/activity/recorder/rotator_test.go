package recorder

import (
	"context"
	"database/sql"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/schema"
	appstore "github.com/yetone/alma/server-go/internal/store"
)

func TestRotatorPrunesOcrFtsOrphans(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "chat_threads.db")
	if _, err := schema.Migrate(context.Background(), dbPath); err != nil {
		t.Fatal(err)
	}
	db, err := appstore.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	must := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	cfg := defaultRotatorConfig(10 << 30)
	cfg.ocrFtsPruneBatch = 3
	cfg.maxOcrFtsPrunePerPass = 7
	idle := true
	rot := &rotator{cfg: cfg, isIdle: func() bool { return idle }}

	// No-op before ocr_fts_trigram is marked ready.
	n, err := rot.pruneOcrFtsOrphans(db)
	if err != nil || n != 0 {
		t.Fatalf("expected (0, nil) before ready, got (%d, %v)", n, err)
	}

	// Missing virtual table even if metadata flag is set must not block maintenance.
	must(`INSERT OR REPLACE INTO fts_metadata (key, value) VALUES ('ocr_fts_trigram', '1')`)
	n, err = rot.pruneOcrFtsOrphans(db)
	if err != nil || n != 0 {
		t.Fatalf("expected (0, nil) when virtual table missing, got (%d, %v)", n, err)
	}

	must(`CREATE VIRTUAL TABLE activity_ocr_fts USING fts5(frame_id UNINDEXED, text, tokenize='trigram')`)
	must(`INSERT INTO activity_sessions (id, started_at, created_at, updated_at) VALUES ('s1', 1, 1, 1)`)
	must(`INSERT INTO activity_snapshots (id, session_id, timestamp, file_path, created_at) VALUES ('p1', 's1', 1, '', 1)`)

	// Insert 2 live frames and 10 orphan FTS rows.
	for i := 0; i < 2; i++ {
		id := fmt.Sprintf("live-%d", i)
		txt := fmt.Sprintf("live kubernetes frame %d", i)
		must(`INSERT INTO activity_ocr_frames (id, snapshot_id, session_id, text, created_at) VALUES (?, 'p1', 's1', ?, 1)`, id, txt)
		must(`INSERT INTO activity_ocr_fts (frame_id, text) VALUES (?, ?)`, id, txt)
	}
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("dead-%d", i)
		must(`INSERT INTO activity_ocr_fts (frame_id, text) VALUES (?, ?)`, id, fmt.Sprintf("orphan kubernetes frame %d", i))
	}

	// Non-idle yields immediately without pruning.
	idle = false
	n, err = rot.pruneOcrFtsOrphans(db)
	if err != nil || n != 0 {
		t.Fatalf("expected (0, nil) when not idle, got (%d, %v)", n, err)
	}

	// Idle pass stops at maxOcrFtsPrunePerPass (7 = 3 + 3 + 1).
	idle = true
	if err := rot.maintainEvents(db, 100*day); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM activity_ocr_fts`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 5 { // 2 live + 3 remaining orphans
		t.Fatalf("expected 5 rows after capped pass, got %d", count)
	}

	// Second pass clears the remaining 3 orphans and preserves the 2 live rows.
	if err := rot.maintainEvents(db, 100*day); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM activity_ocr_fts`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("expected 2 live rows left, got %d", count)
	}
	var matched int
	if err := db.QueryRow(`SELECT COUNT(*) FROM activity_ocr_fts WHERE activity_ocr_fts MATCH '"kubernetes"'`).Scan(&matched); err != nil {
		t.Fatal(err)
	}
	if matched != 2 {
		t.Fatalf("expected 2 live MATCH rows, got %d", matched)
	}

	// Stop mid-pass when user becomes active after the first batch.
	for i := 0; i < 5; i++ {
		must(`INSERT INTO activity_ocr_fts (frame_id, text) VALUES (?, 'stale token value')`, fmt.Sprintf("more-%d", i))
	}
	checks := 0
	rot.isIdle = func() bool {
		checks++
		return checks == 1
	}
	n, err = rot.pruneOcrFtsOrphans(db)
	if err != nil || n != 3 {
		t.Fatalf("expected single batch of 3 before idle turned false, got (%d, %v)", n, err)
	}
}

func TestMaintainEventsPrunesOrphanOcrFramesAndStaleTurnContexts(t *testing.T) {
	db, err := appstore.Open(filepath.Join(t.TempDir(), "rot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	must(`CREATE TABLE activity_events (id TEXT PRIMARY KEY, session_id TEXT, timestamp INTEGER, kind TEXT)`)
	must(`CREATE TABLE activity_snapshots (id TEXT PRIMARY KEY)`)
	must(`CREATE TABLE activity_ocr_frames (id TEXT PRIMARY KEY, snapshot_id TEXT, session_id TEXT, text TEXT, created_at INTEGER)`)
	must(`CREATE VIRTUAL TABLE activity_ocr_fts USING fts5(frame_id UNINDEXED, text, tokenize='trigram')`)
	must(`CREATE TABLE fts_metadata (key TEXT PRIMARY KEY, value TEXT)`)
	must(`INSERT INTO fts_metadata VALUES ('ocr_fts_trigram', '1')`)
	must(`CREATE TABLE chat_threads (id TEXT PRIMARY KEY, updated_at TEXT)`)
	must(`CREATE TABLE turn_contexts (message_id TEXT PRIMARY KEY, thread_id TEXT, memory TEXT, dynamic TEXT, created_at TEXT)`)

	must(`INSERT INTO activity_snapshots VALUES ('snap-live')`)
	must(`INSERT INTO activity_ocr_frames VALUES ('f-live', 'snap-live', 's1', 'live frame', 1)`)
	must(`INSERT INTO activity_ocr_frames VALUES ('f-orphan-1', 'snap-gone', 's1', 'orphan frame one', 1)`)
	must(`INSERT INTO activity_ocr_frames VALUES ('f-orphan-2', 'snap-gone', 's1', 'orphan frame two', 1)`)
	must(`INSERT INTO activity_ocr_fts (frame_id, text) VALUES ('f-live', 'live frame'), ('f-orphan-1', 'orphan frame one'), ('f-orphan-2', 'orphan frame two')`)

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	must(`INSERT INTO chat_threads VALUES ('t-fresh', '2026-12-01T00:00:00.000Z')`)
	must(`INSERT INTO chat_threads VALUES ('t-stale', '2026-11-01T00:00:00.000Z')`)
	must(`INSERT INTO turn_contexts VALUES ('m-fresh', 't-fresh', 'mem', 'dyn', '2026-12-01T00:00:00.000Z')`)
	must(`INSERT INTO turn_contexts VALUES ('m-stale', 't-stale', 'mem', 'dyn', '2026-11-01T00:00:00.000Z')`)
	must(`INSERT INTO turn_contexts VALUES ('m-orphan', 't-deleted', 'mem', 'dyn', '2026-12-06T00:00:00.000Z')`)

	cfg := defaultRotatorConfig(1e12)
	rot := &rotator{cfg: cfg, isIdle: func() bool { return true }}

	// Kill switch keeps turn_contexts intact while still pruning orphan OCR frames + their FTS rows.
	t.Setenv("ALMA_NO_TURN_CONTEXT_PRUNE", "1")
	if err := rot.maintainEvents(db, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	var frames, fts, tcs int
	_ = db.QueryRow(`SELECT COUNT(*) FROM activity_ocr_frames`).Scan(&frames)
	_ = db.QueryRow(`SELECT COUNT(*) FROM activity_ocr_fts`).Scan(&fts)
	_ = db.QueryRow(`SELECT COUNT(*) FROM turn_contexts`).Scan(&tcs)
	if frames != 1 || fts != 1 || tcs != 3 {
		t.Fatalf("with kill switch expected frames=1 fts=1 tcs=3, got %d %d %d", frames, fts, tcs)
	}

	// Re-enabled: stale (>14d) and orphaned turn_contexts are pruned; fresh thread stays.
	t.Setenv("ALMA_NO_TURN_CONTEXT_PRUNE", "")
	if err := rot.maintainEvents(db, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	_ = db.QueryRow(`SELECT COUNT(*) FROM turn_contexts`).Scan(&tcs)
	if tcs != 1 {
		t.Fatalf("expected 1 fresh turn_context remaining, got %d", tcs)
	}
}

func openAutoVacuumNoneDB(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "none.db")
	db, err := appstore.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, q := range []string{
		`PRAGMA auto_vacuum = NONE`,
		`VACUUM`,
		`CREATE TABLE activity_events (id TEXT PRIMARY KEY, session_id TEXT, timestamp INTEGER, kind TEXT, app_name TEXT, data TEXT, created_at INTEGER)`,
		`CREATE TABLE fts_metadata (key TEXT PRIMARY KEY, value TEXT)`,
	} {
		if _, err := conn.ExecContext(context.Background(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	var av int64
	if err := conn.QueryRowContext(context.Background(), `PRAGMA auto_vacuum`).Scan(&av); err != nil || av != 0 {
		t.Fatalf("expected auto_vacuum=0, got %d (err=%v)", av, err)
	}
	return db
}

func seedEvents(t *testing.T, db *sql.DB, prefix string, n int, ts int64, padLen int) {
	t.Helper()
	pad := strings.Repeat("x", padLen)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO activity_events (id, session_id, timestamp, kind, app_name, data, created_at) VALUES (?, 's1', ?, 'click', 'Code', ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if _, err := stmt.Exec(fmt.Sprintf("%s-%d", prefix, i), ts+int64(i), pad, ts); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			t.Fatal(err)
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestRotatorFullVacuumGatedAndSticksOnPooledDB(t *testing.T) {
	db := openAutoVacuumNoneDB(t)
	now := int64(100 * day)

	// Create a DB with >256 KiB of already-freed pages (from a prior external delete)
	// and NO prunable events. Full VACUUM must NOT run when 0 rows were pruned.
	seedEvents(t, db, "ext", 400, now, 1024)
	seedEvents(t, db, "keep", 50, now, 1024)
	if _, err := db.Exec(`DELETE FROM activity_events WHERE id LIKE 'ext-%'`); err != nil {
		t.Fatal(err)
	}

	cfg := defaultRotatorConfig(1e12)
	cfg.autoVacuumMigrateMinFreeBytes = 64 * 1024
	cfg.autoVacuumMigrateMinFreePct = 10
	cfg.fullVacuumCooldown = 24 * time.Hour

	rot := &rotator{cfg: cfg, isIdle: func() bool { return true }}
	for i := 0; i < 3; i++ {
		if err := rot.maintainEvents(db, now); err != nil {
			t.Fatal(err)
		}
	}
	if rot.fullVacuumRuns != 0 {
		t.Fatalf("expected 0 full VACUUM runs when 0 rows pruned, got %d", rot.fullVacuumRuns)
	}

	// Add a large live body so pruning a tiny amount stays below the 10% free ratio.
	seedEvents(t, db, "biglive", 1500, now, 1024)
	seedEvents(t, db, "smallold", 100, now-30*day, 1024)
	// First reclaim existing freelist by setting a huge minPct check; smallold alone is <10% of total.
	rotPct := &rotator{cfg: cfg, isIdle: func() bool { return true }}
	rotPct.cfg.autoVacuumMigrateMinFreePct = 90
	if err := rotPct.maintainEvents(db, now); err != nil {
		t.Fatal(err)
	}
	if rotPct.fullVacuumRuns != 0 {
		t.Fatalf("expected 0 full VACUUM runs when freelist ratio below minPct, got %d", rotPct.fullVacuumRuns)
	}

	// Now seed enough expired rows that pruning frees >64 KiB and >10% of the DB.
	// Hold another pooled connection open concurrently to verify pinned-conn migration
	// switches auto_vacuum from 0 to 2 cleanly and sticks across subsequent ticks.
	seedEvents(t, db, "old", 1200, now-30*day, 1024)
	otherConn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer otherConn.Close()
	var dummy int
	_ = otherConn.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM activity_events`).Scan(&dummy)

	if err := rot.maintainEvents(db, now); err != nil {
		t.Fatal(err)
	}
	if rot.fullVacuumRuns != 1 {
		t.Fatalf("expected exactly 1 full VACUUM migration run, got %d", rot.fullVacuumRuns)
	}

	// Verify auto_vacuum actually stuck as INCREMENTAL (2) on a fresh read.
	av, _, _, _ := pageStatsConn(context.Background(), otherConn)
	if av != 2 {
		t.Fatalf("expected auto_vacuum=2 after pinned-conn migration, got %d", av)
	}

	// Subsequent passes (even after deleting more old rows) must NEVER run full VACUUM again.
	seedEvents(t, db, "old2", 600, now-30*day, 1024)
	for i := 0; i < 3; i++ {
		if err := rot.maintainEvents(db, now+int64(i+1)*day); err != nil {
			t.Fatal(err)
		}
	}
	if rot.fullVacuumRuns != 1 {
		t.Fatalf("expected fullVacuumRuns to remain 1 after migration, got %d", rot.fullVacuumRuns)
	}
}

func TestRotatorFullVacuumCooldownAcrossRestarts(t *testing.T) {
	db := openAutoVacuumNoneDB(t)
	now := int64(200 * day)

	// Simulate a previous process having attempted a full VACUUM 1 hour ago.
	lastAttempt := now - int64(time.Hour/time.Millisecond)
	if _, err := db.Exec(`INSERT OR REPLACE INTO fts_metadata (key, value) VALUES (?, ?)`,
		rotatorLastVacuumMetaKey, fmt.Sprintf("%d", lastAttempt)); err != nil {
		t.Fatal(err)
	}
	seedEvents(t, db, "old", 800, now-30*day, 1024)

	cfg := defaultRotatorConfig(1e12)
	cfg.autoVacuumMigrateMinFreeBytes = 64 * 1024
	cfg.autoVacuumMigrateMinFreePct = 10
	cfg.fullVacuumCooldown = 24 * time.Hour

	// Fresh rotator (as after server restart) must respect the persisted cooldown.
	rot := &rotator{cfg: cfg, isIdle: func() bool { return true }}
	if err := rot.maintainEvents(db, now); err != nil {
		t.Fatal(err)
	}
	if rot.fullVacuumRuns != 0 {
		t.Fatalf("expected 0 full VACUUM runs within 24h persisted cooldown, got %d", rot.fullVacuumRuns)
	}

	// Once cooldown elapses and rows are pruned, migration runs once.
	later := now + 25*int64(time.Hour/time.Millisecond)
	seedEvents(t, db, "old2", 400, later-30*day, 1024)
	if err := rot.maintainEvents(db, later); err != nil {
		t.Fatal(err)
	}
	if rot.fullVacuumRuns != 1 {
		t.Fatalf("expected 1 full VACUUM run after cooldown elapsed, got %d", rot.fullVacuumRuns)
	}
}

// A re-encode that times out (a Mac too busy to finish one in 30s) ends
// the pass's re-encoding: the snapshot keeps its tier for the next pass,
// and the rest are not each given 30s to time out too. Other failures
// demote the snapshot as before.
func TestRotatorStopsReencodingOnTimeout(t *testing.T) {
	h := newHarness(t, nil, nil)
	h.r.Start()
	h.settle()
	for i := 0; i < 3; i++ {
		h.scr.set(color.RGBA{uint8(40 * i), 90, 90, 255}, image.Rect(0, 0, 50+50*i, 50))
		h.clock.advance(120 * time.Second)
		h.settle()
	}
	if n := h.count(`SELECT COUNT(*) FROM activity_snapshots WHERE storage_tier='hot' AND file_path IS NOT NULL`); n != 3 {
		t.Fatalf("hot snapshots: %d", n)
	}
	if _, err := h.db.Exec(`UPDATE activity_snapshots SET timestamp = timestamp - ?`, 2*day); err != nil {
		t.Fatal(err)
	}
	calls := 0
	h.r.rot.recompress = func(string, recompressTarget) (*recompressed, error) {
		calls++
		return nil, &errToolTimeout{"/usr/bin/sips"}
	}
	if err := h.r.rot.runOnce(); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("re-encodes after a timeout: %d", calls)
	}
	if n := h.count(`SELECT COUNT(*) FROM activity_snapshots WHERE storage_tier='hot'`); n != 3 {
		t.Fatalf("hot after a timed-out pass: %d, want 3", n)
	}
	h.r.rot.recompress = func(string, recompressTarget) (*recompressed, error) {
		calls++
		return nil, fmt.Errorf("unreadable")
	}
	if err := h.r.rot.runOnce(); err != nil {
		t.Fatal(err)
	}
	if calls != 4 {
		t.Fatalf("re-encodes in the next pass: %d, want 3 more", calls-1)
	}
	if n := h.count(`SELECT COUNT(*) FROM activity_snapshots WHERE storage_tier='warm'`); n != 3 {
		t.Fatalf("warm after a failing pass: %d, want 3", n)
	}
}

// Past maxStorageBytes the oldest snapshots go until 75% of the cap is left,
// and never more than 7.5 GB: a cap below that used to delete nothing.
func TestRotatorQuotaFollowsStorageCap(t *testing.T) {
	const mb = 1024 * 1024
	for _, tc := range []struct {
		name         string
		limit, size  float64
		stored, want int
	}{
		{"over a small cap", 100 * mb, 10 * mb, 12, 7},
		{"under a small cap", 100 * mb, 10 * mb, 9, 9},
		{"over the default cap", 10 * 1024 * mb, 1024 * mb, 11, 7},
		{"no positive cap", 0, 10 * mb, 12, 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(c *jsonx.Object) { c.Set("maxStorageBytes", tc.limit) }, nil)
			now := h.clock.Now().UnixMilli()
			if _, err := h.db.Exec(`INSERT INTO activity_sessions (id, started_at, created_at, updated_at) VALUES ('s1', ?, ?, ?)`, now, now, now); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			file := func(i int) string { return filepath.Join(dir, fmt.Sprintf("%02d.jpg", i)) }
			for i := 0; i < tc.stored; i++ {
				if err := os.WriteFile(file(i), []byte("jpeg"), 0o644); err != nil {
					t.Fatal(err)
				}
				at := now - int64(tc.stored-i)*60_000
				if _, err := h.db.Exec(`INSERT INTO activity_snapshots (id, session_id, timestamp, file_path, size_bytes, created_at) VALUES (?, 's1', ?, ?, ?, ?)`,
					fmt.Sprintf("p%02d", i), at, file(i), tc.size, at); err != nil {
					t.Fatal(err)
				}
			}
			if err := h.r.rot.runOnce(); err != nil {
				t.Fatal(err)
			}
			if n := h.count(`SELECT COUNT(*) FROM activity_snapshots`); n != tc.want {
				t.Fatalf("snapshots left: %d, want %d", n, tc.want)
			}
			for i := 0; i < tc.stored; i++ {
				_, err := os.Stat(file(i))
				if kept := i >= tc.stored-tc.want; kept != (err == nil) {
					t.Fatalf("snapshot %d of %d: file kept = %v, want %v", i, tc.stored, err == nil, kept)
				}
			}
		})
	}
}
