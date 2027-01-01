package app

// MCP remote OAuth (window.mcpOAuth), natively: the add dialog's Authorize
// row (MCPAddServerDialog) and MCPOAuthBadge on installed remote servers.
//
// Electron's main process runs the MCP SDK's auth() (discovery, dynamic
// client registration, PKCE) and waits on the server's loopback
// /mcp/oauth/callback. The native app asks the alma-server to run that same
// flow (POST /api/mcp-servers/:id/oauth/start, server-patches/
// oauth-signin.patch), opens the authorization URL it gets back in the
// system browser, and polls the flow until the callback lands. The tokens
// are stored by the server (db.saveMCPOAuthToken), as in Electron.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var (
	// brOaMCPPoll is how often a pending flow is polled; brOaMCPWait caps
	// it (startOAuth's own timeout is 5 minutes).
	brOaMCPPoll = 500 * time.Millisecond
	brOaMCPWait = 6 * time.Minute
)

var errBrOaNoServer = errors.New("MCP OAuth needs a newer Alma server (oauth sign-in routes)")

// brOaMCPRun runs one authorization of server id against serverURL and
// returns its outcome (off the UI goroutine).
func brOaMCPRun(ctx context.Context, client *api.Client, id, serverURL string) error {
	f, err := client.BrOaMCPStart(ctx, id, serverURL)
	if api.BrOaMissing(err) {
		return errBrOaNoServer
	}
	if err != nil {
		return err
	}
	if f.Status == "redirect" && f.AuthURL != "" {
		brOaOpenBrowser(f.AuthURL)
		deadline := time.Now().Add(brOaMCPWait)
		for f.Status != "done" {
			if time.Now().After(deadline) {
				_ = client.BrOaMCPCancel(context.Background(), id)
				return errors.New("Authorization timed out")
			}
			select {
			case <-ctx.Done():
				_ = client.BrOaMCPCancel(context.Background(), id)
				return ctx.Err()
			case <-time.After(brOaMCPPoll):
			}
			if f, err = client.BrOaMCPFlowState(ctx, id); err != nil {
				if ctx.Err() != nil {
					continue
				}
				return err
			}
			if f.Status == "idle" {
				return errors.New("Authorization failed")
			}
		}
	}
	if !f.Success {
		if f.Error == "" {
			return errors.New("Authorization failed")
		}
		return errors.New(f.Error)
	}
	return nil
}

// ---- the add dialog ----

type brOaMCForm struct {
	url         string
	oauth       bool
	authorizing bool
	completed   bool
	gen         int
	cancel      context.CancelFunc
}

var brOaMCForms = map[*mcForm]*brOaMCForm{}

func brOaMCFormState(f *mcForm) *brOaMCForm {
	s := brOaMCForms[f]
	if s == nil {
		s = &brOaMCForm{url: f.url, oauth: f.oauth}
		brOaMCForms[f] = s
	}
	// Reset OAuth state when the URL changes or OAuth is turned off.
	if s.url != f.url || s.oauth != f.oauth {
		s.url, s.oauth = f.url, f.oauth
		s.completed, s.authorizing = false, false
		s.gen++
		if s.cancel != nil {
			s.cancel()
			s.cancel = nil
		}
	}
	return s
}

// brOaMCPCompleted is the add dialog's oauthCompleted, for mcValid.
func brOaMCPCompleted(f *mcForm) bool {
	s := brOaMCForms[f]
	return s != nil && s.completed && s.url == f.url && s.oauth == f.oauth
}

// brOaMCPAuthorize is the add dialog's handleAuthorize.
func (a *App) brOaMCPAuthorize(f *mcForm) {
	u := strings.TrimSpace(f.url)
	if u == "" || a.client == nil {
		return
	}
	s := brOaMCFormState(f)
	if s.cancel != nil {
		s.cancel()
	}
	s.authorizing, f.err = true, ""
	s.gen++
	gen := s.gen
	ctx, cancel := context.WithCancel(a.ctx)
	s.cancel = cancel
	client := a.client
	go func() {
		err := brOaMCPRun(ctx, client, "pending:"+u, u)
		a.update(func() {
			if s.gen != gen {
				return
			}
			s.authorizing, s.cancel = false, nil
			if err != nil {
				f.err = err.Error()
				if f.err == "" {
					f.err = g4T("settings.mcp.oauth.error", "Auth error")
				}
				return
			}
			s.completed, f.err = true, ""
		})
	}()
}

// brOaMCPAddRow is where the sign-in stands, with the button that starts
// it, under the OAuth switch.
func (a *App) brOaMCPAddRow(c *ui.Context, p *theme.Palette, f *mcForm) {
	s := brOaMCFormState(f)
	if !f.oauth {
		return
	}
	T := g4T
	ui.Row(c.Key("br-oa-mc-auth")).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(sgStackY).Children(func() {
		if s.completed {
			ui.Row(c).Gap(sgStep6).AlignItems(ui.Center).Children(func() {
				g5Dot(c, g5Green500)
				g4Xs(c, T("settings.mcp.oauth.authorized", "Authorized"), p.MutedForeground)
			})
		} else {
			g4Xs(c, T("settings.mcp.oauth.notAuthorizedYet", "Not authorized yet"), p.MutedForeground)
		}
		label := T("settings.mcp.oauth.authorize", "Authorize")
		switch {
		case s.authorizing:
			label = T("settings.mcp.oauth.authorizing", "Authorizing…")
		case s.completed:
			label = T("settings.mcp.oauth.reauthorize", "Re-authorize")
		}
		off := strings.TrimSpace(f.url) == "" || s.authorizing
		if mgBtn(c.Key("go"), p, btnOpt{V: btnOutlineSm, Sm: true, Spin: s.authorizing, Label: label, Disabled: off}).Shrink(0).Clicked() && !off {
			a.brOaMCPAuthorize(f)
		}
	})
}

// brOaSmallBtn is the MCP OAuth row's small button: mgBtn Sm (h is kept
// for the callers; mgBtn owns the height).
func brOaSmallBtn(c *ui.Context, p *theme.Palette, v btnVariant, icon *ui.SVG, spin bool, label string, disabled bool, h float32) ui.Element {
	return mgBtn(c, p, btnOpt{V: v, Sm: true, Icon: icon, Spin: spin, Label: label, Disabled: disabled}).Shrink(0)
}

// ---- MCPOAuthBadge ----

type brOaMCBadge struct {
	loading     bool
	status      *api.BrOaMCPStatus
	authorizing bool
	err         string
	missing     bool
}

type brOaMCKey struct {
	st *mcState
	id string
}

var brOaMCBadges = map[brOaMCKey]*brOaMCBadge{}

var brOaAuthHeaders = map[string]bool{"authorization": true, "x-api-key": true, "api-key": true, "x-auth-token": true}

// brOaStaticAuth is hasStaticAuthHeader.
func brOaStaticAuth(h map[string]string) bool {
	for k, v := range h {
		if brOaAuthHeaders[strings.ToLower(strings.TrimSpace(k))] && strings.TrimSpace(v) != "" && !strings.Contains(v, "${") {
			return true
		}
	}
	return false
}

func (a *App) brOaMCStatus(b *brOaMCBadge, id string) {
	if a.client == nil {
		b.loading = false
		return
	}
	client, ctx := a.client, a.ctx
	go func() {
		s, err := client.BrOaMCPStatus(ctx, id)
		a.update(func() {
			b.loading = false
			if err != nil {
				if api.BrOaMissing(err) {
					b.missing = true
					return
				}
				b.err = err.Error()
				return
			}
			b.status = &s
		})
	}()
}

// brOaMCStart is useMCPOAuth's startAuth.
func (a *App) brOaMCStart(b *brOaMCBadge, id, serverURL string) {
	if a.client == nil || serverURL == "" || b.authorizing {
		return
	}
	b.authorizing, b.err = true, ""
	client, ctx := a.client, a.ctx
	go func() {
		err := brOaMCPRun(ctx, client, id, serverURL)
		a.update(func() {
			b.authorizing = false
			if err != nil {
				b.err = err.Error()
				return
			}
			a.brOaMCStatus(b, id)
		})
	}()
}

// brOaMCPNoOAuth: a server that connected with no OAuth token does not use
// OAuth (Magpie's MCP hub, a local gateway), so its card offers no Authorize
// to press, and no Auth Error from pressing it: with nothing to discover, the
// flow could only end in the server's 404 for /register (Discord: Lifesign).
func brOaMCPNoOAuth(s api.MCServer, authed, authorizing bool) bool {
	return s.Status == "connected" && !authed && !authorizing
}

// brOaMCPBadge is MCPOAuthBadge, beside an installed remote server's name.
func (a *App) brOaMCPBadge(c *ui.Context, p *theme.Palette, st *mcState, s api.MCServer) {
	if !s.Config.IsRemote() || s.Config.URL == "" {
		return
	}
	k := brOaMCKey{st, s.ID}
	b := brOaMCBadges[k]
	if b == nil {
		b = &brOaMCBadge{loading: true}
		brOaMCBadges[k] = b
		a.brOaMCStatus(b, s.ID)
	}
	if b.missing {
		return
	}
	authed := b.status != nil && b.status.IsAuthorized
	if brOaStaticAuth(s.Config.Headers) && !authed {
		return
	}
	if brOaMCPNoOAuth(s, authed, b.authorizing) {
		return
	}
	T := g4T
	c = c.Key("br-oa-badge")
	switch {
	case b.loading:
		o := mcSecondary(T("settings.mcp.oauth.checking", "Checking…"), brOaILoaderCircle)
		o.spin = true
		mcBadge(c, p, o)
	case b.authorizing:
		o := mcSecondary(T("settings.mcp.oauth.authorizing", "Authorizing…"), brOaILoaderCircle)
		o.spin = true
		mcBadge(c, p, o)
	case b.err != "":
		ui.Row(c).Gap(sgChipGap).AlignItems(ui.Center).Children(func() {
			mcBadge(c, p, mcB{label: T("settings.mcp.oauth.error", "Auth error"), icon: brOaIShieldX, bad: true}).Tooltip(b.err)
			if brOaSmallBtn(c.Key("retry"), p, btnOutline, brOaILogIn, false, T("settings.mcp.oauth.retry", "Retry"), false, 19.5).Clicked() {
				a.brOaMCStart(b, s.ID, s.Config.URL)
			}
		})
	case authed && !b.status.NeedsReauth:
		tip := T("settings.mcp.oauth.authorizedHint", "OAuth authorization is active")
		if b.status.ExpiresAt > 0 {
			when := fxSysDateTime(time.UnixMilli(int64(b.status.ExpiresAt)).Local())
			tip += "\n" + T("settings.mcp.oauth.expiresAt", "Expires: {{date}}", "date", when)
		}
		if b.status.Scope != "" {
			tip += "\n" + T("settings.mcp.oauth.scope", "Scope") + ": " + b.status.Scope
		}
		mcBadge(c, p, mcGreen(p, T("settings.mcp.oauth.authorized", "Authorized"), brOaIShieldCheck)).Tooltip(tip)
	case b.status != nil && b.status.NeedsReauth:
		ui.Row(c).Gap(sgChipGap).AlignItems(ui.Center).Children(func() {
			mcBadge(c, p, mcB{label: T("settings.mcp.oauth.needsReauth", "Needs re-auth"), icon: brOaIShieldAlert, tint: brOaAmber600, strong: true}).
				Tooltip(T("settings.mcp.oauth.needsReauthHint", "Token has expired, re-authorization required"))
			if brOaSmallBtn(c.Key("reauth"), p, btnOutline, brOaILogIn, false, T("settings.mcp.oauth.reauthorize", "Re-authorize"), false, 19.5).Clicked() {
				a.brOaMCStart(b, s.ID, s.Config.URL)
			}
		})
	default:
		if brOaSmallBtn(c.Key("authorize"), p, btnOutline, brOaIShield, false, T("settings.mcp.oauth.authorize", "Authorize"), false, 19.5).Clicked() {
			a.brOaMCStart(b, s.ID, s.Config.URL)
		}
	}
}
