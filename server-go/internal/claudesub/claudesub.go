// Package claudesub is the Go owner of the Claude Pro/Max subscription
// tokens (electron/claude-subscription-service.ts, server-go/PLAN.md "B16").
//
// Go is the only writer of <userData>/.claude_subscription_token and the
// only place that refreshes it or caches the live model list. The five
// /api/claude-subscription routes are served here; Node's service reaches
// the same state over NodeBridgePath (its token reads from ai-model.ts,
// the cloaked request, the provider model fetch), so there is one cache
// and one refresh at a time.
//
// Left to Node: the PKCE start and code exchange (the tokens then come
// here through the saveTokens op), the request cloaking (device id,
// sessions, CCH) and the CLI status row.
package claudesub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/authbase"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the kill-switch name.
const Group = "claude-subscription"

// NodeBridgePath is where Node's claudeSubscriptionService asks.
const NodeBridgePath = "/__alma_go/claude-subscription-node"

const (
	clientID        = "9d1c250a-e61b-44d9-88ed-5944d1962f5e"
	tokenURL        = "https://platform.claude.com/v1/oauth/token"
	profileURL      = "https://api.anthropic.com/api/oauth/profile"
	usageURL        = "https://api.anthropic.com/api/oauth/usage"
	modelsURL       = "https://api.anthropic.com/v1/models"
	tokenFileName   = ".claude_subscription_token"
	cliVersionFloor = "2.1.280"
	probeTTL        = 10 * time.Minute
	modelsTTL       = 5 * time.Minute
)

// Service owns the token file and the caches.
type Service struct {
	DataDir string
	DB      func() *sql.DB
	// ResolveProxy answers network.proxy "system" (nil: direct).
	ResolveProxy func(ctx context.Context, target string) (string, error)
	// Tests.
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration)
	Home  string
	// FindCLI locates the claude binary (findClaudeBinary); tests stub it.
	FindCLI func() string

	mu       sync.Mutex
	cached   any // cachedTokens: nil is null
	models   []any
	modelsAt time.Time
	refresh  sync.Mutex // one refresh at a time

	verMu     sync.Mutex
	version   string
	probedAt  time.Time
	probing   bool
	probeOnce sync.Once

	cloakMu  sync.Mutex
	deviceID string
	sessions map[string]*cloakSession
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) nowMs() float64 { return float64(s.now().UnixMilli()) }

func (s *Service) home() string {
	if s.Home != "" {
		return s.Home
	}
	h, _ := os.UserHomeDir()
	return h
}

func (s *Service) tokenPath() string { return filepath.Join(s.DataDir, tokenFileName) }

// Register adds the routes, in Node's order.
func (s *Service) Register(r *router.Registry) {
	s.startProbe()
	r.Handle(http.MethodGet, "/api/claude-subscription/status", Group, false, s.status)
	r.Handle(http.MethodPost, "/api/claude-subscription/tokens", Group, true, s.saveRoute)
	r.Handle(http.MethodDelete, "/api/claude-subscription/tokens", Group, false, s.logoutRoute)
	r.Handle(http.MethodGet, "/api/claude-subscription/profile", Group, false, s.profileRoute)
	r.Handle(http.MethodGet, "/api/claude-subscription/quota", Group, false, s.quotaRoute)
}

// ---- claimed CLI version ---------------------------------------------------

var semverRe = lazyre.New(`(\d+)\.(\d+)\.(\d+)`)

func compareSemver(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < 3; i++ {
		x, y := 0, 0
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x - y
		}
	}
	return 0
}

// FindClaudeBinary is findClaudeBinary() (electron/claude-cli-model.ts).
func FindClaudeBinary(home string) string {
	for _, c := range []string{
		filepath.Join(home, ".local/bin/claude"),
		"/usr/local/bin/claude",
		"/opt/homebrew/bin/claude",
		filepath.Join(home, ".local/share/mise/installs/node/22.22.0/bin/claude"),
	} {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	name := "claude"
	if runtime.GOOS == "windows" {
		name = "claude.exe"
	}
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if d == "" {
			continue
		}
		c := filepath.Join(d, name)
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

// startProbe is the constructor's refreshClaimedCliVersion().
func (s *Service) startProbe() { s.probeOnce.Do(func() { s.maybeProbe() }) }

// maybeProbe re-probes `claude --version` in the background when the last
// probe is older than the TTL (Node re-probes before each cloaked request;
// here every user-agent read may start one).
func (s *Service) maybeProbe() {
	s.verMu.Lock()
	if s.probing || (!s.probedAt.IsZero() && s.now().Sub(s.probedAt) < probeTTL) {
		s.verMu.Unlock()
		return
	}
	s.probing = true
	s.verMu.Unlock()
	go func() {
		next := ""
		find := s.FindCLI
		if find == nil {
			find = func() string { return FindClaudeBinary(s.home()) }
		}
		if bin := find(); bin != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			out, err := exec.CommandContext(ctx, bin, "--version").Output()
			cancel()
			if err == nil {
				if installed := semverRe.FindString(string(out)); installed != "" {
					next = cliVersionFloor
					if compareSemver(installed, cliVersionFloor) > 0 {
						next = installed
					}
				}
			}
		}
		s.verMu.Lock()
		if next != "" {
			s.version = next
		}
		s.probedAt = s.now()
		s.probing = false
		s.verMu.Unlock()
	}()
}

// UserAgent is getUserAgent().
func (s *Service) UserAgent() string {
	s.maybeProbe()
	s.verMu.Lock()
	v := s.version
	s.verMu.Unlock()
	if v == "" {
		v = cliVersionFloor
	}
	return "claude-cli/" + v + " (external, cli)"
}

// ---- token store -----------------------------------------------------------

// stored is getStoredTokens(): the parsed file, or nil (null) when it is
// missing or not JSON.
func (s *Service) stored() any {
	data, err := os.ReadFile(s.tokenPath())
	if err != nil {
		return nil
	}
	authbase.CloseSecret(s.tokenPath())
	v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(data)))
	if err != nil {
		return nil
	}
	return v
}

// save is saveTokens(): plaintext, as safeStorage is unavailable headless.
func (s *Service) save(tokens any) error {
	if err := authbase.WriteSecret(s.tokenPath(), jsonx.Marshal(tokens)); err != nil {
		log.Printf("[ClaudeSubscription] Failed to save tokens: %v", err)
		return errors.New("Failed to save tokens")
	}
	s.mu.Lock()
	s.cached = tokens
	s.mu.Unlock()
	return nil
}

// Logout is logout(): the cache and the file go; a missing file is fine.
func (s *Service) Logout() {
	s.mu.Lock()
	s.cached = nil
	s.mu.Unlock()
	_ = os.Remove(s.tokenPath())
}

func (s *Service) cachedTokens() any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cached
}

// IsAuthenticated is isAuthenticated().
func (s *Service) IsAuthenticated() bool { return s.stored() != nil }

// IsTokenValid is isTokenValid().
func (s *Service) IsTokenValid() bool {
	t := s.stored()
	if !authbase.Truthy(t) {
		return false
	}
	return expiresAt(t)-s.nowMs() > 60000
}

func expiresAt(t any) float64 {
	v, err := authbase.Get(t, "expires_at")
	if err != nil {
		return math.NaN()
	}
	return authbase.Number(v)
}

// AccountUUID is getAccountUuid().
func (s *Service) AccountUUID() any {
	t := s.cachedTokens()
	if !authbase.Truthy(t) {
		t = s.stored()
	}
	return authbase.Or(authbase.Opt(t, "account_uuid"), "")
}

func (s *Service) post(ctx context.Context, url string, headers []providers.Header, body []byte) (*providers.FetchResult, error) {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	res, err := providers.NetRequest(ctx, s.DB, s.ResolveProxy, method, authbase.URL(url), headers, body)
	if errors.Is(err, providers.ErrUnportedFetch) {
		return nil, errors.New("fetch failed")
	}
	return res, err
}

func parseJSON(res *providers.FetchResult) (any, error) {
	v, err := jsonx.Parse(res.Body)
	if err != nil {
		return nil, errors.New("Unexpected token in JSON")
	}
	return v, nil
}

// RefreshTokens is refreshTokens(): the new tokens, or the error Node
// throws. A refused refresh logs out.
func (s *Service) RefreshTokens(ctx context.Context) (any, error) {
	s.refresh.Lock()
	defer s.refresh.Unlock()
	cur := s.stored()
	rt := authbase.Opt(cur, "refresh_token")
	if !authbase.Truthy(cur) || !authbase.Truthy(rt) {
		return nil, errors.New("No refresh token available. Please re-authenticate.")
	}
	body := jsonx.NewObject()
	body.Set("grant_type", "refresh_token")
	body.Set("refresh_token", rt)
	body.Set("client_id", clientID)
	res, err := s.post(ctx, tokenURL, []providers.Header{
		{Name: "Content-Type", Value: "application/json"},
		{Name: "User-Agent", Value: s.UserAgent()},
	}, jsonx.Marshal(body))
	if err != nil {
		return nil, err
	}
	if !res.OK() {
		log.Printf("[ClaudeSubscription] Token refresh failed: %s", res.Text())
		s.Logout()
		return nil, errors.New("Failed to refresh tokens: " + strconv.Itoa(res.Status))
	}
	data, err := parseJSON(res)
	if err != nil {
		return nil, err
	}
	t := jsonx.NewObject()
	for _, k := range []string{"access_token", "refresh_token", "expires_in"} {
		v, err := authbase.Get(data, k)
		if err != nil {
			return nil, err
		}
		authbase.Set(t, k, v)
	}
	ein, _ := authbase.Get(data, "expires_in")
	t.Set("expires_at", s.nowMs()+authbase.Number(ein)*1000)
	for _, k := range []string{"token_type", "scope"} {
		v, _ := authbase.Get(data, k)
		authbase.Set(t, k, v)
	}
	acct, _ := authbase.Get(data, "account")
	authbase.Set(t, "account_uuid", authbase.Or(authbase.Opt(acct, "uuid"), authbase.Opt(cur, "account_uuid")))
	if err := s.save(t); err != nil {
		return nil, err
	}
	return t, nil
}

// AccessToken is getAccessToken().
func (s *Service) AccessToken(ctx context.Context) (any, error) {
	if c := s.cachedTokens(); authbase.Truthy(c) && expiresAt(c)-s.nowMs() > 300000 {
		return authbase.Opt(c, "access_token"), nil
	}
	t := s.stored()
	if t == nil {
		return nil, errors.New("Not authenticated. Please login first.")
	}
	if expiresAt(t)-s.nowMs() <= 300000 {
		nt, err := s.RefreshTokens(ctx)
		if err != nil {
			return nil, err
		}
		return authbase.Opt(nt, "access_token"), nil
	}
	s.mu.Lock()
	s.cached = t
	s.mu.Unlock()
	return authbase.Opt(t, "access_token"), nil
}

// ---- account endpoints -----------------------------------------------------

type cliCreds struct {
	token, subscriptionType any
}

// cliCredentials is getCliOAuthCredentials().
func (s *Service) cliCredentials() *cliCreds {
	parse := func(raw string) *cliCreds {
		v, err := jsonx.Parse([]byte(raw))
		if err != nil {
			return nil
		}
		oauth, err := authbase.Get(v, "claudeAiOauth")
		if err != nil {
			return nil
		}
		at := authbase.Opt(oauth, "accessToken")
		if !authbase.Truthy(at) {
			return nil
		}
		if exp := authbase.Opt(oauth, "expiresAt"); authbase.Truthy(exp) && authbase.Number(exp) <= s.nowMs()+60000 {
			return nil
		}
		return &cliCreds{at, authbase.Opt(oauth, "subscriptionType")}
	}
	if runtime.GOOS == "darwin" && !authbase.Testing() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		out, err := exec.CommandContext(ctx, "security", "find-generic-password", "-s", "Claude Code-credentials", "-w").Output()
		cancel()
		if err == nil {
			if c := parse(strings.TrimSpace(string(out))); c != nil {
				return c
			}
		}
	}
	for _, p := range []string{filepath.Join(s.home(), ".claude", ".credentials.json"), filepath.Join(s.home(), ".config", "claude", ".credentials.json")} {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if c := parse(jsonx.DecodeUTF8(data)); c != nil {
			return c
		}
	}
	return nil
}

// accountToken is getAccountAccessToken(): the CLI's credentials first.
func (s *Service) accountToken(ctx context.Context) (token, subscriptionType any, err error) {
	if c := s.cliCredentials(); c != nil {
		st := c.subscriptionType
		if authbase.Nullish(st) {
			st = nil
		}
		return c.token, st, nil
	}
	t, err := s.AccessToken(ctx)
	return t, nil, err
}

func (s *Service) oauthHeaders(token any) []providers.Header {
	return []providers.Header{
		{Name: "authorization", Value: "Bearer " + authbase.String(token)},
		{Name: "content-type", Value: "application/json"},
		{Name: "anthropic-beta", Value: "oauth-2025-04-20"},
		{Name: "user-agent", Value: s.UserAgent()},
	}
}

// Profile is getUserProfile(): {} on any failure.
func (s *Service) Profile(ctx context.Context) *jsonx.Object {
	out := jsonx.NewObject()
	token, _, err := s.accountToken(ctx)
	if err != nil {
		log.Printf("[ClaudeSubscription] Failed to get user profile: %v", err)
		return out
	}
	res, err := s.post(ctx, profileURL, s.oauthHeaders(token), nil)
	if err != nil || !res.OK() {
		return out
	}
	data, err := parseJSON(res)
	if err != nil {
		return out
	}
	acct, err := authbase.Get(data, "account")
	if err != nil || !authbase.Truthy(acct) {
		return out
	}
	email, _ := authbase.Get(acct, "email")
	if !authbase.Truthy(email) {
		email, _ = authbase.Get(acct, "email_address")
	}
	name, _ := authbase.Get(acct, "display_name")
	authbase.Set(out, "email", email)
	authbase.Set(out, "name", name)
	return out
}

func (s *Service) sleep(ctx context.Context, d time.Duration) {
	if s.Sleep != nil {
		s.Sleep(ctx, d)
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// Quota is getUsageQuota(): {} on any failure.
func (s *Service) Quota(ctx context.Context) *jsonx.Object {
	out, err := s.quota(ctx)
	if err != nil {
		log.Printf("[ClaudeSubscription] Failed to get usage quota: %v", err)
		return jsonx.NewObject()
	}
	return out
}

func (s *Service) quota(ctx context.Context) (*jsonx.Object, error) {
	token, subType, err := s.accountToken(ctx)
	if err != nil {
		return nil, err
	}
	h := s.oauthHeaders(token)
	res, err := s.post(ctx, usageURL, h, nil)
	if err != nil {
		return nil, err
	}
	if res.Status == 429 {
		ra := -1.0
		if v := res.Header.Values("Retry-After"); len(v) > 0 {
			ra = jsonx.StringToNumber(strings.Join(v, ", "))
		}
		if ra > 0 && ra <= 60 {
			s.sleep(ctx, time.Duration((ra+1)*float64(time.Second)))
			if res, err = s.post(ctx, usageURL, h, nil); err != nil {
				return nil, err
			}
		}
	}
	if !res.OK() {
		return jsonx.NewObject(), nil
	}
	data, err := parseJSON(res)
	if err != nil {
		return nil, err
	}
	out := jsonx.NewObject()
	for _, k := range [][2]string{{"fiveHour", "five_hour"}, {"sevenDay", "seven_day"}, {"sevenDayOpus", "seven_day_opus"}, {"sevenDaySonnet", "seven_day_sonnet"}} {
		w, err := authbase.Get(data, k[1])
		if err != nil {
			return nil, err
		}
		if authbase.Truthy(w) {
			win := jsonx.NewObject()
			u, _ := authbase.Get(w, "utilization")
			win.Set("utilization", authbase.Round(authbase.Number(u)))
			r, _ := authbase.Get(w, "resets_at")
			authbase.Set(win, "resetsAt", r)
			out.Set(k[0], win)
		}
	}
	out.Set("subscriptionType", subType)
	eu, err := authbase.Get(data, "extra_usage")
	if err != nil {
		return nil, err
	}
	if authbase.Truthy(authbase.Opt(eu, "is_enabled")) {
		x := jsonx.NewObject()
		x.Set("isEnabled", true)
		for _, k := range [][2]string{{"monthlyLimit", "monthly_limit"}, {"usedCredits", "used_credits"}, {"utilization", "utilization"}, {"currency", "currency"}} {
			v, _ := authbase.Get(eu, k[1])
			authbase.Set(x, k[0], v)
		}
		out.Set("extraUsage", x)
	}
	return out, nil
}

// ---- models ----------------------------------------------------------------

func staticModels() []any {
	m := func(id, name string, out float64) any {
		o := jsonx.NewObject()
		o.Set("id", id)
		o.Set("name", name)
		o.Set("maxInputTokens", 200000.0)
		o.Set("maxOutputTokens", out)
		return o
	}
	return []any{
		m("claude-sonnet-4-20250514", "Claude Sonnet 4", 64000),
		m("claude-3-5-sonnet-20241022", "Claude 3.5 Sonnet", 8192),
		m("claude-3-5-haiku-20241022", "Claude 3.5 Haiku", 8192),
		m("claude-3-opus-20240229", "Claude 3 Opus", 4096),
		m("claude-opus-4-20250514", "Claude Opus 4", 32000),
	}
}

// formEncode is URLSearchParams' application/x-www-form-urlencoded byte
// serializer.
func formEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '*', c == '-', c == '.', c == '_':
			b.WriteByte(c)
		case c == ' ':
			b.WriteByte('+')
		default:
			b.WriteString("%" + strings.ToUpper(strconv.FormatInt(int64(c)|0x100, 16)[1:]))
		}
	}
	return b.String()
}

// Models is fetchAvailableModels({force}).
func (s *Service) Models(ctx context.Context, force bool) []any {
	s.mu.Lock()
	if !force && s.models != nil && s.now().Sub(s.modelsAt) < modelsTTL {
		m := s.models
		s.mu.Unlock()
		return m
	}
	s.mu.Unlock()
	got, err := s.fetchModels(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		log.Printf("[ClaudeSubscription] Dynamic model fetch failed, falling back to static catalog: %v", err)
		if s.models != nil {
			return s.models
		}
		return staticModels()
	}
	s.models, s.modelsAt = got, s.now()
	return got
}

func (s *Service) fetchModels(ctx context.Context) ([]any, error) {
	token, _, err := s.accountToken(ctx)
	if err != nil {
		return nil, err
	}
	h := append(s.oauthHeaders(token), providers.Header{Name: "anthropic-version", Value: "2023-06-01"})
	collected := []any{}
	var after any
	for page := 0; page < 20; page++ {
		u := modelsURL + "?limit=1000"
		if authbase.Truthy(after) {
			u += "&after_id=" + formEncode(authbase.String(after))
		}
		res, err := s.post(ctx, u, h, nil)
		if err != nil {
			return nil, err
		}
		if !res.OK() {
			return nil, errors.New("models fetch HTTP " + strconv.Itoa(res.Status))
		}
		data, err := parseJSON(res)
		if err != nil {
			return nil, err
		}
		list, err := authbase.Get(data, "data")
		if err != nil {
			return nil, err
		}
		var items []any
		switch x := list.(type) {
		case []any:
			items = x
		case string:
			// for…of over a string: characters, none with an id.
		default:
			if !authbase.Nullish(list) {
				return nil, errors.New("data.data is not iterable")
			}
		}
		for _, m := range items {
			id := authbase.Opt(m, "id")
			if !authbase.Truthy(id) {
				continue
			}
			o := jsonx.NewObject()
			o.Set("id", id)
			dn, _ := authbase.Get(m, "display_name")
			o.Set("name", authbase.Or(dn, id))
			in, _ := authbase.Get(m, "max_input_tokens")
			authbase.Set(o, "maxInputTokens", in)
			out, _ := authbase.Get(m, "max_tokens")
			authbase.Set(o, "maxOutputTokens", out)
			collected = append(collected, o)
		}
		hm, _ := authbase.Get(data, "has_more")
		li, _ := authbase.Get(data, "last_id")
		if !authbase.Truthy(hm) || !authbase.Truthy(li) {
			break
		}
		after = li
	}
	if len(collected) == 0 {
		return nil, errors.New("models fetch returned empty list")
	}
	return collected, nil
}

// ---- routes ----------------------------------------------------------------

func fail(w http.ResponseWriter, r *http.Request, err error) error {
	httpx.JSON(w, r, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	return nil
}

func success(w http.ResponseWriter, r *http.Request) error {
	o := jsonx.NewObject()
	o.Set("success", true)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

func (s *Service) status(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	auth := s.IsAuthenticated()
	valid := auth && s.IsTokenValid()
	if auth && !valid {
		_, err := s.RefreshTokens(context.WithoutCancel(r.Context()))
		valid = err == nil
	}
	o := jsonx.NewObject()
	o.Set("authenticated", auth)
	o.Set("tokenValid", valid)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

func (s *Service) saveRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	t, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	at, _ := t.Val("access_token").(string)
	_, rtOK := t.Val("refresh_token").(string)
	if at == "" || !rtOK {
		httpx.JSON(w, r, http.StatusBadRequest, map[string]string{"error": "access_token and refresh_token are required"})
		return nil
	}
	expiresIn := numberOr0(t, "expires_in")
	ea := numberOr0(t, "expires_at")
	if ea == 0 {
		ea = s.nowMs() + expiresIn*1000
	}
	o := jsonx.NewObject()
	o.Set("access_token", at)
	o.Set("refresh_token", t.Val("refresh_token"))
	o.Set("expires_in", expiresIn)
	o.Set("expires_at", ea)
	tt, ok := t.Val("token_type").(string)
	if !ok {
		tt = "Bearer"
	}
	o.Set("token_type", tt)
	for _, k := range []string{"scope", "account_uuid"} {
		if v, ok := t.Val(k).(string); ok {
			o.Set(k, v)
		}
	}
	if err := s.save(o); err != nil {
		return fail(w, r, err)
	}
	return success(w, r)
}

// numberOr0 is Number(t[k]) || 0 (a missing key is undefined: NaN).
func numberOr0(t *jsonx.Object, k string) float64 {
	v, ok := t.Get(k)
	if !ok {
		return 0
	}
	n := jsonx.ToNumber(v)
	if math.IsNaN(n) || n == 0 {
		return 0
	}
	return n
}

func (s *Service) logoutRoute(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	s.Logout()
	return success(w, r)
}

func (s *Service) profileRoute(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	httpx.JSON(w, r, http.StatusOK, s.Profile(context.WithoutCancel(r.Context())))
	return nil
}

func (s *Service) quotaRoute(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	httpx.JSON(w, r, http.StatusOK, s.Quota(context.WithoutCancel(r.Context())))
	return nil
}

// ---- Node bridge -----------------------------------------------------------

// ServeNode answers Node's gated claudeSubscriptionService: {op, ...}
// gives {value} (absent for undefined) or {error} (the message Node
// throws).
func (s *Service) ServeNode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Op     string          `json:"op"`
		Tokens json.RawMessage `json:"tokens"`
		Force  bool            `json:"force"`
	}
	out := jsonx.NewObject()
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		out.Set("error", err.Error())
		httpx.JSON(w, r, http.StatusBadRequest, out)
		return
	}
	ctx := context.WithoutCancel(r.Context())
	var v any = authbase.Undefined
	var err error
	switch in.Op {
	case "getAccessToken":
		v, err = s.AccessToken(ctx)
	case "getAccountUuid":
		v = s.AccountUUID()
	case "refreshTokens":
		v, err = s.RefreshTokens(ctx)
	case "saveTokens":
		var t any
		if t, err = jsonx.Parse(in.Tokens); err == nil {
			err = s.save(t)
		}
	case "isAuthenticated":
		v = s.IsAuthenticated()
	case "isTokenValid":
		v = s.IsTokenValid()
	case "logout":
		s.Logout()
	case "getUserProfile":
		v = s.Profile(ctx)
	case "getUsageQuota":
		v = s.Quota(ctx)
	case "fetchAvailableModels":
		v = s.Models(ctx, in.Force)
	case "getUserAgent":
		v = s.UserAgent()
	default:
		out.Set("error", "unknown op "+in.Op)
		httpx.JSON(w, r, http.StatusBadRequest, out)
		return
	}
	if err != nil {
		out.Set("error", err.Error())
	} else {
		authbase.Set(out, "value", v)
	}
	httpx.JSON(w, r, http.StatusOK, out)
}
