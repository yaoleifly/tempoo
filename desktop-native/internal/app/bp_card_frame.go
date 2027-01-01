package app

// Artifact Card Frame for inline HTML widgets (widgetRenderer, alma send widget,
// Bot IM cards): a crisp rounded container with a compact header bar carrying
// the title, an "Open in browser" button (↗), and a one-click "Share" button
// that publishes to share.alma.now (or a self-hosted share-server) and reveals
// an inline management bar directly beneath the header (so it is never occluded
// by the native WebView below).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	cardDefaultShareServerURL = "https://share.alma.now"
	dataSharedPagesAnchor     = "settings-data-shared-pages"
)

var (
	bpgIcExternal = lucide(`<path d="M15 3h6v6"></path><path d="M10 14 21 3"></path><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"></path>`)
	bpgIcShare    = lucide(`<circle cx="18" cy="5" r="3"></circle><circle cx="6" cy="12" r="3"></circle><circle cx="18" cy="19" r="3"></circle><line x1="8.59" x2="15.42" y1="13.51" y2="17.49"></line><line x1="15.41" x2="8.59" y1="6.51" y2="10.49"></line>`)
	bpgIcCopy     = lucide(`<rect width="14" height="14" x="8" y="8" rx="2" ry="2"></rect><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"></path>`)
	bpgIcCheck    = lucide(`<path d="M20 6 9 17l-5-5"></path>`)
	bpgIcGlobe    = lucide(`<circle cx="12" cy="12" r="10"></circle><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"></path><path d="M2 12h20"></path>`)
	bpgIcRefresh  = lucide(`<path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8"></path><path d="M21 3v5h-5"></path><path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16"></path><path d="M8 16H3v5"></path>`)
	bpgIcDownload = lucide(`<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"></path><polyline points="7 10 12 15 17 10"></polyline><line x1="12" x2="12" y1="15" y2="3"></line>`)
	bpgIcTrash    = lucide(`<path d="M3 6h18"></path><path d="M19 6v14c0 1-1 2-2 2H7c-1 0-2-1-2-2V6"></path><path d="M8 6V4c0-1 1-2 2-2h4c1 0 2 1 2 2v2"></path>`)
	bpgIcEye      = lucide(`<path d="M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0"></path><circle cx="12" cy="12" r="3"></circle>`)
	bpgIcLock     = lucide(`<rect width="18" height="11" x="3" y="11" rx="2" ry="2"></rect><path d="M7 11V7a5 5 0 0 1 10 0v4"></path>`)
	bpgIcAlert    = lucide(`<circle cx="12" cy="12" r="10"></circle><line x1="12" x2="12" y1="8" y2="12"></line><line x1="12" x2="12.01" y1="16" y2="16"></line>`)
)

// cardOpenExternal is hooked by unit tests to observe external URL launches.
var cardOpenExternal = openExternal

// bpgCardMeta carries identity and backend routing for a card's header actions.
type bpgCardMeta struct {
	sourceKey string
	cardID    string
	version   int
	herdrPane string
	herdrPath string
	herdrBase string
	herdrHTTP *http.Client
	seamless  bool
}

type cardErrKind int

const (
	cardErrNone cardErrKind = iota
	cardErrAuth
	cardErrUnreachable
	cardErrOther
)

type cardShareState struct {
	loaded      bool
	loading     bool
	shares      map[string]*api.CardShare
	list        []*api.CardShare
	serverURL   string
	busy        map[string]bool
	openKey     string
	errMsg      map[string]string
	errKind     map[string]cardErrKind
	passDrafts  map[string]*string
	copiedKey   string
	copiedAt    time.Time
	pendingCopy string

	// Share server configuration (GET/PUT /api/cards/config)
	cfgLoaded  bool
	cfgLoading bool
	cfgSaving  bool
	cfg        *api.CardShareConfig
	cfgURL     string
	cfgToken   string
	cfgErr     string
	urlDraft   sDraft // Settings' fields for cfgURL and cfgToken
	tokenDraft sDraft
}

var cardShareStates = map[*App]*cardShareState{}

func (a *App) cardShares() *cardShareState {
	st := cardShareStates[a]
	if st == nil {
		st = &cardShareState{
			shares:     map[string]*api.CardShare{},
			busy:       map[string]bool{},
			errMsg:     map[string]string{},
			errKind:    map[string]cardErrKind{},
			passDrafts: map[string]*string{},
		}
		cardShareStates[a] = st
	}
	return st
}

func (st *cardShareState) upsert(s *api.CardShare) {
	if s == nil || s.SourceKey == "" {
		return
	}
	st.shares[s.SourceKey] = s
	for i, cur := range st.list {
		if cur != nil && cur.SourceKey == s.SourceKey {
			st.list[i] = s
			return
		}
	}
	st.list = append([]*api.CardShare{s}, st.list...)
}

func (st *cardShareState) remove(sourceKey, slug string) {
	delete(st.shares, sourceKey)
	next := make([]*api.CardShare, 0, len(st.list))
	for _, s := range st.list {
		if s != nil && s.SourceKey != sourceKey && (slug == "" || s.Slug != slug) {
			next = append(next, s)
		}
	}
	st.list = next
	if st.openKey == sourceKey {
		st.openKey = ""
	}
}

func (st *cardShareState) passDraft(skey string) *string {
	if st.passDrafts == nil {
		st.passDrafts = map[string]*string{}
	}
	d := st.passDrafts[skey]
	if d == nil {
		s := ""
		d = &s
		st.passDrafts[skey] = d
	}
	return d
}

func (st *cardShareState) clearErr(skey string) {
	delete(st.errMsg, skey)
	delete(st.errKind, skey)
}

func (st *cardShareState) setErr(skey string, err error) string {
	kind, msg := cardClassifyShareError(err)
	if st.errMsg == nil {
		st.errMsg = map[string]string{}
	}
	if st.errKind == nil {
		st.errKind = map[string]cardErrKind{}
	}
	st.errMsg[skey] = msg
	st.errKind[skey] = kind
	return msg
}

// cardClassifyShareError turns transport / HTTP errors from share operations
// into actionable user-facing guidance.
func cardClassifyShareError(err error) (cardErrKind, string) {
	if err == nil {
		return cardErrNone, ""
	}
	var ae *api.Error
	if errors.As(err, &ae) {
		low := strings.ToLower(ae.Message)
		if ae.Status == http.StatusUnauthorized || ae.Status == http.StatusForbidden ||
			strings.Contains(low, "unauthorized") || strings.Contains(low, "not signed in") ||
			strings.Contains(low, "sign in") || strings.Contains(low, "invalid token") ||
			strings.Contains(low, "auth required") {
			return cardErrAuth, i18n.T("cards.errorAuth", "Sign in or configure a share server token in Settings → Data to publish web pages.")
		}
		if ae.Status == http.StatusBadGateway || ae.Status == http.StatusServiceUnavailable || ae.Status == http.StatusGatewayTimeout ||
			strings.Contains(low, "unreachable") || strings.Contains(low, "connection refused") ||
			strings.Contains(low, "no such host") || strings.Contains(low, "timeout") ||
			strings.Contains(low, "dial tcp") || strings.Contains(low, "server unavailable") {
			return cardErrUnreachable, i18n.T("cards.errorUnreachable", "Could not reach the share server. Check your network or Share Server URL in Settings → Data.")
		}
		if strings.TrimSpace(ae.Message) != "" {
			return cardErrOther, ae.Message
		}
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return cardErrUnreachable, i18n.T("cards.errorUnreachable", "Could not reach the share server. Check your network or Share Server URL in Settings → Data.")
	}
	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "401") || strings.Contains(low, "unauthorized") ||
		strings.Contains(low, "not signed in") || strings.Contains(low, "invalid token") ||
		strings.Contains(low, "auth required"):
		return cardErrAuth, i18n.T("cards.errorAuth", "Sign in or configure a share server token in Settings → Data to publish web pages.")
	case strings.Contains(low, "dial tcp") || strings.Contains(low, "connection refused") ||
		strings.Contains(low, "no such host") || strings.Contains(low, "timeout") ||
		strings.Contains(low, "unreachable") || strings.Contains(low, "server unavailable") ||
		strings.Contains(low, "eof") || strings.Contains(low, "connect:"):
		return cardErrUnreachable, i18n.T("cards.errorUnreachable", "Could not reach the share server. Check your network or Share Server URL in Settings → Data.")
	default:
		return cardErrOther, err.Error()
	}
}

// cardShareIsOutdated reports whether the local card content has diverged from
// the published version on the share server.
func cardShareIsOutdated(share *api.CardShare, in *bpgInput, meta bpgCardMeta) bool {
	if share == nil || share.PublishedHash == "" {
		return false
	}
	if share.CurrentHash != "" {
		return share.CurrentHash != share.PublishedHash
	}
	if meta.cardID == "" && in != nil && in.html != "" && !strings.Contains(in.html, "/api/cards/herdr/asset?") {
		sum := sha256.Sum256([]byte(in.html))
		return hex.EncodeToString(sum[:]) != share.PublishedHash
	}
	return false
}

func cardViewsLabel(n int) string {
	key := "cards.views_other"
	fallback := "{{count}} views"
	if n == 1 {
		key = "cards.views_one"
		fallback = "{{count}} view"
	}
	return i18n.T(key, fallback, "count", n)
}

func cardExpiryLabel(expiresAt string) string {
	if expiresAt != "" {
		if ts, err := time.Parse(time.RFC3339, expiresAt); err == nil {
			return i18n.T("cards.expiresOn", "Expires {{date}}", "date", ts.Local().Format("2006-01-02"))
		}
	}
	return i18n.T("cards.expiresNever", "Never expires")
}

func (a *App) cardSharesEnsureLoaded() {
	st := a.cardShares()
	if st.loaded || st.loading || a.client == nil {
		return
	}
	a.cardSharesReloadRefresh(false)
}

func (a *App) cardSharesReload() {
	a.cardSharesReloadRefresh(true)
}

func (a *App) cardSharesReloadRefresh(refresh bool) {
	if a.client == nil {
		return
	}
	st := a.cardShares()
	if st.loading {
		return
	}
	st.loading = true
	client := a.client
	ctx := a.ctx
	go func() {
		res, err := client.ListCardSharesRefresh(ctx, refresh)
		a.update(func() {
			st.loading, st.loaded = false, true
			if err != nil || res == nil {
				return
			}
			st.shares = map[string]*api.CardShare{}
			st.list = res.Shares
			st.serverURL = res.ServerURL
			for _, s := range res.Shares {
				if s != nil {
					st.shares[s.SourceKey] = s
				}
			}
		})
	}()
}

// cardSharesRefreshMeta refreshes share metadata (?refresh=1) for either a
// remote computer Herdr card or the local server when opening the bar.
func (a *App) cardSharesRefreshMeta(meta bpgCardMeta) {
	if meta.herdrBase != "" && meta.herdrHTTP != nil {
		ctx := a.ctx
		go func() {
			var res api.CardShareList
			if err := api.CardHTTPDo(ctx, meta.herdrBase, meta.herdrHTTP, http.MethodGet, "/api/cards/shares?refresh=1", nil, &res); err != nil {
				return
			}
			a.update(func() {
				st := a.cardShares()
				for _, s := range res.Shares {
					if s != nil {
						st.shares[s.SourceKey] = s
					}
				}
			})
		}()
		return
	}
	a.cardSharesReloadRefresh(true)
}

func (a *App) cardShareConfigEnsureLoaded() {
	st := a.cardShares()
	if st.cfgLoaded || st.cfgLoading || a.client == nil {
		return
	}
	a.cardShareConfigReload()
}

func (a *App) cardShareConfigReload() {
	if a.client == nil {
		return
	}
	st := a.cardShares()
	if st.cfgLoading {
		return
	}
	st.cfgLoading = true
	client := a.client
	ctx := a.ctx
	go func() {
		res, err := client.GetCardShareConfig(ctx)
		a.update(func() {
			st.cfgLoading, st.cfgLoaded = false, true
			if err != nil || res == nil {
				return
			}
			st.applyConfig(res)
		})
	}()
}

func (st *cardShareState) defaultServerURL() string {
	if st.cfg != nil && strings.TrimSpace(st.cfg.DefaultShareServerURL) != "" {
		return strings.TrimRight(strings.TrimSpace(st.cfg.DefaultShareServerURL), "/")
	}
	return cardDefaultShareServerURL
}

func (st *cardShareState) currentServerURL() string {
	if st.cfg != nil && strings.TrimSpace(st.cfg.ShareServerURL) != "" {
		return strings.TrimRight(strings.TrimSpace(st.cfg.ShareServerURL), "/")
	}
	return st.defaultServerURL()
}

func (st *cardShareState) applyConfig(cfg *api.CardShareConfig) {
	st.cfg = cfg
	st.cfgErr = ""
	def := st.defaultServerURL()
	cur := strings.TrimRight(strings.TrimSpace(cfg.ShareServerURL), "/")
	if cur == "" || cur == def {
		st.cfgURL = ""
	} else {
		st.cfgURL = cur
	}
}

func (a *App) cardShareConfigSave() {
	if a.client == nil {
		return
	}
	st := a.cardShares()
	if st.cfgSaving {
		return
	}
	rawURL := strings.TrimRight(strings.TrimSpace(st.cfgURL), "/")
	if rawURL != "" && !strings.HasPrefix(strings.ToLower(rawURL), "http://") && !strings.HasPrefix(strings.ToLower(rawURL), "https://") {
		st.cfgErr = i18n.T("settings.data.sharedPages.invalidUrl", "Server URL must start with http:// or https://")
		return
	}
	req := api.CardShareConfigUpdate{
		ShareServerURL: &rawURL,
	}
	if tok := strings.TrimSpace(st.cfgToken); tok != "" {
		req.ShareToken = &tok
	}
	st.cfgSaving = true
	st.cfgErr = ""
	client := a.client
	ctx := a.ctx
	go func() {
		res, err := client.UpdateCardShareConfig(ctx, req)
		a.update(func() {
			st.cfgSaving = false
			if err != nil {
				_, st.cfgErr = cardClassifyShareError(err)
				return
			}
			st.cfgToken = ""
			if res != nil {
				st.applyConfig(res)
			}
			a.dataSToast(toastSuccess, i18n.T("settings.data.sharedPages.configSaved", "Share server settings saved"))
			a.cardSharesReloadRefresh(false)
		})
	}()
}

func (a *App) cardShareConfigClearToken() {
	if a.client == nil {
		return
	}
	st := a.cardShares()
	if st.cfgSaving {
		return
	}
	st.cfgSaving = true
	st.cfgErr = ""
	client := a.client
	ctx := a.ctx
	go func() {
		res, err := client.UpdateCardShareConfig(ctx, api.CardShareConfigUpdate{ClearToken: true})
		a.update(func() {
			st.cfgSaving = false
			if err != nil {
				_, st.cfgErr = cardClassifyShareError(err)
				return
			}
			st.cfgToken = ""
			if res != nil {
				st.applyConfig(res)
			}
			a.dataSToast(toastSuccess, i18n.T("settings.data.sharedPages.tokenCleared", "API token cleared"))
		})
	}()
}

func (a *App) cardShareConfigReset() {
	if a.client == nil {
		return
	}
	st := a.cardShares()
	if st.cfgSaving {
		return
	}
	empty := ""
	st.cfgSaving = true
	st.cfgErr = ""
	client := a.client
	ctx := a.ctx
	go func() {
		res, err := client.UpdateCardShareConfig(ctx, api.CardShareConfigUpdate{ShareServerURL: &empty})
		a.update(func() {
			st.cfgSaving = false
			if err != nil {
				_, st.cfgErr = cardClassifyShareError(err)
				return
			}
			st.cfgToken = ""
			if res != nil {
				st.applyConfig(res)
			} else {
				st.cfgURL = ""
			}
			a.dataSToast(toastSuccess, i18n.T("settings.data.sharedPages.configReset", "Reset to default share server"))
			a.cardSharesReloadRefresh(false)
		})
	}()
}

// cardSharesOnEvent keeps the client share cache synchronized across windows
// and devices when /ws/threads broadcasts card_share_updated.
func (a *App) cardSharesOnEvent(ev api.Event) {
	if ev.Type != "card_share_updated" {
		return
	}
	var payload struct {
		SourceKey string         `json:"sourceKey"`
		Slug      string         `json:"slug"`
		Revoked   bool           `json:"revoked"`
		Share     *api.CardShare `json:"share"`
	}
	if json.Unmarshal(ev.Data, &payload) != nil || payload.SourceKey == "" {
		return
	}
	st := a.cardShares()
	if payload.Revoked {
		st.remove(payload.SourceKey, payload.Slug)
		return
	}
	if payload.Share != nil {
		if payload.Share.SourceKey == "" {
			payload.Share.SourceKey = payload.SourceKey
		}
		st.upsert(payload.Share)
	}
}

func (a *App) cardFlushClipboard(c *ui.Context) {
	st := a.cardShares()
	if st.pendingCopy != "" {
		txt := st.pendingCopy
		st.pendingCopy = ""
		c.WriteClipboard(txt)
	}
}

func (a *App) cardSourceKey(key string, meta bpgCardMeta) string {
	if meta.sourceKey != "" {
		return meta.sourceKey
	}
	if meta.cardID != "" {
		return "card:" + meta.cardID
	}
	return "widget:" + key
}

func (a *App) cardShareReq(key string, in *bpgInput, meta bpgCardMeta, dark bool, expiresInDays int) api.CardShareReq {
	req := api.CardShareReq{
		SourceKey:   a.cardSourceKey(key, meta),
		CardID:      meta.cardID,
		Title:       in.title,
		Description: in.desc,
		HTML:        in.html,
		HerdrPane:   meta.herdrPane,
		HerdrPath:   meta.herdrPath,
		Dark:        dark,
	}
	if expiresInDays > 0 {
		d := expiresInDays
		req.ExpiresInDays = &d
	}
	return req
}

func (a *App) cardShouldOpenInApp(mods ui.Modifiers) bool {
	if mods&ui.Alt != 0 || mods&(ui.Super|ui.Ctrl) != 0 {
		return false
	}
	return a.settingAt("chat.openLinksInApp") == true
}

func (a *App) cardOpenURL(u string, mods ui.Modifiers) {
	if u == "" {
		return
	}
	if a.cardShouldOpenInApp(mods) && a.win != nil {
		a.brOpenInDock(u)
		return
	}
	cardOpenExternal(u)
}

func (a *App) cardOpenButtonAction(key string, in *bpgInput, meta bpgCardMeta, dark bool, share *api.CardShare, mods ui.Modifiers) {
	if mods&ui.Alt != 0 && share != nil && share.ShareURL != "" {
		cardOpenExternal(share.ShareURL)
		return
	}
	a.cardOpenInBrowser(key, in, meta, dark, mods)
}

func (a *App) cardOpenInBrowser(key string, in *bpgInput, meta bpgCardMeta, dark bool, mods ui.Modifiers) {
	req := a.cardShareReq(key, in, meta, dark, 0)
	client := a.client
	ctx := a.ctx
	go func() {
		var u string
		var err error
		if meta.herdrBase != "" && meta.herdrHTTP != nil {
			var res api.CardPreviewResp
			err = api.CardHTTPDo(ctx, meta.herdrBase, meta.herdrHTTP, http.MethodPost, "/api/cards/preview", req, &res)
			if err == nil && res.Path != "" {
				u = strings.TrimRight(meta.herdrBase, "/") + res.Path
			}
		} else if client != nil {
			res, e := client.CreateCardPreview(ctx, req)
			err = e
			if res != nil {
				u = res.URL
			}
		}
		a.update(func() {
			if err != nil || u == "" {
				a.showToast(i18n.T("cards.openFailed", "Couldn't open card in browser"))
				return
			}
			a.cardOpenURL(u, mods)
		})
	}()
}

func (a *App) cardPublishShare(key string, in *bpgInput, meta bpgCardMeta, dark bool, expiresInDays int) {
	skey := a.cardSourceKey(key, meta)
	st := a.cardShares()
	if st.busy[skey] {
		return
	}
	st.busy[skey] = true
	st.clearErr(skey)
	req := a.cardShareReq(key, in, meta, dark, expiresInDays)
	client := a.client
	ctx := a.ctx
	go func() {
		var res *api.CardShare
		var err error
		if meta.herdrBase != "" && meta.herdrHTTP != nil {
			var out api.CardShare
			err = api.CardHTTPDo(ctx, meta.herdrBase, meta.herdrHTTP, http.MethodPost, "/api/cards/share", req, &out)
			if err == nil {
				res = &out
			}
		} else if client != nil {
			res, err = client.ShareCard(ctx, req)
		} else {
			err = fmt.Errorf("server unavailable")
		}
		a.update(func() {
			delete(st.busy, skey)
			if err != nil || res == nil {
				if err == nil {
					err = fmt.Errorf("share failed")
				}
				msg := st.setErr(skey, err)
				st.openKey = skey
				a.showToast(msg)
				return
			}
			if res.SourceKey == "" {
				res.SourceKey = skey
			}
			st.upsert(res)
			st.openKey = skey
			st.pendingCopy = res.ShareURL
			st.copiedKey = skey
			st.copiedAt = time.Now()
			if res.Updated {
				a.showToast(i18n.T("cards.shareUpdated", "Updated shared page · Link copied"))
			} else {
				a.showToast(i18n.T("cards.linkCopied", "Link copied to clipboard"))
			}
		})
	}()
}

func (a *App) cardUpdateExpiry(skey string, meta bpgCardMeta, days int) {
	st := a.cardShares()
	cur := st.shares[skey]
	if cur == nil || st.busy[skey] {
		return
	}
	st.busy[skey] = true
	st.clearErr(skey)
	client := a.client
	ctx := a.ctx
	go func() {
		var res *api.CardShare
		var err error
		if meta.herdrBase != "" && meta.herdrHTTP != nil {
			var out api.CardShare
			d := days
			err = api.CardHTTPDo(ctx, meta.herdrBase, meta.herdrHTTP, http.MethodPatch, "/api/cards/share", api.CardSharePatchReq{
				SourceKey:     skey,
				Slug:          cur.Slug,
				ExpiresInDays: &d,
			}, &out)
			if err == nil {
				res = &out
			}
		} else if client != nil {
			res, err = client.UpdateCardShareExpiry(ctx, skey, cur.Slug, days)
		}
		a.update(func() {
			delete(st.busy, skey)
			if err != nil {
				msg := st.setErr(skey, err)
				a.showToast(msg)
				return
			}
			if res != nil {
				if res.SourceKey == "" {
					res.SourceKey = skey
				}
				st.upsert(res)
			}
			a.showToast(i18n.T("cards.expiryUpdated", "Link expiration updated"))
		})
	}()
}

func (a *App) cardUpdatePasscode(skey string, meta bpgCardMeta, passcode string) {
	st := a.cardShares()
	cur := st.shares[skey]
	if cur == nil || st.busy[skey] {
		return
	}
	st.busy[skey] = true
	st.clearErr(skey)
	client := a.client
	ctx := a.ctx
	go func() {
		var res *api.CardShare
		var err error
		if meta.herdrBase != "" && meta.herdrHTTP != nil {
			var out api.CardShare
			p := passcode
			err = api.CardHTTPDo(ctx, meta.herdrBase, meta.herdrHTTP, http.MethodPatch, "/api/cards/share", api.CardSharePatchReq{
				SourceKey: skey,
				Slug:      cur.Slug,
				Passcode:  &p,
			}, &out)
			if err == nil {
				res = &out
			}
		} else if client != nil {
			res, err = client.UpdateCardSharePasscode(ctx, skey, cur.Slug, passcode)
		}
		a.update(func() {
			delete(st.busy, skey)
			if err != nil {
				msg := st.setErr(skey, err)
				a.showToast(msg)
				return
			}
			if res != nil {
				if res.SourceKey == "" {
					res.SourceKey = skey
				}
				st.upsert(res)
			}
			*st.passDraft(skey) = ""
			if passcode == "" {
				a.showToast(i18n.T("cards.passcodeRemoved", "Passcode removed"))
			} else {
				a.showToast(i18n.T("cards.passcodeSet", "Passcode protection enabled"))
			}
		})
	}()
}

func (a *App) cardStopShare(skey, slug string, meta bpgCardMeta) {
	st := a.cardShares()
	if st.busy[skey] {
		return
	}
	st.busy[skey] = true
	st.clearErr(skey)
	client := a.client
	ctx := a.ctx
	go func() {
		var err error
		if meta.herdrBase != "" && meta.herdrHTTP != nil {
			q := url.Values{}
			if skey != "" {
				q.Set("sourceKey", skey)
			}
			if slug != "" {
				q.Set("slug", slug)
			}
			err = api.CardHTTPDo(ctx, meta.herdrBase, meta.herdrHTTP, http.MethodDelete, "/api/cards/share?"+q.Encode(), nil, nil)
		} else if client != nil {
			err = client.UnshareCard(ctx, skey, slug)
		}
		a.update(func() {
			delete(st.busy, skey)
			if err != nil {
				msg := st.setErr(skey, err)
				a.showToast(msg)
				if a.settingsOpen {
					a.dataSToast(toastError, msg)
				}
				return
			}
			st.remove(skey, slug)
			doneMsg := i18n.T("cards.unshared", "Stopped sharing")
			a.showToast(doneMsg)
			if a.settingsOpen {
				a.dataSToast(toastSuccess, doneMsg)
			}
		})
	}()
}

func (a *App) cardExportOffline(in *bpgInput, meta bpgCardMeta, dark bool) {
	if a.client == nil {
		return
	}
	q := url.Values{}
	if meta.cardID != "" {
		q.Set("cardId", meta.cardID)
	} else if meta.herdrPane != "" && meta.herdrPath != "" {
		q.Set("pane", meta.herdrPane)
		q.Set("path", meta.herdrPath)
	} else {
		// Fall back to opening the standalone preview where user can Save Page As.
		a.cardOpenInBrowser("", in, meta, dark, ui.Alt)
		return
	}
	if in.title != "" {
		q.Set("title", in.title)
	}
	if dark {
		q.Set("theme", "dark")
	}
	base := a.client.Base
	if meta.herdrBase != "" {
		base = strings.TrimRight(meta.herdrBase, "/")
	}
	cardOpenExternal(base + "/api/cards/export?" + q.Encode())
}

// bpgRewriteCardAssets replaces relative `./assets/<name>` with absolute loopback
// URLs so inline native WebViews load local companion images cleanly.
var bpgAssetRe = regexp.MustCompile(`\./assets/([a-zA-Z0-9._-]+)`)

func (a *App) bpgRewriteCardAssets(html, cardID string) string {
	if cardID == "" || a.client == nil || !strings.Contains(html, "./assets/") {
		return html
	}
	base := a.client.Own("/api/cards/" + url.PathEscape(cardID) + "/assets")
	return bpgAssetRe.ReplaceAllStringFunc(html, func(m string) string {
		name := strings.TrimPrefix(m, "./assets/")
		return base + "/" + url.PathEscape(name)
	})
}

func cardAmberColors(p *theme.Palette) (dot, fg, bg ui.Color) {
	dot = ui.Hex("#f59e0b")
	if p.Dark {
		return dot, ui.Hex("#fbbf24"), dot.Alpha(0.16)
	}
	return dot, ui.Hex("#b45309"), dot.Alpha(0.14)
}

// bpgTitle and bpgDesc are what stands over an embedded page or a chart, in
// the reply's own type: they line up with its text.
func bpgTitle(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(msgProseSize).LineHeight(chatLine / float32(msgProseSize)).FontWeight(600).TextColor(p.Foreground)
}

func bpgDesc(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(msgProseCodeSize).LineHeight(msgProseCodeLine).TextColor(p.MutedForeground)
}

// bpCardFrame puts a widget's page in the reply: its title with the
// version/shared/outdated badges, ↗ Open in browser and Share, what it is,
// the Share Management Bar when asked for (never occluded by the native
// WebView), and the page, as wide as the text around it. There is no frame:
// most pages draw cards of their own, and a box around those boxes set the
// page 11px off the text it belongs to.
func (a *App) bpCardFrame(c *ui.Context, p *theme.Palette, key string, in *bpgInput, meta bpgCardMeta, streaming bool, body func()) {
	a.cardSharesEnsureLoaded()
	a.cardFlushClipboard(c)

	if meta.seamless {
		ui.Column(c).FillWidth().Gap(chatBlock).Children(func() {
			if in.title != "" || in.desc != "" {
				ui.Column(c).FillWidth().Gap(chatTight).Children(func() {
					if in.title != "" {
						bpgTitle(c, p, in.title)
					}
					if in.desc != "" {
						bpgDesc(c, p, in.desc)
					}
				})
			}
			body()
		})
		return
	}

	T := i18n.T
	skey := a.cardSourceKey(key, meta)
	st := a.cardShares()
	share := st.shares[skey]
	busy := st.busy[skey]
	expanded := st.openKey == skey
	errText := st.errMsg[skey]
	outdated := cardShareIsOutdated(share, in, meta)
	locked := share != nil && share.Visibility == "passcode"
	title := strings.TrimSpace(in.title)
	if title == "" {
		title = T("cards.untitled", "Interactive Card")
	}

	toggleBar := func() {
		if expanded {
			st.openKey = ""
		} else {
			st.openKey = skey
			a.cardSharesRefreshMeta(meta)
		}
	}

	ui.Column(c.Key("card-" + key)).FillWidth().Gap(chatBlock).Children(func() {
		// ── Title, what it is, its buttons ──────────────────────────
		ui.Column(c.Key("hdr")).FillWidth().Gap(chatTight).Children(func() {
			ui.Row(c.Key("hdr-row")).FillWidth().Height(chatLine).Gap(8).
				AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				// Left: Title + optional version / shared / update-available pills
				ui.Row(c.Key("hdr-l")).Grow(1).Shrink(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
					bpgTitle(c, p, title).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
					if meta.version > 1 {
						ui.Row(c).Padding(1.5, 6).Radius(999).Background(p.Secondary.Alpha(0.8)).Shrink(0).Children(func() {
							ui.Text(c, "v"+strconv.Itoa(meta.version)).FontSize(11).FontWeight(500).TextColor(p.MutedForeground).NoWrap()
						})
					}
					if share != nil {
						pill := ui.ButtonBase(c.Key("shared-pill")).Padding(2, 7).Radius(999).Gap(4).
							AlignItems(ui.Center).Shrink(0).Background(ui.Hex("#10b981").Alpha(0.14)).Cursor(ui.CursorPointer)
						if pill.Hovered() {
							pill.Background(ui.Hex("#10b981").Alpha(0.22))
						}
						pill.Children(func() {
							ui.Box(c).Size(6, 6).Radius(3).Background(ui.Hex("#10b981")).Shrink(0)
							if locked {
								ui.Icon(c, bpgIcLock).Size(10.5, 10.5).TextColor(ui.Hex("#10b981")).Shrink(0)
							}
							ui.Text(c, T("cards.shared", "Shared")).FontSize(11).FontWeight(500).TextColor(ui.Hex("#10b981")).NoWrap()
						})
						if pill.Clicked() {
							toggleBar()
						}
					}
					if outdated {
						amberDot, amberFg, amberBg := cardAmberColors(p)
						updPill := ui.ButtonBase(c.Key("outdated-pill")).Padding(2, 7).Radius(999).Gap(4).
							AlignItems(ui.Center).Shrink(0).Background(amberBg).Cursor(ui.CursorPointer)
						if updPill.Hovered() {
							updPill.Background(amberDot.Alpha(0.24))
						}
						updPill.Children(func() {
							ui.Box(c).Size(6, 6).Radius(3).Background(amberDot).Shrink(0)
							ui.Text(c, T("cards.updateAvailable", "Update available")).FontSize(11).FontWeight(500).TextColor(amberFg).NoWrap()
						})
						if updPill.Clicked() {
							if !expanded {
								st.openKey = skey
								a.cardSharesRefreshMeta(meta)
							} else if !busy {
								a.cardPublishShare(key, in, meta, p.Dark, 0)
							}
						}
					}
				})

				// Right: Open in Browser (↗) + Share button
				if !streaming && in.html != "" {
					// The last icon, not its button, ends where the text does.
					ui.Row(c.Key("hdr-r")).Gap(4).AlignItems(ui.Center).Shrink(0).Margin(0, -6, 0, 0).Children(func() {
						// Open in browser button (honors chat.openLinksInApp; Alt opens external / shared URL directly)
						openBtn := ui.ButtonBase(c.Key("open-btn")).Size(chatToolbar, chatToolbar).Radius(6).
							AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).
							Label(T("cards.openInBrowser", "Open in browser"))
						fg := p.MutedForeground
						if openBtn.Hovered() {
							openBtn.Background(p.Accent.Alpha(0.8))
							fg = p.Foreground
						}
						openBtn.Children(func() {
							ui.Icon(c, bpgIcExternal).Size(14, 14).TextColor(fg)
						})
						if openBtn.Clicked() {
							mods := openBtn.ClickModifiers()
							if mods == 0 {
								mods = c.Modifiers()
							}
							a.cardOpenButtonAction(key, in, meta, p.Dark, share, mods)
						}

						// Share button
						shareTip := T("cards.shareWebPage", "Share as web page")
						if share != nil {
							shareTip = T("cards.manageShare", "Manage shared link")
						}
						shareBtn := ui.ButtonBase(c.Key("share-btn")).Size(chatToolbar, chatToolbar).Radius(6).
							AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).
							Label(shareTip)
						sfg := p.MutedForeground
						if share != nil {
							sfg = p.Primary
						}
						if expanded {
							shareBtn.Background(p.Accent.Alpha(0.9))
							sfg = p.Foreground
						} else if shareBtn.Hovered() {
							shareBtn.Background(p.Accent.Alpha(0.8))
							sfg = p.Foreground
						}
						shareBtn.Children(func() {
							if busy {
								ic := ui.Icon(c, bpgLoader2).Size(14, 14).TextColor(p.Primary)
								ic.TransformOrigin(0.5, 0.5).Spinning("spin", time.Second)
							} else {
								ui.Icon(c, bpgIcShare).Size(14, 14).TextColor(sfg)
							}
						})
						if shareBtn.Clicked() && !busy {
							if share == nil {
								a.cardPublishShare(key, in, meta, p.Dark, 0)
							} else {
								toggleBar()
							}
						}
					})
				}
			})
			if strings.TrimSpace(in.desc) != "" {
				bpgDesc(c, p, in.desc)
			}
		})

		// ── Inline Share Management Bar (under the title, above the page) ──
		if expanded && (share != nil || errText != "") {
			ui.Column(c.Key("share-bar")).FillWidth().Padding(10, 12).Gap(8).Radius(8).
				Border(1, p.Border.Alpha(0.7)).Children(func() {
				if errText != "" {
					ui.Row(c.Key("sb-err")).Padding(8, 10).Gap(8).Radius(8).Wrap().
						Border(1, p.Destructive.Alpha(0.28)).Background(p.Destructive.Alpha(0.08)).
						AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
						ui.Row(c).Grow(1).Shrink(1).MinWidth(140).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, bpgIcAlert).Size(14, 14).TextColor(p.Destructive).Shrink(0)
							ui.Text(c, errText).FontSize(12).LineHeight(1.4).TextColor(p.Destructive).Shrink(1).MinWidth(0)
						})
						ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							if meta.herdrBase == "" {
								if bpCardMiniBtn(c.Key("err-settings"), p, siSettings, T("cards.openShareSettings", "Share settings"), false).Clicked() {
									a.openSettingsTab("data", dataSharedPagesAnchor)
								}
							}
							if bpCardMiniBtn(c.Key("offline-err"), p, bpgIcDownload, T("cards.saveHtml", "Save HTML"), false).Clicked() {
								a.cardExportOffline(in, meta, p.Dark)
							}
						})
					})
				}
				if share != nil {
					// Row 1: URL + View count badge + Copy + Open + Update/Sync
					ui.Row(c.Key("sb-r1")).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, bpgIcGlobe).Size(13, 13).TextColor(p.MutedForeground).Shrink(0)
						ui.Text(c, share.ShareURL).Font(theme.FontMono).FontSize(11.5).TextColor(p.Foreground).
							MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0).Selectable()

						if share.ViewCount > 0 {
							ui.Row(c.Key("sb-views")).Padding(2, 7).Radius(999).Gap(4).AlignItems(ui.Center).
								Background(p.Secondary.Alpha(0.75)).Shrink(0).Children(func() {
								ui.Icon(c, bpgIcEye).Size(11.5, 11.5).TextColor(p.MutedForeground).Shrink(0)
								ui.Text(c, cardViewsLabel(share.ViewCount)).FontSize(11).FontWeight(500).TextColor(p.MutedForeground).NoWrap()
							})
						}

						justCopied := st.copiedKey == skey && time.Since(st.copiedAt) < 2*time.Second
						cpIcon, cpLabel := bpgIcCopy, T("common.copy", "Copy")
						if justCopied {
							cpIcon, cpLabel = bpgIcCheck, T("common.copied", "Copied")
						}
						if bpCardMiniBtn(c.Key("sb-copy"), p, cpIcon, cpLabel, false).Clicked() {
							c.WriteClipboard(share.ShareURL)
							st.copiedKey, st.copiedAt = skey, time.Now()
							a.showToast(T("cards.linkCopied", "Link copied to clipboard"))
						}
						openShareBtn := bpCardMiniBtn(c.Key("sb-open"), p, bpgIcExternal, T("common.open", "Open"), false)
						if openShareBtn.Clicked() {
							mods := openShareBtn.ClickModifiers()
							if mods == 0 {
								mods = c.Modifiers()
							}
							a.cardOpenURL(share.ShareURL, mods)
						}
						var updBtn ui.Element
						if outdated {
							updBtn = bpCardMiniBtnPrimary(c.Key("sb-upd"), p, bpgIcRefresh, T("cards.syncUpdate", "Sync update"), busy)
						} else {
							updBtn = bpCardMiniBtn(c.Key("sb-upd"), p, bpgIcRefresh, T("cards.updateShare", "Update"), false)
						}
						if updBtn.Clicked() && !busy {
							a.cardPublishShare(key, in, meta, p.Dark, 0)
						}
					})

					// Row 2: Passcode protection (status badge + inline input + Set/Remove)
					ui.Row(c.Key("sb-pass")).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
						if locked {
							_, amberFg, amberBg := cardAmberColors(p)
							ui.Row(c.Key("sb-lock-badge")).Padding(2, 7).Radius(999).Gap(4).AlignItems(ui.Center).
								Background(amberBg).Shrink(0).Children(func() {
								ui.Icon(c, bpgIcLock).Size(11, 11).TextColor(amberFg).Shrink(0)
								ui.Text(c, T("cards.locked", "Locked")).FontSize(11).FontWeight(500).TextColor(amberFg).NoWrap()
							})
						} else {
							ui.Row(c.Key("sb-lock-lbl")).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Icon(c, bpgIcLock).Size(12, 12).TextColor(p.MutedForeground).Shrink(0)
								ui.Text(c, T("cards.passcode", "Passcode")).FontSize(11.5).TextColor(p.MutedForeground).NoWrap()
							})
						}

						passDraft := st.passDraft(skey)
						ph := T("cards.passcodePlaceholder", "Enter passcode…")
						setLabel := T("cards.setPasscode", "Set")
						if locked {
							ph = T("cards.passcodeNewPlaceholder", "New passcode…")
							setLabel = T("cards.changePasscode", "Change")
						}
						passIn := ui.TextInputBase(c.Key("sb-pass-in"), passDraft).Password().
							Placeholder(ph).PlaceholderColor(p.MutedForeground.Alpha(0.6)).
							TextColor(p.Foreground).FontSize(11.5).Height(26).Padding(0, 8).Radius(6).
							Border(1, p.Input).Grow(1).Shrink(1).MinWidth(100).MaxWidth(210)
						if p.Dark {
							passIn.Background(p.Input.Alpha(0.3))
						} else {
							passIn.Background(p.Background)
						}
						if passIn.Focused() {
							passIn.BorderColor(p.Ring)
						}
						trimmedPass := strings.TrimSpace(*passDraft)
						if passIn.Submitted() && !busy && trimmedPass != "" {
							a.cardUpdatePasscode(skey, meta, trimmedPass)
						}
						if mgBtn(c.Key("sb-pass-set"), p, btnOpt{
							V: btnOutline, Sm: true, Label: setLabel, Disabled: busy || trimmedPass == "",
						}).Shrink(0).Clicked() && !busy && trimmedPass != "" {
							a.cardUpdatePasscode(skey, meta, trimmedPass)
						}
						if locked {
							if mgBtn(c.Key("sb-pass-rm"), p, btnOpt{
								V: btnDanger, Sm: true, Label: T("cards.removePasscode", "Remove"), Disabled: busy,
							}).Shrink(0).Clicked() && !busy {
								a.cardUpdatePasscode(skey, meta, "")
							}
						}
					})

					// Row 3: Expiry choices + Save HTML + Stop sharing
					ui.Row(c.Key("sb-r2")).Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
						ui.Row(c.Key("sb-exp")).Gap(4).AlignItems(ui.Center).Children(func() {
							ui.Text(c, cardExpiryLabel(share.ExpiresAt)).FontSize(11.5).TextColor(p.MutedForeground).NoWrap()
							for _, opt := range []struct {
								days  int
								label string
							}{
								{0, T("cards.ttlNever", "Never")},
								{7, "7d"},
								{30, "30d"},
							} {
								b := ui.ButtonBase(c.Key("ttl-"+strconv.Itoa(opt.days))).Padding(2, 7).Radius(5).
									Border(1, p.Border.Alpha(0.6)).Cursor(ui.CursorPointer)
								if b.Hovered() {
									b.Background(p.Accent.Alpha(0.7))
								}
								b.Children(func() {
									ui.Text(c, opt.label).FontSize(11).TextColor(p.MutedForeground).NoWrap()
								})
								if b.Clicked() && !busy {
									a.cardUpdateExpiry(skey, meta, opt.days)
								}
							}
						})
						ui.Row(c.Key("sb-act")).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							if bpCardMiniBtn(c.Key("sb-dl"), p, bpgIcDownload, T("cards.saveHtml", "Save HTML"), false).Clicked() {
								a.cardExportOffline(in, meta, p.Dark)
							}
							if bpCardMiniBtn(c.Key("sb-stop"), p, bpgIcTrash, T("cards.stopSharing", "Stop sharing"), true).Clicked() && !busy {
								a.cardStopShare(skey, share.Slug, meta)
							}
						})
					})
				}
			})
		}

		// ── The page itself, in the reply's own lane ────────────────
		ui.Column(c.Key("card-body")).FillWidth().Children(body)
	})
}

func bpCardMiniBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, destructive bool) ui.Element {
	v := btnOutline
	if destructive {
		v = btnDanger
	}
	return mgBtn(c, p, btnOpt{V: v, Sm: true, Icon: icon, Label: label}).Shrink(0)
}

func bpCardMiniBtnPrimary(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, disabled bool) ui.Element {
	return mgBtn(c, p, btnOpt{V: btnPrimary, Sm: true, Icon: icon, Label: label, Disabled: disabled}).Shrink(0)
}
