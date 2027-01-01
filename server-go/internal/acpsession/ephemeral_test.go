package acpsession

import (
	"reflect"
	"testing"
)

// ephAgent is a sidAgent that says whether its session is saved.
type ephAgent struct {
	*sidAgent
	ephemeral bool
}

func (a *ephAgent) SessionEphemeral() bool { return a.ephemeral }

// ephemeralRig spawns agents that keep a session in memory only when asked
// and can (codex-acp 2.17).
func ephemeralRig(t *testing.T, can bool) *mgrRig {
	r := resumeRig(t)
	spawn := r.m.d.Spawn
	r.m.d.Spawn = func(req SpawnRequest) (Agent, error) {
		a, err := spawn(req)
		if err != nil {
			return nil, err
		}
		return &ephAgent{sidAgent: a.(*sidAgent), ephemeral: can && req.Config.Ephemeral && req.ResumeSessionID == ""}, nil
	}
	return r
}

func codexCfg(ephemeral bool) SessionConfig {
	return SessionConfig{Command: "codex-acp", Cwd: "/w", Ephemeral: ephemeral}
}

// Switched mid-chat, the thread gets a new session; left alone it keeps its
// own.
func TestEphemeralSwitchRecreates(t *testing.T) {
	r := ephemeralRig(t, true)
	a := r.session("t1", codexCfg(false))
	if r.session("t1", codexCfg(false)) != a {
		t.Fatal("recreated with nothing changed")
	}
	b := r.session("t1", codexCfg(true))
	if a == b || !reflect.DeepEqual(r.disposedKeys(), []string{"t1:p"}) {
		t.Fatal("switched on: same session")
	}
	if r.session("t1", codexCfg(true)) != b {
		t.Fatal("recreated with nothing changed")
	}
	if r.session("t1", codexCfg(false)) == b {
		t.Fatal("switched off: same session")
	}
}

func TestEphemeralSessionIsNotParked(t *testing.T) {
	r := ephemeralRig(t, true)
	r.session("t1", codexCfg(true))
	r.advance(AcpIdleTTL)
	r.m.ReapIdle(r.m.d.Now())
	if id := r.m.Parked("t1:p"); id != "" {
		t.Fatalf("parked %q, which ended with its process", id)
	}
	r.session("t1", codexCfg(true))
	if got := r.spawns[1].ResumeSessionID; got != "" {
		t.Fatalf("resumes %q", got)
	}
}

// An older adapter saved the session all the same: it goes on as before.
func TestEphemeralUnsupportedStillResumes(t *testing.T) {
	r := ephemeralRig(t, false)
	r.session("t1", codexCfg(true))
	r.advance(AcpIdleTTL)
	r.m.ReapIdle(r.m.d.Now())
	r.session("t1", codexCfg(true))
	if got := r.spawns[1].ResumeSessionID; got != "agent-sess-1" {
		t.Fatalf("resumes %q", got)
	}
}

// Switched on while the thread's saved session was parked: not resumed, or
// the chat would go on being written to its old record.
func TestEphemeralSwitchForgetsSavedSession(t *testing.T) {
	r := ephemeralRig(t, true)
	r.session("t1", codexCfg(false))
	r.advance(AcpIdleTTL)
	r.m.ReapIdle(r.m.d.Now())
	r.session("t1", codexCfg(true))
	if got := r.spawns[1].ResumeSessionID; got != "" {
		t.Fatalf("resumes %q", got)
	}
}

func TestProviderSettingsEphemeral(t *testing.T) {
	for _, on := range []bool{false, true} {
		if got := ProviderSettings(SpawnRequest{Command: "codex-acp", Config: codexCfg(on)}, ModelSpawnOptions{}).Ephemeral; got != on {
			t.Errorf("%v: %v", on, got)
		}
	}
}

func TestEphemeralFromSettings(t *testing.T) {
	for _, c := range []struct {
		in               string
		chats, scheduled bool
	}{
		{`{}`, false, false},
		{`{"chat":{}}`, false, false},
		{`{"chat":{"codexEphemeralChats":true}}`, true, false},
		{`{"chat":{"codexEphemeralScheduled":true}}`, false, true},
		{`{"chat":{"codexEphemeralChats":true,"codexEphemeralScheduled":true}}`, true, true},
		{`{"chat":{"codexEphemeralChats":"true","codexEphemeralScheduled":1}}`, false, false},
		{`junk`, false, false},
	} {
		chats, scheduled := EphemeralFromSettings([]byte(c.in))
		if chats != c.chats || scheduled != c.scheduled {
			t.Errorf("%s: %v %v", c.in, chats, scheduled)
		}
	}
}
