package app

// Computers reached over ssh. Herdr Core keeps them (`hc machine`), and
// their workspaces and agents come in the list of the computer that reaches
// them. Add computer… takes one beside a pairing link (hdm_dialogs.go), New
// workspace offers them as the place to make it on (hds_dialogs.go), and
// Computers renames and forgets them (X: @databottle).

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsMachines is what the window knows of them.
type hdsMachines struct {
	list map[string][]herdr.SSHMachine // by the id of the computer reaching them
	seq  map[string]int                // the last list asked for, by the same id
	// kinds are the agents on one, by hdsMachineKey; asked while being read.
	kinds map[string][]herdr.AgentKind
	asked map[string]bool
}

func hdsMachineKey(st *herdr.Store, name string) string {
	if st == nil || st.Backend == nil {
		return "\x00" + name
	}
	return st.Backend.HostID + "\x00" + name
}

// hdsLocal is this computer's store: the one Add computer adds an ssh
// computer to. nil where Alma has no server of its own.
func (a *App) hdsLocal() *herdr.Store {
	if a.hds.reg == nil || a.gd1IsClientOnly() {
		return nil
	}
	return a.hds.reg.Store(herdr.LocalHostID)
}

// hdsMachinesOf are the ssh computers st's computer reaches, as last read.
func (a *App) hdsMachinesOf(st *herdr.Store) []herdr.SSHMachine {
	if st == nil || st.Backend == nil {
		return nil
	}
	return a.hds.ssh.list[st.Backend.HostID]
}

// hdsKnowMachines reads them once, for a list that names them.
func (a *App) hdsKnowMachines(st *herdr.Store) {
	if st != nil && st.Backend != nil && a.ctx != nil && a.hds.ssh.seq[st.Backend.HostID] == 0 {
		a.hdsLoadMachines(st)
	}
}

// hdsLoadMachines reads them anew.
func (a *App) hdsLoadMachines(st *herdr.Store) {
	if st == nil || st.Backend == nil {
		return
	}
	m, id := &a.hds.ssh, st.Backend.HostID
	if m.seq == nil {
		m.list, m.seq = map[string][]herdr.SSHMachine{}, map[string]int{}
	}
	m.seq[id]++
	seq := m.seq[id]
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		defer cancel()
		l, err := st.Machines(ctx)
		if err != nil {
			return // the ones known stay
		}
		a.update(func() {
			if m.seq[id] == seq {
				m.list[id] = l
			}
		})
	}()
}

// hdsPickMachine makes New workspace's computer name, "" the one st is. A
// folder is one computer's, so the one typed goes; so does an agent that
// isn't there.
func (a *App) hdsPickMachine(st *herdr.Store, name string) {
	s := &a.hds
	if s.newWsMachine == name {
		return
	}
	s.newWsMachine, s.newWsErr = name, ""
	s.newWsFolder, s.newWsDirs, s.newWsDirIn, s.newWsDirsOpen = "", nil, "", false
	if name != "" {
		a.hdsAskMachineAgents(st, name)
	}
	a.hdsFitNewWsAgent(st)
}

// hdsMachineAgentsWait is how long a computer has to say which agents it has.
var hdsMachineAgentsWait = 30 * time.Second

// hdsAskMachineAgents asks which agents are on the ssh computer name.
func (a *App) hdsAskMachineAgents(st *herdr.Store, name string) {
	m, key := &a.hds.ssh, hdsMachineKey(st, name)
	if st == nil || st.Backend == nil || m.asked[key] {
		return
	}
	if m.asked == nil {
		m.asked, m.kinds = map[string]bool{}, map[string][]herdr.AgentKind{}
	}
	m.asked[key] = true
	wait := hdsMachineAgentsWait
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, wait)
		defer cancel()
		kinds := st.MachineAgents(ctx, name)
		a.update(func() {
			delete(m.asked, key)
			m.kinds[key] = kinds
			if a.hds.newWsStore == st && a.hds.newWsMachine == name {
				a.hdsFitNewWsAgent(st)
			}
		})
	}()
}

// hdsNewWsKinds are the agents New workspace offers, those of the computer
// chosen; ok is false while they are asked for.
func (a *App) hdsNewWsKinds(st *herdr.Store) (kinds []herdr.AgentKind, ok bool) {
	name := a.hds.newWsMachine
	if name == "" {
		return hdsInstalled(st), true
	}
	key := hdsMachineKey(st, name)
	kinds, ok = a.hds.ssh.kinds[key]
	return kinds, ok || !a.hds.ssh.asked[key]
}

// hdsFitNewWsAgent keeps the agent chosen when the computer has it, else
// picks one it has; none on a computer known to have none.
func (a *App) hdsFitNewWsAgent(st *herdr.Store) {
	s := &a.hds
	kinds, ok := a.hdsNewWsKinds(st)
	switch {
	case !ok || s.newWsAgent == "" || slices.Contains(kinds, s.newWsAgent):
	case s.newWsMachine != "" && kinds != nil && len(kinds) == 0:
		s.newWsAgent = ""
	case kinds != nil:
		s.newWsAgent = a.hdsFallbackAgent(kinds)
	}
}

// hdsNewWsMachines is New workspace's computer row, there once this one
// reaches others over ssh.
func (a *App) hdsNewWsMachines(c *ui.Context, p *theme.Palette, st *herdr.Store, host *herdr.Host) {
	s := &a.hds
	list := a.hdsMachinesOf(st)
	if len(list) == 0 && s.newWsMachine == "" {
		return
	}
	ui.Column(c.Key("computer")).Gap(4.875).Children(func() {
		g4Text(c, i18n.T("herdr.newWorkspace.computer", "Computer"), textXs, 13, 500, p.Foreground)
		ui.Row(c).Gap(4.875).Wrap().Children(func() {
			if hdsChip(c, p, "on:", hdsHostName(host), s.newWsMachine == "").Clicked() {
				a.hdsPickMachine(st, "")
			}
			for _, m := range list {
				if hdsChip(c, p, "on:"+m.Name, m.Name, s.newWsMachine == m.Name).Clicked() {
					a.hdsPickMachine(st, m.Name)
				}
			}
		})
	})
}

// hdsChip is one of a dialog's choices side by side.
func hdsChip(c *ui.Context, p *theme.Palette, key, title string, on bool) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(22.75).Padding(0, 8.125).Radius(radiusMd).AlignItems(ui.Center).Label(title)
	fg := p.MutedForeground
	if on {
		b.Border(1, p.Primary.Alpha(0.6)).Background(p.Primary.Alpha(0.1))
		fg = p.Foreground
	} else {
		b.Border(1, p.Border)
		if b.Hovered() {
			fg = p.Foreground
		}
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	return b.Children(func() {
		ui.Text(c, title).FontSize(textXs).LineHeight(lhXs).TextColor(fg).NoWrap()
	})
}

// hdmIsLink reports whether what Add computer was given is a pairing link
// (or some other link); anything else names a computer to ssh to.
func hdmIsLink(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.HasPrefix(s, "alma:") || strings.Contains(s, "://") && !strings.HasPrefix(s, "ssh://")
}

// hdmLoadHosts reads the names in ~/.ssh/config that Add computer offers.
func (a *App) hdmLoadHosts() {
	st, m := a.hdsLocal(), &a.hds.hdm
	m.addHosts = nil
	if st == nil {
		return
	}
	a.hdsLoadMachines(st)
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
		defer cancel()
		hosts := st.SSHConfigHosts(ctx)
		a.update(func() { m.addHosts = hosts })
	}()
}

// hdmHostsMax is how many names of ~/.ssh/config Add computer offers.
const hdmHostsMax = 6

// hdmOffered are the names offered: not those added already.
func (a *App) hdmOffered() []string {
	var out []string
	added := a.hdsMachinesOf(a.hdsLocal())
	for _, h := range a.hds.hdm.addHosts {
		if !slices.ContainsFunc(added, func(m herdr.SSHMachine) bool { return m.Target == h || m.Name == h }) {
			out = append(out, h)
		}
	}
	return out[:min(len(out), hdmHostsMax)]
}

// hdmAddMachine adds the computer ssh reaches as target, then opens New
// workspace on it: that is what it was added for, and until something runs
// there it shows nowhere else.
func (a *App) hdmAddMachine(target, name string) {
	m := &a.hds.hdm
	st := a.hdsLocal()
	if st == nil {
		m.addErr = i18n.T("herdr.add.noCore", "SSH needs Herdr Core running on this computer.")
		return
	}
	install := m.addInstall == target
	req := herdr.MachineAdd{Target: target, Name: name, Install: install}
	if m.addSign == target {
		req.Password, req.HostKey = m.addPass, m.addKey
	}
	m.addBusy, m.addErr, m.addInstall = true, "", ""
	m.addNote = i18n.T("herdr.add.connecting", "Connecting to {{name}}…", "name", target)
	if install {
		m.addNote = i18n.T("herdr.add.installing", "Installing Herdr Core on {{name}}…", "name", target)
	}
	go func() {
		added, err := st.AddMachine(a.ctx, req)
		a.update(func() {
			m.addBusy, m.addNote = false, ""
			if err != nil {
				a.hdmAddFailed(target, err)
				return
			}
			m.adding = false
			m.dropSign()
			a.rc.forChat = false
			a.hdsLoadMachines(st)
			a.hdsNewWorkspaceOn(added.Name)
		})
	}()
}

// hdmAddFailed says why target wasn't added; without a (fitting) Herdr Core
// there, the dialog offers to put it there, and it asks for the password of
// one that wants it.
func (a *App) hdmAddFailed(target string, err error) {
	m := &a.hds.hdm
	var e *herdr.MachineError
	errors.As(err, &e)
	if e != nil && e.Code == "wrong_password" {
		m.addPass, m.addFocus = "", true
		m.addErr = hdsMachineErrText(target, err)
		return
	}
	m.dropSign()
	if e != nil && (e.Code == "needs_login" || e.Code == "host_unknown") {
		m.addSign, m.addKey, m.addKeyFor = target, e.Fingerprint, e.Host
		m.addAsk = e.Code == "needs_login"
		m.addFocus = m.addAsk
		return
	}
	if e != nil && e.Code == "hc_missing" {
		m.addInstall, m.addUpdate = target, false
		m.addNote = i18n.T("herdr.add.needsCore", "Herdr Core isn't on {{name}} yet. Alma can install it there.", "name", target)
		return
	}
	if e != nil && e.Code == "incompatible" {
		m.addInstall, m.addUpdate = target, true
		m.addNote = i18n.T("herdr.add.oldCore", "Herdr Core on {{name}} is too old. Alma can update it there.", "name", target)
		return
	}
	m.addErr = hdsMachineErrText(target, err)
}

// hdsMachineErrText words err for the ssh computer named or reached as name.
func hdsMachineErrText(name string, err error) string {
	var e *herdr.MachineError
	if !errors.As(err, &e) {
		return hdsErrText(err)
	}
	switch e.Code {
	case "unreachable":
		why := e.Message
		if _, rest, ok := strings.Cut(why, ": "); ok && strings.HasPrefix(why, "cannot reach ") {
			why = rest
		}
		return i18n.T("herdr.add.unreachable", "Can't reach {{name}}: {{error}}. Check that “ssh {{name}}” works in a terminal.",
			"name", name, "error", strings.TrimRight(strings.TrimSpace(why), "."))
	case "already_added":
		return i18n.T("herdr.add.alreadyAdded", "That computer is already added.")
	case "name_taken":
		return i18n.T("herdr.add.nameTaken", "Another computer already has that name.")
	case "bad_name":
		return i18n.T("herdr.add.badName", "Use letters a–z, digits, - _ and . in the name.")
	case "install_failed":
		return i18n.T("herdr.add.installFailed", "Couldn't install Herdr Core on {{name}}: {{error}}", "name", name, "error", e.Message)
	case "wrong_password":
		return i18n.T("herdr.add.wrongPassword", "{{name}} didn't take that password.", "name", name)
	case "password_off":
		return i18n.T("herdr.add.keysOnly", "{{name}} takes SSH keys only. Put this computer's SSH key there, then add it again.", "name", name)
	case "needs_code":
		return i18n.T("herdr.add.needsCode", "{{name}} asks for more than a password. Put this computer's SSH key there, then add it again.", "name", name)
	case "host_changed":
		return i18n.T("herdr.add.keyChanged", "The key of {{name}} isn't the one this computer knows. If it was set up anew, remove the old key from ~/.ssh/known_hosts, then add it again.", "name", name)
	case "key_locked":
		return i18n.T("herdr.add.keyLocked", "This computer's SSH key has a passphrase. Add it to ssh-agent, then try again.")
	case "key_failed":
		return i18n.T("herdr.add.keyFailed", "Couldn't put this computer's SSH key on {{name}}: {{error}}", "name", name, "error", e.Message)
	case "key_refused":
		return i18n.T("herdr.add.keyRefused", "This computer's SSH key is on {{name}} now, but it still isn't let in. Check the SSH settings there.", "name", name)
	case "", "herdr_unavailable":
		return i18n.T("herdr.add.noCore", "SSH needs Herdr Core running on this computer.")
	}
	return e.Message
}

// hdsNewWorkspaceOn opens New workspace on the ssh computer name.
func (a *App) hdsNewWorkspaceOn(name string) {
	a.hdsShowHost(herdr.LocalHostID)
	a.hdsOpenNewWorkspace(a.hdsSelected())
	if a.hds.newWs && name != "" {
		a.hdsPickMachine(a.hds.newWsStore, name)
	}
}

// hdmMachineRow is an ssh computer in Computers. Pressed, it opens New
// workspace on it: what runs there is in this computer's list already.
func (a *App) hdmMachineRow(c *ui.Context, p *theme.Palette, v herdr.SSHMachine) {
	m := &a.hds.hdm
	a.hdmRow(c, p, hdmRowOf{
		id: "ssh:" + v.Name, name: v.Name, label: v.Name,
		line: func() { hdmMachineLine(c, p, v) },
		save: func(next string) {
			st := a.hdsLocal()
			if st == nil {
				return
			}
			go func() {
				err := st.RenameMachine(a.ctx, v.Name, next)
				a.update(func() {
					if err != nil {
						a.pushToast(toastError, hdsMachineErrText(v.Name, err), "")
					}
					a.hdsLoadMachines(st)
				})
			}()
		},
		open:   func() { a.hdsNewWorkspaceOn(v.Name) },
		forget: func() { m.forgetting, m.forgetSSH = true, v.Name },
	})
}

// hdmMachineLine is the line under its name: how it is reached.
func hdmMachineLine(c *ui.Context, p *theme.Palette, v herdr.SSHMachine) {
	text := "SSH"
	if t := strings.TrimPrefix(v.Target, "ssh://"); t != "" && t != v.Name {
		text += " · " + t
	}
	if !v.Connected() {
		text += " · " + i18n.T("herdr.route.notConnected", "Not connected")
	}
	ui.Text(c, text).FontSize(11).LineHeight(14.0 / 11).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
}

// hdmForgetMachine forgets the ssh computer name; what runs there goes on.
func (a *App) hdmForgetMachine(name string) {
	st := a.hdsLocal()
	if st == nil {
		return
	}
	go func() {
		err := st.RemoveMachine(a.ctx, name)
		a.update(func() {
			if err != nil {
				a.pushToast(toastError, hdsMachineErrText(name, err), "")
			}
			a.hdsLoadMachines(st)
		})
	}()
}
