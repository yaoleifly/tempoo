package gctune

import (
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
)

// MaxProcs is how many cores the server's Go code uses at once, unless
// GOMAXPROCS says otherwise. The runtime takes every core by default, and
// each it takes keeps its own spans of every size, sync.Pool contents and
// collector worker: on an 18-core Mac 15 MB of a 55 MB server, for work that
// is one request at a time and never keeps two cores busy.
const MaxProcs = 4

var procs struct {
	mu    sync.Mutex
	all   int // what the runtime started with; 0 while it is left alone
	users int // Wide calls not done yet
	wide  bool
}

// wideLinger keeps the cores for the next piece of the same work: a change
// stops the world.
const wideLinger = time.Second

func limitProcs() {
	if strings.TrimSpace(os.Getenv("GOMAXPROCS")) != "" {
		return
	}
	procs.mu.Lock()
	defer procs.mu.Unlock()
	if n := runtime.GOMAXPROCS(0); n > MaxProcs && procs.all == 0 {
		procs.all = n
		runtime.GOMAXPROCS(MaxProcs)
	}
}

// Wide gives the caller every core until done is called: for the few jobs
// that split their work over GOMAXPROCS goroutines (an embedding model).
func Wide() (done func()) {
	procs.mu.Lock()
	defer procs.mu.Unlock()
	if procs.all == 0 {
		return func() {}
	}
	procs.users++
	if !procs.wide {
		procs.wide = true
		runtime.GOMAXPROCS(procs.all)
	}
	return sync.OnceFunc(func() {
		procs.mu.Lock()
		procs.users--
		procs.mu.Unlock()
		time.AfterFunc(wideLinger, narrow)
	})
}

func narrow() {
	procs.mu.Lock()
	defer procs.mu.Unlock()
	if procs.wide && procs.users == 0 {
		procs.wide = false
		runtime.GOMAXPROCS(MaxProcs)
	}
}
