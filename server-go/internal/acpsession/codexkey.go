package acpsession

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// codexKeyProvider names the model provider Alma hands Codex.
const codexKeyProvider = "alma_linked"

// CodexKeyLaunch is codexKeyLaunch: how codex-acp runs on an API key — a
// linked provider's, or the one its auth method reads from the environment.
//
// Not through the adapter's API-key sign-in: that writes the key over the
// login in the user's own ~/.codex/auth.json, so their Codex lost its ChatGPT
// login with every message (X: @fuer9981). The key goes along as a model
// provider of this launch alone, in the adapter's MODEL_PROVIDER and
// CODEX_CONFIG (Zed's old adapter takes -c), and ~/.codex stays as it is.
// Codex reads the address there too: it no longer looks at OPENAI_BASE_URL.
//
// A key the user set without a linked provider still signs in when there is
// no ChatGPT login to lose: their config.toml may name a provider of its own
// that uses that login. Any other agent or auth method: the method in the
// adapter's own words, the rest as it was. Asking twice changes nothing.
func CodexKeyLaunch(linked bool, authMethodID, command string, args []string, env map[string]*string, inspect func(string) string) (string, []string, map[string]*string) {
	if (authMethodID != "openai-api-key" && authMethodID != "codex-api-key") ||
		!strings.Contains(strings.ToLower(strings.Join(append([]string{command}, args...), " ")), "codex-acp") ||
		(!linked && !codexChatGPTLogin(env)) {
		return CodexAcpAuthMethodID(authMethodID, command, args, inspect), args, env
	}
	names := []string{"OPENAI_API_KEY", "CODEX_API_KEY"}
	if authMethodID == "codex-api-key" {
		names = []string{"CODEX_API_KEY", "OPENAI_API_KEY"}
	}
	keyName, key := "", ""
	for _, n := range names {
		if v := envOr(env, n); keyName == "" && v != "" {
			keyName, key = n, v
		}
	}
	if keyName == "" {
		if !linked {
			return "", args, env // no key to use: Codex runs on its own login
		}
		keyName, key = "OPENAI_API_KEY", "none" // a provider without one; Codex refuses an empty key
	}
	base := envOr(env, "OPENAI_BASE_URL")
	if base == "" {
		base = "https://api.openai.com/v1"
	}

	out := make(map[string]*string, len(env)+3)
	for k, v := range env {
		out[k] = v
	}
	set := func(k, v string) { out[k] = &v }
	set(keyName, key)
	fields := [][2]string{{"name", "Alma"}, {"base_url", base}, {"env_key", keyName}, {"wire_api", "responses"}}

	if CodexAcpFlavor(command, args, inspect) == "legacy" {
		next := append(append([]string{}, args...), "-c", "model_provider="+codexKeyProvider)
		for _, f := range fields {
			next = append(next, "-c", "model_providers."+codexKeyProvider+"."+f[0]+"="+f[1])
		}
		args = next
	}

	// A CODEX_CONFIG of the user's own stays, with this provider added; one
	// that isn't an object is the adapter's to complain about.
	config := jsonx.NewObject()
	if own := envOr(env, "CODEX_CONFIG"); own != "" {
		v, err := jsonx.ParseString(own)
		o, ok := jsonx.AsObject(v)
		if err != nil || !ok {
			return "", args, out
		}
		config = o
	}
	providers := jsonx.NewObject()
	if o, ok := jsonx.AsObject(config.Val("model_providers")); ok {
		providers = o
	}
	p := jsonx.NewObject()
	for _, f := range fields {
		p.Set(f[0], f[1])
	}
	providers.Set(codexKeyProvider, p)
	config.Set("model_provider", codexKeyProvider)
	config.Set("model_providers", providers)
	set("MODEL_PROVIDER", codexKeyProvider)
	set("CODEX_CONFIG", jsonx.MarshalString(config))
	return "", args, out
}

// envOr is a launch's variable: what Alma sets, else what it inherits.
func envOr(env map[string]*string, k string) string {
	if p := env[k]; p != nil {
		return *p
	}
	return os.Getenv(k)
}

// codexChatGPTLogin: Codex on this computer is signed in with ChatGPT.
func codexChatGPTLogin(env map[string]*string) bool {
	home := envOr(env, "CODEX_HOME")
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		home = filepath.Join(h, ".codex")
	}
	b, err := os.ReadFile(filepath.Join(home, "auth.json"))
	if err != nil {
		return false
	}
	v, err := jsonx.Parse(b)
	if err != nil {
		return false
	}
	o, ok := jsonx.AsObject(v)
	return ok && jsonx.Truthy(o.Val("tokens"))
}
