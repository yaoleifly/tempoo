package herdrtranscript

// Folder listings kept while the folder is unchanged. Finding a pane's
// transcript walks every Codex day folder (sessions/Y/M/D, ~18k rollouts
// on a long-used computer) or every pi session folder, and the hub did it
// for each idle agent on each read, every 2 s: most of the server's CPU
// went to opening and reading the same folders again. A folder's mtime
// moves whenever a name is added to it, removed or renamed in it, so a
// listing taken when the mtime was what it is now still holds, and the
// walk costs a stat per folder. A folder changed in the last moments is
// listed again each time (an mtime that ticks coarsely, as on Linux, can
// hide a second change in the same tick).

import (
	"errors"
	"os"
	"strings"
	"sync"
	"time"
)

// dirRacy is how long after its last change a folder is read again every
// time rather than kept.
const dirRacy = 2 * time.Second

// dirListingMax bounds the folders kept; past it the cache starts over.
const dirListingMax = 8192

// dirQuiet is how long a folder has gone unchanged before a walk may take
// its kept listing without a look (quietListing), and dirRecheck how often it
// is looked at even so. A computer that has run Codex for half a year holds
// 150 day folders, and each idle Codex pane had every one of them stat'ed on
// every read, twice.
const (
	dirQuiet   = 48 * time.Hour
	dirRecheck = 30 * time.Second
)

// dirMemoMax bounds the matches kept per folder.
const dirMemoMax = 512

type dirListing struct {
	mod   time.Time
	size  int64
	names []string // sorted, as os.ReadDir; shared, never written

	// seen is when the folder was last found unchanged (under dirCache.mu).
	seen time.Time

	mu   sync.Mutex
	memo map[string][]string
}

var dirCache = struct {
	mu sync.Mutex
	m  map[string]*dirListing
}{m: map[string]*dirListing{}}

// listing is dir's listing: the kept one while dir is unchanged, else a
// new read. nil when dir is not a folder or can't be read.
func listing(dir string) *dirListing {
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		return nil
	}
	mod, size := fi.ModTime(), fi.Size()
	dirCache.mu.Lock()
	l := dirCache.m[dir]
	kept := l != nil && l.mod.Equal(mod) && l.size == size
	if kept {
		l.seen = time.Now()
	}
	dirCache.mu.Unlock()
	if kept {
		return l
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	l = &dirListing{mod: mod, size: size, names: names, seen: time.Now()}
	if age := time.Since(mod); age > dirRacy {
		dirCache.mu.Lock()
		if len(dirCache.m) >= dirListingMax {
			dirCache.m = map[string]*dirListing{}
		}
		dirCache.m[dir] = l
		dirCache.mu.Unlock()
	}
	return l
}

// quietListing is dir's listing for a folder nothing is expected to be
// written to any more, such as a past day's: while it has been quiet for
// dirQuiet, the kept listing stands for dirRecheck without a stat (up to
// half as long again, by the folder, so they don't all fall due at once).
func quietListing(dir string) *dirListing {
	now := time.Now()
	dirCache.mu.Lock()
	l := dirCache.m[dir]
	still := false
	if l != nil && now.Sub(l.mod) > dirQuiet {
		spread := time.Duration(l.mod.UnixNano()&0x7fffffffffffffff) % (dirRecheck / 2)
		since := now.Sub(l.seen)
		still = since >= 0 && since < dirRecheck+spread
	}
	dirCache.mu.Unlock()
	if still {
		return l
	}
	return listing(dir)
}

// newestDir is the index of the last name in names that is a number: the
// newest of a year's, month's or day's folders, the one still written to.
// -1 for none.
func newestDir(names []string) int {
	for i := len(names) - 1; i >= 0; i-- {
		if n := names[i]; n != "" && strings.Trim(n, "0123456789") == "" {
			return i
		}
	}
	return -1
}

// readDirNames is the names os.ReadDir(dir) gives, in its order; nil when
// it fails. The slice is shared: never write to it.
func readDirNames(dir string) []string {
	return listing(dir).all()
}

// all is the listing's names; nil for no listing.
func (l *dirListing) all() []string {
	if l != nil {
		return l.names
	}
	return nil
}

// dirMatches is the names in dir, in order, that match says yes to; key
// names match (the same key, the same answers). nil when dir can't be
// read. The slice is shared: never write to it.
func dirMatches(dir, key string, match func(name string) bool) []string {
	return listing(dir).matches(key, match)
}

func (l *dirListing) matches(key string, match func(name string) bool) []string {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	got, ok := l.memo[key]
	l.mu.Unlock()
	if ok {
		return got
	}
	var out []string
	for _, n := range l.names {
		if match(n) {
			out = append(out, n)
		}
	}
	l.mu.Lock()
	if l.memo == nil || len(l.memo) >= dirMemoMax {
		l.memo = map[string][]string{}
	}
	l.memo[key] = out
	l.mu.Unlock()
	return out
}

// foundFiles is where sessions' files were found, by session.
type foundFiles struct {
	mu sync.Mutex
	m  map[string]string
}

// piFound is FindPiTranscript's: home and session id to the file.
var piFound foundFiles

func (f *foundFiles) get(k string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.m[k]
	return p, ok
}

func (f *foundFiles) put(k, p string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.m == nil || len(f.m) >= dirListingMax {
		f.m = map[string]string{}
	}
	f.m[k] = p
}

func (f *foundFiles) drop(k string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.m, k)
}

// DirNames is the names in dir, sorted, from the listing kept while dir is
// unchanged. They are shared: never write to them.
func DirNames(dir string) ([]string, error) {
	if l := listing(dir); l != nil {
		return l.names, nil
	}
	if _, err := os.Stat(dir); err != nil {
		return nil, err
	}
	return nil, errors.New("not a folder that can be read")
}
