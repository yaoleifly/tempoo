package acpsession

import (
	"context"
	"runtime"
	"testing"

	"github.com/yetone/alma/server-go/ai/jsjson"
)

// xiaoyumuxi: 200K set on a Claude Code model, the bundled Claude Code
// ignored it and the thread grew to 305,922 tokens. Past the set window
// the next prompt is preceded by /compact.
func TestCompactGuardReadsWindowAndContext(t *testing.T) {
	str := func(s string) *string { return &s }
	for in, want := range map[string]int{"200000": 200000, "200k": 200000, "1M": 1000000, " 150_000 ": 150000} {
		if w, ok := CompactWindowOf(map[string]*string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": str(in)}); !ok || w != want {
			t.Fatalf("%q → %d %v", in, w, ok)
		}
	}
	for _, in := range []string{"auto", "", "12"} {
		if _, ok := CompactWindowOf(map[string]*string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": str(in)}); ok {
			t.Fatalf("%q read as a window", in)
		}
	}
	if _, ok := CompactWindowOf(nil); ok {
		t.Fatal("no env read as a window")
	}
	if u, ok := UsedOf(map[string]any{"sessionUpdate": "usage_update", "used": 305922.0}); !ok || u != 305922 {
		t.Fatalf("used = %d %v", u, ok)
	}
	if u, ok := UsedOf(map[string]any{"sessionUpdate": "usage_update", "used": 0.0}); !ok || u != 0 {
		t.Fatal("0 after compacting is not kept")
	}
	if !CompactDue(305922, 200000) || !CompactDue(180000, 200000) || CompactDue(150000, 200000) || CompactDue(1, 0) {
		t.Fatal("due at 90% of the window")
	}

	s := &Session{Config: SessionConfig{APIProviderEnv: map[string]*string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": str("200000")}}}
	if s.compactDueFor(s.Config) {
		t.Fatal("due before the agent reported its context")
	}
	s.noteContextUsed(map[string]any{"sessionUpdate": "usage_update", "used": 305922.0})
	if !s.compactDueFor(s.Config) {
		t.Fatal("not due at 305,922 of 200K")
	}
	s.noteContextUsed(map[string]any{"sessionUpdate": "usage_update", "used": 40000.0})
	if s.compactDueFor(s.Config) {
		t.Fatal("due after compacting")
	}
	s.Config.APIProviderEnv = nil
	s.noteContextUsed(map[string]any{"sessionUpdate": "usage_update", "used": 305922.0})
	if s.compactDueFor(s.Config) {
		t.Fatal("due with no window set")
	}
}

func TestCompactFirstSendsCompactUnderTheGuard(t *testing.T) {
	m := NewManager(ManagerDeps{Host: Host{GOOS: runtime.GOOS, Home: t.TempDir(), Getenv: func(string) string { return "" }}, TurnDir: t.TempDir()})
	s := &Session{Key: "k", Agent: &mgrAgent{}, TurnFile: TurnFilePath("k", t.TempDir())}
	s.Guard = NewTurnGuard(m.hooks(s), -1)
	m.sessions[s.Key] = s
	var sent []string
	send := func(sid, text string) (*jsjson.Object, error) {
		sent = append(sent, sid+" "+text)
		return jsjson.Obj("stopReason", "end_turn"), nil
	}
	if !m.compactFirst(context.Background(), s, send, "s1", "/compact") {
		t.Fatal("a live turn was taken for stopped")
	}
	if len(sent) != 1 || sent[0] != "s1 /compact" {
		t.Fatalf("sent = %v", sent)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if m.compactFirst(ctx, s, send, "s1", "/compact") {
		t.Fatal("a stopped turn still sends its prompt")
	}
}

// xiaoyumuxi: Antigravity read 362,688 of a 256,000 window set on its
// model; only Claude Code was ever held to it. Every agent is now: its own
// compact command when it advertises one, else a fresh session.
func TestCompactWindowHeldForEveryAgent(t *testing.T) {
	if w, ok := CompactWindowFor(SessionConfig{CompactWindow: 256000}); !ok || w != 256000 {
		t.Fatalf("window %d %v", w, ok)
	}
	if _, ok := CompactWindowFor(SessionConfig{CompactWindow: 12}); ok {
		t.Fatal("an implausible window held")
	}
	if CompactCommand(true, nil) != "/compact" ||
		CompactCommand(false, []AvailableCommand{{Name: "review"}, {Name: "compact"}}) != "/compact" ||
		CompactCommand(false, []AvailableCommand{{Name: "/compress"}}) != "/compress" ||
		CompactCommand(false, []AvailableCommand{{Name: "review"}}) != "" {
		t.Fatal("compact command")
	}

	s := &Session{Config: SessionConfig{Command: "agy", CompactWindow: 256000}}
	s.noteContextUsed(map[string]any{"sessionUpdate": "usage_update", "used": 362688.0})
	if s.compactCommand() != "" || !s.needsFresh(s.Config) {
		t.Fatal("an agent with no compact command is not started afresh")
	}
	s.availableCommands = []AvailableCommand{{Name: "compress"}}
	if s.compactCommand() != "/compress" || s.needsFresh(s.Config) {
		t.Fatalf("advertised /compress: %q", s.compactCommand())
	}
}

func TestOverWindowAgentStartsAfreshNotResumed(t *testing.T) {
	r := resumeRig(t)
	cfg := SessionConfig{Command: "agy", Cwd: "/w", CompactWindow: 256000}
	s := r.session("t1", cfg)
	s.noteContextUsed(map[string]any{"sessionUpdate": "usage_update", "used": 100000.0})
	if r.session("t1", cfg) != s {
		t.Fatal("recreated under the window")
	}
	s.noteContextUsed(map[string]any{"sessionUpdate": "usage_update", "used": 362688.0})
	fresh := r.session("t1", cfg)
	if fresh == s || len(r.spawns) != 2 || r.spawns[1].ResumeSessionID != "" {
		t.Fatalf("not a fresh session: spawns %+v", r.spawns)
	}
	// A reaped one past the window is not parked for resuming either.
	fresh.noteContextUsed(map[string]any{"sessionUpdate": "usage_update", "used": 362688.0})
	r.advance(AcpIdleTTL)
	r.m.ReapIdle(r.m.d.Now())
	if r.m.Parked("t1:p") != "" {
		t.Fatal("parked past the window")
	}
}

// After Alma compacts the thread, the agent still holds the long history:
// the next turn starts it afresh (not resumed), and a failed read keeps it.
func TestAlmaCompactionStartsAfresh(t *testing.T) {
	r := resumeRig(t)
	mark, ok := "", true
	r.m.d.CompactionMark = func(string) (string, bool) { return mark, ok }
	cfg := SessionConfig{Command: "agy", Cwd: "/w"}
	s := r.session("t1", cfg)
	if r.session("t1", cfg) != s {
		t.Fatal("recreated without a compaction")
	}
	mark, ok = "t1--compaction-1", false
	if r.session("t1", cfg) != s {
		t.Fatal("a failed read recreated the agent")
	}
	ok = true
	fresh := r.session("t1", cfg)
	if fresh == s || len(r.spawns) != 2 || r.spawns[1].ResumeSessionID != "" {
		t.Fatalf("not a fresh session: spawns %+v", r.spawns)
	}
	if r.session("t1", cfg) != fresh {
		t.Fatal("recreated twice for one compaction")
	}
	// One reaped before a compaction is not resumed after it.
	r.advance(AcpIdleTTL)
	r.m.ReapIdle(r.m.d.Now())
	if r.m.Parked("t1:p") == "" {
		t.Fatal("not parked")
	}
	mark = "t1--compaction-2"
	r.session("t1", cfg)
	if r.spawns[len(r.spawns)-1].ResumeSessionID != "" {
		t.Fatal("resumed across a compaction")
	}
}
