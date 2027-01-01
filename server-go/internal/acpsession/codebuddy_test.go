package acpsession

import (
	"reflect"
	"runtime"
	"testing"
)

// TestCodeBuddyLaunch: CodeBuddy Code serves ACP itself (`codebuddy --acp`)
// and reads a key pasted on the provider (X: @wsyfree).
func TestCodeBuddyLaunch(t *testing.T) {
	if runtime.GOOS != "windows" {
		ClearAcpProbeCaches()
		t.Cleanup(ClearAcpProbeCaches)
		r := fakeHost(t, map[string]string{"PATH": t.TempDir()}).ResolveAcpLaunch("codebuddy", nil)
		if r.Launcher != "npx" || !reflect.DeepEqual(r.Args, []string{"-y", "@tencent-ai/codebuddy-code@latest", "--acp"}) {
			t.Errorf("not installed: %+v", r)
		}
	}
	env := AcpAgentKeyEnv("codebuddy", " ck-1 ")
	if len(env) != 1 || env["CODEBUDDY_API_KEY"] == nil || *env["CODEBUDDY_API_KEY"] != "ck-1" {
		t.Errorf("key env: %v", env)
	}
	if AcpAgentKeyEnv("codebuddy", " ") != nil {
		t.Error("a blank key is no key")
	}
}

// TestPermissionToolName: CodeBuddy's request has no title and no kind, only
// its own name for the tool.
func TestPermissionToolName(t *testing.T) {
	for _, c := range []struct{ call, want string }{
		{`{"title":"Bash","kind":"execute"}`, "Bash"},
		{`{"toolCallId":"call_2","rawInput":{"command":"ls"},"_meta":{"codebuddy.ai/toolName":"Bash"}}`, "Bash"},
		{`{"toolCallId":"call_4","rawInput":{"file_path":"w.txt"},"_meta":{"codebuddy.ai/toolName":"Write"}}`, "Write"},
		{`{"kind":"edit","_meta":{"codebuddy.ai/toolName":3}}`, "edit"},
		{`{"_meta":null}`, "Unknown Tool"},
	} {
		if got := PermissionToolName(toPlain(jobj(t, c.call))); got != c.want {
			t.Errorf("%s: %q, want %q", c.call, got, c.want)
		}
	}
}
