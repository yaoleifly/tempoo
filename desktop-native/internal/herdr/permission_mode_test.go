package herdr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestParseSnapshotPermissionModeAndLaunchDefault(t *testing.T) {
	snap := ParseSnapshot(map[string]any{
		"workspaces": []any{map[string]any{"workspace_id": "w1", "label": "app"}},
		"tabs":       []any{map[string]any{"tab_id": "t1", "workspace_id": "w1", "number": float64(1)}},
		"panes": []any{
			map[string]any{"pane_id": "p1", "workspace_id": "w1", "tab_id": "t1", "agent": "claude", "permission_mode": "bypass"},
			map[string]any{"pane_id": "p2", "workspace_id": "w1", "tab_id": "t1", "agent": "codex", "permission_mode": "ask"},
			map[string]any{"pane_id": "p3", "workspace_id": "w1", "tab_id": "t1", "agent": "pi", "permission_mode": "ask"},
			map[string]any{"pane_id": "p4", "workspace_id": "w1", "tab_id": "t1", "agent": "agy", "permission_mode": "bypass"},
			map[string]any{"pane_id": "p5", "workspace_id": "w1", "tab_id": "t1", "agent": "omp", "permission_mode": "ask"},
			map[string]any{"pane_id": "p6", "workspace_id": "w1", "tab_id": "t1", "agent": "opencode", "permission_mode": "bypass"},
			map[string]any{"pane_id": "p7", "workspace_id": "w1", "tab_id": "t1", "agent": "grok", "permission_mode": "bypass"},
			map[string]any{"pane_id": "p8", "workspace_id": "w1", "tab_id": "t1", "agent": "devin", "permission_mode": "bypass"},
			map[string]any{"pane_id": "p9", "workspace_id": "w1", "tab_id": "t1", "agent": "amp", "permission_mode": "bypass"},
			map[string]any{"pane_id": "p10", "workspace_id": "w1", "tab_id": "t1"},
			map[string]any{"pane_id": "p11", "workspace_id": "w1", "tab_id": "t1", "agent": "claude", "permission_mode": "auto"},
		},
	})
	for _, tc := range []struct {
		id, want string
	}{
		{"p1", PermissionModeBypass},
		{"p2", PermissionModeAsk},
		{"p3", PermissionModeAsk},
		{"p4", PermissionModeBypass},
		{"p5", PermissionModeAsk},
		{"p6", PermissionModeBypass},
		{"p7", PermissionModeBypass},
		{"p8", PermissionModeBypass},
		{"p9", PermissionModeBypass},
		{"p10", ""},
		{"p11", PermissionModeAuto},
	} {
		if got := PanePermissionMode(*snap.FindPane(tc.id)); got != tc.want {
			t.Fatalf("%s mode = %q, want %q", tc.id, got, tc.want)
		}
	}
	cp := ChatPaneOf(snap, *snap.FindPane("p4"))
	if !cp.CanSetPermission() || cp.EffectivePermissionMode() != PermissionModeBypass {
		t.Fatalf("ChatPaneOf p4: can=%v mode=%q", cp.CanSetPermission(), cp.EffectivePermissionMode())
	}
	cpAuto := ChatPaneOf(snap, *snap.FindPane("p11"))
	if !cpAuto.CanSetPermission() || cpAuto.EffectivePermissionMode() != PermissionModeAuto {
		t.Fatalf("ChatPaneOf p11: can=%v mode=%q", cpAuto.CanSetPermission(), cpAuto.EffectivePermissionMode())
	}

	// Verify ApplyPermissionMode across all supported agents.
	for _, tc := range []struct {
		agent, mode string
		in, want    []string
	}{
		{"claude", PermissionModeAsk, []string{"--permission-mode", "auto", "--model", "opus"}, []string{"--model", "opus"}},
		{"claude", PermissionModeAsk, []string{"--permission-mode=auto", "--model", "opus"}, []string{"--model", "opus"}},
		{"claude", PermissionModeBypass, []string{"--permission-mode", "auto", "--model", "opus"}, []string{"--dangerously-skip-permissions", "--model", "opus"}},
		{"codex", PermissionModeBypass, []string{"--approve-for-me", "-c", "approval_policy=on-request", "--config=sandbox_mode=workspace-write", "-c", "model_reasoning_effort=high", "--model", "gpt-5"}, []string{"--dangerously-bypass-approvals-and-sandbox", "-c", "model_reasoning_effort=high", "--model", "gpt-5"}},
		{"codex", PermissionModeBypass, []string{"-c=features.guardian_approval=true", "--full-auto"}, []string{"--dangerously-bypass-approvals-and-sandbox"}},
		{"codex", PermissionModeAsk, []string{"--dangerously-bypass-approvals-and-sandbox", "-c", `approval_policy="never"`, "-c", "approval_policy=on-request", "--approve-for-me"}, []string{"-c", "approval_policy=on-request", "--approve-for-me"}},
		{"agy", PermissionModeBypass, []string{"--model", "m1"}, []string{"--dangerously-skip-permissions", "--model", "m1"}},
		{"agy", PermissionModeAsk, []string{"--dangerously-skip-permissions", "--mode", "auto", "--model", "m1"}, []string{"--model", "m1"}},
		{"omp", PermissionModeAsk, []string{"--auto-approve", "--model", "opus"}, []string{"--approval-mode", "always-ask", "--model", "opus"}},
		{"omp", PermissionModeBypass, []string{"--approval-mode", "always-ask", "--model", "opus"}, []string{"--auto-approve", "--model", "opus"}},
		{"pi", PermissionModeBypass, []string{"--model", "opus"}, []string{"--approve", "--model", "opus"}},
		{"pi", PermissionModeAsk, []string{"--approve", "--model", "opus"}, []string{"--model", "opus"}},
		{"opencode", PermissionModeBypass, []string{"--standalone"}, []string{"--auto", "--standalone"}},
		{"grok", PermissionModeBypass, []string{"-m", "grok-4.7"}, []string{"--always-approve", "-m", "grok-4.7"}},
		{"codebuddy", PermissionModeBypass, []string{"--model", "m1"}, []string{"--dangerously-skip-permissions", "--model", "m1"}},
		{"codebuddy", PermissionModeAsk, []string{"-y", "--model", "m1"}, []string{"--model", "m1"}},
		{"codebuddy", PermissionModeAsk, []string{"--dangerously-skip-permissions", "--effort", "high"}, []string{"--effort", "high"}},
		{"devin", PermissionModeBypass, []string{"--model", "opus"}, []string{"--permission-mode", "dangerous", "--model", "opus"}},
		{"devin", PermissionModeAsk, []string{"--permission-mode", "dangerous", "--model", "opus"}, []string{"--permission-mode", "auto", "--model", "opus"}},
		{"amp", PermissionModeBypass, []string{"-m", "high"}, []string{"--dangerously-allow-all", "-m", "high"}},
		{"gemini", PermissionModeBypass, []string{"-m", "g3"}, []string{"--yolo", "-m", "g3"}},
	} {
		if got := ApplyPermissionMode(tc.agent, tc.in, tc.mode); !slices.Equal(got, tc.want) {
			t.Errorf("ApplyPermissionMode(%q, %v, %q) = %v, want %v", tc.agent, tc.in, tc.mode, got, tc.want)
		}
	}

	launch := ParseAgentLaunch(map[string]any{
		"models":                []any{map[string]any{"id": "opus"}},
		"defaultPermissionMode": "bypass",
	})
	if launch.DefaultPermissionMode != PermissionModeBypass {
		t.Fatalf("DefaultPermissionMode = %q, want bypass", launch.DefaultPermissionMode)
	}
}

func TestPerPaneLaunchPermOverrideBeatsGlobal(t *testing.T) {
	prev := skipPermissions.Load()
	SetSkipPermissions(true)
	defer SetSkipPermissions(prev)

	var mu sync.Mutex
	var startedArgs []string
	var startedPerm string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method, _ := body["method"].(string)
		params, _ := body["params"].(map[string]any)
		w.Header().Set("Content-Type", "application/json")
		switch method {
		case "tab.create":
			_, _ = w.Write([]byte(`{"result":{"pane_id":"hc:t9"}}`))
		case "agent.start":
			mu.Lock()
			startedArgs = nil
			if raw, ok := params["args"].([]any); ok {
				for _, x := range raw {
					if s, ok := x.(string); ok {
						startedArgs = append(startedArgs, s)
					}
				}
			}
			startedPerm, _ = params["permission_mode"].(string)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"result":{"ok":true}}`))
		case "agent.prompt":
			_, _ = w.Write([]byte(`{"result":{"ok":true}}`))
		default:
			_, _ = w.Write([]byte(`{"result":{}}`))
		}
	}))
	defer srv.Close()

	store := NewStore(BackendFor(LocalHostID, srv.URL, ""))
	// Global skipPermissions is ON, but explicit "ask" keeps --dangerously-skip-permissions off.
	_, err := store.NewAgentTabPromptWithPermSteps(context.Background(), Workspace{ID: "w1"}, "", "claude", false, "hello", PermissionModeAsk, nil, "--model", "opus")
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := append([]string(nil), startedArgs...)
	gotPerm := startedPerm
	mu.Unlock()
	if !slices.Equal(got, []string{"--model", "opus"}) || gotPerm != PermissionModeAsk {
		t.Fatalf("explicit ask override args=%v perm=%q, want [--model opus] ask", got, gotPerm)
	}

	// Explicit "ask" on omp emits --approval-mode always-ask and forwards permission_mode.
	_, err = store.NewAgentTabPromptWithPermSteps(context.Background(), Workspace{ID: "w1"}, "", "omp", false, "hello", PermissionModeAsk, nil, "--model", "opus")
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got = append([]string(nil), startedArgs...)
	gotPerm = startedPerm
	mu.Unlock()
	if !slices.Equal(got, []string{"--approval-mode", "always-ask", "--model", "opus"}) || gotPerm != PermissionModeAsk {
		t.Fatalf("omp ask override args=%v perm=%q", got, gotPerm)
	}

	// Non-chat agent tab launch (NewAgentTabWithPerm) also forwards remembered permission mode.
	SetSkipPermissions(false)
	store.StartAgentWithPerm("devin", "hc:t9", PermissionModeBypass)
	mu.Lock()
	got = append([]string(nil), startedArgs...)
	gotPerm = startedPerm
	mu.Unlock()
	if !slices.Equal(got, []string{"--permission-mode", "dangerous"}) || gotPerm != PermissionModeBypass {
		t.Fatalf("StartAgentWithPerm devin bypass args=%v perm=%q", got, gotPerm)
	}
}

func TestStoreSetPermissionModePostsEndpoint(t *testing.T) {
	done := make(chan map[string]string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/herdr/permission-mode" {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			done <- body
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"result":{"session_id":"s1","permission_mode":"bypass"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	store := NewStore(BackendFor(LocalHostID, srv.URL, ""))
	p := Pane{ID: "hc:t1", Agent: "agy", SessionID: "agy-conv-1", PermissionMode: PermissionModeAsk}
	store.SetPermissionMode(p, PermissionModeBypass)

	select {
	case body := <-done:
		if body["pane_id"] != "hc:t1" || body["mode"] != "bypass" || body["session_id"] != "agy-conv-1" {
			t.Fatalf("unexpected request body: %v", body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for POST /api/herdr/permission-mode")
	}

	// Switching a Claude pane in observed "auto" mode to "ask" must fire the endpoint.
	pAuto := Pane{ID: "hc:t2", Agent: "claude", SessionID: "c-1", PermissionMode: PermissionModeAuto}
	store.SetPermissionMode(pAuto, PermissionModeAsk)
	select {
	case body := <-done:
		if body["pane_id"] != "hc:t2" || body["mode"] != "ask" || body["session_id"] != "c-1" {
			t.Fatalf("unexpected auto->ask request body: %v", body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for auto->ask POST /api/herdr/permission-mode")
	}
}
