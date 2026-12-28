package acp

import (
	"context"
	"io"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
)

// fakeAgent is an in-process ACP agent. Its prompt answer is scripted per
// test; every request and notification it receives is recorded.
type fakeAgent struct {
	conn  *Connection
	ready chan struct{} // closed once conn is set

	mu       sync.Mutex
	received []*jsjson.Object // {method, params}
	cancels  chan string
	// onPrompt runs session/prompt; it returns the PromptResponse.
	onPrompt func(ctx context.Context, a *fakeAgent, params *jsjson.Object) (any, error)
	// newSession answers session/new (default {sessionId: "sess-1"}).
	newSession func(params *jsjson.Object) any
	// onLoad answers session/load and session/resume (default {}).
	onLoad     func(a *fakeAgent, method string, params *jsjson.Object) (any, error)
	onSetMode  func(params *jsjson.Object) (any, error)
	initResult any
}

func newFakeAgent() *fakeAgent {
	return &fakeAgent{cancels: make(chan string, 8), ready: make(chan struct{})}
}

func (a *fakeAgent) record(method string, params any) {
	a.mu.Lock()
	a.received = append(a.received, jsjson.Obj("method", method, "params", params))
	a.mu.Unlock()
}

// methods lists the methods received, in order.
func (a *fakeAgent) methods() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, r := range a.received {
		out = append(out, r.GetString("method"))
	}
	return out
}

// params is the last params received for method.
func (a *fakeAgent) params(method string) *jsjson.Object {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := len(a.received) - 1; i >= 0; i-- {
		if a.received[i].GetString("method") == method {
			p, _ := mustGet(a.received[i], "params").(*jsjson.Object)
			return p
		}
	}
	return nil
}

func (a *fakeAgent) serve(r io.Reader, w io.Writer) {
	conn := NewConnection(r, w, func(ctx context.Context, method string, params any) (any, error) {
		<-a.ready
		a.record(method, params)
		p, _ := params.(*jsjson.Object)
		switch method {
		case MethodInitialize:
			if a.initResult != nil {
				return a.initResult, nil
			}
			return jsjson.Obj("protocolVersion", 1, "agentCapabilities", jsjson.Obj("loadSession", true), "authMethods", []any{}), nil
		case MethodSessionNew:
			if a.newSession != nil {
				return a.newSession(p), nil
			}
			return jsjson.Obj("sessionId", "sess-1"), nil
		case MethodSessionLoad, MethodSessionResume:
			if a.onLoad != nil {
				return a.onLoad(a, method, p)
			}
			if method == MethodSessionResume {
				return jsjson.NewObject(), nil
			}
			return nil, nil
		case MethodSessionSetMode:
			if a.onSetMode != nil {
				return a.onSetMode(p)
			}
			return jsjson.NewObject(), nil
		case MethodAuthenticate, MethodSessionSetModel, MethodSessionSetConfigOption, MethodSessionClose:
			return jsjson.NewObject(), nil
		case MethodSessionPrompt:
			if a.onPrompt != nil {
				return a.onPrompt(ctx, a, p)
			}
			return jsjson.Obj("stopReason", "end_turn"), nil
		}
		return nil, MethodNotFound(method)
	}, func(ctx context.Context, method string, params any) error {
		a.record(method, params)
		if method == MethodSessionCancel {
			p, _ := params.(*jsjson.Object)
			a.cancels <- p.GetString("sessionId")
			return nil
		}
		return MethodNotFound(method)
	})
	a.conn = conn
	close(a.ready)
}

// update sends a session/update notification.
func (a *fakeAgent) update(sessionID string, update *jsjson.Object) {
	_ = a.conn.SendNotification(MethodSessionUpdate, jsjson.Obj("sessionId", sessionID, "update", update))
}

// spawn is a Settings.Spawn that runs a on in-process pipes.
func (a *fakeAgent) spawn(t *testing.T) SpawnFunc {
	return func(command string, args []string, cwd string, env []string, stderr io.Writer) (*AgentProcess, error) {
		toAgentR, toAgentW := io.Pipe()
		fromAgentR, fromAgentW := io.Pipe()
		a.serve(toAgentR, fromAgentW)
		var once sync.Once
		return &AgentProcess{
			Stdout: fromAgentR,
			Stdin:  toAgentW,
			PID:    4242,
			Kill: func() error {
				once.Do(func() {
					toAgentR.Close()
					fromAgentW.Close()
				})
				return nil
			},
		}, nil
	}
}

func text(s string) *jsjson.Object { return jsjson.Obj("type", "text", "text", s) }

// TestMain doubles as a stdio fake agent for the spawn test.
func TestMain(m *testing.M) {
	if os.Getenv("ACP_FAKE_AGENT") == "1" {
		a := newFakeAgent()
		a.onPrompt = func(ctx context.Context, a *fakeAgent, p *jsjson.Object) (any, error) {
			sid := p.GetString("sessionId")
			cwd, _ := os.Getwd()
			a.update(sid, jsjson.Obj("sessionUpdate", "agent_message_chunk", "content", text("env="+os.Getenv("ACP_FAKE_VALUE")+" cwd="+cwd)))
			return jsjson.Obj("stopReason", "end_turn"), nil
		}
		a.serve(os.Stdin, os.Stdout)
		select {
		case <-a.conn.Done():
		case <-time.After(30 * time.Second):
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}
