package app

// The project-handoff block of Remote Access settings
// (MobileRelaySettings.tsx, {window.almaRemoteHandoff && …}): saved hosts
// (Open / Forget), the pairing-link field with an optional name, "Open
// project handoff", and the security note. A host opens in this window's
// native chat (rc_open.go). Errors go to the page's shared error line
// (mobileRelayState.err), as setError does.

import (
	"errors"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type hoState struct {
	asked      bool
	hosts      []hoHost
	canRemem   bool
	link       string
	label      string
	busy       bool
	openingID  string
	hostsGen   int
	rememberOK bool // canRemember answered
}

// hoStoreFn is the store the block uses (tests swap it).
var hoStoreFn = hoHosts

// hoRefresh is refreshSavedHosts (and the canRemember SWR, once).
func (a *App) hoRefresh(st *hoState) {
	st.hostsGen++
	gen := st.hostsGen
	ask := !st.rememberOK
	go func() {
		s := hoStoreFn()
		hosts := s.list()
		can := st.canRemem
		if ask {
			can = s.canRemember()
		}
		a.update(func() {
			if gen == st.hostsGen {
				st.hosts = hosts
			}
			st.canRemem, st.rememberOK = can, true
		})
	}()
}

// hoSettingsBlock is the other computers this one opens, folded on the
// Remote access page until one is remembered: most people pair a phone here
// and never hand a project off.
func (a *App) hoSettingsBlock(c *ui.Context, p *theme.Palette, mr *mobileRelayState) {
	st := pageState[hoState](&a.sw, "handoff")
	if !st.asked {
		st.asked = true
		a.hoRefresh(st)
	}
	T := i18n.T
	sFold(c, p, "handoff", T("remoteHandoff.title", "Continue projects on another computer"), nil, len(st.hosts) > 0, func() {
		for _, h := range st.hosts {
			a.hoHostRow(c, p, st, mr, h)
		}
		add := sRowSpec{
			title: T("remoteHandoff.add", "Add a computer"),
			desc:  T("remoteHandoff.description", "Paste the pairing link from its Remote access page, under Advanced. Its projects and chats open here while it is on. The link is a key to that computer, so don't share it."),
		}
		if mr.errHo {
			add.alert = mr.err
		}
		add.below = func() {
			ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
				ph := T("remoteHandoff.placeholder", "Pairing link")
				g5Input(c.Key("ho-link"), p, &st.link, ph).Password().Label(ph).Grow(1)
				lph := T("remoteHandoff.labelPlaceholder", "Name (optional)")
				g5Input(c.Key("ho-label"), p, &st.label, lph).Label(lph).Width(160).Shrink(1)
				if t := hoTruncate(st.label, hoMaxLabel); t != st.label { // maxLength={60}
					st.label = t
				}
				_, valid := hoParsePairing(st.link)
				icon := (*ui.SVG)(nil)
				if st.busy {
					icon = hoLoaderCircle
				}
				if sButtonIcon(c.Key("ho-connect"), p, btnPrimary, icon, st.busy, T("remoteHandoff.connect", "Connect"), st.busy || !valid).Shrink(0).Clicked() &&
					!st.busy && valid {
					a.hoConnect(st, mr)
				}
			})
		}
		sRowOf(c.Key("ho-add"), p, add)
		a.gd1RemoteLaunchFields(c, p, len(st.hosts))
	})
}

// hoConnect is the Open project handoff click: prove the link reaches an
// Alma with herdr, remember it (the native chat opens only remembered
// computers), then show its chat in this window (rc_open.go). A broken
// link is never saved.
func (a *App) hoConnect(st *hoState, mr *mobileRelayState) {
	st.busy, mr.err, mr.errHo = true, "", true
	link, label := st.link, st.label
	go func() {
		err := a.hoConnectOpen(link, label)
		a.update(func() {
			st.busy = false
			a.hoRefresh(st)
			if err != nil {
				mr.err = err.Error()
				return
			}
			st.link, st.label = "", ""
		})
	}()
}

// hoConnectOpen remembers link and opens it. It blocks; not on the UI
// thread.
func (a *App) hoConnectOpen(link, label string) error {
	if !hoStoreFn().canRemember() {
		return errors.New(i18n.T("remoteHandoff.cannotRemember", "This computer can't keep the pairing link: the system keychain is unavailable."))
	}
	h, err := hoConnectAdd(a.ctx, link, label)
	if err != nil {
		return err
	}
	if reg := a.rcRoot().hds.reg; reg != nil {
		reg.Refresh()
	}
	if !a.rcOpenHostWait(h.ID) {
		return errors.New(gd1LaunchCopy(gd1Locale()).chatUnavailable)
	}
	return nil
}

// hoConnectAdd is hdmAdd (tests swap it).
var hoConnectAdd = hdmAdd

// hoHostRow is one remembered computer: Open (a spinner while it answers)
// and a trash can that forgets it.
func (a *App) hoHostRow(c *ui.Context, p *theme.Palette, st *hoState, mr *mobileRelayState, h hoHost) {
	T := i18n.T
	sItemRow(c, p, "ho-host-"+h.ID, sItem{
		name: h.Label,
		sub:  h.RelayHost,
		tail: func() {
			icon := (*ui.SVG)(nil)
			if st.openingID == h.ID {
				icon = hoLoaderCircle
			}
			if sButtonIcon(c.Key("open"), p, btnOutlineSm, icon, icon != nil, T("remoteHandoff.open", "Open"), st.openingID != "").Clicked() && st.openingID == "" {
				a.hoOpenSaved(st, mr, h.ID)
			}
		},
		acts: func(op float32) {
			if !sItemDel(c.Key("forget"), p, siWsTrash2, T("remoteHandoff.forget", "Forget this computer"), op) {
				return
			}
			id := h.ID
			go func() {
				hdmForget(id)
				_ = hoStoreFn().forget(id)
				a.update(func() { a.hoRefresh(st) })
			}()
		},
	})
}

// hoOpenSaved is a saved host's Open: its chat shows in this window, once
// the host answers; the list refreshes either way.
func (a *App) hoOpenSaved(st *hoState, mr *mobileRelayState, id string) {
	st.openingID, mr.err, mr.errHo = id, "", true
	go func() {
		err := a.gd1OpenRemoteHost(id)
		a.update(func() {
			st.openingID = ""
			if err != nil {
				mr.err = err.Error()
			}
			a.hoRefresh(st)
		})
	}()
}
