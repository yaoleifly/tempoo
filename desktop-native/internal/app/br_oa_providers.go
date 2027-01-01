package app

// GithubCopilotSettings and ClaudeSubscriptionSettings, natively.
//
// Electron runs both sign-ins in its main process (copilot-service.ts,
// claude-subscription-service.ts) behind window.copilot and
// window.claudeSubscription. The native app runs the OAuth HTTP itself (the
// GitHub device flow, the Claude PKCE code exchange) and hands the
// resulting tokens to the alma-server, which stores them exactly where
// Electron's services do (server-patches/oauth-signin.patch adds the
// routes). A server without those routes keeps the old read-only card.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func brOaEnv(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// The OAuth endpoints, overridable (ALMA_BR_OA_* or the vars) so tests
// run against a fake server.
var (
	brOaGitHubDeviceURL = brOaEnv("ALMA_BR_OA_GITHUB_DEVICE_URL", "https://github.com/login/device/code")
	brOaGitHubTokenURL  = brOaEnv("ALMA_BR_OA_GITHUB_TOKEN_URL", "https://github.com/login/oauth/access_token")
	brOaGitHubUserURL   = brOaEnv("ALMA_BR_OA_GITHUB_USER_URL", "https://api.github.com/user")
	brOaCopilotClientID = "Iv1.b507a08c87ecfe98"

	brOaClaudeAuthorizeURL = brOaEnv("ALMA_BR_OA_CLAUDE_AUTHORIZE_URL", "https://claude.ai/oauth/authorize")
	brOaClaudeTokenURL     = brOaEnv("ALMA_BR_OA_CLAUDE_TOKEN_URL", "https://platform.claude.com/v1/oauth/token")
	brOaClaudeRedirectURI  = "https://console.anthropic.com/oauth/code/callback"
	brOaClaudeClientID     = "9d1c250a-e61b-44d9-88ed-5944d1962f5e"
	brOaClaudeScope        = "org:create_api_key user:profile user:inference"
	// claude-subscription-service's CLI_VERSION_FLOOR; Electron raises it to
	// an installed Claude Code's version when that is newer.
	brOaClaudeUA = "claude-cli/2.1.280 (external, cli)"

	// getCopilotToken's polling: the first wait, the cap, the attempts.
	brOaCopilotPollDelay = 5 * time.Second
	brOaCopilotPollMax   = 16 * time.Second
	brOaCopilotPollTries = 12

	brOaHTTP = &http.Client{Timeout: 30 * time.Second}

	// brOaOpenBrowser opens an authorization page (shell.openExternal).
	brOaOpenBrowser = openExternal
	// brOaFetchModels is the parent's fetchProviderModels after a sign-in.
	brOaFetchModels = func(a *App, st *provState, id string) { a.provFetchModels(st, id) }
	// brOaClaudeExtras is getUserProfile + getQuota.
	brOaClaudeExtras = func(ctx context.Context, c *api.Client) (string, *api.BrOaClaudeQuota) {
		email, _ := c.BrOaClaudeProfile(ctx)
		q, err := c.BrOaClaudeQuotaGet(ctx)
		if err != nil {
			return email, nil
		}
		return email, &q
	}
)

// ---- state ----

type brOaCop struct {
	checking   bool
	capMissing bool
	authed     bool
	accounts   []api.BrOaCopilotAccount
	linked     *api.BrOaCopilotAccount
	picker     bool
	step       string // "" | getting_code | waiting_auth | getting_token | error
	deviceCode string
	userCode   string
	verifyURI  string
	copied     bool
	copiedSeq  int
	err        string
	cancel     context.CancelFunc
	gen        int
}

type brOaCl struct {
	checking     bool
	capMissing   bool
	authed       bool
	step         string // idle | waiting_for_code | submitting | success | error
	code         string
	verifier     string
	err          string
	email        string
	quota        *api.BrOaClaudeQuota
	loadingQuota bool
	quotaFor     bool
	focus        bool
}

type brOaKey struct {
	st *provState
	id string
}

// Per provider card; the card's component remounts (fresh state) when
// another provider is opened, as the TSX's does.
var (
	brOaCops    = map[brOaKey]*brOaCop{}
	brOaCls     = map[brOaKey]*brOaCl{}
	brOaShowing = map[*provState]string{}
)

// brOaProviderAuth replaces provOAuthStub for the copilot and
// claude-subscription types.
func (a *App) brOaProviderAuth(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, typ string) {
	k := brOaKey{st, prov.ID}
	if brOaShowing[st] != prov.ID {
		brOaShowing[st] = prov.ID
		if s := brOaCops[k]; s != nil && s.cancel != nil {
			s.cancel()
		}
		delete(brOaCops, k)
		delete(brOaCls, k)
	}
	if typ == "copilot" {
		s := brOaCops[k]
		if s == nil {
			s = &brOaCop{checking: true}
			brOaCops[k] = s
			a.brOaCopCheck(st, s, prov.ID, prov.APIKey != "", prov.CopilotAccountID)
		}
		if s.capMissing {
			a.brOaLegacy(c, p, st, prov, typ)
			return
		}
		a.brOaCopView(c.Key("br-oa-cop"), p, st, s, prov)
		return
	}
	s := brOaCls[k]
	if s == nil {
		s = &brOaCl{checking: true, step: "idle"}
		brOaCls[k] = s
		a.brOaClCheck(st, s, prov.ID, prov.APIKey != "")
	}
	if s.capMissing {
		a.brOaLegacy(c, p, st, prov, typ)
		return
	}
	a.brOaClView(c.Key("br-oa-cl"), p, st, s, prov)
}

// brOaLegacy is the sign-in of a server without the sign-in routes.
func (a *App) brOaLegacy(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, typ string) {
	sGroupNote(c.Key("br-oa-legacy"), p, provT("settings.providersUi.connection"), "Signing in needs a newer Alma server (oauth sign-in routes).", func() {
		a.provOAuthStub(c, p, st, prov, typ)
	})
}

// ---- shared widgets ----

var (
	brOaYellow   = ui.Hex("#c9b48b")
	brOaRed500   = ui.Hex("#b37c77")
	brOaEmerald5 = ui.Hex("#7da991")
	brOaAmber600 = ui.Hex("#b28a71")
)

// brOaBtn is the provider sign-in flows' button with a leading icon,
// drawn by mgBtn (small at h ≤ 26.5; icon-only when label is empty),
// full-width when full.
func brOaBtn(c *ui.Context, p *theme.Palette, v btnVariant, icon *ui.SVG, spin bool, label string, disabled bool, h float32, full bool) ui.Element {
	b := mgBtn(c, p, btnOpt{V: v, Sm: h <= 26.5, Icon: icon, Spin: spin, Label: label, Disabled: disabled, IconOnly: label == ""}).Shrink(0)
	if full {
		b.Grow(1)
	}
	return b
}

// brOaAvatar is Avatar: the GitHub image, with its User fallback.
func brOaAvatar(c *ui.Context, p *theme.Palette, size float32, url string) {
	if a2Avatar(c, url, size) { // a2_avatar.go
		return
	}
	ui.Box(c).Size(size, size).Radius(999).Background(p.Muted).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Icon(c, brOaIUser).Size(size/2, size/2).TextColor(p.Foreground)
	})
}

// ---- GitHub Copilot ----

func brOaCopT(key, fallback string, args ...any) string {
	return i18n.T("settings.copilot."+key, fallback, args...)
}

// brOaCopLinked is the parent's onAuthSuccess(accountId).
func (a *App) brOaCopLinked(st *provState, id, account string) {
	a.provPatch(st, id, map[string]any{"apiKey": "copilot-oauth-token", "copilotAccountId": account},
		func(x *api.ProvConfig) { x.APIKey, x.CopilotAccountID = "copilot-oauth-token", account }, nil)
	brOaFetchModels(a, st, id)
}

// brOaCopLogout is the parent's onLogout.
func (a *App) brOaCopLogout(st *provState, id string) {
	a.provPatch(st, id, map[string]any{"apiKey": "", "copilotAccountId": nil},
		func(x *api.ProvConfig) { x.APIKey, x.CopilotAccountID = "", "" }, nil)
}

func (a *App) brOaCopCheck(st *provState, s *brOaCop, id string, initial bool, linkedID string) {
	if a.client == nil {
		s.checking = false
		return
	}
	client, ctx := a.client, a.ctx
	go func() {
		authed, accs, err := client.BrOaCopilotAccounts(ctx)
		a.update(func() {
			s.checking = false
			if api.BrOaMissing(err) {
				s.capMissing = true
				return
			}
			if err != nil {
				return
			}
			s.authed = authed
			if !authed {
				return
			}
			s.accounts = accs
			if linkedID != "" {
				for i := range accs {
					if accs[i].ID == linkedID {
						acc := accs[i]
						s.linked = &acc
					}
				}
				if !initial {
					a.brOaCopLinked(st, id, linkedID)
				}
			} else if len(accs) > 0 {
				acc := accs[0]
				s.linked = &acc
				if !initial {
					a.brOaCopLinked(st, id, acc.ID)
				}
			}
		})
	}()
}

func (a *App) brOaCopReload(s *brOaCop, then func([]api.BrOaCopilotAccount)) {
	if a.client == nil {
		return
	}
	client, ctx := a.client, a.ctx
	go func() {
		_, accs, err := client.BrOaCopilotAccounts(ctx)
		a.update(func() {
			if err == nil {
				s.accounts = accs
			}
			if then != nil {
				then(s.accounts)
			}
		})
	}()
}

type brOaDeviceCode struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

func brOaGitHubPost(ctx context.Context, u string, body any, out any) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("accept", "application/json")
	req.Header.Set("content-type", "application/json")
	req.Header.Set("editor-version", "vscode/1.104.1")
	req.Header.Set("editor-plugin-version", "copilot-chat/0.26.7")
	req.Header.Set("user-agent", "GitHubCopilotChat/0.26.7")
	resp, err := brOaHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s: %d", u, resp.StatusCode)
	}
	return json.Unmarshal(data, out)
}

// brOaCopDeviceCode is copilotService.getAuthMessage.
func brOaCopDeviceCode(ctx context.Context) (brOaDeviceCode, error) {
	var d brOaDeviceCode
	err := brOaGitHubPost(ctx, brOaGitHubDeviceURL, map[string]any{"client_id": brOaCopilotClientID, "scope": "read:user"}, &d)
	if err == nil && d.DeviceCode == "" {
		err = errors.New(brOaCopT("failedGetDeviceCode", "Failed to get device code"))
	}
	return d, err
}

// brOaCopPoll is copilotService.getCopilotToken: up to 12 attempts, each
// after a wait that starts at 5s and doubles (to 16s) while pending.
func brOaCopPoll(ctx context.Context, deviceCode string) (string, error) {
	delay := brOaCopilotPollDelay
	for i := 0; i < brOaCopilotPollTries; i++ {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(delay):
		}
		var r struct {
			AccessToken string `json:"access_token"`
			Error       string `json:"error"`
			Desc        string `json:"error_description"`
		}
		if err := brOaGitHubPost(ctx, brOaGitHubTokenURL, map[string]any{
			"client_id":   brOaCopilotClientID,
			"device_code": deviceCode,
			"grant_type":  "urn:ietf:params:oauth:grant-type:device_code",
		}, &r); err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			continue
		}
		if r.AccessToken != "" {
			return r.AccessToken, nil
		}
		switch r.Error {
		case "authorization_pending", "slow_down":
			delay = min(delay*2, brOaCopilotPollMax)
			continue
		case "expired_token":
			return "", errors.New("Authorization request expired. Please try again.")
		case "access_denied":
			return "", errors.New("Authorization was denied by the user.")
		case "":
			continue
		}
		d := r.Desc
		if d == "" {
			d = r.Error
		}
		return "", errors.New("Authorization error: " + d)
	}
	return "", errors.New("Authorization timed out. Please try again.")
}

// brOaCopUser is copilotService's GitHub user lookup.
func brOaCopUser(ctx context.Context, token string) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, brOaGitHubUserURL, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("authorization", "token "+token)
	req.Header.Set("accept", "application/json")
	req.Header.Set("user-agent", "GitHubCopilotChat/0.26.7")
	resp, err := brOaHTTP.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", "", fmt.Errorf("GitHub user: %d", resp.StatusCode)
	}
	var u struct {
		Login     string `json:"login"`
		AvatarURL string `json:"avatar_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&u); err != nil {
		return "", "", err
	}
	return u.Login, u.AvatarURL, nil
}

// brOaCopStart is handleStartAddAccount.
func (a *App) brOaCopStart(s *brOaCop) {
	if s.cancel != nil {
		s.cancel()
	}
	s.step, s.err, s.picker = "getting_code", "", false
	s.gen++
	gen := s.gen
	ctx, cancel := context.WithCancel(a.ctx)
	s.cancel = cancel
	go func() {
		d, err := brOaCopDeviceCode(ctx)
		a.update(func() {
			if s.gen != gen {
				return
			}
			if err != nil {
				s.err = err.Error()
				if s.err == "" {
					s.err = brOaCopT("failedStartAuth", "Failed to start authentication")
				}
				s.step = "error"
				return
			}
			s.deviceCode, s.userCode, s.verifyURI = d.DeviceCode, d.UserCode, d.VerificationURI
			s.step = "waiting_auth"
		})
	}()
}

// brOaCopComplete is handleCompleteAuth.
func (a *App) brOaCopComplete(st *provState, s *brOaCop, id string) {
	if s.deviceCode == "" || a.client == nil {
		return
	}
	s.step, s.err = "getting_token", ""
	s.gen++
	gen := s.gen
	if s.cancel != nil {
		s.cancel()
	}
	ctx, cancel := context.WithCancel(a.ctx)
	s.cancel = cancel
	client, dc := a.client, s.deviceCode
	go func() {
		var acc api.BrOaCopilotAccount
		token, err := brOaCopPoll(ctx, dc)
		if err == nil {
			var login, avatar string
			login, avatar, err = brOaCopUser(ctx, token)
			if err == nil {
				acc, err = client.BrOaCopilotSave(ctx, token, login, avatar)
				if err == nil && acc.ID == "" {
					err = errors.New(brOaCopT("failedSaveToken", "Failed to save token"))
				}
			}
		}
		a.update(func() {
			if s.gen != gen {
				return
			}
			if err != nil {
				s.err = err.Error()
				s.step = "error"
				return
			}
			s.linked, s.authed, s.step = &acc, true, ""
			a.brOaCopReload(s, nil)
			a.brOaCopLinked(st, id, acc.ID)
		})
	}()
}

// brOaCopCancel is handleCancelAddAccount (it also stops the polling).
func (s *brOaCop) brOaCopCancel() {
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.gen++
	s.step, s.err, s.deviceCode, s.userCode, s.verifyURI = "", "", "", "", ""
}

func (a *App) brOaCopPick(st *provState, s *brOaCop, id string, acc api.BrOaCopilotAccount) {
	s.linked, s.authed, s.picker = &acc, true, false
	s.brOaCopCancel()
	a.brOaCopLinked(st, id, acc.ID)
}

func (a *App) brOaCopDoLogout(st *provState, s *brOaCop, id string) {
	s.authed, s.linked = false, nil
	s.brOaCopCancel()
	a.brOaCopLogout(st, id)
}

func (a *App) brOaCopRemove(st *provState, s *brOaCop, id, accID string) {
	if a.client == nil {
		return
	}
	client, ctx := a.client, a.ctx
	go func() {
		err := client.BrOaCopilotRemove(ctx, accID)
		a.update(func() {
			if err != nil {
				return
			}
			a.brOaCopReload(s, func(remaining []api.BrOaCopilotAccount) {
				if s.linked == nil || s.linked.ID != accID {
					return
				}
				if len(remaining) > 0 {
					acc := remaining[0]
					s.linked = &acc
					a.brOaCopLinked(st, id, acc.ID)
				} else {
					a.brOaCopDoLogout(st, s, id)
				}
			})
		})
	}()
}

// brOaCopFlow is linking a GitHub account, a row for each thing to do.
func (a *App) brOaCopFlow(c *ui.Context, p *theme.Palette, st *provState, s *brOaCop, id string) {
	switch s.step {
	case "getting_code":
		provBusyRow(c, p, "getting", brOaCopT("gettingCode", "Getting a code…"))
	case "waiting_auth":
		provRow(c, p, "s1", sRowSpec{title: brOaCopT("step1", "Copy this code"), control: func() {
			ui.Text(c.Key("code"), s.userCode).Font(theme.FontMono).FontSize(textBody).FontWeight(600).LineHeight(lhSm).TextColor(p.Foreground).Selectable()
			icon := brOaICopy
			if s.copied {
				icon = brOaICheck
			}
			if sIconButton(c.Key("copy"), p, icon, brOaCopT("copyCode", "Copy code"), swControlH, swControlH).Clicked() {
				c.WriteClipboard(s.userCode)
				s.copied = true
				s.copiedSeq++
				seq := s.copiedSeq
				go func() {
					time.Sleep(2 * time.Second)
					a.update(func() {
						if s.copiedSeq == seq {
							s.copied = false
						}
					})
				}()
			}
		}})
		provRow(c, p, "s2", sRowSpec{title: brOaCopT("step2", "Paste it on GitHub"), control: func() {
			if sButtonIcon(c.Key("open"), p, btnOutlineSm, brOaIExternalLink, false, brOaCopT("openVerificationPage", "Open GitHub"), false).Clicked() && s.verifyURI != "" {
				brOaOpenBrowser(s.verifyURI)
			}
		}})
		provRow(c, p, "s3", sRowSpec{title: brOaCopT("step3", "Come back once GitHub says it is done"), control: func() {
			if sButton(c.Key("done"), p, btnPrimary, brOaCopT("authorizedButton", "I’ve authorized"), false).Clicked() {
				a.brOaCopComplete(st, s, id)
			}
		}})
	case "getting_token":
		provBusyRow(c, p, "token", brOaCopT("completingAuth", "Signing in…"))
	case "error":
		msg := s.err
		if msg == "" {
			msg = brOaCopT("authError", "Sign-in failed")
		}
		provRow(c, p, "error", sRowSpec{title: brOaCopT("connectAccount", "Connect GitHub account"), alert: msg, control: func() {
			if sButton(c.Key("retry"), p, btnOutlineSm, brOaCopT("tryAgain", "Try again"), false).Clicked() {
				a.brOaCopStart(s)
			}
		}})
	}
}

// brOaCopAccountRow is a GitHub account that has signed in here: the one in
// use says so, the others have a Use button.
func (a *App) brOaCopAccountRow(c *ui.Context, p *theme.Palette, st *provState, s *brOaCop, id string, acc api.BrOaCopilotAccount) {
	active := s.authed && s.linked != nil && s.linked.ID == acc.ID
	it := sItem{lead: func() { brOaAvatar(c, p, swControlH, acc.Avatar) }, name: "@" + acc.Username}
	if active {
		it.sub = brOaCopT("authenticated", "Authenticated")
	}
	it.tail = func() {
		if active {
			if sButton(c.Key("disconnect"), p, btnOutlineSm, brOaCopT("disconnect", "Disconnect"), false).Clicked() {
				a.brOaCopDoLogout(st, s, id)
			}
		} else if sButton(c.Key("use"), p, btnOutlineSm, brOaCopT("use", "Use"), false).Clicked() {
			a.brOaCopPick(st, s, id, acc)
		}
	}
	it.acts = func(op float32) {
		if sItemDel(c.Key("rm"), p, siProvTrash2, brOaCopT("removeAccount", "Remove account"), op) {
			a.brOaCopRemove(st, s, id, acc.ID)
		}
	}
	sItemRow(c, p, "acc-"+acc.ID, it)
}

// brOaCopView is GitHub Copilot's sign-in: its accounts, and linking one.
func (a *App) brOaCopView(c *ui.Context, p *theme.Palette, st *provState, s *brOaCop, prov *api.ProvConfig) {
	id := prov.ID
	in := s.authed && s.linked != nil
	accounts := s.accounts
	if in && len(accounts) == 0 {
		accounts = []api.BrOaCopilotAccount{*s.linked}
	}
	sGroupActs(c, p, provT("settings.providersUi.connection"), "", func() {
		switch {
		case s.checking:
		case s.step != "":
			if sActText(c.Key("cancel-x"), p, btnGhost, nil, i18n.T("common.cancel", "Cancel"), false) {
				s.brOaCopCancel()
			}
		case len(accounts) > 0:
			if sActText(c.Key("add"), p, btnGhost, brOaIPlus, brOaCopT("addAccount", "Add account"), false) {
				a.brOaCopStart(s)
			}
		}
	}, func() {
		if s.checking {
			sLoadingRow(c.Key("checking"), p)
			return
		}
		for _, acc := range accounts {
			a.brOaCopAccountRow(c, p, st, s, id, acc)
		}
		if s.step != "" {
			a.brOaCopFlow(c, p, st, s, id)
		} else if len(accounts) == 0 {
			provRow(c, p, "signin", sRowSpec{title: brOaCopT("authTitle", "Sign in with GitHub"), desc: brOaCopT("authDesc", ""), control: func() {
				if sButton(c.Key("connect"), p, btnPrimary, provT("settings.providersUi.signIn"), false).Clicked() {
					a.brOaCopStart(s)
				}
			}})
		}
	})
}

// ---- Claude Subscription ----

func brOaClT(key, fallback string, args ...any) string {
	return i18n.T("settings.claudeSubscription."+key, fallback, args...)
}

func (a *App) brOaClLinked(st *provState, id string) {
	a.provPatch(st, id, map[string]any{"apiKey": "claude-subscription-oauth-token"},
		func(x *api.ProvConfig) { x.APIKey = "claude-subscription-oauth-token" }, nil)
	brOaFetchModels(a, st, id)
}

func (a *App) brOaClCheck(st *provState, s *brOaCl, id string, initial bool) {
	if a.client == nil {
		s.checking = false
		return
	}
	client, ctx := a.client, a.ctx
	go func() {
		authed, valid, err := client.BrOaClaudeStatus(ctx)
		a.update(func() {
			s.checking = false
			if api.BrOaMissing(err) {
				s.capMissing = true
				return
			}
			if err != nil {
				return
			}
			// The route already tried refreshTokens on an expired token.
			s.authed = authed && valid
			if s.authed {
				s.step = "success"
				if !initial {
					a.brOaClLinked(st, id)
				}
			}
		})
	}()
}

func (a *App) brOaClFetchExtras(s *brOaCl) {
	if a.client == nil || s.loadingQuota {
		return
	}
	s.loadingQuota = true
	client, ctx := a.client, a.ctx
	go func() {
		email, q := brOaClaudeExtras(ctx, client)
		a.update(func() {
			s.loadingQuota = false
			if email != "" {
				s.email = email
			}
			if q != nil {
				s.quota = q
			}
		})
	}()
}

func brOaB64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// brOaClAuthorizeURL is startAuthorization's URL (state = verifier).
func brOaClAuthorizeURL(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	q := []string{
		"code=true",
		"client_id=" + url.QueryEscape(brOaClaudeClientID),
		"response_type=code",
		"redirect_uri=" + url.QueryEscape(brOaClaudeRedirectURI),
		"scope=" + url.QueryEscape(brOaClaudeScope),
		"code_challenge=" + brOaB64(sum[:]),
		"code_challenge_method=S256",
		"state=" + verifier,
	}
	return brOaClaudeAuthorizeURL + "?" + strings.Join(q, "&")
}

// brOaClStart is handleStartAuth: a fresh verifier, the browser opened.
func (a *App) brOaClStart(s *brOaCl) {
	s.step, s.err, s.code = "waiting_for_code", "", ""
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		s.err, s.step = brOaClT("failedStartAuth", "Failed to start authorization"), "error"
		return
	}
	s.verifier = brOaB64(buf[:])
	s.focus = true
	brOaOpenBrowser(brOaClAuthorizeURL(s.verifier))
}

// brOaClExchange is exchangeCodeForTokens.
func brOaClExchange(ctx context.Context, full, verifier string) (api.BrOaClaudeTokens, error) {
	var t api.BrOaClaudeTokens
	code, state, _ := strings.Cut(full, "#")
	if state == "" {
		state = verifier
	}
	if i := strings.IndexByte(state, '#'); i >= 0 {
		state = state[:i]
	}
	b, _ := json.Marshal(map[string]any{
		"code": code, "state": state, "grant_type": "authorization_code",
		"client_id": brOaClaudeClientID, "redirect_uri": brOaClaudeRedirectURI, "code_verifier": verifier,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, brOaClaudeTokenURL, bytes.NewReader(b))
	if err != nil {
		return t, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", brOaClaudeUA)
	resp, err := brOaHTTP.Do(req)
	if err != nil {
		return t, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return t, fmt.Errorf("Failed to exchange code for tokens: %d", resp.StatusCode)
	}
	var d struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		TokenType    string `json:"token_type"`
		Scope        string `json:"scope"`
		Account      struct {
			UUID string `json:"uuid"`
		} `json:"account"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
		return t, err
	}
	if d.AccessToken == "" {
		return t, errors.New(brOaClT("failedGetTokens", "Failed to get tokens"))
	}
	return api.BrOaClaudeTokens{
		AccessToken: d.AccessToken, RefreshToken: d.RefreshToken, ExpiresIn: d.ExpiresIn,
		ExpiresAt: time.Now().UnixMilli() + d.ExpiresIn*1000, TokenType: d.TokenType,
		Scope: d.Scope, AccountUUID: d.Account.UUID,
	}, nil
}

// brOaClSubmit is handleSubmitCode.
func (a *App) brOaClSubmit(st *provState, s *brOaCl, id string) {
	code := strings.TrimSpace(s.code)
	if code == "" || a.client == nil || s.step == "submitting" {
		return
	}
	s.step, s.err = "submitting", ""
	client, ctx, verifier := a.client, a.ctx, s.verifier
	go func() {
		var err error
		if verifier == "" {
			err = errors.New("No code verifier available. Please start authorization first.")
		} else {
			var t api.BrOaClaudeTokens
			t, err = brOaClExchange(ctx, code, verifier)
			if err == nil {
				err = client.BrOaClaudeSave(ctx, t)
			}
		}
		a.update(func() {
			if s.step != "submitting" {
				return // cancelled meanwhile
			}
			if err != nil {
				s.err = err.Error()
				if s.err == "" {
					s.err = brOaClT("failedCompleteAuth", "Couldn’t finish signing in")
				}
				s.step = "error"
				return
			}
			s.authed, s.step, s.code, s.verifier = true, "success", "", ""
			s.quotaFor = false
			a.brOaClLinked(st, id)
		})
	}()
}

func (a *App) brOaClLogout(st *provState, s *brOaCl, id string) {
	if a.client == nil {
		return
	}
	client, ctx := a.client, a.ctx
	go func() {
		err := client.BrOaClaudeLogout(ctx)
		a.update(func() {
			if err != nil {
				return
			}
			s.authed, s.step, s.email, s.quota, s.quotaFor = false, "idle", "", nil, false
			a.provPatch(st, id, map[string]any{"apiKey": ""}, func(x *api.ProvConfig) { x.APIKey = "" }, nil)
		})
	}()
}

// brOaResetTime is formatResetTime.
func brOaResetTime(iso string, now time.Time) string {
	if iso == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339Nano, iso)
	if err != nil {
		return iso
	}
	t, now = t.Local(), now.Local()
	ts := fxSysTime(t) // fx_locale.go: the system locale, as `undefined`
	y, m, d := t.Date()
	ny, nm, nd := now.Date()
	ty, tm, td := now.AddDate(0, 0, 1).Date()
	switch {
	case y == ny && m == nm && d == nd:
		return ts
	case y == ty && m == tm && d == td:
		return brOaClT("tomorrowAt", "tomorrow, {{time}}", "time", ts)
	}
	return fxSysMonthDay(t) + ", " + ts
}

func brOaQuotaColor(used float64) ui.Color {
	switch {
	case used >= 90:
		return brOaRed500
	case used >= 70:
		return brOaYellow
	}
	return brOaEmerald5
}

func brOaPct(v float64) string {
	if v == float64(int64(v)) {
		return fmt.Sprintf("%d%%", int64(v))
	}
	return fmt.Sprintf("%g%%", v)
}

// brOaClView is the Claude subscription's sign-in, and what is left of it.
func (a *App) brOaClView(c *ui.Context, p *theme.Palette, st *provState, s *brOaCl, prov *api.ProvConfig) {
	id := prov.ID
	in := !s.checking && s.authed && s.step == "success"
	if in && !s.quotaFor {
		s.quotaFor = true
		a.brOaClFetchExtras(s)
	}
	ui.Column(c).Gap(sgCardGap).Children(func() {
		sGroupActs(c.Key("auth"), p, provT("settings.providersUi.connection"), "", func() {
			if s.step != "waiting_for_code" {
				return
			}
			if sActText(c.Key("cancel"), p, btnGhost, nil, i18n.T("common.cancel", "Cancel"), false) {
				s.step, s.code, s.verifier, s.err = "idle", "", "", ""
			}
		}, func() { a.brOaClRows(c, p, st, s, id) })
		if in {
			brOaClQuotaBox(c.Key("quota"), p, s.quota, s.loadingQuota, func() { a.brOaClFetchExtras(s) })
		}
	})
}

// brOaClQuotaBox is what is left of a Claude Pro/Max plan: under Claude
// Subscription, and under a Claude Code ACP provider, whose CLI login the
// quota endpoint reads first (Discord: xiaoyumuxi).
func brOaClQuotaBox(c *ui.Context, p *theme.Palette, q *api.BrOaClaudeQuota, loading bool, refresh func()) {
	provQuotaGroup(c, p, loading, refresh, func() {
		switch {
		case q != nil && (q.FiveHour != nil || q.SevenDay != nil):
			for i, r := range []struct {
				label string
				w     *api.BrOaClaudeQuotaWindow
			}{
				{brOaClT("fiveHour", "5-hour"), q.FiveHour},
				{brOaClT("sevenDay", "7-day"), q.SevenDay},
				{brOaClT("opusSevenDay", "Opus 7-day"), q.SevenDayOpus},
				{brOaClT("sonnetSevenDay", "Sonnet 7-day"), q.SevenDaySonnet},
			} {
				if r.w != nil {
					provQuotaRow(c, p, fmt.Sprint("q", i), r.label, r.w.ResetsAt, max(0, min(100, r.w.Utilization)))
				}
			}
		case loading:
			sLoadingRow(c.Key("qload"), p)
		default:
			sEmptyRow(c.Key("qfail"), p, brOaClT("quotaLoadFailed", "Couldn’t load the quota. Try again in a moment."), "")
		}
	})
}

// brOaClRows is where that sign-in stands.
func (a *App) brOaClRows(c *ui.Context, p *theme.Palette, st *provState, s *brOaCl, id string) {
	title := brOaClT("authTitle", "Sign in with Claude")
	switch {
	case s.checking:
		sLoadingRow(c.Key("checking"), p)
	case s.authed && s.step == "success":
		who := s.email
		if who == "" {
			who = brOaClT("connectedFallback", "Connected to Claude Pro/Max")
		}
		provRow(c, p, "authed", sRowSpec{title: who, desc: brOaClT("authenticated", "Authenticated"), control: func() {
			if sButton(c.Key("logout"), p, btnOutlineSm, brOaClT("logout", "Log out"), false).Clicked() {
				a.brOaClLogout(st, s, id)
			}
		}})
	case s.step == "waiting_for_code", s.step == "submitting":
		sub := s.step == "submitting"
		provRow(c, p, "code", sRowSpec{title: brOaClT("enterCode", "Authorization code"), desc: brOaClT("enterCodeDesc", ""), below: func() {
			ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
				in := provInput(c.Key("code-in"), p, &s.code, brOaClT("codePlaceholder", "Paste the code here…")).Grow(1).Shrink(1).MinWidth(0)
				if s.focus {
					s.focus = false
					in.AutoFocus()
				}
				if sub {
					in.Opacity(0.5).Disabled(true)
				}
				empty := strings.TrimSpace(s.code) == ""
				if sButtonIcon(c.Key("submit"), p, btnPrimary, nil, sub, i18n.T("common.submit", "Submit"), empty || sub).Clicked() || in.Submitted() && !empty {
					a.brOaClSubmit(st, s, id)
				}
			})
		}})
	case s.step == "error":
		msg := s.err
		if msg == "" {
			msg = brOaClT("authError", "Sign-in failed")
		}
		provRow(c, p, "error", sRowSpec{title: title, alert: msg, control: func() {
			if sButton(c.Key("retry"), p, btnOutlineSm, brOaClT("tryAgain", "Try again"), false).Clicked() {
				s.step, s.err, s.code, s.verifier = "idle", "", "", ""
			}
		}})
	default:
		provRow(c, p, "signin", sRowSpec{title: title, desc: brOaClT("authDesc", ""), control: func() {
			if sButton(c.Key("connect"), p, btnPrimary, provT("settings.providersUi.signIn"), false).Clicked() {
				a.brOaClStart(s)
			}
		}})
	}
}
