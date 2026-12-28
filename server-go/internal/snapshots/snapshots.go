// Package snapshots is electron/snapshotService.ts's createSnapshot, the
// pre-generation workspace snapshot of a turn's begin (turn begin S2,
// PLAN.md): content-addressed objects (sha256, gzip) under
// <workspace>/.alma-snapshots, an index.json of the current state, one
// snapshots/<id>.json per snapshot and a history.json of their metadata.
// The files are Node's byte for byte (JSON text, key order), so Node's
// rollback, diff and listing read a Go snapshot as their own; the objects
// are gzip streams of the same content (the compressed bytes may differ).
//
// Node keeps one SnapshotService per workspace root for the process's
// life (getSnapshotService); so does Get: the current index loaded once,
// the mtime cache, the too-large backoff and the in-flight scan concurrent
// turns share.
//
// Divergences: Node's index key order is the order its parallel hashes
// finished in; Go's is its walk order (a directory's files, then its
// subdirectories). A config ignore glob that Go's regexp cannot compile
// drops the config's patterns as one JavaScript cannot compile does.
package snapshots

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Node's SnapshotService constants. MaxSnapshotFiles is a var as Node's
// static is (tests lower it).
const (
	maxFileSize   = 10 * 1024 * 1024
	tooLargeRetry = 10 * time.Minute
)

var MaxSnapshotFiles = 100_000

// TooLargeError is SnapshotTooLargeError.
type TooLargeError struct{ Root string }

func (e *TooLargeError) Error() string {
	return fmt.Sprintf("Workspace %s has more than %d files; snapshots are off for it", e.Root, MaxSnapshotFiles)
}

// Node's default ignore patterns, unanchored and tested on the OS-separated
// relative path (so `/out/` keeps "layout.tsx" out too, as in Node).
var defaultIgnore = func() []*regexp.Regexp {
	src := []string{
		`node_modules`, `\.git`, `\.alma-snapshots`, `dist`, `build`, `\.next`, `\.nuxt`, `\.cache`, `\.vscode`,
		`\.idea`, `out`, `coverage`, `__pycache__`, `\.pytest_cache`, `\.mypy_cache`, `\.venv`, `venv`, `\.turbo`,
		`vendor`, `target`, `\.DS_Store`, `Thumbs\.db`, `\.env\.local`, `\.env\.\w+\.local`,
	}
	out := make([]*regexp.Regexp, len(src))
	for i, s := range src {
		out[i] = regexp.MustCompile(s)
	}
	return out
}()

// Snapshot is a created snapshot's metadata (its index stays on disk).
type Snapshot struct {
	ID, Timestamp, Message   string
	ParentID                 any // string or nil
	Added, Modified, Deleted int
}

// Service is one workspace root's SnapshotService.
type Service struct {
	root, dir, objects, snaps, config, indexPath, history string

	mu          sync.Mutex
	op          sync.Mutex // a create and a rollback, one at a time
	initialized bool
	current     *jsonx.Object // nil = Node's null currentIndex
	mtime       map[string]int64
	tooLargeAt  time.Time
	inFlight    *call
	starts      map[chan struct{}]bool // Start's runs, until their done returns
	configGlobs []*regexp.Regexp
	indexStamp  stamp // index.json as Go last read or wrote it
	prune       pruneState
}

// stamp is a file's modification time and size.
type stamp struct {
	mod  time.Time
	size int64
}

func stampOf(p string) stamp {
	st, err := os.Stat(p)
	if err != nil {
		return stamp{}
	}
	return stamp{st.ModTime(), st.Size()}
}

type call struct {
	done chan struct{}
	snap *Snapshot
	err  error
}

var (
	regMu    sync.Mutex
	registry = map[string]*Service{}
)

// Get is getSnapshotService: one Service per root for the process's life.
func Get(root string) *Service {
	regMu.Lock()
	defer regMu.Unlock()
	if s := registry[root]; s != nil {
		return s
	}
	dir := filepath.Join(root, ".alma-snapshots")
	s := &Service{
		root: root, dir: dir,
		objects:   filepath.Join(dir, "objects"),
		snaps:     filepath.Join(dir, "snapshots"),
		config:    filepath.Join(dir, "config.json"),
		indexPath: filepath.Join(dir, "index.json"),
		history:   filepath.Join(dir, "history.json"),
		mtime:     map[string]int64{},
	}
	registry[root] = s
	return s
}

// Create is createSnapshot: a call while another runs shares its result
// (the first caller's message included), as Node's inFlight does.
func (s *Service) Create(message string) (*Snapshot, error) {
	c, owner := s.begin()
	if owner {
		s.run(c, message)
	} else {
		<-c.done
	}
	return c.snap, c.err
}

// Start is Create in the background: the scan is in flight when Start
// returns, and done gets its result. Await waits for both, the scan and
// done (a turn ends after its snapshot's id is on the user row). A turn
// starts streaming while its "before" snapshot is taken; its tools wait
// for the snapshot (Await) before they can touch the workspace.
func (s *Service) Start(message string, done func(*Snapshot, error)) {
	c, owner := s.begin()
	fin := make(chan struct{})
	s.mu.Lock()
	if s.starts == nil {
		s.starts = map[chan struct{}]bool{}
	}
	s.starts[fin] = true
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.starts, fin)
			s.mu.Unlock()
			close(fin)
		}()
		if owner {
			s.run(c, message)
		} else {
			<-c.done
		}
		done(c.snap, c.err)
	}()
}

// Await waits until no snapshot of root is in flight (Start's done
// included), or ctx ends. It never starts one: a root nothing snapshotted
// returns at once.
func Await(ctx context.Context, root string) error {
	regMu.Lock()
	s := registry[root]
	regMu.Unlock()
	if s == nil {
		return nil
	}
	s.mu.Lock()
	var wait []chan struct{}
	if c := s.inFlight; c != nil {
		wait = append(wait, c.done)
	}
	for fin := range s.starts {
		wait = append(wait, fin)
	}
	s.mu.Unlock()
	for _, ch := range wait {
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// begin joins the scan in flight, or registers a new one (owner: the
// caller runs it).
func (s *Service) begin() (c *call, owner bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.inFlight; c != nil {
		return c, false
	}
	c = &call{done: make(chan struct{})}
	s.inFlight = c
	return c, true
}

func (s *Service) run(c *call, message string) {
	defer func() {
		s.mu.Lock()
		s.inFlight = nil
		s.mu.Unlock()
		close(c.done)
	}()
	s.op.Lock()
	c.snap, c.err = s.createOnce(message)
	s.op.Unlock()
	if c.err == nil {
		s.maybePrune()
	}
}

// The rest runs one at a time per Service (Create's in-flight gate).

func (s *Service) initialize() error {
	if s.initialized {
		// The Service outlives its workspace: a deleted thread's workspace
		// goes to the trash and the next thread of that title gets the same
		// path. Writing into the missing snapshots/ failed every snapshot
		// there, so start over on the new folder (as Node does).
		if _, err := os.Stat(s.snaps); err == nil {
			return nil
		}
		s.initialized = false
		s.current = nil
		s.mtime = map[string]int64{}
		s.indexStamp = stamp{}
	}
	if err := os.MkdirAll(s.objects, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(s.snaps, 0o755); err != nil {
		return err
	}
	s.ensureGitignore()
	loaded := false
	if b, err := os.ReadFile(s.indexPath); err == nil {
		if v, err := jsonx.Parse(b); err == nil {
			loaded = true
			s.current, _ = jsonx.AsObject(v) // JSON null (or a non-object) reads as Node's falsy index
		}
	}
	if !loaded {
		s.current = jsonx.NewObject()
		if err := s.saveIndex(); err != nil {
			return err
		}
	} else {
		s.indexStamp = stampOf(s.indexPath)
		s.loadMtimes()
	}
	if _, err := os.Stat(s.config); err != nil {
		cfg := jsonx.NewObject()
		cfg.Set("version", float64(1))
		cfg.Set("ignorePatterns", []any{"node_modules/**", ".git/**", "dist/**", "build/**", ".next/**", "*.log"})
		if err := os.WriteFile(s.config, jsonx.MarshalIndent(cfg, "  "), 0o644); err != nil {
			return err
		}
	}
	s.initialized = true
	return nil
}

func (s *Service) createOnce(message string) (*Snapshot, error) {
	if !s.tooLargeAt.IsZero() && time.Since(s.tooLargeAt) < tooLargeRetry {
		return nil, &TooLargeError{s.root}
	}
	if err := s.initialize(); err != nil {
		return nil, err
	}
	s.reloadIndex()
	timestamp := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	sum := sha256.Sum256([]byte(timestamp + "-" + message + "-" + jsonx.FormatNumber(rand.Float64())))
	id := hex.EncodeToString(sum[:])[:16]

	next, mtimes := s.scan()
	if next == nil {
		s.tooLargeAt = time.Now()
		return nil, &TooLargeError{s.root}
	}
	s.tooLargeAt = time.Time{}

	prev := s.current
	if prev == nil {
		prev = jsonx.NewObject()
	}
	added, modified, deleted := diff(prev, next)
	for _, rel := range append(append([]string(nil), added...), modified...) {
		if _, err := s.storeFile(filepath.Join(s.root, rel)); err != nil {
			return nil, err
		}
	}
	parent, err := s.latestID()
	if err != nil {
		return nil, err
	}
	stats := jsonx.NewObject()
	stats.Set("added", float64(len(added)))
	stats.Set("modified", float64(len(modified)))
	stats.Set("deleted", float64(len(deleted)))
	snap := jsonx.NewObject()
	snap.Set("id", id)
	snap.Set("timestamp", timestamp)
	snap.Set("message", message)
	snap.Set("parentId", parent)
	snap.Set("stats", stats)
	snap.Set("index", next.Clone())
	if err := os.WriteFile(filepath.Join(s.snaps, id+".json"), jsonx.Marshal(snap), 0o644); err != nil {
		return nil, err
	}
	s.current = next
	if err := s.saveIndex(); err != nil {
		return nil, err
	}
	// The hashes in the index are now the ones these mtimes vouch for.
	s.mtime = mtimes
	s.saveMtimes()
	snap.Delete("index")
	if err := s.appendHistory(snap); err != nil {
		return nil, err
	}
	log.Printf("[Snapshot] Created snapshot %s: %s", id, message)
	log.Printf("[Snapshot] Stats: +%d ~%d -%d", len(added), len(modified), len(deleted))
	return &Snapshot{ID: id, Timestamp: timestamp, Message: message, ParentID: parent,
		Added: len(added), Modified: len(modified), Deleted: len(deleted)}, nil
}

func (s *Service) saveIndex() error {
	idx := s.current
	if idx == nil {
		idx = jsonx.NewObject()
	}
	err := os.WriteFile(s.indexPath, jsonx.Marshal(idx), 0o644)
	s.indexStamp = stampOf(s.indexPath)
	return err
}

// mtimesFile keeps the mtime cache across launches, for the index.json it
// was written with (its modification time and size): a restart reuses the
// hashes of files that did not change instead of reading and hashing the
// whole workspace again. An index anyone else wrote since (Node, a
// rollback) does not match, and the cache starts empty as before.
const mtimesFile = "scan-cache.json"

type mtimesDisk struct {
	IndexMod  int64            `json:"indexMod"`
	IndexSize int64            `json:"indexSize"`
	Mtime     map[string]int64 `json:"mtime"`
}

func (s *Service) loadMtimes() {
	b, err := os.ReadFile(filepath.Join(s.dir, mtimesFile))
	if err != nil {
		return
	}
	var d mtimesDisk
	if json.Unmarshal(b, &d) != nil || d.Mtime == nil || s.indexStamp.mod.IsZero() ||
		d.IndexMod != s.indexStamp.mod.UnixNano() || d.IndexSize != s.indexStamp.size {
		return
	}
	s.mtime = d.Mtime
}

func (s *Service) saveMtimes() {
	if s.indexStamp.mod.IsZero() {
		return
	}
	b, err := json.Marshal(mtimesDisk{s.indexStamp.mod.UnixNano(), s.indexStamp.size, s.mtime})
	if err != nil {
		return
	}
	p := filepath.Join(s.dir, mtimesFile)
	tmp := p + ".tmp"
	if os.WriteFile(tmp, b, 0o644) != nil || os.Rename(tmp, p) != nil {
		_ = os.Remove(tmp)
	}
}

// reloadIndex reads index.json again when another process wrote it since
// Go did: Node's rollbackToSnapshot (and the Electron IPC's snapshotFile)
// still run on Node's own SnapshotService and write the index there, where
// Node's next createSnapshot would diff against it. A rollback also clears
// the mtime cache; so does the reload.
func (s *Service) reloadIndex() {
	st := stampOf(s.indexPath)
	if st == s.indexStamp {
		return
	}
	s.indexStamp = st
	b, err := os.ReadFile(s.indexPath)
	if err != nil {
		return
	}
	v, err := jsonx.Parse(b)
	if err != nil {
		return
	}
	s.current, _ = jsonx.AsObject(v)
	s.mtime = map[string]int64{}
}

// readHistory is listSnapshots: history.json parsed, nil when it is
// missing or unparsable (Node's []).
func (s *Service) readHistory() any {
	b, err := os.ReadFile(s.history)
	if err != nil {
		return nil
	}
	v, err := jsonx.Parse(b)
	if err != nil {
		return nil
	}
	return v
}

// latestID is getLatestSnapshotId: history[history.length-1].id (null for
// an empty or unreadable history).
func (s *Service) latestID() (any, error) {
	h, ok := s.readHistory().([]any)
	if !ok || len(h) == 0 {
		return nil, nil
	}
	switch last := h[len(h)-1].(type) {
	case *jsonx.Object:
		return last.Val("id"), nil
	case nil:
		return nil, errors.New("Cannot read properties of null (reading 'id')")
	default:
		return nil, nil
	}
}

func (s *Service) appendHistory(meta *jsonx.Object) error {
	var history []any
	if b, err := os.ReadFile(s.history); err == nil {
		if v, err := jsonx.Parse(b); err == nil {
			h, ok := v.([]any)
			if !ok {
				return errors.New("history.push is not a function")
			}
			history = h
		}
	}
	history = append(history, meta)
	return s.writeHistory(history)
}

// writeHistory replaces history.json whole: a history cut short by a quit
// in the middle of a write reads as none, and the next snapshot would start
// a new one without every snapshot before it.
func (s *Service) writeHistory(history []any) error {
	b := jsonx.MarshalIndent(history, "  ")
	tmp := s.history + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.history); err != nil {
		// Windows: someone has it open.
		_ = os.Remove(tmp)
		return os.WriteFile(s.history, b, 0o644)
	}
	return nil
}

func (s *Service) objectPath(hash string) string {
	return filepath.Join(s.objects, hash[:2], hash[2:])
}

func (s *Service) storeFile(abs string) (string, error) {
	content, err := os.ReadFile(abs)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(content)
	hash := hex.EncodeToString(sum[:])
	p := s.objectPath(hash)
	if _, err := os.Stat(p); err == nil {
		return hash, nil
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(content); err != nil {
		return "", err
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	return hash, os.WriteFile(p, buf.Bytes(), 0o644)
}

func (s *Service) shouldIgnore(rel string) bool {
	for _, re := range defaultIgnore {
		if re.MatchString(rel) {
			return true
		}
	}
	if len(s.configGlobs) == 0 {
		return false
	}
	slashed := filepath.ToSlash(rel)
	for _, re := range s.configGlobs {
		if re.MatchString(slashed) {
			return true
		}
	}
	return false
}

func (s *Service) loadConfigGlobs() {
	s.configGlobs = nil
	b, err := os.ReadFile(s.config)
	if err != nil {
		return
	}
	v, err := jsonx.Parse(b)
	if err != nil {
		return
	}
	if o, ok := jsonx.AsObject(v); ok {
		s.configGlobs = CompileIgnoreGlobs(o.Val("ignorePatterns"))
	}
}

type scanned struct {
	full, rel string
	entry     fs.DirEntry
	size      int64
	mtime     int64
}

// scan is scanWorkspace: nil when the workspace has more than
// MaxSnapshotFiles files. mtimes is the cache for the index it returns
// (the files in it only), for the caller to keep once that index is saved.
func (s *Service) scan() (index *jsonx.Object, mtimes map[string]int64) {
	s.loadConfigGlobs()
	start := time.Now()
	var files []scanned
	count := 0
	tooLarge := false
	var collect func(dir string)
	collect = func(dir string) {
		if tooLarge {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		var dirs []string
		var here []scanned
		for _, e := range entries {
			full := filepath.Join(dir, e.Name())
			rel, err := filepath.Rel(s.root, full)
			if err != nil || s.shouldIgnore(rel) {
				continue
			}
			switch {
			case e.IsDir():
				dirs = append(dirs, full)
			case e.Type().IsRegular():
				here = append(here, scanned{full: full, rel: rel, entry: e})
			}
		}
		count += len(here)
		if count > MaxSnapshotFiles {
			tooLarge = true
			return
		}
		for _, f := range here {
			st, err := f.entry.Info()
			if err != nil {
				continue
			}
			f.size, f.mtime = st.Size(), st.ModTime().UnixNano()
			files = append(files, f)
		}
		for _, d := range dirs {
			collect(d)
		}
	}
	collect(s.root)
	collectDur := time.Since(start)
	if tooLarge {
		log.Printf("[Snapshot] %s: over %d files, snapshot skipped (%dms)", s.root, MaxSnapshotFiles, collectDur.Milliseconds())
		return nil, nil
	}
	hashStart := time.Now()
	prev := s.current
	if prev == nil {
		prev = jsonx.NewObject()
	}
	index = jsonx.NewObject()
	mtimes = make(map[string]int64, len(files))
	hashed, reused, skippedLarge := 0, 0, 0
	for _, f := range files {
		if f.size > maxFileSize {
			skippedLarge++
			continue
		}
		cached, ok := s.mtime[f.rel]
		if old, _ := prev.Val(f.rel).(string); ok && cached == f.mtime && old != "" {
			index.Set(f.rel, old)
			mtimes[f.rel] = cached
			reused++
			continue
		}
		content, err := os.ReadFile(f.full)
		if err != nil {
			continue
		}
		sum := sha256.Sum256(content)
		index.Set(f.rel, hex.EncodeToString(sum[:]))
		mtimes[f.rel] = f.mtime
		hashed++
	}
	log.Printf("[Snapshot] Scanned workspace in %dms (collect: %dms, hash: %dms) [hashed: %d, reused: %d, skipped-large: %d]",
		time.Since(start).Milliseconds(), collectDur.Milliseconds(), time.Since(hashStart).Milliseconds(), hashed, reused, skippedLarge)
	return index, mtimes
}

// diff is calculateDiff.
func diff(from, to *jsonx.Object) (added, modified, deleted []string) {
	for _, k := range to.Keys() {
		old, ok := from.Get(k)
		switch {
		case !ok:
			added = append(added, k)
		case old != to.Val(k):
			modified = append(modified, k)
		}
	}
	for _, k := range from.Keys() {
		if !to.Has(k) {
			deleted = append(deleted, k)
		}
	}
	return
}

// CompileIgnoreGlobs is snapshotIgnore.ts's compileIgnoreGlobs: nil for
// anything but an array; a glob whose regexp does not compile drops them
// all (Node's `new RegExp` throws inside the caller's try).
func CompileIgnoreGlobs(patterns any) []*regexp.Regexp {
	arr, ok := patterns.([]any)
	if !ok {
		return nil
	}
	var out []*regexp.Regexp
	for _, p := range arr {
		src, ok := compileIgnoreGlob(p)
		if !ok {
			continue
		}
		re, err := regexp.Compile(src)
		if err != nil {
			return nil
		}
		out = append(out, re)
	}
	return out
}

var (
	reBackslash   = lazyre.New(`\\`)
	reTrailSlash  = lazyre.New(`/+$`)
	reTrailGlob   = lazyre.New(`/\*\*$`)
	reLeadSlash   = lazyre.New(`^/+`)
	reMetaEscaped = lazyre.New(`[.+^${}()|\\]`)
)

// compileIgnoreGlob is snapshotIgnore.ts's compileIgnoreGlob, as regexp
// source; false where Node returns null.
func compileIgnoreGlob(raw any) (string, bool) {
	pattern, ok := raw.(string)
	if !ok {
		return "", false
	}
	pattern = jsonx.TrimJS(pattern)
	if pattern == "" || strings.HasPrefix(pattern, "#") || strings.HasPrefix(pattern, "!") {
		return "", false
	}
	pattern = reTrailSlash.ReplaceAllString(reBackslash.ReplaceAllString(pattern, "/"), "")
	if pattern == "" {
		return "", false
	}
	anchored := strings.Contains(pattern, "/")
	pattern = reTrailGlob.ReplaceAllString(pattern, "")
	pattern = reLeadSlash.ReplaceAllString(pattern, "")
	if pattern == "" || pattern == "**" {
		return "^", true
	}
	// JS indexes UTF-16 code units; walk runes (the specials are ASCII, so
	// a run of non-ASCII text comes out the same).
	p := []rune(pattern)
	var re strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch c {
		case '*':
			if i+1 < len(p) && p[i+1] == '*' {
				atStart := i == 0 || p[i-1] == '/'
				atEnd := i+2 == len(p) || (i+2 < len(p) && p[i+2] == '/')
				if atStart && atEnd {
					if i+2 < len(p) && p[i+2] == '/' {
						re.WriteString("(?:.*/)?")
						i += 2
					} else {
						re.WriteString(".*")
						i++
					}
					continue
				}
				i++
			}
			re.WriteString("[^/]*")
		case '?':
			re.WriteString("[^/]")
		case '[':
			end := -1
			for j := i + 2; j < len(p); j++ {
				if p[j] == ']' {
					end = j
					break
				}
			}
			if end < 0 {
				re.WriteString(`\[`)
			} else {
				cls := strings.ReplaceAll(string(p[i+1:end]), `\`, `\\`)
				if strings.HasPrefix(cls, "!") {
					cls = "^" + cls[1:]
				}
				re.WriteString("[" + cls + "]")
				i = end
			}
		default:
			re.WriteString(reMetaEscaped.ReplaceAllString(string(c), `\$0`))
		}
	}
	prefix := "(?:^|/)"
	if anchored {
		prefix = "^"
	}
	return prefix + re.String() + "(?:/|$)", true
}
