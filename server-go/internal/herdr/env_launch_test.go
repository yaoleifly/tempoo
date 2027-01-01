package herdr

import (
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestSanitizeAgentEnv(t *testing.T) {
	in := jsonx.NewObject()
	in.Set("CUDA_VISIBLE_DEVICES", "0")
	in.Set("PORT", "3101")
	in.Set("LD_PRELOAD", "/evil.so")
	in.Set("DYLD_INSERT_LIBRARIES", "/evil.dylib")
	in.Set("PATH", "/tmp")
	in.Set("BAD-KEY", "1")
	in.Set("NEWLINE", "a\nb")

	got := sanitizeAgentEnv(in)
	if len(got) != 2 || got["CUDA_VISIBLE_DEVICES"] != "0" || got["PORT"] != "3101" {
		t.Fatalf("unexpected sanitized env: %+v", got)
	}
}

func TestWithEnvVarsShells(t *testing.T) {
	env := map[string]string{"CUDA_VISIBLE_DEVICES": "1", "PORT": "3102"}
	sh := withEnvVars("zsh", "claude --model opus", env)
	if sh != "CUDA_VISIBLE_DEVICES='1' PORT='3102' claude --model opus" && sh != "CUDA_VISIBLE_DEVICES=1 PORT=3102 claude --model opus" {
		t.Fatalf("unexpected zsh command: %s", sh)
	}
	csh := withEnvVars("csh", "claude", env)
	if !strings.HasPrefix(csh, "env CUDA_VISIBLE_DEVICES=") {
		t.Fatalf("unexpected csh command: %s", csh)
	}
	pwsh := withEnvVars("pwsh", "claude", env)
	if !strings.Contains(pwsh, "$env:CUDA_VISIBLE_DEVICES='1'") || !strings.Contains(pwsh, "finally") {
		t.Fatalf("unexpected pwsh command: %s", pwsh)
	}
}
