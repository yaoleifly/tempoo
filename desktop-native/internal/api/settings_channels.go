package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
)

// The Channels settings tab's routes (electron/server.ts: Telegram tests
// and cleanup, known channels, the Feishu/Lark and WeChat bridges, and
// the email channel's accounts and inbox).

// CHTelegramTest is POST /api/settings/test-telegram.
type CHTelegramTest struct {
	OK  bool `json:"ok"`
	Bot *struct {
		Username  string `json:"username"`
		FirstName string `json:"first_name"`
	} `json:"bot,omitempty"`
	MessageSent bool   `json:"messageSent,omitempty"`
	SendError   string `json:"sendError,omitempty"`
	Error       string `json:"error,omitempty"`
}

// CHTelegramUser is a user detect-telegram-users found.
type CHTelegramUser struct {
	ID        string `json:"id"`
	FirstName string `json:"firstName"`
	Username  string `json:"username,omitempty"`
}

// CHTestTelegram sends the test message (autoDiscover finds a chat).
func (c *Client) CHTestTelegram(ctx context.Context, botToken, chatID string) (*CHTelegramTest, error) {
	body := map[string]any{"botToken": botToken, "autoDiscover": true}
	if chatID != "" {
		body["chatId"] = chatID
	}
	var out CHTelegramTest
	if err := c.wsDo(ctx, http.MethodPost, "/api/settings/test-telegram", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CHDetectTelegramUsers lists the users who messaged the bot.
func (c *Client) CHDetectTelegramUsers(ctx context.Context, botToken string) (bool, []CHTelegramUser, error) {
	var out struct {
		OK    bool             `json:"ok"`
		Users []CHTelegramUser `json:"users"`
	}
	err := c.wsDo(ctx, http.MethodPost, "/api/settings/detect-telegram-users", map[string]any{"botToken": botToken}, &out)
	return out.OK, out.Users, err
}

// CHClearInactiveTelegram is the inactive-session cleanup; dryRun counts.
func (c *Client) CHClearInactiveTelegram(ctx context.Context, dryRun bool) (count, deleted int, err error) {
	p := "/api/channels/telegram/clear-inactive"
	if dryRun {
		p += "?dryRun=1"
	}
	var out struct {
		Count        int `json:"count"`
		DeletedCount int `json:"deletedCount"`
	}
	err = c.wsDo(ctx, http.MethodPost, p, nil, &out)
	return out.Count, out.DeletedCount, err
}

// CHBatchDeleteByTitle deletes the threads whose title matches pattern.
func (c *Client) CHBatchDeleteByTitle(ctx context.Context, pattern string) (deleted, skipped int, err error) {
	var out struct {
		DeletedCount int      `json:"deletedCount"`
		Skipped      []string `json:"skipped"`
	}
	err = c.wsDo(ctx, http.MethodPost, "/api/threads/batch-delete", map[string]any{"titlePattern": pattern}, &out)
	return out.DeletedCount, len(out.Skipped), err
}

// CHKnownChannel is a chat the platform's bot has seen.
type CHKnownChannel struct {
	ExternalChatID string `json:"externalChatId"`
	Label          string `json:"label"`
	LastActive     string `json:"lastActive"`
}

// CHKnownChannels is GET /api/channels/:platform.
func (c *Client) CHKnownChannels(ctx context.Context, platform string) ([]CHKnownChannel, error) {
	var out struct {
		Channels []CHKnownChannel `json:"channels"`
	}
	err := c.wsDo(ctx, http.MethodGet, "/api/channels/"+url.PathEscape(platform), nil, &out)
	return out.Channels, err
}

// CHBridgeStatus is the Feishu/Lark or WeChat bridge's status.
type CHBridgeStatus struct {
	Running       bool   `json:"running"`
	LoggedIn      bool   `json:"loggedIn"`
	StartedAt     *int64 `json:"startedAt"`
	LastEventTime *int64 `json:"lastEventTime"`
	LogFile       string `json:"logFile"`
	BridgeLogFile string `json:"bridgeLogFile"`
	// Blocked is Feishu/Lark's latest senders and groups the allowlist
	// turned away, latest first.
	Blocked []CHBlocked `json:"blocked,omitempty"`
}

// CHBlocked is one message the Feishu/Lark allowlist turned away.
type CHBlocked struct {
	Kind    string `json:"kind"` // "user" (ID is an open_id) or "group" (a chat_id)
	ID      string `json:"id"`
	Preview string `json:"preview"`
	At      int64  `json:"at"`
}

// CHFeishuConnect is the Feishu/Lark QR connect flow's state.
type CHFeishuConnect struct {
	Phase       string         `json:"phase"`
	Brand       string         `json:"brand"`
	QRDataURL   string         `json:"qrDataUrl"`
	ScanPurpose string         `json:"scanPurpose"`
	Error       string         `json:"error"`
	Configured  bool           `json:"configured"`
	AppInfo     map[string]any `json:"appInfo"`
	CLIVersion  string         `json:"cliVersion"`
}

// CHFeishuState is GET /api/feishu/connect/state.
func (c *Client) CHFeishuState(ctx context.Context, brand string) (*CHFeishuConnect, error) {
	var out CHFeishuConnect
	if err := c.wsDo(ctx, http.MethodGet, "/api/feishu/connect/state?brand="+url.QueryEscape(brand), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CHFeishuStart starts the QR connect flow.
func (c *Client) CHFeishuStart(ctx context.Context, brand string) (*CHFeishuConnect, error) {
	var out CHFeishuConnect
	if err := c.wsDo(ctx, http.MethodPost, "/api/feishu/connect/start", map[string]any{"brand": brand}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CHFeishuCancel cancels the connect flow.
func (c *Client) CHFeishuCancel(ctx context.Context, brand string) error {
	return c.wsDo(ctx, http.MethodPost, "/api/feishu/connect/cancel", map[string]any{"brand": brand}, nil)
}

// CHFeishuDisconnect drops the connection.
func (c *Client) CHFeishuDisconnect(ctx context.Context, brand string) error {
	return c.wsDo(ctx, http.MethodPost, "/api/feishu/disconnect", map[string]any{"brand": brand}, nil)
}

// CHFeishuStatus is GET /api/feishu/status.
func (c *Client) CHFeishuStatus(ctx context.Context, brand string) (*CHBridgeStatus, error) {
	var out CHBridgeStatus
	if err := c.wsDo(ctx, http.MethodGet, "/api/feishu/status?brand="+url.QueryEscape(brand), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CHWeixinStatus is GET /api/weixin/status.
func (c *Client) CHWeixinStatus(ctx context.Context) (*CHBridgeStatus, error) {
	var out CHBridgeStatus
	if err := c.wsDo(ctx, http.MethodGet, "/api/weixin/status", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CHWeixinQR is GET /api/weixin/qrcode.
type CHWeixinQR struct {
	QRCode   string `json:"qrcode"`
	Expired  bool   `json:"expired"`
	LoggedIn bool   `json:"loggedIn"`
}

// CHWeixinQRCode fetches (or polls) the login QR code.
func (c *Client) CHWeixinQRCode(ctx context.Context) (*CHWeixinQR, error) {
	var out CHWeixinQR
	if err := c.wsDo(ctx, http.MethodGet, "/api/weixin/qrcode", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CHWeixinLogout logs the WeChat bot out.
func (c *Client) CHWeixinLogout(ctx context.Context) error {
	return c.wsDo(ctx, http.MethodPost, "/api/weixin/logout", nil, nil)
}

// CHEmailAccount is EmailAccountPublic.
type CHEmailAccount struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Email        string `json:"email"`
	Enabled      bool   `json:"enabled"`
	Notify       bool   `json:"notify"`
	Status       string `json:"status"`
	StatusError  string `json:"statusError"`
	PendingCount int    `json:"pendingCount"`
	IMAPHost     string `json:"imapHost"`
	IMAPPort     int    `json:"imapPort"`
	IMAPSecure   bool   `json:"imapSecure"`
	SMTPHost     string `json:"smtpHost"`
	SMTPPort     int    `json:"smtpPort"`
	SMTPSecure   bool   `json:"smtpSecure"`
	Username     string `json:"username"`
}

// CHInboxItem is InboxListItem.
type CHInboxItem struct {
	ID              string `json:"id"`
	Subject         string `json:"subject"`
	From            string `json:"from"`
	Snippet         string `json:"snippet"`
	Status          string `json:"status"`
	HasDraft        bool   `json:"hasDraft"`
	SentAt          string `json:"sentAt"`
	AttachmentCount int    `json:"attachmentCount"`
}

// CHInboxDetail is InboxItemDetail.
type CHInboxDetail struct {
	ID          string   `json:"id"`
	FromAddr    string   `json:"fromAddr"`
	ToAddrs     []string `json:"toAddrs"`
	Date        string   `json:"date"`
	BodyText    string   `json:"bodyText"`
	Status      string   `json:"status"`
	SentAt      string   `json:"sentAt"`
	Attachments []struct {
		Filename string `json:"filename"`
		Path     string `json:"path"`
	} `json:"attachments"`
	Draft *struct {
		To      []string `json:"to"`
		Subject string   `json:"subject"`
		Body    string   `json:"body"`
	} `json:"draft"`
}

// CHEmailAccounts lists the mailboxes.
func (c *Client) CHEmailAccounts(ctx context.Context) ([]CHEmailAccount, error) {
	var out []CHEmailAccount
	return out, c.wsDo(ctx, http.MethodGet, "/api/email/accounts", nil, &out)
}

// CHEmailCreate adds a mailbox.
func (c *Client) CHEmailCreate(ctx context.Context, in map[string]any) error {
	return c.wsDo(ctx, http.MethodPost, "/api/email/accounts", in, nil)
}

// CHEmailUpdate patches a mailbox (enabled, notify).
func (c *Client) CHEmailUpdate(ctx context.Context, id string, patch map[string]any) error {
	return c.wsDo(ctx, http.MethodPut, "/api/email/accounts/"+url.PathEscape(id), patch, nil)
}

// CHEmailDelete removes a mailbox.
func (c *Client) CHEmailDelete(ctx context.Context, id string) error {
	return c.wsDo(ctx, http.MethodDelete, "/api/email/accounts/"+url.PathEscape(id), nil, nil)
}

// CHEmailTest checks the IMAP and SMTP settings.
func (c *Client) CHEmailTest(ctx context.Context, in map[string]any) (imap, smtp bool, msg string, err error) {
	var out struct {
		IMAP  bool   `json:"imap"`
		SMTP  bool   `json:"smtp"`
		Error string `json:"error"`
	}
	err = c.wsDo(ctx, http.MethodPost, "/api/email/accounts/test", in, &out)
	return out.IMAP, out.SMTP, out.Error, err
}

// CHEmailCheck polls a mailbox now.
func (c *Client) CHEmailCheck(ctx context.Context, id string) error {
	return c.wsDo(ctx, http.MethodPost, "/api/email/accounts/"+url.PathEscape(id)+"/check", nil, nil)
}

// CHEmailInbox lists inbox items of a status.
func (c *Client) CHEmailInbox(ctx context.Context, status string, limit int) ([]CHInboxItem, error) {
	q := url.Values{}
	q.Set("status", status)
	q.Set("limit", strconv.Itoa(limit))
	var out []CHInboxItem
	return out, c.wsDo(ctx, http.MethodGet, "/api/email/inbox?"+q.Encode(), nil, &out)
}

// CHEmailItem reads one inbox item.
func (c *Client) CHEmailItem(ctx context.Context, id string) (*CHInboxDetail, error) {
	var out CHInboxDetail
	if err := c.wsDo(ctx, http.MethodGet, "/api/email/inbox/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CHEmailSetStatus moves an item to pending, done or dismissed.
func (c *Client) CHEmailSetStatus(ctx context.Context, id, status string) error {
	return c.wsDo(ctx, http.MethodPut, "/api/email/inbox/"+url.PathEscape(id)+"/status", map[string]any{"status": status}, nil)
}

// CHEmailClearDraft discards an item's draft.
func (c *Client) CHEmailClearDraft(ctx context.Context, id string) error {
	return c.wsDo(ctx, http.MethodPut, "/api/email/inbox/"+url.PathEscape(id)+"/draft", json.RawMessage(`{"draft":null}`), nil)
}

// CHEmailSendDraft sends an item's draft.
func (c *Client) CHEmailSendDraft(ctx context.Context, id string) error {
	return c.wsDo(ctx, http.MethodPost, "/api/email/inbox/"+url.PathEscape(id)+"/send", nil, nil)
}

// CHProvider is a GET /api/providers entry with what isProviderReady and
// the channel model pickers read.
type CHProvider struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Type            string            `json:"type"`
	Enabled         bool              `json:"enabled"`
	APIKey          string            `json:"apiKey"`
	BaseURL         string            `json:"baseURL"`
	IsAuthenticated bool              `json:"isAuthenticated"`
	AvailableModels []json.RawMessage `json:"availableModels"`
}

// Ready is isProviderReady (shared/lib/provider-constants.ts).
func (p CHProvider) Ready() bool {
	if !p.Enabled {
		return false
	}
	if p.Type == "plugin" {
		return p.IsAuthenticated
	}
	if p.APIKey != "" {
		return true
	}
	return p.Type == "custom" && p.BaseURL != ""
}

// CHModel is a model of a provider: its id and display name.
type CHModel struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Capabilities CHModelCapability `json:"capabilities"`
}

// CHModelCapability is the part of a model's capabilities the agent
// model picker reads: whether it reasons, and at which effort levels.
type CHModelCapability struct {
	Reasoning       bool     `json:"reasoning"`
	ReasoningLevels []string `json:"reasoningLevels"`
}

// CHProviders is GET /api/providers with the readiness fields.
func (c *Client) CHProviders(ctx context.Context) ([]CHProvider, error) {
	var out []CHProvider
	return out, c.wsDo(ctx, http.MethodGet, "/api/providers", nil, &out)
}

// CHProviderModels is GET /api/providers/:id/models.
func (c *Client) CHProviderModels(ctx context.Context, id string) ([]CHModel, error) {
	var out struct {
		Models []CHModel `json:"models"`
	}
	return out.Models, c.wsDo(ctx, http.MethodGet, "/api/providers/"+url.PathEscape(id)+"/models", nil, &out)
}

// CHAvailableModels is a provider's stored availableModels, entries being
// {id, name} objects or bare ids, as the pickers' fallback reads them.
func (p CHProvider) CHAvailableModels() []CHModel {
	var out []CHModel
	for _, raw := range p.AvailableModels {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			out = append(out, CHModel{ID: s, Name: s})
			continue
		}
		var m CHModel
		if json.Unmarshal(raw, &m) == nil && m.ID != "" {
			out = append(out, m)
		}
	}
	return out
}

// CHRaftStatus is GET /api/raft/status: the Raft External Agent's connection.
type CHRaftStatus struct {
	Running       bool    `json:"running"`
	Connected     bool    `json:"connected"`
	AgentName     *string `json:"agentName"`
	ServerName    *string `json:"serverName"`
	StartedAt     *int64  `json:"startedAt"`
	LastEventTime *int64  `json:"lastEventTime"`
	LastError     *string `json:"lastError"`
}

// CHRaftStatus is GET /api/raft/status.
func (c *Client) CHRaftStatus(ctx context.Context) (*CHRaftStatus, error) {
	var out CHRaftStatus
	if err := c.wsDo(ctx, http.MethodGet, "/api/raft/status", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CHDingtalkStatus is GET /api/dingtalk/status (yetone/alma-releases#960):
// the robot's Stream connection and who its allowlist turned away.
type CHDingtalkStatus struct {
	Running       bool        `json:"running"`
	Connected     bool        `json:"connected"`
	StartedAt     *int64      `json:"startedAt"`
	LastEventTime *int64      `json:"lastEventTime"`
	LastError     string      `json:"lastError"`
	Blocked       []CHBlocked `json:"blocked,omitempty"`
}

// CHDingtalkStatusGet is GET /api/dingtalk/status.
func (c *Client) CHDingtalkStatusGet(ctx context.Context) (*CHDingtalkStatus, error) {
	var out CHDingtalkStatus
	if err := c.wsDo(ctx, http.MethodGet, "/api/dingtalk/status", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CHTestDingtalk is POST /api/settings/test-dingtalk: whether the gateway
// takes the Client ID and secret ("" and nil when it does).
func (c *Client) CHTestDingtalk(ctx context.Context, clientID, secret string) (string, error) {
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := c.wsDo(ctx, http.MethodPost, "/api/settings/test-dingtalk", map[string]any{"clientId": clientID, "clientSecret": secret}, &out); err != nil {
		return "", err
	}
	if !out.OK && out.Error == "" {
		out.Error = "Test failed"
	}
	return out.Error, nil
}

// CHDingtalkRestart is POST /api/dingtalk/restart.
func (c *Client) CHDingtalkRestart(ctx context.Context) error {
	return c.wsDo(ctx, http.MethodPost, "/api/dingtalk/restart", nil, nil)
}

// PluginChannel is a network a plugin connects (QQ, …) and the chats that
// wrote to it and wait to be allowed.
type PluginChannel struct {
	Key     string              `json:"key"`
	Plugin  string              `json:"plugin"`
	Name    string              `json:"name"`
	Error   string              `json:"error"`
	Chats   []PluginChannelChat `json:"chats"` // the allowed ones
	Waiting []PluginChannelChat `json:"waiting"`
}

// PluginChannelChat is one chat, allowed or waiting.
type PluginChannelChat struct {
	Chat   string `json:"chat"`
	Name   string `json:"name"`
	Kind   string `json:"kind"` // private, group
	Sender string `json:"sender"`
	At     string `json:"at"`
}

// PluginChannels is GET /api/plugin-channels.
func (c *Client) PluginChannels(ctx context.Context) ([]PluginChannel, error) {
	var out struct {
		Channels []PluginChannel `json:"channels"`
	}
	if err := c.wsDo(ctx, http.MethodGet, "/api/plugin-channels", nil, &out); err != nil {
		return nil, err
	}
	return out.Channels, nil
}
