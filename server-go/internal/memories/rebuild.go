package memories

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"
	"sync"

	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/router"
)

// B70: the embedding rebuild (memoryService.rebuildEmbeddings) runs here.
//
//	POST /api/memories/rebuild         rebuildMemoryEmbeddings
//	POST /api/memories/cancel-rebuild  cancelRebuild
//	GET  /api/memories/rebuild-progress getRebuildProgress
//	GET  /api/memories/status          getMemoryServiceStatus
//
// The progress lives here; every step Node's onProgress would have seen is
// handed to Node (Rebuild.Progress), which keeps it as the service's own
// state (isReady is false while it rebuilds, so the other memory routes
// answer Node's 503) and broadcasts it on /ws/memory. Whether initialize()
// ran, and its error, are Node's (Rebuild.State).
//
// A rebuild Go cannot start (no answer from Node, a provider or memory read
// Go cannot reproduce, a memory service that failed to initialize) goes to
// Node before any state changes; from then on, Node owns the progress, so
// the four routes stay Node's for the life of the process.

// Rebuild is the rebuild's wiring; a nil Service.Rebuild leaves the routes
// to Node.
type Rebuild struct {
	// State is nodebridge.MemoryState.
	State func(ctx context.Context) (*nodebridge.MemoryStatus, error)
	// Provider is embeddings.Resolve (nil: none).
	Provider func(ctx context.Context) (*embeddings.Provider, error)
	// Embed is embeddings.EmbedVia.
	Embed func(ctx context.Context, p *embeddings.Provider, text string) (*nodebridge.MemoryEmbedding, error)
	// Progress is nodebridge.MemoryRebuildProgress.
	Progress func(ctx context.Context, progress *jsonx.Object) error

	mu        sync.Mutex
	status    string // idle | rebuilding | completed | error
	total     int
	current   int
	errMsg    *string
	cancel    func()
	cancelled bool
	nodeOwned bool
	// served: the memories group is Go's (registerRebuild); nodeStatus is
	// the status of the last step Node took (its rebuildProgress.status).
	served     bool
	nodeStatus string
}

// rebuildConcurrency is CONCURRENCY_LIMIT.
const rebuildConcurrency = 10

func (rb *Rebuild) snapshotLocked() *jsonx.Object {
	o := jsonx.NewObject()
	st := rb.status
	if st == "" {
		st = "idle"
	}
	o.Set("status", st)
	o.Set("total", float64(rb.total))
	o.Set("current", float64(rb.current))
	if rb.errMsg != nil {
		o.Set("error", *rb.errMsg)
	}
	return o
}

// push hands the current progress to Node, in order (the rebuild runs on
// one goroutine).
func (rb *Rebuild) push(ctx context.Context) {
	rb.mu.Lock()
	snap := rb.snapshotLocked()
	rb.mu.Unlock()
	if err := rb.Progress(ctx, snap); err != nil {
		log.Printf("[memories] rebuild progress: %v", err)
		return
	}
	st, _ := snap.Val("status").(string)
	rb.mu.Lock()
	rb.nodeStatus = st
	rb.mu.Unlock()
}

// goOwned reports whether the rebuild state is Go's: served here and never
// handed to Node (nil: not Go's).
func (rb *Rebuild) goOwned() bool {
	if rb == nil {
		return false
	}
	rb.mu.Lock()
	defer rb.mu.Unlock()
	return rb.served && !rb.nodeOwned
}

// nodeSeesRebuilding is Node's isRebuilding() as Go last handed it.
func (rb *Rebuild) nodeSeesRebuilding() bool {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	return rb.nodeStatus == "rebuilding"
}

func (s *Service) registerRebuild(r *router.Registry) {
	rb := s.Rebuild
	if rb == nil || rb.State == nil || rb.Provider == nil || rb.Embed == nil || rb.Progress == nil {
		return
	}
	rb.mu.Lock()
	rb.served = r.Enabled(Group)
	rb.mu.Unlock()
	r.Handle(http.MethodGet, "/api/memories/status", Group, false, s.rebuildStatus)
	r.Handle(http.MethodGet, "/api/memories/rebuild-progress", Group, false, s.rebuildProgress)
	r.Handle(http.MethodPost, "/api/memories/rebuild", Group, false, s.rebuild)
	r.Handle(http.MethodPost, "/api/memories/cancel-rebuild", Group, false, s.cancelRebuild)
}

func (rb *Rebuild) owned() bool {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	return !rb.nodeOwned
}

func (rb *Rebuild) toNode() error {
	rb.mu.Lock()
	rb.nodeOwned = true
	rb.mu.Unlock()
	return httpx.ErrDefer
}

func (s *Service) rebuildStatus(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	rb := s.Rebuild
	if !rb.owned() {
		return httpx.ErrDefer
	}
	st, err := rb.State(r.Context())
	if err != nil {
		return httpx.ErrDefer
	}
	rb.mu.Lock()
	rebuilding := rb.status == "rebuilding"
	rb.mu.Unlock()
	o := jsonx.NewObject()
	o.Set("ready", st.Initialized && st.Error == nil && !rebuilding)
	o.Set("initialized", st.Initialized)
	if st.Error != nil {
		o.Set("error", *st.Error)
	} else {
		o.Set("error", nil)
	}
	o.Set("rebuilding", rebuilding)
	httpx.JSON(w, r, 200, o)
	return nil
}

func (s *Service) rebuildProgress(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	rb := s.Rebuild
	rb.mu.Lock()
	if rb.nodeOwned {
		rb.mu.Unlock()
		return httpx.ErrDefer
	}
	snap := rb.snapshotLocked()
	rb.mu.Unlock()
	httpx.JSON(w, r, 200, snap)
	return nil
}

func (s *Service) cancelRebuild(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	rb := s.Rebuild
	rb.mu.Lock()
	if rb.nodeOwned {
		rb.mu.Unlock()
		return httpx.ErrDefer
	}
	if rb.cancel != nil {
		rb.cancel()
	}
	rb.mu.Unlock()
	o := jsonx.NewObject()
	o.Set("success", true)
	o.Set("message", "Rebuild cancelled")
	httpx.JSON(w, r, 200, o)
	return nil
}

type memRow struct{ id, content string }

func (s *Service) rebuild(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	rb := s.Rebuild
	if !rb.owned() || s.DB == nil || s.DB() == nil {
		return httpx.ErrDefer
	}
	ctx := r.Context()
	p, err := rb.Provider(ctx)
	if err != nil {
		return rb.toNode()
	}
	if p == nil {
		o := jsonx.NewObject()
		o.Set("error", "No embedding provider available")
		o.Set("details", "Please configure an OpenAI or custom provider with an API key")
		httpx.JSON(w, r, 400, o)
		return nil
	}
	st, err := rb.State(ctx)
	if err != nil || st.Error != nil || !st.Initialized {
		// Node's db is set even when initialize() failed, and may be
		// set before it finished: what its rebuild then does is Node's.
		return rb.toNode()
	}
	fail := func(msg string) error {
		o := jsonx.NewObject()
		o.Set("success", false)
		o.Set("error", msg)
		httpx.JSON(w, r, 500, o)
		return nil
	}
	db := s.DB()
	rb.mu.Lock()
	if rb.status == "rebuilding" {
		rb.mu.Unlock()
		return fail("Rebuild already in progress")
	}
	rows, err := loadMemories(ctx, db)
	if err != nil {
		rb.mu.Unlock()
		return rb.toNode()
	}
	model := p.Model
	if model == "" {
		model = "text-embedding-3-small"
	}
	if len(rows) == 0 {
		rb.mu.Unlock()
		if err := setStoredModel(db, model); err != nil {
			return rb.toNode()
		}
		return rebuildDone(w, r)
	}
	rb.status, rb.total, rb.current, rb.errMsg, rb.cancelled = "rebuilding", len(rows), 0, nil, false
	// The job outlives the request, as Node's does when its client goes.
	job, cancel := context.WithCancel(context.WithoutCancel(ctx))
	rb.cancel = func() { rb.cancelled = true } // under rb.mu
	rb.mu.Unlock()
	defer cancel()

	msg, ok := rb.run(job, db, p, model, rows)
	rb.mu.Lock()
	rb.cancel = nil
	if ok {
		rb.status = "completed"
	} else {
		rb.status = "error"
		rb.errMsg = &msg
	}
	rb.mu.Unlock()
	rb.push(job)
	if !ok {
		return fail(msg)
	}
	return rebuildDone(w, r)
}

func rebuildDone(w http.ResponseWriter, r *http.Request) error {
	o := jsonx.NewObject()
	o.Set("success", true)
	o.Set("message", "Embedding rebuild completed")
	httpx.JSON(w, r, 200, o)
	return nil
}

func (rb *Rebuild) aborted() bool {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	return rb.cancelled
}

func (rb *Rebuild) step(ctx context.Context, n int) {
	rb.mu.Lock()
	rb.current = n
	rb.mu.Unlock()
	rb.push(ctx)
}

// run is rebuildEmbeddings' try block: an error message when it threw.
func (rb *Rebuild) run(ctx context.Context, db *sql.DB, p *embeddings.Provider, model string, rows []memRow) (string, bool) {
	rb.push(ctx)
	first, err := rb.Embed(ctx, p, rows[0].content)
	if err != nil {
		return err.Error(), false
	}
	if first.Failed {
		return first.Text, false
	}
	if first.Unusual || first.Dims <= 0 {
		return "invalid embedding", false
	}
	log.Printf("[MemoryService] New embedding model: %s, dimensions: %d", model, first.Dims)
	if _, err := db.ExecContext(ctx, `DROP TABLE IF EXISTS memory_embeddings`); err != nil {
		return err.Error(), false
	}
	if _, err := db.ExecContext(ctx, `
                CREATE VIRTUAL TABLE memory_embeddings USING vec0(
                    memory_id TEXT PRIMARY KEY,
                    embedding FLOAT[`+strconv.Itoa(first.Dims)+`]
                )
            `); err != nil {
		return err.Error(), false
	}
	insert := func(id, vec string) error {
		_, err := db.ExecContext(ctx, `INSERT INTO memory_embeddings (memory_id, embedding) VALUES (?, ?)`, id, vec)
		return err
	}
	if err := insert(rows[0].id, first.JSON); err != nil {
		return err.Error(), false
	}
	rb.step(ctx, 1)
	done := 1
	rest := rows[1:]
	for i := 0; i < len(rest); i += rebuildConcurrency {
		if rb.aborted() {
			return "Rebuild cancelled", false
		}
		batch := rest[i:min(i+rebuildConcurrency, len(rest))]
		out := make([]*nodebridge.MemoryEmbedding, len(batch))
		var wg sync.WaitGroup
		for j, m := range batch {
			wg.Add(1)
			go func() {
				defer wg.Done()
				e, err := rb.Embed(ctx, p, m.content)
				switch {
				case err != nil:
					log.Printf("Error rebuilding embedding for memory %s: %v", m.id, err)
				case e.Failed:
					log.Printf("Error rebuilding embedding for memory %s: %s", m.id, e.Text)
				case e.Unusual:
					// Node would insert what it got and vec0 would throw.
					out[j] = e
				default:
					out[j] = e
				}
			}()
		}
		wg.Wait()
		for j, e := range out {
			if e != nil {
				if e.Unusual {
					return "invalid embedding", false
				}
				if err := insert(batch[j].id, e.JSON); err != nil {
					return err.Error(), false
				}
			}
			done++
			rb.step(ctx, done)
		}
	}
	if err := setStoredModel(db, model); err != nil {
		return err.Error(), false
	}
	return "", true
}

func loadMemories(ctx context.Context, db *sql.DB) ([]memRow, error) {
	rs, err := db.QueryContext(ctx, `SELECT "id", "content" FROM "memories"`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []memRow
	for rs.Next() {
		var id, content sql.NullString
		if err := rs.Scan(&id, &content); err != nil {
			return nil, err
		}
		if !id.Valid || !content.Valid {
			return nil, errors.New("memories: null id or content")
		}
		out = append(out, memRow{id.String, content.String})
	}
	return out, rs.Err()
}

func setStoredModel(db *sql.DB, model string) error {
	_, err := db.Exec(`INSERT OR REPLACE INTO memory_metadata (key, value) VALUES (?, ?)`, "embedding_model", model)
	return err
}
