//go:build darwin

package app

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func sysStatsSupported() bool { return true }

func readLocalSysStats() sysStatsSample {
	var out sysStatsSample
	out.At = time.Now()

	// Disk usage for root volume via statfs (available blocks match Finder/df).
	var st syscall.Statfs_t
	if syscall.Statfs("/", &st) == nil && st.Blocks > 0 {
		bsize := float64(st.Bsize)
		total := float64(st.Blocks) * bsize
		avail := float64(st.Bavail) * bsize
		used := max(0, total-avail)
		const gi = 1000 * 1000 * 1000 // macOS reports decimal GB in Finder / System Settings
		out.DiskTotalGB = total / gi
		out.DiskUsedGB = used / gi
	}

	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()

	// Total RAM via sysctl hw.memsize.
	if raw, err := exec.CommandContext(ctx, "/usr/sbin/sysctl", "-n", "hw.memsize").Output(); err == nil {
		if bytes, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64); err == nil && bytes > 0 {
			out.MemTotalGB = float64(bytes) / (1024 * 1024 * 1024)
		}
	}

	// Active + wired + compressed memory via vm_stat (matches macOS Activity Monitor).
	if raw, err := exec.CommandContext(ctx, "/usr/bin/vm_stat").Output(); err == nil {
		pageSize := float64(syscall.Getpagesize())
		lines := strings.Split(string(raw), "\n")
		var active, wired, compressed float64
		for _, ln := range lines {
			if strings.Contains(ln, "page size of ") {
				if _, rest, ok := strings.Cut(ln, "page size of "); ok {
					if fields := strings.Fields(rest); len(fields) > 0 {
						if ps, err := strconv.ParseFloat(fields[0], 64); err == nil && ps > 0 {
							pageSize = ps
						}
					}
				}
				continue
			}
			k, v, ok := strings.Cut(ln, ":")
			if !ok {
				continue
			}
			n, err := strconv.ParseFloat(strings.TrimRight(strings.TrimSpace(v), "."), 64)
			if err != nil {
				continue
			}
			switch strings.TrimSpace(k) {
			case "Pages active":
				active = n
			case "Pages wired down":
				wired = n
			case "Pages occupied by compressor":
				compressed = n
			}
		}
		usedBytes := (active + wired + compressed) * pageSize
		if usedBytes > 0 {
			out.MemUsedGB = usedBytes / (1024 * 1024 * 1024)
			if out.MemTotalGB > 0 && out.MemUsedGB > out.MemTotalGB {
				out.MemUsedGB = out.MemTotalGB
			}
		}
	}

	// Real CPU utilisation across all cores via ps.
	if raw, err := exec.CommandContext(ctx, "/bin/ps", "-A", "-o", "%cpu").Output(); err == nil {
		var sum float64
		for i, ln := range strings.Split(string(raw), "\n") {
			if i == 0 {
				continue
			}
			if v, err := strconv.ParseFloat(strings.TrimSpace(ln), 64); err == nil && v >= 0 {
				sum += v
			}
		}
		cores := float64(max(1, runtime.NumCPU()))
		out.CPUPct = min(100, max(0, sum/cores))
	}

	out.OK = out.MemTotalGB > 0 || out.DiskTotalGB > 0
	return out
}
