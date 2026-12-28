package acpsession

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/acp"
	"github.com/yetone/alma/server-go/ai/jsjson"
)

// setStoppedPromptWait makes the wait after Stop short enough for a test.
func setStoppedPromptWait(t *testing.T, d time.Duration) {
	old := stoppedPromptWait
	stoppedPromptWait = d
	t.Cleanup(func() { stoppedPromptWait = old })
}

// The agent ends the stopped prompt a moment after session/cancel: the next
// message goes to that same agent, which still has the conversation.
func TestStopResumeKeepsAnAgentThatStops(t *testing.T) {
	r := newRig(t)
	r.m.d.CancelGrace = -1
	old := r.session("chat")
	started, finish, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		_, _ = r.m.Prompt(context.Background(), old, "old", func() (any, error) { close(started); <-finish; return nil, nil })
	}()
	<-started
	old.Guard.Cancel()
	time.AfterFunc(100*time.Millisecond, func() { close(finish) })
	if next := r.session("chat"); next != old {
		t.Fatal("an agent that ended its stopped prompt was replaced")
	}
	<-done
}

func TestStopResumeReplacesDrainingSession(t *testing.T) {
	setStoppedPromptWait(t, 20*time.Millisecond)
	for _, soft := range []bool{false, true} {
		t.Run(map[bool]string{false: "stop", true: "steer"}[soft], func(t *testing.T) {
			r := newRig(t)
			r.m.d.CancelGrace = -1
			r.m.d.ClaudeExecutableEnv = func(string, []string, map[string]*string) map[string]string {
				return map[string]string{"CLAUDE_CODE_EXECUTABLE": "/pinned/claude"}
			}
			old := r.session("chat")
			started, finish, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			go func() {
				defer close(done)
				_, _ = r.m.Prompt(context.Background(), old, "old", func() (any, error) { close(started); <-finish; return nil, nil })
			}()
			<-started
			defer func() { close(finish); <-done }()
			if soft {
				old.Guard.SoftCancel()
			} else {
				old.Guard.Cancel()
			}
			next := r.session("chat")
			if soft {
				if next != old {
					t.Fatal("steering unnecessarily replaced a healthy session")
				}
				return
			}
			if next == old {
				t.Fatal("Stop reused a session with its cancelled prompt still draining")
			}
			r.mu.Lock()
			last := r.spawns[len(r.spawns)-1]
			r.mu.Unlock()
			if last.Env["CLAUDE_CODE_EXECUTABLE"] != "/pinned/claude" {
				t.Fatal("replacement lost the executable override")
			}
		})
	}
}

func TestStopResumeReplacesClosedTransport(t *testing.T) {
	r := newRig(t)
	var proc *acp.AgentProcess
	r.m.d.Spawn = ModelSpawn(ModelSpawnOptions{Spawn: func(command string, args []string, cwd string, env []string, stderr io.Writer) (*acp.AgentProcess, error) {
		a := &pipeAgent{ready: make(chan struct{}), params: make(map[string]*jsjson.Object)}
		p, err := a.spawn(command, args, cwd, env, stderr)
		proc = p
		return p, err
	}})
	old := r.session("chat")
	if r.session("chat") != old {
		t.Fatal("unopened session was replaced")
	}
	model := r.m.Wire(old, UpdateHooks{})
	t.Cleanup(model.ForceCleanup)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := model.EnsureConnected(ctx, nil); err != nil {
		t.Fatal(err)
	}
	proc.Kill()
	select {
	case <-model.Connection().Done():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	next := r.session("chat")
	if next == old {
		t.Fatal("closed ACP connection was reused")
	}
	fresh := r.m.Wire(next, UpdateHooks{})
	t.Cleanup(fresh.ForceCleanup)
	if err := fresh.EnsureConnected(ctx, nil); err != nil {
		t.Fatal(err)
	}
}

func TestStopResumeLateSettlementKeepsNewTurnFile(t *testing.T) {
	r := newRig(t)
	old := r.session("chat")
	started, finish, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		_, _ = r.m.Prompt(context.Background(), old, "old", func() (any, error) { close(started); <-finish; return nil, nil })
	}()
	<-started
	next := r.session("chat", SessionConfig{Command: "codex-acp", Cwd: "/new"})
	r.mu.Lock()
	r.ctxTurn = [2]string{"chat", "new-message"}
	r.mu.Unlock()
	_, _ = r.m.Prompt(context.Background(), next, "new", func() (any, error) {
		close(finish)
		<-done
		r.mu.Lock()
		writes := r.writes[next.TurnFile]
		last := writes[len(writes)-1]
		r.mu.Unlock()
		if last.MessageID != "new-message" {
			t.Errorf("old settlement overwrote the replacement's turn file: %+v", last)
		}
		return nil, nil
	})
}

func TestStopResumeLateCancelKeepsReplacement(t *testing.T) {
	r := newRig(t)
	old := r.session("chat")
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	r.m.d.Log = func(format string, _ ...any) {
		if strings.Contains(format, "Agent kept running after session/cancel") {
			close(entered)
			<-release
		}
	}
	go func() { defer close(done); r.m.hooks(old).OnCancelIgnored() }()
	<-entered
	next := r.session("chat", SessionConfig{Command: "codex-acp", Cwd: "/new"})
	close(release)
	<-done
	if r.m.Get("chat", "p") != next {
		t.Fatal("late old cancellation removed the replacement session")
	}
	if len(r.disposedKeys()) != 1 {
		t.Fatal("late cancellation disposed an already replaced session again")
	}
}

func TestStopResumeRetiredPromptDoesNotRun(t *testing.T) {
	r := newRig(t)
	old := r.session("chat")
	r.session("chat", SessionConfig{Command: "codex-acp", Cwd: "/new"})
	called := false
	_, err := r.m.Prompt(context.Background(), old, "old", func() (any, error) { called = true; return nil, nil })
	if called || err == nil {
		t.Fatal("a retired session started another prompt")
	}
}
