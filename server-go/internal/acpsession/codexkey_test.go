package acpsession

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func codexEnv(kv ...string) map[string]*string {
	env := map[string]*string{}
	for i := 0; i < len(kv); i += 2 {
		v := kv[i+1]
		env[kv[i]] = &v
	}
	return env
}

func flatEnv(env map[string]*string) map[string]string {
	out := map[string]string{}
	for k, v := range env {
		if v != nil {
			out[k] = *v
		}
	}
	return out
}

// electron/acp-launch-codex.test.ts has the same cases, with the same JSON.
func TestCodexKeyLaunch(t *testing.T) {
	for _, k := range []string{"OPENAI_API_KEY", "CODEX_API_KEY", "OPENAI_BASE_URL", "CODEX_CONFIG"} {
		t.Setenv(k, "")
	}
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	login := func(s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	none := func(string) string { return "" }
	npx := []string{"-y", "@agentclientprotocol/codex-acp@latest"}
	const proxy = "http://localhost:23001/proxy/p1"
	const config = `{"model_provider":"alma_linked","model_providers":{"alma_linked":{"name":"Alma","base_url":"http://localhost:23001/proxy/p1","env_key":"OPENAI_API_KEY","wire_api":"responses"}}}`

	// Linked: no sign-in, whether or not Codex has a login here.
	linked := codexEnv("OPENAI_API_KEY", "k-test", "OPENAI_BASE_URL", proxy)
	want := map[string]string{"OPENAI_API_KEY": "k-test", "OPENAI_BASE_URL": proxy, "MODEL_PROVIDER": "alma_linked", "CODEX_CONFIG": config}
	auth, args, env := CodexKeyLaunch(true, "openai-api-key", "npx", npx, linked, none)
	if auth != "" || !reflect.DeepEqual(args, npx) || !reflect.DeepEqual(flatEnv(env), want) {
		t.Errorf("linked: %q %v %v", auth, args, flatEnv(env))
	}
	if len(linked) != 2 {
		t.Errorf("the caller's env was changed: %v", flatEnv(linked))
	}
	if a, g, e := CodexKeyLaunch(true, auth, "npx", args, env, none); a != "" || !reflect.DeepEqual(g, args) || !reflect.DeepEqual(flatEnv(e), want) {
		t.Errorf("twice: %q %v %v", a, g, flatEnv(e))
	}

	// Zed's old adapter reads -c.
	_, args, env = CodexKeyLaunch(true, "openai-api-key", "npx", []string{"-y", "@zed-industries/codex-acp"}, linked, none)
	if got := strings.Join(args, " "); got != "-y @zed-industries/codex-acp -c model_provider=alma_linked"+
		" -c model_providers.alma_linked.name=Alma -c model_providers.alma_linked.base_url="+proxy+
		" -c model_providers.alma_linked.env_key=OPENAI_API_KEY -c model_providers.alma_linked.wire_api=responses" || flatEnv(env)["CODEX_CONFIG"] != config {
		t.Errorf("legacy: %s", got)
	}

	// The user's own CODEX_CONFIG stays; one that isn't an object is left.
	own := codexEnv("OPENAI_API_KEY", "k-test", "OPENAI_BASE_URL", proxy, "CODEX_CONFIG", `{"model_provider":"mine","model_reasoning_effort":"high","model_providers":{"mine":{"name":"M"}}}`)
	_, _, env = CodexKeyLaunch(true, "openai-api-key", "npx", npx, own, none)
	if got := flatEnv(env)["CODEX_CONFIG"]; got != `{"model_provider":"alma_linked","model_reasoning_effort":"high","model_providers":{"mine":{"name":"M"},"alma_linked":{"name":"Alma","base_url":"http://localhost:23001/proxy/p1","env_key":"OPENAI_API_KEY","wire_api":"responses"}}}` {
		t.Errorf("own config: %s", got)
	}
	_, _, env = CodexKeyLaunch(true, "openai-api-key", "npx", npx, codexEnv("OPENAI_API_KEY", "k", "CODEX_CONFIG", "[1]"), none)
	if got := flatEnv(env); got["CODEX_CONFIG"] != "[1]" || got["MODEL_PROVIDER"] != "" {
		t.Errorf("broken config: %v", got)
	}

	// Not linked, a key of the user's own: it signs in only where there is no
	// ChatGPT login to lose.
	key := codexEnv("CODEX_API_KEY", "ck-test")
	for _, l := range []string{"", `{"OPENAI_API_KEY":"k"}`, `not json`} {
		if l != "" {
			login(l)
		}
		if a, _, e := CodexKeyLaunch(false, "codex-api-key", "npx", npx, key, none); a != "api-key" || len(e) != 1 {
			t.Errorf("own key, login %q: %q %v", l, a, flatEnv(e))
		}
	}
	login(`{"OPENAI_API_KEY":null,"tokens":{"access_token":"x"}}`)
	a, _, e := CodexKeyLaunch(false, "codex-api-key", "npx", npx, key, none)
	if got := flatEnv(e)["CODEX_CONFIG"]; a != "" || got != `{"model_provider":"alma_linked","model_providers":{"alma_linked":{"name":"Alma","base_url":"https://api.openai.com/v1","env_key":"CODEX_API_KEY","wire_api":"responses"}}}` {
		t.Errorf("own key beside a ChatGPT login: %q %s", a, got)
	}
	if a, _, e := CodexKeyLaunch(false, "openai-api-key", "npx", npx, nil, none); a != "" || e != nil {
		t.Errorf("no key: %q %v", a, flatEnv(e))
	}

	// Everything else as before.
	if a, _, _ := CodexKeyLaunch(false, "chatgpt", "npx", npx, nil, none); a != "chat-gpt" {
		t.Errorf("chatgpt: %q", a)
	}
	if a, _, e := CodexKeyLaunch(false, "openai-api-key", "other-agent", nil, key, none); a != "openai-api-key" || len(e) != 1 {
		t.Errorf("another agent: %q %v", a, flatEnv(e))
	}
}
