package herdr

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// An agent only the login shell's PATH knows (a server systemd or launchd
// started), and one whose own interpreter is only there (npm's
// `#!/usr/bin/env node`), are found and asked for their models (Discord: jym).
func TestAgentCommandOnTheLoginPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts stand in for the agents")
	}
	t.Setenv("HOME", t.TempDir())
	bin := t.TempDir()
	for name, text := range map[string]string{
		"alma-t-agent":  "#!/bin/sh\necho \"models of $1\"\n",
		"alma-t-interp": "#!/bin/sh\nexec /bin/sh \"$@\"\n",
		"alma-t-fails":  "#!/bin/sh\necho no >&2\nexit 3\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// On the server's own PATH, its interpreter not.
	own := t.TempDir()
	if err := os.WriteFile(filepath.Join(own, "alma-t-npm"), []byte("#!/usr/bin/env alma-t-interp\necho \"npm models\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", own+string(os.PathListSeparator)+os.Getenv("PATH"))

	was := agentLoginEnv.Load()
	defer agentLoginEnv.Store(was)
	agentLoginEnv.Store(nil)
	if _, err := runAgentCommand("", "alma-t-agent", "x"); err == nil {
		t.Fatal("found without the login shell's PATH")
	}
	asked := 0
	SetAgentLoginEnv(func(context.Context) []string {
		asked++
		return []string{"LANG=C", "PATH=/usr/bin" + string(os.PathListSeparator) + bin}
	})
	if out, err := runAgentCommand("", "alma-t-agent", "omp"); err != nil || strings.TrimSpace(out) != "models of omp" {
		t.Fatalf("on the login shell's PATH: %q %v", out, err)
	}
	if out, err := runAgentCommand("", "alma-t-npm"); err != nil || strings.TrimSpace(out) != "npm models" {
		t.Fatalf("an interpreter on the login shell's PATH: %q %v", out, err)
	}
	if asked != 2 {
		t.Fatalf("asked the login shell %d times, want 2", asked)
	}
	// One that starts and fails isn't run a second time.
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := runAgentCommand("", "alma-t-fails"); err == nil || asked != 2 {
		t.Fatalf("a failing agent: err %v, asked %d times", err, asked)
	}
	out, err := runAgentCommand("", "alma-t-nowhere")
	if p := listProblemOf("alma-t-nowhere", nil, out, err); p == nil || p.Code != "missing" {
		t.Fatalf("an agent that is nowhere: %+v", p)
	}
}
