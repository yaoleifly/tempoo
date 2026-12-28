package herdr

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)
func TestCoreAgentOfGrokVersionedAndAlias(t *testing.T) {
	term := jsonx.NewObject()
	fg := jsonx.NewObject()
	fg.Set("argv", []any{"/Users/robin/.grok/downloads/grok-1.0.112-macos-aarch64"})
	term.Set("foreground", fg)
	if got := CoreAgentOf(term); got != "grok" {
		t.Fatalf("versioned grok binary = %q, want grok", got)
	}
	term2 := jsonx.NewObject()
	st := jsonx.NewObject()
	st.Set("app", "grok-build")
	term2.Set("status", st)
	if got := CoreAgentOf(term2); got != "grok" {
		t.Fatalf("grok-build status = %q, want grok", got)
	}
}

// Hermes's launcher is Python run with the code that imports its CLI, so no
// word of the command is called hermes (X: @0x0000001b).
func TestCoreAgentOfHermesLauncher(t *testing.T) {
	code := "import sys\nimport hermes_bootstrap\nfrom hermes_cli.main import main\nsys.exit(main())"
	for _, c := range []struct {
		argv []any
		want string
	}{
		{[]any{"/Users/u/.hermes/hermes-agent/venv/bin/python3", "-I", "-c", code, "--yolo"}, "hermes"},
		{[]any{"python3", "-m", "hermes_cli.main"}, "hermes"},
		{[]any{`C:\Users\u\.hermes\bin\hermes.exe`}, "hermes"},
		{[]any{"python3", "-c", "print(1)", "hermes_cli"}, ""},
		{[]any{"python3", "-m", "http.server"}, ""},
	} {
		term, fg := jsonx.NewObject(), jsonx.NewObject()
		fg.Set("argv", c.argv)
		term.Set("foreground", fg)
		if got := CoreAgentOf(term); got != c.want {
			t.Errorf("%q = %q, want %q", c.argv, got, c.want)
		}
	}
}

func TestRemoteMachineGrokDiscoverAndMirror(t *testing.T) {
	id := "01a1b70d-7cc4-7351-a208-4d06a7d8693f"
	encProj := url.PathEscape("/private/var/tmp/proj")
	remoteChat := "/Users/robin/.grok/sessions/" + encProj + "/" + id + "/chat_history.jsonl"
	chatBytes := []byte(`{"type":"user","content":"<user_query>\nhello remote grok\n</user_query>"}` + "\n" +
		`{"type":"assistant","content":"hi from remote"}` + "\n")

	if !strings.Contains(LookScriptWithGrok(nil, nil, false, true), "chat_history.jsonl") {
		t.Fatal("LookScriptWithGrok(grok=true) missing chat_history.jsonl scan")
	}
	if strings.Contains(LookScript(nil, nil, false), "chat_history.jsonl") {
		t.Fatal("default LookScript should stay unchanged when grok=false")
	}

	exec := func(machine, line string, timeoutS int) (MachineResult, error) {
		switch {
		case strings.Contains(line, "chat_history.jsonl") && strings.Contains(line, "find "):
			out := fmt.Sprintf("now 1800000000\nhome /Users/robin\nreal /Users/robin\ntmp /private/tmp\nG 1799999995 123 %s\n", remoteChat)
			return MachineResult{Code: 0, Stdout: []byte(out)}, nil
		case strings.Contains(line, "ls -t"):
			return MachineResult{Code: 0, Stdout: []byte("N " + remoteChat + "\n")}, nil
		case strings.Contains(line, "chat_history.jsonl") && strings.Contains(line, "wc -c"):
			out := append([]byte(fmt.Sprintf("%d\n", len(chatBytes))), chatBytes...)
			return MachineResult{Code: 0, Stdout: out}, nil
		default:
			return MachineResult{Code: 3}, nil
		}
	}

	now := 1_800_000_000_000.0
	m := NewRemoteMachine("mac2", exec, t.TempDir(), func() float64 { return now }, nil)
	m.RefreshWithGrok(nil, nil, false, true)
	got := m.GrokSession("/var/tmp/proj", now-10_000)
	if got != id {
		t.Fatalf("GrokSession = %q, want %q", got, id)
	}
	if gotOld := m.GrokSession("/var/tmp/proj", now); gotOld != "" {
		t.Fatalf("GrokSession with future since = %q, want empty", gotOld)
	}
	mirrored, err := m.Mirror("grok", id, "")
	if err != nil || mirrored == "" {
		t.Fatalf("Mirror(grok) = (%q, %v)", mirrored, err)
	}
	raw, err := os.ReadFile(mirrored)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "hello remote grok") || !strings.Contains(string(raw), "hi from remote") {
		t.Fatalf("unexpected mirrored grok transcript: %s", string(raw))
	}
}

func TestRenderRepaintScreenREP(t *testing.T) {
	res, err := RenderRepaintScreen("─\x1b[5bX", 20, 0, 5)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "──────X" {
		t.Fatalf("CSI b REP text = %q, want ──────X", res.Text)
	}
}

// A Grok whose agent host runs its sessions writes them elsewhere, in one file
// each (X: @CyBrainSpark).
func TestRemoteMachineGrokAgentHostSession(t *testing.T) {
	id := "01a1b70d-7cc4-7351-a208-4d06a7d8693f"
	child := "01a1b70d-7cc4-7351-a208-4d06a7d86940"
	dir := "/Users/robin/.grok/agent-host/projects/private-var-tmp-my-proj/agent-transcripts/" + id
	remoteChat := dir + "/" + id + ".jsonl"
	chatBytes := []byte(`{"role":"user","message":{"content":[{"type":"text","text":"<user_query>\nhello remote grok\n</user_query>"}]}}` + "\n" +
		`{"role":"assistant","message":{"content":[{"type":"text","text":"hi from remote"}]}}` + "\n")
	var copied []string
	exec := func(machine, line string, timeoutS int) (MachineResult, error) {
		switch {
		case strings.Contains(line, "/agent-host/projects") && strings.Contains(line, "find "):
			return MachineResult{Stdout: []byte("now 1800000000\nhome /Users/robin\nreal /Users/robin\ntmp /private/tmp\n" +
				"G 1799999995 123 " + remoteChat + "\n" +
				"G 1799999999 123 " + dir + "/subagents/" + child + ".jsonl\n" +
				"G 1799999999 123 " + dir + "/other.jsonl\n")}, nil
		case strings.Contains(line, "ls -t"):
			if !strings.Contains(line, `"$g"/agent-host/projects/*/agent-transcripts/`+id+"/"+id+".jsonl") {
				t.Errorf("the new place isn't looked in: %s", line)
			}
			return MachineResult{Stdout: []byte("N " + remoteChat + "\n")}, nil
		case strings.Contains(line, "wc -c"):
			copied = append(copied, line)
			return MachineResult{Stdout: append([]byte(fmt.Sprintf("%d\n", len(chatBytes))), chatBytes...)}, nil
		}
		return MachineResult{Code: 3}, nil
	}
	now := 1_800_000_000_000.0
	m := NewRemoteMachine("mac2", exec, t.TempDir(), func() float64 { return now }, nil)
	m.RefreshWithGrok(nil, nil, false, true)
	if got := m.GrokSession("/var/tmp/my.proj", now-10_000); got != id {
		t.Fatalf("GrokSession = %q, want %q", got, id)
	}
	if got := m.GrokSession("/var/tmp/my", now-10_000); got != "" {
		t.Fatalf("another folder's session was taken: %q", got)
	}
	mirrored, err := m.Mirror("grok", id, "")
	if err != nil || mirrored == "" {
		t.Fatalf("Mirror(grok) = (%q, %v)", mirrored, err)
	}
	raw, err := os.ReadFile(mirrored)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(raw); !strings.Contains(s, "hello remote grok") || !strings.Contains(s, "hi from remote") || strings.Contains(s, "user_query") {
		t.Fatalf("unexpected copy: %s", s)
	}
	for _, line := range copied {
		if strings.Contains(line, "rewind_points") {
			t.Fatalf("a file this place doesn't have was asked for: %s", line)
		}
	}
}
