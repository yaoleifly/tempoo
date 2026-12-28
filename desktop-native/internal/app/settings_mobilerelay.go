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

	tokenInput, customRelayInput string
	customKeyInput               string // a self-hosted relay's registration key
	showManualToken              bool
	showCustomRelay              bool
	busy                         bool
	err                          string
	copied, copyGen              int

	qrLink string
	qrImg  ui.ImageSource
	// errHo: err came from the handoff card, which shows it.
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
				st.err = err.Error()
			} else if r != nil {
				st.status = r
			}
			if then != nil {
				then(err == nil)
			}
		})
	}()
}

func (a *App) settingsMobileRelay(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[mobileRelayState](s, "mobileRelay")
	T := i18n.T
	client := a.client
	st.poll.poll(a, 3*time.Second, func() func() {
		r, err := client.MobileRelayStatus(a.ctx)
		if err != nil {
			return nil
		}
		return func() { st.status = r }
	})
	status := st.status
	if status == nil {
		status = &api.MobileRelayStatus{}
	}
	state := status.State
	if state == "" {
		state = "stopped"
	}
	lastErr := mobileRelayStr(status.LastError)
	looksUnauthorized := state == "error" && mobileRelayUnauthorizedRE.MatchString(lastErr)
	relayURL := strings.TrimRight(status.ServerURL, "/")
	if relayURL == "" {
		relayURL = mobileRelayDefaultURL
	}
	usingCustom := relayURL != mobileRelayDefaultURL
	customURL := strings.TrimRight(strings.TrimSpace(st.customRelayInput), "/")
	customValid := mobileRelayRelayRE.MatchString(customURL) && customURL != relayURL

	xs := func(s string, fg ui.Color) ui.Element {
		return ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
	}
	medium := func(s string) ui.Element {
		return ui.Text(c, s).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
	}
	// busyIcon is {busy ? <Loader2 animate-spin/> : <icon/>}.
	busyIcon := func(icon *ui.SVG) (*ui.SVG, bool) {
		if st.busy {
			return siMobileRelayLoaderCircle, true
		}
		return icon, false
	}
	useCustom := func() {
		if !customValid {
			return
		}
		body := map[string]any{"serverUrl": customURL}
		if key := strings.TrimSpace(st.customKeyInput); key != "" {
			body["relayToken"] = key
		}
		a.mobileRelayPost(st, "enable", body, func(ok bool) {
			if ok {
				st.customRelayInput, st.customKeyInput, st.showCustomRelay = "", "", false
			}
		})
	}

	// The pieces, placed below.
	errLine := func(fromHandoff bool) {
		if st.err != "" && st.errHo == fromHandoff {
			xs(st.err, p.Destructive).Selectable()
		}
	}
	// accountBox: the Alma account the relay requires.
	accountBox := func() {
		signOut := func() {
			if st.busy || client == nil {
				return
			}
			a.mobileRelayPost(st, "token", map[string]any{"relayToken": ""}, func(ok bool) {
				if ok {
					st.tokenInput, st.showManualToken = "", false
				}
			})
		}
		if status.HasToken && !st.showManualToken && !looksUnauthorized {
			// Signed in: one quiet line.
			ui.Row(c.Key("mr-account")).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, siMobileRelayKeyRound).Size(15, 15).TextColor(p.MutedForeground).Shrink(0)
				label := T("settings.mobileRelay.tokenSaved", "Saved")
				if e := mobileRelayStr(status.AccountEmail); e != "" {
					label = T("settings.mobileRelay.signedInAs", "Signed in as {{email}}", "email", e)
				}
				xs(label, p.MutedForeground).MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
				ui.Row(c).Gap(sgStackY).AlignItems(ui.Center).Shrink(0).Children(func() {
					if g5TextLink(c.Key("mr-signin"), p, T("settings.mobileRelay.reSignIn", "Sign in again")).Clicked() && !st.busy && client != nil {
						st.busy, st.err, st.errHo = true, "", false
						go func() {
							u, err := client.MobileRelayConnectAccount(a.ctx)
							if err == nil {
								openExternal(u)
							}
							a.update(func() {
								st.busy = false
								if err != nil {
									st.err = err.Error()
								}
							})
						}()
					}
					if g5TextLink(c.Key("mr-manual-toggle"), p, T("settings.mobileRelay.manualToken", "Paste a token manually")).Clicked() {
						st.showManualToken = true
					}
					if g5TextLink(c.Key("mr-signout"), p, T("settings.mobileRelay.signOut", "Sign out")).Clicked() {
						signOut()
					}
				})
			})
			return
		}
		ui.Column(c.Key("mr-account")).Gap(sgFieldY).Padding(sgListItemPad).Radius(swCardRadius).Border(1, p.Border).Children(func() {
			ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, siMobileRelayKeyRound).Size(15, 15).TextColor(p.MutedForeground).Shrink(0)
				medium(T("settings.mobileRelay.account", "Alma account")).Grow(1).MinWidth(0)
				if status.HasToken {
					ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
						ui.Icon(c, siMobileRelayCheck).Size(12, 12).TextColor(p.MutedForeground).Shrink(0)
						label := T("settings.mobileRelay.tokenSaved", "Saved")
						if e := mobileRelayStr(status.AccountEmail); e != "" {
							label = T("settings.mobileRelay.signedInAs", "Signed in as {{email}}", "email", e)
						}
						xs(label, p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
					})
				}
			})
			if !status.HasToken {
				xs(T("settings.mobileRelay.accountHint",
					"Sign in once to authorize this desktop. The relay is free for Alma users and requires an account token before your phone can connect."),
					p.MutedForeground)
			}
			ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
				icon, spin := busyIcon(siMobileRelayExternalLink)
				label := T("settings.mobileRelay.signInGoogle", "Sign in with Google")
				v := g5Primary
				if status.HasToken {
					label, v = T("settings.mobileRelay.reSignIn", "Sign in again"), g5Outline
				}
				if g5Button(c.Key("mr-signin"), p, g5Btn{v: v, sm: true, icon: icon, iconGap: 4.875, spin: spin, disabled: st.busy}, label).Clicked() &&
					!st.busy && client != nil {
					st.busy, st.err, st.errHo = true, "", false
					go func() {
						u, err := client.MobileRelayConnectAccount(a.ctx)
						if err == nil {
							openExternal(u)
						}
						a.update(func() {
							st.busy = false
							if err != nil {
								st.err = err.Error()
							}
						})
					}()
				}
				if g5TextLink(c.Key("mr-manual-toggle"), p, T("settings.mobileRelay.manualToken", "Paste a token manually")).AlignSelf(ui.Center).Clicked() {
					st.showManualToken = !st.showManualToken
				}
				if status.HasToken && g5TextLink(c.Key("mr-signout"), p, T("settings.mobileRelay.signOut", "Sign out")).AlignSelf(ui.Center).Clicked() {
					signOut()
				}
			})
			if st.showManualToken {
				sStack(c, sgFieldY, func() {
					ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
						ph := T("settings.mobileRelay.tokenPlaceholder", "Paste your relay token")
						if status.HasToken {
							ph = "••••••••••••••••"
						}
						g5Input(c.Key("mr-token"), p, &st.tokenInput, ph).Grow(1).Font(theme.FontMono).FontSize(textXs).Password().Disabled(st.busy)
						tok := strings.TrimSpace(st.tokenInput)
						if g5Button(c.Key("mr-save-token"), p, g5Btn{v: g5Outline, sm: true, disabled: st.busy || tok == ""},
							T("settings.mobileRelay.saveToken", "Save")).Clicked() {
							a.mobileRelayPost(st, "token", map[string]any{"relayToken": tok}, func(bool) { st.tokenInput = "" })
						}
					})
					mobileRelayLinkButton(c.Key("mr-get-token"), p, siMobileRelayExternalLink,
						T("settings.mobileRelay.getToken", "Get a token from your Alma account"), func() { openExternal(mobileRelayConnectURL) })
				})
			}
			if looksUnauthorized {
				errText := T("settings.mobileRelay.tokenRequired", "The relay needs a valid account token. Sign in to reconnect.")
				if strings.Contains(strings.ToLower(lastErr), "expired") {
					errText = lastErr
				}
				xs(errText, p.Destructive)
			}
		})
	}
	// statusRow: the connection's state, Disable on its right.
	statusRow := func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(sgRowGapX).Children(func() {
			ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
				dot := p.MutedForeground.Alpha(0.4)
				label := T("settings.mobileRelay.state.stopped", "Off")
				switch state {
				case "connecting":
					dot, label = p.MutedForeground, T("settings.mobileRelay.state.connecting", "Connecting…")
				case "connected":
					dot, label = g5Green500, T("settings.mobileRelay.state.connected", "Connected")
				case "error":
					dot, label = p.Destructive, T("settings.mobileRelay.state.error", "Error")
				case "replaced":
					dot, label = g5Amber500, T("settings.mobileRelay.state.replaced", "Taken over")
				}
				g5Dot(c, dot)
				medium(label)
				xs(mobileRelayHost(relayURL), p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
			})
			icon, spin := busyIcon(siMobileRelayPower)
			if g5Button(c.Key("mr-disable"), p, g5Btn{v: g5DestructiveOutline, sm: true, icon: icon, iconGap: 4.875, spin: spin, disabled: st.busy},
				T("settings.mobileRelay.disable", "Disable")).Shrink(0).Clicked() {
				a.mobileRelayPost(st, "disable", nil, nil)
			}
		})
		if state == "error" && lastErr != "" && !looksUnauthorized {
			xs(lastErr, p.Destructive).Selectable()
		}
		if state == "replaced" {
			ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Start).Gap(sgRowGapX).Children(func() {
				xs(T("settings.mobileRelay.replaced",
					"Another Alma desktop signed in with this pairing and is now serving your phone. This one stays disconnected so the two don’t keep replacing each other. If this computer’s data came from another computer’s backup, choose Regenerate below to pair it on its own."),
					p.MutedForeground).Shrink(1).MinWidth(0)
				icon, spin := busyIcon(siMobileRelayRefreshCw)
				if g5Button(c.Key("mr-reconnect"), p, g5Btn{v: g5Outline, sm: true, icon: icon, iconGap: 4.875, spin: spin, disabled: st.busy},
					mobileRelayThisMacT("settings.mobileRelay.reconnect", "Use this Mac", "settings.mobileRelay.reconnectComputer", "Use this computer")).Shrink(0).Clicked() {
					a.mobileRelayPost(st, "reconnect", nil, nil)
				}
			})
		}
	}
	// e2eRow: end-to-end encryption, on a hairline.
	e2eRow := func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Start).Gap(sgRowGapX).Padding(sgStackY, 0, 0, 0).
			Border(1, p.Border).BorderWidth(1, 0, 0, 0).Children(func() {
			ui.Row(c).Gap(sgListItemPad).AlignItems(ui.Start).Shrink(1).MinWidth(0).Children(func() {
				ui.Icon(c, siMobileRelayShieldCheck).Size(18, 18).TextColor(p.MutedForeground).Shrink(0).Margin(sgTextY, 0, 0, 0)
				ui.Column(c).Shrink(1).MinWidth(0).Children(func() {
					medium(T("settings.mobileRelay.e2eTitle", "End-to-end encryption"))
					xs(mobileRelayThisMacT("settings.mobileRelay.e2eDescription",
						"Encrypt all traffic between your phone and this Mac so the relay server only ever sees ciphertext. Changing this re-pairs your phone.",
						"settings.mobileRelay.e2eDescriptionComputer",
						"Encrypt all traffic between your phone and this computer so the relay server only ever sees ciphertext. Changing this re-pairs your phone."),
						p.MutedForeground).Margin(sgTextY, 0, 0, 0)
				})
			})
			on := status.E2EEncryption == nil || *status.E2EEncryption
			if w7DisabledSwitch(c.Key("mr-e2e"), p, T("settings.mobileRelay.e2eTitle", "End-to-end encryption"), on, st.busy) { // w7_misc.go
				a.mobileRelayPost(st, "e2e", map[string]any{"enabled": !on}, nil)
			}
		})
	}
	// selfHostRow: how to install your own relay server, plus one-click Alma setup.
	selfHostRow := func() {
		guideURL := mobileRelayGuideURLForLocale()
		ui.Row(c.Key("mr-selfhost")).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(sgRowGapX).Padding(sgStackY, 0, 0, 0).
			Border(1, p.Border).BorderWidth(1, 0, 0, 0).Children(func() {
			ui.Row(c).Gap(sgListItemPad).AlignItems(ui.Start).Shrink(1).MinWidth(0).Children(func() {
				ui.Icon(c, siMobileRelayServer).Size(18, 18).TextColor(p.MutedForeground).Shrink(0).Margin(sgTextY, 0, 0, 0)
				ui.Column(c).Shrink(1).MinWidth(0).Children(func() {
					medium(T("settings.mobileRelay.selfHostedTitle", "Self-hosted relay"))
					desc := T("settings.mobileRelay.selfHostedCardDesc",
						"Run your own relay server for lower latency or full control.")
					if usingCustom {
						desc = T("settings.mobileRelay.customRelayHint",
							"Uses your self-hosted relay ({{host}}).", "host", mobileRelayHost(relayURL))
					}
					xs(desc, p.MutedForeground).Margin(sgTextY, 0, 0, 0)
					guideLabel := T("settings.mobileRelay.selfHostedInstallGuide", "How to install")
					b := ui.ButtonBase(c.Key("mr-selfhost-guide")).Row().Gap(3.25).AlignItems(ui.Center).AlignSelf(ui.Start).Shrink(0).
						Margin(sgTextY, 0, 0, 0).Label(guideLabel)
					if b.Clicked() {
						c.OpenURL(guideURL)
					}
					b.Children(func() {
						tx := ui.Text(c, guideLabel).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground)
						if b.Hovered() {
							tx.Underline()
						}
						ui.Icon(c, siMobileRelayExternalLink).Size(11, 11).TextColor(p.Foreground).Shrink(0)
					})
				})
			})
			if a.hdsAlmaOn() {
				if g5Button(c.Key("mr-setup-alma"), p, g5Btn{v: g5Outline, sm: true, icon: siMobileRelaySparkles, iconGap: 4.875},
					T("settings.mobileRelay.setupWithAlma", "Set up with Alma")).Clicked() {
					a.mobileRelaySetupWithAlma()
				}
			}
		})
	}
	// registrationKeyRow sets or removes the key of the self-hosted relay in
	// use.
	registrationKeyRow := func(k string) {
		ui.Row(c.Key(k)).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
			ph := T("settings.mobileRelay.registrationKeyPlaceholder", "Registration key (optional)")
			if status.HasToken {
				ph = "••••••••••••••••"
			}
			in := g5Input(c.Key("mr-custom-key"), p, &st.customKeyInput, ph).Grow(1).Font(theme.FontMono).FontSize(textXs).Password().Disabled(st.busy)
			key := strings.TrimSpace(st.customKeyInput)
			save := func() {
				if key == "" || st.busy {
					return
				}
				a.mobileRelayPost(st, "token", map[string]any{"relayToken": key}, func(ok bool) {
					if ok {
						st.customKeyInput = ""
					}
				})
			}
			if in.Submitted() {
				save()
			}
			if status.HasToken && key == "" {
				if g5TextLink(c.Key("mr-custom-key-remove"), p, T("settings.mobileRelay.removeKey", "Remove")).AlignSelf(ui.Center).Clicked() && !st.busy {
					a.mobileRelayPost(st, "token", map[string]any{"relayToken": ""}, nil)
				}
				return
			}
			if g5Button(c.Key("mr-custom-key-save"), p, g5Btn{v: g5Outline, sm: true, disabled: st.busy || key == ""},
				T("settings.mobileRelay.saveToken", "Save")).Clicked() {
				save()
			}
		})
	}
	// relayServer: the Alma relay or a self-hosted one.
	relayServer := func() {
		ui.Column(c).Children(func() {
			medium(T("settings.mobileRelay.relayConnection", "Relay connection"))
			hint := T("settings.mobileRelay.officialRelayHint", "Uses the Alma relay ({{host}}).", "host", mobileRelayHost(mobileRelayDefaultURL))
			if usingCustom {
				hint = T("settings.mobileRelay.customRelayHint", "Uses your self-hosted relay ({{host}}).", "host", mobileRelayHost(relayURL))
			}
			xs(hint, p.MutedForeground).Margin(sgTextY, 0, 0, 0)
			ui.Row(c).Gap(sgStackY).AlignItems(ui.Center).Margin(sgTextY, 0, 0, 0).Children(func() {
				if g5TextLink(c.Key("mr-self-toggle"), p, T("settings.mobileRelay.selfHostedToggle", "Use a self-hosted relay")).Clicked() {
					st.showCustomRelay = !st.showCustomRelay
				}
				if usingCustom {
					if g5TextLink(c.Key("mr-official"), p, T("settings.mobileRelay.useOfficialRelay", "Switch back to the Alma relay")).Clicked() && !st.busy {
						a.mobileRelayPost(st, "enable", map[string]any{"serverUrl": mobileRelayDefaultURL}, nil)
					}
				}
				if status.Enabled {
					label := T("settings.mobileRelay.probe.check", "Check connection")
					if st.probing {
						label = T("settings.mobileRelay.probe.checking", "Checking…")
					}
					if g5TextLink(c.Key("mr-probe-run"), p, label).Clicked() {
						a.mobileRelayRunProbe(st)
					}
				}
			})
			if status.Enabled {
				a.mobileRelayProbeBlock(c, p, st, usingCustom) // mr_probe.go
			}
		})
		if !st.showCustomRelay {
			return
		}
		ui.Column(c).Gap(sgFieldY).Padding(sgListItemPad).Radius(swCardRadius).Border(1, p.Border).Children(func() {
			ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
				ph := "https://relay.example.com"
				if usingCustom {
					ph = relayURL
				}
				in := g5Input(c.Key("mr-custom-url"), p, &st.customRelayInput, ph).Grow(1).Font(theme.FontMono).FontSize(textXs).OnTextKey(e2ImeEnter) // e2_ime.go
				if in.Submitted() {
					useCustom()
				}
				if g5Button(c.Key("mr-use-relay"), p, g5Btn{v: g5Primary, sm: true, disabled: st.busy || !customValid},
					T("settings.mobileRelay.useThisRelay", "Use this relay")).Clicked() {
					useCustom()
				}
			})
			// The hint with its inline "Deployment guide" link: the link
			// continues the paragraph, its external-link icon (gap-0.5,
			// size 11) an inline object after the label.
			ui.RichText(c, ui.Span{Text: T("settings.mobileRelay.selfHostedHint",
				"Deploy your own relay (Docker or Cloudflare Workers) behind HTTPS, then enter its address. Paired phones follow this desktop's relay; re-pair after switching. If your relay sets a registration key, enter it below.") + " "}).
				FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
				DrawObjects(func(pp *ui.Painter, _ int, r ui.Rect) {
					pp.Icon(siMobileRelayExternalLink, ui.Rect{X: r.X + 1.625, Y: r.Y + (r.H-11)/2, W: 11, H: 11}, p.Foreground)
				}).
				Children(func() {
					label := T("settings.mobileRelay.selfHostedGuide", "Deployment guide")
					l := ui.Link(c.Key("mr-guide"), label, mobileRelayGuideURLForLocale()).TextColor(p.Foreground)
					if l.Hovered() {
						l.Underline()
					}
					l.Children(func() {
						ui.RichText(c.Key("icon"), ui.Span{Text: "￼", ObjectWidth: 12.625, ObjectHeight: 9.5, ObjectDescent: 1.5})
					})
				})
			// The registration key the hint asks for (Discord: _hyvex_a).
			// With a new address, Use this relay takes the key along; on the
			// relay already in use it is saved alone.
			if usingCustom && customURL == "" {
				registrationKeyRow("mr-key")
				return
			}
			in := g5Input(c.Key("mr-new-key"), p, &st.customKeyInput, T("settings.mobileRelay.registrationKeyPlaceholder", "Registration key (optional)")).
				Font(theme.FontMono).FontSize(textXs).Password().Disabled(st.busy)
			if in.Submitted() {
				useCustom()
			}
		})
	}
	// pairingLink: the connect link with Copy and Regenerate.
	pairingLink := func(link string) {
		code := mobileRelayStr(status.ConnectURL)
		if code == "" {
			code = link
		}
		ui.Column(c).Gap(sgFieldY).Children(func() {
			medium(T("settings.mobileRelay.pairingLink", "Pairing link"))
			ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1).MinWidth(0).Padding(sgFieldY, sgInputPadX).Radius(swCardRadius).Background(p.Muted).Tooltip(code).Children(func() {
					ui.Text(c, code).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).
						MaxLines(1).Ellipsis("…").Selectable()
				})
				icon, label := siMobileRelayCopy, T("common.copy", "Copy")
				if st.copied != 0 {
					icon, label = siMobileRelayCheck, T("common.copied", "Copied")
				}
				if g5Button(c.Key("mr-copy"), p, g5Btn{v: g5Outline, sm: true, icon: icon, iconGap: 4.875}, label).Clicked() {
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
				ricon, spin := busyIcon(siMobileRelayRefreshCw)
				if g5Button(c.Key("mr-regen"), p, g5Btn{v: g5DestructiveOutline, sm: true, icon: ricon, iconGap: 4.875, spin: spin, disabled: st.busy},
					T("settings.mobileRelay.regenerate", "Regenerate")).Clicked() && !st.busy {
					a.g5Confirm(T("settings.mobileRelay.regenerateConfirm", "Regenerate the connect code? Paired phones will lose access until they re-pair."), func() {
						a.mobileRelayPost(st, "regenerate", nil, nil)
					})
				}
			})
			xs(T("settings.mobileRelay.secretHint",
				"This link grants full access to this Alma. Share it only with your own devices; regenerate it to revoke access."), p.MutedForeground)
		})
	}

	// relayAccount is what the relay in use asks for: the Alma relay an Alma
	// account, a self-hosted one its key, once it has refused.
	relayAccount := func() {
		if !usingCustom {
			accountBox()
		} else if looksUnauthorized && !st.showCustomRelay {
			registrationKeyRow("mr-refused-key")
		}
	}

	link := mobileRelayStr(status.PairingLink)
	if !status.Enabled || link == "" {
		st.qrLink, st.qrImg = "", nil
	} else if st.qrLink != link {
		st.qrLink, st.qrImg = link, mobileRelayQRImage(link)
	}
	e2e := status.E2EEncryption != nil && *status.E2EEncryption

	sgStack(c, func() {
		// Pair your phone: what the page is for, first.
		sCard(c.Key("mr-pair"), p, func() {
			if st.qrImg == nil {
				sgIconHead(c, p, siMobileRelaySmartphone, T("settings.mobileRelay.title", "Remote Access"),
					T("settings.mobileRelay.description",
						"Control this Alma from your phone. The desktop keeps an outbound connection to a relay server, so no port forwarding is needed."))
				relayAccount()
				if status.Enabled {
					statusRow()
				} else if usingCustom || status.HasToken || strings.TrimSpace(st.tokenInput) != "" {
					ui.Row(c).Children(func() {
						icon, spin := busyIcon(siMobileRelayPower)
						if g5Button(c.Key("mr-enable"), p, g5Btn{v: g5Primary, icon: icon, iconGap: 4.875, spin: spin, disabled: st.busy},
							T("settings.mobileRelay.enable", "Enable")).Clicked() {
							body := map[string]any{"serverUrl": relayURL}
							if tok := strings.TrimSpace(st.tokenInput); tok != "" {
								body["relayToken"] = tok
							}
							a.mobileRelayPost(st, "enable", body, nil)
						}
					})
				}
				errLine(false)
				selfHostRow()
				return
			}
			g5Hdr(c, p, siMobileRelayQrCode, T("settings.mobileRelay.pairTitle", "Pair your phone"), sgInlineX)
			a.mobileRelayPairPanel(c, p, st, e2e)
			// n1: a1b65834 removable phones, e5602717 firewall hint
			if ph := status.Phones; ph != nil && (ph.ConnectedNow || ph.LastSeenAt != nil || len(ph.Devices) > 0) {
				a.n1PairedPhones(c, p, ph, a.n1MRRefresh(st))
			}
			a.y1LanFirewallHint(c, p, status.LanFirewall, a.n1MRRefresh(st)) // y1_firewall.go: + Windows
		})

		// The connection: its state, the account, encryption.
		if status.Enabled {
			sCard(c.Key("mr-relay"), p, func() {
				statusRow()
				errLine(false)
				relayAccount()
				e2eRow()
				a.ws1UnlockRow(c, p) // ws1_unlock_windows.go: the lock screen from the phone
				selfHostRow()
			})
		}

		a.hoSettingsBlock(c, p, st, func() { errLine(true) }) // handoff_settings.go

		sAdvanced(c, p, "mobileRelay", nil, func() {
			ui.Column(c).Padding(sgPadY(), sgCardPadX).Gap(sgStackY).Children(func() {
				a.n1DeviceNameField(c, p, status.AutoDeviceName) // n1: 62685f9c
				a.screenRelockRow(c, p)                          // screen_relock_setting.go
				a.keepAwakeForPhonesRow(c, p)                    // ux22_awake.go
				a.mrTailnetAddrField(c, p)                       // mr_tailnet_addr.go
				relayServer()
				if status.Enabled && link != "" {
					pairingLink(link)
				}
			})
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

// Where the phone app comes from: TestFlight for iPhone, the website's
// mobile section (the APK's URL moves with each version) for Android.
const (
	mobileRelayIOSURL     = "https://testflight.apple.com/join/rSzrhtBH"
	mobileRelayAndroidURL = "https://alma.now/#mobile"
)

func mobileRelayAppURL(platform string) string {
	if platform == "ios" {
		return mobileRelayIOSURL
	}
	if strings.HasPrefix(i18n.Language(), "zh") {
		return "https://alma.now/zh/#mobile"
	}
	return mobileRelayAndroidURL
}

// mobileRelayPairPanel is the QR beside the two steps: install the app,
// then scan. Picking iPhone or Android turns the QR into that app's
// download link until the pick is cleared.
func (a *App) mobileRelayPairPanel(c *ui.Context, p *theme.Palette, st *mobileRelayState, e2e bool) {
	T := i18n.T
	xs := func(s string, fg ui.Color) ui.Element {
		return ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
	}
	img := st.qrImg
	if st.appQR != "" {
		u := mobileRelayAppURL(st.appQR)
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
				ui.Text(c, fmt.Sprint(n)).FontSize(textXs).FontWeight(600).LineHeight(1).TextColor(p.Foreground)
			})
			ui.Column(c).Gap(sgFieldY).Grow(1).Shrink(1).MinWidth(0).Margin(sgStepTitleY, 0, 0, 0).Children(func() {
				ui.Text(c, title).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
				body()
			})
		})
	}
	ui.Row(c).Gap(sgStackY * 2).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Gap(sgFieldY).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Box(c.Key("mr-qr")).Padding(sgListItemPad).Radius(swCardRadius).Background(ui.Hex("#ffffff")).Border(1, p.Border).Children(func() {
				ui.Image(c, img).Size(169, 169).Fit(ui.Contain)
			})
			cap := ""
			switch st.appQR {
			case "ios":
				cap = T("settings.mobileRelay.appQrIOS", "Scan to install Alma for iPhone")
			case "android":
				cap = T("settings.mobileRelay.appQrAndroid", "Scan to download Alma for Android")
			}
			if cap != "" {
				xs(cap, p.MutedForeground).MaxWidth(193).TextAlign(ui.Center)
			}
		})
		ui.Column(c).Gap(sgStackY * 1.5).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			step(1, T("settings.mobileRelay.stepInstall", "Install Alma on your phone"), func() {
				ui.Row(c).Gap(sgInlineX).Wrap().Children(func() {
					for _, o := range []struct{ id, label string }{{"ios", "iPhone"}, {"android", "Android"}} {
						v := g5Outline
						if st.appQR == o.id {
							v = g5Primary
						}
						if g5Button(c.Key("mr-app-"+o.id), p, g5Btn{v: v, sm: true, icon: siMobileRelaySmartphone, iconGap: 4.875}, o.label).Clicked() {
							if st.appQR == o.id {
								st.appQR = ""
							} else {
								st.appQR = o.id
							}
						}
					}
				})
				if st.appQR != "" {
					if g5TextLink(c.Key("mr-app-back"), p, T("settings.mobileRelay.showPairingCode", "Show the pairing code")).Clicked() {
						st.appQR = ""
					}
				}
			})
			step(2, T("settings.mobileRelay.stepScan", "Scan the code with your phone's camera"), func() {
				hint := T("settings.mobileRelay.stepScanHint", "Alma opens and connects to this computer.")
				if e2e {
					hint = T("settings.mobileRelay.stepScanHintE2E", "Alma opens and connects to this computer, end-to-end encrypted. The code carries the key, so show it only to your own phone.")
				}
				xs(hint, p.MutedForeground)
			})
		})
	})
}

// mobileRelayLinkButton is Button variant="link" size="sm" className="h-auto
// px-0 text-xs" with a 12px icon (forced to the button's 13) and mr-1: the
// density still gives it the sm min-height.
func mobileRelayLinkButton(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, onClick func()) {
	b := ui.ButtonBase(c).Label(label).Row().Gap(sgInlineX).AlignItems(ui.Center).AlignSelf(ui.Start).MinHeight(26).Padding(0, sgChipPadX)
	if b.Clicked() {
		onClick()
	}
	b.Children(func() {
		ui.Icon(c, icon).Size(13, 13).TextColor(p.Primary).Shrink(0)
		t := ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.Primary)
		if b.Hovered() {
			t.Underline()
		}
	})
}

// mobileRelayPhonesList is PairedPhones.
func mobileRelayPhonesList(c *ui.Context, p *theme.Palette, phones *api.MobileRelayPhones) {
	T := i18n.T
	if phones == nil || (!phones.ConnectedNow && phones.LastSeenAt == nil && len(phones.Devices) == 0) {
		ui.Row(c).Gap(sgListItemPad).AlignItems(ui.Center).Padding(sgFieldY, sgListItemPad).Radius(swCardRadius).Border(1, p.Border).BorderStyle(ui.BorderDashed).Children(func() {
			ui.Icon(c, siMobileRelaySmartphone).Size(16, 16).TextColor(p.MutedForeground.Alpha(0.7)).Shrink(0)
			ui.Text(c, T("settings.mobileRelay.phones.none", "No phone has connected yet — scan the code below with your phone.")).
				FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Grow(1).MinWidth(0)
		})
		return
	}
	justNow := T("settings.mobileRelay.phones.justNow", "just now")
	unnamed := T("settings.mobileRelay.phones.unnamed", "Your phone")
	type row struct {
		name, detail string
		connected    bool
		lastSeenAt   *int64
	}
	var rows []row
	if len(phones.Devices) > 0 {
		best := 0
		for i, d := range phones.Devices {
			if i > 0 && mobileRelayI64(d.LastSeenAt) > mobileRelayI64(phones.Devices[best].LastSeenAt) {
				best = i
			}
		}
		for i, d := range phones.Devices {
			r := row{name: mobileRelayStr(d.Name), connected: phones.ConnectedNow && i == best, lastSeenAt: d.LastSeenAt}
			if r.name == "" {
				r.name = unnamed
			}
			if v := mobileRelayStr(d.AppVersion); v != "" {
				r.detail = "Alma " + v
			}
			if r.lastSeenAt == nil {
				r.lastSeenAt = phones.LastSeenAt
			}
			rows = append(rows, r)
		}
	} else {
		rows = []row{{name: unnamed, connected: phones.ConnectedNow, lastSeenAt: phones.LastSeenAt}}
	}
	ui.Column(c).Radius(swCardRadius).Border(1, p.Border).Children(func() {
		for i, r := range rows {
			el := ui.Row(c.Key(fmt.Sprint(i))).Gap(sgListItemPad).AlignItems(ui.Center).Padding(sgFieldY, sgListItemPad)
			if i > 0 {
				el.Border(1, p.Border).BorderWidth(1, 0, 0, 0)
			}
			el.Children(func() {
				ui.Icon(c, siMobileRelaySmartphone).Size(16, 16).TextColor(p.MutedForeground).Shrink(0)
				ui.Row(c).Grow(1).MinWidth(0).Gap(sgBadgeX).AlignItems(ui.Baseline).Children(func() {
					ui.Text(c, r.name).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).
						MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
					if r.detail != "" {
						ui.Text(c, r.detail).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
					}
				})
				ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Shrink(0).Children(func() {
					if r.connected {
						g5Dot(c, g5Green500)
						ui.Text(c, T("settings.mobileRelay.phones.connectedNow", "Connected now")).FontSize(textXs).FontWeight(500).
							LineHeight(lhXs).TextColor(p.Foreground)
					} else if r.lastSeenAt != nil {
						ui.Text(c, T("settings.mobileRelay.phones.lastSeen", "Last seen {{when}}", "when", mobileRelayLastSeen(*r.lastSeenAt, justNow))).
							FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					}
				})
			})
		}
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
