// PR-0 Reproducible Performance Baseline — Go Backend (server-go)
//
// ZERO behavior change. Measures current real Go backend performance against
// deterministic production-shaped SQLite fixtures created by schema.Migrate.
//
// Run:
//   cd server-go && go test -run='^$' -bench=BenchmarkBaseline -benchmem -benchtime=5x ./internal/perfbaseline/
package perfbaseline

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/msgindex"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/schema"
	"github.com/yetone/alma/server-go/internal/sqlitevec"
	"github.com/yetone/alma/server-go/internal/store"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

const (
	benchThreads         = 2000
	benchMsgsPerThread   = 12 // 24,000 normal messages
	benchMatchingThreads = 1000
	benchBigThreadID     = "bench-big-400"
	benchBigMsgs         = 400
	benchOCRFrames       = 10000
	benchOCRDim          = 384
)

type sharedFixture struct {
	db  *sql.DB
	reg *router.Registry
}

var (
	fixtureOnce sync.Once
	fixtureInst *sharedFixture
	fixtureErr  error
)

func getFixture(b *testing.B) *sharedFixture {
	b.Helper()
	fixtureOnce.Do(func() {
		dir := b.TempDir()
		// Keep fixture DB alive across benchmarks in this process (removed by OS /tmp cleanup).
		// Using testing.B.TempDir inside sync.Once would delete after the first benchmark!
		_ = dir
	})
	// Build per-benchmark temp DB cleanly so every benchmark starts from identical state.
	dbPath := filepath.Join(b.TempDir(), store.DBFile)
	ctx := context.Background()
	if _, err := schema.Migrate(ctx, dbPath); err != nil {
		b.Fatalf("schema.Migrate: %v", err)
	}
	db, err := store.Open(dbPath)
	if err != nil {
		b.Fatalf("store.Open: %v", err)
	}
	b.Cleanup(func() { _ = db.Close() })

	baseText := strings.Repeat("kubernetes rollout latency cache index migration sqlite websocket renderer streaming performance profiling benchmark ", 22)
	otherText := strings.Repeat("compiler architecture layout text shaping metal pipeline allocation garbage collection scheduler telemetry ", 22)

	tx, err := db.Begin()
	if err != nil {
		b.Fatal(err)
	}
	insThread, err := tx.Prepare(`INSERT INTO chat_threads (id, title, model, metadata, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		b.Fatal(err)
	}
	insMsg, err := tx.Prepare(`INSERT INTO chat_messages (id, thread_id, parent_id, slot_id, depth, message, timestamp, metadata, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		b.Fatal(err)
	}
	insFts, err := tx.Prepare(`INSERT INTO messages_fts (message_id, thread_id, content) VALUES (?, ?, ?)`)
	if err != nil {
		b.Fatal(err)
	}

	ts := "2026-11-01T00:00:00.000Z"
	for t := range benchThreads {
		tid := fmt.Sprintf("t-%04d", t)
		ids := make([]string, benchMsgsPerThread)
		for m := range benchMsgsPerThread {
			ids[m] = fmt.Sprintf("%s--m%d", tid, m)
		}
		meta, _ := json.Marshal(map[string]any{"activePath": ids, "_activePathRebuilt": true})
		if _, err := insThread.Exec(tid, "Thread "+tid, "openai:gpt-5", string(meta), ts, ts); err != nil {
			b.Fatal(err)
		}
		text := otherText
		if t < benchMatchingThreads {
			text = baseText
		}
		var parent any
		for m := range benchMsgsPerThread {
			mid := ids[m]
			role := "user"
			if m%2 == 1 {
				role = "assistant"
			}
			msgText := text
			if t < benchMatchingThreads && m == 0 {
				msgText = text + " distincthit_token"
			}
			ui, _ := json.Marshal(map[string]any{"id": fmt.Sprintf("m%d", m), "role": role, "parts": []any{map[string]any{"type": "text", "text": msgText}}})
			if _, err := insMsg.Exec(mid, tid, parent, mid, m, string(ui), ts, "{}", ts, ts); err != nil {
				b.Fatal(err)
			}
			if _, err := insFts.Exec(mid, tid, msgText); err != nil {
				b.Fatal(err)
			}
			parent = mid
		}
	}

	// One 400-message settled thread
	bigIDs := make([]string, benchBigMsgs)
	for m := range benchBigMsgs {
		bigIDs[m] = fmt.Sprintf("%s--m%d", benchBigThreadID, m)
	}
	bigMeta, _ := json.Marshal(map[string]any{
		"activePath":         bigIDs,
		"_activePathRebuilt": true,
		"chronology":         map[string]any{"startedAt": ts, "lastMessageAt": ts, "messageCount": benchBigMsgs},
	})
	if _, err := insThread.Exec(benchBigThreadID, "Long thread", "anthropic:claude-sonnet-4-6", string(bigMeta), ts, ts); err != nil {
		b.Fatal(err)
	}
	var parent any
	for m := range benchBigMsgs {
		mid := bigIDs[m]
		role := "user"
		if m%2 == 1 {
			role = "assistant"
		}
		ui, _ := json.Marshal(map[string]any{"id": fmt.Sprintf("m%d", m), "role": role, "parts": []any{map[string]any{"type": "text", "text": baseText}}})
		if _, err := insMsg.Exec(mid, benchBigThreadID, parent, mid, m, string(ui), ts, "{}", ts, ts); err != nil {
			b.Fatal(err)
		}
		if _, err := insFts.Exec(mid, benchBigThreadID, baseText); err != nil {
			b.Fatal(err)
		}
		parent = mid
	}

	// 10,000 OCR frames with 384-dim embeddings (mirrors real 10,173-frame DB)
	if _, err := tx.Exec(`INSERT INTO activity_sessions (id, started_at, ended_at, duration_ms, app_names, analysis_status, created_at, updated_at) VALUES ('sess-1', 1000, 2000, 1000, '["Code"]', 'analyzed', 1000, 2000)`); err != nil {
		b.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO activity_snapshots (id, session_id, timestamp, trigger, file_path, created_at) VALUES ('snap-1', 'sess-1', 1000, 'heartbeat', '/tmp/s.jpg', 1000)`); err != nil {
		b.Fatal(err)
	}
	insOcr, err := tx.Prepare(`INSERT INTO activity_ocr_frames (id, snapshot_id, session_id, text, char_count, token_count, embedding, embedding_model, embedding_dim, created_at) VALUES (?, 'snap-1', 'sess-1', ?, ?, ?, ?, 'e5-small', ?, ?)`)
	if err != nil {
		b.Fatal(err)
	}
	ocrText := strings.Repeat("Visual Studio Code — alma/server-go/internal/threadshttp/search.go — Go SQLite FTS5 ", 10)
	emb := make([]byte, benchOCRDim*4)
	for d := range benchOCRDim {
		binary.LittleEndian.PutUint32(emb[d*4:], math.Float32bits(float32((d%17)-8)/16))
	}
	for i := range benchOCRFrames {
		if _, err := insOcr.Exec(fmt.Sprintf("ocr-%d", i), ocrText, len(ocrText), len(ocrText)/4, emb, benchOCRDim, int64(1_700_000_000_000+i*1000)); err != nil {
			b.Fatal(err)
		}
	}

	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	reg := router.New("")
	threadshttp.Register(reg, &threadshttp.Service{
		DB:         func() *sql.DB { return db },
		ThreadSync: func(context.Context, string, any) error { return nil },
	})
	_ = fixtureInst
	_ = fixtureErr
	return &sharedFixture{db: db, reg: reg}
}

func BenchmarkBaseline_G1_FTSWrite_24kRows(b *testing.B) {
	f := getFixture(b)
	ctx := context.Background()
	text := strings.Repeat("Streaming update kubernetes latency cache index ", 40)
	mid := fmt.Sprintf("%s--m%d", benchBigThreadID, benchBigMsgs-1)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := msgindex.WriteFTS(ctx, f.db, mid, benchBigThreadID, text); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBaseline_G2a_SearchThreads_Full_1000Matches(b *testing.B) {
	f := getFixture(b)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		res, err := threadshttp.SearchThreads(f.db, "kubernetes", threadshttp.SearchOpts{
			Limit: 20, ContextSize: 3, MaxPerThread: 50, MetadataOnly: false,
		})
		if err != nil {
			b.Fatal(err)
		}
		if len(res) != 20 {
			b.Fatalf("got %d results", len(res))
		}
	}
}

func BenchmarkBaseline_G2b_SearchThreads_MetadataOnly_1000Matches(b *testing.B) {
	f := getFixture(b)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		res, err := threadshttp.SearchThreads(f.db, "kubernetes", threadshttp.SearchOpts{
			Limit: 20, ContextSize: 3, MaxPerThread: 50, MetadataOnly: true,
		})
		if err != nil {
			b.Fatal(err)
		}
		if len(res) != 20 {
			b.Fatalf("got %d results", len(res))
		}
	}
}

func BenchmarkBaseline_G2c_SearchThreads_Full_1000DistinctThreads(b *testing.B) {
	f := getFixture(b)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		res, err := threadshttp.SearchThreads(f.db, "distincthit_token", threadshttp.SearchOpts{
			Limit: 20, ContextSize: 3, MaxPerThread: 50, MetadataOnly: false,
		})
		if err != nil {
			b.Fatal(err)
		}
		if len(res) != 20 {
			b.Fatalf("got %d results", len(res))
		}
	}
}

func BenchmarkBaseline_G3a_GetThread_400Msgs_Full(b *testing.B) {
	f := getFixture(b)
	target := "/api/threads/" + benchBigThreadID
	rt := f.reg.Lookup(httptest.NewRequest("GET", target, nil))
	// Warm once (chronology)
	w0 := httptest.NewRecorder()
	_ = rt.Handler(w0, httptest.NewRequest("GET", target, nil), nil, false)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		w := httptest.NewRecorder()
		err := rt.Handler(w, httptest.NewRequest("GET", target, nil), nil, false)
		if err != nil && err != httpx.ErrDefer {
			b.Fatal(err)
		}
	}
}

func BenchmarkBaseline_G3b_GetThread_400Msgs_Tail40(b *testing.B) {
	f := getFixture(b)
	target := "/api/threads/" + benchBigThreadID + "?tail=40"
	rt := f.reg.Lookup(httptest.NewRequest("GET", target, nil))
	w0 := httptest.NewRecorder()
	_ = rt.Handler(w0, httptest.NewRequest("GET", target, nil), nil, false)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		w := httptest.NewRecorder()
		err := rt.Handler(w, httptest.NewRequest("GET", target, nil), nil, false)
		if err != nil && err != httpx.ErrDefer {
			b.Fatal(err)
		}
	}
}

func BenchmarkBaseline_G4_ActivityOCR_List5000Of10k_NoIdx(b *testing.B) {
	f := getFixture(b)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		rows, err := f.db.Query(`SELECT id, snapshot_id, session_id, text, char_count, token_count, embedding, embedding_model, embedding_dim, created_at FROM activity_ocr_frames WHERE embedding IS NOT NULL ORDER BY created_at DESC LIMIT 5000`)
		if err != nil {
			b.Fatal(err)
		}
		n := 0
		for rows.Next() {
			var id, sid, sess, text, model string
			var cc, tc, dim int
			var created int64
			var emb []byte
			if err := rows.Scan(&id, &sid, &sess, &text, &cc, &tc, &emb, &model, &dim, &created); err != nil {
				rows.Close()
				b.Fatal(err)
			}
			n++
		}
		rows.Close()
		if n != 5000 {
			b.Fatalf("got %d", n)
		}
	}
}

func BenchmarkBaseline_G5_MemorySleepCosine_2000x384(b *testing.B) {
	const N = 2000
	const D = 384
	vecs := make([][]float32, N)
	for i := range N {
		v := make([]float32, D)
		for d := range D {
			v[d] = float32(math.Sin(float64(i)*0.1 + float64(d)*0.01))
		}
		vecs[i] = v
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		hits := 0
		for i := range N {
			for j := i + 1; j < N; j++ {
				if 1-sqlitevec.Cosine(vecs[i], vecs[j]) >= 0.95 {
					hits++
				}
			}
		}
		if hits < 0 {
			b.Fatal(hits)
		}
	}
}

func BenchmarkBaseline_G5b_MemorySleepCosine_2000x384_Accelerate(b *testing.B) {
	const N = 2000
	const D = 384
	vecs := make([][]float32, N)
	for i := range N {
		v := make([]float32, D)
		for d := range D {
			v[d] = float32(math.Sin(float64(i)*0.1 + float64(d)*0.01))
		}
		vecs[i] = v
	}
	b.ReportAllocs()
	b.ResetTimer()
	const eps = 1e-4
	for b.Loop() {
		pairs, ok := sqlitevec.CosinePairsAbove(vecs, 0.95-eps)
		if !ok {
			b.Skip("Accelerate unavailable")
		}
		hits := 0
		for _, p := range pairs {
			if float64(p.Sim) >= 0.95+eps || 1-float64(sqlitevec.Cosine(vecs[p.I], vecs[p.J])) >= 0.95 {
				hits++
			}
		}
		if hits < 0 {
			b.Fatal(hits)
		}
	}
}
