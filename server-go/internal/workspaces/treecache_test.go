package workspaces

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

type spyDirEntry struct {
	name      string
	mode      fs.FileMode
	size      int64
	modTime   time.Time
	typeCalls *atomic.Int64
	infoCalls *atomic.Int64
}

func (e *spyDirEntry) Name() string { return e.name }
func (e *spyDirEntry) IsDir() bool  { return e.mode.IsDir() }
func (e *spyDirEntry) Type() fs.FileMode {
	if e.typeCalls != nil {
		e.typeCalls.Add(1)
	}
	return e.mode.Type()
}
func (e *spyDirEntry) Info() (fs.FileInfo, error) {
	if e.infoCalls != nil {
		e.infoCalls.Add(1)
	}
	return spyFileInfo{name: e.name, mode: e.mode, size: e.size, modTime: e.modTime}, nil
}

type spyFileInfo struct {
	name    string
	mode    fs.FileMode
	size    int64
	modTime time.Time
}

func (i spyFileInfo) Name() string       { return i.name }
func (i spyFileInfo) Size() int64        { return i.size }
func (i spyFileInfo) Mode() fs.FileMode  { return i.mode }
func (i spyFileInfo) ModTime() time.Time { return i.modTime }
func (i spyFileInfo) IsDir() bool        { return i.mode.IsDir() }
func (i spyFileInfo) Sys() any           { return nil }

func TestBuildTreeSkipsIgnoredDirsBeforeStat(t *testing.T) {
	var ignoredTypeCalls, ignoredInfoCalls atomic.Int64
	var fileInfoCalls atomic.Int64
	var readDirs []string

	root := `\\wsl.localhost\Ubuntu\home\ray\huge-repo`
	srcDir := filepath.Join(root, "src")

	rd := func(dir string) ([]fs.DirEntry, error) {
		readDirs = append(readDirs, dir)
		switch dir {
		case root:
			return []fs.DirEntry{
				&spyDirEntry{name: ".git", mode: fs.ModeDir, typeCalls: &ignoredTypeCalls, infoCalls: &ignoredInfoCalls},
				&spyDirEntry{name: "node_modules", mode: fs.ModeDir, typeCalls: &ignoredTypeCalls, infoCalls: &ignoredInfoCalls},
				&spyDirEntry{name: ".alma-snapshots", mode: fs.ModeDir, typeCalls: &ignoredTypeCalls, infoCalls: &ignoredInfoCalls},
				&spyDirEntry{name: ".cache", mode: fs.ModeDir, typeCalls: &ignoredTypeCalls, infoCalls: &ignoredInfoCalls},
				&spyDirEntry{name: "dist", mode: fs.ModeDir, typeCalls: &ignoredTypeCalls, infoCalls: &ignoredInfoCalls},
				&spyDirEntry{name: ".env", mode: 0, typeCalls: &ignoredTypeCalls, infoCalls: &ignoredInfoCalls},
				&spyDirEntry{name: "src", mode: fs.ModeDir},
				&spyDirEntry{name: "README.md", mode: 0, size: 42, modTime: time.Unix(1700000000, 0), infoCalls: &fileInfoCalls},
			}, nil
		case srcDir:
			return []fs.DirEntry{
				&spyDirEntry{name: "index.ts", mode: 0, size: 120, modTime: time.Unix(1700000000, 0), infoCalls: &fileInfoCalls},
			}, nil
		default:
			t.Fatalf("unexpected ReadDir(%q)", dir)
			return nil, os.ErrNotExist
		}
	}

	res, err := buildTreeWithOpts(root, "", treeOptions{
		showHidden:   false,
		maxEntries:   100,
		maxDepth:     -1,
		skipFileStat: true,
		readDir:      rd,
	})
	if err != nil {
		t.Fatalf("buildTreeWithOpts: %v", err)
	}
	if res.truncated {
		t.Fatalf("unexpected truncated=true")
	}
	if ignoredTypeCalls.Load() != 0 || ignoredInfoCalls.Load() != 0 {
		t.Fatalf("ignored entries triggered Type=%d Info=%d, want 0/0", ignoredTypeCalls.Load(), ignoredInfoCalls.Load())
	}
	if fileInfoCalls.Load() != 0 {
		t.Fatalf("UNC skipFileStat triggered Info=%d, want 0", fileInfoCalls.Load())
	}
	if len(readDirs) != 2 {
		t.Fatalf("readDirs = %v, want only root and src", readDirs)
	}
	if got := jsonx.MarshalString(res.nodes); got != `[{"name":"src","path":"src","type":"directory","children":[{"name":"index.ts","path":"src/index.ts","type":"file"}]},{"name":"README.md","path":"README.md","type":"file"}]` {
		t.Fatalf("tree = %s", got)
	}
}

func TestBuildTreeTimeBudgetReturnsPartialBFS(t *testing.T) {
	root := `\\wsl.localhost\Ubuntu\home\ray\slow-repo`
	cur := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	now := func() time.Time { return cur }

	rd := func(dir string) ([]fs.DirEntry, error) {
		switch dir {
		case root:
			return []fs.DirEntry{
				&spyDirEntry{name: "a", mode: fs.ModeDir},
				&spyDirEntry{name: "b", mode: fs.ModeDir},
				&spyDirEntry{name: "top.txt", mode: 0},
			}, nil
		case filepath.Join(root, "a"):
			// Reading "a" consumes the full budget so "b" is cut cleanly.
			cur = cur.Add(6 * time.Second)
			return []fs.DirEntry{
				&spyDirEntry{name: "inside-a.txt", mode: 0},
			}, nil
		case filepath.Join(root, "b"):
			t.Fatal("directory b should not be read after budget elapsed")
			return nil, nil
		default:
			return nil, os.ErrNotExist
		}
	}

	res, err := buildTreeWithOpts(root, "", treeOptions{
		maxEntries:   1000,
		maxDepth:     -1,
		budget:       5 * time.Second,
		skipFileStat: true,
		readDir:      rd,
		now:          now,
	})
	if err != nil {
		t.Fatalf("buildTreeWithOpts: %v", err)
	}
	if !res.truncated {
		t.Fatalf("expected truncated=true when budget expired")
	}
	// Root entries (a, b, top.txt) and completed folder a are returned cleanly.
	want := `[{"name":"a","path":"a","type":"directory","children":[{"name":"inside-a.txt","path":"a/inside-a.txt","type":"file"}]},{"name":"b","path":"b","type":"directory","children":[]},{"name":"top.txt","path":"top.txt","type":"file"}]`
	if got := jsonx.MarshalString(res.nodes); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestTreeCacheSingleflightAndUNCTTL(t *testing.T) {
	root := `\\wsl.localhost\Ubuntu\home\ray\cached-repo`
	var mu sync.Mutex
	cur := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	version := 1
	var builds atomic.Int32
	gate := make(chan struct{})
	firstEntered := make(chan struct{}, 1)

	tc := &treeCache{
		now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return cur
		},
		uncFreshTTL: 30 * time.Second,
		uncStaleTTL: 5 * time.Minute,
		uncBudget:   5 * time.Second,
		readDir: func(dir string) ([]fs.DirEntry, error) {
			if dir != root {
				return nil, os.ErrNotExist
			}
			n := builds.Add(1)
			if n == 1 {
				select {
				case firstEntered <- struct{}{}:
				default:
				}
				<-gate
			}
			mu.Lock()
			v := version
			mu.Unlock()
			return []fs.DirEntry{
				&spyDirEntry{name: fmt.Sprintf("v%d.txt", v), mode: 0},
			}, nil
		},
	}

	// 1. Singleflight: two concurrent callers share ONE build.
	var wg sync.WaitGroup
	results := make([]treeResult, 2)
	errs := make([]error, 2)
	wg.Add(2)
	for i := range 2 {
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = tc.get(context.Background(), root, false, treeMaxEntries, -1, false)
		}(i)
	}
	<-firstEntered
	// Give the second goroutine a beat to join inFlight.
	time.Sleep(25 * time.Millisecond)
	close(gate)
	wg.Wait()
	for i := range 2 {
		if errs[i] != nil {
			t.Fatalf("caller %d err: %v", i, errs[i])
		}
		if got := jsonx.MarshalString(results[i].nodes); got != `[{"name":"v1.txt","path":"v1.txt","type":"file"}]` {
			t.Fatalf("caller %d got %s", i, got)
		}
	}
	if builds.Load() != 1 {
		t.Fatalf("concurrent callers triggered %d builds, want 1", builds.Load())
	}

	// 2. Fresh TTL hit: no extra build within 30s.
	mu.Lock()
	cur = cur.Add(10 * time.Second)
	version = 2
	mu.Unlock()
	res, err := tc.get(context.Background(), root, false, treeMaxEntries, -1, false)
	if err != nil {
		t.Fatalf("fresh hit: %v", err)
	}
	if builds.Load() != 1 {
		t.Fatalf("fresh cache hit triggered build (count=%d)", builds.Load())
	}
	if got := jsonx.MarshalString(res.nodes); got != `[{"name":"v1.txt","path":"v1.txt","type":"file"}]` {
		t.Fatalf("fresh hit = %s", got)
	}

	// 3. Stale-while-revalidate: past freshTTL (30s) returns v1 immediately and refreshes to v2 in background.
	mu.Lock()
	cur = cur.Add(30 * time.Second)
	mu.Unlock()
	res, err = tc.get(context.Background(), root, false, treeMaxEntries, -1, false)
	if err != nil {
		t.Fatalf("stale hit: %v", err)
	}
	if got := jsonx.MarshalString(res.nodes); got != `[{"name":"v1.txt","path":"v1.txt","type":"file"}]` {
		t.Fatalf("stale hit should serve cached v1 immediately, got %s", got)
	}
	// Wait for background refresh to complete.
	deadline := time.Now().Add(2 * time.Second)
	for builds.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		res, err = tc.get(context.Background(), root, false, treeMaxEntries, -1, false)
		if err == nil && jsonx.MarshalString(res.nodes) == `[{"name":"v2.txt","path":"v2.txt","type":"file"}]` {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := jsonx.MarshalString(res.nodes); got != `[{"name":"v2.txt","path":"v2.txt","type":"file"}]` {
		t.Fatalf("after background refresh got %s, want v2", got)
	}

	// 4. forceRefresh bypasses fresh cache immediately.
	mu.Lock()
	version = 3
	mu.Unlock()
	res, err = tc.get(context.Background(), root, false, treeMaxEntries, -1, true)
	if err != nil {
		t.Fatalf("forceRefresh: %v", err)
	}
	if got := jsonx.MarshalString(res.nodes); got != `[{"name":"v3.txt","path":"v3.txt","type":"file"}]` {
		t.Fatalf("forceRefresh got %s, want v3", got)
	}

	// 5. invalidate drops cache so next normal call rebuilds synchronously.
	mu.Lock()
	version = 4
	mu.Unlock()
	tc.invalidate(root)
	res, err = tc.get(context.Background(), root, false, treeMaxEntries, -1, false)
	if err != nil {
		t.Fatalf("after invalidate: %v", err)
	}
	if got := jsonx.MarshalString(res.nodes); got != `[{"name":"v4.txt","path":"v4.txt","type":"file"}]` {
		t.Fatalf("after invalidate got %s, want v4", got)
	}
}

func TestFilesEndpointDepthParam(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "nested", "deep.go"), []byte("package nested"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "top.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	db := turnProjectDB(t)
	_, err := db.Exec(`INSERT INTO workspaces (id, path, name, is_temporary, show_in_list, is_session, is_worktree, auto_worktree, created_at, updated_at) VALUES ('w1', ?, 'proj', 0, 1, 0, 0, 0, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, root)
	if err != nil {
		t.Fatal(err)
	}

	reg := router.New("")
	(&Service{DB: func() *sql.DB { return db }}).Register(reg)

	o := routetest.Obj(t, reg, http.MethodGet, "/api/workspaces/w1/files?depth=1", "", 200)
	files, _ := o.Val("files").([]any)
	if len(files) != 2 {
		t.Fatalf("depth=1 len=%d, want 2: %s", len(files), jsonx.MarshalString(o))
	}
	srcObj, _ := jsonx.AsObject(files[0])
	children, _ := srcObj.Val("children").([]any)
	if len(children) != 0 {
		t.Fatalf("depth=1 src.children len=%d, want 0", len(children))
	}

	// Full tree returns nested/deep.go.
	full := routetest.Obj(t, reg, http.MethodGet, "/api/workspaces/w1/files?refresh=true", "", 200)
	fullFiles, _ := full.Val("files").([]any)
	fullSrc, _ := jsonx.AsObject(fullFiles[0])
	fullChildren, _ := fullSrc.Val("children").([]any)
	if len(fullChildren) != 1 {
		t.Fatalf("full tree src.children len=%d, want 1", len(fullChildren))
	}
}

// TestTreeCacheDropsOldTrees: a tree past its time, or of a folder that
// changed, is not held.
func TestTreeCacheDropsOldTrees(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	tc := &treeCache{slowThreshold: time.Nanosecond, slowFreshTTL: 60 * time.Millisecond}
	held := func() int {
		tc.mu.Lock()
		defer tc.mu.Unlock()
		return len(tc.entries)
	}
	get := func() {
		t.Helper()
		if _, err := tc.get(context.Background(), root, false, 100, 5, false); err != nil {
			t.Fatal(err)
		}
	}
	get()
	if held() != 1 {
		t.Fatal("a slow tree is kept for a while")
	}
	for i := 0; held() != 0; i++ {
		if i == 100 {
			t.Fatal("still held past its time")
		}
		time.Sleep(20 * time.Millisecond)
	}
	tc.slowFreshTTL = time.Minute
	get()
	tc.markDirty(root)
	if held() != 0 {
		t.Fatal("still held after the folder changed")
	}
}
