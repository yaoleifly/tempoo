//go:build e2e

package app

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// brOaFake is a fake GitHub (device flow), Claude (PKCE) and MCP OAuth
// server. No real account or endpoint is ever contacted: the package's
// endpoint vars point here, and the system browser is an HTTP client that
// follows the authorization URL.
type brOaFake struct {
	srv *httptest.Server
	mu  sync.Mutex

	ghDeny     bool
	ghApproved bool
	ghPolls    int

	clChallenge string
	clState     string
	clCode      string
	clBadCode   bool

	mcDeny      bool
	mcChallenge string
	mcTokens    int

	opened []string
}

func brOaB64t(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func newBrOaFake(t *testing.T) *brOaFake {
	f := &brOaFake{}
	mux := http.NewServeMux()
	js := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	base := func() string { return f.srv.URL }

	// GitHub device flow.
	mux.HandleFunc("POST /login/device/code", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b["client_id"] != brOaCopilotClientID || r.Header.Get("editor-version") == "" {
			js(w, 400, map[string]any{"error": "bad_request"})
			return
		}
		js(w, 200, map[string]any{"device_code": "dc-e2e", "user_code": "WDJB-MJHT", "verification_uri": base() + "/login/device", "expires_in": 900, "interval": 5})
	})
	mux.HandleFunc("GET /login/device", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.ghApproved = true
		f.mu.Unlock()
		io.WriteString(w, "<html>Device activated</html>")
	})
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.ghPolls++
		switch {
		case b["device_code"] != "dc-e2e" || b["grant_type"] != "urn:ietf:params:oauth:grant-type:device_code":
			js(w, 200, map[string]any{"error": "bad_verification_code", "error_description": "bad device code"})
		case f.ghDeny:
			js(w, 200, map[string]any{"error": "access_denied"})
		case !f.ghApproved:
			js(w, 200, map[string]any{"error": "authorization_pending"})
		default:
			js(w, 200, map[string]any{"access_token": "gho_e2e_fake", "token_type": "bearer", "scope": "read:user"})
		}
	})
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("authorization") != "token gho_e2e_fake" {
			js(w, 401, map[string]any{"message": "Bad credentials"})
			return
		}
		js(w, 200, map[string]any{"login": "octo-e2e", "avatar_url": ""})
	})

	// Claude PKCE: the authorize page shows "code#state" for pasting.
	mux.HandleFunc("GET /oauth/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("client_id") != brOaClaudeClientID || q.Get("code_challenge_method") != "S256" || q.Get("redirect_uri") != brOaClaudeRedirectURI {
			http.Error(w, "bad request", 400)
			return
		}
		f.mu.Lock()
		f.clChallenge, f.clState, f.clCode = q.Get("code_challenge"), q.Get("state"), "cl-code-e2e"
		f.mu.Unlock()
		fmt.Fprintf(w, "Paste this code: %s#%s", "cl-code-e2e", q.Get("state"))
	})
	mux.HandleFunc("POST /v1/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		defer f.mu.Unlock()
		sum := sha256.Sum256([]byte(b["code_verifier"]))
		if f.clBadCode || b["code"] != f.clCode || b["state"] != f.clState || brOaB64t(sum[:]) != f.clChallenge ||
			b["grant_type"] != "authorization_code" || !strings.HasPrefix(r.Header.Get("User-Agent"), "claude-cli/") {
			js(w, 400, map[string]any{"error": "invalid_grant"})
			return
		}
		js(w, 200, map[string]any{"access_token": "sk-ant-oat-e2e", "refresh_token": "sk-ant-ort-e2e", "expires_in": 28800,
			"token_type": "Bearer", "scope": brOaClaudeScope, "account": map[string]any{"uuid": "acct-e2e"}})
	})

	// MCP: protected resource + authorization server metadata, DCR,
	// authorize (redirects to the alma-server's loopback callback), token.
	prm := func(w http.ResponseWriter, r *http.Request) {
		js(w, 200, map[string]any{"resource": base() + "/mcp", "authorization_servers": []string{base()}})
	}
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", prm)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", prm)
	asm := func(w http.ResponseWriter, r *http.Request) {
		js(w, 200, map[string]any{
			"issuer": base(), "authorization_endpoint": base() + "/authorize", "token_endpoint": base() + "/token",
			"registration_endpoint": base() + "/register", "response_types_supported": []string{"code"},
			"grant_types_supported":            []string{"authorization_code", "refresh_token"},
			"code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"},
		})
	}
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", asm)
	mux.HandleFunc("GET /.well-known/openid-configuration", asm)
	mux.HandleFunc("POST /register", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		b["client_id"] = "mcp-client-e2e"
		b["client_id_issued_at"] = time.Now().Unix()
		b["token_endpoint_auth_method"] = "none"
		js(w, 201, b)
	})
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		ru, err := url.Parse(q.Get("redirect_uri"))
		if err != nil || ru.Host == "" {
			http.Error(w, "bad redirect_uri", 400)
			return
		}
		f.mu.Lock()
		deny := f.mcDeny
		f.mcChallenge = q.Get("code_challenge")
		f.mu.Unlock()
		v := ru.Query()
		if deny {
			v.Set("error", "access_denied")
			v.Set("error_description", "The user denied the request")
		} else {
			v.Set("code", "mcp-code-e2e")
		}
		v.Set("state", q.Get("state"))
		ru.RawQuery = v.Encode()
		http.Redirect(w, r, ru.String(), http.StatusFound)
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("code") != "mcp-code-e2e" || brOaB64t(sum[:]) != f.mcChallenge {
				js(w, 400, map[string]any{"error": "invalid_grant"})
				return
			}
		case "refresh_token":
		default:
			js(w, 400, map[string]any{"error": "unsupported_grant_type"})
			return
		}
		f.mcTokens++
		js(w, 200, map[string]any{"access_token": "mcp-at-e2e", "token_type": "Bearer", "expires_in": 3600, "refresh_token": "mcp-rt-e2e", "scope": "mcp:read"})
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer mcp-at-e2e" {
			http.Error(w, "fake MCP server: no transport", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+base()+`/.well-known/oauth-protected-resource/mcp"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// browse is the system browser: it loads u, following redirects.
func (f *brOaFake) browse(u string) {
	f.mu.Lock()
	f.opened = append(f.opened, u)
	f.mu.Unlock()
	go func() {
		resp, err := http.Get(u)
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}()
}

func (f *brOaFake) lastOpened() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.opened) == 0 {
		return ""
	}
	return f.opened[len(f.opened)-1]
}

type brOaH struct {
	t      *testing.T
	a      *App
	tt     *ui.Tester
	p      *pump
	base   string
	fake   *brOaFake
	settle func(time.Duration)
}

func (h *brOaH) until(what string, d time.Duration, cond func() bool) {
	h.t.Helper()
	start := time.Now()
	end := start.Add(d)
	for !cond() {
		if time.Now().After(end) {
			h.t.Fatalf("timed out waiting for %s", what)
		}
		h.settle(50 * time.Millisecond)
	}
	if el := time.Since(start); el > 3*time.Second {
		h.t.Logf("waited %v for %s", el.Round(time.Millisecond), what)
	}
}

func (h *brOaH) click(label string) {
	h.t.Helper()
	if err := h.tt.Click(label); err != nil {
		h.t.Fatalf("click %q: %v", label, err)
	}
	h.settle(300 * time.Millisecond)
}

// reveal scrolls the add dialog's body until label sits above its footer
// (the body scrolls inside a max-height dialog).
func (h *brOaH) reveal(label string, maxY float32) {
	h.t.Helper()
	dy := float32(120)
	for i := 0; i < 20; i++ {
		r, ok := h.tt.Find(label)
		if !ok {
			h.t.Fatalf("reveal %q: not found", label)
		}
		if r.Y+r.H <= maxY {
			return
		}
		h.tt.Wheel(490, 500, 0, dy)
		h.settle(150 * time.Millisecond)
		if r2, _ := h.tt.Find(label); r2.Y >= r.Y {
			dy = -dy
		}
	}
	h.t.Fatalf("reveal %q: still below %v", label, maxY)
}

func (h *brOaH) getJSON(path string, out any) {
	h.t.Helper()
	resp, err := http.Get(h.base + path)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		h.t.Fatalf("%s: %v", path, err)
	}
}

func brOaUpsert(t *testing.T, base, id, body string) {
	resp, err := http.Post(base+"/api/providers", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		req, _ := http.NewRequest(http.MethodPut, base+"/api/providers/"+id, strings.NewReader(body))
		req.Header.Set("content-type", "application/json")
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}
}

// brOaStart opens the Settings window against the sandboxed server with
// every OAuth endpoint pointed at the fake.
func brOaStart(t *testing.T) *brOaH {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	// The routes come from server-patches/oauth-signin.patch.
	if r, err := http.Get(base + "/api/copilot/accounts"); err != nil || r.StatusCode == 404 {
		if r != nil {
			r.Body.Close()
		}
		t.Skip("server lacks the oauth-signin routes (server-patches/oauth-signin.patch)")
	} else {
		r.Body.Close()
	}
	fake := newBrOaFake(t)
	fu := fake.srv.URL
	saved := []*string{&brOaGitHubDeviceURL, &brOaGitHubTokenURL, &brOaGitHubUserURL, &brOaClaudeAuthorizeURL, &brOaClaudeTokenURL}
	old := make([]string, len(saved))
	for i, p := range saved {
		old[i] = *p
	}
	oldDelay, oldMax, oldOpen, oldFetch, oldExtras := brOaCopilotPollDelay, brOaCopilotPollMax, brOaOpenBrowser, brOaFetchModels, brOaClaudeExtras
	t.Cleanup(func() {
		for i, p := range saved {
			*p = old[i]
		}
		brOaCopilotPollDelay, brOaCopilotPollMax, brOaOpenBrowser, brOaFetchModels, brOaClaudeExtras = oldDelay, oldMax, oldOpen, oldFetch, oldExtras
	})
	brOaGitHubDeviceURL, brOaGitHubTokenURL, brOaGitHubUserURL = fu+"/login/device/code", fu+"/login/oauth/access_token", fu+"/user"
	brOaClaudeAuthorizeURL, brOaClaudeTokenURL = fu+"/oauth/authorize", fu+"/v1/oauth/token"
	brOaCopilotPollDelay, brOaCopilotPollMax = 50*time.Millisecond, 200*time.Millisecond
	brOaOpenBrowser = fake.browse
	// The real fetchProviderModels / profile / quota would reach GitHub and
	// Anthropic with the fake tokens.
	brOaFetchModels = func(*App, *provState, string) {}
	brOaClaudeExtras = func(context.Context, *api.Client) (string, *api.BrOaClaudeQuota) {
		soon := time.Now().Add(3 * time.Hour).UTC().Format(time.RFC3339)
		later := time.Now().Add(72 * time.Hour).UTC().Format(time.RFC3339)
		return "e2e@example.com", &api.BrOaClaudeQuota{
			FiveHour:     &api.BrOaClaudeQuotaWindow{Utilization: 42, ResetsAt: soon},
			SevenDay:     &api.BrOaClaudeQuotaWindow{Utilization: 76, ResetsAt: later},
			SevenDayOpus: &api.BrOaClaudeQuotaWindow{Utilization: 93, ResetsAt: later},
		}
	}

	llm := fakeLLM(t)
	brOaUpsert(t, base, "fake", fmt.Sprintf(`{"id":"fake","name":"Fake","type":"custom","apiKey":"x","baseURL":%q,"enabled":true,"models":["fake-1"],"apiFormat":"openai-chat"}`, llm))
	brOaUpsert(t, base, "copilot", `{"id":"copilot","name":"GitHub Copilot","type":"copilot","apiKey":"","baseURL":"https://api.githubcopilot.com","enabled":true,"models":["gpt-4o"]}`)
	brOaUpsert(t, base, "claude-subscription", `{"id":"claude-subscription","name":"Claude Subscription","type":"claude-subscription","apiKey":"","baseURL":"https://api.anthropic.com","enabled":true,"models":["claude-sonnet-4-20250514"]}`)

	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.SettingsView, 980, 740)
	tt.SetScale(2)
	a.Connect(base)
	t.Cleanup(a.Close)
	p.until(t, "settings + models", 20*time.Second, tt, func() bool {
		return a.settingsTree != nil && len(a.models) > 0 && a.sw.providersAsked
	})
	h := &brOaH{t: t, a: a, tt: tt, p: p, base: base, fake: fake}
	h.settle = func(d time.Duration) {
		end := time.Now().Add(d)
		for virt := time.Duration(0); time.Now().Before(end) || virt < d; virt += 8 * time.Millisecond {
			select {
			case fn := <-p.ch:
				fn()
			default:
			}
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
			time.Sleep(2 * time.Millisecond)
		}
	}
	return h
}

// openProvider opens the Providers tab on provider id.
func (h *brOaH) openProvider(id string) *provState {
	h.a.sw.tab = "providers"
	h.settle(1000 * time.Millisecond)
	st := pageState[provState](&h.a.sw, "providers")
	h.until("providers loaded", 10*time.Second, func() bool { return st.byID(id) != nil })
	st.active = id
	h.settle(800 * time.Millisecond)
	return st
}

func (h *brOaH) provider(id string) map[string]any {
	var list []map[string]any
	h.getJSON("/api/providers", &list)
	for _, p := range list {
		if p["id"] == id {
			return p
		}
	}
	return nil
}

func brOaShot(h *brOaH, name string, dark bool) {
	if dark {
		h.tt.SetDark(true)
		h.settle(400 * time.Millisecond)
	}
	shot(h.t, h.tt, name)
	if dark {
		h.tt.SetDark(false)
		h.settle(400 * time.Millisecond)
	}
}

// TestE2EBrOaCopilot: the device flow shows the user code, the browser
// activates the device, polling completes, the account is stored by the
// server and linked to the provider; then disconnect and re-use it.
func TestE2EBrOaCopilot(t *testing.T) {
	h := brOaStart(t)
	// The e2e server is shared: leave copilot unlinked and its accounts
	// gone, as TestE2EBrOaCopilotErrors starts from "Connect GitHub account".
	t.Cleanup(func() { brOaCopReset(h.base) })
	st := h.openProvider("copilot")
	s := brOaCops[brOaKey{st, "copilot"}]
	h.until("auth check", 10*time.Second, func() bool { s = brOaCops[brOaKey{st, "copilot"}]; return s != nil && !s.checking })
	if s.capMissing {
		t.Fatal("server lacks the oauth-signin routes")
	}
	brOaShot(h, "broa-cop-unauthed", false)
	brOaShot(h, "broa-cop-unauthed-dark", true)

	h.click(provT("settings.providersUi.signIn"))
	h.until("device code", 10*time.Second, func() bool { return s.step == "waiting_auth" })
	if s.userCode != "WDJB-MJHT" {
		t.Fatalf("user code %q", s.userCode)
	}
	if _, ok := h.tt.Find("WDJB-MJHT"); !ok {
		t.Fatal("the user code is not shown")
	}
	brOaShot(h, "broa-cop-code", false)
	brOaShot(h, "broa-cop-code-dark", true)

	// Copy, then open the verification page (the fake browser approves).
	h.click(brOaCopT("copyCode", "Copy code"))
	if !s.copied {
		t.Error("copy did not flip to the check")
	}
	h.click(brOaCopT("openVerificationPage", ""))
	h.until("browser opened", 5*time.Second, func() bool { return strings.HasSuffix(h.fake.lastOpened(), "/login/device") })
	h.until("device approved", 5*time.Second, func() bool {
		h.fake.mu.Lock()
		defer h.fake.mu.Unlock()
		return h.fake.ghApproved
	})
	h.click(brOaCopT("authorizedButton", ""))
	h.until("signed in", 15*time.Second, func() bool { return s.authed && s.step == "" && s.linked != nil })
	h.settle(800 * time.Millisecond)
	brOaShot(h, "broa-cop-authed", false)
	brOaShot(h, "broa-cop-authed-dark", true)

	var accs struct {
		Authenticated bool                     `json:"authenticated"`
		Accounts      []api.BrOaCopilotAccount `json:"accounts"`
	}
	h.getJSON("/api/copilot/accounts", &accs)
	if !accs.Authenticated || len(accs.Accounts) != 1 || accs.Accounts[0].ID != "octo-e2e" {
		t.Fatalf("server accounts: %+v", accs)
	}
	h.until("provider linked", 5*time.Second, func() bool {
		p := h.provider("copilot")
		return p != nil && p["apiKey"] == "copilot-oauth-token" && p["copilotAccountId"] == "octo-e2e"
	})

	// Disconnect: the provider is unlinked, the account stays for reuse.
	h.click(brOaCopT("disconnect", "Disconnect"))
	h.settle(800 * time.Millisecond)
	if s.authed {
		t.Fatal("still signed in after disconnect")
	}
	s = nil
	// Re-open the card: the account is still listed, with a Use button.
	h.a.sw.tab = "general"
	h.settle(300 * time.Millisecond)
	st = h.openProvider("fake")
	st = h.openProvider("copilot")
	h.until("auth check", 10*time.Second, func() bool { s = brOaCops[brOaKey{st, "copilot"}]; return s != nil && !s.checking })
	h.until("provider unlinked", 5*time.Second, func() bool { p := h.provider("copilot"); return p != nil && p["apiKey"] == "" })
	brOaShot(h, "broa-cop-existing", false)
	h.click(brOaCopT("use", "Use"))
	h.until("re-linked", 5*time.Second, func() bool { return s.authed && s.linked != nil && s.linked.ID == "octo-e2e" })
}

// TestE2EBrOaCopilotErrors: GitHub denies the device (error state, Try
// Again / Cancel), and a pending flow is cancelled with the X.
func TestE2EBrOaCopilotErrors(t *testing.T) {
	h := brOaStart(t)
	st := h.openProvider("copilot")
	var s *brOaCop
	h.until("auth check", 10*time.Second, func() bool { s = brOaCops[brOaKey{st, "copilot"}]; return s != nil && !s.checking })

	h.click(provT("settings.providersUi.signIn"))
	h.until("device code", 10*time.Second, func() bool { return s.step == "waiting_auth" })
	h.click("Cancel") // the header's X
	if s.step != "" || s.userCode != "" {
		t.Fatalf("cancel left step %q", s.step)
	}
	brOaShot(h, "broa-cop-cancelled", false)

	h.fake.mu.Lock()
	h.fake.ghDeny = true
	h.fake.mu.Unlock()
	h.click(provT("settings.providersUi.signIn"))
	h.until("device code", 10*time.Second, func() bool { return s.step == "waiting_auth" })
	h.click(brOaCopT("authorizedButton", ""))
	h.until("error", 10*time.Second, func() bool { return s.step == "error" })
	if s.err != "Authorization was denied by the user." {
		t.Fatalf("error %q", s.err)
	}
	brOaShot(h, "broa-cop-error", false)
	brOaShot(h, "broa-cop-error-dark", true)
	h.click(brOaCopT("tryAgain", "Try again"))
	h.until("retry gets a code", 10*time.Second, func() bool { return s.step == "waiting_auth" })
	h.click("Cancel")
	if s.step != "" {
		t.Fatalf("step %q after cancel", s.step)
	}
	if p := h.provider("copilot"); p == nil || p["apiKey"] != "" {
		t.Fatalf("provider changed by a failed sign-in: %v", p)
	}
}

// TestE2EBrOaClaude: PKCE — the browser opens the authorize URL with the
// S256 challenge, the pasted code#state is exchanged, the tokens are
// stored by the server, the quota card shows; then log out.
func TestE2EBrOaClaude(t *testing.T) {
	h := brOaStart(t)
	st := h.openProvider("claude-subscription")
	var s *brOaCl
	h.until("auth check", 10*time.Second, func() bool {
		s = brOaCls[brOaKey{st, "claude-subscription"}]
		return s != nil && !s.checking
	})
	if s.capMissing {
		t.Fatal("server lacks the oauth-signin routes")
	}
	brOaShot(h, "broa-cl-idle", false)
	brOaShot(h, "broa-cl-idle-dark", true)

	h.click(provT("settings.providersUi.signIn"))
	if s.step != "waiting_for_code" {
		t.Fatalf("step %q", s.step)
	}
	h.until("authorize page", 5*time.Second, func() bool {
		h.fake.mu.Lock()
		defer h.fake.mu.Unlock()
		return h.fake.clState != ""
	})
	u, _ := url.Parse(h.fake.lastOpened())
	if q := u.Query(); q.Get("state") != s.verifier || q.Get("code") != "true" || q.Get("scope") != brOaClaudeScope {
		t.Fatalf("authorize URL %s", u)
	}
	brOaShot(h, "broa-cl-code", false)
	brOaShot(h, "broa-cl-code-dark", true)

	h.fake.mu.Lock()
	s.code = h.fake.clCode + "#" + h.fake.clState
	h.fake.mu.Unlock()
	h.settle(200 * time.Millisecond)
	h.click(brOaSubmitLabel())
	h.until("signed in", 10*time.Second, func() bool { return s.step == "success" && s.authed })
	h.until("quota", 5*time.Second, func() bool { return s.quota != nil && s.email != "" })
	h.settle(600 * time.Millisecond)
	brOaShot(h, "broa-cl-authed", false)
	brOaShot(h, "broa-cl-authed-dark", true)

	var status struct {
		Authenticated bool `json:"authenticated"`
		TokenValid    bool `json:"tokenValid"`
	}
	h.getJSON("/api/claude-subscription/status", &status)
	if !status.Authenticated || !status.TokenValid {
		t.Fatalf("server status %+v", status)
	}
	h.until("provider key", 5*time.Second, func() bool {
		p := h.provider("claude-subscription")
		return p != nil && p["apiKey"] == "claude-subscription-oauth-token"
	})

	h.click(brOaClT("logout", "Logout"))
	h.until("logged out", 5*time.Second, func() bool { return !s.authed && s.step == "idle" })
	h.getJSON("/api/claude-subscription/status", &status)
	if status.Authenticated {
		t.Fatal("tokens still stored after logout")
	}
}

func brOaSubmitLabel() string { return g4T("common.submit", "Submit") }

// TestE2EBrOaClaudeErrors: a rejected code (error state + Try Again) and a
// cancelled flow.
func TestE2EBrOaClaudeErrors(t *testing.T) {
	h := brOaStart(t)
	st := h.openProvider("claude-subscription")
	var s *brOaCl
	h.until("auth check", 10*time.Second, func() bool {
		s = brOaCls[brOaKey{st, "claude-subscription"}]
		return s != nil && !s.checking
	})
	h.click(provT("settings.providersUi.signIn"))
	h.click("Cancel")
	if s.step != "idle" || s.verifier != "" {
		t.Fatalf("cancel left %q", s.step)
	}

	h.click(provT("settings.providersUi.signIn"))
	s.code = "wrong-code#nope"
	h.settle(200 * time.Millisecond)
	h.click(brOaSubmitLabel())
	h.until("error", 10*time.Second, func() bool { return s.step == "error" })
	if s.err != "Failed to exchange code for tokens: 400" {
		t.Fatalf("error %q", s.err)
	}
	brOaShot(h, "broa-cl-error", false)
	brOaShot(h, "broa-cl-error-dark", true)
	h.click(brOaClT("tryAgain", "Try again"))
	if s.step != "idle" {
		t.Fatalf("step %q", s.step)
	}
	var status struct {
		Authenticated bool `json:"authenticated"`
	}
	h.getJSON("/api/claude-subscription/status", &status)
	if status.Authenticated {
		t.Fatal("a failed exchange stored tokens")
	}
}

func (h *brOaH) openMCP() *mcState {
	h.a.sw.tab = "mcp"
	h.settle(1500 * time.Millisecond)
	return pageState[mcState](&h.a.sw, "mcp")
}

// TestE2EBrOaMCP: the add dialog's Authorize runs the server's SDK flow
// (discovery, DCR, PKCE) against the fake, the fake browser follows the
// redirect to the server's loopback callback, the tokens land in the
// server's store, and the installed server's badge shows Authorized.
func TestE2EBrOaMCP(t *testing.T) {
	h := brOaStart(t)
	st := h.openMCP()
	h.a.mcOpenAdd(st)
	h.settle(600 * time.Millisecond)
	f := &st.form
	f.remote, f.name, f.url, f.oauth = true, "oauth-e2e", h.fake.srv.URL+"/mcp", true
	h.settle(400 * time.Millisecond)
	if f.mcValid() {
		t.Fatal("valid before authorizing")
	}
	h.reveal(g4T("settings.mcp.oauth.authorize", "Authorize"), 626)
	brOaShot(h, "broa-mcp-add-unauthed", false)
	brOaShot(h, "broa-mcp-add-unauthed-dark", true)

	h.click(g4T("settings.mcp.oauth.authorize", "Authorize"))
	h.until("authorized", 30*time.Second, func() bool {
		s := brOaMCForms[f]
		return s != nil && !s.authorizing && (s.completed || f.err != "")
	})
	if f.err != "" {
		t.Fatalf("authorize: %s", f.err)
	}
	if !strings.Contains(h.fake.lastOpened(), "/authorize?") {
		t.Fatalf("browser opened %q", h.fake.lastOpened())
	}
	if !f.mcValid() {
		t.Fatal("not valid after authorizing")
	}
	brOaShot(h, "broa-mcp-add-authed", false)
	brOaShot(h, "broa-mcp-add-authed-dark", true)

	var pending api.BrOaMCPStatus
	h.getJSON("/api/mcp-servers/"+url.PathEscape("pending:"+f.url)+"/oauth/status", &pending)
	if !pending.IsAuthorized {
		t.Fatalf("pending tokens not stored: %+v", pending)
	}

	h.a.mcSave(st, false)
	h.until("added", 10*time.Second, func() bool { return !st.add.open })
	var status api.BrOaMCPStatus
	h.getJSON("/api/mcp-servers/oauth-e2e/oauth/status", &status)
	if !status.IsAuthorized || status.Scope != "mcp:read" {
		t.Fatalf("server tokens: %+v", status)
	}
	list, _ := h.a.client.MCList(h.a.ctx)
	st.servers = list
	h.until("badge", 10*time.Second, func() bool {
		b := brOaMCBadges[brOaMCKey{st, "oauth-e2e"}]
		return b != nil && !b.loading && b.status != nil && b.status.IsAuthorized
	})
	h.settle(800 * time.Millisecond)
	brOaShot(h, "broa-mcp-installed-authed", false)
	brOaShot(h, "broa-mcp-installed-authed-dark", true)
}

// TestE2EBrOaMCPErrors: the authorization server denies (the add dialog
// shows the error and stays invalid); an installed server's badge goes
// Authorize → Auth Error + Retry, and Retry completes once allowed.
func TestE2EBrOaMCPErrors(t *testing.T) {
	h := brOaStart(t)
	h.fake.mu.Lock()
	h.fake.mcDeny = true
	h.fake.mu.Unlock()
	st := h.openMCP()
	h.a.mcOpenAdd(st)
	h.settle(600 * time.Millisecond)
	f := &st.form
	f.remote, f.name, f.url, f.oauth = true, "deny-e2e", h.fake.srv.URL+"/mcp", true
	h.settle(300 * time.Millisecond)
	h.reveal(g4T("settings.mcp.oauth.authorize", "Authorize"), 626)
	h.click(g4T("settings.mcp.oauth.authorize", "Authorize"))
	h.until("denied", 30*time.Second, func() bool { s := brOaMCForms[f]; return s != nil && !s.authorizing && f.err != "" })
	if f.mcValid() {
		t.Fatal("valid after a denied authorization")
	}
	t.Logf("denied: %s", f.err)
	brOaShot(h, "broa-mcp-add-error", false)
	st.add.open = false
	h.settle(500 * time.Millisecond)

	// An installed remote server without OAuth tokens.
	s, err := h.a.client.MCCreate(h.a.ctx, api.MCInput{Name: "badge-e2e", Config: &api.MCConfig{URL: h.fake.srv.URL + "/mcp"}})
	if err != nil {
		t.Fatal(err)
	}
	list, _ := h.a.client.MCList(h.a.ctx)
	st.servers = list
	var b *brOaMCBadge
	h.until("badge", 10*time.Second, func() bool { b = brOaMCBadges[brOaMCKey{st, s.ID}]; return b != nil && !b.loading })
	h.settle(600 * time.Millisecond)
	brOaShot(h, "broa-mcp-badge-authorize", false)
	// The server reports needsReauth once a client registration exists
	// (left by the denied attempt above): the badge then offers
	// Re-authorize instead of Authorize, as in Electron.
	label := g4T("settings.mcp.oauth.authorize", "Authorize")
	if b.status != nil && b.status.NeedsReauth {
		label = g4T("settings.mcp.oauth.reauthorize", "Re-authorize")
	}
	t.Logf("badge status %+v", b.status)
	h.click(label)
	h.until("badge error", 30*time.Second, func() bool { return !b.authorizing && b.err != "" })
	h.settle(400 * time.Millisecond)
	brOaShot(h, "broa-mcp-badge-error", false)
	brOaShot(h, "broa-mcp-badge-error-dark", true)

	h.fake.mu.Lock()
	h.fake.mcDeny = false
	h.fake.mu.Unlock()
	h.click(g4T("settings.mcp.oauth.retry", "Retry"))
	h.until("badge authorized", 30*time.Second, func() bool {
		return !b.authorizing && b.err == "" && b.status != nil && b.status.IsAuthorized
	})
	h.settle(400 * time.Millisecond)
	brOaShot(h, "broa-mcp-badge-authorized", false)
}

// brOaCopReset removes every copilot account and unlinks the provider.
func brOaCopReset(base string) {
	do := func(method, path, body string) *http.Response {
		req, _ := http.NewRequest(method, base+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil
		}
		return resp
	}
	if resp := do(http.MethodGet, "/api/copilot/accounts", ""); resp != nil {
		var out struct {
			Accounts []struct {
				ID string `json:"id"`
			} `json:"accounts"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		for _, a := range out.Accounts {
			if r := do(http.MethodDelete, "/api/copilot/accounts/"+url.PathEscape(a.ID), ""); r != nil {
				r.Body.Close()
			}
		}
	}
	if r := do(http.MethodPut, "/api/providers/copilot", `{"apiKey":"","copilotAccountId":null}`); r != nil {
		r.Body.Close()
	}
}
