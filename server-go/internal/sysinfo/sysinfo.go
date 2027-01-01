// Package sysinfo is electron/legion/sysinfo.ts: this computer as a Legion
// base, its size, load and toolchains (GET /api/herdr/sysinfo, asked by
// the other computers).
package sysinfo

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Info is SysInfo; the fields marshal in its order.
type Info struct {
	Label    string    `json:"label"`
	Cores    int       `json:"cores"`
	Load     float64   `json:"load"`
	MemUsed  uint64    `json:"memUsed"`
	MemTotal uint64    `json:"memTotal"`
	Tools    []string  `json:"tools"`
	GPUs     []GPUInfo `json:"gpus,omitempty"`
}

// Tools is TOOLS: the name sent and the binary looked for.
var Tools = [][2]string{
	{"go", "go"},
	{"node", "node"},
	{"xcode", "xcodebuild"},
	{"gradle", "gradle"},
	{"rust", "cargo"},
	{"python", "python3"},
}

// Machine is what the computer is: os.cpus().length, os.loadavg()[0],
// os.totalmem() and os.freemem(), and os.hostname().
type Machine struct {
	Cores    func() int
	Load1    func() float64
	TotalMem func() uint64
	FreeMem  func() uint64
	Hostname func() (string, error)
	GOOS     string
}

// Local is this computer.
func Local() Machine {
	return Machine{Cores: runtime.NumCPU, Load1: load1, TotalMem: totalMem, FreeMem: freeMem, Hostname: os.Hostname, GOOS: runtime.GOOS}
}

// Probe is toolchains(): the tools found on PATH, looked up again every
// ten minutes.
type Probe struct {
	// Has is has(bin); nil runs the shell's command -v (where on Windows).
	Has func(bin string) bool
	// DetectGPUs overrides local GPU discovery in tests.
	DetectGPUs func() []GPUInfo
	Now        func() time.Time

	mu       sync.Mutex
	at       time.Time
	tools    []string
	have     bool
	gpuAt    time.Time
	gpus     []GPUInfo
	haveGPUs bool
}

const keep = 10 * time.Minute

// Toolchains is toolchains().
func (p *Probe) Toolchains() []string {
	now := p.now()
	p.mu.Lock()
	if p.have && now.Sub(p.at) < keep {
		t := p.tools
		p.mu.Unlock()
		return t
	}
	p.mu.Unlock()
	has := p.Has
	if has == nil {
		has = onPath
	}
	found := make([]bool, len(Tools))
	var wg sync.WaitGroup
	for i, t := range Tools {
		wg.Add(1)
		go func() {
			defer wg.Done()
			found[i] = has(t[1])
		}()
	}
	wg.Wait()
	tools := []string{}
	for i, t := range Tools {
		if found[i] {
			tools = append(tools, t[0])
		}
	}
	p.mu.Lock()
	p.at, p.tools, p.have = p.now(), tools, true
	p.mu.Unlock()
	return tools
}

func (p *Probe) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// onPath is has(bin): `where bin` on Windows, else sh -lc "command -v bin",
// given four seconds.
func onPath(bin string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "where", bin)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-lc", "command -v "+bin)
	}
	hideWindow(cmd)
	return cmd.Run() == nil
}

// Get is sysInfo(label).
func Get(m Machine, p *Probe, label string) Info {
	cores := m.Cores()
	if cores <= 0 {
		cores = 1
	}
	total := m.TotalMem()
	if label == "" {
		h, _ := m.Hostname()
		label = strings.TrimSuffix(h, ".local")
	}
	// Windows reports no load average.
	load := 0.3
	if m.GOOS != "windows" {
		load = m.Load1() / float64(cores)
	}
	load = max(0, min(1, load))
	used := uint64(0)
	if free := m.FreeMem(); free < total {
		used = total - free
	}
	return Info{Label: label, Cores: cores, Load: load, MemUsed: used, MemTotal: total, Tools: p.Toolchains(), GPUs: p.GPUs()}
}
