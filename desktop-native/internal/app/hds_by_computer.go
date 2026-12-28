package app

// The list by workspace, when the computer reaches others over SSH: first the
// computer, then its workspaces, each computer with a + that makes a workspace
// on it (X: @databottle). With one computer the list is as it was.

import (
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsSpacePart is a workspace as the list draws it, with its rows.
type hdsSpacePart struct {
	ws     herdr.Workspace
	items  []herdr.Conversation
	nested bool // a worktree's, under its repository's own
}

// hdsComputer is a computer's part of the list; name is "" for the one the
// others are reached from.
type hdsComputer struct {
	name  string
	parts []hdsSpacePart
}

// has is whether tab is among what the computer shows.
func (m hdsComputer) has(tab string) bool {
	for _, pt := range m.parts {
		for _, cv := range pt.items {
			if cv.Tab.ID == tab {
				return true
			}
		}
	}
	return false
}

// hdsByComputer sorts parts by the computer they are on: this one, then the
// others in the order they were added, one without a workspace too (all), so
// its first can be made. nil with a single computer.
func hdsByComputer(parts []hdsSpacePart, machines []herdr.SSHMachine, all bool) []hdsComputer {
	list := []hdsComputer{{}}
	at := map[string]int{"": 0}
	for _, m := range machines {
		if _, ok := at[m.Name]; !ok {
			at[m.Name] = len(list)
			list = append(list, hdsComputer{name: m.Name})
		}
	}
	for _, pt := range parts {
		i, ok := at[pt.ws.Machine]
		if !ok { // the list of computers isn't read yet
			i = len(list)
			at[pt.ws.Machine] = i
			list = append(list, hdsComputer{name: pt.ws.Machine})
		}
		list[i].parts = append(list[i].parts, pt)
	}
	if len(list) == 1 {
		return nil
	}
	if all {
		return list
	}
	shown := list[:0]
	for _, m := range list {
		if len(m.parts) > 0 {
			shown = append(shown, m)
		}
	}
	return shown
}

// hdsComputers draws them, each part with space.
func (a *App) hdsComputers(c *ui.Context, p *theme.Palette, sel hdsSel, list []hdsComputer, activeTab string, space func(pt hdsSpacePart, top float32, title string)) {
	s := &a.hds
	host := ""
	if sel.Host != nil {
		host = sel.Host.ID
	}
	// A conversation opened from elsewhere is shown: its computer opens.
	if now := host + "\x00" + activeTab; now != s.computerOf {
		for _, m := range list {
			if s.computerOf != "" && m.has(activeTab) {
				s.tree.set(host+"\x00computer:"+m.name, false)
			}
		}
		s.computerOf = now
	}
	for i, m := range list {
		key := host + "\x00computer:" + m.name
		closed := s.tree.closed(key)
		ui.Column(c.Key("computer:" + m.name)).Shrink(0).Transition(a.hdsGroupMotion()).Children(func() {
			if i > 0 {
				ui.Box(c).Height(10).Shrink(0)
			}
			if a.hdsComputerHead(c, p, sel, m, closed) {
				s.tree.set(key, !closed)
			}
			if hdsReveal(c, "in", !closed && len(m.parts) > 0, func(b ui.Element) {
				b.Children(func() {
					for j, pt := range m.parts {
						top := float32(10)
						if j == 0 {
							top = 4
						}
						space(pt, top, pt.ws.Label)
					}
				})
			}) {
				s.folding = true
			}
		})
	}
}

// hdsComputerHead is a computer's name over its workspaces; a click folds
// them. It reports that click.
func (a *App) hdsComputerHead(c *ui.Context, p *theme.Palette, sel hdsSel, m hdsComputer, closed bool) bool {
	name := m.name
	if name == "" {
		name = hdsHostName(sel.Host)
	}
	count, waiting, working := 0, false, false
	for _, pt := range m.parts {
		count += len(pt.items)
		for _, cv := range pt.items {
			switch hdsRowStatus(cv) {
			case herdr.StatusBlocked:
				waiting = true
			case herdr.StatusWorking:
				working = true
			}
		}
	}
	h := ui.ButtonBase(c.Key("head")).FillWidth().Shrink(0).Height(w3Num(mgRowH, 32)).Gap(w3Num(9, 8)).Radius(mgRowRadius).
		Padding(0, 5, 0, 8).AlignItems(ui.Center).Label(name)
	fg := hdsPick(mgCtlFg(p), p.Foreground.Alpha(0.7))
	if h.Hovered() && a.hds.ctxMenu == nil && len(m.parts) > 0 {
		fg = p.Foreground
	}
	fg = fadeColor(h, fgKey{}, fg, 150*time.Millisecond)
	add := false
	h.Children(func() {
		ui.Icon(c, sbIServer).Size(14, 14).Shrink(0).TextColor(fg)
		ui.Text(c, name).FontSize(w3Num(mgText, 13)).FontWeight(500).LineHeight(18.0 / 13).TextColor(fg).
			MinWidth(0).Shrink(1).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
		ui.Box(c).Grow(1)
		if closed && len(m.parts) > 0 {
			ui.Row(c.Key("count")).Shrink(0).Gap(5).AlignItems(ui.Center).Transition(hdsPop(.8)).Children(func() {
				switch {
				case waiting:
					hdsStatusDot(c, p, herdr.StatusBlocked, "computer")
				case working:
					hdsWsSpin(c, p, 11)
				}
				ui.Text(c, strconv.Itoa(count)).FontSize(hdsSubFs()).LineHeight(17.0 / 11.5).FontFeatures("tnum").TextColor(p.MutedForeground)
			})
		}
		if sel.Store == nil {
			return
		}
		label := i18n.T("herdr.sidebar.newWorkspaceOn", "New workspace on {{name}}", "name", name)
		b := ui.ButtonBase(c.Key("new")).Size(20, 20).Shrink(0).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(label).Tooltip(label)
		plus := p.MutedForeground
		if b.Hovered() {
			plus = p.Foreground
		}
		b.Children(func() { ui.Icon(c, sbIPlus).Size(13, 13).TextColor(plus) })
		add = b.Clicked()
	})
	if add {
		a.hdsOpenNewWorkspace(sel)
		if m.name != "" {
			a.hdsPickMachine(sel.Store, m.name)
		}
		return false
	}
	return len(m.parts) > 0 && h.Clicked()
}
