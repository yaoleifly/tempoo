package app

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// provSignIn is RemoteSignInDialog's state: the prompts a plugin's
// sign-in listed while the server has no browser of its own.
type provSignIn struct {
	dismissed  map[string]bool
	prompt     *api.ProvSignInPrompt
	pres       presence
	open       bool
	pasted     string
	submitting bool
	err        string
	copied     bool
	copiedSeq  int
	polling    bool
	forID      string // the provider the polling is for
}

// provBtn is Alma's one text button (mgBtn) at the small size, with an
// optional leading icon that spins when spin; with no label it is a
// square icon button (the caller sets its tooltip).
func provBtn(c *ui.Context, p *theme.Palette, v btnVariant, icon *ui.SVG, spin bool, label string, disabled bool) ui.Element {
	return mgBtn(c, p, btnOpt{V: v, Sm: true, Icon: icon, Spin: spin, Label: label, Disabled: disabled, IconOnly: label == ""}).Shrink(0)
}

// provSignInDialog is RemoteSignInDialog: polls the server's sign-in
// prompts every second while a plugin provider is connecting.
func (a *App) provSignInDialog(c *ui.Context, p *theme.Palette, st *provState) {
	s := &st.signin
	active := st.connecting != ""
	if !active {
		s.dismissed = nil
		s.forID = ""
		if s.prompt != nil {
			s.prompt, s.open = nil, false
		}
	} else if !s.polling && a.client != nil {
		s.polling = true
		s.forID = st.connecting
		client := a.client
		go func() {
			for {
				ps, err := client.ProvSignInPrompts(a.ctx)
				stop := false
				a.update(func() {
					if st.connecting == "" {
						s.polling = false
						stop = true
						return
					}
					if err != nil {
						return
					}
					var next *api.ProvSignInPrompt
					for i := range ps {
						if !s.dismissed[ps[i].ID] {
							next = &ps[i]
							break
						}
					}
					if next == nil {
						s.prompt, s.open = nil, false
						return
					}
					if s.prompt == nil || s.prompt.ID != next.ID {
						s.pasted, s.err, s.submitting, s.copied = "", "", false, false
					}
					s.prompt, s.open = next, true
				})
				if stop {
					return
				}
				select {
				case <-a.ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}()
	}
	pr := s.prompt
	if pr == nil && !s.pres.shown(false) {
		return
	}
	name := ""
	if x := st.byID(st.connecting); x != nil {
		name = x.Name
	}
	dismiss := func() {
		if s.prompt == nil {
			return
		}
		id := s.prompt.ID
		if s.dismissed == nil {
			s.dismissed = map[string]bool{}
		}
		s.dismissed[id] = true
		s.prompt, s.open = nil, false
		if a.client != nil {
			client := a.client
			go func() { _ = client.ProvCancelSignIn(a.ctx, id) }()
		}
	}
	wasOpen := s.open
	var view api.ProvSignInPrompt
	if pr != nil {
		view = *pr
	}
	finish := func() {
		if s.prompt == nil || strings.TrimSpace(s.pasted) == "" || s.submitting || a.client == nil {
			return
		}
		s.submitting, s.err = true, ""
		id, cb := s.prompt.ID, s.pasted
		client := a.client
		go func() {
			err := client.ProvCompleteSignIn(a.ctx, id, cb)
			a.update(func() {
				if err != nil {
					s.err = d6ErrText(err)
					s.submitting = false
				}
			})
		}()
	}
	a.provDialog(c, p, "prov-signin", &s.pres, &s.open, 416, func() {
		provDialogTitle(c, p, provT("settings.providersUi.remoteSignIn.title", "name", name))
		provDialogDesc(c, p, provT("settings.providersUi.remoteSignIn.description"))
	}, func() {
		ui.Column(c.Key("signin-body")).Padding(sgTextY, sgCardPadX).Gap(sgStackY).Children(func() {
			ui.Column(c.Key("open")).Gap(sgIconX).Children(func() {
				pre := ""
				if view.Kind == "callback" {
					pre = "1. "
				}
				ui.Text(c, pre+provT("settings.providersUi.remoteSignIn.openStep")).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
				ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
					ob := provBtn(c.Key("openbtn"), p, btnPrimary, nil, false, provT("settings.providersUi.remoteSignIn.openButton"), false)
					ob.Children(func() { // the trailing ↗ after mgBtn's label
						_, fg := btnColors(p, btnPrimary, ob.Hovered())
						ui.Icon(c, siProvArrowUpRight).Size(13, 13).TextColor(fg)
					})
					if ob.Clicked() && view.URL != "" {
						openExternalWeb(view.URL)
					}
					icon, label := siProvCopy, provT("settings.providersUi.remoteSignIn.copyLink")
					if s.copied {
						icon, label = siProvCheck, provT("settings.providersUi.remoteSignIn.copied")
					}
					if provBtn(c.Key("copy"), p, btnGhost, icon, false, label, false).Clicked() {
						c.WriteClipboard(view.URL)
						s.copied = true
						s.copiedSeq++
						seq := s.copiedSeq
						go func() {
							time.Sleep(1500 * time.Millisecond)
							a.update(func() {
								if s.copiedSeq == seq {
									s.copied = false
								}
							})
						}()
					}
				})
			})
			if view.Kind == "callback" {
				ui.Column(c.Key("paste")).Gap(sgIconX).Children(func() {
					ui.Text(c, "2. "+provT("settings.providersUi.remoteSignIn.pasteStep")).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
					host := strings.TrimPrefix(strings.TrimPrefix(view.CallbackURL, "https://"), "http://")
					ui.Text(c, provT("settings.providersUi.remoteSignIn.pasteHint", "host", host)).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Wrap()
					cb := view.CallbackURL
					if cb == "" {
						cb = "http://localhost"
					}
					in := provInput(c.Key("cb"), p, &s.pasted, cb+"?code=…").Font(theme.FontMono).FontSize(textXs)
					if in.Changed() {
						s.err = ""
					}
					if in.Submitted() {
						finish()
					}
					if s.err != "" {
						ui.Text(c, s.err).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive).Wrap()
					}
				})
			} else {
				row := ui.Row(c.Key("waiting")).Gap(sgIconX).AlignItems(ui.Center)
				row.Children(func() {
					provSpinner(c, row, siProvLoader2, 11.375, p.MutedForeground)
					ui.Text(c, provT("settings.providersUi.remoteSignIn.waiting")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				})
			}
		})
	}, func() {
		if provBtn(c.Key("cancel"), p, btnGhost, nil, false, provT("common.cancel"), s.submitting).Clicked() {
			dismiss()
		}
		if view.Kind == "callback" {
			var ic *ui.SVG
			if s.submitting {
				ic = siProvLoader2
			}
			if provBtn(c.Key("finish"), p, btnPrimary, ic, s.submitting, provT("settings.providersUi.remoteSignIn.finish"), strings.TrimSpace(s.pasted) == "" || s.submitting).Clicked() {
				finish()
			}
		}
	})
	// A backdrop click or Escape closed it: that is onOpenChange(false).
	if wasOpen && !s.open && s.prompt != nil {
		s.open = true
		dismiss()
	}
}

// ---- plugin providers ----

// provPluginAuth is the Connect / Add account flow
// (authenticatePluginProvider).
func (a *App) provPluginAuth(st *provState, id string, okKey, failKey string) {
	if a.client == nil || st.connecting == id { // disabled={connectingPluginProvider === provider.id}
		return
	}
	st.connecting = id
	client := a.client
	go func() {
		r, err := client.ProvAuthenticate(a.ctx, id)
		a.update(func() {
			st.connecting = ""
			switch {
			case err != nil:
				a.showError(provT(failKey))
			case r != nil && r.Success:
				a.showSuccess(provT(okKey), "")
				a.provLoad(st)
				a.provModelsChanged()
			case r != nil && !r.Cancelled:
				msg := r.Error
				if msg == "" {
					msg = provT(failKey)
				}
				a.showError(msg)
			}
		})
	}()
}

// provAsync runs fn off the UI goroutine and toasts its outcome.
func (a *App) provAsync(st *provState, fn func(*api.Client) error, okKey, failKey string, done func()) {
	if a.client == nil {
		return
	}
	client := a.client
	go func() {
		err := fn(client)
		a.update(func() {
			if done != nil {
				done()
			}
			if err != nil {
				a.showError(provT(failKey))
				return
			}
			a.showSuccess(provT(okKey), "")
			a.provLoad(st)
			a.provModelsChanged()
		})
	}()
}

// provPluginCard is a plugin provider's page.
func (a *App) provPluginCard(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig) {
	id := prov.ID
	h := provHeading{name: prov.Name, desc: prov.Description, ptype: prov.Type, icon: prov.Icon}
	h.acts = func() {
		if prov.IsAuthenticated {
			if sButton(c.Key("logout"), p, btnOutlineSm, provT("settings.providersUi.logout"), false).Clicked() {
				a.provAsync(st, func(cl *api.Client) error { return cl.ProvLogout(a.ctx, id) },
					"settings.providersUi.loggedOutSuccess", "settings.providersUi.logoutFailed", nil)
			}
			return
		}
		busy := st.connecting == id
		label := provT("settings.providersUi.connect")
		if busy {
			label = provT("settings.providersUi.connecting")
		}
		if sButtonIcon(c.Key("connect"), p, btnPrimary, nil, busy, label, busy).Clicked() && !busy {
			a.provPluginAuth(st, id, "settings.providersUi.authSuccess", "settings.providersUi.authFailed")
		}
	}
	a.provFrame(c, p, st, h, func() {
		if prov.SupportsMultiAccount && prov.IsAuthenticated {
			a.provAccounts(c, p, st, prov)
		}
		more := []func(){func() {
			provRow(c, p, "icon", sRowSpec{title: provT("settings.providersUi.icon"), control: func() {
				if v, ok := a.provIconPicker(c, p, st, "icon-"+id, prov.Icon, true); ok {
					a.provSetIcon(st, id, v)
				}
			}})
		}}
		if prov.IsAuthenticated {
			more = append(more, a.provProxyRows(c, p, st, id, prov.Type, prov.Models, prov.SdkType)...)
		}
		if prov.PluginID != "" {
			more = append(more, func() {
				provRow(c, p, "plugin", sRowSpec{title: provT("settings.providersUi.pluginIdLabel"), control: func() { sValue(c, p, prov.PluginID).Selectable() }})
			})
		}
		provMore(c, p, id, more)
		a.provModelsSection(c, p, st, prov, provModelsCfg{title: provT("settings.providersUi.models"), fetch: true, plugin: true,
			search: provT("settings.providersUi.searchModelsPlaceholder")})
	})
}

// provAccounts is the accounts a plugin provider takes turns with.
func (a *App) provAccounts(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig) {
	id := prov.ID
	count := ""
	if n := len(prov.Accounts); n > 0 {
		count = itoa(n)
	}
	sGroupActs(c.Key("accounts"), p, provT("settings.providersUi.accounts"), count, func() {
		label := provT("settings.providersUi.refreshQuotasTitle")
		if st.refreshing == id {
			ui.Row(c.Key("busy")).Size(sgActH, sgActH).Justify(ui.Center).AlignItems(ui.Center).Label(label).Children(func() {
				g5Spinner(c, 13, p.MutedForeground)
			})
		} else if sAct(c.Key("refresh"), p, siProvRefreshCw, label) {
			st.refreshing = id
			a.provAsync(st, func(cl *api.Client) error { return cl.ProvRefreshQuotas(a.ctx, id) },
				"settings.providersUi.quotasRefreshed", "settings.providersUi.refreshQuotasFailed", func() { st.refreshing = "" })
		}
		adding := st.connecting == id
		icon, add := siProvPlus, provT("settings.providersUi.addAccount")
		if adding {
			add = provT("settings.providersUi.adding")
		}
		if sActText(c.Key("add"), p, btnGhost, icon, add, adding) {
			a.provPluginAuth(st, id, "settings.providersUi.accountAdded", "settings.providersUi.addAccountFailed")
		}
	}, func() {
		for _, acc := range prov.Accounts {
			a.provAccountRow(c, p, st, prov, acc)
		}
		if len(prov.Accounts) == 0 {
			sEmptyRow(c.Key("empty"), p, provT("settings.providersUi.noAccounts"), "")
		}
	})
}

func (a *App) provAccountRow(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, acc api.ProvAccount) {
	id := prov.ID
	name := acc.Email
	if name == "" {
		name = acc.Label
	}
	if name == "" {
		name = provT("settings.providersUi.accountFallback", "id", acc.ID)
	}
	it := sItem{lead: func() {
		if !a2Avatar(c, acc.AvatarURL, 26) { // a2_avatar.go: AvatarImage, else the fallback
			ui.Box(c).Size(26, 26).Radius(13).Background(p.Muted).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, siProvUser).Size(13, 13).TextColor(p.MutedForeground)
			})
		}
	}, name: name}
	var tip string
	if acc.Quota != nil && len(acc.Quota.Models) > 0 {
		it.sub, tip = provQuotaText(acc.Quota.Models)
	} else if acc.IsRateLimited {
		it.sub = provT("settings.providersUi.rateLimited")
		if acc.RateLimitResetAt > 0 {
			mins := math.Ceil((acc.RateLimitResetAt - float64(time.Now().UnixMilli())) / 1000 / 60)
			it.sub += provT("settings.providersUi.rateLimitResets", "minutes", int(mins))
		}
	}
	it.acts = func(op float32) {
		if len(prov.Accounts) <= 1 {
			return // the only one goes with Log out
		}
		if sItemDel(c.Key("rm"), p, siProvTrash2, provT("settings.providersUi.removeAccount"), op) {
			accID := acc.ID
			a.provAsync(st, func(cl *api.Client) error { return cl.ProvRemoveAccount(a.ctx, id, accID) },
				"settings.providersUi.accountRemoved", "settings.providersUi.removeAccountFailed", nil)
		}
	}
	if row := sItemRow(c, p, "acc-"+acc.ID, it); tip != "" {
		row.Tooltip(tip)
	}
}

// provQuotaText is what is left of the account by family of models, and
// every model's share with when it comes back.
func provQuotaText(ms []api.ProvQuotaModel) (sum, all string) {
	left := func(pct float64) string { return brOaClT("left", "{{pct}} left", "pct", brOaPct(math.Round(pct))) }
	var fams, lines []string
	for _, s := range provSummarizeQuota(ms) {
		fams = append(fams, s.family+" "+left(s.pct))
	}
	for _, m := range ms {
		l := strings.TrimPrefix(m.Name, "models/") + "  " + left(m.Percentage)
		if t := provQuotaTime(m.ResetTime); t != "" {
			l += " · " + t
		}
		lines = append(lines, l)
	}
	return strings.Join(fams, " · "), strings.Join(lines, "\n")
}
