package localembed

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/embedrun"
	"github.com/yetone/alma/server-go/internal/gctune"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// ErrNode means the model is Node's to run: not downloaded yet (Node
// downloads it), not one Go runs, or Go could not load it.
var ErrNode = errors.New("localembed: Node's model")

// nodeWhy is ErrNode saying why (G374b), a fixed phrase for the Node wake
// reason (httpx.DeferWhy reads it): never a model id or an error's text.
type nodeWhy string

func (w nodeWhy) Error() string        { return ErrNode.Error() + ": " + string(w) }
func (w nodeWhy) Is(target error) bool { return target == ErrNode }
func (w nodeWhy) DeferWhy() string     { return string(w) }

// GoModels are the models Go runs itself (G263, G265), each checked
// against transformers.js on real text (embedrun TestParity). BGE, never
// checked, stays in Node's worker.
var GoModels = map[string]bool{
	"Xenova/multilingual-e5-small":                 true,
	"Xenova/all-MiniLM-L6-v2":                      true,
	"Xenova/paraphrase-multilingual-MiniLM-L12-v2": true,
}

// Runner is localEmbeddingService.generateEmbedding for GoModels: the
// downloaded model is loaded from <cacheDir>/<hfId> and run in Go, so a
// memory write or search with a local embedding model no longer starts
// Node. As in Node, at most two models stay loaded and each is dropped
// after three minutes unused. ALMA_NODE_LOCAL_EMBED=1: every model is
// Node's again.
type Runner struct {
	CacheDir string
	Idle     time.Duration                             // 0: 3 minutes
	Now      func() time.Time                          // nil: time.Now
	After    func(d time.Duration, f func())           // nil: time.AfterFunc
	Load     func(dir string) (*embedrun.Model, error) // nil: embedrun.Load
	Logf     func(format string, args ...any)          // nil: quiet

	// G461: a GoModels model not on disk is fetched through Fetch while
	// NodeIdle says the Node child holds nothing; either nil: Node
	// fetches it. Broadcast sends local-embedding-progress (nil: quiet).
	Fetch     Fetcher
	NodeIdle  func() bool
	Broadcast func(progress *jsonx.Object)

	mu     sync.Mutex
	loadMu sync.Mutex
	loaded map[string]*goModel // by HF id
	failed map[string]fileStamp
	armed  bool // an idle sweep is scheduled
	dls    map[string]*modelDownload
	prog   progressState // downloadProgress while it is Go's
	sentAt time.Time     // the last broadcast
}

type goModel struct {
	m    *embedrun.Model
	last time.Time
	run  sync.Mutex
	kept keptVectors
}

// keptVectors are a loaded model's latest answers by text: one message to
// a room of bots is embedded once for each of them, all at the same time.
// They go with the model.
type keptVectors struct {
	mu    sync.Mutex
	by    map[[sha256.Size]byte][]float32
	order [][sha256.Size]byte // oldest first
}

const maxKept = 64

func (k *keptVectors) get(key [sha256.Size]byte) []float32 {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.by[key])
}

func (k *keptVectors) put(key [sha256.Size]byte, v []float32) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.by == nil {
		k.by = map[[sha256.Size]byte][]float32{}
	}
	if k.by[key] == nil {
		if len(k.order) == maxKept {
			delete(k.by, k.order[0])
			k.order = slices.Delete(k.order, 0, 1)
		}
		k.order = append(k.order, key)
	}
	k.by[key] = slices.Clone(v)
}

// fileStamp is a model file that failed to load: the same file is not read
// again, a replaced one is.
type fileStamp struct {
	size int64
	mod  time.Time
}

const maxLoaded = 2

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Runner) idle() time.Duration {
	if r.Idle > 0 {
		return r.Idle
	}
	return 3 * time.Minute
}

func (r *Runner) logf(format string, args ...any) {
	if r.Logf != nil {
		r.Logf(format, args...)
	}
}

// Embed is generateEmbedding(text, model): the mean-pooled, normalized
// vector. model is a catalog id or HF id; "" is the catalog's first. Once
// ctx ends the run stops, with ctx's error.
func (r *Runner) Embed(ctx context.Context, model, text string) ([]float32, error) {
	hfID, ok := r.goHF(model)
	if !ok {
		return nil, nodeWhy("local model not run in Go")
	}
	if err := r.ensureDownloaded(ctx, hfID); err != nil { // G461
		return nil, err
	}
	gm, err := r.get(hfID)
	if err != nil {
		return nil, err
	}
	key := sha256.Sum256([]byte(text))
	if v := gm.kept.get(key); v != nil {
		r.touch(hfID)
		return v, nil
	}
	gm.run.Lock()
	defer gm.run.Unlock()
	if v := gm.kept.get(key); v != nil { // embedded while this one waited
		r.touch(hfID)
		return v, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	done := gctune.Wide()
	v, err := gm.m.EmbedContext(ctx, text)
	done()
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		r.logf("[LocalEmbedding] Go run of %s failed: %v", hfID, err)
		return nil, nodeWhy("local model run failed")
	}
	gm.kept.put(key, v)
	r.touch(hfID)
	return v, nil
}

// goHF is the HF id of model when Go runs it.
func (r *Runner) goHF(model string) (string, bool) {
	if r == nil || os.Getenv("ALMA_NODE_LOCAL_EMBED") == "1" {
		return "", false
	}
	hfID := model
	if model == "" {
		hfID = Models[0].HuggingfaceID
	} else if m, ok := Resolve(model); ok {
		hfID = m.HuggingfaceID
	}
	return hfID, GoModels[hfID]
}

// Runs says whether Embed would run model here rather than answer ErrNode
// at once: Go runs it, it is downloaded, and its file has not failed to
// load. Nothing is loaded.
func (r *Runner) Runs(model string) bool {
	hfID, ok := r.goHF(model)
	if !ok {
		return false
	}
	r.mu.Lock()
	gm := r.loaded[hfID]
	r.mu.Unlock()
	if gm != nil {
		return true
	}
	st, err := os.Stat(filepath.Join(r.CacheDir, filepath.FromSlash(hfID), embedrun.ModelFile))
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	f, bad := r.failed[hfID]
	return !bad || f != (fileStamp{st.Size(), st.ModTime()})
}

// Warm loads model if its files are here, so that the Embed about to come
// does not wait for that. It downloads nothing.
func (r *Runner) Warm(model string) {
	if !r.Runs(model) {
		return
	}
	hfID, _ := r.goHF(model)
	if _, err := r.get(hfID); err == nil {
		r.touch(hfID)
	}
}

// Loaded says whether model is loaded here (isModelLoaded for it).
func (r *Runner) Loaded(model string) bool {
	hfID, ok := r.goHF(model)
	if !ok {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.loaded[hfID] != nil
}

// Ready is localEmbeddingService.isReady() for the Go side: a model is
// loaded here.
func (r *Runner) Ready() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.loaded) > 0
}

// Release drops a loaded model whose files are about to be deleted.
func (r *Runner) Release(hfID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	_, had := r.loaded[hfID]
	delete(r.loaded, hfID)
	delete(r.failed, hfID)
	r.cancelDownloadLocked(hfID) // G461
	if had && r.prog.status != "" {
		// releaseForDelete: updateProgress, which keeps the other fields.
		r.prog.status, r.prog.modelID, r.prog.progress = "idle", nil, 0
	}
	r.mu.Unlock()
	if had {
		r.logf("[LocalEmbedding] Unloaded Go model (deleted): %s", hfID)
		debug.FreeOSMemory()
	}
}

func (r *Runner) get(hfID string) (*goModel, error) {
	r.mu.Lock()
	if gm := r.loaded[hfID]; gm != nil {
		r.mu.Unlock()
		return gm, nil
	}
	r.mu.Unlock()
	// One load at a time: two models loading together double the peak.
	r.loadMu.Lock()
	defer r.loadMu.Unlock()
	r.mu.Lock()
	if gm := r.loaded[hfID]; gm != nil {
		r.mu.Unlock()
		return gm, nil
	}
	r.mu.Unlock()
	dir := filepath.Join(r.CacheDir, filepath.FromSlash(hfID))
	st, err := os.Stat(filepath.Join(dir, embedrun.ModelFile))
	if err != nil || !st.Mode().IsRegular() {
		return nil, nodeWhy("local model not downloaded") // Node downloads it
	}
	stamp := fileStamp{st.Size(), st.ModTime()}
	r.mu.Lock()
	if f, ok := r.failed[hfID]; ok && f == stamp {
		r.mu.Unlock()
		return nil, nodeWhy("local model failed to load")
	}
	r.mu.Unlock()
	load := r.Load
	if load == nil {
		load = embedrun.Load
	}
	t0 := time.Now()
	done := gctune.Wide()
	m, err := load(dir)
	done()
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		if r.failed == nil {
			r.failed = map[string]fileStamp{}
		}
		r.failed[hfID] = stamp
		r.logf("[LocalEmbedding] Go cannot load %s, leaving it to Node: %v", hfID, err)
		return nil, nodeWhy("local model failed to load")
	}
	if r.loaded == nil {
		r.loaded = map[string]*goModel{}
	}
	gm := &goModel{m: m, last: r.now()}
	r.loaded[hfID] = gm
	for len(r.loaded) > maxLoaded {
		oldest := ""
		for id, o := range r.loaded {
			if id != hfID && (oldest == "" || o.last.Before(r.loaded[oldest].last)) {
				oldest = id
			}
		}
		delete(r.loaded, oldest)
		r.logf("[LocalEmbedding] Unloaded Go model (evicted): %s", oldest)
	}
	r.logf("[LocalEmbedding] Go model loaded: %s in %s (%d resident)", hfID, time.Since(t0).Round(time.Millisecond), len(r.loaded))
	r.scheduleLocked(r.idle())
	return gm, nil
}

func (r *Runner) touch(hfID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if gm := r.loaded[hfID]; gm != nil {
		gm.last = r.now()
	}
	r.scheduleLocked(r.idle())
}

// scheduleLocked arms the idle sweep unless one is armed.
func (r *Runner) scheduleLocked(d time.Duration) {
	if r.armed {
		return
	}
	r.armed = true
	if r.After != nil {
		r.After(d, r.sweep)
		return
	}
	time.AfterFunc(d, r.sweep)
}

// sweep is unloadIdleModels: drop what has not been used for the idle
// window, then wake again when the next one would expire.
func (r *Runner) sweep() {
	r.mu.Lock()
	r.armed = false
	cutoff := r.now().Add(-r.idle())
	dropped := false
	var next time.Time
	for id, gm := range r.loaded {
		if !gm.last.After(cutoff) && gm.run.TryLock() {
			delete(r.loaded, id)
			gm.run.Unlock()
			dropped = true
			r.logf("[LocalEmbedding] Unloaded Go model (idle): %s", id)
			continue
		}
		if next.IsZero() || gm.last.Before(next) {
			next = gm.last
		}
	}
	if len(r.loaded) > 0 {
		r.scheduleLocked(max(time.Second, next.Add(r.idle()).Sub(r.now())))
	}
	r.mu.Unlock()
	if dropped {
		// The weights and the arenas the run grew go back to the OS, as
		// ending Node's worker does.
		debug.FreeOSMemory()
	}
}
