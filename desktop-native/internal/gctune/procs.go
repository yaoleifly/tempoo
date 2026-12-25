package gctune

import (
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
)

// MaxProcs is how many cores the process's Go code uses at once, unless
// GOMAXPROCS says otherwise. The runtime takes every core by
// default, and each it takes keeps its own spans of every size, sync.Pool
// contents and collector worker: on an 18-core Mac 35 MB, for a window that
// draws on one core and reads the server's events on another.
const MaxProcs = 4

var procs struct {
	mu     sync.Mutex
	all    int // what the runtime started with; 0 while it is left alone
	users  int // Wide calls not done yet
	wide   bool
	last   time.Time // when the latest of them was done
	linger *time.Timer
}

// wideLinger keeps the cores for the next piece of the same work, the next
// frame of a shared screen: a change stops the world.
const wideLinger = 2 * time.Second

// LimitProcs has the process keep to MaxProcs cores but for Wide.
func LimitProcs() {
	if strings.TrimSpace(os.Getenv("GOMAXPROCS")) != "" {
		return
	}
	procs.mu.Lock()
	defer procs.mu.Unlock()
	if n := runtime.GOMAXPROCS(0); n > MaxProcs && procs.all == 0 && !procs.wide {
		procs.all = n
		if procs.users > 0 {
			procs.wide = true
			return
		}
		runtime.GOMAXPROCS(MaxProcs)
	}
}

// Wide gives the caller every core until done is called: for the work that
// splits over GOMAXPROCS goroutines (a shared screen's pictures, windows
// drawn without a GPU).
func Wide() (done func()) {
	procs.mu.Lock()
	defer procs.mu.Unlock()
	procs.users++
	if procs.all != 0 && !procs.wide {
		procs.wide = true
		runtime.GOMAXPROCS(procs.all)
	}
	return sync.OnceFunc(func() {
		procs.mu.Lock()
		defer procs.mu.Unlock()
		procs.users--
		procs.last = time.Now()
		if procs.users == 0 && procs.wide && procs.linger == nil {
			procs.linger = time.AfterFunc(wideLinger, narrow)
		}
	})
}

// narrow goes back to MaxProcs wideLinger after the last of the work.
func narrow() {
	procs.mu.Lock()
	defer procs.mu.Unlock()
	procs.linger = nil
	if !procs.wide || procs.users > 0 {
		return
	}
	if left := wideLinger - time.Since(procs.last); left > 0 {
		procs.linger = time.AfterFunc(left, narrow)
		return
	}
	procs.wide = false
	runtime.GOMAXPROCS(MaxProcs)
}
