package app

import (
	"fmt"
	"net/url"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Remote Access over the relay, laid out around pairing a phone: first
// the QR beside the two steps (install the app, scan) and the paired
// phones (or, while it is off, the sign-in and Enable); then the
// connection (state, Disable, the account, E2E encryption); then the
// folded remote-handoff card (hoSettingsBlock, handoff_settings.go); and
// under Advanced the device name, a self-hosted relay and the pairing link
// with Copy/Regenerate. Status is polled every 3s.

func init() {
	settingsPages["mobileRelay"] = (*App).settingsMobileRelay
}

const (
	mobileRelayDefaultURL = "https://relay.alma.now"
	mobileRelayGuideURL   = "https://github.com/yetone/alma-relay"
	mobileRelayGuideURLZH = "https://github.com/yetone/alma-relay/blob/main/README.zh-CN.md"
	mobileRelayConnectURL = "https://community.alma.now/connect-desktop"
)

// mobileRelayGuideURLForLocale points Chinese UI users to the Chinese guide
// and everyone else to the English repository README.
func mobileRelayGuideURLForLocale() string {
	if strings.HasPrefix(i18n.Language(), "zh") {
		return mobileRelayGuideURLZH
	}
	return mobileRelayGuideURL
}

// mobileRelaySetupWithAlma starts a fresh no-project Alma chat asking Alma to
// help deploy and configure a self-hosted Relay server using the bundled
// relay-setup skill. When the server and a chat model are ready it submits
// immediately (one-click); otherwise it stages the prompt in the composer so
// the user can pick a model or connect and press Send.
func (a *App) mobileRelaySetupWithAlma() {
	prompt := i18n.T("settings.mobileRelay.setupWithAlmaPrompt",
		"Use the relay-setup skill to help me deploy and configure my own Alma Relay server.")
	root := a.rcRoot()
	if root.rc.sel != "" {
		root.rcSelect("")
	}
	if root.draft == nil {
		root.draft = map[string]string{}
	}
	root.cmpInit()
	root.ux17NewChatNoProject()
	// Attach the bundled relay-setup skill explicitly when loaded so users
	// who turned off Auto skills still get the authoritative deployment guide.
	for _, sk := range root.cmp.skillList {
		if sk.Enabled && strings.EqualFold(sk.Name, "relay-setup") {
			cur := root.cmpSkills("")
			sel := cmpSel{ids: []string{sk.ID}}
			if !cur.auto {
				sel.ids = append([]string{}, cur.ids...)
				if !cmpHasID(sel.ids, sk.ID) {
					sel.ids = append(sel.ids, sk.ID)
				}
			}
			root.cmp.skills[""] = &sel
			break
		}
	}
	a.closeSettings()
	if root != a {
		root.closeSettings()
	}
	root.menusShowWindow()
	if root.client != nil && root.socket != nil && root.pickModel() != "" && root.cmpSubmit("", prompt) {
		return
	}
	k := ""
	root.draft[k] = prompt
	root.cmp.caret, root.cmp.caretKey, root.cmp.refFocus = len([]rune(prompt)), k, &k
}

var (
	mobileRelayUnauthorizedRE = lazyre.New(`(?i)token|sign in|account`)
	mobileRelayRelayRE        = lazyre.New(`^https?://[^\s/]+`)
)

type mobileRelayState struct {
	poll   g5Poller
	status *api.MobileRelayStatus
	asked  bool // the server answered, or could not

	tokenInput, customRelayInput string
	customKeyInput               string // a self-hosted relay's registration key
	showManualToken              bool
	showCustomRelay              bool
	busy                         bool
	err                          string
	copied, copyGen              int

	pairOpen bool // the code is shown again, to pair one more phone
	qrLink   string
	qrImg    ui.ImageSource
	// errHo: err came from the handoff rows, which show it.
	errHo bool
	// appQR is "ios" or "android" while the QR shows that app's download.
	appQR, appQRLink string
	appQRImg         ui.ImageSource
	// mr_probe.go: Check connection.
	probing  bool
	probe    *api.MobileRelayProbe
	probeErr string
}

func mobileRelayStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// mobileRelayHost is relayHost(): the URL's host, or the URL as typed.
func mobileRelayHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	return u.Host
}

// mobileRelayLastSeen is formatLastSeen: Intl.RelativeTimeFormat with
// numeric "auto" for en, zh, ja and ko.
func mobileRelayLastSeen(at int64, justNow string) string {
	ms := time.Now().UnixMilli() - at
	if ms < 60_000 {
		return justNow
	}
	lang := i18n.Language()
	n, unit := int((float64(ms)/60_000)+0.5), "minute"
	if n >= 60 {
		n, unit = int(float64(n)/60+0.5), "hour"
		if n >= 24 {
			n, unit = int(float64(n)/24+0.5), "day"
		}
	}
	switch {
	case strings.HasPrefix(lang, "zh"):
		if unit == "day" && n == 1 {
			return "昨天"
		}
		if unit == "day" && n == 2 {
			return "前天"
		}
		if i18n.Traditional(i18n.Tag()) {
			return fmt.Sprintf("%d %s前", n, map[string]string{"minute": "分鐘", "hour": "小時", "day": "天"}[unit])
		}
		return fmt.Sprintf("%d%s前", n, map[string]string{"minute": "分钟", "hour": "小时", "day": "天"}[unit])
	case strings.HasPrefix(lang, "ja"):
		if unit == "day" && n == 1 {
			return "昨日"
		}
		if unit == "day" && n == 2 {
			return "一昨日"
		}
		return fmt.Sprintf("%d %s前", n, map[string]string{"minute": "分", "hour": "時間", "day": "日"}[unit])
	case strings.HasPrefix(lang, "ko"):
		if unit == "day" && n == 1 {
			return "어제"
		}
		if unit == "day" && n == 2 {
			return "그저께"
		}
		return fmt.Sprintf("%d%s 전", n, map[string]string{"minute": "분", "hour": "시간", "day": "일"}[unit])
	}
	if unit == "day" && n == 1 {
		return "yesterday"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s ago", n, unit)
}

// mobileRelayPost is post(path, body): busy while it runs, its error
// shown, and the status refetched after a success.
func (a *App) mobileRelayPost(st *mobileRelayState, action string, body any, then func(ok bool)) {
	if a.client == nil || st.busy {
		return
	}
	st.busy, st.err, st.errHo = true, "", false
	client := a.client
	go func() {
		err := client.MobileRelayPost(a.ctx, action, body)
		var r *api.MobileRelayStatus
		if err == nil {
			r, _ = client.MobileRelayStatus(a.ctx)
		}
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = d6ErrText(err)
			} else if r != nil {
				st.status = r
			}
			if then != nil {
				then(err == nil)
			}
		})
	}()
}

// settingsMobileRelay is Settings → Remote access: the switch that lets
// phones in, the phones and the code that pairs one, the connection, the
// other computers this one opens, and what is rarely changed under Advanced.
func (a *App) settingsMobileRelay(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[mobileRelayState](s, "mobileRelay")
	T := i18n.T
	client := a.client
	st.poll.poll(a, 3*time.Second, func() func() {
		r, err := client.MobileRelayStatus(a.ctx)
		if err != nil {
			return func() { st.asked = true }
		}
		return func() { st.status, st.asked = r, true }
	})
	status := st.status
	if status == nil {
		status = &api.MobileRelayStatus{}
	}
	v := mobileRelayView{status: status, relayURL: strings.TrimRight(status.ServerURL, "/")}
	if v.relayURL == "" {
		v.relayURL = mobileRelayDefaultURL
	}
	v.custom = v.relayURL != mobileRelayDefaultURL
	v.lastErr = mobileRelayStr(status.LastError)
	v.refused = status.State == "error" && mobileRelayUnauthorizedRE.MatchString(v.lastErr)
	if in := status.SignIn; in != nil {
		v.expiring = in.State == "expiring" && in.NeedsSignIn
		if v.refused && in.State == "renewing" { // the server is at it: nothing to do here
			v.refused, status.State, v.lastErr = false, "connecting", ""
		}
	}

	link := mobileRelayStr(status.PairingLink)
	if !status.Enabled || link == "" {
		st.qrLink, st.qrImg = "", nil
	} else if st.qrLink != link {
		st.qrLink, st.qrImg = link, mobileRelayQRImage(link)
	}

	sgStack(c, func() {
		if st.status == nil && !st.asked && client != nil {
			sGroup(c, p, "", func() { sLoadingRow(c, p) }) // not a page that says "off" for a moment
			return
		}
		sGroup(c.Key("mr-main"), p, "", func() {
			a.mobileRelaySwitchRow(c, p, st, v)
			if !status.Enabled || v.refused { // what is missing, next to the switch it holds up
				a.mobileRelayAccountRow(c, p, st, v)
			}
			if !status.Enabled && !v.custom {
				a.mobileRelaySelfHostRow(c, p)
			}
		})

		if st.qrImg != nil {
			a.mobileRelayPhonesGroup(c, p, st, status)
		}

		if status.Enabled {
			sGroup(c.Key("mr-relay"), p, T("settings.mobileRelay.connection", "Connection"), func() {
				if !v.refused {
					a.mobileRelayAccountRow(c, p, st, v)
				}
				on := status.E2EEncryption == nil || *status.E2EEncryption
				if sSwitchRow(c.Key("mr-e2e"), p, T("settings.mobileRelay.e2eTitle", "End-to-end encryption"),
					T("settings.mobileRelay.e2eDescription", "The relay only sees ciphertext. Changing this pairs your phones again."), on, st.busy) {
					a.mobileRelayPost(st, "e2e", map[string]any{"enabled": !on}, nil)
				}
				a.ws1UnlockRow(c, p) // ws1_unlock_windows.go: the lock screen from the phone
				if !v.custom {
					a.mobileRelaySelfHostRow(c, p)
				}
			})
		}

		a.hoSettingsBlock(c, p, st) // handoff_settings.go

		sAdvanced(c, p, "mobileRelay", nil, func() {
			a.n1DeviceNameField(c, p, status.AutoDeviceName) // n1: 62685f9c
			a.screenRelockRow(c, p)                          // screen_relock_setting.go
			a.keepAwakeForPhonesRow(c, p)                    // ux22_awake.go
			a.mrTailnetAddrField(c, p)                       // mr_tailnet_addr.go
			a.mobileRelayServerRows(c, p, st, v)
			if status.Enabled && link != "" {
				code := mobileRelayStr(status.ConnectURL)
				if code == "" {
					code = link
				}
				a.mobileRelayLinkRow(c, p, st, code)
			}
		})
	})
}

// mobileRelayQRImage is link's QR as an image, nil when it doesn't encode.
func mobileRelayQRImage(link string) ui.ImageSource {
	q := mobileRelayQREncode(link)
	if q == nil {
		return nil
	}
	img, err := ui.DecodeImage(mobileRelayQRPNG(q, 480, 2))
	if err != nil {
		return nil
	}
	return img
}

// mobileRelayPairPanel is the QR beside the two steps: install the app,
// then scan. Picking iPhone or Android turns the QR into that app's
// download link until the pick is cleared.
func (a *App) mobileRelayPairPanel(c *ui.Context, p *theme.Palette, st *mobileRelayState, e2e bool) {
	T := i18n.T
	img := st.qrImg
	if st.appQR != "" {
		u := mobileAppURL(st.appQR) // mobile_app.go
		if st.appQRLink != u {
			st.appQRLink, st.appQRImg = u, mobileRelayQRImage(u)
		}
		if st.appQRImg != nil {
			img = st.appQRImg
		}
	}
	step := func(n int, title string, body func()) {
		ui.Row(c).Gap(sgListItemPad).AlignItems(ui.Start).Children(func() {
			ui.Box(c).Size(20, 20).Radius(10).Background(p.Muted).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, fmt.Sprint(n)).FontSize(textXs).FontWeight(500).LineHeight(1).TextColor(p.MutedForeground)
			})
			ui.Column(c).Gap(sgFieldY).Grow(1).Shrink(1).MinWidth(0).Margin(sgStepTitleY, 0, 0, 0).Children(func() {
				ui.Text(c, title).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Start)
				body()
			})
		})
	}
	ui.Row(c).Gap(sgStep24).AlignItems(ui.Center).Padding(sgStep2, 0).Children(func() {
		mobileQRBox(ui.Box(c.Key("mr-qr")), p).Padding(sgFieldY).Shrink(0).Children(func() {
			ui.Image(c, img).Size(169, 169).Fit(ui.Contain)
		})
		ui.Column(c).Gap(sgCardGap).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			step(1, T("settings.mobileRelay.stepInstall", "Install Alma on your phone"), func() {
				ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Wrap().Children(func() {
					for _, o := range []struct{ id, label string }{{"ios", "iPhone"}, {"android", "Android"}} {
						v := btnOutlineSm
						if st.appQR == o.id {
							v = btnPrimary
						}
						if mgBtn(c.Key("mr-app-"+o.id), p, btnOpt{V: v, Sm: true, Label: o.label}).Clicked() {
							if st.appQR == o.id {
								st.appQR = ""
							} else {
								st.appQR = o.id
							}
						}
					}
				})
			})
			title, hint := T("settings.mobileRelay.stepScan", "Scan the code with your phone's camera"), ""
			switch {
			case st.appQR == "ios":
				title = T("settings.mobileRelay.appQrIOS", "Scan to install Alma for iPhone")
			case st.appQR == "android":
				title = T("settings.mobileRelay.appQrAndroid", "Scan to download Alma for Android")
			case e2e:
				hint = T("settings.mobileRelay.stepScanHintE2E", "The code carries the key. Show it only to your own phone.")
			default:
				hint = T("settings.mobileRelay.stepScanHint", "Alma opens and connects to this computer.")
			}
			step(2, title, func() {
				if hint != "" {
					sDesc(c, p, hint, 0).TextAlign(ui.Start)
					return
				}
				if mgBtn(c.Key("mr-app-back"), p, btnOpt{V: btnOutlineSm, Label: T("settings.mobileRelay.showPairingCode", "Show the pairing code")}).AlignSelf(ui.Start).Clicked() {
					st.appQR = ""
				}
			})
		})
	})
}

func mobileRelayI64(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

// mobileRelayThisMacT is the text that says "this Mac" on macOS and "this
// computer" elsewhere.
func mobileRelayThisMacT(macKey, macFallback, key, fallback string) string {
	if runtime.GOOS == "darwin" {
		return i18n.T(macKey, macFallback)
	}
	return i18n.T(key, fallback)
}

// mobileRelayView is what the page's rows read off the relay's status.
type mobileRelayView struct {
	status   *api.MobileRelayStatus
	relayURL string // in use, without a trailing slash
	custom   bool   // it is not Alma's
	lastErr  string
	refused  bool // the relay turned the account token or key down
	expiring bool // the sign-in ends soon, and it takes the user to go on
}

// mobileRelaySwitchRow lets phones in, and says how the connection is doing.
func (a *App) mobileRelaySwitchRow(c *ui.Context, p *theme.Palette, st *mobileRelayState, v mobileRelayView) {
	T := i18n.T
	on := v.status.Enabled
	title := T("settings.mobileRelay.switchTitle", "Use Alma from your phone")
	spec := sRowSpec{title: title, desc: T("settings.mobileRelay.description", "Connects through a relay, so there are no ports to open.")}
	if on {
		dot, label := p.MutedForeground.Alpha(0.4), T("settings.mobileRelay.state.stopped", "Off")
		switch v.status.State {
		case "connecting":
			dot, label = p.MutedForeground, T("settings.mobileRelay.state.connecting", "Connecting…")
		case "connected":
			dot, label = g5Green500, T("settings.mobileRelay.state.connected", "Connected")
		case "error":
			dot, label = p.Destructive, T("settings.mobileRelay.state.error", "Error")
		case "replaced":
			dot, label = g5Amber500, T("settings.mobileRelay.state.replaced", "Taken over")
		}
		spec.mark = func() { g5Dot(c, dot) }
		spec.desc = label + " · " + mobileRelayHost(v.relayURL)
	}
	switch {
	case st.err != "" && !st.errHo:
		spec.alert = st.err
	case on && v.status.State == "error" && !v.refused:
		spec.alert = v.lastErr
	}
	tok := strings.TrimSpace(st.tokenInput)
	can := on || v.custom || v.status.HasToken || tok != ""
	spec.control = func() {
		if !w7DisabledSwitch(c.Key("mr-enable"), p, title, on, st.busy || !can) { // w7_misc.go
			return
		}
		if on {
			a.mobileRelayPost(st, "disable", nil, nil)
			return
		}
		body := map[string]any{"serverUrl": v.relayURL}
		if tok != "" {
			body["relayToken"] = tok
		}
		a.mobileRelayPost(st, "enable", body, nil)
	}
	sRowOf(c.Key("mr-switch"), p, spec)
	if on && v.status.State == "replaced" {
		sRowOf(c.Key("mr-replaced"), p, sRowSpec{
			title: T("settings.mobileRelay.replacedTitle", "Another computer took over"),
			desc: T("settings.mobileRelay.replaced",
				"It uses the same pairing and serves your phone now. If this computer was set up from its backup, regenerate the pairing link under Advanced."),
			control: func() {
				if sButton(c.Key("mr-reconnect"), p, btnOutlineSm, mobileRelayThisMacT("settings.mobileRelay.reconnect", "Use this Mac",
					"settings.mobileRelay.reconnectComputer", "Use this computer"), st.busy).Clicked() {
					a.mobileRelayPost(st, "reconnect", nil, nil)
				}
			},
		})
	}
}

// mobileRelayAccountRow is what the relay in use asks for: Alma's an
// account, a self-hosted one its key, once it has refused.
func (a *App) mobileRelayAccountRow(c *ui.Context, p *theme.Palette, st *mobileRelayState, v mobileRelayView) {
	T := i18n.T
	if v.custom {
		if v.refused {
			a.mobileRelayKeyRow(c.Key("mr-refused-key"), p, st, v)
		}
		return
	}
	in := v.status.HasToken && !v.refused && !v.expiring
	spec := sRowSpec{title: T("settings.mobileRelay.account", "Alma account")}
	switch e := mobileRelayStr(v.status.AccountEmail); {
	case e != "" && v.status.HasToken:
		spec.desc = e
	case v.status.HasToken:
		spec.desc = T("settings.mobileRelay.signedIn", "Signed in")
	default:
		spec.desc = T("settings.mobileRelay.accountHint", "Sign in once to use Alma's free relay.")
	}
	if v.refused {
		spec.alert = T("settings.mobileRelay.tokenRequired", "The relay needs a valid account token. Sign in to reconnect.")
		if strings.Contains(strings.ToLower(v.lastErr), "expired") {
			spec.alert = v.lastErr // says which sign-in ran out
		}
	} else if v.expiring {
		spec.alert, _ = relaySignInWords(*v.status.SignIn)
	}
	spec.control = func() {
		if in {
			if sButton(c.Key("mr-signout"), p, btnOutlineSm, T("settings.mobileRelay.signOut", "Sign out"), st.busy).Clicked() {
				a.mobileRelayPost(st, "token", map[string]any{"relayToken": ""}, func(ok bool) {
					if ok {
						st.tokenInput, st.showManualToken = "", false
					}
				})
			}
			return
		}
		if sButton(c.Key("mr-manual-toggle"), p, btnGhost, T("settings.mobileRelay.manualToken", "Paste a token"), false).Clicked() {
			st.showManualToken = !st.showManualToken
		}
		label := T("settings.mobileRelay.signInGoogle", "Sign in with Google")
		if v.status.HasToken {
			label = T("settings.mobileRelay.reSignIn", "Sign in again")
		}
		if sButton(c.Key("mr-signin"), p, btnPrimary, label, st.busy).Clicked() {
			a.mobileRelaySignIn(st)
		}
	}
	if st.showManualToken && !in {
		spec.below = func() {
			ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
				ph := T("settings.mobileRelay.tokenPlaceholder", "Relay token")
				if v.status.HasToken {
					ph = "••••••••••••••••"
				}
				tok := strings.TrimSpace(st.tokenInput)
				f := g5Input(c.Key("mr-token"), p, &st.tokenInput, ph).Grow(1).Password().Disabled(st.busy)
				if (sButton(c.Key("mr-save-token"), p, btnOutline, T("settings.mobileRelay.saveToken", "Save"), st.busy || tok == "").Clicked() || f.Submitted()) &&
					tok != "" && !st.busy {
					a.mobileRelayPost(st, "token", map[string]any{"relayToken": tok}, func(bool) { st.tokenInput = "" })
				}
			})
			if sLink(c.Key("mr-get-token"), p, T("settings.mobileRelay.getToken", "Get a token from your Alma account")).Clicked() {
				openExternal(mobileRelayConnectURL)
			}
		}
	}
	sRowOf(c.Key("mr-account"), p, spec)
}

// mobileRelaySignIn opens the account's sign-in page in the browser.
func (a *App) mobileRelaySignIn(st *mobileRelayState) {
	client := a.client
	if st.busy || client == nil {
		return
	}
	st.busy, st.err, st.errHo = true, "", false
	go func() {
		u, err := client.MobileRelayConnectAccount(a.ctx)
		if err == nil {
			openExternal(u)
		}
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = d6ErrText(err)
			}
		})
	}()
}

// mobileRelaySelfHostRow is how to run a relay of one's own, and Alma doing
// it for you.
func (a *App) mobileRelaySelfHostRow(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	spec := sRowSpec{
		title: T("settings.mobileRelay.selfHostedTitle", "Self-hosted relay"),
		desc:  T("settings.mobileRelay.selfHostedCardDesc", "Lower latency and full control."),
		link:  mobileRelayGuideURLForLocale(),
	}
	if a.hdsAlmaOn() {
		spec.control = func() {
			if sButton(c.Key("mr-setup-alma"), p, btnOutlineSm, T("settings.mobileRelay.setupWithAlma", "Set up with Alma"), false).Clicked() {
				a.mobileRelaySetupWithAlma()
			}
		}
	}
	sRowOf(c.Key("mr-selfhost"), p, spec)
}

// mobileRelayPhonesGroup is the paired phones and the code that pairs one.
// Once a phone is paired the code stays away until it is asked for: it is
// the key to this computer.
func (a *App) mobileRelayPhonesGroup(c *ui.Context, p *theme.Palette, st *mobileRelayState, status *api.MobileRelayStatus) {
	T := i18n.T
	ph := status.Phones
	paired := ph != nil && (ph.ConnectedNow || ph.LastSeenAt != nil || len(ph.Devices) > 0)
	title := T("settings.mobileRelay.pairTitle", "Pair your phone")
	if paired {
		title = T("settings.mobileRelay.phones.title", "Phones")
	}
	sGroupActs(c.Key("mr-pair"), p, title, "", func() {
		if !paired {
			return
		}
		icon, label := artXIPlus, T("settings.mobileRelay.phones.pair", "Pair a phone")
		if st.pairOpen {
			icon, label = nil, T("settings.mobileRelay.phones.hideCode", "Hide code")
		}
		if sActText(c.Key("mr-pair-open"), p, btnGhost, icon, label, false) {
			st.pairOpen, st.appQR = !st.pairOpen, ""
		}
	}, func() {
		if !paired || st.pairOpen {
			sBlock(c.Key("mr-pair-panel"), p, func() {
				a.mobileRelayPairPanel(c, p, st, status.E2EEncryption != nil && *status.E2EEncryption)
			})
		}
		refresh := a.n1MRRefresh(st)
		if paired {
			a.n1PairedPhones(c, p, ph, refresh) // n1: a1b65834
		}
		a.y1LanFirewallHint(c, p, status.LanFirewall, refresh) // y1_firewall.go: + Windows
	})
}

// mobileRelayServerRows are the relay in use, Alma's or one's own, and how
// each hop to it answers.
func (a *App) mobileRelayServerRows(c *ui.Context, p *theme.Palette, st *mobileRelayState, v mobileRelayView) {
	T := i18n.T
	typed := strings.TrimRight(strings.TrimSpace(st.customRelayInput), "/")
	valid := mobileRelayRelayRE.MatchString(typed) && typed != v.relayURL
	use := func() {
		if !valid {
			return
		}
		body := map[string]any{"serverUrl": typed}
		if key := strings.TrimSpace(st.customKeyInput); key != "" {
			body["relayToken"] = key
		}
		a.mobileRelayPost(st, "enable", body, func(ok bool) {
			if ok {
				st.customRelayInput, st.customKeyInput, st.showCustomRelay = "", "", false
			}
		})
	}
	const alma, self = "alma", "self"
	which := alma
	if v.custom || st.showCustomRelay {
		which = self
	}
	sRowOf(c.Key("mr-server"), p, sRowSpec{title: T("settings.mobileRelay.probe.relay", "Relay server"), control: func() {
		to, ok := sSegmented(c, p, "mr-server", which, []selOpt{
			{alma, "Alma"}, {self, T("settings.mobileRelay.selfHosted", "Self-hosted")},
		})
		if !ok || to == which || st.busy {
			return
		}
		st.showCustomRelay = to == self
		if to == alma && v.custom {
			a.mobileRelayPost(st, "enable", map[string]any{"serverUrl": mobileRelayDefaultURL}, nil)
		}
	}})
	if which == self {
		address := T("settings.mobileRelay.relayAddress", "Relay address")
		sRowOf(c.Key("mr-address"), p, sRowSpec{
			title: address,
			desc:  T("settings.mobileRelay.selfHostedHint", "Pair your phones again after switching."),
			link:  mobileRelayGuideURLForLocale(),
			control: func() {
				ph := "https://relay.example.com"
				if v.custom {
					ph = v.relayURL
				}
				in := g5Input(c.Key("mr-custom-url"), p, &st.customRelayInput, ph).Width(sTextW).Label(address).OnTextKey(e2ImeEnter) // e2_ime.go
				if in.Submitted() {
					use()
				}
				if sButton(c.Key("mr-use-relay"), p, btnPrimary, T("settings.mobileRelay.useThisRelay", "Use this relay"), st.busy || !valid).Clicked() {
					use()
				}
			},
		})
		// The registration key a relay may ask for (Discord: _hyvex_a). With
		// a new address, Use this relay takes the key along; on the relay
		// already in use it is saved alone.
		if v.custom && typed == "" {
			a.mobileRelayKeyRow(c.Key("mr-key"), p, st, v)
		} else {
			key := T("settings.mobileRelay.registrationKey", "Registration key")
			sRowOf(c.Key("mr-new-key-row"), p, sRowSpec{title: key, control: func() {
				in := g5Input(c.Key("mr-new-key"), p, &st.customKeyInput, T("settings.mobileRelay.optional", "Optional")).Width(sTextW).Label(key).Password().Disabled(st.busy)
				if in.Submitted() {
					use()
				}
			}})
		}
	}
	if !v.status.Enabled {
		return
	}
	check := sRowSpec{title: T("settings.mobileRelay.relayConnection", "Relay connection"), control: func() {
		icon, label := (*ui.SVG)(nil), T("settings.mobileRelay.probe.check", "Check connection")
		if st.probing {
			icon, label = siMobileRelayLoaderCircle, T("settings.mobileRelay.probe.checking", "Checking…")
		}
		if sButtonIcon(c.Key("mr-probe-run"), p, btnOutlineSm, icon, st.probing, label, st.probing).Clicked() {
			a.mobileRelayRunProbe(st)
		}
	}}
	if st.probe != nil || st.probeErr != "" {
		check.below = func() { a.mobileRelayProbeBlock(c, p, st, v.custom) } // mr_probe.go
	}
	sRowOf(c.Key("mr-check"), p, check)
}

// mobileRelayKeyRow sets or removes the key of the self-hosted relay in use.
func (a *App) mobileRelayKeyRow(c *ui.Context, p *theme.Palette, st *mobileRelayState, v mobileRelayView) {
	T := i18n.T
	title := T("settings.mobileRelay.registrationKey", "Registration key")
	spec := sRowSpec{title: title}
	if v.refused {
		spec.alert = T("settings.mobileRelay.keyRequired", "The relay asks for a valid key.")
	}
	spec.control = func() {
		ph := T("settings.mobileRelay.optional", "Optional")
		if v.status.HasToken {
			ph = "••••••••••••••••"
		}
		in := g5Input(c.Key("mr-custom-key"), p, &st.customKeyInput, ph).Width(sTextW).Label(title).Password().Disabled(st.busy)
		key := strings.TrimSpace(st.customKeyInput)
		save := in.Submitted()
		if v.status.HasToken && key == "" {
			if sButton(c.Key("mr-custom-key-remove"), p, btnOutlineSm, T("settings.mobileRelay.removeKey", "Remove"), st.busy).Clicked() {
				a.mobileRelayPost(st, "token", map[string]any{"relayToken": ""}, nil)
			}
		} else if sButton(c.Key("mr-custom-key-save"), p, btnOutlineSm, T("settings.mobileRelay.saveToken", "Save"), st.busy || key == "").Clicked() {
			save = true
		}
		if save && key != "" && !st.busy {
			a.mobileRelayPost(st, "token", map[string]any{"relayToken": key}, func(ok bool) {
				if ok {
					st.customKeyInput = ""
				}
			})
		}
	}
	sRowOf(c, p, spec)
}

// mobileRelayLinkRow copies the link that pairs a device without a camera,
// or makes a new one, which cuts off every phone paired with the old. The
// link itself is not shown: it is the key to this computer.
func (a *App) mobileRelayLinkRow(c *ui.Context, p *theme.Palette, st *mobileRelayState, code string) {
	T := i18n.T
	sRowOf(c.Key("mr-link"), p, sRowSpec{
		title: T("settings.mobileRelay.pairingLink", "Pairing link"),
		desc:  T("settings.mobileRelay.secretHint", "Anyone with this link can use this Alma."),
		control: func() {
			if sButton(c.Key("mr-regen"), p, btnGhost, T("settings.mobileRelay.regenerate", "Regenerate"), st.busy).Clicked() && !st.busy {
				a.g5Confirm(T("settings.mobileRelay.regenerateConfirm", "Regenerate the pairing link? Paired phones lose access until you pair them again."), func() {
					a.mobileRelayPost(st, "regenerate", nil, nil)
				})
			}
			icon, label := siMobileRelayCopy, T("common.copy", "Copy")
			if st.copied != 0 {
				icon, label = siMobileRelayCheck, T("common.copied", "Copied")
			}
			if sButtonIcon(c.Key("mr-copy"), p, btnOutlineSm, icon, false, label, false).Clicked() {
				c.WriteClipboard(code)
				st.copyGen++
				gen := st.copyGen
				st.copied = gen
				time.AfterFunc(2*time.Second, func() {
					a.update(func() {
						if st.copied == gen {
							st.copied = 0
						}
					})
				})
			}
		},
	})
}
