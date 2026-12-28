package providers

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"http_proxy", "HTTP_PROXY",
		"https_proxy", "HTTPS_PROXY",
		"all_proxy", "ALL_PROXY",
		"no_proxy", "NO_PROXY",
		"SOCKS_SERVER", "auto_proxy", "AUTO_PROXY",
	} {
		t.Setenv(k, "")
	}
}

// issue #251: when network.proxy.enabled is not explicitly configured,
// LLMFetch falls back to environment proxies via sysproxy.FromEnv while
// honoring proxy_bypass semantics. Explicit disable and explicit configs
// do not fall back.
func TestEnvProxyFallback(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A tunnel kept open serves the next case too, unseen by the proxy.
		w.Header().Set("Connection", "close")
		io.WriteString(w, "via "+r.Host)
	}))
	defer up.Close()
	upstreamAddr := strings.TrimPrefix(up.URL, "http://")
	envProxyAddr, envTargets := connectProxy(t, upstreamAddr)
	manualProxyAddr, manualTargets := connectProxy(t, upstreamAddr)

	const target = "http://upstream.env251.invalid/v1/chat/completions"

	// 1. Unconfigured + HTTP_PROXY -> goes through env proxy.
	t.Run("unconfigured uses HTTP_PROXY", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv("HTTP_PROXY", "http://"+envProxyAddr)
		before := len(envTargets())
		db := llmDB(t, `{"llmTimeout":0}`)
		fetch := LLMFetch(LLMFetchOptions{DB: db})
		req, _ := http.NewRequest(http.MethodPost, target, strings.NewReader("{}"))
		resp, err := fetch(req)
		if err != nil {
			t.Fatalf("expected env proxy to route request, got error: %v", err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if string(b) != "via upstream.env251.invalid" {
			t.Fatalf("body = %q", b)
		}
		if got := len(envTargets()); got != before+1 {
			t.Fatalf("env proxy hits = %d, want %d", got, before+1)
		}
	})

	// 2. Unconfigured + ALL_PROXY -> goes through env proxy (proves sysproxy.FromEnv, not http.ProxyFromEnvironment).
	t.Run("unconfigured uses ALL_PROXY", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv("ALL_PROXY", "http://"+envProxyAddr)
		before := len(envTargets())
		db := llmDB(t, `{}`)
		fetch := LLMFetch(LLMFetchOptions{DB: db})
		req, _ := http.NewRequest(http.MethodGet, target, nil)
		resp, err := fetch(req)
		if err != nil {
			t.Fatalf("expected ALL_PROXY to route request, got error: %v", err)
		}
		resp.Body.Close()
		if got := len(envTargets()); got != before+1 {
			t.Fatalf("env proxy hits = %d, want %d", got, before+1)
		}
	})

	// 3. Unconfigured + NO_PROXY -> bypasses env proxy and goes direct.
	t.Run("unconfigured honors NO_PROXY and custom bypass", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv("HTTP_PROXY", "http://"+envProxyAddr)
		t.Setenv("NO_PROXY", "upstream.env251.invalid")
		before := len(envTargets())
		db := llmDB(t, `{"llmTimeout":0}`)
		fetch := LLMFetch(LLMFetchOptions{DB: db})
		req, _ := http.NewRequest(http.MethodGet, target, nil)
		if _, err := fetch(req); err == nil {
			t.Fatal("expected NO_PROXY target to bypass env proxy and fail direct")
		}
		if got := len(envTargets()); got != before {
			t.Fatalf("NO_PROXY target hit env proxy: %d -> %d", before, got)
		}

		// Custom bypass without explicit enabled flag still respects bypass.
		t.Setenv("NO_PROXY", "")
		dbBypass := llmDB(t, `{"proxy":{"bypass":"upstream.env251.invalid"},"llmTimeout":0}`)
		fetchBypass := LLMFetch(LLMFetchOptions{DB: dbBypass})
		req, _ = http.NewRequest(http.MethodGet, target, nil)
		if _, err := fetchBypass(req); err == nil {
			t.Fatal("expected proxy.bypass target to bypass env proxy and fail direct")
		}
		if got := len(envTargets()); got != before {
			t.Fatalf("proxy.bypass target hit env proxy: %d -> %d", before, got)
		}
	})

	// A name without a dot (a container, a NAS) is the user's own network.
	t.Run("a name without a dot stays direct", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv("HTTP_PROXY", "http://"+envProxyAddr)
		before := len(envTargets())
		fetch := LLMFetch(LLMFetchOptions{DB: llmDB(t, `{"llmTimeout":0}`)})
		req, _ := http.NewRequest(http.MethodGet, "http://alma-no-such-host:1/v1/models", nil)
		if _, err := fetch(req); err == nil {
			t.Fatal("answered")
		}
		if got := len(envTargets()); got != before {
			t.Fatalf("env proxy asked for a LAN name: %d -> %d", before, got)
		}
	})

	// The variable's user:password goes with the request, as Node sends it.
	t.Run("signs in to the env proxy", func(t *testing.T) {
		logins := make(chan string, 4)
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			logins <- r.Header.Get("Proxy-Authorization")
			w.WriteHeader(http.StatusProxyAuthRequired)
		}))
		defer proxy.Close()
		addr := strings.TrimPrefix(proxy.URL, "http://")
		for _, c := range []struct{ key, value string }{
			{"HTTP_PROXY", "http://me:p%40ss@" + addr},
			{"all_proxy", "me:p%40ss@" + addr},
		} {
			clearProxyEnv(t)
			t.Setenv(c.key, c.value)
			fetch := LLMFetch(LLMFetchOptions{DB: llmDB(t, `{"llmTimeout":0}`)})
			req, _ := http.NewRequest(http.MethodGet, target, nil)
			if resp, err := fetch(req); err == nil {
				resp.Body.Close()
			}
			select {
			case got := <-logins:
				if want := "Basic " + base64.StdEncoding.EncodeToString([]byte("me:p@ss")); got != want {
					t.Errorf("%s: Proxy-Authorization %q, want %q", c.key, got, want)
				}
			default:
				t.Errorf("%s: the proxy was not asked", c.key)
			}
		}
	})

	// 4. Unconfigured + no env proxy -> direct.
	t.Run("unconfigured without env proxy goes direct", func(t *testing.T) {
		clearProxyEnv(t)
		before := len(envTargets())
		db := llmDB(t, `{"llmTimeout":0}`)
		fetch := LLMFetch(LLMFetchOptions{DB: db})
		req, _ := http.NewRequest(http.MethodGet, target, nil)
		if _, err := fetch(req); err == nil {
			t.Fatal("expected .invalid target to fail direct when no env proxy is set")
		}
		if got := len(envTargets()); got != before {
			t.Fatalf("env proxy hit unexpectedly: %d -> %d", before, got)
		}
	})

	// 5. Explicit enabled:false -> stays direct, does NOT fall back.
	t.Run("explicit disabled does not fall back", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv("HTTP_PROXY", "http://"+envProxyAddr)
		before := len(envTargets())
		db := llmDB(t, `{"proxy":{"enabled":false},"llmTimeout":0}`)
		fetch := LLMFetch(LLMFetchOptions{DB: db})
		req, _ := http.NewRequest(http.MethodGet, target, nil)
		if _, err := fetch(req); err == nil {
			t.Fatal("expected explicit enabled:false to stay direct")
		}
		if got := len(envTargets()); got != before {
			t.Fatalf("explicit disabled hit env proxy: %d -> %d", before, got)
		}
	})

	// 6. Explicit manual proxy -> uses manual proxy, does NOT fall back.
	t.Run("explicit manual proxy takes precedence", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv("HTTP_PROXY", "http://"+envProxyAddr)
		envBefore := len(envTargets())
		manualBefore := len(manualTargets())
		host, portStr, _ := strings.Cut(manualProxyAddr, ":")
		db := llmDB(t, `{"proxy":{"enabled":true,"type":"http","host":"`+host+`","port":`+portStr+`},"llmTimeout":0}`)
		fetch := LLMFetch(LLMFetchOptions{DB: db})
		req, _ := http.NewRequest(http.MethodGet, target, nil)
		resp, err := fetch(req)
		if err != nil {
			t.Fatalf("manual proxy fetch failed: %v", err)
		}
		resp.Body.Close()
		if got := len(manualTargets()); got != manualBefore+1 {
			t.Fatalf("manual proxy hits = %d, want %d", got, manualBefore+1)
		}
		if got := len(envTargets()); got != envBefore {
			t.Fatalf("env proxy hit unexpectedly: %d -> %d", envBefore, got)
		}
	})

	// 7. Explicit type:"system" -> uses ResolveSystemProxy, does NOT fall back.
	t.Run("explicit system proxy takes precedence", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv("HTTP_PROXY", "http://"+envProxyAddr)
		envBefore := len(envTargets())
		asked := 0
		db := llmDB(t, `{"proxy":{"enabled":true,"type":"system"},"llmTimeout":0}`)
		fetch := LLMFetch(LLMFetchOptions{DB: db, ResolveSystemProxy: func(context.Context, string) (string, error) {
			asked++
			return "", nil
		}})
		req, _ := http.NewRequest(http.MethodGet, target, nil)
		if _, err := fetch(req); err == nil {
			t.Fatal("expected system proxy returning direct not to fall back to HTTP_PROXY")
		}
		if asked != 1 {
			t.Fatalf("ResolveSystemProxy calls = %d, want 1", asked)
		}
		if got := len(envTargets()); got != envBefore {
			t.Fatalf("env proxy hit unexpectedly: %d -> %d", envBefore, got)
		}
	})
}
