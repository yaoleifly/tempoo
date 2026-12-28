package herdr

// The service's Claude config folders (index.ts claudeConfigDirs and
// claudeConfigDirsNow, over claudeDirsCache): ~/.claude, CLAUDE_CONFIG_DIR
// and the folders running Claude Codes were started with, looked up at most
// every half minute.

import (
	"context"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
)

// claudeDirsTTL is how long the running Claudes' folders are kept.
const claudeDirsTTL = 30_000

// ClaudeDirs is the half-minute cache of Claude's config folders.
type ClaudeDirs struct {
	// Home is os.homedir(); EnvDir is CLAUDE_CONFIG_DIR.
	Home, EnvDir string
	// Processes is claudeProcessConfigDirsAsync (nil: the real `ps -E`).
	Processes func(ctx context.Context) []string
	// Now is Date.now (nil: the clock); Spawn runs the background refresh
	// (nil: a goroutine).
	Now   func() float64
	Spawn func(func())

	mu     sync.Mutex
	cached bool
	at     float64
	dirs   []string
	// extra and gen: the running Claudes' folders dirs was made with, and
	// the person's further logins it knew (an account added counts at once).
	extra []string
	gen   uint64
}

// keep holds a list just made, with mu held.
func (c *ClaudeDirs) keep(extra []string, gen uint64) []string {
	c.cached, c.at, c.extra, c.gen, c.dirs = true, c.now(), extra, gen, c.with(extra)
	return c.dirs
}

// current takes in an account added or removed since, with mu held.
func (c *ClaudeDirs) current() {
	if gen := herdrtranscript.AccountDirsGen(); c.cached && gen != c.gen {
		c.gen, c.dirs = gen, c.with(c.extra)
	}
}

func (c *ClaudeDirs) now() float64 {
	if c.Now != nil {
		return c.Now()
	}
	return float64(time.Now().UnixMilli())
}

func (c *ClaudeDirs) processes(ctx context.Context) []string {
	if c.Processes != nil {
		return c.Processes(ctx)
	}
	return herdrtranscript.ClaudeProcessConfigDirs(ctx)
}

func (c *ClaudeDirs) with(extra []string) []string {
	return herdrtranscript.ClaudeConfigDirs(c.Home, extra, c.EnvDir)
}

// Dirs is claudeConfigDirs(): when the cache is stale, the running
// Claudes are looked up before answering.
func (c *ClaudeDirs) Dirs(ctx context.Context) []string {
	c.mu.Lock()
	c.current()
	fresh := c.cached && c.now()-c.at <= claudeDirsTTL
	dirs := c.dirs
	c.mu.Unlock()
	if fresh {
		return dirs
	}
	gen := herdrtranscript.AccountDirsGen()
	extra := c.processes(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.keep(extra, gen)
}

// DirsNow is claudeConfigDirsNow(): never waits on `ps`. Before anything is
// cached it answers the default folders; once stale, it answers what it
// has and refreshes in the background, one refresh at a time.
func (c *ClaudeDirs) DirsNow() []string {
	c.mu.Lock()
	c.current()
	switch {
	case !c.cached:
		c.keep(nil, herdrtranscript.AccountDirsGen())
	case c.now()-c.at > claudeDirsTTL:
		c.at = c.now()
	default:
		defer c.mu.Unlock()
		return c.dirs
	}
	dirs := c.dirs
	c.mu.Unlock()
	c.spawn(func() {
		gen := herdrtranscript.AccountDirsGen()
		extra := c.processes(context.Background())
		c.mu.Lock()
		c.keep(extra, gen)
		c.mu.Unlock()
	})
	return dirs
}

func (c *ClaudeDirs) spawn(f func()) {
	if c.Spawn != nil {
		c.Spawn(f)
		return
	}
	go f()
}
