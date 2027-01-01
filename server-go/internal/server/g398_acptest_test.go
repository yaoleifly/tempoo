package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// TestG398ACPTestLaunch: an ACP provider's test launch is testProvider's
// acpOptions — the linked provider's key for Claude Code and Codex,
// ~/.codex/auth.json for an unlinked Codex, another agent's auth method,
// the user's env, the server's folder.
func TestG398ACPTestLaunch(t *testing.T) {
	acpsession.ClearAcpProbeCaches()
	t.Cleanup(acpsession.ClearAcpProbeCaches)
	home, bin := t.TempDir(), t.TempDir()
	host := acpsession.Host{GOOS: runtime.GOOS, Home: home, Getenv: func(k string) string {
		if k == "PATH" || k == "Path" {
			return bin
		}
		return ""
	}}
	ctx := context.Background()
	obj := func(s string) *jsonx.Object {
		t.Helper()
		v, err := jsonx.Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		o, _ := jsonx.AsObject(v)
		return o
	}
	linked := map[string]*jsonx.Object{
		"an":    obj(`{"id":"an","apiKey":"sk-test-a","baseURL":""}`),
		"oa":    obj(`{"id":"oa","apiKey":"sk-test-o","baseURL":"https://example.invalid/v1"}`),
		"nokey": obj(`{"id":"nokey","apiKey":""}`),
	}
	byID := func(_ context.Context, id string) (*jsonx.Object, error) {
		if id == "broken" {
			return nil, errors.New("db")
		}
		return linked[id], nil
	}
	wd := func() (string, error) { return "/srv-cwd", nil }
	envText := func(m map[string]*string) string {
		var out []string
		for k, v := range m {
			if v != nil {
				out = append(out, k+"="+*v)
			}
		}
		sort.Strings(out)
		return strings.Join(out, ",")
	}
	check := func(p, wantAuth, wantEnv string) {
		t.Helper()
		row := obj(p)
		l, ok := acpTestLaunch(ctx, row, byID, host, wd)
		if !ok {
			t.Fatalf("%s: not taken", p)
		}
		cmd := row.Val("acpCommand").(string)
		args := []string{}
		raw, _ := row.Val("acpArgs").([]any)
		for _, a := range raw {
			args = append(args, a.(string))
		}
		spawn := host.ResolveAcpSpawn(cmd, args)
		if l.AcpCommand != cmd || l.Command != spawn.Command || !reflect.DeepEqual(l.Args, spawn.Args) || l.Cwd != "/srv-cwd" {
			t.Errorf("%s: launch %+v, spawn %+v", p, l, spawn)
		}
		if want := acpsession.CodexAcpAuthMethodID(wantAuth, spawn.Command, spawn.Args, nil); l.AuthMethodID != want {
			t.Errorf("%s: auth %q, want %q", p, l.AuthMethodID, want)
		}
		if got := envText(l.APIEnv); got != wantEnv {
			t.Errorf("%s: env %q, want %q", p, got, wantEnv)
		}
	}
	check(`{"acpCommand":"claude-code-acp","acpApiProviderId":"an","acpEnv":{"FOO":"bar"},"acpAuthMethodId":"x"}`, "",
		"ANTHROPIC_AUTH_TOKEN=sk-test-a,ANTHROPIC_BASE_URL=https://api.anthropic.com,FOO=bar")
	check(`{"acpCommand":"claude-code-acp","acpApiProviderId":"nokey"}`, "", "")
	check(`{"acpCommand":"codex-acp","acpApiProviderId":"oa","acpArgs":["--x"]}`, "",
		`CODEX_CONFIG={"model_provider":"alma_linked","model_providers":{"alma_linked":{"name":"Alma","base_url":"https://example.invalid/v1","env_key":"OPENAI_API_KEY","wire_api":"responses"}}},`+
			"MODEL_PROVIDER=alma_linked,OPENAI_API_KEY=sk-test-o,OPENAI_BASE_URL=https://example.invalid/v1")
	check(`{"acpCommand":"codex-acp"}`, "", "")
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	auth := filepath.Join(home, ".codex", "auth.json")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(auth, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Codex is signed in already, with a key or with ChatGPT (older logins
	// keep both): the test signs in to nothing.
	for _, login := range []string{`{"OPENAI_API_KEY":"sk-test-f"}`, `{"OPENAI_API_KEY":"sk-test-f","tokens":{"access_token":"x"}}`, `not json`} {
		write(login)
		check(`{"acpCommand":"codex-acp"}`, "", "")
	}
	check(`{"acpCommand":"cursor-agent"}`, "cursor_login", "")
	check(`{"acpCommand":"gemini","acpAuthMethodId":"oauth-personal"}`, "oauth-personal", "")

	// Shapes Node would read another way: Node's.
	for _, p := range []string{
		`{"acpCommand":"codex-acp","acpApiProviderId":"broken"}`,
		`{"acpCommand":"claude-code-acp","acpArgs":[1]}`,
		`{"acpCommand":"claude-code-acp","acpApiProviderId":7}`,
		`{"acpCommand":""}`,
	} {
		if _, ok := acpTestLaunch(ctx, obj(p), byID, host, wd); ok {
			t.Errorf("%s: taken", p)
		}
	}
	if _, ok := (&Server{}).acpTestGo(ctx, nil, obj(`{"acpCommand":"codex-acp"}`)); ok {
		t.Error("taken without the Go ACP host")
	}
}
