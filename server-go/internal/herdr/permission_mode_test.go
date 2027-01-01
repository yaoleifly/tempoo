package herdr

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func TestPermissionModeDetectionAndApply(t *testing.T) {
	for _, agent := range []string{"claude", "codex", "agy", "pi", "omp", "opencode", "gemini", "grok", "devin", "amp", "codebuddy"} {
		if !SupportsPermissionMode(agent) {
			t.Fatalf("expected %q to support permission mode", agent)
		}
	}
	if SupportsPermissionMode("bash") || SupportsPermissionMode("") {
		t.Fatal("shell/empty should not support permission mode")
	}

	cases := []struct {
		agent string
		argv  []string
		want  string
	}{
		{"claude", []string{"/Users/u/.local/share/claude/versions/2.1.316", "--model", "opus"}, PermissionModeAsk},
		{"claude", []string{"claude", "--dangerously-skip-permissions", "--resume", "s1"}, PermissionModeBypass},
		{"claude", []string{"claude", "--permission-mode", "bypassPermissions"}, PermissionModeBypass},
		{"claude", []string{"claude", "--permission-mode=dontAsk"}, PermissionModeBypass},
		{"claude", []string{"claude", "--permission-mode", "auto"}, PermissionModeAuto},
		{"claude", []string{"claude", "--permission-mode=auto"}, PermissionModeAuto},
		{"claude", []string{"claude", "-y"}, PermissionModeAsk},
		{"codebuddy", []string{"node", "/usr/local/bin/codebuddy", "--model", "hy4"}, PermissionModeAsk},
		{"codebuddy", []string{"codebuddy", "-y"}, PermissionModeBypass},
		{"codebuddy", []string{"codebuddy", "--dangerously-skip-permissions"}, PermissionModeBypass},
		{"codebuddy", []string{"codebuddy", "--permission-mode", "auto"}, PermissionModeAuto},
		{"claude", []string{"claude", "--permission-mode", "auto", "--dangerously-skip-permissions"}, PermissionModeBypass},
		{"claude", []string{"claude", "--permission-mode", "plan"}, PermissionModeAsk},
		{"codex", []string{"codex", "-m", "gpt-5"}, PermissionModeAsk},
		{"codex", []string{"codex", "--dangerously-bypass-approvals-and-sandbox"}, PermissionModeBypass},
		{"codex", []string{"codex", "--yolo"}, PermissionModeBypass},
		{"codex", []string{"codex", "-a", "never"}, PermissionModeBypass},
		{"codex", []string{"codex", "-c", `approval_policy="never"`}, PermissionModeBypass},
		{"codex", []string{"codex", "--config=approval_policy=never"}, PermissionModeBypass},
		{"codex", []string{"codex", "-c", "approval_policy=auto"}, PermissionModeAsk},
		{"codex", []string{"codex", "--approve-for-me"}, PermissionModeAsk},
		{"agy", []string{"agy", "--model", "gemini-4-neon"}, PermissionModeAsk},
		{"agy", []string{"agy", "--dangerously-skip-permissions", "--resume", "c1"}, PermissionModeBypass},
		{"agy", []string{"agy", "--mode", "auto"}, PermissionModeBypass},
		{"agy", []string{"agy", "--mode=plan"}, PermissionModeAsk},
		{"omp", []string{"omp", "--model", "opus"}, PermissionModeBypass},
		{"omp", []string{"omp", "--auto-approve"}, PermissionModeBypass},
		{"omp", []string{"omp", "--yolo"}, PermissionModeBypass},
		{"omp", []string{"omp", "--approval-mode", "yolo"}, PermissionModeBypass},
		{"omp", []string{"omp", "--approval-mode", "always-ask"}, PermissionModeAsk},
		{"omp", []string{"omp", "--approval-mode=write"}, PermissionModeAsk},
		{"pi", []string{"pi", "--model", "opus"}, PermissionModeAsk},
		{"pi", []string{"pi", "--approve", "--model", "opus"}, PermissionModeBypass},
		{"pi", []string{"pi", "-a"}, PermissionModeBypass},
		{"pi", []string{"pi", "--no-approve"}, PermissionModeAsk},
		{"opencode", []string{"opencode", "--standalone"}, PermissionModeAsk},
		{"opencode", []string{"opencode", "--auto", "--session", "s1"}, PermissionModeBypass},
		{"grok", []string{"grok", "-m", "grok-4.7"}, PermissionModeAsk},
		{"grok", []string{"grok", "--always-approve"}, PermissionModeBypass},
		{"grok", []string{"grok", "--permission-mode", "bypassPermissions"}, PermissionModeBypass},
		{"grok", []string{"grok", "--permission-mode=plan"}, PermissionModeAsk},
		{"devin", []string{"devin", "--model", "opus"}, PermissionModeAsk},
		{"devin", []string{"devin", "--permission-mode", "dangerous"}, PermissionModeBypass},
		{"devin", []string{"devin", "--permission-mode=auto"}, PermissionModeAsk},
		{"amp", []string{"amp", "-m", "high"}, PermissionModeAsk},
		{"amp", []string{"amp", "--dangerously-allow-all"}, PermissionModeBypass},
		{"gemini", []string{"gemini", "-m", "gemini-3-pro"}, PermissionModeAsk},
		{"gemini", []string{"gemini", "--yolo"}, PermissionModeBypass},
		{"gemini", []string{"gemini", "-y"}, PermissionModeBypass},
		{"gemini", []string{"gemini", "--approval-mode=yolo"}, PermissionModeBypass},
		{"gemini", []string{"gemini", "--approval-mode", "default"}, PermissionModeAsk},
		{"bash", []string{"bash"}, ""},
	}
	for _, tc := range cases {
		if got := PermissionModeFromArgv(tc.agent, tc.argv); got != tc.want {
			t.Errorf("PermissionModeFromArgv(%q, %v) = %q, want %q", tc.agent, tc.argv, got, tc.want)
		}
	}

	applyCases := []struct {
		agent string
		in    []string
		mode  string
		want  []string
	}{
		{"claude", []string{"--model", "opus"}, PermissionModeBypass, []string{"--dangerously-skip-permissions", "--model", "opus"}},
		{"claude", []string{"--dangerously-skip-permissions", "--model", "opus", "--permission-mode", "bypassPermissions"}, PermissionModeAsk, []string{"--model", "opus"}},
		{"claude", []string{"--permission-mode", "auto", "--model", "opus"}, PermissionModeAsk, []string{"--model", "opus"}},
		{"claude", []string{"--permission-mode=auto", "--model", "opus"}, PermissionModeBypass, []string{"--dangerously-skip-permissions", "--model", "opus"}},
		{"claude", []string{"--permission-mode", "plan", "--model", "opus"}, PermissionModeAsk, []string{"--permission-mode", "plan", "--model", "opus"}},
		{"codex", []string{"-m", "gpt-5", "--full-auto", "--approve-for-me", "-a", "on-request", "-s", "workspace-write"}, PermissionModeBypass, []string{"--dangerously-bypass-approvals-and-sandbox", "-m", "gpt-5"}},
		{"codex", []string{"-m", "gpt-5", "-c", "approval_policy=auto", "--config=sandbox_mode=workspace-write", "-c", "features.guardian_approval=true", "-c", "model=o3"}, PermissionModeBypass, []string{"--dangerously-bypass-approvals-and-sandbox", "-m", "gpt-5", "-c", "model=o3"}},
		{"codex", []string{"-c=approval_policy=auto", "--config", "sandbox_mode=read-only", "-c=features.guardian_approval=true", "--config=model=gpt-5"}, PermissionModeBypass, []string{"--dangerously-bypass-approvals-and-sandbox", "--config=model=gpt-5"}},
		{"codex", []string{"--dangerously-bypass-approvals-and-sandbox", "--yolo", "-a", "never", "-c", "approval_policy=never", "-c", "model=o3", "-m", "gpt-5"}, PermissionModeAsk, []string{"-c", "model=o3", "-m", "gpt-5"}},
		{"agy", []string{"--model", "m1", "--mode", "plan"}, PermissionModeBypass, []string{"--dangerously-skip-permissions", "--model", "m1"}},
		{"agy", []string{"--dangerously-skip-permissions", "--mode", "auto", "--model", "m1"}, PermissionModeAsk, []string{"--model", "m1"}},
		{"agy", []string{"--dangerously-skip-permissions", "--mode", "plan", "--model", "m1"}, PermissionModeAsk, []string{"--mode", "plan", "--model", "m1"}},
		{"omp", []string{"--model", "opus", "--approval-mode", "always-ask"}, PermissionModeBypass, []string{"--auto-approve", "--model", "opus"}},
		{"omp", []string{"--auto-approve", "--yolo", "--model", "opus"}, PermissionModeAsk, []string{"--approval-mode", "always-ask", "--model", "opus"}},
		{"omp", []string{"--approval-mode", "write", "--model", "opus"}, PermissionModeAsk, []string{"--approval-mode", "write", "--model", "opus"}},
		{"pi", []string{"--model", "opus"}, PermissionModeBypass, []string{"--approve", "--model", "opus"}},
		{"pi", []string{"--approve", "--model", "opus"}, PermissionModeAsk, []string{"--model", "opus"}},
		{"opencode", []string{"--standalone"}, PermissionModeBypass, []string{"--auto", "--standalone"}},
		{"opencode", []string{"--auto", "--standalone"}, PermissionModeAsk, []string{"--standalone"}},
		{"grok", []string{"-m", "grok-4.7", "--permission-mode", "default"}, PermissionModeBypass, []string{"--always-approve", "-m", "grok-4.7"}},
		{"grok", []string{"--always-approve", "--permission-mode=bypassPermissions", "-m", "grok-4.7"}, PermissionModeAsk, []string{"-m", "grok-4.7"}},
		{"devin", []string{"--model", "opus", "--permission-mode", "auto"}, PermissionModeBypass, []string{"--permission-mode", "dangerous", "--model", "opus"}},
		{"devin", []string{"--permission-mode", "dangerous", "--model", "opus"}, PermissionModeAsk, []string{"--permission-mode", "auto", "--model", "opus"}},
		{"devin", []string{"--permission-mode", "smart", "--model", "opus"}, PermissionModeAsk, []string{"--permission-mode", "smart", "--model", "opus"}},
		{"amp", []string{"-m", "high"}, PermissionModeBypass, []string{"--dangerously-allow-all", "-m", "high"}},
		{"amp", []string{"--dangerously-allow-all", "-m", "high"}, PermissionModeAsk, []string{"-m", "high"}},
		{"gemini", []string{"-m", "g3", "--approval-mode", "default"}, PermissionModeBypass, []string{"--yolo", "-m", "g3"}},
		{"gemini", []string{"-y", "--yolo", "--approval-mode=yolo", "-m", "g3"}, PermissionModeAsk, []string{"-m", "g3"}},
	}
	for _, tc := range applyCases {
		if got := ApplyPermissionMode(tc.agent, tc.in, tc.mode); !slices.Equal(got, tc.want) {
			t.Errorf("ApplyPermissionMode(%q, %v, %q) = %v, want %v", tc.agent, tc.in, tc.mode, got, tc.want)
		}
	}

	// Pi local permission state file round-trip.
	home := t.TempDir()
	WritePiPermissionMode(home, "hc:t12", PermissionModeAsk)
	if got := ReadPiPermissionMode(home, "hc:t12"); got != PermissionModeAsk {
		t.Fatalf("ReadPiPermissionMode ask: got %q", got)
	}
	if got := ReadPiPermissionMode(home, "t12"); got != PermissionModeAsk {
		t.Fatalf("ReadPiPermissionMode raw addr: got %q", got)
	}
	WritePiPermissionMode(home, "hc:t12", PermissionModeBypass)
	if got := ReadPiPermissionMode(home, "hc:t12"); got != PermissionModeBypass {
		t.Fatalf("ReadPiPermissionMode bypass: got %q", got)
	}
	// Remote addresses ("box/t1") do not write local files.
	WritePiPermissionMode(home, "hc:box/t1", PermissionModeAsk)
	if got := ReadPiPermissionMode(home, "hc:box/t1"); got != "" {
		t.Fatalf("remote pi perm should be empty, got %q", got)
	}
}

func TestCodexExplicitPermissionConfigFlags(t *testing.T) {
	explicit := [][]string{
		{"-c", "approval_policy=auto"},
		{"-c=approval_policy=on-request"},
		{"--config", "sandbox_mode=workspace-write"},
		{"--config=sandbox_mode=workspace-write"},
		{"-c", "features.guardian_approval=true"},
		{"--config=features.guardian_approval=true"},
		{"-c", "  APPROVAL_POLICY = auto "},
		{"--approve-for-me"},
	}
	for _, args := range explicit {
		if !HasExplicitPermissionFlag("codex", args) {
			t.Errorf("HasExplicitPermissionFlag(codex, %v) = false, want true", args)
		}
		if got := withSkipPermissions("codex", args); !slices.Equal(got, args) {
			t.Errorf("withSkipPermissions(codex, %v) = %v, want unchanged", args, got)
		}
	}

	nonExplicit := [][]string{
		{"-c", "model=o3"},
		{"--config=model_reasoning_effort=high"},
		{"--", "-c", "approval_policy=auto"},
		{"--", "--approve-for-me"},
	}
	for _, args := range nonExplicit {
		if HasExplicitPermissionFlag("codex", args) {
			t.Errorf("HasExplicitPermissionFlag(codex, %v) = true, want false", args)
		}
		want := append([]string{"--dangerously-bypass-approvals-and-sandbox"}, args...)
		if got := withSkipPermissions("codex", args); !slices.Equal(got, want) {
			t.Errorf("withSkipPermissions(codex, %v) = %v, want %v", args, got, want)
		}
	}
}

func TestSleepSetPermissionModeAndRoute(t *testing.T) {
	dir := t.TempDir()
	sl := NewHerdrSleep(filepath.Join(dir, "sleeping.json"), nil)
	for _, tc := range []struct {
		pane, agent string
		args        []string
	}{
		{"hc:t1", "claude", []string{"--model", "opus"}},
		{"hc:t2", "agy", []string{"--model", "m1"}},
		{"hc:t3", "pi", []string{"--model", "opus"}},
		{"hc:t4", "omp", []string{"--model", "opus"}},
	} {
		sl.Add(obj(
			"pane_id", tc.pane,
			"tab_id", "hc:tab-"+tc.pane,
			"workspace_id", "hc:ws1",
			"agent", tc.agent,
			"agent_session", obj("agent", tc.agent, "kind", "id", "value", "sess-"+tc.agent),
			"args", strs(tc.args),
			"cwd", "/tmp",
			"terminal_title", "Fix",
			"slept_at", float64(1000),
			"asleep", true,
		))
	}
	if got := sl.PermissionMode("hc:t1"); got != PermissionModeAsk {
		t.Fatalf("claude sleeping initial mode: got %q, want ask", got)
	}
	if got := sl.PermissionMode("hc:t2"); got != PermissionModeAsk {
		t.Fatalf("agy sleeping initial mode: got %q, want ask", got)
	}
	if got := sl.PermissionMode("hc:t3"); got != PermissionModeBypass {
		t.Fatalf("pi unflagged sleeping initial mode: got %q, want bypass", got)
	}
	if got := sl.PermissionMode("hc:t4"); got != PermissionModeBypass {
		t.Fatalf("omp unflagged sleeping initial mode: got %q, want bypass", got)
	}

	s := &Service{
		Hub: func(context.Context, string, *jsonx.Object) (*jsonx.Object, bool, error) {
			return obj(), true, nil
		},
		Runtime: &Runtime{Sleep: sl},
	}
	reg := router.New("")
	s.Register(reg)

	req := httptest.NewRequest(http.MethodPost, "/api/herdr/permission-mode", strings.NewReader(`{"pane_id":"hc:t1","mode":"bypass"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	if err := s.permissionModeRoute(w, req, []byte(`{"pane_id":"hc:t1","mode":"bypass"}`), false); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"permission_mode":"bypass"`) || !strings.Contains(w.Body.String(), `"sleeping":true`) {
		t.Fatalf("unexpected route response: %d %s", w.Code, w.Body.String())
	}
	if got := sl.PermissionMode("hc:t1"); got != PermissionModeBypass {
		t.Fatalf("sleeping updated mode: got %q, want bypass", got)
	}

	// Switch sleeping pi and omp to ask.
	if ok, err := sl.SetPermissionMode("hc:t3", PermissionModeAsk); err != nil || !ok {
		t.Fatalf("pi sleeping -> ask: ok=%v err=%v", ok, err)
	}
	if got := sl.PermissionMode("hc:t3"); got != PermissionModeAsk {
		t.Fatalf("pi sleeping mode after ask: got %q, want ask", got)
	}
	if ok, err := sl.SetPermissionMode("hc:t4", PermissionModeAsk); err != nil || !ok {
		t.Fatalf("omp sleeping -> ask: ok=%v err=%v", ok, err)
	}
	if got := sl.PermissionMode("hc:t4"); got != PermissionModeAsk {
		t.Fatalf("omp sleeping mode after ask: got %q, want ask", got)
	}
	if got := strsOf(sl.Get("hc:t4").Val("args")); !slices.Equal(got, []string{"--approval-mode", "always-ask", "--model", "opus"}) {
		t.Fatalf("omp sleeping args after ask: %v", got)
	}

	// Switch claude back to ask.
	updated, err := sl.SetPermissionMode("hc:t1", PermissionModeAsk)
	if err != nil || !updated {
		t.Fatalf("set back to ask: updated=%v err=%v", updated, err)
	}
	if got := sl.PermissionMode("hc:t1"); got != PermissionModeAsk {
		t.Fatalf("sleeping back to ask: got %q, want ask", got)
	}
	if got := strsOf(sl.Get("hc:t1").Val("args")); !slices.Equal(got, []string{"--model", "opus"}) {
		t.Fatalf("sleeping args after ask: %v", got)
	}
}

func TestPermissionModeRouteLiveRestartAndFreshPane(t *testing.T) {
	for _, tc := range []struct {
		name     string
		agent    string
		session  string
		argv     []any
		mode     string
		wantArgs []string
	}{
		{
			name:     "claude auto -> ask",
			agent:    "claude",
			session:  "claude-sess-auto",
			argv:     []any{"claude", "--permission-mode", "auto", "--model", "opus"},
			mode:     "ask",
			wantArgs: []string{"--model", "opus", "--resume", "claude-sess-auto"},
		},
		{
			name:     "claude auto -> bypass",
			agent:    "claude",
			session:  "claude-sess-auto",
			argv:     []any{"claude", "--permission-mode=auto", "--model", "opus"},
			mode:     "bypass",
			wantArgs: []string{"--dangerously-skip-permissions", "--model", "opus", "--resume", "claude-sess-auto"},
		},
		{
			name:     "codex fresh pane -> bypass",
			agent:    "codex",
			argv:     []any{"codex", "-m", "gpt-5"},
			mode:     "bypass",
			wantArgs: []string{"--dangerously-bypass-approvals-and-sandbox", "-m", "gpt-5"},
		},
		{
			name:     "agy with session -> bypass",
			agent:    "agy",
			session:  "agy-conv-1",
			argv:     []any{"agy", "--model", "gemini-4-neon"},
			mode:     "bypass",
			wantArgs: []string{"--dangerously-skip-permissions", "--model", "gemini-4-neon", "--resume", "agy-conv-1"},
		},
		{
			name:     "pi with session -> ask",
			agent:    "pi",
			session:  "pi-sess-1",
			argv:     []any{"pi", "--approve", "--model", "opus"},
			mode:     "ask",
			wantArgs: []string{"--model", "opus", "--session", "pi-sess-1"},
		},
		{
			name:     "omp with session -> ask",
			agent:    "omp",
			session:  "omp-sess-1",
			argv:     []any{"omp", "--auto-approve", "--model", "opus"},
			mode:     "ask",
			wantArgs: []string{"--approval-mode", "always-ask", "--model", "opus", "--resume", "omp-sess-1"},
		},
		{
			name:     "opencode with fallback session -> bypass",
			agent:    "opencode",
			session:  "oc-sess-1",
			argv:     []any{"opencode", "--standalone"},
			mode:     "bypass",
			wantArgs: []string{"--auto", "--standalone", "--session", "oc-sess-1"},
		},
		{
			name:     "grok with session -> bypass",
			agent:    "grok",
			session:  "grok-sess-1",
			argv:     []any{"grok", "-m", "grok-4.7"},
			mode:     "bypass",
			wantArgs: []string{"--always-approve", "-m", "grok-4.7", "--resume", "grok-sess-1"},
		},
		{
			name:     "devin fresh -> bypass",
			agent:    "devin",
			argv:     []any{"devin", "--model", "opus"},
			mode:     "bypass",
			wantArgs: []string{"--permission-mode", "dangerous", "--model", "opus"},
		},
		{
			name:     "amp fresh -> bypass",
			agent:    "amp",
			argv:     []any{"amp", "-m", "high"},
			mode:     "bypass",
			wantArgs: []string{"--dangerously-allow-all", "-m", "high"},
		},
		{
			name:     "gemini with session -> bypass",
			agent:    "gemini",
			session:  "gem-1",
			argv:     []any{"gemini", "-m", "gemini-3-pro"},
			mode:     "bypass",
			wantArgs: []string{"--yolo", "-m", "gemini-3-pro", "--resume", "gem-1"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHub()
			gets, procs := 0, 0
			f.calls["pane.get"] = func(*jsonx.Object) (any, *jsonx.Object) {
				gets++
				pane := map[string]any{"pane_id": "hc:t2", "agent": tc.agent, "foreground_cwd": "/tmp"}
				if tc.session != "" && tc.agent != "opencode" {
					pane["agent_session"] = map[string]any{"agent": tc.agent, "kind": "id", "value": tc.session}
				}
				switch gets {
				case 1:
					return map[string]any{"pane": pane}, nil
				case 2:
					return map[string]any{"pane": map[string]any{"pane_id": "hc:t2", "agent": nil, "foreground_cwd": "/tmp"}}, nil
				}
				return map[string]any{"pane": pane}, nil
			}
			f.calls["pane.process_info"] = func(*jsonx.Object) (any, *jsonx.Object) {
				procs++
				if procs == 1 {
					return map[string]any{"process_info": map[string]any{
						"shell_pid":                   10.0,
						"foreground_process_group_id": 20.0,
						"foreground_processes": []any{
							map[string]any{"pid": 20.0, "argv": tc.argv, "cwd": "/tmp"},
						},
					}}, nil
				}
				return map[string]any{"process_info": map[string]any{
					"shell_pid":                   10.0,
					"foreground_process_group_id": 10.0,
					"foreground_processes":        []any{},
				}}, nil
			}
			f.calls["pane.send_keys"] = func(*jsonx.Object) (any, *jsonx.Object) { return nil, nil }
			f.calls["pane.send_text"] = func(*jsonx.Object) (any, *jsonx.Object) { return nil, nil }
			var startedArgs []string
			var startedPerm string
			f.calls["agent.start"] = func(p *jsonx.Object) (any, *jsonx.Object) {
				startedArgs = strsOf(p.Val("args"))
				startedPerm, _ = p.Val("permission_mode").(string)
				return map[string]any{}, nil
			}
			reg, _ := hubReg(f)
			body := `{"pane_id":"hc:t2","mode":"` + tc.mode + `"`
			if tc.agent == "opencode" && tc.session != "" {
				body += `,"session_id":"` + tc.session + `"`
			}
			body += `}`
			got := routetest.Obj(t, reg, "POST", "/api/herdr/permission-mode", body, 200)
			if mode, _ := val(objOf(got.Val("result")), "permission_mode").(string); mode != tc.mode {
				t.Fatalf("unexpected response: %s", js(got))
			}
			if !slices.Equal(startedArgs, tc.wantArgs) {
				t.Fatalf("started args = %v, want %v", startedArgs, tc.wantArgs)
			}
			if startedPerm != tc.mode {
				t.Fatalf("started permission_mode = %q, want %q", startedPerm, tc.mode)
			}
		})
	}
}

func TestClaudeAutoPermissionDetectionAndFencing(t *testing.T) {
	if ParsePermissionMode("auto") != "" {
		t.Fatalf("ParsePermissionMode(auto) should reject non-writable mode")
	}
	if ParseObservedPermissionMode("AUTO") != PermissionModeAuto {
		t.Fatalf("ParseObservedPermissionMode(AUTO) = %q, want auto", ParseObservedPermissionMode("AUTO"))
	}
	if got := ClaudePermissionModeFromRaw("auto"); got != PermissionModeAuto {
		t.Fatalf("ClaudePermissionModeFromRaw(auto) = %q, want auto", got)
	}
	if got := ClaudePermissionModeFromRaw("bypassPermissions"); got != PermissionModeBypass {
		t.Fatalf("ClaudePermissionModeFromRaw(bypassPermissions) = %q, want bypass", got)
	}
	if got := ClaudePermissionModeFromRaw("default"); got != PermissionModeAsk {
		t.Fatalf("ClaudePermissionModeFromRaw(default) = %q, want ask", got)
	}

	// Settings layers: user -> project -> local -> managed.
	tmp := t.TempDir()
	configDir := filepath.Join(tmp, "home", ".claude")
	projectDir := filepath.Join(tmp, "proj")
	managedFile := filepath.Join(tmp, "managed-settings.json")
	write := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(configDir, "settings.json"), `{"permissions":{"defaultMode":"auto"}}`)
	if got := ClaudeSettingsPermissionMode(configDir, projectDir, managedFile); got != PermissionModeAuto {
		t.Fatalf("user settings defaultMode=auto: got %q", got)
	}
	write(filepath.Join(projectDir, ".claude", "settings.json"), `{"permissions":{"defaultMode":"default"}}`)
	if got := ClaudeSettingsPermissionMode(configDir, projectDir, managedFile); got != PermissionModeAsk {
		t.Fatalf("project override defaultMode=default: got %q", got)
	}
	write(filepath.Join(projectDir, ".claude", "settings.local.json"), `{"permissions":{"defaultMode":"auto"}}`)
	if got := ClaudeSettingsPermissionMode(configDir, projectDir, managedFile); got != PermissionModeAuto {
		t.Fatalf("local override defaultMode=auto: got %q", got)
	}
	write(managedFile, `{"permissions":{"defaultMode":"bypassPermissions"}}`)
	if got := ClaudeSettingsPermissionMode(configDir, projectDir, managedFile); got != PermissionModeBypass {
		t.Fatalf("managed override defaultMode=bypassPermissions: got %q", got)
	}

	// Sleeping Claude pane with --permission-mode auto preserves auto mode.
	sl := NewHerdrSleep(filepath.Join(tmp, "sleeping.json"), nil)
	sl.Add(obj(
		"pane_id", "hc:t9",
		"tab_id", "hc:t9",
		"workspace_id", "hc:w1",
		"agent", "claude",
		"agent_session", obj("agent", "claude", "kind", "id", "value", "sess-auto"),
		"args", []any{"--permission-mode", "auto", "--model", "opus"},
		"cwd", projectDir,
		"slept_at", 1.0,
		"asleep", true,
	))
	if got := sl.PermissionMode("hc:t9"); got != PermissionModeAuto {
		t.Fatalf("sleeping claude --permission-mode auto: got %q, want auto", got)
	}

	// PaneExtras passes through "auto".
	ex := PaneExtras{Asleep: sl, PermissionMode: func(string, *jsonx.Object) string { return PermissionModeAuto }}
	pane := obj("pane_id", "hc:t9", "agent", "claude")
	out := ex.Extras("hc:t9", pane)
	if out == nil || out.Val("permission_mode") != PermissionModeAuto {
		t.Fatalf("PaneExtras.Extras auto: got %s", js(out))
	}

	// Live Claude transcript detection + post-switch fencing in Runtime.
	home := filepath.Join(tmp, "userhome")
	sessID := "11111111-2222-3333-4444-555555555555"
	trFile := filepath.Join(home, ".claude", "projects", herdrtranscript.ClaudeProjectDir(projectDir), sessID+".jsonl")
	write(trFile, strings.Join([]string{
		`{"type":"user","permissionMode":"default","message":{"role":"user","content":"hi"}}`,
		`{"type":"permission-mode","permissionMode":"auto"}`,
		`{"type":"user","isSidechain":true,"permissionMode":"default","message":{"role":"user","content":"sub"}}`,
	}, "\n")+"\n")

	readers := &PaneReaders{
		Home:   home,
		Getenv: func(string) string { return "" },
		Now:    func() float64 { return 1000 },
	}
	rt := &Runtime{
		Sources: &PaneSources{Readers: readers},
		o:       RuntimeOptions{Home: home},
	}
	livePane := obj(
		"pane_id", "hc:t1",
		"agent", "claude",
		"foreground_cwd", projectDir,
		"agent_session", obj("agent", "claude", "kind", "id", "value", sessID),
	)
	if got := rt.panePermissionMode("hc:t1", livePane); got != PermissionModeAuto {
		t.Fatalf("live claude transcript auto: got %q, want auto", got)
	}

	// Switching to bypass fences the stale pre-restart "auto" line in the transcript.
	st, err := os.Stat(trFile)
	if err != nil {
		t.Fatal(err)
	}
	rt.holdMu.Lock()
	rt.permHints = map[string]panePermHint{
		"hc:t1": {mode: PermissionModeBypass, file: trFile, minOffset: st.Size()},
	}
	rt.holdMu.Unlock()
	if got := rt.panePermissionMode("hc:t1", livePane); got != PermissionModeBypass {
		t.Fatalf("fenced bypass after switching from auto: got %q, want bypass", got)
	}

	// Appending a new post-restart Shift+Tab permission-mode record unblocks detection.
	f, err := os.OpenFile(trFile, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"permission-mode","permissionMode":"auto"}` + "\n"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(trFile, future, future)
	if got := rt.panePermissionMode("hc:t1", livePane); got != PermissionModeAuto {
		t.Fatalf("post-restart Shift+Tab auto: got %q, want auto", got)
	}
}
