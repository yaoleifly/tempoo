package app

import (
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// FeishuSettings.tsx (飞书 / Lark, one component, brand-keyed) and
// WeixinSettings.tsx: the QR-connect bot cards, the bridge status card
// and their workspace bindings.

var chRed = ui.Hex("#b37c77") // bg-red-500 (oklch 0.637 0.237 25.331)

// chPoll is a refreshInterval / setInterval: due once its interval has
// passed since the last fetch, waking the frame loop for the next one.
type chPoll struct {
	at   time.Time
	busy bool
}

func (pl *chPoll) due(c *ui.Context, d time.Duration) bool {
	if pl.busy {
		return false
	}
	if !pl.at.IsZero() {
		if left := d - c.Now().Sub(pl.at); left > 0 {
			c.After(left)
			return false
		}
	}
	return true
}

// chQR decodes a data: URL (or bare base64 PNG) once.
type chQR struct {
	src string
	img ui.ImageSource
}

func (q *chQR) image(src string) ui.ImageSource {
	if src == q.src {
		return q.img
	}
	q.src, q.img = src, nil
	data := src
	if i := strings.Index(data, ","); strings.HasPrefix(data, "data:") && i >= 0 {
		data = data[i+1:]
	}
	if b, err := base64.StdEncoding.DecodeString(data); err == nil {
		if img, err := ui.DecodeImage(b); err == nil {
			q.img = img
		}
	}
	return q.img
}

func chShowInFolder(path string) {
	if path == "" || !mygo.App.IsReady() {
		return
	}
	mygo.Shell.ShowItemInFolder(path)
}

// chLocale is toLocaleString / toLocaleTimeString in en-US.
func chLocale(ms int64, timeOnly bool) string {
	t := time.UnixMilli(ms)
	if timeOnly {
		return fxSysTimeSec(t) // system locale (fx_sysdates.go)
	}
	return fxSysDateTime(t)
}

// chAgo is formatTimeAgo; weixin passes its i18n keys, Feishu its
// English literals.
func chAgo(ms int64, i18nKeys bool) string {
	sec := int(time.Since(time.UnixMilli(ms)).Seconds())
	if sec < 0 {
		sec = 0
	}
	m, h := sec/60, sec/3600
	d := h / 24
	if !i18nKeys {
		switch {
		case sec < 60:
			return fmt.Sprintf("%ds ago", sec)
		case m < 60:
			return fmt.Sprintf("%dm ago", m)
		case h < 24:
			return fmt.Sprintf("%dh %dm ago", h, m%60)
		}
		return fmt.Sprintf("%dd %dh ago", d, h%24)
	}
	T := i18n.T
	switch {
	case sec < 60:
		return T("settings.weixin.secondsAgo", "{{seconds}}s ago", "seconds", fmt.Sprint(sec))
	case m < 60:
		return T("settings.weixin.minutesAgo", "{{minutes}}m ago", "minutes", fmt.Sprint(m))
	case h < 24:
		return T("settings.weixin.hoursMinutesAgo", "{{hours}}h {{minutes}}m ago", "hours", fmt.Sprint(h), "minutes", fmt.Sprint(m%60))
	}
	return T("settings.weixin.daysHoursAgo", "{{days}}d {{hours}}h ago", "days", fmt.Sprint(d), "hours", fmt.Sprint(h%24))
}

// ---- 飞书 / Lark ----

type chFeishuState struct {
	conn          *api.CHFeishuConnect
	status        *api.CHBridgeStatus
	connecting    bool
	disconnecting bool
	connPoll      chPoll
	statusPoll    chPoll
	qr            chQR
}

func (st *chState) feishu(brand string) *chFeishuState {
	if st.fs == nil {
		st.fs = map[string]*chFeishuState{}
	}
	if st.fs[brand] == nil {
		st.fs[brand] = &chFeishuState{}
	}
	return st.fs[brand]
}

func (a *App) chFeishuFetchConn(fs *chFeishuState, brand string) {
	client := a.client
	if client == nil {
		return
	}
	fs.connPoll.busy = true
	go func() {
		r, err := client.CHFeishuState(a.ctx, brand)
		a.update(func() {
			fs.connPoll.busy, fs.connPoll.at = false, time.Now()
			if err == nil {
				fs.conn = r
			}
		})
	}()
}

func (a *App) chFeishuFetchStatus(fs *chFeishuState, brand string) {
	client := a.client
	if client == nil {
		return
	}
	fs.statusPoll.busy = true
	go func() {
		r, err := client.CHFeishuStatus(a.ctx, brand)
		a.update(func() {
			fs.statusPoll.busy, fs.statusPoll.at = false, time.Now()
			fs.status = r
			if err != nil {
				fs.status = nil
			}
		})
	}()
}

func (a *App) chFeishu(c *ui.Context, p *theme.Palette, st *chState, brand string) {
	s := &a.sw
	fs := st.feishu(brand)
	// Its own words in the UI language (Discord: humorce); the brand is a name.
	q := func(key, fallback string, args ...any) string {
		return i18n.T("settings.feishuQr."+key, fallback, args...)
	}
	brandName, region := q("brandFeishu", "Feishu"), q("brandFeishu", "Feishu")
	if brand == "lark" {
		brandName, region = "Lark", q("regionLark", "Lark (international)")
	}
	on := s.on(brand + ".enabled")
	phase := "idle"
	if fs.conn != nil && fs.conn.Phase != "" {
		phase = fs.conn.Phase
	}
	connected := phase == "connected"
	inFlight := phase == "installing" || phase == "pending_scan" || phase == "finalizing"
	if on && a.client != nil {
		d := 15 * time.Second
		if inFlight {
			d = 2 * time.Second
		}
		if fs.connPoll.due(c, d) {
			a.chFeishuFetchConn(fs, brand)
		}
		if connected && fs.statusPoll.due(c, 5*time.Second) {
			a.chFeishuFetchStatus(fs, brand)
		}
	}
	if !on || !connected {
		fs.status = nil
	}
	if !on {
		fs.connPoll.at = time.Time{}
	}
	scan := on && phase == "pending_scan" && fs.conn.QRDataURL != ""
	scanHint := q("pendingScan", "Open the {{brand}} app on your phone, scan the QR code and confirm", "brand", brandName)
	bot := chBot{mark: chBrandFeishu, name: chBotName(brandName), desc: chBotDesc(brandName), on: on}
	cancel := func() {
		if sButton(c.Key("cancel"), p, btnGhost, i18n.T("common.cancel", "Cancel"), false).Clicked() {
			a.chFeishuCancel(fs, brand)
		}
	}
	switch {
	case connected:
		bot.state = chConn{dot: g5Green500, text: q("connectedRegion", "Connected · {{region}}", "region", region)}
		if fs.status != nil && !fs.status.Running {
			bot.state = chConn{dot: chRed, text: i18n.T("settings.weixin.stopped", "Stopped")}
		}
		bot.extra = func() {
			if wsButton(c.Key("disconnect"), p, btnOutline, nil, sgTight, q("disconnect", "Disconnect"), swControlH, fs.disconnecting, fs.disconnecting).Clicked() && !fs.disconnecting {
				a.chFeishuDisconnect(fs, brand)
			}
		}
	case scan:
	case inFlight:
		words := map[string]string{
			"installing":   q("installing", "Preparing the {{brand}} CLI…", "brand", brandName),
			"pending_scan": scanHint,
			"finalizing":   q("finalizing", "Finishing the connection…"),
		}
		bot.state = chConn{dot: g5Amber500, text: words[phase]}
		bot.extra = cancel
	default:
		label := q("connect", "Scan to connect")
		if on {
			bot.desc = q("intro", "Scan one QR code to connect, with no app to create and no keys to fill in")
		}
		if phase == "error" {
			label = q("regenerate", "New QR code")
			bot.state.alert = fs.conn.Error
		}
		bot.extra = func() {
			if wsButton(c.Key("start"), p, btnPrimary, nil, sgTight, label, swControlH, fs.connecting, fs.connecting).Clicked() && !fs.connecting {
				a.chFeishuStart(fs, brand)
			}
		}
	}
	sGroup(c.Key("fs-bot"), p, "", func() {
		if chBotRow(c, p, bot) {
			chUpdate(s, brand, "enabled", !on)
		}
		if scan {
			if fs.conn.ScanPurpose == "user" {
				scanHint = q("scanAgain", "Scan once more") + q("scanAgainDetail", " to authorize {{brand}} Docs / Drive (step two)", "brand", brandName)
			}
			chScanBlock(c, p, fs.qr.image(fs.conn.QRDataURL), q("qrAlt", "{{brand}} QR code", "brand", brandName), scanHint,
				q("waitingForScan", "Waiting for the scan to be confirmed…"), cancel)
		}
		if on {
			a.chModelRow(c, p, st, brand)
			// A group @ answered in a topic of its own (Discord: closedai777).
			if thr := s.on(brand + ".replyInThread"); sSwitchRow(c.Key("topics"), p, q("replyInThread", "Reply in topics in groups"),
				q("replyInThreadDescription", "Each topic is a conversation of its own"), thr, false) {
				chUpdate(s, brand, "replyInThread", !thr)
			}
		}
		a.chShowInList(c, p)
	})
	if !on {
		return
	}
	chAccess(c, p, func() {
		// Only the listed users' direct messages and the listed groups are answered (Discord: closedai777).
		wl := s.on(brand + ".allowlistOnly")
		if sSwitchRow(c.Key("listed"), p, q("allowlistOnly", "Only answer the allowlist"),
			q("allowlistOnlyDescription", "Direct messages from allowlisted users, and allowlisted groups"), wl, false) {
			chUpdate(s, brand, "allowlistOnly", !wl)
		}
		if wl {
			a.chIDList(c, p, st, brand, "allowedUserIds", q("userAllowlist", "Direct message allowlist"), "", q("userIdPlaceholder", "Open ID, e.g. ou_xxxxx"), nil)
			a.chIDList(c, p, st, brand, "allowedChatIds", q("chatAllowlist", "Group allowlist"), "", q("chatIdPlaceholder", "Chat ID, e.g. oc_xxxxx"), nil)
		}
		// Groups where every message is answered, @ or not (Discord: immaculate_moose_46947).
		a.chIDList(c, p, st, brand, "noMentionChatIds", q("noMentionChats", "Groups answered without @"),
			q("noMentionChatsHint", "Every message there gets a reply; other groups still need an @"), q("chatIdPlaceholder", "Chat ID, e.g. oc_xxxxx"), nil)
	})
	a.chBindings(c.Key("fs-bind"), p, st, brand, i18n.T("settings.telegram.chatId", "Chat ID"), "oc_xxxxx")
	if connected && fs.status != nil {
		sAdvanced(c, p, "ch-"+brand, nil, func() {
			if id := chFeishuAppID(fs.conn.AppInfo); id != "" {
				sRow(c.Key("app"), p, q("appId", "App ID"), "", func() { sValue(c, p, id) })
			}
			if v := fs.conn.CLIVersion; v != "" {
				sRow(c.Key("cli"), p, "lark-cli", "", func() { sValue(c, p, v) })
			}
			chStatusRows(c, p, fs.status)
		})
	}
}

func (a *App) chFeishuStart(fs *chFeishuState, brand string) {
	client := a.client
	if client == nil {
		return
	}
	fs.connecting = true
	go func() {
		r, err := client.CHFeishuStart(a.ctx, brand)
		a.update(func() {
			fs.connecting = false
			if err == nil && r != nil {
				fs.conn = r
				fs.connPoll.at = time.Now()
			}
		})
	}()
}

// ---- WeChat ----

type chWeixinState struct {
	status     *api.CHBridgeStatus
	qrCode     *api.CHWeixinQR
	qrLoading  bool
	loggingOut bool
	statusPoll chPoll
	qrPoll     chPoll
	qr         chQR
}

func (a *App) chWeixinFetchStatus(wx *chWeixinState) {
	client := a.client
	if client == nil {
		return
	}
	wx.statusPoll.busy = true
	go func() {
		r, err := client.CHWeixinStatus(a.ctx)
		a.update(func() {
			wx.statusPoll.busy, wx.statusPoll.at = false, time.Now()
			wx.status = r
			if err != nil {
				wx.status = nil
			}
		})
	}()
}

func (a *App) chWeixinFetchQR(wx *chWeixinState, loading bool) {
	client := a.client
	if client == nil {
		return
	}
	if loading {
		wx.qrLoading = true
	}
	wx.qrPoll.busy = true
	go func() {
		r, err := client.CHWeixinQRCode(a.ctx)
		a.update(func() {
			wx.qrPoll.busy, wx.qrPoll.at = false, time.Now()
			if loading {
				wx.qrLoading = false
			}
			switch {
			case err == nil:
				wx.qrCode = r
				if r.LoggedIn {
					a.chWeixinFetchStatus(wx)
				}
			case loading:
				wx.qrCode = nil
			}
		})
	}()
}

func (a *App) chWeixin(c *ui.Context, p *theme.Palette, st *chState) {
	s := &a.sw
	T := func(key, fallback string) string { return i18n.T("settings.weixin."+key, fallback) }
	wx := &st.wx
	on := s.on("weixin.enabled")
	if on && a.client != nil {
		if wx.statusPoll.due(c, 5*time.Second) {
			a.chWeixinFetchStatus(wx)
		}
		if q := wx.qrCode; q != nil && !q.LoggedIn && !q.Expired && wx.qrPoll.due(c, 3*time.Second) {
			a.chWeixinFetchQR(wx, false)
		}
	}
	if !on {
		wx.status, wx.statusPoll.at = nil, time.Time{}
	}
	name := T("brand", "WeChat")
	bot := chBot{mark: chBrandWeChat, name: chBotName(name), desc: chBotDesc(name), on: on}
	show := func(label string) func() { // asks for a code to scan
		return func() {
			if wsButton(c.Key("qr-ask"), p, btnOutline, nil, sgTight, label, swControlH, wx.qrLoading, wx.qrLoading).Clicked() && !wx.qrLoading {
				a.chWeixinFetchQR(wx, true)
			}
		}
	}
	q := wx.qrCode
	loggedIn := (wx.status != nil && wx.status.LoggedIn) || (q != nil && q.LoggedIn)
	scan := on && !loggedIn && q != nil && q.QRCode != ""
	switch {
	case loggedIn:
		bot.state = chConn{dot: g5Green500, text: T("loggedIn", "Logged in")}
		if wx.status != nil && !wx.status.Running {
			bot.state = chConn{dot: chRed, text: T("stopped", "Stopped")}
		}
		bot.extra = func() {
			if wsButton(c.Key("logout"), p, btnOutline, nil, sgTight, T("logout", "Log out"), swControlH, wx.loggingOut, wx.loggingOut).Clicked() && !wx.loggingOut {
				a.chWeixinLogout(wx)
			}
		}
	case scan:
	case q != nil && q.Expired:
		bot.state = chConn{dot: g5Amber500, text: T("qrExpired", "QR code expired")}
		bot.extra = show(T("refresh", "Refresh"))
	case q != nil:
		bot.state = chConn{dot: g5Amber500, text: T("generatingQr", "Generating QR code…")}
		bot.extra = show(T("retry", "Retry"))
	default:
		if on {
			bot.desc = T("scanQrHint", "Scan a QR code with WeChat to log in")
		}
		bot.extra = show(T("showQrCode", "Show QR code"))
	}
	sGroup(c.Key("wx-bot"), p, "", func() {
		if chBotRow(c, p, bot) {
			chUpdate(s, "weixin", "enabled", !on)
		}
		if scan {
			src := q.QRCode
			if !strings.HasPrefix(src, "data:") {
				src = "data:image/png;base64," + src
			}
			chScanBlock(c, p, wx.qr.image(src), T("qrCodeAlt", "WeChat QR code"), T("scanQrHint", "Scan a QR code with WeChat to log in"),
				T("waitingForScan", "Waiting for scan…"), nil)
		}
		if on {
			a.chModelRow(c, p, st, "weixin")
		}
		a.chShowInList(c, p)
	})
	if !on {
		return
	}
	a.chBindings(c.Key("wx-bind"), p, st, "weixin", T("conversationId", "Conversation ID"), T("conversationIdPlaceholder", "e.g. wxid_xxxxx"))
	if wx.status != nil {
		sAdvanced(c, p, "ch-weixin", nil, func() { chStatusRows(c, p, wx.status) })
	}
}

func (a *App) chWeixinLogout(wx *chWeixinState) {
	client := a.client
	if client == nil {
		return
	}
	wx.loggingOut = true
	go func() {
		_ = client.CHWeixinLogout(a.ctx)
		a.update(func() {
			wx.loggingOut, wx.qrCode = false, nil
			a.chWeixinFetchStatus(wx)
		})
	}()
}

func (a *App) chFeishuCancel(fs *chFeishuState, brand string) {
	client := a.client
	if client == nil {
		return
	}
	go func() {
		_ = client.CHFeishuCancel(a.ctx, brand)
		a.update(func() { a.chFeishuFetchConn(fs, brand) })
	}()
}

func (a *App) chFeishuDisconnect(fs *chFeishuState, brand string) {
	client := a.client
	if client == nil {
		return
	}
	fs.disconnecting = true
	go func() {
		_ = client.CHFeishuDisconnect(a.ctx, brand)
		a.update(func() {
			fs.disconnecting, fs.status = false, nil
			a.chFeishuFetchConn(fs, brand)
		})
	}()
}

// chFeishuAppID is the app's id among what the CLI says of it, wherever that
// version of it puts it.
func chFeishuAppID(info map[string]any) string {
	for _, k := range []string{"appId", "app_id"} {
		if v, _ := info[k].(string); v != "" {
			return v
		}
	}
	app, _ := info["app"].(map[string]any)
	id, _ := app["app_id"].(string)
	return id
}
