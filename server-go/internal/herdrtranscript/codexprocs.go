package herdrtranscript

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/macproc"
)

// CodexScan is what ScanCodexProcesses reads: the OS, the commands it runs
// (pgrep, lsof, ps) and /proc.
type CodexScan struct {
	// GOOS is runtime.GOOS; only darwin and linux are scanned.
	GOOS string
	// Run is a command's stdout, kept on a non-zero exit (ps and lsof exit 1
	// when one PID is gone or has nothing to list, yet print the rest).
	Run func(name string, args ...string) string
	// Proc is "/proc".
	Proc string
	// Zone is ps' lstart zone, time.Local.
	Zone *time.Location
}

func (s CodexScan) withDefaults() CodexScan {
	if s.GOOS == "" {
		s.GOOS = runtime.GOOS
	}
	if s.Run == nil {
		s.Run = runCodexScanCommand
	}
	if s.Proc == "" {
		s.Proc = "/proc"
	}
	if s.Zone == nil {
		s.Zone = time.Local
	}
	return s
}

// runCodexScanCommand is codexProcessesAsync's run: 10s, 16 MiB of stdout,
// what was printed even when the command failed.
func runCodexScanCommand(name string, args ...string) string {
	if name == "lsof" {
		if text, ok := LsofOpenFiles(args); ok {
			return capText(text, 16*1024*1024)
		}
	}
	if name == "pgrep" {
		if text, ok := macproc.Grep(args); ok {
			return text
		}
	}
	if name == "ps" {
		if text, ok := psEachPid(args, func(a []string) string { return runCodexScanCommand(name, a...) }); ok {
			return capText(text, 16*1024*1024)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out capBuffer
	out.max = 16 * 1024 * 1024
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = &out
	_ = cmd.Run()
	return out.b.String()
}

// capText is text cut to max bytes, as a capBuffer of max keeps it.
func capText(text string, max int) string {
	if len(text) > max {
		return text[:max]
	}
	return text
}

type capBuffer struct {
	b   bytes.Buffer
	max int
}

func (c *capBuffer) Write(p []byte) (int, error) {
	if room := c.max - c.b.Len(); room > 0 {
		if len(p) > room {
			c.b.Write(p[:room])
		} else {
			c.b.Write(p)
		}
	}
	return len(p), nil
}

// ScanCodexProcesses is codexProcessesAsync: the Codex processes running in
// herdr panes, from their environment (`ps -E` on macOS, /proc on Linux),
// each with the rollout it has open, then those outside herdr with a rollout
// open (External). Elsewhere none are known. The homes the panes' use are
// noted (NoteCodexHomes).
func ScanCodexProcesses(s CodexScan) []CodexProcess {
	s = s.withDefaults()
	if s.GOOS != "darwin" && s.GOOS != "linux" {
		return nil
	}
	var pids []string
	for _, p := range strings.Split(s.Run("pgrep", "codex"), "\n") {
		if p != "" {
			pids = append(pids, p)
		}
	}
	if len(pids) == 0 {
		return nil
	}
	if s.GOOS == "darwin" {
		list := strings.Join(pids, ",")
		var lsof, ps string
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); lsof = s.Run("lsof", "-a", "-p", list, "-d", "0-999", "-Fpn") }()
		go func() { defer wg.Done(); ps = s.Run("ps", "-ww", "-E", "-o", "pid=,lstart=,command=", "-p", list) }()
		wg.Wait()
		procs := ParseCodexPs(ps, ParseLsofRollouts(lsof, nil), s.Zone)
		NoteCodexHomes(procs)
		return append(procs, ParseExternalCodexPs(ps, ParseLsofOpenRollouts(lsof), s.Zone)...)
	}
	boot, ok := linuxBootTime(s.Proc)
	if !ok {
		return nil
	}
	const tick = 100 // USER_HZ on every Linux that matters
	rollouts := map[string]string{}
	var out, external []CodexProcess
	for _, pid := range pids {
		dir := filepath.Join(s.Proc, pid)
		var open []string
		if fds, err := os.ReadDir(filepath.Join(dir, "fd")); err == nil {
			for _, fd := range fds {
				if target, err := os.Readlink(filepath.Join(dir, "fd", fd.Name())); err == nil && target != "" && isRollout(target) {
					setNewer(rollouts, pid, target, IsSideRollout)
					open = append(open, target)
				}
			}
		}
		envRaw, err1 := os.ReadFile(filepath.Join(dir, "environ"))
		cmdRaw, err2 := os.ReadFile(filepath.Join(dir, "cmdline"))
		stat, err3 := os.ReadFile(filepath.Join(dir, "stat"))
		if err1 != nil || err2 != nil || err3 != nil {
			continue // gone, or not ours
		}
		started := boot + jsNumberField(procStatFields(string(stat)), 19)/tick*1000
		var words []string
		for _, a := range strings.Split(string(cmdRaw), "\x00") {
			if a != "" {
				words = append(words, a)
			}
		}
		words = append(words, strings.Split(string(envRaw), "\x00")...)
		command := strings.Join(words, " ")
		p, found := ParseCodexCommand(command)
		if !found {
			p, found = ParseCodexDaemon(command)
		}
		if !isFinite(started) {
			continue
		}
		if !found {
			external = append(external, externalCodex(command, started, open)...)
			continue
		}
		p.Started = started
		p.Rollout = rollouts[pid]
		out = append(out, p)
	}
	NoteCodexHomes(out)
	return append(out, external...)
}

// procStatFields is /proc/PID/stat's fields after the command name, which
// may hold spaces and parentheses: stat.slice(stat.lastIndexOf(')') + 2).
func procStatFields(stat string) []string {
	i := strings.LastIndex(stat, ")")
	// JS slice(-1 + 2) is slice(1) when there is no ')'.
	from := i + 2
	if from > len(stat) {
		from = len(stat)
	}
	return strings.Split(stat[from:], " ")
}

// jsNumberField is Number(fields[i]): NaN when missing or not a number, 0
// for an empty or blank one.
func jsNumberField(fields []string, i int) float64 {
	if i >= len(fields) {
		return nan
	}
	s := strings.TrimSpace(fields[i])
	if s == "" {
		return 0
	}
	f, err := strconv.ParseFloat(s, 64)
	// Go also reads inf, nan, hex and underscores; JS's Number reads hex
	// only (never in /proc), so all are NaN here.
	if err != nil || strings.ContainsAny(s, "_xXpPnN") {
		return nan
	}
	return f
}

var nan = func() float64 { var z float64; return z / z }()

func isFinite(f float64) bool { return f == f && f-f == 0 }

// linuxBootTime is /proc/stat's btime in ms.
func linuxBootTime(proc string) (float64, bool) {
	raw, err := os.ReadFile(filepath.Join(proc, "stat"))
	if err != nil {
		return 0, false
	}
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(l, "btime ") {
			f := jsNumberField(strings.Split(l, " "), 1)
			return f * 1000, isFinite(f)
		}
	}
	return 0, false
}

// CodexProcs is codexProcessesNow's shared list: the finders' lookups get
// the last scan at once, and a stale one is scanned again in the background
// so pgrep/lsof/ps and /proc never hold a lookup up.
type CodexProcs struct {
	// Scan is ScanCodexProcesses with the computer's own CodexScan.
	Scan func() []CodexProcess
	// Now is the clock in ms.
	Now  func() float64
	GOOS string

	mu         sync.Mutex
	have       bool
	at         float64
	list       []CodexProcess
	refreshing bool
}

// Get is codexProcessesNow: the last list (none before the first scan
// ends), a scan started when there is none or it is over 5s old.
func (c *CodexProcs) Get() []CodexProcess {
	goos := c.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos != "darwin" && goos != "linux" {
		return nil
	}
	now := c.Now
	if now == nil {
		now = func() float64 { return float64(time.Now().UnixMilli()) }
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.have || (now()-c.at > codexProcessTTLMs && !c.refreshing) {
		if !c.have {
			c.have, c.at, c.list = true, now(), nil
		}
		c.refreshing = true
		go c.refresh(now)
	}
	return c.list
}

func (c *CodexProcs) refresh(now func() float64) {
	var list []CodexProcess
	done := false
	defer func() {
		recover()
		c.mu.Lock()
		c.at, c.refreshing = now(), false
		if done {
			c.list = list
		}
		c.mu.Unlock()
	}()
	scan := c.Scan
	if scan == nil {
		scan = func() []CodexProcess { return ScanCodexProcesses(CodexScan{}) }
	}
	list = scan()
	done = true
}

var sharedCodexProcs = &CodexProcs{}

// CodexProcessesNow is codexProcessesNow over this computer's processes.
func CodexProcessesNow() []CodexProcess { return sharedCodexProcs.Get() }
