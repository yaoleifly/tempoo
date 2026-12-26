package snapshots

import (
	"log"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Retention. Every snapshot keeps a full index of the workspace, so the
// folder grew without end (21 GB, 5 GB a week; Discord: kenton). Now, at
// most once a day per workspace, after a snapshot is taken: snapshots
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
	hashRE           = lazyre.New(`"([0-9a-f]{64})"`)
)

type pruneState struct {
	running atomic.Bool
	last    atomic.Int64 // unix nanos of the last prune started
}

// maybePrune starts a prune in the background when one is due.
func (s *Service) maybePrune() {
	if time.Since(time.Unix(0, s.prune.last.Load())) < pruneEvery {
		return
	}
	if !s.prune.running.CompareAndSwap(false, true) {
		return
	}
	s.prune.last.Store(time.Now().UnixNano())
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

// manifestHashes: the object hashes a snapshot (or index.json) refers to.
func manifestHashes(p string) []string {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	m := hashRE.FindAllSubmatch(b, -1)
	out := make([]string, len(m))
	for i, x := range m {
		out[i] = string(x[1])
	}
	return out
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
	refs := map[string]int{}
	add := func(p string, d int) {
		for _, h := range manifestHashes(p) {
			refs[h] += d
		}
	}
	add(s.indexPath, 1)
	for _, h := range hist[first:] {
		if h.id != "" {
			add(s.manifestPath(h.id), 1)
		}
	}
	var total int64
	for i := first; i < len(hist); i++ {
		total += sizes[i]
	}
	for h, n := range refs {
		if n > 0 {
			total += objs[h].size
		}
	}
	// By size: the oldest go first.
	for maxBytes > 0 && total > maxBytes && first < len(hist)-1 {
		h := hist[first]
		if h.id != "" {
			for _, x := range manifestHashes(s.manifestPath(h.id)) {
				if refs[x]--; refs[x] == 0 {
					total -= objs[x].size
				}
			}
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
			add(s.manifestPath(h.id), 1)
		}
		keep = append(keep, h.v)
	}
	if s.current != nil {
		for _, k := range s.current.Keys() {
			if h, ok := s.current.Val(k).(string); ok {
				refs[h]++
			}
		}
	}
	add(s.indexPath, 1)
	if keep == nil {
		keep = []any{}
	}
	if err := os.WriteFile(s.history, jsonx.MarshalIndent(keep, "  "), 0o644); err != nil {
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
		if refs[h] > 0 || now.Sub(o.mod) < pruneObjectGrace {
			continue
		}
		if os.Remove(s.objectPath(h)) == nil {
			freed += o.size
		}
	}
	return n, freed, nil
}
