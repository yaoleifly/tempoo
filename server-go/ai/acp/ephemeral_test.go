package acp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
)

// codexInit is codex-acp's initialize answer, with the ephemeral capability
// of 2.17 when can.
func codexInit(can bool) *jsjson.Object {
	init := agentInit("@agentclientprotocol/codex-acp", true)
	if can {
		caps, _ := mustGet(init, "agentCapabilities").(*jsjson.Object)
		sc, _ := mustGet(caps, "sessionCapabilities").(*jsjson.Object)
		sc.Set("_meta", jsjson.Obj("ephemeral", jsjson.NewObject()))
	}
	return init
}

func TestEphemeralSessionParams(t *testing.T) {
	for _, tc := range []struct {
		name     string
		init     *jsjson.Object
		s        Settings
		meta     string
		reported bool
	}{
		{"off", codexInit(true), Settings{}, "null", false},
		{"on", codexInit(true), Settings{Ephemeral: true}, `{"codex":{"ephemeral":true}}`, true},
		{"on, the session's other _meta kept", codexInit(true), Settings{Ephemeral: true, Session: jsjson.Obj("cwd", "/work",
			"_meta", jsjson.Obj("keep", true, "codex", jsjson.Obj("x", 1)))}, `{"keep":true,"codex":{"x":1,"ephemeral":true}}`, true},
		{"on, an adapter before 2.17", codexInit(false), Settings{Ephemeral: true}, "null", false},
		{"on, another agent", agentInit("gemini-cli", false), Settings{Ephemeral: true}, "null", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newFakeAgent()
			a.initResult = tc.init
			tc.s.SystemPromptAppend = true
			m := agyModel(t, a, tc.s)
			defer m.ForceCleanup()
			streamTurn(t, m, sysTurn("You are Alma.", userMsg("hi")))
			if got := jsjson.MarshalString(mustGet(a.params(MethodSessionNew), "_meta")); got != tc.meta {
				t.Errorf("_meta %s, want %s", got, tc.meta)
			}
			if m.Ephemeral() != tc.reported {
				t.Errorf("Ephemeral() = %v", m.Ephemeral())
			}
		})
	}
}

// The settings' own _meta is not written to: the next session is built from
// the same settings.
func TestSetEphemeralCopies(t *testing.T) {
	meta := jsjson.Obj("codex", jsjson.Obj("x", 1))
	p := jsjson.Obj("_meta", meta)
	setEphemeral(p)
	if got := jsjson.MarshalString(meta); got != `{"codex":{"x":1}}` {
		t.Fatalf("changed the source: %s", got)
	}
}

// Codex refuses a new system prompt for a session it doesn't save ("Changing
// systemPrompt requires a persisted session"): the session keeps the one it
// has, and the changed one is neither sent nor put inline.
func TestEphemeralSessionKeepsItsSystemPrompt(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	sysNow = func() time.Time { return now }
	defer func() { sysNow = time.Now }()
	a := newFakeAgent()
	a.initResult = codexInit(true)
	a.onLoad = func(*fakeAgent, string, *jsjson.Object) (any, error) {
		return nil, errors.New("Changing systemPrompt requires a persisted session")
	}
	m := agyModel(t, a, Settings{SystemPromptAppend: true, Ephemeral: true})
	defer m.ForceCleanup()
	streamTurn(t, m, sysTurn("Monday", userMsg("one")))
	now = now.Add(SystemPromptResendInterval)
	streamTurn(t, m, sysTurn("Tuesday", userMsg("two")))
	if countMethod(a, MethodSessionNew) != 1 || countMethod(a, MethodSessionResume) != 0 {
		t.Fatalf("methods %v", a.methods())
	}
	if got := lastPrompt(a); got != `[{"type":"text","text":"two"}]` {
		t.Fatalf("prompt %s", got)
	}
}

// A session a restarted agent resumes was saved, whatever is asked now.
func TestResumedSessionIsNotEphemeral(t *testing.T) {
	a := newFakeAgent()
	a.initResult = codexInit(true)
	m := agyModel(t, a, Settings{SystemPromptAppend: true, Ephemeral: true, ResumeSessionID: "old"})
	defer m.ForceCleanup()
	if _, err := m.InitSession(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if !m.Resumed() || m.Ephemeral() {
		t.Fatalf("resumed %v ephemeral %v", m.Resumed(), m.Ephemeral())
	}
}
