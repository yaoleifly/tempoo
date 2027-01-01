package sysinfo

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// GPUInfo describes one local GPU available for scheduling (e.g. CUDA_VISIBLE_DEVICES).
type GPUInfo struct {
	Index   int    `json:"index"`
	Name    string `json:"name"`
	MemMB   int    `json:"memMb,omitempty"`
	FreeMB  int    `json:"freeMb,omitempty"`
	Backend string `json:"backend"` // "cuda" | "rocm" | "metal"
}

const gpuKeep = 60 * time.Second

// GPUs returns cached local GPUs (refreshed at most once a minute).
func (p *Probe) GPUs() []GPUInfo {
	if p == nil {
		return nil
	}
	now := p.now()
	p.mu.Lock()
	if p.haveGPUs && now.Sub(p.gpuAt) < gpuKeep {
		out := append([]GPUInfo(nil), p.gpus...)
		p.mu.Unlock()
		return out
	}
	p.mu.Unlock()

	detect := p.DetectGPUs
	if detect == nil {
		detect = detectLocalGPUs
	}
	gpus := detect()
	p.mu.Lock()
	p.gpuAt, p.gpus, p.haveGPUs = p.now(), gpus, true
	p.mu.Unlock()
	return append([]GPUInfo(nil), gpus...)
}

func detectLocalGPUs() []GPUInfo {
	if gpus := probeNvidiaSMI(); len(gpus) > 0 {
		return gpus
	}
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		if g := probeAppleGPU(); g != nil {
			return []GPUInfo{*g}
		}
	}
	return nil
}

func probeNvidiaSMI() []GPUInfo {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nvidia-smi", "--query-gpu=index,name,memory.total,memory.free", "--format=csv,noheader,nounits")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return parseNvidiaSMI(string(out))
}

// parseNvidiaSMI parses CSV rows from `nvidia-smi --query-gpu=index,name,memory.total,memory.free --format=csv,noheader,nounits`.
func parseNvidiaSMI(raw string) []GPUInfo {
	var gpus []GPUInfo
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 2 {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		if err != nil || idx < 0 {
			continue
		}
		name := strings.TrimSpace(parts[1])
		if name == "" {
			continue
		}
		g := GPUInfo{Index: idx, Name: name, Backend: "cuda"}
		if len(parts) >= 3 {
			if n, err := strconv.Atoi(strings.TrimSpace(parts[2])); err == nil && n > 0 {
				g.MemMB = n
			}
		}
		if len(parts) >= 4 {
			if n, err := strconv.Atoi(strings.TrimSpace(parts[3])); err == nil && n >= 0 {
				g.FreeMB = n
			}
		}
		gpus = append(gpus, g)
	}
	return gpus
}

func probeAppleGPU() *GPUInfo {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sysctl", "-n", "machdep.cpu.brand_string")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	brand := strings.TrimSpace(string(out))
	if brand == "" {
		brand = "Apple Silicon GPU"
	}
	return &GPUInfo{Index: 0, Name: brand, Backend: "metal"}
}
