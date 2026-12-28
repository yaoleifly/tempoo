package snapshots

import (
	"bytes"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Retention. Every snapshot keeps a full index of the workspace, so the
// folder grew without end (21 GB, 5 GB a week; Discord: kenton). Now, at
// most once a day per workspace (kept in the file "pruned", so a restart
// does not start over: postmortem/607), after a snapshot is taken: snapshots
// older than retentionDays go, then the oldest go while the folder is over
// maxSizeMB, and the objects no snapshot (nor the current index) still
// uses are deleted. The newest snapshot always stays. config.json's
// "retentionDays" and "maxSizeMB" change the limits; 0 turns one off.
const (
	defaultRetentionDays = 30
	defaultMaxSizeMB     = 5 * 1024
)

var (
	pruneEvery = 24 * time.Hour
	// An object written this recently may belong to a snapshot being taken.
	pruneObjectGrace = time.Hour
)

type pruneState struct {
	running atomic.Bool
	last    atomic.Int64 // unix nanos of the last prune started
}

// prunedFile's modification time is when the last prune started.
func (s *Service) prunedFile() string { return filepath.Join(s.dir, "pruned") }

// pruneDue: a day has passed since the last prune, of this run or of one
// before it.
func (s *Service) pruneDue(now time.Time) bool {
	last := s.prune.last.Load()
	if last == 0 {
		if st, err := os.Stat(s.prunedFile()); err == nil && !st.ModTime().After(now) {
			last = st.ModTime().UnixNano()
			s.prune.last.Store(last)
		}
	}
	return now.Sub(time.Unix(0, last)) >= pruneEvery
}

// maybePrune starts a prune in the background when one is due.
func (s *Service) maybePrune() {
	if !s.pruneDue(time.Now()) {
		return
	}
	if !s.prune.running.CompareAndSwap(false, true) {
		return
	}
	s.prune.last.Store(time.Now().UnixNano())
	// Noted here, not when it ends: the workspace may be gone by then.
	_ = os.WriteFile(s.prunedFile(), nil, 0o644)
	go func() {
		defer s.prune.running.Store(false)
		if n, freed, err := s.Prune(time.Now()); err != nil {
			log.Printf("[Snapshot] %s: prune failed: %v", s.root, err)
		} else if n > 0 {
			log.Printf("[Snapshot] %s: pruned %d snapshots, freed %d MB", s.root, n, freed>>20)
		}
	}()
}

func (s *Service) retention() (days, maxMB float64) {
	days, maxMB = defaultRetentionDays, defaultMaxSizeMB
	b, err := os.ReadFile(s.config)
	if err != nil {
		return
	}
	v, err := jsonx.Parse(b)
	if err != nil {
		return
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	if n, ok := o.Val("retentionDays").(float64); ok && n >= 0 {
		days = n
	}
	if n, ok := o.Val("maxSizeMB").(float64); ok && n >= 0 {
		maxMB = n
	}
	return
}

type histEntry struct {
	v  any
	id string
	at time.Time
}

func (s *Service) historyEntries() []histEntry {
	h, _ := s.readHistory().([]any)
	out := make([]histEntry, 0, len(h))
	for _, e := range h {
		he := histEntry{v: e}
		if o, ok := e.(*jsonx.Object); ok {
			he.id, _ = o.Val("id").(string)
			if ts, ok := o.Val("timestamp").(string); ok {
				he.at, _ = time.Parse(time.RFC3339Nano, ts)
			}
		}
		out = append(out, he)
	}
	return out
}

func (s *Service) manifestPath(id string) string { return filepath.Join(s.snaps, id+".json") }

// hashReader reads the object hashes that snapshots (or index.json) refer
// to, one file after another in the same buffer: a workspace of ten thousand
// files has a manifest of over a megabyte, a thousand times over.
type hashReader struct{ buf []byte }

// each calls f with every hash in the file p, in quotes as JSON has them;
// f must not keep the slice.
func (r *hashReader) each(p string, f func(hash []byte)) {
	file, err := os.Open(p)
	if err != nil {
		return
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil {
		return
	}
	if n := int(st.Size()); n > cap(r.buf) {
		r.buf = make([]byte, n+n/8)
	}
	b := r.buf[:st.Size()]
	n, err := io.ReadFull(file, b)
	if err != nil && err != io.ErrUnexpectedEOF {
		return
	}
	eachHash(b[:n], f)
}

// eachHash finds "[0-9a-f]{64}" with its quotes, from the left and without
// overlaps, as a regular expression would.
func eachHash(b []byte, f func(hash []byte)) {
	const size = 64
	for {
		i := bytes.IndexByte(b, '"')
		if i < 0 || len(b) < i+size+2 {
			return
		}
		b = b[i+1:]
		if b[size] != '"' || !isHex(b[:size]) {
			continue
		}
		f(b[:size])
		b = b[size+1:]
	}
}

func isHex(b []byte) bool {
	for _, c := range b {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// refCount counts who uses each object.
type refCount map[string]*int

func (r refCount) add(hash []byte, d int) int {
	p := r[string(hash)]
	if p == nil {
		p = new(int)
		r[string(hash)] = p
	}
	*p += d
	return *p
}

func (r refCount) used(hash string) bool {
	p := r[hash]
	return p != nil && *p > 0
}

func fileSize(p string) int64 {
	st, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return st.Size()
}

type objInfo struct {
	size int64
	mod  time.Time
}

func (s *Service) objectsOnDisk() map[string]objInfo {
	out := map[string]objInfo{}
	dirs, _ := os.ReadDir(s.objects)
	for _, d := range dirs {
		if !d.IsDir() || len(d.Name()) != 2 {
			continue
		}
		files, _ := os.ReadDir(filepath.Join(s.objects, d.Name()))
		for _, f := range files {
			if info, err := f.Info(); err == nil && info.Mode().IsRegular() {
				out[d.Name()+f.Name()] = objInfo{info.Size(), info.ModTime()}
			}
		}
	}
	return out
}

// Prune applies the retention limits; it returns the snapshots deleted and
// the bytes freed.
func (s *Service) Prune(now time.Time) (int, int64, error) {
	if _, err := os.Stat(s.snaps); err != nil {
		return 0, 0, nil
	}
	days, maxMB := s.retention()
	hist := s.historyEntries()
	if len(hist) == 0 {
		return 0, 0, nil
	}
	maxBytes := int64(maxMB * (1 << 20))

	// By age; the newest always stays.
	first := 0
	if days > 0 {
		cut := now.Add(-time.Duration(days * float64(24*time.Hour)))
		for first < len(hist)-1 && !hist[first].at.IsZero() && hist[first].at.Before(cut) {
			first++
		}
	}
	objs := s.objectsOnDisk()
	var manifests int64
	sizes := make([]int64, len(hist))
	for i, h := range hist {
		if h.id != "" {
			sizes[i] = fileSize(s.manifestPath(h.id))
			manifests += sizes[i]
		}
	}
	var objBytes int64
	for _, o := range objs {
		objBytes += o.size
	}
	if first == 0 && (maxBytes == 0 || manifests+objBytes <= maxBytes) {
		return 0, 0, nil
	}

	// What the kept snapshots and the current index use.
	refs := refCount{}
	var files hashReader
	add := func(p string) {
		files.each(p, func(h []byte) { refs.add(h, 1) })
	}
	add(s.indexPath)
	for _, h := range hist[first:] {
		if h.id != "" {
			add(s.manifestPath(h.id))
		}
	}
	var total int64
	for i := first; i < len(hist); i++ {
		total += sizes[i]
	}
	for h := range refs {
		total += objs[h].size
	}
	// By size: the oldest go first.
	for maxBytes > 0 && total > maxBytes && first < len(hist)-1 {
		h := hist[first]
		if h.id != "" {
			files.each(s.manifestPath(h.id), func(x []byte) {
				if refs.add(x, -1) == 0 {
					total -= objs[string(x)].size
				}
			})
		}
		total -= sizes[first]
		first++
	}
	if first == 0 && manifests+objBytes <= total {
		return 0, 0, nil
	}

	// Delete, one at a time with snapshot creation and rollback.
	s.op.Lock()
	defer s.op.Unlock()
	cur := s.historyEntries()
	gone := map[string]bool{}
	for _, h := range hist[:first] {
		if h.id != "" {
			gone[h.id] = true
		}
	}
	known := map[string]bool{}
	for _, h := range hist {
		known[h.id] = true
	}
	var keep []any
	for _, h := range cur {
		if h.id != "" && gone[h.id] {
			continue
		}
		if h.id != "" && !known[h.id] {
			// Taken while this prune counted: it uses what it refers to.
			add(s.manifestPath(h.id))
		}
		keep = append(keep, h.v)
	}
	if s.current != nil {
		for _, k := range s.current.Keys() {
			if h, ok := s.current.Val(k).(string); ok {
				refs.add([]byte(h), 1)
			}
		}
	}
	add(s.indexPath)
	if keep == nil {
		keep = []any{}
	}
	if err := s.writeHistory(keep); err != nil {
		return 0, 0, err
	}
	var freed int64
	n := 0
	for id := range gone {
		p := s.manifestPath(id)
		sz := fileSize(p)
		if os.Remove(p) == nil {
			freed += sz
			n++
		}
	}
	for h, o := range objs {
		if refs.used(h) || now.Sub(o.mod) < pruneObjectGrace {
			continue
		}
		if os.Remove(s.objectPath(h)) == nil {
			freed += o.size
		}
	}
	return n, freed, nil
}
