//go:build linux

package app

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

func sysStatsSupported() bool { return true }

var linuxCPUMu sync.Mutex
var linuxPrevTotal, linuxPrevIdle uint64

func readLocalSysStats() sysStatsSample {
	var out sysStatsSample
	out.At = time.Now()

	// Disk usage via statfs.
	var st syscall.Statfs_t
	if syscall.Statfs("/", &st) == nil && st.Blocks > 0 {
		bsize := float64(st.Bsize)
		total := float64(st.Blocks) * bsize
		avail := float64(st.Bavail) * bsize
		const gi = 1024 * 1024 * 1024
		out.DiskTotalGB = total / gi
		out.DiskUsedGB = max(0, total-avail) / gi
	}

	// Memory via /proc/meminfo.
	if raw, err := os.ReadFile("/proc/meminfo"); err == nil {
		var totalKB, availKB float64
		for _, ln := range strings.Split(string(raw), "\n") {
			f := strings.Fields(ln)
			if len(f) < 2 {
				continue
			}
			v, err := strconv.ParseFloat(f[1], 64)
			if err != nil {
				continue
			}
			switch f[0] {
			case "MemTotal:":
				totalKB = v
			case "MemAvailable:":
				availKB = v
			}
		}
		if totalKB > 0 {
			out.MemTotalGB = totalKB / (1024 * 1024)
			out.MemUsedGB = max(0, totalKB-availKB) / (1024 * 1024)
		}
	}

	// CPU delta via /proc/stat.
	if raw, err := os.ReadFile("/proc/stat"); err == nil {
		for _, ln := range strings.Split(string(raw), "\n") {
			if !strings.HasPrefix(ln, "cpu ") {
				continue
			}
			f := strings.Fields(ln)
			var total, idle uint64
			for i := 1; i < len(f); i++ {
				v, _ := strconv.ParseUint(f[i], 10, 64)
				total += v
				if i == 4 || i == 5 {
					idle += v
				}
			}
			linuxCPUMu.Lock()
			if linuxPrevTotal > 0 && total > linuxPrevTotal {
				dt := float64(total - linuxPrevTotal)
				di := float64(idle - linuxPrevIdle)
				out.CPUPct = min(100, max(0, (dt-di)*100/dt))
			}
			linuxPrevTotal, linuxPrevIdle = total, idle
			linuxCPUMu.Unlock()
			break
		}
	}

	out.OK = out.MemTotalGB > 0 || out.DiskTotalGB > 0
	return out
}
