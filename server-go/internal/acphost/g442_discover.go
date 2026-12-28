package acphost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/ai/acp"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// AgentSaidError is an error Node marks acpAgentSaid: why the agent could
// not start, or what it said when it would not, the whole answer.
type AgentSaidError struct{ Msg string }

func (e *AgentSaidError) Error() string { return e.Msg }

// AcpAgentSaid marks the error for callers that do not import this package.
func (e *AgentSaidError) AcpAgentSaid() bool { return true }

// DiscoverSession is fetchProviderModels' ACP discovery (G442): a throwaway
// agent's session/new answer, as JSON, the agent ended. Each try has
// acpInitTimeoutMs; an npx launch gets a second one after its cache is
// purged, unless the spawn itself failed. The error is what Node's catch
// reads: an *AgentSaidError, else the message (a JSON-RPC error's with its
// detail, the timeout's).
func (h *Host) DiscoverSession(ctx context.Context, l ProbeLaunch) ([]byte, error) {
	timeout := l.Timeout
	if timeout <= 0 {
		timeout = time.Duration(acpsession.AcpInitTimeoutMs(l.Launcher)) * time.Millisecond
	}
	tries := 1
	if l.Launcher == "npx" {
		tries = 2
	}
	for try := 1; ; try++ {
		b, tail, timedOut, err := h.discoverOnce(ctx, l, timeout)
		if err == nil {
			return b, nil
		}
		var spawn *acp.SpawnError
		if try >= tries || errors.As(err, &spawn) {
			return nil, discoverFailure(l.AcpCommand, err, tail, timedOut)
		}
		h.d.Log("[ACP] Discovery attempt %d failed for %q; purging npx cache and retrying: %v", try, l.AcpCommand, err)
		if l.Purge != nil {
			l.Purge()
		}
	}
}

// discoverOnce is one try: the session's answer, else the error, what the
// agent wrote to stderr, and whether the try ran out of time.
func (h *Host) discoverOnce(ctx context.Context, l ProbeLaunch, timeout time.Duration) ([]byte, string, bool, error) {
	tail := &stderrBuf{}
	var w io.Writer = tail
	if h.d.Stderr != nil {
		w = io.MultiWriter(h.d.Stderr, tail)
	}
	p := acp.NewProvider(acp.Settings{
		Command: l.Command, Args: l.Args, Env: h.mgr.LaunchEnv(l.Command, l.Args, l.APIEnv),
		Session:      jsjson.Obj("cwd", l.Cwd, "mcpServers", []any{}),
		AuthMethodID: l.AuthMethodID,
		Stderr:       w,
		Spawn:        h.d.Spawn,
	})
	defer h.mgr.DisposeLoose(&acpsession.ModelAgent{Provider: p})
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, err := p.InitSession(tctx, nil)
	if err != nil {
		timedOut := errors.Is(tctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil
		return nil, tail.String(), timedOut, err
	}
	if resp == nil {
		resp = jsjson.NewObject()
	} else {
		resp = probeDiscoveredModelCaps(tctx, p.Model(), resp)
	}
	b, err := jsjson.Marshal(resp)
	if err != nil {
		return nil, "", false, err
	}
	return b, "", false, nil
}

const (
	maxDiscoverModelProbes    = 32
	discoverModelProbeTimeout = 5 * time.Second
)

// probeDiscoveredModelCaps switches across the "model" config option's choices
// on the throwaway discovery session so every model's thinking-depth and Fast
// capabilities are known immediately on Fetch Models — not only the session's
// default model (e.g. agy acp's per-model thought_level; Discord: tangcuyu).
func probeDiscoveredModelCaps(ctx context.Context, m *acp.Model, resp *jsjson.Object) *jsjson.Object {
	if m == nil || resp == nil {
		return resp
	}
	raw, err := jsjson.Marshal(resp)
	if err != nil {
		return resp
	}
	var typed acpsession.SessionResponse
	if json.Unmarshal(raw, &typed) != nil {
		return resp
	}
	modelOpt := acpsession.FindModelConfigOption(&typed)
	if modelOpt == nil {
		return resp
	}
	configID, _ := modelOpt.ID.(string)
	if configID == "" {
		return resp
	}
	values := acpsession.OptionValues(modelOpt)
	if len(values) <= 1 {
		return resp
	}
	sid := typed.SessionID
	if sid == "" {
		sid = m.SessionID()
	}
	conn := m.Connection()
	if sid == "" || conn == nil {
		return resp
	}

	perModel := jsjson.NewObject()
	record := func(modelID string, r *acpsession.SessionResponse) {
		if modelID == "" || r == nil {
			return
		}
		entry := jsjson.NewObject()
		if efforts := acpsession.EffortValues(r); len(efforts) > 0 {
			arr := make([]any, len(efforts))
			for i, e := range efforts {
				arr[i] = e
			}
			entry.Set("effortValues", arr)
		}
		if acpsession.SupportsFast(r) {
			entry.Set("fast", true)
		}
		if acpsession.SupportsUltrafast(r) {
			entry.Set("ultrafast", true)
		}
		perModel.Set(modelID, entry)
	}

	cur, _ := modelOpt.CurrentValue.(string)
	if cur != "" {
		record(cur, &typed)
	}

	pctx, cancel := context.WithTimeout(ctx, discoverModelProbeTimeout)
	defer cancel()
	seen := map[string]bool{cur: true}
	probed := 0
	for _, val := range values {
		if val == "" || seen[val] {
			continue
		}
		seen[val] = true
		if probed >= maxDiscoverModelProbes || pctx.Err() != nil {
			break
		}
		probed++
		res, err := conn.SetSessionConfigOption(pctx, jsjson.Obj("sessionId", sid, "configId", configID, "value", val))
		if err != nil {
			var re *acp.RequestError
			if pctx.Err() != nil || (errors.As(err, &re) && re.Code == -32601) {
				break
			}
			continue
		}
		optsRaw, ok := res.Get("configOptions")
		if !ok {
			continue
		}
		b, err := jsjson.Marshal(optsRaw)
		if err != nil {
			continue
		}
		var next acpsession.SessionResponse
		if json.Unmarshal(b, &next.ConfigOptions) == nil && len(next.ConfigOptions) > 0 {
			record(val, &next)
		}
	}
	if perModel.Len() == 0 {
		return resp
	}
	out := resp.Clone()
	out.Set("_almaModelCaps", perModel)
	return out
}

// hiddenStart is acpStartupFailureText's test for an error that hides why
// the agent would not start.
var hiddenStart = lazyre.New(`Timeout:|did not respond|Unknown error`)

// discoverFailure is the discovery's last error as Node's catch sees it: a
// spawn failure as it is; an agent that exited, timed out or failed without
// saying why, what it wrote to stderr when it wrote anything.
func discoverFailure(acpCommand string, err error, stderr string, timedOut bool) error {
	var spawn *acp.SpawnError
	if errors.As(err, &spawn) {
		e := *spawn
		e.Command = acpCommand
		return &AgentSaidError{e.Error()}
	}
	var exited *acp.ExitedError
	var re *acp.RequestError
	msg := err.Error()
	switch {
	case errors.As(err, &exited):
		e := *exited
		e.Command = acpCommand
		msg = e.Error()
		if exited.Stderr != "" {
			stderr = exited.Stderr
		}
	case timedOut:
		msg = `Timeout: "` + acpCommand + `" did not respond. Make sure it is installed and working.`
	case errors.As(err, &re):
		msg = re.Detail()
	}
	if exited != nil || hiddenStart.MatchString(msg) {
		if said := acpsession.StartupErrorText(stderr); said != "" {
			return &AgentSaidError{`"` + acpCommand + `" failed to start: ` + said}
		}
	}
	return errors.New(msg)
}

// stderrBuf keeps the last 64 KB the agent wrote to stderr.
type stderrBuf struct {
	mu  sync.Mutex
	buf []byte
}

func (b *stderrBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if n := len(b.buf); n > 64<<10 {
		b.buf = append([]byte(nil), b.buf[n-64<<10:]...)
	}
	return len(p), nil
}

func (b *stderrBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
