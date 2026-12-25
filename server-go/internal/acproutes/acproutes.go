// Package acproutes serves the ACP agents' own routes of server.ts in Go:
// GET /api/acp/agy-usage (agy-usage.ts, G186), the Antigravity quota shown
// under an agy provider in Settings → Providers, and GET
// /api/acp/subagents/:toolUseId (acp-subagent-transcript.ts, G187).
package acproutes

import (
	"bytes"
	"context"
	"errors"
	"math"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the routes' kill-switch name.
const Group = "acp-routes"

// Service serves the group.
type Service struct {
	Host acpsession.Host
	// Run runs a command and gives its output (exec; a test sets it).
	Run func(ctx context.Context, bin string, args, env []string) (stdout, stderr string, err error)
	// Timeout is readAgyUsage's 20s.
	Timeout time.Duration
	// Runs is readSubagentRun's state (G187); Now is Date.now() (a test
	// sets it).
	Runs SubagentRuns
	Now  func() time.Time
}

func (s *Service) now() float64 {
	t := time.Now()
	if s.Now != nil {
		t = s.Now()
	}
	return float64(t.UnixNano()) / 1e6
}

// Register adds the routes, in Node's order.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/acp/agy-usage", Group, false, s.agyUsage)
	r.Handle(http.MethodGet, "/api/acp/subagents/:toolUseId", Group, false, s.subagentRun) // G187
}

// Window is an AgyUsageWindow.
type Window struct {
	Group     string
	Window    string
	Remaining float64
	ResetsAt  string // "" when agy has none
}

// Object is the window as JSON.
func (w Window) Object() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("group", w.Group)
	o.Set("window", w.Window)
	o.Set("remaining", w.Remaining)
	if w.ResetsAt != "" {
		o.Set("resetsAt", w.ResetsAt)
	}
	return o
}

var (
	pctRe      = lazyre.New(`^(\d+(?:\.\d+)?)\s*%$`)
	fiveHourRe = lazyre.New(`(?i)five\s*hour|5\s*h`)
	weekRe     = lazyre.New(`(?i)week`)
)

// resetTime is Date.parse of the reset column for the forms agy prints (an
// ISO time with a zone, or a date); ok=false for one Go does not read as
// Node would.
func resetTime(s string) (t time.Time, ok bool) {
	if s == "" {
		return time.Time{}, true
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// ParseAgyUsage is parseAgyUsage: one window per tab-separated row with a
// percentage; ok=false when a reset time is in a form Go does not read.
func ParseAgyUsage(out string) (rows []Window, ok bool) {
	rows = []Window{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSuffix(line, "\r")
		raw := strings.Split(line, "\t")
		cols := make([]string, len(raw))
		for i, c := range raw {
			cols[i] = jsonx.TrimJS(c)
		}
		if len(cols) < 3 {
			continue
		}
		m := pctRe.FindStringSubmatch(cols[2])
		if m == nil || cols[0] == "" {
			continue
		}
		label := cols[1]
		win := label
		if fiveHourRe.MatchString(label) {
			win = "fiveHour"
		} else if weekRe.MatchString(label) {
			win = "weekly"
		}
		pct, _ := strconv.ParseFloat(m[1], 64)
		row := Window{Group: cols[0], Window: win, Remaining: math.Max(0, math.Min(100, pct))}
		if len(cols) > 3 {
			t, good := resetTime(cols[3])
			if !good {
				return nil, false
			}
			if !t.IsZero() && t.UnixMilli() > 0 {
				row.ResetsAt = t.UTC().Format("2006-01-02T15:04:05.000Z")
			}
		}
		rows = append(rows, row)
	}
	return rows, true
}

// withEnv is {...process.env, [key]: value}.
func withEnv(environ []string, key, value string, win bool) []string {
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if name == key || (win && strings.EqualFold(name, key)) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, key+"="+value)
}

func runCommand(ctx context.Context, bin string, args, env []string) (string, string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	hideWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

// agyNoUpdateEnv keeps `agy usage` from starting agy's background
// updater. When its last check is over 15 minutes old, agy spawns the
// updater, which opens a console window of its own on Windows (no flag
// of ours hides it), so opening an Antigravity provider in Settings
// flashed a window (X: @Xezn_w). Chat sessions (`agy acp`) still update.
const agyNoUpdateEnv = "AGY_CLI_DISABLE_AUTO_UPDATE"

type deferErr struct{}

func (deferErr) Error() string { return "left to Node" }

// ReadAgyUsage is readAgyUsage: `agy usage`'s windows, or why there are
// none.
func (s *Service) ReadAgyUsage(ctx context.Context) ([]Window, error) {
	key, value := s.Host.AugmentedAcpPath()
	env := map[string]string{"AGY_BIN": ""}
	if s.Host.Getenv != nil {
		env["AGY_BIN"] = s.Host.Getenv("AGY_BIN")
	}
	bin := s.Host.ResolveAgyCliPath(value, env)
	if bin == "" {
		return nil, errString("agy is not installed")
	}
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var environ []string
	if s.Host.Environ != nil {
		environ = s.Host.Environ()
	}
	run := s.Run
	if run == nil {
		run = runCommand
	}
	win := s.Host.GOOS == "windows"
	stdout, stderr, err := run(ctx, bin, []string{"usage"}, withEnv(withEnv(environ, key, value, win), agyNoUpdateEnv, "true", win))
	rows, ok := ParseAgyUsage(stdout)
	if !ok {
		return nil, deferErr{}
	}
	if len(rows) > 0 {
		return rows, nil
	}
	lines := strings.Split(jsonx.TrimJS(stderr), "\n")
	why := lines[len(lines)-1]
	if why == "" {
		why = "no quota in agy usage"
		var exit *exec.ExitError
		if errors.As(err, &exit) || (err != nil && ctx.Err() != nil) {
			why = "Command failed: " + bin + " usage\n" // execFile's message, stderr empty
		} else if err != nil {
			why = err.Error()
		}
	}
	return nil, errString(why)
}

type errString string

func (e errString) Error() string { return string(e) }

// GET /api/acp/agy-usage → {windows}, or 500 {error}.
func (s *Service) agyUsage(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	rows, err := s.ReadAgyUsage(r.Context())
	if _, ok := err.(deferErr); ok {
		return httpx.ErrDefer
	}
	if err != nil {
		httpx.Error(w, r, http.StatusInternalServerError, err.Error())
		return nil
	}
	list := make([]any, len(rows))
	for i, row := range rows {
		list[i] = row.Object()
	}
	o := jsonx.NewObject()
	o.Set("windows", list)
	httpx.JSON(w, r, 200, o)
	return nil
}
