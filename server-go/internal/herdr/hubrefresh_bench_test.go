//go:build darwin || linux

package herdr

// The hub's read loop at the scale of a busy herdr-core: about 485
// terminals in 12 spaces, most of them sleeping chats (resting shells)
// and some twenty live agents, with Claude, Codex and pi transcripts on
// disk in the numbers a long-used computer has (18k Codex rollouts).
// Each tick is the 2 s poll: hc's terminal.list and layout doc read over
// a socket, the snapshot built, decorated, compared and sent to a delta
// client and a whole-snapshot client.
//
//	go test ./internal/herdr -run '^$' -bench HubRefreshHQ -benchmem
//
// HERDR_BENCH_DIR keeps the transcripts between runs (it takes a few
// seconds to write them); without it they go in a temp folder.
// HERDR_HQ_GOLDEN_OUT=<file> makes TestHubRefreshHQGolden write every
// message both clients were sent, to compare two builds' output.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	hqTerminals = 485
	hqSpaces    = 12
	hqVariants  = 4 // terminal.list answers a tick cycles through
	hqEpochMs   = 1_800_000_000_000
)

func hqUUID(kind, i int) string {
	return fmt.Sprintf("%08x-%04x-7%03x-8%03x-%012x", 0x01a20000+kind*0x1000+i, i*7%0xffff, i%0xfff, kind, uint64(i)*2654435761)
}

func hqHex(prefix string, i, n int) string {
	h := fmt.Sprintf("%x", uint64(i+1)*0x9e3779b97f4a7c15)
	for len(h) < n {
		h += h
	}
	return prefix + h[:n]
}

// hqPane is one terminal of the fixture.
type hqPane struct {
	addr, space, tab, block string
	cwd                     string
	agent                   string // claude, codex, pi, omp, agy, "" for a shell
	session                 string
	asleep, working         bool
	status                  string // claude-code's status.state, "" for null
	pid, fgPid              int
}

type hqFixture struct {
	dir, home, sock string
	panes           []hqPane
	spaces          []string
	lists           [hqVariants][]byte
	doc             []byte
	procs           *Processes
}

func hqAddr(i int) string { return "t" + strconv.FormatInt(int64(i+1), 36) }

// newHQFixture lays the fixture out under dir (transcripts written once
// per dir) and builds hc's answers.
func newHQFixture(tb testing.TB, dir string) *hqFixture {
	tb.Helper()
	f := &hqFixture{dir: dir, home: filepath.Join(dir, "home")}
	for s := 0; s < hqSpaces; s++ {
		f.spaces = append(f.spaces, hqHex("sp", s, 32))
	}
	cwds := make([]string, 75)
	for i := range cwds {
		cwds[i] = filepath.Join(f.home, "code", fmt.Sprintf("project-%02d", i))
	}
	// 465 sleeping chats as on HQ's sleeping.json (claude 334 : pi 88 :
	// omp 59 : codex 3), then 20 live: 15 Claude Code, 3 omp, agy, Codex.
	for i := 0; i < hqTerminals; i++ {
		p := hqPane{addr: hqAddr(i), space: f.spaces[i%hqSpaces], tab: hqHex("tb", i, 32), block: hqHex("pa", i, 31),
			cwd: cwds[i%len(cwds)], pid: 10_000 + i, fgPid: 20_000 + i}
		switch {
		case i < 321:
			p.agent, p.asleep = "claude", true
		case i < 405:
			p.agent, p.asleep = "pi", true
		case i < 462:
			p.agent, p.asleep = "omp", true
		case i < 465:
			p.agent, p.asleep = "codex", true
		case i < 480:
			p.agent = "claude"
			p.status = []string{"working", "working", "working", "working", "working", "done", "done", "done", "done", "idle", "idle", "idle", "blocked", "", ""}[i-465]
			p.working = p.status == "working"
		case i < 483:
			p.agent = "omp"
			p.working = i == 480
		case i < 484:
			p.agent = "agy"
		default:
			p.agent = "codex"
			p.working = true
		}
		kind := map[string]int{"claude": 1, "pi": 2, "omp": 3, "codex": 4, "agy": 5}[p.agent]
		p.session = hqUUID(kind, i)
		f.panes = append(f.panes, p)
	}
	f.writeTranscripts(tb)
	f.buildAnswers()
	return f
}

func writeFile(tb testing.TB, path string, data []byte) {
	tb.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		tb.Fatal(err)
	}
}

// transcriptBody is n bytes of JSONL lines shaped like the agent's.
func transcriptBody(agent, session, cwd string, n int) []byte {
	var b bytes.Buffer
	switch agent {
	case "pi", "omp":
		fmt.Fprintf(&b, `{"type":"session","version":3,"id":%q,"timestamp":"2026-11-29T20:45:57.267Z","cwd":%q}`+"\n", session, cwd)
		fmt.Fprintf(&b, `{"type":"session_info","id":"a1","parentId":null,"timestamp":"2026-11-29T20:45:58.000Z","name":"Chat %s"}`+"\n", session[:8])
	case "codex":
		fmt.Fprintf(&b, `{"timestamp":"2026-12-19T00:25:33.000Z","type":"session_meta","payload":{"id":%q,"cwd":%q,"originator":"codex_cli_rs"}}`+"\n", session, cwd)
	default:
		fmt.Fprintf(&b, `{"type":"user","sessionId":%q,"cwd":%q,"message":{"role":"user","content":"Look at the build"},"uuid":"u0","timestamp":"2026-12-19T00:25:33.000Z"}`+"\n", session, cwd)
	}
	line := 0
	for b.Len() < n {
		line++
		switch agent {
		case "pi", "omp":
			fmt.Fprintf(&b, `{"type":"message","id":"m%d","parentId":"m%d","timestamp":"2026-11-29T20:46:%02d.000Z","message":{"role":"assistant","content":[{"type":"text","text":"Step %d: read the files, ran the tests, all of them passed; moving on to the next part of the change."}]}}`+"\n", line, line-1, line%60, line)
		case "codex":
			fmt.Fprintf(&b, `{"timestamp":"2026-12-19T00:26:%02d.000Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Step %d: read the files, ran the tests, all of them passed; moving on."}]}}`+"\n", line%60, line)
		default:
			fmt.Fprintf(&b, `{"type":"assistant","sessionId":%q,"message":{"role":"assistant","content":[{"type":"text","text":"Step %d: read the files, ran the tests, all of them passed; moving on to the next part."}]},"uuid":"a%d","timestamp":"2026-12-19T00:26:%02d.000Z"}`+"\n", session, line, line, line%60)
		}
	}
	return b.Bytes()
}

func piDirName(cwd string) string {
	return "--" + strings.ReplaceAll(strings.TrimPrefix(cwd, "/"), "/", "-") + "--"
}

// writeTranscripts writes the transcripts (once per folder): the
// fixture's sessions' long ones, and the many others a computer keeps:
// 140 days of Codex rollouts (~18k), 106 Claude project folders (~740),
// 80 pi/omp folders (~371).
func (f *hqFixture) writeTranscripts(tb testing.TB) {
	tb.Helper()
	defer f.ageCodexDays()
	const stamp = "hq-fixture-v1"
	marker := filepath.Join(f.dir, ".done")
	if b, err := os.ReadFile(marker); err == nil && string(b) == stamp {
		return
	}
	_ = os.RemoveAll(f.home)
	mtime := time.UnixMilli(hqEpochMs - 3_600_000)
	put := func(path string, data []byte) {
		writeFile(tb, path, data)
		_ = os.Chtimes(path, mtime, mtime)
	}
	claude := filepath.Join(f.home, ".claude")
	small := []byte(`{"type":"summary","summary":"old"}` + "\n")
	// Others' transcripts first.
	for d := 0; d < 106; d++ {
		dir := filepath.Join(claude, "projects", herdrtranscript.ClaudeProjectDir(filepath.Join(f.home, "code", fmt.Sprintf("project-%02d", d))))
		for k := 0; k < 4; k++ {
			put(filepath.Join(dir, hqUUID(11, d*10+k)+".jsonl"), small)
		}
	}
	for d := 0; d < 70; d++ {
		root := filepath.Join(f.home, ".pi", "agent", "sessions")
		if d >= 60 {
			root = filepath.Join(f.home, ".omp", "agent", "sessions")
		}
		dir := filepath.Join(root, piDirName(filepath.Join(f.home, "old", fmt.Sprintf("p%02d", d))))
		for k := 0; k < 3; k++ {
			put(filepath.Join(dir, fmt.Sprintf("2026-10-%02dT10-00-00-000Z_%s.jsonl", 1+k, hqUUID(12, d*10+k))), small)
		}
	}
	codex := filepath.Join(f.home, ".codex", "sessions")
	day := time.Date(2026, 8, 2, 0, 0, 0, 0, time.UTC)
	for d := 0; d < 140; d++ {
		dd := day.AddDate(0, 0, d)
		dir := filepath.Join(codex, dd.Format("2006"), dd.Format("01"), dd.Format("02"))
		for k := 0; k < 128; k++ {
			put(filepath.Join(dir, fmt.Sprintf("rollout-%sT%02d-%02d-00-%s.jsonl", dd.Format("2006-01-02"), k/60, k%60, hqUUID(13, d*1000+k))), small)
		}
	}
	// The fixture's own sessions: live ones long (256 KB), sleeping ones 16 KB.
	for i, p := range f.panes {
		n := 16 << 10
		if !p.asleep {
			n = 256 << 10
		}
		body := transcriptBody(p.agent, p.session, p.cwd, n)
		switch p.agent {
		case "claude":
			put(filepath.Join(claude, "projects", herdrtranscript.ClaudeProjectDir(p.cwd), p.session+".jsonl"), body)
		case "pi", "omp":
			root := filepath.Join(f.home, ".pi", "agent", "sessions")
			if p.agent == "omp" {
				root = filepath.Join(f.home, ".omp", "agent", "sessions")
			}
			put(filepath.Join(root, piDirName(p.cwd), fmt.Sprintf("2026-11-%02dT10-00-00-000Z_%s.jsonl", 1+i%28, p.session)), body)
		case "codex":
			dd := day.AddDate(0, 0, 130+i%10)
			put(filepath.Join(codex, dd.Format("2006"), dd.Format("01"), dd.Format("02"),
				fmt.Sprintf("rollout-%sT23-%02d-00-%s.jsonl", dd.Format("2006-01-02"), i%60, p.session)), body)
		}
		if p.agent == "claude" && !p.asleep {
			sess := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":%q,"startedAt":%d,"kind":"interactive","entrypoint":"cli"}`, p.fgPid, p.session, p.cwd, hqEpochMs-7_200_000)
			put(filepath.Join(claude, "sessions", strconv.Itoa(p.fgPid)+".json"), []byte(sess))
		}
	}
	// The sleeping chats, where every server on this herdr reads them.
	var sleeping []map[string]any
	for i, p := range f.panes {
		if !p.asleep {
			continue
		}
		as := p.agent
		if as == "omp" {
			as = "pi"
		}
		sleeping = append(sleeping, map[string]any{
			"pane_id": "hc:" + p.addr, "tab_id": "hc:" + p.tab, "workspace_id": "hc:" + p.space,
			"agent": p.agent, "agent_session": map[string]any{"agent": as, "kind": "id", "value": p.session},
			"args": []any{}, "cwd": p.cwd, "terminal_title": fmt.Sprintf("Chat number %d about the build", i),
			"slept_at": hqEpochMs - 86_400_000 + i*1000, "asleep": true,
		})
	}
	raw, _ := json.Marshal(map[string]any{"panes": sleeping})
	put(filepath.Join(HerdrSharedDir(f.home), "sleeping.json"), raw)
	writeFile(tb, marker, []byte(stamp))
}

// ageCodexDays gives each of Codex's day folders the time of its day, as they
// have where Codex was used every day.
func (f *hqFixture) ageCodexDays() {
	root := filepath.Join(f.home, ".codex", "sessions")
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		for _, layout := range []string{"2006/01/02", "2006/01", "2006"} {
			if day, err := time.Parse(layout, filepath.ToSlash(rel)); err == nil {
				_ = os.Chtimes(path, day, day)
			}
		}
		return nil
	})
}

var hqSpinner = []string{"⠋", "⠙", "⠹", "⠸"}

// terminal is hc's terminal.list entry for p at tick v.
func (f *hqFixture) terminal(i int, p hqPane, v int) map[string]any {
	rest := filepath.Join(HerdrSharedDir(f.home), RestScriptName)
	labels := map[string]any{"herdr.space": p.space, "where": fmt.Sprintf("space %d / chat %d", i%hqSpaces, i)}
	var fg map[string]any
	var status any
	title := ""
	switch {
	case p.asleep:
		argv := []any{"/bin/sh", rest, "/bin/zsh", "-l"}
		if i%10 == 0 {
			argv = []any{"/bin/sh", rest, "--typed", "/bin/zsh", "-l"}
		}
		fg = map[string]any{"argv": argv, "cwd": p.cwd, "name": "bash", "pid": p.fgPid}
		if p.agent != "claude" {
			as := p.agent
			labels["alma.session"] = as + ":id:" + p.session
			labels["alma.session.by"] = as + "-3"
		}
	case p.agent == "claude":
		fg = map[string]any{"argv": []any{filepath.Join(f.home, ".local/share/claude/versions/2.1.316"), "--resume", p.session}, "cwd": p.cwd, "name": "2.1.316", "pid": p.fgPid}
		if p.status != "" {
			msg := "Thinking about the change"
			if p.working {
				msg = fmt.Sprintf("Reading file %d of the package", v)
			}
			status = map[string]any{"app": "claude-code", "msg": msg, "state": p.status}
		}
		title = "✳ Build the thing"
		if p.working {
			title = hqSpinner[v%len(hqSpinner)] + " Build the thing"
		}
	case p.agent == "omp":
		fg = map[string]any{"argv": []any{"bun", filepath.Join(f.home, ".bun/bin/omp")}, "cwd": p.cwd, "name": "bun", "pid": p.fgPid}
		labels["alma.session"] = "omp:id:" + p.session
		state := "idle"
		if p.working {
			state = "working"
		}
		status = map[string]any{"app": "omp", "msg": nil, "state": state}
		title = "π omp"
	case p.agent == "agy":
		fg = map[string]any{"argv": []any{"agy"}, "cwd": p.cwd, "name": "agy", "pid": p.fgPid}
		status = map[string]any{"app": "antigravity", "msg": nil, "state": "idle"}
	case p.agent == "codex":
		fg = map[string]any{"argv": []any{"codex", "resume", p.session}, "cwd": p.cwd, "name": "codex", "pid": p.fgPid}
		labels["alma.session"] = "codex:id:" + p.session
		title = hqSpinner[v%len(hqSpinner)] + " codex"
	}
	statusMs := hqEpochMs - 600_000 + i
	turn := 1 + i%80
	if p.working {
		statusMs += v * 2000
		turn += v
	}
	return map[string]any{
		"address": p.addr, "argv": []any{"/bin/zsh", "-l"}, "cols": 200, "created_ms": hqEpochMs - 90_000_000 + i*1000,
		"cwd": p.cwd, "die_with_parent": false, "exit_code": nil, "finished_ms": nil, "foreground": fg,
		"identity": "ghostty 1.3.2-dev", "keep": true, "labels": labels, "name": nil, "notify": true, "parent": nil,
		"pid": p.pid, "reason": nil, "reported": !p.asleep, "rm": false, "rows": 120, "screen": "exact", "signal": nil,
		"state": "live", "status": status, "status_ms": statusMs, "template": nil, "title": title, "turn": turn,
	}
}

// buildAnswers makes terminal.list's answers (one per tick variant), the
// layout doc and the process list.
func (f *hqFixture) buildAnswers() {
	for v := 0; v < hqVariants; v++ {
		terms := make([]any, len(f.panes))
		for i, p := range f.panes {
			terms[i] = f.terminal(i, p, v)
		}
		raw, _ := json.Marshal(map[string]any{"hidden_finished": 1, "machines": []any{}, "terminals": terms})
		f.lists[v] = raw
	}
	spaces := make([]any, hqSpaces)
	for s := range spaces {
		var tabs []any
		for i, p := range f.panes {
			if i%hqSpaces != s {
				continue
			}
			name := ""
			if i%3 == 0 {
				name = fmt.Sprintf("Chat %d", i)
			}
			tabs = append(tabs, map[string]any{"id": p.tab, "name": name, "root": map[string]any{
				"children": []any{map[string]any{"content": map[string]any{"terminal": p.addr}, "id": p.block, "type": "block"}},
				"id":       p.tab, "type": "row"}})
		}
		spaces[s] = map[string]any{"folder": filepath.Join(f.home, "code"), "id": f.spaces[s], "name": fmt.Sprintf("space %d", s), "tabs": tabs}
	}
	f.doc, _ = json.Marshal(map[string]any{"value": map[string]any{"spaces": spaces}, "version": 1024})
	// The process list: each terminal's shell and foreground program, a
	// live Claude's binary under its shell, and the rest of a busy Mac.
	procs := &Processes{}
	for i, p := range f.panes {
		procs.set(p.pid, ProcessInfo{PPID: 1, Start: float64(hqEpochMs - 90_000_000 + i*1000), Command: "/bin/zsh -l"})
		cmd := "/bin/sh " + filepath.Join(HerdrSharedDir(f.home), RestScriptName) + " /bin/zsh -l"
		switch {
		case p.asleep:
		case p.agent == "claude":
			cmd = filepath.Join(f.home, ".local/share/claude/versions/2.1.316") + " --resume " + p.session
		case p.agent == "omp":
			cmd = "bun " + filepath.Join(f.home, ".bun/bin/omp")
		default:
			cmd = p.agent
		}
		procs.set(p.fgPid, ProcessInfo{PPID: p.pid, Start: float64(hqEpochMs - 7_200_000 + i*1000), Command: cmd})
	}
	for k := 0; k < 600; k++ {
		procs.set(40_000+k, ProcessInfo{PPID: 1, Start: float64(hqEpochMs - 80_000_000), Command: fmt.Sprintf("/usr/libexec/daemon%d --flag", k)})
	}
	f.procs = procs
}

// hqCore serves the fixture's hc on a unix socket: terminal.list cycles
// through the variants (or stays on the first), the rest answer null.
type hqCore struct {
	f       *hqFixture
	ln      net.Listener
	tick    atomic.Int64
	still   atomic.Bool
	lists   atomic.Int64
	mu      sync.Mutex
	conns   []net.Conn
	listOut [hqVariants][]byte
	docOut  []byte
}

func startHQCore(tb testing.TB, f *hqFixture) *hqCore {
	tb.Helper()
	// A unix socket's path has to be short.
	sdir, err := os.MkdirTemp("/tmp", "hqc")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { os.RemoveAll(sdir) })
	f.sock = filepath.Join(sdir, "c.sock")
	ln, err := net.Listen("unix", f.sock)
	if err != nil {
		tb.Skip("no unix sockets:", err)
	}
	c := &hqCore{f: f, ln: ln}
	for v := range f.lists {
		c.listOut[v] = append(append([]byte(`{"jsonrpc":"2.0","id":1,"result":`), f.lists[v]...), "}\n"...)
	}
	c.docOut = append(append([]byte(`{"jsonrpc":"2.0","id":1,"result":`), f.doc...), "}\n"...)
	tb.Cleanup(func() {
		ln.Close()
		c.mu.Lock()
		for _, cn := range c.conns {
			cn.Close()
		}
		c.mu.Unlock()
	})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go c.serve(conn)
		}
	}()
	return c
}

func (c *hqCore) serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	for {
		line, err := r.ReadSlice('\n')
		if err != nil && err != bufio.ErrBufferFull {
			return
		}
		switch {
		case bytes.Contains(line, []byte(`"method":"terminal.list"`)):
			c.lists.Add(1)
			v := 0
			if !c.still.Load() {
				v = int(c.tick.Load() % hqVariants)
			}
			_, _ = conn.Write(c.listOut[v])
		case bytes.Contains(line, []byte(`"method":"doc.get"`)):
			_, _ = conn.Write(c.docOut)
		case bytes.Contains(line, []byte(`"method":"events.subscribe"`)):
			c.mu.Lock()
			c.conns = append(c.conns, conn)
			c.mu.Unlock()
			_, _ = conn.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}` + "\n"))
			_, _ = io.Copy(io.Discard, r) // held open, as hc's stream
			return
		case bytes.Contains(line, []byte(`"method":"hello"`)):
			_, _ = conn.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"features":["terminal.status"]}}` + "\n"))
		default:
			for err == bufio.ErrBufferFull {
				_, err = r.ReadSlice('\n')
			}
			_, _ = conn.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":null}` + "\n"))
		}
	}
}

// hqRig is the runtime reading the fixture's hc, with a delta client and
// a whole-snapshot client joined.
type hqRig struct {
	f      *hqFixture
	core   *hqCore
	clock  *fakeClock
	r      *Runtime
	mu     sync.Mutex
	sent   int64 // bytes sent to the clients
	frames int64
	record func(client string, raw []byte)
}

func hqDir(tb testing.TB) string {
	if d := os.Getenv("HERDR_BENCH_DIR"); d != "" {
		if err := os.MkdirAll(d, 0o755); err != nil {
			tb.Fatal(err)
		}
		return d
	}
	return tb.TempDir()
}

func newHQRig(tb testing.TB, record func(client string, raw []byte)) *hqRig {
	tb.Helper()
	dir := hqDir(tb)
	f := newHQFixture(tb, dir)
	core := startHQCore(tb, f)
	clock := newFakeClock()
	nowMs := func() float64 { return float64(clock.Now().UnixMilli()) }
	client := NewCoreClient(func() []string { return []string{f.sock} }, "")
	client.goos = "linux"
	client.dial = func(s string, timeout time.Duration) (io.ReadWriteCloser, error) {
		return net.DialTimeout("unix", s, timeout)
	}
	claudeDir := filepath.Join(f.home, ".claude")
	src := NewCoreSource(client, CoreSourceOptions{
		Home:             f.home,
		AppSocket:        filepath.Join(dir, "app", "herdr-app.sock"),
		ClaudeConfigDirs: func() []string { return []string{claudeDir} },
		Processes:        func() (*Processes, error) { return f.procs, nil },
		MirrorDir:        filepath.Join(dir, "machines"),
		AskStart:         func(bool, float64) (string, bool) { return "", false },
		Alive:            func(float64) bool { return true },
		Now:              nowMs,
		AppRunning:       func() bool { return false },
		Sleep:            func(int) {},
	})
	old := NewOldClient(func() []string { return []string{filepath.Join(dir, "no-herdr.sock")} }, "")
	timers := &runtimeTimers{}
	dataDir := filepath.Join(tb.TempDir(), "data")
	rg := &hqRig{f: f, core: core, clock: clock, record: record}
	rg.r = NewRuntime(RuntimeOptions{
		DataDir:         dataDir,
		Old:             old,
		Core:            CoreBackend{Client: client, Source: src},
		EnableHealth:    true,
		Hub:             HerdrHubOptions{Present: func(s string) bool { return s == f.sock }, Home: f.home, Clock: clock},
		Now:             nowMs,
		After:           timers.after,
		Every:           timers.everyMs,
		Getenv:          func(string) string { return "" },
		Home:            f.home,
		Lsof:            noLsof,
		ClaudeProcesses: noClaudes,
	})
	rg.r.Calls.Pause = func(int) {}
	rg.r.Start()
	tb.Cleanup(rg.r.Stop)
	for _, deltas := range []bool{true, false} {
		name := "whole"
		if deltas {
			name = "delta"
		}
		leave := rg.r.JoinEvents(EventsOptions{Deltas: deltas, Send: func(raw []byte) bool {
			rg.mu.Lock()
			rg.sent += int64(len(raw))
			rg.frames++
			if rg.record != nil {
				rg.record(name, raw)
			}
			rg.mu.Unlock()
			return true
		}})
		tb.Cleanup(leave)
	}
	// The first reads: the hub online, the sessions found, the caches warm.
	for k := 0; k < 3; k++ {
		rg.tick()
	}
	if snap := rg.r.Hub.CurrentSnapshot(); snap == nil || len(asAnyList(snap.Val("panes"))) < hqTerminals {
		n := 0
		if snap != nil {
			n = len(asAnyList(snap.Val("panes")))
		}
		tb.Fatalf("the hub has %d panes, want %d", n, hqTerminals)
	}
	return rg
}

// tick is one poll: hc's next answer, 2 s on, the hub's read.
func (rg *hqRig) tick() {
	rg.core.tick.Add(1)
	rg.clock.Advance(2 * time.Second) // the poll's timer
	rg.r.Listener.Wait()
}

func cpuNow() time.Duration {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

// BenchmarkHubRefreshHQ is one 2 s poll of a busy herdr-core: "changing"
// has working agents' titles and turns move every read (a snapshot goes
// out every time), "still" reads the same terminals again (nothing goes
// out). cpu-ns/op counts every thread's CPU (the GC's included).
func BenchmarkHubRefreshHQ(b *testing.B) {
	rg := newHQRig(b, nil)
	for _, mode := range []string{"changing", "still"} {
		b.Run(mode, func(b *testing.B) {
			rg.core.still.Store(mode == "still")
			rg.tick()
			rg.mu.Lock()
			sent0, frames0 := rg.sent, rg.frames
			rg.mu.Unlock()
			reads0 := rg.core.lists.Load()
			b.ReportAllocs()
			b.ResetTimer()
			c0 := cpuNow()
			for i := 0; i < b.N; i++ {
				rg.tick()
			}
			cpu := cpuNow() - c0
			b.StopTimer()
			rg.mu.Lock()
			b.ReportMetric(float64(rg.sent-sent0)/float64(b.N), "sentB/op")
			b.ReportMetric(float64(rg.frames-frames0)/float64(b.N), "frames/op")
			rg.mu.Unlock()
			b.ReportMetric(float64(rg.core.lists.Load()-reads0)/float64(b.N), "reads/op")
			b.ReportMetric(float64(cpu.Nanoseconds())/float64(b.N), "cpu-ns/op")
		})
	}
	// The sleep sweep's look at when each chat was last active (every
	// 60 s, and every 5 s for agents that quit): every pane with an agent.
	b.Run("lastActive", func(b *testing.B) {
		var panes []*jsonx.Object
		for _, v := range asAnyList(rg.r.Hub.CurrentSnapshot().Val("panes")) {
			if p := objOf(v); p != nil && jsonx.Truthy(p.Val("agent")) {
				panes = append(panes, p)
			}
		}
		found := 0
		for _, p := range panes {
			if _, ok := rg.r.paneLastActive(p); ok {
				found++
			}
		}
		if found < len(panes)*9/10 {
			b.Fatalf("last active found for %d of %d panes", found, len(panes))
		}
		b.ReportAllocs()
		b.ResetTimer()
		c0 := cpuNow()
		for i := 0; i < b.N; i++ {
			for _, p := range panes {
				rg.r.paneLastActive(p)
			}
		}
		b.ReportMetric(float64((cpuNow()-c0).Nanoseconds())/float64(b.N), "cpu-ns/op")
		b.ReportMetric(float64(len(panes)), "panes")
	})
}

// TestHubRefreshHQGolden runs the fixture for a number of polls and, with
// HERDR_HQ_GOLDEN_OUT set, writes every frame both clients were sent and
// the last snapshot, so two builds' output can be compared byte for byte.
func TestHubRefreshHQGolden(t *testing.T) {
	if testing.Short() {
		t.Skip("writes ~20k files")
	}
	kept := checkKept(t)
	var frames []string
	rg := newHQRig(t, func(client string, raw []byte) { frames = append(frames, client+" "+string(raw)) })
	for k := 0; k < 12; k++ {
		rg.core.still.Store(k%4 == 3)
		rg.tick()
	}
	rg.mu.Lock()
	all := append([]string(nil), frames...)
	rg.mu.Unlock()
	if len(all) < 10 {
		t.Fatalf("only %d frames sent", len(all))
	}
	if kept.Load() == 0 {
		t.Fatal("no answer was kept between polls")
	}
	var last []string
	for _, v := range asAnyList(rg.r.Hub.CurrentSnapshot().Val("panes")) {
		p := objOf(v)
		id, _ := p.Val("pane_id").(string)
		var keys []string
		keys = append(keys, p.Keys()...)
		sort.Strings(keys)
		last = append(last, id+" "+strings.Join(keys, ","))
	}
	if out := os.Getenv("HERDR_HQ_GOLDEN_OUT"); out != "" {
		body := strings.Join(all, "\n") + "\n--- panes\n" + strings.Join(last, "\n") + "\n--- snapshot\n" + jsonx.MarshalString(rg.r.Hub.CurrentSnapshot()) + "\n"
		if err := os.WriteFile(out, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
