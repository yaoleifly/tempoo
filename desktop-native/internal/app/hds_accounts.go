package app

// Further logins of Claude Code and Codex (X: @denia37x): Settings →
// General → Agent accounts lists them, and a new chat's tool row picks the
// one it starts on. Each is a folder of its own on the computer the agents
// run on (the server's internal/herdr/accounts.go); the CLI signs in there
// itself. A computer that can't start an agent on one, or has an older
// Alma, shows none of this.

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsAccountsAnchor is the row's anchor, for search and the new chat's menu.
const hdsAccountsAnchor = "settings-general-agent-accounts"

// hdsAccountKinds is the agents that can have more than one login.
var hdsAccountKinds = []herdr.AgentKind{"claude", "codex"}

// ---- the new chat's chip ----

// accounts is the logins cr's agent can start on besides the default one.
func (cr *hdsCreating) accounts() []herdr.AgentAccount {
	if cr.store == nil || cr.ws.Machine != "" || !cr.lazy ||
		!strings.HasPrefix(cr.ws.ID, "hc:") && !strings.HasPrefix(cr.pane, "hc:") {
		return nil // another machine has its own; the herdr TUI can't start one
	}
	return cr.store.State().AccountsOf(cr.agent)
}

// accountID is the login cr starts on, "" for the default one: also when
// the one picked was removed since.
func (cr *hdsCreating) accountID() string {
	if slices.ContainsFunc(cr.accounts(), func(x herdr.AgentAccount) bool { return x.ID == cr.account }) {
		return cr.account
	}
	return ""
}

func hdsRememberAccount(agent herdr.AgentKind, id string) {
	var pref hdsLaunchPref
	artPrefGet(hdsLaunchPrefKey(agent), &pref)
	pref.Account = id
	artPrefSet(hdsLaunchPrefKey(agent), pref)
}

// Restore before model discovery, which runs before the chip is drawn.
func (cr *hdsCreating) restoreAccount() {
	if !cr.accountRestored {
		cr.accountRestored = true
		var pref hdsLaunchPref
		if artPrefGet(hdsLaunchPrefKey(cr.agent), &pref) {
			cr.account = pref.Account
		}
	}
}

// hdsAccountChip picks the login a new chat starts on; nothing while the
// agent has only the default one.
func (a *App) hdsAccountChip(c *ui.Context, p *theme.Palette, cr *hdsCreating) {
	list := cr.accounts()
	if len(list) == 0 {
		cr.accountPop.open = false
		return
	}
	cr.restoreAccount()
	T := i18n.T
	id, name := cr.accountID(), T("herdr.launch.defaultAccount", "Default account")
	for _, x := range list {
		if x.ID == id {
			name = x.Name
		}
	}
	pop := &cr.accountPop
	if cr.busy {
		pop.open = false
	}
	b := hdsLaunchChip(c, p, "account", name, T("herdr.launch.accountTitle", "Account to start on"), pop.open, id != "", cr.busy, nil)
	if b.Clicked() && !cr.busy {
		pop.open = !pop.open
	}
	pop.top = true
	a.cmpCard(c, p, b, pop, 220, 6, func(_ ui.Element) {
		ui.Column(c.Key("accounts")).Padding(4).Gap(1).Children(func() {
			row := func(key, label string, on bool, fg ui.Color) bool {
				it := ui.ButtonBase(c.Key(key)).FillWidth().Height(30).Padding(0, 8).Gap(8).Radius(7).AlignItems(ui.Center).Label(label)
				if it.Hovered() {
					it.Background(hoverFill(p))
				}
				it.Children(func() {
					ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(fg).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
					op := float32(0)
					if on {
						op = 1
					}
					ui.Icon(c, siChCheck).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(op)
				})
				return it.Clicked()
			}
			pick := func(to string) {
				pop.open = false
				if cr.agent == "codex" && cr.account != to {
					cr.launch = nil
				}
				cr.account = to
				hdsRememberAccount(cr.agent, to)
			}
			if row("default", T("herdr.launch.defaultAccount", "Default account"), id == "", p.Foreground) {
				pick("")
			}
			for _, x := range list {
				if row("a-"+x.ID, x.Name, id == x.ID, p.Foreground) {
					pick(x.ID)
				}
			}
			ui.Row(c.Key("sep")).FillWidth().Padding(3, 4).Children(func() {
				ui.Box(c).Grow(1).Height(1).Background(p.Border.Alpha(.6))
			})
			if row("manage", T("herdr.launch.manageAccounts", "Manage accounts…"), false, p.MutedForeground) {
				pop.open = false
				a.showSettings("general", hdsAccountsAnchor)
			}
		})
	})
}

// hdcAccountName says which login a chat is on, when not the default one.
func hdcAccountName(c *ui.Context, p *theme.Palette, x herdr.AgentAccount) {
	if x.Name == "" {
		return
	}
	ui.Text(c.Key("account"), x.Name).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
		SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).MaxWidth(140).Margin(0, 6.5).
		Tooltip(i18n.T("herdr.launch.accountOf", "Account: {{name}}", "name", x.Name))
}

// ---- Settings → General → Agent accounts ----

// hdsAccounts is what the settings row knows of the computer's.
type hdsAccounts struct {
	of     *api.Client // whose
	got    api.AgentAccounts
	known  bool
	asked  time.Time
	asking bool

	// The Add dialog, or with edit the rename one.
	open     bool
	pres     presence
	edit     string
	agent    string
	name     string
	dir      string
	advanced bool
	busy     bool
	err      string

	removing   bool
	removePres presence
	remove     api.AgentAccount
}

// hdsAccountsAsk reads them, at most every 30 s while Settings shows them.
func (a *App) hdsAccountsAsk(now bool) {
	s := &a.hds.accounts
	if s.of != a.client { // another computer's settings
		s.of, s.got, s.known, s.asked, s.asking = a.client, api.AgentAccounts{}, false, time.Time{}, false
		s.open, s.removing = false, false
	}
	if a.client == nil || s.asking || !now && time.Since(s.asked) < 30*time.Second {
		return
	}
	s.asking, s.asked = true, time.Now()
	client := a.client
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		got, err := client.AgentAccounts(ctx)
		if e := (*api.Error)(nil); err != nil && !(errors.As(err, &e) && e.Status == http.StatusNotFound) {
			log.Printf("agent accounts: %v", err)
		}
		a.update(func() {
			if s.of != client {
				return
			}
			s.asking = false
			if err == nil {
				s.got, s.known = got, true
			}
		})
	}()
}

// hdsAccountsSetting draws the row and its dialogs.
func (a *App) hdsAccountsSetting(c *ui.Context, p *theme.Palette) {
	a.hdsAccountsAsk(false)
	s := &a.hds.accounts
	if sCap == nil {
		if !s.known || s.got.Off {
			return
		}
		if lines := hdsVersionLines(a.hds.versions.list); len(s.got.Accounts) == 0 && len(lines) > 0 &&
			!slices.ContainsFunc(lines, func(l hdsAgentsLine) bool { return l.installed && slices.Contains(hdsAccountKinds, l.kind) }) {
			return // neither is there
		}
	}
	T := i18n.T
	row := sRowSpec{
		title: T("settings.general.agentAccounts", "Agent accounts"),
		control: func() {
			if sButton(c.Key("add-account"), p, btnOutlineSm, T("settings.general.addAccount", "Add account…"), false).Clicked() {
				s.open, s.edit, s.name, s.dir, s.err, s.advanced = true, "", "", "", "", false
				if s.agent == "" {
					s.agent = string(hdsAccountKinds[0])
				}
			}
		},
	}
	if len(s.got.Accounts) > 0 {
		row.below = func() { a.hdsAccountsList(c, p) }
	}
	a2Mark(c, p, hdsAccountsAnchor, sRowOf(c.Key("agent-accounts"), p, row))
	if sCap == nil {
		a.hdsAccountDialog(c, p)
		a.hdsAccountRemoveDialog(c, p)
	}
}

// hdsAccountsList is a line for each: whose, its name, who is signed in.
func (a *App) hdsAccountsList(c *ui.Context, p *theme.Palette) {
	s, T := &a.hds.accounts, i18n.T
	ui.Column(c.Key("hds-accounts")).Children(func() {
		for _, x := range s.got.Accounts {
			ui.Row(c.Key("hds-account-" + x.ID)).MinHeight(30).AlignItems(ui.Center).Gap(8.125).Children(func() {
				hdsAgentMark(c, p, x.Agent, false, false)
				ui.Text(c, x.Name).Grow(1).Shrink(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).
					TextAlign(ui.Start).MaxLines(1).Ellipsis("…").Tooltip(x.Dir)
				who := x.Email
				if !x.SignedIn {
					who = T("settings.general.accountSignsIn", "Signs in with its first chat")
				}
				if who != "" {
					ui.Text(c, who).Shrink(1).MinWidth(0).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).SingleLine().Ellipsis("…")
				}
				ui.Row(c.Key("do")).Gap(1.625).Shrink(0).Children(func() {
					if sIconButton(c, p, hdsIPencil, T("settings.general.renameAccount", "Rename account"), 24, 24).Clicked() {
						s.open, s.edit, s.agent, s.name, s.dir, s.err = true, x.ID, x.Agent, x.Name, x.Dir, ""
					}
					if sIconButton(c, p, hdsITrash2, T("settings.general.removeAccount", "Remove account"), 24, 24).Clicked() {
						s.removing, s.remove = true, x
					}
				})
			})
		}
	})
}

// hdsAccountWhy words a refusal.
func hdsAccountWhy(err error) string {
	var e *api.AccountError
	if errors.As(err, &e) {
		switch e.Code {
		case "account_taken":
			return i18n.T("settings.general.accountTaken", "That folder is already another account's.")
		case "account_folder":
			return i18n.T("settings.general.accountFolder", "That folder can't be used. Give the full path of a folder just for this account.")
		}
	}
	return err.Error()
}

func (a *App) hdsAccountDialog(c *ui.Context, p *theme.Palette) {
	s, T := &a.hds.accounts, i18n.T
	cancel := func() {
		if !s.busy {
			s.open = false
		}
	}
	save := func() {
		name, client := strings.TrimSpace(s.name), a.client
		if name == "" || s.busy || !s.open || client == nil {
			return
		}
		edit, agent, dir := s.edit, s.agent, strings.TrimSpace(s.dir)
		s.busy, s.err = true, ""
		go func() {
			ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
			defer stop()
			var err error
			if edit != "" {
				_, err = client.RenameAgentAccount(ctx, edit, name)
			} else {
				_, err = client.AddAgentAccount(ctx, agent, name, dir)
			}
			a.update(func() {
				s.busy = false
				if s.of != client {
					return
				}
				if err != nil {
					s.err = hdsAccountWhy(err)
					return
				}
				s.open, s.asking = false, false
				a.hdsAccountsAsk(true)
			})
		}()
	}
	title, do := T("settings.general.addAccountTitle", "Add an account"), T("herdr.add.add", "Add")
	if s.edit != "" {
		title, do = T("settings.general.renameAccount", "Rename account"), T("common.save", "Save")
	}
	label := func(t string) { g4Text(c, t, textXs, 13, 500, p.Foreground) }
	msgDialog(c, p, "hds-account", &s.pres, s.open, cancel, 400, func() {
		g4DlgHeader(c, p, title, "")
		ui.Column(c).Gap(11.375).Padding(sgStep6, sgStep16).Children(func() {
			if s.edit == "" {
				ui.Row(c.Key("agents")).Gap(4.875).Children(func() {
					for _, k := range hdsAccountKinds {
						if hdsChip(c, p, "agent:"+string(k), herdr.ChatPane{Agent: string(k)}.AgentName(), s.agent == string(k)).Clicked() && s.agent != string(k) {
							s.agent, s.err = string(k), ""
						}
					}
				})
			}
			ui.Column(c.Key("name")).Gap(4.875).Children(func() {
				label(T("herdr.add.name", "Name"))
				in := g3Input(c.Key("in"), p, &s.name, T("settings.general.accountNamePlaceholder", "Work"))
				if r := []rune(s.name); len(r) > 40 {
					s.name = string(r[:40])
				}
				if s.pres.entering {
					in.Focus()
				}
				if in.Submitted() {
					save()
				}
			})
			if s.edit == "" {
				a.hdsAccountFolder(c, p, label, save)
			}
			if s.err != "" {
				g4Xs(c, s.err, p.Destructive).TextAlign(ui.Start)
			}
		})
		g4DlgFooter(c, func() {
			if g4Btn(c, p, g4B{v: g4Outline, label: T("common.cancel", "Cancel"), disabled: s.busy}).Clicked() {
				cancel()
			}
			if g4Btn(c, p, g4B{v: g4Primary, label: do, disabled: s.busy || strings.TrimSpace(s.name) == ""}).Clicked() {
				save()
			}
		})
	})
}

// hdsAccountFolder is the Add dialog's Advanced: the folder. Empty makes
// one; the ones offered already hold a login.
func (a *App) hdsAccountFolder(c *ui.Context, p *theme.Palette, label func(string), save func()) {
	s, T := &a.hds.accounts, i18n.T
	var found []api.AgentAccount
	for _, x := range s.got.Found {
		if x.Agent == s.agent {
			found = append(found, x)
		}
	}
	if len(found) > 0 {
		ui.Column(c.Key("found")).Gap(4.875).Children(func() {
			label(T("settings.general.accountsFound", "Already signed in on this computer"))
			ui.Row(c.Key("chips")).Gap(4.875).Wrap().Children(func() {
				for _, x := range found {
					on := s.dir == x.Dir
					if !hdsChip(c, p, "found:"+x.Dir, x.Name, on).Clicked() {
						continue
					}
					s.err = ""
					if on {
						s.dir = ""
						continue
					}
					if n := strings.TrimSpace(s.name); n == "" || slices.ContainsFunc(found, func(y api.AgentAccount) bool { return y.Name == n }) {
						s.name = x.Name
					}
					s.dir = x.Dir
				}
			})
		})
	}
	ui.Column(c.Key("advanced")).Gap(6.5).Children(func() {
		b := ui.ButtonBase(c.Key("toggle")).Gap(4.875).AlignItems(ui.Center).AlignSelf(ui.Start).Label(T("settings.advanced.title", "Advanced"))
		fg := p.MutedForeground
		if b.Hovered() || s.advanced {
			fg = p.Foreground
		}
		deg := float32(-90)
		if s.advanced {
			deg = 0
		}
		deg = b.AnimateWith(advChevKey{}, deg, hoverDuration, a2PulseEase)
		b.Children(func() {
			ui.Icon(c, siChevronDown).Size(11.375, 11.375).TextColor(fg).Rotate(deg)
			ui.Text(c, T("settings.advanced.title", "Advanced")).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
		})
		if b.Clicked() {
			s.advanced = !s.advanced
		}
		if s.advanced {
			ui.Column(c.Key("folder")).Gap(4.875).Children(func() {
				label(T("settings.general.accountDir", "Folder"))
				ph := "~/." + s.agent + "-work"
				in := g3Input(c.Key("in"), p, &s.dir, ph)
				in.Font(theme.FontMono).FontSize(textXs)
				if in.Changed() {
					s.err = ""
				}
				if in.Submitted() {
					save()
				}
			})
		}
	})
}

func (a *App) hdsAccountRemoveDialog(c *ui.Context, p *theme.Palette) {
	s, T := &a.hds.accounts, i18n.T
	cancel := func() { s.removing = false }
	g3AlertDialog(c, p, "hds-account-remove", &s.removePres, s.removing, cancel,
		T("settings.general.removeAccountTitle", "Remove {{name}}?", "name", s.remove.Name),
		T("settings.general.removeAccountDescription", "Its folder stays on the computer, with its login and chats."), func() {
			if g3AlertButton(c.Key("cancel"), p, false, T("common.cancel", "Cancel")).Clicked() && s.removing {
				cancel()
			}
			if g3AlertButton(c.Key("ok"), p, true, T("common.remove", "Remove")).Clicked() && s.removing {
				s.removing = false
				id, client := s.remove.ID, a.client
				if client == nil {
					return
				}
				go func() {
					ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
					defer stop()
					err := client.RemoveAgentAccount(ctx, id)
					a.update(func() {
						if err != nil {
							a.pushToast(toastError, hdsAccountWhy(err), "")
						}
						s.asking = false
						a.hdsAccountsAsk(true)
					})
				}()
			}
		})
}
