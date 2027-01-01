package app

// Real live host CPU / Memory / Disk telemetry for the Usage/Quota panel.
// Sampled lazily and asynchronously ONLY while the panel is open, never on a
// background timer when closed, and gracefully omitted when unsupported.

import (
	"fmt"
	"sync"
	"time"
)

const sysStatsInterval = 2500 * time.Millisecond

type sysStatsSample struct {
	OK          bool
	CPUPct      float64 // 0..100
	MemUsedGB   float64
	MemTotalGB  float64
	DiskUsedGB  float64
	DiskTotalGB float64
	At          time.Time
}

type sysStatsStore struct {
	mu     sync.Mutex
	sample sysStatsSample
	busy   bool
	lastAt time.Time
}

var localSysStats sysStatsStore

// sysStatsRead returns the latest cached real host stats and triggers an
// asynchronous refresh when stale.
func (a *App) sysStatsRead() sysStatsSample {
	if !sysStatsSupported() {
		return sysStatsSample{}
	}
	localSysStats.mu.Lock()
	cur := localSysStats.sample
	stale := !localSysStats.busy && (localSysStats.lastAt.IsZero() || time.Since(localSysStats.lastAt) >= sysStatsInterval)
	if stale {
		localSysStats.busy = true
		localSysStats.lastAt = time.Now()
	}
	localSysStats.mu.Unlock()
	if stale {
		go func() {
			s := readLocalSysStats()
			localSysStats.mu.Lock()
			localSysStats.busy = false
			if s.OK {
				localSysStats.sample = s
			}
			localSysStats.mu.Unlock()
			a.update(func() {})
		}()
	}
	return cur
}

func fmtGB(gb float64) string {
	if gb >= 100 {
		return fmt.Sprintf("%.0f GB", gb)
	}
	return fmt.Sprintf("%.1f GB", gb)
}
