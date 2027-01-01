package app

// HerdrDialogs' AddComputerDialog (origin src/components/herdr/
// HerdrDialogs.tsx): add a computer from the pairing link its Alma shows
// in Settings › Remote Access › Advanced, or one ssh reaches
// (hds_machines.go); and Computers, the dialog that opens, renames and
// forgets remembered ones.

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdmState is the two dialogs' state.
type hdmState struct {
	adding           bool
	addPres          presence
	addLink, addName string
	addBusy          bool
	addErr           string
	// addNote is what is being done, or what the dialog offers next.
	addNote string
	// addHosts are ~/.ssh/config's names, addInstall the ssh computer that
	// has no Herdr Core yet (addUpdate: too old a one), which Add then
	// installs there.
	addHosts   []string
	addInstall string
	addUpdate  bool
	// addSign is the ssh computer that lets this one in only after more is
	// said: its password (addAsk), and that addKey, its key, is the right
	// one, when it is new here.
	addSign           string
	addAsk            bool
	addPass           string
	addKey, addKeyFor string
	addFocus          bool // the password field takes the focus

	managing   bool
	managePres presence
	// manageFrom is the chip Computers opened from: "hds" or "rc".
	manageFrom string
	// The computer being renamed, its name as edited, and whether its
	// field had the focus last frame.
	renaming    string
	renameText  string
	renameFocus bool

	forgetting bool
	forgetHost herdr.Host
	forgetSSH  string // the ssh computer asked about instead of forgetHost
	forgetPres presence
}

// hdmOpenAdd opens Add computer, emptied (the dialog's open effect).
func (a *App) hdmOpenAdd() {
	m := &a.hds.hdm
	m.adding = true
	m.addLink, m.addName, m.addErr, m.addBusy = "", "", "", false
	m.addNote, m.addInstall = "", ""
	m.dropSign()
	a.hdmLoadHosts()
}

// dropSign forgets what the ssh computer typed before asked for.
func (m *hdmState) dropSign() {
	m.addSign, m.addAsk, m.addPass, m.addKey, m.addKeyFor = "", false, "", "", ""
}

func (a *App) hdmDialogs(c *ui.Context, p *theme.Palette, sel hdsSel) {
	a.hdmAddDialog(c, p)
	a.hdmForgetDialog(c, p)
}

// hdmAddDialog is AddComputerDialog (max-w-[460px]).
func (a *App) hdmAddDialog(c *ui.Context, p *theme.Palette) {
	m := &a.hds.hdm
	cancel := func() {
		if !m.addBusy {
			m.adding, m.addPass = false, ""
		}
	}
	ready := func() bool {
		link := strings.TrimSpace(m.addLink)
		return link != "" && !m.addBusy && !(m.addAsk && m.addSign == link && m.addPass == "")
	}
	add := func() {
		if !ready() {
			return
		}
		link := strings.TrimSpace(m.addLink)
		name := strings.TrimSpace(m.addName)
		reg := a.hds.reg
		if !hdmIsLink(link) {
			a.hdmAddMachine(link, name)
			return
		}
		if reg != nil && !reg.State().CanRemember {
			m.addErr = i18n.T("herdr.host.noKeychain", "This computer can't store keys safely, so it can't remember other computers.")
			return
		}
		m.addBusy, m.addErr, m.addInstall = true, "", ""
		m.addNote = i18n.T("herdr.add.checking", "Checking the link…")
		go func() {
			h, err := hdmAdd(a.ctx, link, name)
			if err == nil && reg != nil {
				reg.Refresh()
			}
			a.update(func() {
				m.addBusy, m.addNote = false, ""
				if err != nil {
					m.addErr = err.Error()
					return
				}
				m.adding = false
				if a.rc.forChat { // added from the Alma side: its chat shows (rc_host.go)
					a.rc.forChat = false
					a.rcSelect(h.ID)
					return
				}
				if reg != nil {
					reg.Select(h.ID)
				}
				a.rcFollow(h.ID)
				a.navigate("/agents")
			})
		}()
	}
	label := func(t string) {
		g4Text(c, t, textXs, 13, 500, p.Foreground)
	}
	msgDialog(c, p, "hdm-add", &m.addPres, m.adding, cancel, 460, func() {
		g4DlgHeader(c, p, i18n.T("herdr.add.title", "Add a computer"),
			i18n.T("herdr.add.description", "Paste the pairing link from Settings › Remote access › Advanced in Alma there, or type a computer you can SSH to."))
		ui.Column(c).Gap(11.375).Padding(sgStep6, sgStep16).Children(func() {
			ui.Column(c).Gap(4.875).Children(func() {
				label(i18n.T("herdr.add.link", "Pairing link or SSH host"))
				in := g3Input(c.Key("link"), p, &m.addLink, i18n.T("herdr.add.linkPlaceholder", "alma://connect?… or user@host"))
				in.Font(theme.FontMono).FontSize(textXs)
				if m.addPres.entering {
					in.Focus()
				}
				if in.Submitted() {
					add()
				}
				if in.Changed() { // about the one typed before
					m.addErr = ""
					if m.addInstall != "" || m.addSign != "" {
						m.addInstall, m.addNote = "", ""
						m.dropSign()
					}
				}
				if hosts := a.hdmOffered(); len(hosts) > 0 && strings.TrimSpace(m.addLink) == "" {
					ui.Row(c.Key("hosts")).Gap(4.875).Wrap().Children(func() {
						for _, h := range hosts {
							if hdsChip(c, p, "host:"+h, h, false).Clicked() {
								m.addLink, m.addErr = h, ""
							}
						}
					})
				}
			})
			if m.addAsk {
				ui.Column(c).Gap(4.875).Children(func() {
					label(i18n.T("herdr.add.password", "Password"))
					in := g3Input(c.Key("password"), p, &m.addPass, "").Password()
					in.Label(i18n.T("herdr.add.password", "Password"))
					if m.addFocus {
						in.Focus()
						m.addFocus = false
					}
					if in.Submitted() {
						add()
					}
					if in.Changed() {
						m.addErr = ""
					}
					g4Xs(c, i18n.T("herdr.add.passwordOnce", "Used once, to put this computer's SSH key on {{name}}. Alma doesn't keep it.", "name", m.addSign), p.MutedForeground).TextAlign(ui.Start)
				})
			}
			if m.addKey != "" {
				ui.Column(c).Gap(3.25).Children(func() {
					g4Xs(c, i18n.T("herdr.add.newKey", "First connection to {{name}}. Its key:", "name", m.addKeyFor), p.MutedForeground).TextAlign(ui.Start)
					g4Xs(c, m.addKey, p.Foreground).Font(theme.FontMono).TextAlign(ui.Start)
				})
			}
			ui.Column(c).Gap(4.875).Children(func() {
				ui.Row(c).Gap(3.25).Children(func() {
					label(i18n.T("herdr.add.name", "Name"))
					g4Text(c, "· "+i18n.T("herdr.add.optional", "optional"), textXs, 13, 0, p.MutedForeground)
				})
				if in := g3Input(c.Key("name"), p, &m.addName, "studio-mac"); in.Submitted() {
					add()
				}
			})
			if m.addNote != "" || m.addErr != "" {
				fg, text := p.MutedForeground, m.addNote
				if m.addErr != "" {
					fg, text = p.Destructive, m.addErr
				}
				ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
					if m.addBusy {
						ic := ui.Icon(c, hdsILoader2).Size(11.375, 11.375).TextColor(fg).Shrink(0)
						ic.TransformOrigin(.5, .5).Spinning("spin", time.Second)
					}
					g4Xs(c, text, fg).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start)
				})
			}
		})
		g4DlgFooter(c, func() {
			if g4Btn(c, p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel"), disabled: m.addBusy}).Clicked() {
				cancel()
			}
			do := i18n.T("herdr.add.add", "Add")
			if m.addInstall != "" {
				do = i18n.T("herdr.add.installAdd", "Install and add")
				if m.addUpdate {
					do = i18n.T("herdr.add.updateAdd", "Update and add")
				}
			} else if m.addAsk {
				do = i18n.T("herdr.add.signInAdd", "Sign in and add")
			} else if m.addKey != "" {
				do = i18n.T("herdr.add.trustAdd", "Trust and add")
			}
			if g4Btn(c, p, g4B{v: g4Primary, label: do, disabled: !ready()}).Clicked() {
				add()
			}
		})
	})
}

// hdmManage is Manage computers…: a modal dialog, centred over a dimmed,
// inert window (msgDialog: Escape or a press on the backdrop closes it,
// Tab stays inside), opened from the computer chip's menu ("hds", herdr's
// sidebar, or "rc", the Alma side). Inside: the title, a 44pt row per
// remembered computer — its name as text, how it is reached under it —
// and Done. A press on a row opens that computer and closes the dialog;
// its context menu renames it in place or forgets it; the trash shows
// while the pointer is on the row, and forgetting asks first. This
// computer is not in it (it can't be forgotten); with no other computer
// the chip's menu has no Manage item, and forgetting the last one closes
// the dialog.
//
// It was a 480pt dialog whose names were always-there text fields
// (a form), then a popover under the chip (2026-11-30); it is a dialog
// again, styled as one.
func (a *App) hdmManage(c *ui.Context, p *theme.Palette, from string, hosts []herdr.Host, pick func(id string)) {
	m := &a.hds.hdm
	if m.manageFrom != from {
		return
	}
	var remote []herdr.Host
	for _, h := range hosts {
		if h.Remote {
			remote = append(remote, h)
		}
	}
	machines := a.hdsMachinesOf(a.hdsLocal())
	if m.managing && len(remote)+len(machines) == 0 && !m.forgetting {
		m.managing = false // the last other computer is gone: nothing to list
	}
	closeIt := func() {
		if m.renaming != "" {
			m.renaming = "" // Escape while renaming puts the name back
			return
		}
		m.managing = false
	}
	msgDialog(c, p, "hdm-manage", &m.managePres, m.managing, closeIt, hdmManageW, func() {
		ui.Column(c.Key("hdm-manage")).FillWidth().Padding(hdmManagePad).Gap(12).Children(func() {
			ui.Text(c, i18n.T("herdr.manage.title", "Computers")).FillWidth().FontSize(17).FontWeight(600).
				LineHeight(22.0 / 17).TextAlign(ui.Start)
			// The rows' hover fill reaches 8pt past the text on both sides,
			// so the icon lines up with the title.
			ui.Column(c.Key("rows")).Width(hdmManageW-2-2*hdmManagePad+16).Margin(0, -8).Children(func() {
				for i := range remote {
					a.hdmComputerRow(c, p, remote[i], pick)
				}
				for _, v := range machines {
					a.hdmMachineRow(c, p, v)
				}
			})
			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				done := g4Btn(c.Key("done"), p, g4B{v: g4Outline, label: i18n.T("herdr.manage.done", "Done"), h: 28, fs: 13, px: 12})
				if done.Clicked() && m.managing {
					m.managing = false
				}
			})
		})
	})
	if !m.managing {
		m.renaming = ""
	}
}

// hdmManageW is the Computers dialog's width, hdmManagePad its padding.
const (
	hdmManageW   = 340
	hdmManagePad = 16
)

// hdmComputerRow is a computer Alma is paired with, in Computers.
func (a *App) hdmComputerRow(c *ui.Context, p *theme.Palette, h herdr.Host, pick func(id string)) {
	m := &a.hds.hdm
	a.hdmRow(c, p, hdmRowOf{
		id: h.ID, name: hdsHostName(&h), label: h.Label,
		line: func() { hdsRouteLine(c, p, &h) },
		save: func(next string) {
			id, reg := h.ID, a.hds.reg
			go func() {
				_ = hoStoreFn().hdmRename(id, next)
				if reg != nil {
					reg.Refresh()
				}
			}()
		},
		open:   func() { pick(h.ID) },
		forget: func() { m.forgetting, m.forgetHost, m.forgetSSH = true, h, "" },
	})
}

// hdmRowOf is a row of Computers: its name as shown and as edited, the line
// under it, and what is done to it.
type hdmRowOf struct {
	id, name, label string
	line            func()
	save            func(next string)
	open, forget    func()
}

// hdmRow is a computer in Computers: 44pt, the whole row a button that
// opens it, the name text until Rename… makes it a field (saved on Enter or
// blur, put back when empty).
func (a *App) hdmRow(c *ui.Context, p *theme.Palette, o hdmRowOf) {
	m := &a.hds.hdm
	editing := m.renaming == o.id
	save := func(next string) {
		if next = strings.TrimSpace(next); next != "" && next != o.label {
			o.save(next)
		}
	}
	name := o.name
	row := ui.ButtonBase(c.Key("row-"+o.id)).FillWidth().Height(44).Padding(0, 4, 0, 8).Gap(10).Radius(radiusMd).AlignItems(ui.Center).
		Label(name)
	hover := row.Hovered() && !editing
	if hover {
		row.Background(p.Foreground.Alpha(0.06))
	}
	row.Transition(colorFade(hoverDuration))
	row.ContextMenu(func(mn *ui.Menu) {
		if mn.Item(i18n.T("herdr.manage.rename", "Rename…")).Chosen() {
			m.renaming, m.renameText, m.renameFocus = o.id, o.label, false
		}
		mn.Separator()
		if mn.Item(i18n.T("herdr.manage.forgetMenu", "Forget…")).Chosen() {
			o.forget()
		}
	})
	row.Children(func() {
		ui.Icon(c, hdsIMonitor).Size(16, 16).Shrink(0).TextColor(p.MutedForeground)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
			if !editing {
				ui.Text(c, name).FontSize(13).LineHeight(16.0 / 13).TextColor(p.Foreground).TextAlign(ui.Start).
					MaxLines(1).Ellipsis("…")
			} else {
				in := ui.TextInputBase(c.Key("name-"+o.id), &m.renameText).Height(18).Margin(-1, -4).Padding(0, 4).Radius(radiusSm).
					FontSize(13).TextColor(p.Foreground).Background(p.Muted).Border(1, p.Ring.Alpha(.5)).
					Label(i18n.T("herdr.manage.name", "Name")).FillWidth()
				focused := in.Focused()
				if !m.renameFocus && !focused {
					in.Focus()
				}
				if in.Submitted() || (m.renameFocus && !focused) {
					save(m.renameText)
					m.renaming = ""
				}
				m.renameFocus = focused
			}
			o.line()
		})
		// The trash, there while the pointer is on the row.
		forget := i18n.T("herdr.manage.forget", "Forget")
		b := g4Btn(c.Key("forget-"+o.id), p, g4B{v: g4Ghost, sm: true, icon: hdsITrash2, iconSize: 13, px: 6, iconOnly: true, tip: forget})
		// Also there while the row or the trash has the keyboard focus, so
		// Tab never lands on an invisible button.
		keyed := !editing && (row.FocusVisible() || b.Focused())
		show := float32(0)
		if hover || keyed {
			show = 1
		}
		b.Opacity(fadeValue(b, "show", show, hoverDuration))
		if b.Clicked() && (hover || keyed) {
			o.forget()
		}
	})
	if row.Clicked() && !editing && !m.forgetting && m.managing {
		m.managing = false
		o.open()
	}
}

// hdmForgetDialog is the Forget AlertDialog over Computers, built after
// it so it sits on top and Escape closes it first.
func (a *App) hdmForgetDialog(c *ui.Context, p *theme.Palette) {
	m := &a.hds.hdm
	h, ssh := m.forgetHost, m.forgetSSH
	name, desc := h.Label, i18n.T("herdr.manage.forgetDescription", "You'll need its pairing link to add it again.")
	if ssh != "" {
		name, desc = ssh, i18n.T("herdr.manage.forgetSSH", "What runs there goes on.")
	}
	cancel := func() { m.forgetting = false }
	g3AlertDialog(c, p, "hdm-forget", &m.forgetPres, m.forgetting, cancel,
		i18n.T("herdr.manage.forgetTitle", "Forget {{name}}?", "name", name), desc, func() {
			if g3AlertButton(c.Key("cancel"), p, false, i18n.T("common.cancel", "Cancel")).Clicked() && m.forgetting {
				cancel()
			}
			if g3AlertButton(c.Key("ok"), p, true, i18n.T("herdr.manage.forget", "Forget")).Clicked() && m.forgetting {
				m.forgetting = false
				if ssh != "" {
					a.hdmForgetMachine(ssh)
					return
				}
				id, reg := h.ID, a.hds.reg
				go func() {
					hdmForget(id)
					_ = hoStoreFn().forget(id)
					if reg != nil {
						reg.Refresh()
					}
				}()
			}
		})
}
