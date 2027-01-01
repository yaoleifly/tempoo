package herdr

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// A running CodeBuddy Code (@tencent-ai/codebuddy-code) says what it does in
// two places: <config>/sessions/<pid>.json, whose sessionId stays the one it
// was started with, and the HTTP API it serves on this machine, named there
// as endpoint. /api/v1/status there has the session it is in now (another
// after /clear and /resume) and whether it works, waits to be allowed
// something, or is at its prompt.

const (
	codeBuddyAskEvery   = 1_000.0  // while it answers
	codeBuddyRetryEvery = 15_000.0 // after it didn't (a password set on it)
	codeBuddyFresh      = 10_000.0 // how long an answer counts
)

// CodeBuddyStatus is what the API of one CodeBuddy answered.
type CodeBuddyStatus struct {
	SessionID string
	// Run is runStatus: idle, pending, model_requesting, model_streaming,
	// waiting_for_permission…
	Run string
}

type codeBuddyFile struct {
	mtime    float64
	session  string
	endpoint string
}

type codeBuddyAnswer struct {
	endpoint string
	askedAt  float64
	at       float64 // 0: none yet
	failed   bool
	status   CodeBuddyStatus
}

// CoreCodeBuddy is what is known of the CodeBuddys running here.
type CoreCodeBuddy struct {
	// Dir is CodeBuddy's config folder.
	Dir string
	// PidOf is the CodeBuddy process of a terminal.
	PidOf func(t *jsonx.Object) int
	// Ask asks the API at endpoint in the background; answered with Answer.
	Ask func(pid int, endpoint string)
	Now func() float64

	mu      sync.Mutex
	files   map[int]codeBuddyFile
	answers map[int]*codeBuddyAnswer
}

// NewCoreCodeBuddy reads CodeBuddy's folder dir.
func NewCoreCodeBuddy(dir string, now func() float64) *CoreCodeBuddy {
	c := &CoreCodeBuddy{Dir: dir, Now: now, files: map[int]codeBuddyFile{}, answers: map[int]*codeBuddyAnswer{}}
	c.Ask = func(pid int, endpoint string) { // called with c.mu held
		go func() {
			st, ok := AskCodeBuddy(context.Background(), endpoint)
			c.Answer(pid, endpoint, st, ok)
		}()
	}
	return c
}

// codeBuddyEndpoint is an endpoint of this machine's, "" for any other: the
// file says where to ask, and only a CodeBuddy here is asked.
func codeBuddyEndpoint(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Port() == "" {
		return ""
	}
	if ip := net.ParseIP(u.Hostname()); ip == nil || !ip.IsLoopback() {
		return ""
	}
	return "http://" + u.Host
}

var codeBuddyHTTP = &http.Client{
	Timeout:   2 * time.Second,
	Transport: &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 1, IdleConnTimeout: 20 * time.Second},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// codeBuddyStarting is the id a CodeBuddy has until its first session is made.
var codeBuddyStarting = lazyre.New(`^interactive-[0-9]+$`)

func codeBuddySession(id string) bool {
	return herdrtranscript.ValidCodeBuddyID(id) && !codeBuddyStarting.MatchString(id)
}

// AskCodeBuddy asks a CodeBuddy what it does; false when it doesn't say.
func AskCodeBuddy(ctx context.Context, endpoint string) (CodeBuddyStatus, bool) {
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint+"/api/v1/status", nil)
	if err != nil {
		return CodeBuddyStatus{}, false
	}
	req.Header.Set("X-CodeBuddy-Request", "1")
	res, err := codeBuddyHTTP.Do(req)
	if err != nil {
		return CodeBuddyStatus{}, false
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil || res.StatusCode != http.StatusOK {
		return CodeBuddyStatus{}, false
	}
	var a struct {
		Data struct {
			ActiveSessionID string `json:"activeSessionId"`
			RunStatus       string `json:"runStatus"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &a) != nil || a.Data.RunStatus == "" {
		return CodeBuddyStatus{}, false
	}
	st := CodeBuddyStatus{Run: a.Data.RunStatus}
	if codeBuddySession(a.Data.ActiveSessionID) {
		st.SessionID = a.Data.ActiveSessionID
	}
	return st, true
}

// Answer keeps what the CodeBuddy pid said.
func (c *CoreCodeBuddy) Answer(pid int, endpoint string, st CodeBuddyStatus, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.answers[pid]
	if a == nil || a.endpoint != endpoint {
		return
	}
	a.failed = !ok
	if ok {
		a.at, a.status = c.Now(), st
	}
}

func (c *CoreCodeBuddy) file(pid int) (codeBuddyFile, bool) {
	path := filepath.Join(c.Dir, "sessions", strconv.Itoa(pid)+".json")
	fi, err := os.Stat(path)
	if err != nil {
		delete(c.files, pid)
		delete(c.answers, pid)
		return codeBuddyFile{}, false
	}
	mtime := mtimeOf(fi)
	if f, ok := c.files[pid]; ok && f.mtime == mtime {
		return f, true
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return codeBuddyFile{}, false
	}
	j := herdrtranscript.ParseSessionFile(string(raw))
	if j == nil {
		f, ok := c.files[pid] // being rewritten
		return f, ok
	}
	f := codeBuddyFile{mtime: mtime}
	if id, ok := strAt(j, "sessionId"); ok && codeBuddySession(id) {
		f.session = id
	}
	if e, ok := strAt(j, "endpoint"); ok {
		f.endpoint = codeBuddyEndpoint(strings.TrimSpace(e))
	}
	c.files[pid] = f
	return f, true
}

// look is the CodeBuddy of terminal t: its file, and its API's last answer
// if that still counts (nil if not). An answer too old asks again.
func (c *CoreCodeBuddy) look(t *jsonx.Object) (codeBuddyFile, *codeBuddyAnswer) {
	pid := c.PidOf(t)
	if pid == 0 {
		return codeBuddyFile{}, nil
	}
	file, ok := c.file(pid)
	if !ok || file.endpoint == "" {
		return file, nil
	}
	now := c.Now()
	a := c.answers[pid]
	if a == nil || a.endpoint != file.endpoint {
		a = &codeBuddyAnswer{endpoint: file.endpoint}
		c.answers[pid] = a
	}
	every := codeBuddyAskEvery
	if a.failed {
		every = codeBuddyRetryEvery
	}
	if a.askedAt == 0 || now-a.askedAt >= every {
		a.askedAt = now
		c.Ask(pid, file.endpoint)
	}
	if a.at == 0 || a.failed || now-a.at > codeBuddyFresh {
		return file, nil
	}
	return file, a
}

// SessionOf is the session the CodeBuddy in t is in, "" for not known.
func (c *CoreCodeBuddy) SessionOf(t *jsonx.Object) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	file, a := c.look(t)
	if a != nil && a.status.SessionID != "" {
		return a.status.SessionID
	}
	return file.session
}

// Run is what the CodeBuddy in t says it does (CodeBuddyStatus.Run) and when
// it said so, "" when it doesn't.
func (c *CoreCodeBuddy) Run(t *jsonx.Object) (string, float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, a := c.look(t); a != nil {
		return a.status.Run, a.at
	}
	return "", 0
}

// CodeBuddyTurn is a CodeBuddy's turn from its session's lines, nil when they
// say nothing of one.
func CodeBuddyTurn(lines []string) *Turn {
	for i := len(lines) - 1; i >= 0; i-- {
		j := parseLine(lines[i])
		if j == nil {
			continue
		}
		p := objOrEmpty(j.Val("providerData"))
		turn := func(state string, pending bool) *Turn {
			t := &Turn{State: state, ToolPending: pending}
			t.At, t.HasAt = numAt(j, "timestamp")
			return t
		}
		stopped := p.Has("error") || j.Val("status") == "incomplete"
		switch j.Val("type") {
		case "turn-metrics":
			return turn("done", false)
		case "function_call":
			t := turn("working", true)
			t.Asks = j.Val("name") == "AskUserQuestion"
			return t
		case "function_call_result":
			if stopped {
				return turn("done", false)
			}
			return turn("working", false)
		case "reasoning":
			return turn("working", false)
		case "message":
			switch j.Val("role") {
			case "assistant":
				return turn("done", false)
			case "user":
				if jsonx.Truthy(p.Val("skipRun")) {
					continue // a command of its own, or what one printed
				}
				return turn("working", false)
			}
		}
	}
	return nil
}
