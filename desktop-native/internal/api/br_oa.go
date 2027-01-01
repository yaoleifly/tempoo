package api

// OAuth sign-in routes for the native app (server-patches/oauth-signin.patch):
// MCP remote authorization driven over HTTP, Copilot account storage and
// Claude subscription token storage. Electron reaches the same services over
// its preload (window.mcpOAuth, window.copilot, window.claudeSubscription).

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

// BrOaMissing reports whether err is the 404 an older server (without the
// oauth-signin routes) answers.
func BrOaMissing(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// BrOaMCPStatus is MCPOAuthStatus.
type BrOaMCPStatus struct {
	IsAuthorized bool    `json:"isAuthorized"`
	NeedsReauth  bool    `json:"needsReauth"`
	ExpiresAt    float64 `json:"expiresAt,omitempty"`
	Scope        string  `json:"scope,omitempty"`
	Error        string  `json:"error,omitempty"`
}

// BrOaMCPFlow is a server-side MCP OAuth flow: status is idle, pending,
// redirect (AuthURL set) or done (Success / Error set).
type BrOaMCPFlow struct {
	Status  string `json:"status"`
	AuthURL string `json:"authUrl,omitempty"`
	Success bool   `json:"success,omitempty"`
	Error   string `json:"error,omitempty"`
}

func brOaMCPPath(id, tail string) string {
	return "/api/mcp-servers/" + url.PathEscape(id) + "/oauth" + tail
}

// BrOaMCPStatus is window.mcpOAuth.getStatus.
func (c *Client) BrOaMCPStatus(ctx context.Context, id string) (BrOaMCPStatus, error) {
	var s BrOaMCPStatus
	err := c.do(ctx, http.MethodGet, brOaMCPPath(id, "/status"), nil, &s)
	return s, err
}

// BrOaMCPStart starts the authorization of server id (a server id, or
// "pending:<url>" while adding one). The server answers once it knows the
// authorization URL, or once the flow ended without needing one.
func (c *Client) BrOaMCPStart(ctx context.Context, id, serverURL string) (BrOaMCPFlow, error) {
	var f BrOaMCPFlow
	err := c.do(ctx, http.MethodPost, brOaMCPPath(id, "/start"), map[string]any{"serverUrl": serverURL}, &f)
	return f, err
}

// BrOaMCPFlowState polls the flow BrOaMCPStart began.
func (c *Client) BrOaMCPFlowState(ctx context.Context, id string) (BrOaMCPFlow, error) {
	var f BrOaMCPFlow
	err := c.do(ctx, http.MethodGet, brOaMCPPath(id, "/flow"), nil, &f)
	return f, err
}

// BrOaMCPCancel abandons a pending authorization.
func (c *Client) BrOaMCPCancel(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, brOaMCPPath(id, "/cancel"), map[string]any{}, nil)
}

// BrOaMCPRevoke is window.mcpOAuth.revoke.
func (c *Client) BrOaMCPRevoke(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, brOaMCPPath(id, ""), nil, nil)
}

// BrOaCopilotAccount is CopilotAccountInfo.
type BrOaCopilotAccount struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Avatar   string `json:"avatar"`
}

// BrOaCopilotAccounts is copilot.isAuthenticated + listAccounts.
func (c *Client) BrOaCopilotAccounts(ctx context.Context) (bool, []BrOaCopilotAccount, error) {
	var out struct {
		Authenticated bool                 `json:"authenticated"`
		Accounts      []BrOaCopilotAccount `json:"accounts"`
	}
	err := c.do(ctx, http.MethodGet, "/api/copilot/accounts", nil, &out)
	return out.Authenticated, out.Accounts, err
}

// BrOaCopilotSave stores a device-flow access token for the GitHub user
// the app fetched (copilot.saveCopilotToken).
func (c *Client) BrOaCopilotSave(ctx context.Context, accessToken, username, avatar string) (BrOaCopilotAccount, error) {
	var a BrOaCopilotAccount
	err := c.do(ctx, http.MethodPost, "/api/copilot/accounts",
		map[string]any{"accessToken": accessToken, "username": username, "avatar": avatar}, &a)
	return a, err
}

// BrOaCopilotRemove is copilot.removeAccount.
func (c *Client) BrOaCopilotRemove(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/copilot/accounts/"+url.PathEscape(id), nil, nil)
}

// BrOaClaudeTokens is ClaudeOAuthTokens.
type BrOaClaudeTokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	ExpiresAt    int64  `json:"expires_at"`
	TokenType    string `json:"token_type"`
	Scope        string `json:"scope,omitempty"`
	AccountUUID  string `json:"account_uuid,omitempty"`
}

// BrOaClaudeStatus is claudeSubscription.isAuthenticated + isTokenValid
// (with the refresh the settings page tries on an expired token).
func (c *Client) BrOaClaudeStatus(ctx context.Context) (authenticated, valid bool, err error) {
	var out struct {
		Authenticated bool `json:"authenticated"`
		TokenValid    bool `json:"tokenValid"`
	}
	err = c.do(ctx, http.MethodGet, "/api/claude-subscription/status", nil, &out)
	return out.Authenticated, out.TokenValid, err
}

// BrOaClaudeSave stores the tokens of a completed PKCE exchange.
func (c *Client) BrOaClaudeSave(ctx context.Context, t BrOaClaudeTokens) error {
	return c.do(ctx, http.MethodPost, "/api/claude-subscription/tokens", t, nil)
}

// BrOaClaudeLogout is claudeSubscription.logout.
func (c *Client) BrOaClaudeLogout(ctx context.Context) error {
	return c.do(ctx, http.MethodDelete, "/api/claude-subscription/tokens", nil, nil)
}

// BrOaClaudeQuotaWindow is ClaudeQuotaWindow.
type BrOaClaudeQuotaWindow struct {
	Utilization float64 `json:"utilization"`
	ResetsAt    string  `json:"resetsAt"`
}

// BrOaClaudeQuota is ClaudeUsageQuota's windows.
type BrOaClaudeQuota struct {
	FiveHour       *BrOaClaudeQuotaWindow `json:"fiveHour,omitempty"`
	SevenDay       *BrOaClaudeQuotaWindow `json:"sevenDay,omitempty"`
	SevenDayOpus   *BrOaClaudeQuotaWindow `json:"sevenDayOpus,omitempty"`
	SevenDaySonnet *BrOaClaudeQuotaWindow `json:"sevenDaySonnet,omitempty"`
}

// BrOaClaudeProfile is claudeSubscription.getUserProfile's email.
func (c *Client) BrOaClaudeProfile(ctx context.Context) (string, error) {
	var out struct {
		Email string `json:"email"`
	}
	err := c.do(ctx, http.MethodGet, "/api/claude-subscription/profile", nil, &out)
	return out.Email, err
}

// BrOaClaudeQuotaGet is claudeSubscription.getQuota.
func (c *Client) BrOaClaudeQuotaGet(ctx context.Context) (BrOaClaudeQuota, error) {
	var q BrOaClaudeQuota
	err := c.do(ctx, http.MethodGet, "/api/claude-subscription/quota", nil, &q)
	return q, err
}

// AgyUsageWindow is one row of `agy usage` (electron/agy-usage.ts).
type AgyUsageWindow struct {
	Group     string  `json:"group"`
	Window    string  `json:"window"`
	Remaining float64 `json:"remaining"`
	ResetsAt  string  `json:"resetsAt,omitempty"`
}

// AgyUsage reads the Antigravity CLI's quota (Discord: GuanM).
func (c *Client) AgyUsage(ctx context.Context) ([]AgyUsageWindow, error) {
	var out struct {
		Windows []AgyUsageWindow `json:"windows"`
	}
	err := c.do(ctx, http.MethodGet, "/api/acp/agy-usage", nil, &out)
	return out.Windows, err
}

// GatewayQuotaWindow is one allowance of a Magpie card: Used percent of it
// is spent. Group names the models that share it, when a card has several;
// Text is a row with no share to draw.
type GatewayQuotaWindow struct {
	Name          string  `json:"name"`
	Group         string  `json:"group,omitempty"`
	Used          float64 `json:"used"`
	Display       string  `json:"display,omitempty"`
	Text          string  `json:"text,omitempty"`
	Unlimited     bool    `json:"unlimited,omitempty"`
	ResetsAt      string  `json:"resetsAt,omitempty"`
	WindowSeconds int     `json:"windowSeconds,omitempty"`
}

// GatewayQuotaCard is one account's or key's allowance in Magpie. AsOf is
// set when the numbers are from then and not from the last read.
type GatewayQuotaCard struct {
	Name    string               `json:"name"`
	Account string               `json:"account,omitempty"`
	Plan    string               `json:"plan,omitempty"`
	Balance string               `json:"balance,omitempty"`
	AsOf    string               `json:"asOf,omitempty"`
	Windows []GatewayQuotaWindow `json:"windows"`
}

// GatewayQuotas reads what a Magpie provider's gateway knows of its
// accounts' allowances (Discord: lzyleo.); refresh has Magpie ask the
// vendors again first. reason says why there are no cards.
func (c *Client) GatewayQuotas(ctx context.Context, provider string, refresh bool) (cards []GatewayQuotaCard, reason string, err error) {
	var out struct {
		Cards  []GatewayQuotaCard `json:"cards"`
		Reason string             `json:"reason"`
	}
	method, path := http.MethodGet, "/api/providers/"+url.PathEscape(provider)+"/gateway-quotas"
	if refresh {
		method, path = http.MethodPost, path+"/refresh"
	}
	err = c.do(ctx, method, path, nil, &out)
	return out.Cards, out.Reason, err
}

// QuotaAccount is one account's allowance, wherever its agents run: an own
// login of this computer, or one in Magpie. Provider and Icon say whose.
type QuotaAccount struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Icon     string `json:"icon,omitempty"`
	// Label is what the person calls a further login of an agent.
	Label string `json:"label,omitempty"`
	// Machine is the other computer the login is on, "" for this one's.
	Machine string `json:"machine,omitempty"`
	GatewayQuotaCard
}

// QuotaReply is the answer to GET /api/quotas. Pending is that some are
// still being read.
type QuotaReply struct {
	Accounts []QuotaAccount `json:"accounts"`
	Pending  bool           `json:"pending"`
}

// QuotaPath is the route of the accounts' allowances; refresh asks the
// vendors again first.
func QuotaPath(refresh bool) (method, path string) {
	if refresh {
		return http.MethodPost, "/api/quotas/refresh"
	}
	return http.MethodGet, "/api/quotas"
}

// Quotas reads what is left on every account.
func (c *Client) Quotas(ctx context.Context, refresh bool) (out QuotaReply, err error) {
	method, path := QuotaPath(refresh)
	err = c.do(ctx, method, path, nil, &out)
	return out, err
}
