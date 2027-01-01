package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Secrets section (SecretsSettings.tsx): the write-only token store.
// It lists the secrets' metadata, toggles env injection, adds, updates
// and deletes them through /api/secrets; no value is ever read back.

func init() { settingsPages["secrets"] = (*App).settingsSecrets }

type secSState struct {
	list            []api.SecretMeta
	loaded, loading bool

	dlgOpen bool
	dlgPres presence
	editing string // "" while adding
	name    string
	value   string
	show    bool // the value unmasked (ux23_reveal.go)
	note    string
	env     bool
	saving  bool

	del     string // the secret the delete alert is about
	delOpen bool
	delPres presence
}

const (
	secSDlgKey = "secS-dialog"
	secSDelKey = "secS-delete"
	secSAmber  = "#b08a5b" // a quiet amber
)

func (a *App) secSLoad(st *secSState) {
	if a.client == nil {
		return
	}
	st.loading = true
	client := a.client
	go func() {
		list, err := client.Secrets(a.ctx)
		a.update(func() {
			st.loading, st.loaded = false, true
			if err == nil {
				st.list = list
			}
		})
	}()
}

func (a *App) settingsSecrets(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	st := pageState[secSState](&a.sw, "secrets")
	if !st.loaded && !st.loading {
		a.secSLoad(st)
	}
	count := ""
	if len(st.list) > 0 {
		count = strconv.Itoa(len(st.list))
	}
	sgStack(c, func() {
		sGroupActs(c, p, T("settings.secrets.title", "Secrets"), count, func() {
			if sActText(c.Key("secS-add"), p, btnGhost, siSecPlus, T("settings.secrets.add", "Add secret"), false) {
				st.editing, st.name, st.value, st.note, st.env, st.show = "", "", "", "", true, false
				st.dlgOpen = true
			}
		}, func() {
			switch {
			case !st.loaded && len(st.list) == 0 && a.client != nil:
				sLoadingRow(c, p)
			case len(st.list) == 0:
				sEmptyRow(c, p, T("settings.secrets.empty", "No secrets yet"),
					T("settings.secrets.emptyHint", "Tokens agents can use as $NAME. Alma never shows them again."))
			}
			for i := range st.list {
				a.secSRow(c, p, st, st.list[i])
			}
		})
	})
	a.secSDialog(c, p, st)
	a.secSDelete(c, p, st)
	a.dataSToaster(c, p)
}

// secSRow is a secret: its name over its note, and whether agents' shells
// get it.
func (a *App) secSRow(c *ui.Context, p *theme.Palette, st *secSState, s api.SecretMeta) {
	T := i18n.T
	note := ""
	if s.Note != nil {
		note = *s.Note
	}
	sItemRow(c, p, "secS-row-"+s.Name, sItem{
		icon: siSec16KeyRound, name: s.Name, nameMono: true, sub: note,
		badges: func() {
			if !s.Encrypted {
				ui.Icon(c, siSecShieldAlert).Size(12, 12).TextColor(ui.Hex(secSAmber)).
					Tooltip(T("settings.secrets.unencrypted", ""))
			}
		},
		acts: func(op float32) {
			if sItemAct(c, p, siSecPencil, T("settings.secrets.update", "Update value"), op) {
				st.editing, st.name, st.value, st.note, st.env, st.show = s.Name, s.Name, "", note, s.Env, false
				st.dlgOpen = true
			}
			if sItemDel(c, p, siSecTrash2, T("settings.secrets.delete", "Delete"), op) {
				st.del, st.delOpen = s.Name, true
			}
			ui.Box(c).Padding(0, sgStep6).Tooltip(T("settings.secrets.envInject", "Inject into agent shells")).Children(func() {
				if sSwitch(c, p, T("settings.secrets.envInject", "Inject into agent shells"), s.Env) {
					a.secSToggleEnv(st, s.Name, !s.Env)
				}
			})
		},
	})
}

func (a *App) secSToggleEnv(st *secSState, name string, next bool) {
	for i := range st.list {
		if st.list[i].Name == name {
			st.list[i].Env = next // optimistic, as the switch flips at once
		}
	}
	client := a.client
	if client == nil {
		return
	}
	go func() {
		err := client.UpdateSecretMeta(a.ctx, name, map[string]any{"env": next})
		a.update(func() {
			if err != nil {
				a.dataSToast(toastError, d6ErrText(err))
			}
			a.secSLoad(st)
		})
	}()
}

func (a *App) secSDialog(c *ui.Context, p *theme.Palette, st *secSState) {
	T := i18n.T
	title := st.editing
	if title == "" {
		title = T("settings.secrets.add", "Add secret")
	}
	canSave := st.editing != "" || (strings.TrimSpace(st.name) != "" && st.value != "")
	closeDlg := func() { st.dlgOpen = false }
	_, _, fg, _, _ := dataSDlgColors(p)
	a.dataSDialog(c, p, secSDlgKey, &st.dlgPres, st.dlgOpen, 364, title, "", closeDlg,
		func() {
			ui.Column(c).Padding(0, sgDialogPad).Gap(sgStackY).Children(func() {
				if st.editing == "" {
					ui.Column(c).Gap(sgStep4).Children(func() {
						dataSDlgLabel(c, p, T("settings.secrets.name", "Name"))
						in := dataSInput(c, p, "secS-name", &st.name, T("settings.secrets.namePlaceholder", "GH_TOKEN"), fg).
							Font(theme.FontMono).AutoFocus()
						if in.Changed() {
							st.name = strings.ToUpper(st.name)
						}
						ui.Text(c, T("settings.secrets.nameHint", "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					})
				}
				ui.Column(c).Gap(sgStep4).Children(func() {
					dataSDlgLabel(c, p, T("settings.secrets.value", "Value"))
					ui.Row(c).Gap(sgStep6).AlignItems(ui.Center).Children(func() {
						in := ux23Mask(dataSInput(c, p, "secS-value", &st.value, T("settings.secrets.valuePlaceholder", "Paste the token…"), fg), st.show).Grow(1).MinWidth(0)
						if st.editing != "" {
							in.AutoFocus()
						}
						ux23Reveal(c, p, &st.show, swControlH)
					})
				})
				ui.Column(c).Gap(sgStep4).Children(func() {
					dataSDlgLabel(c, p, T("settings.secrets.note", "Note"))
					dataSInput(c, p, "secS-note", &st.note, T("settings.secrets.notePlaceholder", ""), fg)
				})
				ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(sgStep12).Children(func() {
					ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(sgTextY).Children(func() {
						ui.Text(c, T("settings.secrets.envInject", "Inject into agent shells")).FontSize(textSm).LineHeight(lhSm).TextColor(fg)
						ui.Text(c, T("settings.secrets.envInjectHint", "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					})
					if sSwitch(c, p, T("settings.secrets.envInject", "Inject into agent shells"), st.env) {
						st.env = !st.env
					}
				})
			})
		},
		func() {
			if sButton(c, p, btnOutline, T("settings.secrets.cancel", "Cancel"), false).Clicked() && st.dlgOpen {
				closeDlg()
			}
			if sButton(c, p, btnPrimary, T("settings.secrets.save", "Save"), !canSave || st.saving).Clicked() && st.dlgOpen && canSave && !st.saving {
				a.secSSave(st)
			}
		})
}

func (a *App) secSSave(st *secSState) {
	name := strings.TrimSpace(st.name)
	if name == "" || a.client == nil {
		return
	}
	value, editing, env := st.value, st.editing, st.env
	var note *string
	if n := strings.TrimSpace(st.note); n != "" {
		note = &n
	}
	if value == "" && editing == "" {
		return // adding needs a value; Save is disabled then
	}
	st.saving = true
	client := a.client
	go func() {
		var err error
		if value != "" {
			err = client.SetSecret(a.ctx, name, value, note, env)
		} else {
			err = client.UpdateSecretMeta(a.ctx, editing, map[string]any{"note": note, "env": env})
		}
		a.update(func() {
			st.saving = false
			if err != nil {
				a.dataSToast(toastError, d6ErrText(err))
				return
			}
			a.dataSToast(toastSuccess, i18n.T("settings.secrets.saved", "Secret saved"))
			st.dlgOpen = false
			a.secSLoad(st)
		})
	}()
}

func (a *App) secSDelete(c *ui.Context, p *theme.Palette, st *secSState) {
	T := i18n.T
	body := T("settings.secrets.deleteBody", "{{name}} will be removed. Commands that rely on ${{name}} will stop working.", "name", st.del)
	if a.dataSAlert(c, p, secSDelKey, &st.delPres, st.delOpen, T("settings.secrets.deleteTitle", "Delete secret?"), body,
		T("settings.secrets.cancel", "Cancel"), T("settings.secrets.delete", "Delete"), func() { st.delOpen = false }) {
		name := st.del
		client := a.client
		if client == nil {
			return
		}
		go func() {
			err := client.DeleteSecret(a.ctx, name)
			a.update(func() {
				if err != nil {
					a.dataSToast(toastError, d6ErrText(err))
					return
				}
				a.dataSToast(toastSuccess, T("settings.secrets.deleted", "Secret deleted"))
				st.delOpen = false
				a.secSLoad(st)
			})
		}()
	}
}
