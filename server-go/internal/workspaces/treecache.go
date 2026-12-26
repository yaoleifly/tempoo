package workspaces

import (
	"context"
	"io/fs"
	"os"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/fswatch"
)

const (
	defaultTreeUNCFreshTTL   = 30 * time.Second
	defaultTreeUNCStaleTTL   = 5 * time.Minute
	defaultTreeSlowFreshTTL  = 10 * time.Second
	defaultTreeSlowThreshold = 250 * time.Millisecond
	defaultTreeUNCBudget     = 5 * time.Second
	defaultTreeLocalBudget   = 15 * time.Second
	defaultTreeCacheMax      = 64
)

type treeResult struct {
	nodes     []any
	truncated bool
}

type treeOptions struct {
	ctx          context.Context
	showHidden   bool
	maxEntries   int
	maxDepth     int
	budget       time.Duration
	skipFileStat bool
	readDir      func(string) ([]fs.DirEntry, error)
	now          func() time.Time
}

type treeCacheKey struct {
	root       string
	showHidden bool
	maxEntries int
	maxDepth   int
}

type treeCacheEntry struct {
	res     treeResult
	gen     uint64
	builtAt time.Time
	dur     time.Duration
	unc     bool
}

type treeInFlight struct {
	gen  uint64
	done chan struct{}
	res  treeResult
	err  error
}

// treeCache shares concurrent tree builds (singleflight) across HTTP
// (/api/workspaces/:id/files), WebSocket (/ws/workspace/:id) and reference
// search, and caches slow / UNC (e.g. WSL2 9p) workspace trees with TTL and
// stale-while-revalidate background refresh.
type treeCache struct {
	mu       sync.Mutex
	gen      map[string]uint64
	entries  map[treeCacheKey]*treeCacheEntry
	inFlight map[treeCacheKey]*treeInFlight

	now           func() time.Time
	readDir       func(string) ([]fs.DirEntry, error)
	uncFreshTTL   time.Duration
	uncStaleTTL   time.Duration
	slowFreshTTL  time.Duration
	slowThreshold time.Duration
	uncBudget     time.Duration
	localBudget   time.Duration
	maxCached     int
}

var defaultTreeCache = &treeCache{}

func init() {
	prev := fswatch.Default.OnDirty
	fswatch.Default.OnDirty = func(workspacePath string) {
		MarkTreeDirty(workspacePath)
		if prev != nil {
			prev(workspacePath)
		}
	}
}

// MarkTreeDirty bumps the workspace's tree generation so future builds do not
// reuse an older clean snapshot.
func MarkTreeDirty(root string) { defaultTreeCache.markDirty(root) }

// InvalidateTreeCache drops all cached trees for root (used after Alma's own
// file mutation routes so the next listing reflects the change immediately).
func InvalidateTreeCache(root string) { defaultTreeCache.invalidate(root) }

func (tc *treeCache) clock() time.Time {
	if tc.now != nil {
		return tc.now()
	}
	return time.Now()
}

func (tc *treeCache) uncFresh() time.Duration {
	if tc.uncFreshTTL > 0 {
		return tc.uncFreshTTL
	}
	return defaultTreeUNCFreshTTL
}

func (tc *treeCache) uncStale() time.Duration {
	if tc.uncStaleTTL > 0 {
		return tc.uncStaleTTL
	}
	return defaultTreeUNCStaleTTL
}

func (tc *treeCache) slowFresh() time.Duration {
	if tc.slowFreshTTL > 0 {
		return tc.slowFreshTTL
	}
	return defaultTreeSlowFreshTTL
}

func (tc *treeCache) slowThresh() time.Duration {
	if tc.slowThreshold > 0 {
		return tc.slowThreshold
	}
	return defaultTreeSlowThreshold
}

func (tc *treeCache) budgetFor(unc bool) time.Duration {
	if unc {
		if tc.uncBudget > 0 {
			return tc.uncBudget
		}
		return defaultTreeUNCBudget
	}
	if tc.localBudget > 0 {
		return tc.localBudget
	}
	return defaultTreeLocalBudget
}

func (tc *treeCache) capSize() int {
	if tc.maxCached > 0 {
		return tc.maxCached
	}
	return defaultTreeCacheMax
}

func (tc *treeCache) markDirty(root string) {
	if root == "" {
		return
	}
	tc.mu.Lock()
	if tc.gen == nil {
		tc.gen = map[string]uint64{}
	}
	tc.gen[root]++
	for k, e := range tc.entries {
		if k.root == root && !e.unc { // get answers with it only while the tree is unchanged
			delete(tc.entries, k)
		}
	}
	tc.mu.Unlock()
}

func (tc *treeCache) invalidate(root string) {
	if root == "" {
		return
	}
	tc.mu.Lock()
	if tc.gen == nil {
		tc.gen = map[string]uint64{}
	}
	tc.gen[root]++
	for k := range tc.entries {
		if k.root == root {
			delete(tc.entries, k)
		}
	}
	tc.mu.Unlock()
}

func (tc *treeCache) get(ctx context.Context, root string, showHidden bool, maxEntries, maxDepth int, forceRefresh bool) (treeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return treeResult{}, err
	}
	unc := fswatch.IsUNCPath(root)
	key := treeCacheKey{root: root, showHidden: showHidden, maxEntries: maxEntries, maxDepth: maxDepth}

	tc.mu.Lock()
	if tc.gen == nil {
		tc.gen = map[string]uint64{}
	}
	if tc.entries == nil {
		tc.entries = map[treeCacheKey]*treeCacheEntry{}
	}
	if tc.inFlight == nil {
		tc.inFlight = map[treeCacheKey]*treeInFlight{}
	}
	curGen := tc.gen[root]
	now := tc.clock()

	if !forceRefresh {
		if e, ok := tc.entries[key]; ok {
			age := now.Sub(e.builtAt)
			if e.unc {
				if e.gen == curGen && age < tc.uncFresh() {
					res := e.res
					tc.mu.Unlock()
					return res, nil
				}
				if age < tc.uncStale() {
					// Stale-while-revalidate on UNC paths: return cached tree
					// immediately and kick off one background refresh.
					tc.startBuildLocked(key, curGen, unc)
					res := e.res
					tc.mu.Unlock()
					return res, nil
				}
			} else if e.gen == curGen && age < tc.slowFresh() {
				res := e.res
				tc.mu.Unlock()
				return res, nil
			}
		}
	}

	var flight *treeInFlight
	if !forceRefresh {
		if f := tc.inFlight[key]; f != nil && f.gen == curGen {
			flight = f
		}
	}
	if flight == nil {
		flight = tc.startBuildLocked(key, curGen, unc)
	}
	tc.mu.Unlock()

	select {
	case <-flight.done:
		return flight.res, flight.err
	case <-ctx.Done():
		return treeResult{}, ctx.Err()
	}
}

func (tc *treeCache) startBuildLocked(key treeCacheKey, gen uint64, unc bool) *treeInFlight {
	if f := tc.inFlight[key]; f != nil && f.gen == gen {
		return f
	}
	flight := &treeInFlight{gen: gen, done: make(chan struct{})}
	tc.inFlight[key] = flight
	go tc.runBuild(key, flight, unc)
	return flight
}

func (tc *treeCache) runBuild(key treeCacheKey, flight *treeInFlight, unc bool) {
	start := tc.clock()
	rd := tc.readDir
	if rd == nil {
		rd = os.ReadDir
	}
	res, err := buildTreeWithOpts(key.root, "", treeOptions{
		showHidden:   key.showHidden,
		maxEntries:   key.maxEntries,
		maxDepth:     key.maxDepth,
		budget:       tc.budgetFor(unc),
		skipFileStat: unc,
		readDir:      rd,
		now:          tc.clock,
	})
	dur := tc.clock().Sub(start)
	flight.res, flight.err = res, err

	tc.mu.Lock()
	if err == nil && (unc || dur >= tc.slowThresh()) {
		if tc.entries == nil {
			tc.entries = map[treeCacheKey]*treeCacheEntry{}
		}
		if _, exists := tc.entries[key]; !exists && len(tc.entries) >= tc.capSize() {
			var oldestKey treeCacheKey
			var oldestAt time.Time
			first := true
			for k, e := range tc.entries {
				if first || e.builtAt.Before(oldestAt) {
					oldestKey, oldestAt, first = k, e.builtAt, false
				}
			}
			if !first {
				delete(tc.entries, oldestKey)
			}
		}
		e := &treeCacheEntry{
			res:     res,
			gen:     flight.gen,
			builtAt: tc.clock(),
			dur:     dur,
			unc:     unc,
		}
		tc.entries[key] = e
		// A tree past its time is never answered with again: 9 MB for one of
		// 19,000 files, held as long as the server ran.
		ttl := tc.slowFresh()
		if unc {
			ttl = tc.uncStale()
		}
		at := e.builtAt // not e: the timer would hold a replaced tree
		time.AfterFunc(ttl, func() { tc.expire(key, at) })
	}
	if tc.inFlight[key] == flight {
		delete(tc.inFlight, key)
	}
	tc.mu.Unlock()
	close(flight.done)
}

func (tc *treeCache) expire(key treeCacheKey, at time.Time) {
	tc.mu.Lock()
	if e := tc.entries[key]; e != nil && e.builtAt.Equal(at) {
		delete(tc.entries, key)
	}
	tc.mu.Unlock()
}

func buildTreeCached(ctx context.Context, root string, showHidden bool, maxEntries, maxDepth int, forceRefresh bool) (treeResult, error) {
	return defaultTreeCache.get(ctx, root, showHidden, maxEntries, maxDepth, forceRefresh)
}
