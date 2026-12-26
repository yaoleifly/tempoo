// Package copilot is the Go owner of the GitHub Copilot accounts
// (electron/copilot-service.ts, server-go/PLAN.md "B16").
//
// Go is the only writer of <userData>/.copilot_accounts (and the one-time
// migration of the legacy .copilot_token), and the only place that
// exchanges a GitHub token for a Copilot API token or caches the model
// list. The three /api/copilot/accounts routes are served here; Node's
// copilotService reaches the same state over NodeBridgePath.
//
// Left to Node: the device flow (getAuthMessage / getCopilotToken /
// getUser) and the per-request fetch wrapper (createCopilotFetch), which
// asks for its token over the bridge.
package copilot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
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
const Group = "copilot"

// NodeBridgePath is where Node's copilotService asks.
const NodeBridgePath = "/__alma_go/copilot-node"

const (
	githubUserURL    = "https://api.github.com/user"
	copilotTokenURL  = "https://api.github.com/copilot_internal/v2/token"
	copilotModelsURL = "https://api.githubcopilot.com/models"
	accountsDirName  = ".copilot_accounts"
	legacyTokenName  = ".copilot_token"
	modelsTTL        = 5 * time.Minute
)

type kv = [2]string

// defaultHeaders is CONFIG.DEFAULT_HEADERS. accept-encoding leaves out br,
// which this port does not decode (PLAN.md "B16 result").
var defaultHeaders = []kv{
	{"accept", "application/json"},
	{"editor-version", "vscode/1.104.1"},
	{"editor-plugin-version", "copilot-chat/0.26.7"},
	{"content-type", "application/json"},
	{"user-agent", "GitHubCopilotChat/0.26.7"},
	{"accept-encoding", "gzip,deflate"},
}

// requestHeaders is COPILOT_REQUEST_HEADERS.
var requestHeaders = []kv{
	{"Copilot-Integration-Id", "vscode-chat"},
	{"User-Agent", "GitHubCopilotChat/0.26.7"},
	{"Editor-Version", "vscode/1.104.1"},
	{"Editor-Plugin-Version", "copilot-chat/0.26.7"},
	{"editor-version", "vscode/1.104.1"},
	{"editor-plugin-version", "copilot-chat/0.26.7"},
}

// AccountIDRe is COPILOT_ACCOUNT_ID_RE (electron/server.ts).
var AccountIDRe = lazyre.New(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Service owns the account store and the caches.
type Service struct {
	DataDir string
	DB      func() *sql.DB
	// Client is net.fetch (nil: providers.GlobalClient(DB)).
	Client *http.Client
	Now    func() time.Time

	mu        sync.Mutex
	tokens    map[string]any // per-account Copilot API token responses
	models    []any
	modelsAt  time.Time
	migrated  bool
	migrateMu sync.Mutex
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) dir() string                { return filepath.Join(s.DataDir, accountsDirName) }
func (s *Service) legacy() string             { return filepath.Join(s.DataDir, legacyTokenName) }
func (s *Service) tokenPath(id string) string { return filepath.Join(s.dir(), id+".token") }
func (s *Service) metaPath(id string) string  { return filepath.Join(s.dir(), id+".json") }

// Register adds the routes, in Node's order.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/copilot/accounts", Group, false, s.listRoute)
	r.Handle(http.MethodPost, "/api/copilot/accounts", Group, true, s.saveRoute)
	r.Handle(http.MethodDelete, "/api/copilot/accounts/:id", Group, false, s.removeRoute)
}

// ---- store -----------------------------------------------------------------

func (s *Service) ensureDir() error { return os.MkdirAll(s.dir(), 0o755) }

func (s *Service) saveToken(id, token string) error {
	if err := s.ensureDir(); err != nil {
		return err
	}
	return authbase.WriteSecret(s.tokenPath(id), []byte(token))
}

func (s *Service) saveMeta(info *jsonx.Object, id string) error {
	if err := s.ensureDir(); err != nil {
		return err
	}
	return os.WriteFile(s.metaPath(id), jsonx.Marshal(info), 0o644)
}

// accessToken is getAccountAccessToken(): nil when unreadable.
func (s *Service) accessToken(id string) *string {
	data, err := os.ReadFile(s.tokenPath(id))
	if err != nil {
		return nil
	}
	authbase.CloseSecret(s.tokenPath(id))
	t := jsonx.DecodeUTF8(data)
	return &t
}

// ListAccounts is listAccounts(): every parseable <id>.json, in readdir
// order.
func (s *Service) ListAccounts() ([]any, error) {
	if err := s.ensureDir(); err != nil {
		return nil, err
	}
	ents, err := os.ReadDir(s.dir())
	if err != nil {
		return []any{}, nil
	}
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	out := []any{}
	for _, n := range names {
		if !strings.HasSuffix(n, ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.dir(), n))
		if err != nil {
			continue
		}
		v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(data)))
		if err != nil {
			continue
		}
		out = append(out, v)
	}
	return out, nil
}

// RemoveAccount is removeAccount().
func (s *Service) RemoveAccount(id string) {
	s.mu.Lock()
	delete(s.tokens, id)
	s.mu.Unlock()
	_ = os.Remove(s.tokenPath(id))
	_ = os.Remove(s.metaPath(id))
}

// accountInfo is {id, username, avatar} (undefined values dropped).
func accountInfo(id, login, avatar any) *jsonx.Object {
	o := jsonx.NewObject()
	authbase.Set(o, "id", id)
	authbase.Set(o, "username", login)
	authbase.Set(o, "avatar", avatar)
	return o
}

// migrate is migrateLegacyToken(), once.
func (s *Service) migrate(ctx context.Context) {
	s.migrateMu.Lock()
	defer s.migrateMu.Unlock()
	if s.migrated {
		return
	}
	s.migrated = true
	if _, err := os.Stat(s.legacy()); err != nil {
		return
	}
	accounts, err := s.ListAccounts()
	if err != nil {
		log.Printf("[Copilot] Failed to migrate legacy token: %v", err)
		return
	}
	if len(accounts) > 0 {
		_ = os.Remove(s.legacy())
		return
	}
	data, err := os.ReadFile(s.legacy())
	if err != nil {
		log.Printf("[Copilot] Failed to migrate legacy token: %v", err)
		return
	}
	token := jsonx.DecodeUTF8(data)
	if token == "" {
		return
	}
	var username, avatar any = "default", ""
	if login, av, err := s.getUser(ctx, token); err == nil {
		username, avatar = login, av
	}
	id := authbase.String(username)
	if err := s.saveToken(id, token); err != nil {
		log.Printf("[Copilot] Failed to migrate legacy token: %v", err)
		return
	}
	if err := s.saveMeta(accountInfo(username, username, avatar), id); err != nil {
		log.Printf("[Copilot] Failed to migrate legacy token: %v", err)
		return
	}
	_ = os.Remove(s.legacy())
	log.Printf("[Copilot] Migrated legacy token to account: %s", id)
}

// IsAuthenticated is isAuthenticated().
func (s *Service) IsAuthenticated(ctx context.Context) (bool, error) {
	s.migrate(ctx)
	a, err := s.ListAccounts()
	return len(a) > 0, err
}

// ---- network ---------------------------------------------------------------

func (s *Service) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return providers.GlobalClient(s.DB)
}

// do is net.fetch(url, {method, headers, body}): the status and the body
// read whole (gzip / deflate decoded).
func (s *Service) do(ctx context.Context, method, rawURL string, headers []kv, body []byte) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		rd = strings.NewReader(string(body))
	}
	req, err := http.NewRequestWithContext(ctx, method, authbase.URL(rawURL), rd)
	if err != nil {
		return 0, nil, err
	}
	// new Headers(record): case-insensitive duplicates joined with ", ".
	for _, h := range headers {
		if old := req.Header.Values(h[0]); len(old) > 0 {
			req.Header.Set(h[0], old[0]+", "+h[1])
		} else {
			req.Header.Set(h[0], h[1])
		}
	}
	resp, err := s.client().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := providers.ReadBody(resp)
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, data, nil
}

// merged is {...base, ...extra}: an existing key keeps its place and
// takes the new value; a new key (case counts) is appended.
func merged(base []kv, extra ...kv) []kv {
	out := append([]kv{}, base...)
next:
	for _, e := range extra {
		for i := range out {
			if out[i][0] == e[0] {
				out[i][1] = e[1]
				continue next
			}
		}
		out = append(out, e)
	}
	return out
}

// getUser is getUser(): login and avatar_url, or an error (Node words
// every failure 'Failed to get GitHub user info').
func (s *Service) getUser(ctx context.Context, token string) (login, avatar any, err error) {
	status, body, err := s.do(ctx, http.MethodGet, githubUserURL, []kv{
		{"Connection", "keep-alive"},
		{"user-agent", "GitHubCopilotChat/0.26.7"},
		{"Sec-Fetch-Site", "none"},
		{"Sec-Fetch-Mode", "no-cors"},
		{"Sec-Fetch-Dest", "empty"},
		{"accept", "application/json"},
		{"authorization", "token " + token},
	}, nil)
	fail := errors.New("Failed to get GitHub user info")
	if err != nil || status < 200 || status > 299 {
		return nil, nil, fail
	}
	data, err := jsonx.Parse(body)
	if err != nil {
		return nil, nil, fail
	}
	if login, err = authbase.Get(data, "login"); err != nil {
		return nil, nil, fail
	}
	avatar, _ = authbase.Get(data, "avatar_url")
	return login, avatar, nil
}

// SaveCopilotToken is saveCopilotToken(token, accountId?).
func (s *Service) SaveCopilotToken(ctx context.Context, token, accountID string) (*jsonx.Object, error) {
	fail := errors.New("Failed to save token")
	login, avatar, err := s.getUser(ctx, token)
	if err != nil {
		return nil, fail
	}
	var id any = accountID
	if accountID == "" {
		id = login
	}
	ids := authbase.String(id)
	if err := s.saveToken(ids, token); err != nil {
		return nil, fail
	}
	info := accountInfo(id, login, avatar)
	if err := s.saveMeta(info, ids); err != nil {
		return nil, fail
	}
	return info, nil
}

// SaveAccount is saveAccount(token, {login, avatar}).
func (s *Service) SaveAccount(token, login string, avatar any) (*jsonx.Object, error) {
	if err := s.saveToken(login, token); err != nil {
		return nil, err
	}
	info := accountInfo(login, login, avatar)
	if err := s.saveMeta(info, login); err != nil {
		return nil, err
	}
	return info, nil
}

type svcError struct{ msg string }

func (e *svcError) Error() string { return e.msg }

// TokenForAccount is getTokenForAccount(id, customHeaders?).
func (s *Service) TokenForAccount(ctx context.Context, id string, custom []kv) (any, error) {
	v, err := s.tokenForAccount(ctx, id, custom)
	var se *svcError
	if err != nil && !errors.As(err, &se) {
		log.Printf("Failed to get copilot token: %v", err)
		return nil, errors.New("Failed to get Copilot API token")
	}
	return v, err
}

func (s *Service) tokenForAccount(ctx context.Context, id string, custom []kv) (any, error) {
	at := s.accessToken(id)
	if at == nil || *at == "" {
		return nil, &svcError{`No access token found for account "` + id + `". Please authenticate first.`}
	}
	s.mu.Lock()
	cached, ok := s.tokens[id]
	s.mu.Unlock()
	if ok && authbase.Truthy(cached) {
		ea, err := authbase.Get(cached, "expires_at")
		if err != nil {
			return nil, err
		}
		if authbase.Number(ea)-float64(s.now().Unix()) > 300 {
			return cached, nil
		}
	}
	status, body, err := s.do(ctx, http.MethodGet, copilotTokenURL, merged(merged(defaultHeaders, custom...), kv{"authorization", "token " + *at}), nil)
	if err != nil {
		return nil, err
	}
	if status < 200 || status > 299 {
		if status == 401 {
			s.RemoveAccount(id)
			return nil, &svcError{"Access token expired. Please re-authenticate."}
		}
		return nil, fmt.Errorf("HTTP error: %d", status)
	}
	data, err := jsonx.Parse(body)
	if err != nil {
		return nil, err
	}
	e, err := authbase.Get(data, "error")
	if err != nil {
		return nil, err
	}
	if authbase.Truthy(e) {
		return nil, &svcError{"Failed to get Copilot token: " + authbase.String(e)}
	}
	s.mu.Lock()
	if s.tokens == nil {
		s.tokens = map[string]any{}
	}
	s.tokens[id] = data
	s.mu.Unlock()
	return data, nil
}

// Token is getToken(customHeaders?): the first account's.
func (s *Service) Token(ctx context.Context, custom []kv) (any, error) {
	s.migrate(ctx)
	accounts, err := s.ListAccounts()
	if err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return nil, errors.New("No access token found. Please authenticate first.")
	}
	id, err := authbase.Get(accounts[0], "id")
	if err != nil {
		return nil, err
	}
	return s.TokenForAccount(ctx, authbase.String(id), custom)
}

// ---- models ----------------------------------------------------------------

func (s *Service) requestModels(ctx context.Context, token string) (any, error) {
	status, body, err := s.do(ctx, http.MethodGet, copilotModelsURL, merged(requestHeaders, kv{"Authorization", "Bearer " + token}), nil)
	if err != nil {
		return nil, err
	}
	if status < 200 || status > 299 {
		return nil, fmt.Errorf("HTTP error: %d", status)
	}
	data, err := jsonx.Parse(body)
	if err != nil {
		return nil, err
	}
	return authbase.Get(data, "data")
}

// pickerModels is requestModelList(...).filter(isPickerModel).
func pickerModels(list any) ([]any, error) {
	arr, ok := list.([]any)
	if !ok {
		return nil, errors.New("filter is not a function")
	}
	out := []any{}
	for _, m := range arr {
		caps, err := authbase.Get(m, "capabilities")
		if err != nil {
			return nil, err
		}
		typ, err := authbase.Get(caps, "type")
		if err != nil {
			return nil, err
		}
		if typ != "chat" {
			continue
		}
		pe, _ := authbase.Get(m, "model_picker_enabled")
		pc, _ := authbase.Get(m, "model_picker_category")
		if authbase.Truthy(pe) || !authbase.Nullish(pc) {
			out = append(out, m)
		}
	}
	return out, nil
}

func policyDisabled(m any) bool {
	return authbase.Opt(authbase.Opt(m, "policy"), "state") == "disabled"
}

// encodeURIComponent for a model id.
func encodeURIComponent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// jsGreater is a > b for two JSON values (strings compare by UTF-16 code
// units, everything else as numbers).
func jsGreater(a, b any) bool {
	as, aok := a.(string)
	bs, bok := b.(string)
	if aok && bok {
		return utf16Less(bs, as)
	}
	x, y := authbase.Number(a), authbase.Number(b)
	return x > y
}

func utf16Less(a, b string) bool {
	ua, ub := toUTF16(a), toUTF16(b)
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			return ua[i] < ub[i]
		}
	}
	return len(ua) < len(ub)
}

func toUTF16(s string) []uint16 {
	out := make([]uint16, 0, len(s))
	for _, r := range s {
		if r >= 0x10000 {
			r -= 0x10000
			out = append(out, uint16(0xD800+(r>>10)), uint16(0xDC00+(r&0x3FF)))
		} else {
			out = append(out, uint16(r))
		}
	}
	return out
}

// FetchModels is fetchModels(accountId?).
func (s *Service) FetchModels(ctx context.Context, accountID string) ([]any, error) {
	models, err := s.fetchModels(ctx, accountID)
	if err != nil {
		log.Printf("Failed to get Copilot models: %v", err)
		return nil, errors.New("Failed to get Copilot models")
	}
	return models, nil
}

func (s *Service) fetchModels(ctx context.Context, accountID string) ([]any, error) {
	var tok any
	var err error
	if accountID != "" {
		tok, err = s.TokenForAccount(ctx, accountID, nil)
	} else {
		tok, err = s.Token(ctx, nil)
	}
	if err != nil {
		return nil, err
	}
	tv, err := authbase.Get(tok, "token")
	if err != nil {
		return nil, err
	}
	token := authbase.String(tv)
	list, err := s.requestModels(ctx, token)
	if err != nil {
		return nil, err
	}
	items, err := pickerModels(list)
	if err != nil {
		return nil, err
	}
	var gated []any
	for _, m := range items {
		if policyDisabled(m) {
			gated = append(gated, m)
		}
	}
	if len(gated) > 0 {
		var wg sync.WaitGroup
		for _, m := range gated {
			id := authbase.String(authbase.Opt(m, "id"))
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _, _ = s.do(ctx, http.MethodPost, copilotModelsURL+"/"+encodeURIComponent(id)+"/policy",
					merged(requestHeaders, kv{"Authorization", "Bearer " + token}, kv{"content-type", "application/json"}), []byte(`{"state":"enabled"}`))
			}()
		}
		wg.Wait()
		if list, err = s.requestModels(ctx, token); err != nil {
			return nil, err
		}
		if items, err = pickerModels(list); err != nil {
			return nil, err
		}
	}
	// Group by name, keeping the highest version (Map insertion order).
	var order []string
	byName := map[string]any{}
	for _, m := range items {
		if policyDisabled(m) {
			continue
		}
		name := authbase.Opt(m, "name")
		key := jsonx.MarshalString(name)
		if authbase.IsUndef(name) {
			key = "undefined"
		}
		old, ok := byName[key]
		if !ok {
			order = append(order, key)
			byName[key] = m
		} else if jsGreater(authbase.Opt(m, "version"), authbase.Opt(old, "version")) {
			byName[key] = m
		}
	}
	models := []any{}
	for _, k := range order {
		m := byName[k]
		caps, _ := authbase.Get(m, "capabilities")
		limits, err := authbase.Get(caps, "limits")
		if err != nil {
			return nil, err
		}
		supports, err := authbase.Get(caps, "supports")
		if err != nil {
			return nil, err
		}
		if _, err := authbase.Get(limits, "max_prompt_tokens"); err != nil {
			return nil, err
		}
		if _, err := authbase.Get(supports, "streaming"); err != nil {
			return nil, err
		}
		eps := authbase.Or(authbase.Opt(m, "supported_endpoints"), []any{})
		useResponses := false
		switch x := eps.(type) {
		case []any:
			for _, e := range x {
				if e == "/responses" {
					useResponses = true
				}
			}
		case string:
			useResponses = strings.Contains(x, "/responses")
		default:
			return nil, errors.New("supportedEndpoints.includes is not a function")
		}
		o := jsonx.NewObject()
		authbase.Set(o, "id", authbase.Opt(m, "id"))
		authbase.Set(o, "name", authbase.Opt(m, "name"))
		authbase.Set(o, "tokenizer", authbase.Opt(caps, "tokenizer"))
		authbase.Set(o, "maxInputTokens", authbase.Opt(limits, "max_prompt_tokens"))
		authbase.Set(o, "maxOutputTokens", authbase.Opt(limits, "max_output_tokens"))
		authbase.Set(o, "streaming", authbase.Opt(supports, "streaming"))
		authbase.Set(o, "tools", authbase.Opt(supports, "tool_calls"))
		o.Set("useResponses", useResponses)
		models = append(models, o)
	}
	s.mu.Lock()
	s.models, s.modelsAt = models, s.now()
	s.mu.Unlock()
	return models, nil
}

// Models is getModels(accountId?): a non-empty cache younger than 5 min.
func (s *Service) Models(ctx context.Context, accountID string) ([]any, error) {
	s.mu.Lock()
	if len(s.models) > 0 && s.now().Sub(s.modelsAt) < modelsTTL {
		m := s.models
		s.mu.Unlock()
		return m, nil
	}
	s.mu.Unlock()
	return s.FetchModels(ctx, accountID)
}

// ClearModelsCache is clearModelsCache().
func (s *Service) ClearModelsCache() {
	s.mu.Lock()
	s.models, s.modelsAt = nil, time.Time{}
	s.mu.Unlock()
}

// ---- routes ----------------------------------------------------------------

func fail(w http.ResponseWriter, r *http.Request, err error) error {
	httpx.JSON(w, r, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	return nil
}

func (s *Service) listRoute(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ctx := context.WithoutCancel(r.Context())
	auth, err := s.IsAuthenticated(ctx)
	if err != nil {
		return fail(w, r, err)
	}
	accounts, err := s.ListAccounts()
	if err != nil {
		return fail(w, r, err)
	}
	o := jsonx.NewObject()
	o.Set("authenticated", auth)
	o.Set("accounts", accounts)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

func (s *Service) saveRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	token, _ := b.Val("accessToken").(string)
	if token == "" {
		httpx.JSON(w, r, http.StatusBadRequest, map[string]string{"error": "accessToken is required"})
		return nil
	}
	var info *jsonx.Object
	var err error
	if username, _ := b.Val("username").(string); username != "" {
		if !AccountIDRe.MatchString(username) {
			httpx.JSON(w, r, http.StatusBadRequest, map[string]string{"error": "invalid username"})
			return nil
		}
		avatar, _ := b.Val("avatar").(string)
		info, err = s.SaveAccount(token, username, avatar)
	} else {
		info, err = s.SaveCopilotToken(context.WithoutCancel(r.Context()), token, "")
	}
	if err != nil {
		return fail(w, r, err)
	}
	s.ClearModelsCache()
	httpx.JSON(w, r, http.StatusOK, info)
	return nil
}

func (s *Service) removeRoute(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	id := router.Param(r, "id")
	if !AccountIDRe.MatchString(id) {
		httpx.JSON(w, r, http.StatusBadRequest, map[string]string{"error": "invalid account id"})
		return nil
	}
	s.RemoveAccount(id)
	s.ClearModelsCache()
	o := jsonx.NewObject()
	o.Set("success", true)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// ---- Node bridge -----------------------------------------------------------

// ServeNode answers Node's gated copilotService: {op, ...} gives {value}
// (absent for undefined) or {error} (the message Node throws).
func (s *Service) ServeNode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Op            string          `json:"op"`
		AccountID     string          `json:"accountId"`
		AccessToken   string          `json:"accessToken"`
		Login         string          `json:"login"`
		Avatar        json.RawMessage `json:"avatar"`
		ModelID       string          `json:"modelId"`
		CustomHeaders map[string]any  `json:"customHeaders"`
		HeaderOrder   []string        `json:"headerOrder"`
	}
	out := jsonx.NewObject()
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		out.Set("error", err.Error())
		httpx.JSON(w, r, http.StatusBadRequest, out)
		return
	}
	var custom []kv
	for _, k := range in.HeaderOrder {
		if v, ok := in.CustomHeaders[k]; ok {
			custom = append(custom, kv{k, authbase.String(v)})
		}
	}
	ctx := context.WithoutCancel(r.Context())
	var v any = authbase.Undefined
	var err error
	switch in.Op {
	case "listAccounts":
		v, err = s.ListAccounts()
	case "isAuthenticated":
		v, err = s.IsAuthenticated(ctx)
	case "isAccountAuthenticated":
		_, statErr := os.Stat(s.tokenPath(in.AccountID))
		v = statErr == nil
	case "getAccountMeta":
		v = nil
		if data, rerr := os.ReadFile(s.metaPath(in.AccountID)); rerr == nil {
			if p, perr := jsonx.Parse([]byte(jsonx.DecodeUTF8(data))); perr == nil {
				v = p
			}
		}
	case "saveCopilotToken":
		v, err = s.SaveCopilotToken(ctx, in.AccessToken, in.AccountID)
	case "saveAccount":
		var avatar any = authbase.Undefined
		if len(in.Avatar) > 0 {
			if avatar, err = jsonx.Parse(in.Avatar); err != nil {
				break
			}
		}
		v, err = s.SaveAccount(in.AccessToken, in.Login, avatar)
	case "removeAccount":
		s.RemoveAccount(in.AccountID)
	case "logout":
		if in.AccountID != "" {
			s.RemoveAccount(in.AccountID)
		} else {
			var accounts []any
			if accounts, err = s.ListAccounts(); err == nil {
				for _, a := range accounts {
					s.RemoveAccount(authbase.String(authbase.Opt(a, "id")))
				}
			} else {
				err = errors.New("Failed to logout")
			}
		}
	case "getTokenForAccount":
		v, err = s.TokenForAccount(ctx, in.AccountID, custom)
	case "getToken":
		v, err = s.Token(ctx, custom)
	case "getModels":
		v, err = s.Models(ctx, in.AccountID)
	case "fetchModels":
		v, err = s.FetchModels(ctx, in.AccountID)
	case "isModelUsingResponses":
		use := false
		if models, merr := s.Models(ctx, ""); merr == nil {
			for _, m := range models {
				if authbase.Opt(m, "id") == in.ModelID {
					use = authbase.Opt(m, "useResponses") == true
					break
				}
			}
		}
		v = use
	case "clearModelsCache":
		s.ClearModelsCache()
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
