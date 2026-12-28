package app

// A herdr chat in a worktree of its own: in a workspace whose folder is a
// git repository, a new tab can open on a fresh branch checked out under
// ~/alma/worktrees/<repo>/<name>. The workspace remembers the choice and
// the branch it starts from; the computer's Alma keeps both and makes the
// worktree (electron/herdr/worktree.ts). The switch is in the New Tab
// menu and the ⌘N picker; the base branch in the workspace's Worktree…

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsWorktreeDlg is a workspace's Worktree dialog.
type hdsWorktreeDlg struct {
	open bool
	pres presence
	ws   herdr.Workspace
	on   bool
	base string
	busy bool
	err  string
	// The repository's worktrees, once its computer has said (seq: which
	// showing of the dialog asked), and the one being opened: its folder,
	// hdsWtNew for a new one.
	seq     int
	list    []herdr.Worktree
	opening string
	scroll  ui.ScrollState
}

const hdsWtNew = "+"

// hdsWorktreeOn: new chats in ws open in a worktree.
func hdsWorktreeOn(ws herdr.Workspace) bool { return ws.GitRepo && ws.Worktree.On }

// hdsSetWorktree turns ws's worktree on or off; the switch moves at once.
func (a *App) hdsSetWorktree(st *herdr.Store, id string, on bool) {
	if st == nil {
		return
	}
	go func() {
		if _, err := st.SetWorktree(a.ctx, id, &on, nil); err != nil {
			a.update(func() {
				a.pushToast(toastError, i18n.T("herdr.worktree.failed", "Couldn't change the worktree setting: {{error}}", "error", err.Error()), "")
			})
		}
	}()
}

// hdsSmallSwitch is the switch drawn in a row that toggles it: it takes no
// clicks of its own.
func hdsSmallSwitch(c *ui.Context, p *theme.Palette, on bool) {
	b := ui.Row(c.Key("switch")).Shrink(0).PassThrough() // a row: the knob starts at the left
	switchIn(c, p, b, on)
}

// hdsWorktreeRow is the New Tab menu's switch for ws.
func (a *App) hdsWorktreeRow(c *ui.Context, p *theme.Palette, sel hdsSel, ws herdr.Workspace, open bool) {
	on := ws.Worktree.On
	label := i18n.T("herdr.worktree.toggle", "Worktree")
	b := ui.ButtonBase(c.Key("worktree")).FillWidth().Height(26).Radius(radiusSm).Padding(0, 6.5).Gap(6.5).AlignItems(ui.Center).Label(label)
	if b.Hovered() {
		b.Background(p.Muted)
	}
	b.Children(func() {
		ui.Icon(c, hdciGitBranch).Size(14, 14).Shrink(0).TextColor(p.Foreground.Alpha(0.7))
		ui.Text(c, label).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
		hdsSmallSwitch(c, p, on)
	})
	if b.Clicked() && open {
		a.hdsSetWorktree(sel.Store, ws.ID, !on)
	}
}

// hdsOpenWorktree opens ws's Worktree dialog.
func (a *App) hdsOpenWorktree(ws herdr.Workspace) {
	d := &a.hds.worktree
	*d = hdsWorktreeDlg{open: true, pres: d.pres, ws: ws, on: ws.Worktree.On, base: ws.Worktree.Base, seq: d.seq + 1}
	st, seq := a.hdsSelected().Store, d.seq
	if st == nil || ws.Machine != "" { // Herdr Core makes no worktree on another machine
		return
	}
	go func() {
		list, err := st.Worktrees(a.ctx, ws.ID)
		if err != nil {
			log.Printf("[herdr] worktrees of %s: %v", ws.ID, err)
			return
		}
		a.update(func() {
			if d.seq == seq {
				d.list = list
			}
		})
	}()
}

// hdsGoWorktree shows the worktree at w: its workspace when one is open in
// it, else a new one there, ready for its first message. A nil w makes the
// worktree first, from the dialog's base branch.
func (a *App) hdsGoWorktree(sel hdsSel, w *herdr.Worktree) {
	d := &a.hds.worktree
	st := sel.Store
	if st == nil || sel.Host == nil || d.busy || d.opening != "" {
		return
	}
	if w != nil && w.Workspace != "" {
		d.open = false
		if ws := sel.State.Snapshot.SpaceOf(w.Workspace); ws != nil {
			a.hdsPickProject(sel, ws.ID)
		}
		return
	}
	host, agent, seq := sel.Host.ID, a.hdsFallbackAgent(sel.State.Installed), d.seq
	folder, base := sel.State.Snapshot.WorkspaceFolder(d.ws), d.base
	label, path := "", ""
	d.opening, d.err = hdsWtNew, ""
	if w != nil {
		path = w.Path
		if label = w.Branch; label == "" {
			label = w.Folder()
		}
		d.opening = path
	}
	go func() {
		var (
			pane string
			err  error
		)
		if path != "" {
			pane, err = st.NewWorkspace(a.ctx, label, path, "", nil)
		} else {
			pane, err = st.NewWorktreeWorkspace(a.ctx, folder, base)
		}
		a.update(func() {
			here := d.seq == seq && d.open
			if d.seq == seq {
				d.opening = ""
			}
			switch {
			case err != nil && here:
				d.err = hdsErrText(err)
			case err != nil:
				a.pushToast(toastError, i18n.T("herdr.worktree.openFailed", "Couldn't open the worktree: {{error}}", "error", hdsErrText(err)), "")
			case here:
				d.open = false
				if pane != "" {
					if perm := hdsSavedPermMode(agent); agent != "" && !herdr.AgentHasChat(string(agent)) {
						go st.StartAgentWithPerm(agent, pane, perm)
					}
					a.hdsEnterSpace(host, st, pane, agent, path, hdsSavedPermMode(agent))
				}
			}
		})
	}()
}

// hdsWorktreeWhy is why a worktree was left as it was, in the app's language.
func hdsWorktreeWhy(err error) error {
	var no *herdr.WorktreeRefused
	if !errors.As(err, &no) {
		return err
	}
	switch no.Code {
	case "busy":
		return errors.New(i18n.T("herdr.worktree.refused.busy", "an agent is still working in it"))
	case "in_use":
		return errors.New(i18n.T("herdr.worktree.refused.inUse", "another workspace has a chat or terminal open in it"))
	case "dirty":
		return errors.New(i18n.T("herdr.worktree.refused.dirty", "it has changes that aren't committed"))
	case "detached":
		return errors.New(i18n.T("herdr.worktree.refused.detached", "it has commits that are on no branch"))
	case "locked":
		return errors.New(i18n.T("herdr.worktree.refused.locked", "it's locked (git worktree unlock)"))
	}
	return err
}

// hdsWorktreeList is the repository's worktrees, each a click away, and a
// new one under them.
func (a *App) hdsWorktreeList(c *ui.Context, p *theme.Palette, sel hdsSel) {
	d := &a.hds.worktree
	row := func(key, label string, body func()) bool {
		b := ui.ButtonBase(c.Key(key)).FillWidth().Height(hdsWtRowH).Shrink(0).Radius(radiusSm).Padding(0, 6.5).Gap(9.75).Justify(ui.Start).AlignItems(ui.Center).Label(label)
		if d.opening == "" && b.Hovered() {
			b.Background(p.Muted)
		}
		b.Children(body)
		return b.Clicked() && d.opening == ""
	}
	icon := func(ic *ui.SVG, key string) {
		ui.Box(c.Key("ic")).Size(13, 13).Shrink(0).Children(func() {
			if d.opening == key {
				hdsWsSpin(c, p, 13)
				return
			}
			ui.Icon(c, ic).Size(13, 13).TextColor(p.MutedForeground)
		})
	}
	ui.Column(c.Key("worktrees")).Margin(0, -6.5).Children(func() {
		sc := ui.Scroll(c.Key("list")).TrackScroll(&d.scroll).FillWidth().MaxHeight(hdsWtRowH * 6.5)
		sc.Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				for i := range d.list {
					w := &d.list[i]
					name := w.Branch
					if name == "" {
						name = w.Folder()
					}
					if row("wt:"+w.Path, name, func() {
						icon(hdciGitBranch, w.Path)
						ui.Text(c, name).Shrink(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
						ui.Spacer(c.Key("sp")).Grow(1)
						if f := w.Folder(); f != name && f != name[strings.LastIndexByte(name, '/')+1:] {
							ui.Text(c.Key("folder"), f).Shrink(2).MinWidth(0).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
						}
						switch {
						case w.Here:
							ui.Icon(c, luCheck).Size(13, 13).Shrink(0).TextColor(p.Foreground)
						case w.Workspace != "":
							ui.Box(c.Key("open")).Size(13, 13).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Tooltip(i18n.T("herdr.worktree.isOpen", "Open")).Children(func() {
								ui.Box(c).Size(5, 5).Radius(2.5).Background(p.MutedForeground.Alpha(0.6))
							})
						}
					}) {
						if w.Here {
							d.open = false
						} else {
							a.hdsGoWorktree(sel, w)
						}
					}
				}
			})
		})
		if row("wt-new", i18n.T("herdr.worktree.new", "New worktree"), func() {
			icon(hdsIPlus, hdsWtNew)
			ui.Text(c, i18n.T("herdr.worktree.new", "New worktree")).Shrink(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
		}) {
			a.hdsGoWorktree(sel, nil)
		}
	})
}

// hdsWtRowH is a worktree's row in the dialog.
const hdsWtRowH = float32(28)

func (a *App) hdsWorktreeDialog(c *ui.Context, p *theme.Palette, sel hdsSel) {
	d := &a.hds.worktree
	cancel := func() {
		if !d.busy {
			d.open = false
		}
	}
	save := func() {
		st := sel.Store
		if st == nil || d.busy {
			return
		}
		d.busy, d.err = true, ""
		id, on, base := d.ws.ID, d.on, d.base
		go func() {
			got, err := st.SetWorktree(a.ctx, id, &on, &base)
			a.update(func() {
				d.busy = false
				if err != nil {
					d.err = err.Error()
					return
				}
				d.on, d.base, d.open = got.On, got.Base, false
			})
		}()
	}
	msgDialog(c, p, "hds-worktree", &d.pres, d.open, cancel, 400, func() {
		g4DlgHeader(c, p, d.ws.Title(), "")
		ui.Column(c).Gap(11.375).Padding(6.5, 19.5).Children(func() {
			if len(d.list) > 0 {
				a.hdsWorktreeList(c, p, sel)
				ui.Box(c.Key("line")).FillWidth().Height(1).Shrink(0).Background(p.Border)
			}
			row := ui.ButtonBase(c.Key("on")).FillWidth().Gap(9.75).AlignItems(ui.Center).Label(i18n.T("herdr.worktree.on", "New chats get their own worktree"))
			row.Children(func() {
				ui.Icon(c, hdciGitBranch).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
				g4Text(c, i18n.T("herdr.worktree.on", "New chats get their own worktree"), textSm, lhSm*textSm, 0, p.Foreground).Grow(1).Shrink(1).MinWidth(0)
				hdsSmallSwitch(c, p, d.on)
			})
			if row.Clicked() {
				d.on = !d.on
			}
			ui.Column(c).Gap(4.875).Children(func() {
				g4Text(c, i18n.T("herdr.worktree.base", "Base branch"), textXs, 13, 500, p.Foreground)
				in := g3Input(c.Key("base"), p, &d.base, i18n.T("herdr.worktree.basePlaceholder", "Automatic"))
				in.Font(theme.FontMono).FontSize(textXs)
				if d.pres.entering {
					in.Focus()
				}
				if in.Submitted() {
					save()
				}
			})
			if d.err != "" {
				g4Xs(c, d.err, p.Destructive)
			}
		})
		g4DlgFooter(c, func() {
			if g4Btn(c, p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
				cancel()
			}
			if g4Btn(c, p, g4B{v: g4Primary, label: i18n.T("common.save", "Save"), disabled: d.busy, spin: d.busy}).Clicked() {
				save()
			}
		})
	})
}

// hdsCreatingPrefix starts the route id of a tab whose worktree is being
// made: no herdr pane is named so.
const hdsCreatingPrefix = "~wt-"

// hdsCreating is a new worktree tab before its real herdr pane takes over.
// Chat-capable agents open lazily (lazy == true): an empty chat page with a
// live composer appears immediately, and creating the worktree, launching
// the agent, and sending the prompt wait until the first message is sent.
// Bare terminals create the worktree immediately on the centered wait page.
type hdsCreating struct {
	id, host string
	store    *herdr.Store
	ws       herdr.Workspace
	agent    herdr.AgentKind
	group    *herdr.ThreadGroup
	cwd      string
	worktree bool
	lazy     bool
	busy     bool
	attempt  int
	started  time.Time
	err      string
	// log is what the computer (and then agent launch / send) reported, oldest first.
	log []hdsWtLine

	// Pending first message state when lazy is true.
	pending      string
	pendingTyped string
	pendingAtts  []*hdcAtt
	pendingItem  herdr.ChatItem
	pinBottom    bool
	draft        *hdcDraft
	ps           *hdcPaneSt
	// typing is whether the box has the typing, and caret where in it.
	typing       bool
	caret        int
	permMode     string
	permSaved    string
	permRestored bool
	permTouched  bool
	permPop      cmpHover
	// launch: the model and thinking level the first send starts the agent
	// on (hds_launch.go); pane: a shell already open to start it in (a new
	// workspace's first) instead of a new tab.
	launch *hdsLaunch
	pane   string
	// account: the login it starts on, "" the default (hds_accounts.go).
	account         string
	accountRestored bool
	accountPop      cmpHover
}

// hdsWtLine is a step in the creating log; shown once it has played its
// entry, at when it was reported (the step before it took until then).
type hdsWtLine struct {
	herdr.WorktreeStep
	shown   bool
	at      time.Time
	durShow bool
}

func hdsCreatingID() string {
	return hdsCreatingPrefix + strconv.FormatInt(time.Now().UnixNano(), 36)
}

func (cr *hdsCreating) paneSt(a *App, sel hdsSel) *hdcPaneSt {
	if cr.ps == nil {
		cr.ps = &hdcPaneSt{
			key:       cr.host + ":" + cr.id,
			following: true,
			atBottom:  true,
			known:     map[string]bool{},
			arrivedAt: map[string]time.Time{},
			open:      map[string]bool{},
			effects:   map[string]*hdcEffect{},
			modeFade:  1,
		}
	}
	cr.ps.sel = &hdcSel{
		HostID:   cr.host,
		HostName: hdsHostName(sel.Host),
		Remote:   sel.Host != nil && sel.Host.Remote,
		Backend:  a.hdg().chatOf(cr.store.Backend),
		Pane: herdr.ChatPane{
			ID:             cr.id,
			WorkspaceID:    cr.ws.ID,
			Cwd:            cr.cwd,
			Agent:          string(cr.agent),
			WorkspaceLabel: cr.ws.Title(),
		},
		Store: cr.store,
	}
	return cr.ps
}

func (a *App) hdsSeedFresh(cr *hdsCreating, id string, worktree bool) {
	artHdDockDrop(cr.host, id)
	if cr.store.State().Snapshot.FindPane(id) != nil {
		return
	}
	cwd := cr.cwd
	if worktree {
		cwd = "" // the worktree's, as the snapshot will show
	}
	s := &a.hds
	s.fresh, s.freshHost, s.freshUntil = herdr.Pane{ID: id, WorkspaceID: cr.ws.ID, Cwd: cwd, Agent: string(cr.agent), Scrollback: -1}, cr.host, time.Now().Add(hdsFreshFor)
	time.AfterFunc(hdsFreshFor, func() { a.update(func() {}) })
}

// hdsCreate asks for cr's tab, in a worktree or not; for lazy chat tabs it
// also waits for the agent to start and delivers the queued first prompt.
// Once ready, the real pane replaces cr's route if cr is still shown.
func (a *App) hdsCreate(cr *hdsCreating, worktree bool) {
	if cr.busy {
		return
	}
	s := &a.hds
	cr.attempt++
	attempt := cr.attempt
	cr.worktree, cr.busy, cr.err, cr.log = worktree, true, "", nil
	cr.started = time.Now()
	cr.pinBottom = true
	if cr.draft != nil {
		cr.draft.sending = true
	}
	lazy, prompt, typed, atts := cr.lazy, cr.pending, cr.pendingTyped, cr.pendingAtts
	pane, permMode := cr.pane, cr.resolvePermMode()
	opt := herdr.StartOptions{PermMode: permMode, Account: cr.accountID(), Launch: cr.launch.Args()}
	onStep := func(st herdr.WorktreeStep) {
		a.update(func() {
			if cr.busy && cr.attempt == attempt && len(cr.log) < 16 {
				cr.log = append(cr.log, hdsWtLine{WorktreeStep: st, at: time.Now()})
				cr.pinBottom = true
			}
		})
	}
	if !worktree && !lazy {
		onStep = nil
	}
	go func() {
		var (
			id  string
			err error
		)
		if lazy {
			ctx, cancel := context.WithTimeout(a.ctx, 3*time.Minute)
			if pane != "" {
				id, err = cr.store.StartPromptOn(ctx, pane, cr.agent, prompt, opt, onStep)
			} else {
				id, err = cr.store.NewAgentTabPromptOn(ctx, cr.ws, cr.cwd, cr.agent, worktree, prompt, opt, onStep)
			}
			cancel()
		} else {
			id, err = cr.store.NewAgentTabStepsWithPerm(a.ctx, cr.ws, cr.cwd, cr.agent, worktree, permMode, onStep)
		}
		a.update(func() {
			cr.busy = false
			if cr.draft != nil {
				cr.draft.sending = false
			}
			mine := s.creating == cr
			here := mine && a.cvRoute() == herdr.PaneRoute(cr.host, cr.id)
			if err != nil {
				// The agent asks first (agy's "Do you trust the contents of
				// this project?"): the chat opens on its question with the
				// message kept, and says so rather than herdr-core's
				// "t30 is blocked (permission)" (Discord: HuanCheng Bai).
				if errors.Is(err, herdr.ErrAgentAsks) {
					err = errors.New(i18n.T("herdr.newTab.asksFirst", "{{name}} asks something before it starts. Answer it above, then send your message.", "name", herdr.ChatPane{Agent: string(cr.agent)}.AgentName()))
				}
				// If tab.create already succeeded for a lazy chat, open that
				// pane with the unsent draft restored instead of risking a
				// duplicate worktree on retry (e.g. an agent trust prompt).
				if lazy && id != "" {
					if mine {
						s.creating = nil
					}
					a.hdsSeedFresh(cr, id, worktree)
					if cr.group != nil {
						a.hdsSetPaneGroup(cr.host, cr.store, id, cr.group)
					}
					d := a.hdcSt().draft(cr.host + ":" + id)
					if d.text == "" && len(d.atts) == 0 {
						d.text, d.atts, d.caret = typed, atts, utf8.RuneCountInString(typed)
					}
					d.focus = d.focus || here && cr.typing
					d.err = err.Error()
					if here {
						a.hdsReplace(herdr.PaneRoute(cr.host, id))
						a.hdsFollowPane(cr.host, id)
						n3bRequestNewPaneFocus(id, time.Now())
					} else {
						a.pushToast(toastError, err.Error(), "")
					}
					return
				}
				if here {
					cr.err = err.Error()
					cr.pinBottom = true
					return
				}
				if mine {
					s.creating = nil
				}
				a.pushToast(toastError, i18n.T("herdr.newTab.failed", "Couldn't open a new tab: {{error}}", "error", err.Error()), "")
				return
			}
			if mine {
				s.creating = nil
			}
			if id == "" {
				return
			}
			a.hdsSeedFresh(cr, id, worktree)
			if cr.group != nil {
				a.hdsSetPaneGroup(cr.host, cr.store, id, cr.group)
			}
			if lazy {
				key := cr.host + ":" + id
				hdc := a.hdcSt()
				hdcHistory.Add(key, typed)
				next := hdc.draft(key)
				if cr.draft != nil && (cr.draft.text != "" || len(cr.draft.atts) > 0) {
					if next.text == "" && len(next.atts) == 0 {
						next.text, next.atts, next.caret = cr.draft.text, cr.draft.atts, utf8.RuneCountInString(cr.draft.text)
						if cr.typing {
							next.caret = cr.caret
						}
					}
				}
				if here {
					// The typing goes on in the chat's box. The ask below is
					// for a field that has it, and this page's still does.
					next.focus = next.focus || cr.typing
				}
				if prompt != "" && !strings.HasPrefix(strings.TrimSpace(prompt), "/") {
					cb := a.hdg().chatOf(cr.store.Backend)
					cs := hdc.ux57Take(cb, id)
					pid := cs.Send(prompt)
					cs.Sent(pid)
					hdc.ux57Keep(cs)
					if hdc.handedSending == nil {
						hdc.handedSending = map[string]string{}
					}
					hdc.handedSending[key] = pid
					if here {
						hdc.handCard(key, cr)
					}
				}
			}
			if here {
				a.hdsReplace(herdr.PaneRoute(cr.host, id))
				a.hdsFollowPane(cr.host, id)
				n3bRequestNewPaneFocus(id, time.Now())
			}
		})
	}()
}

func (a *App) hdsLazySubmit(cr *hdsCreating, sel hdsSel) {
	d := cr.draft
	if d == nil {
		return
	}
	if cr.busy && strings.TrimSpace(d.text) != "" {
		a.showToast(i18n.T("herdr.dock.stillSending", "The last message is still being sent. Send this one when it's through."))
		return
	}
	if !d.canSend() {
		return
	}
	typed, atts := d.text, d.atts
	msg := hdcJoinMessage(atts, typed)
	if msg == "" {
		return
	}
	if w := sel.State.Snapshot.FindWorkspace(cr.ws.ID); w != nil {
		cr.ws = *w
	}
	cr.pending = msg
	cr.pendingTyped = typed
	cr.pendingAtts = atts
	cr.pendingItem = herdr.ChatItem{ID: "sending:wt", Kind: herdr.KindUser, Text: msg, Time: time.Now()}
	d.text, d.atts, d.caret, d.err = "", nil, 0, ""
	if cr.launch != nil {
		cr.launch.mpop.open, cr.launch.epop.open = false, false
	}
	a.hdsCreate(cr, cr.worktree)
}

// hdsWtSettingBase: the Default base branch setting is on. Its branch isn't
// named: a repository without it starts from its own default.
func (a *App) hdsWtSettingBase() bool {
	b, _ := a.settingAt("git.defaultBaseBranch").(string)
	return b != ""
}

func (a *App) hdsWtFromText(cr *hdsCreating) string {
	if b := strings.TrimSpace(cr.ws.Worktree.Base); b != "" {
		return i18n.T("herdr.worktree.fromBase", "From {{base}}", "base", b)
	}
	if a.hdsWtSettingBase() {
		return i18n.T("herdr.worktree.fromSetting", "From the base branch")
	}
	return i18n.T("herdr.worktree.fromDefault", "From the default branch")
}

func (a *App) hdsWtReadyDetail(cr *hdsCreating) string {
	if b := strings.TrimSpace(cr.ws.Worktree.Base); b != "" {
		return i18n.T("herdr.worktree.readyBase", "A fresh worktree from {{base}} will be created when you send your first message.", "base", b)
	}
	if a.hdsWtSettingBase() {
		return i18n.T("herdr.worktree.readySetting", "A fresh worktree from the base branch will be created when you send your first message.")
	}
	return i18n.T("herdr.worktree.readyDefault", "A fresh worktree from the default branch will be created when you send your first message.")
}

func hdsWtCardTitle(cr *hdsCreating, pane herdr.ChatPane) string {
	if len(cr.log) > 0 {
		switch cr.log[len(cr.log)-1].Step {
		case "send":
			return i18n.T("herdr.worktree.sendingMessage", "Sending message…")
		case "agent":
			return i18n.T("herdr.worktree.startingAgent", "Starting {{name}}…", "name", pane.AgentName())
		}
	}
	if !cr.worktree {
		return i18n.T("herdr.worktree.opening", "Opening chat…")
	}
	return i18n.T("herdr.worktree.creating", "Creating worktree…")
}

func hdsWtElapsed(since time.Time) string {
	if since.IsZero() {
		return ""
	}
	sec := int(time.Since(since).Seconds())
	if sec < 1 {
		return ""
	}
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	return fmt.Sprintf("%dm %02ds", sec/60, sec%60)
}

// hdsCreatingPage is the new tab while its worktree awaits creation or is
// being made: an immediately usable chat page for chat-capable agents, and
// a centered progress page for bare terminal tabs.
func (a *App) hdsCreatingPage(c *ui.Context, p *theme.Palette, sel hdsSel, cr *hdsCreating) {
	if cr.lazy {
		a.hdsLazyPage(c, p, sel, cr)
		return
	}
	ui.Column(c.Key("hds-creating")).Grow(1).FillWidth().MinHeight(0).Padding(0, 19.5).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Width(320).Gap(6.5).Padding(32.5, 0).AlignItems(ui.Center).Children(func() {
			if cr.err == "" {
				ui.Icon(c, hdciGitBranch).Size(19.5, 19.5).TextColor(p.MutedForeground.Alpha(0.7))
				ui.Text(c, i18n.T("herdr.worktree.creating", "Creating worktree…")).FontSize(14).FontWeight(500).LineHeight(1.4).TextColor(p.Foreground).TextAlign(ui.Center)
				ui.Text(c, a.hdsWtFromText(cr)).MaxWidth(320).FontSize(12.5).LineHeight(1.4).TextColor(p.MutedForeground).TextAlign(ui.Center).MaxLines(1).Ellipsis("…")
				hdsCreatingBar(c, p, 160)
				hdsCreatingLogRows(c, p, cr, hdsWtLogRows, hdsWtLogW, true, false)
				return
			}
			ui.Icon(c, apIAlertCircle).Size(19.5, 19.5).TextColor(p.Destructive)
			ui.Text(c, i18n.T("herdr.worktree.createFailed", "Couldn't create the worktree")).FontSize(14).FontWeight(500).LineHeight(1.4).TextColor(p.Foreground).TextAlign(ui.Center)
			ui.Text(c, cr.err).MaxWidth(320).FontSize(12.5).LineHeight(1.4).TextColor(p.MutedForeground).TextAlign(ui.Center).MaxLines(6).Ellipsis("…").Selectable()
			ui.Row(c).Margin(9.75, 0, 0, 0).Gap(8).Children(func() {
				if g4Btn(c, p, g4B{v: g4Outline, label: i18n.T("herdr.worktree.without", "Open without worktree"), disabled: cr.busy}).Clicked() && !cr.busy {
					a.hdsCreate(cr, false)
				}
				if g4Btn(c, p, g4B{v: g4Primary, label: i18n.T("herdr.worktree.retry", "Try again"), disabled: cr.busy}).Clicked() && !cr.busy {
					a.hdsCreate(cr, true)
				}
			})
		})
	})
}

func (a *App) hdsLazyPage(c *ui.Context, p *theme.Palette, sel hdsSel, cr *hdsCreating) {
	if !cr.busy && cr.pending == "" {
		if w := sel.State.Snapshot.FindWorkspace(cr.ws.ID); w != nil {
			cr.ws = *w
		}
	}
	if cr.draft == nil {
		cr.draft = &hdcDraft{caret: -1, hov: -1, focus: true}
	}
	ps := cr.paneSt(a, sel)
	pane := ps.sel.Pane
	ui.Column(c.Key("hdc-main")).Grow(1).FillWidth().FillHeight().MinHeight(0).MinWidth(0).Children(func() {
		a.hdsLazyHeader(c, p, cr, pane)
		chatCol := ui.Column(c.Key("hdc-chat")).Grow(1).MinHeight(0).FillWidth().Padding(0, 0, 9.75, 9.75)
		colW, _ := a.paneHdcColWidths(chatCol, nil, chatCol.LayoutBounds().W)
		rowsL, rowsR, botL, botR := a.hdcColumn(colW)
		chatCol.Children(func() {
			if cr.pending == "" {
				ready := ui.Column(c.Key("hds-wt-ready")).Grow(1).FillWidth().MinHeight(0)
				a.cmpNoteFree(ready) // composer_expand.go
				ready.Padding(0, rowsR, 0, rowsL).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
					ui.Column(c).MaxWidth(360).Gap(6.5).Padding(24, 0).AlignItems(ui.Center).Children(func() {
						if cr.worktree {
							ui.Icon(c, hdciGitBranch).Size(18, 18).TextColor(p.MutedForeground.Alpha(0.6))
							ui.Text(c, i18n.T("herdr.worktree.ready", "New worktree chat")).FontSize(14).FontWeight(500).LineHeight(1.4).TextColor(p.Foreground).TextAlign(ui.Center)
							ui.Text(c, a.hdsWtReadyDetail(cr)).MaxWidth(340).FontSize(12.5).LineHeight(1.45).TextColor(p.MutedForeground).TextAlign(ui.Center)
							return
						}
						ui.Text(c, i18n.T("herdr.launch.ready", "New {{name}} chat", "name", pane.AgentName())).FontSize(14).FontWeight(500).LineHeight(1.4).TextColor(p.Foreground).TextAlign(ui.Center)
					})
				})
			} else {
				sc := &ps.scroll
				if cr.pinBottom {
					sc.Y = math.MaxFloat32
					cr.pinBottom = false
				}
				wrap := ui.Box(c.Key("hdc-scroll-wrap")).Grow(1).MinHeight(0).FillWidth()
				a.cmpNoteFree(wrap)
				wrap.Children(func() {
					ui.Scroll(c.Key("hdc-scroll")).TrackScroll(sc).Absolute().Left(0).Top(0).Right(0).Bottom(0).Children(func() {
						ui.Column(c.Key("hdc-rows")).FillWidth().Gap(18).Padding(19.5, rowsR, 19.5, rowsL).LineHeight(1.4).Children(func() {
							hdcRise(c, "pending-msg", 10, 320*time.Millisecond, true, func() {
								a.hdcUserBubble(c, p, ps, &cr.pendingItem)
							})
							hdcRise(c, "wt-progress", 8, 280*time.Millisecond, true, func() {
								a.hdsLazyCard(c, p, cr, pane)
							})
						})
					})
				})
			}
			ui.Column(c.Key("hdc-bottom")).FillWidth().Shrink(0).Padding(0, botR, 0, botL).Children(func() {
				a.hdsLazyComposer(c, p, sel, cr, ps, pane)
			})
		})
	})
}

func (a *App) hdsLazyHeader(c *ui.Context, p *theme.Palette, cr *hdsCreating, pane herdr.ChatPane) {
	head := ui.Row(c.Key("hdc-head")).Height(39).Shrink(0).AlignItems(ui.Center).Gap(9.75).PaddingStart(22).PaddingEnd(18)
	if a.cv.barStart > 0 && sbNavInCluster() {
		head.Margin(-topBarH+chromeMid-39/2, 0, 0, 0).PaddingStart(max(a.cv.barStart, 22)).PaddingEnd(a.hdcHeadEnd(p.Dark)).DragWindow()
	}
	head.Children(func() {
		ui.Row(c.Key("hdc-title")).MinWidth(0).Shrink(1).ClipX().AlignItems(ui.Center).Gap(6.5).Children(func() {
			if pane.WorkspaceLabel != "" {
				ui.Text(c, pane.WorkspaceLabel).FontSize(13).LineHeight(16.25 / 13).TextColor(p.MutedForeground).Shrink(0).SingleLine()
				ui.Text(c, "/").FontSize(12).TextColor(p.MutedForeground.Alpha(.5)).Shrink(0)
			}
			ui.Text(c, pane.ConversationTitle()).FontSize(13).LineHeight(16.25 / 13).FontWeight(500).TextColor(p.Foreground).
				SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
		})
		if cr.worktree {
			tag := strings.TrimSpace(cr.ws.Worktree.Base)
			if tag == "" {
				tag = i18n.T("herdr.worktree.hint", "worktree")
			}
			z6Title(c, p, ui.Row(c.Key("hdc-branch")).AlignItems(ui.Center).Gap(3.25).MinWidth(39).Shrink(2), a.hdsWtFromText(cr)).Children(func() {
				ui.Icon(c, hdciGitBranch).Size(9.75, 9.75).TextColor(p.MutedForeground).Shrink(0)
				ui.Text(c, tag).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			})
		}
		ui.Spacer(c.Key("hdc-head-spacer")).Grow(1)
	})
}

// hdsLazyCard sits directly beneath the queued first message while the
// worktree is made and the agent boots: no box and no progress bar, a title
// with the time so far, and the steps strung on a hairline, each done one
// keeping how long it took. On failure the steps stay, the failing one
// marked, with the error and the ways on under them.
func (a *App) hdsLazyCard(c *ui.Context, p *theme.Palette, cr *hdsCreating, pane herdr.ChatPane) {
	failed := cr.err != ""
	ui.Column(c.Key("hds-creating")).FillWidth().MaxWidth(420).AlignItems(ui.Start).Children(func() {
		ui.Row(c.Key("head")).FillWidth().Height(20).AlignItems(ui.Center).Gap(8).Children(func() {
			title := hdsWtCardTitle(cr, pane)
			if failed {
				title = i18n.T("herdr.worktree.createFailed", "Couldn't create the worktree")
				if !cr.worktree {
					title = i18n.T("herdr.launch.openFailed", "Couldn't open the chat")
				}
			}
			ui.Text(c.Key("title"), title).Shrink(1).MinWidth(0).FontSize(13).FontWeight(500).LineHeight(1.35).TextColor(p.Foreground).SingleLine().Ellipsis("…")
			if cr.worktree {
				ui.Text(c.Key("from"), a.hdsWtFromText(cr)).Shrink(2).MinWidth(0).FontSize(12).LineHeight(1.35).TextColor(p.MutedForeground.Alpha(0.6)).SingleLine().Ellipsis("…")
			}
			ui.Spacer(c.Key("sp")).Grow(1)
			if el := hdsWtElapsed(cr.started); el != "" && !failed {
				ui.Text(c.Key("el"), el).Shrink(0).FontSize(12).LineHeight(1.35).FontFeatures("tnum").TextColor(p.MutedForeground.Alpha(0.6)).SingleLine()
			}
		})
		if len(cr.log) > 0 {
			hdsWtTimeline(c, p, cr, failed)
		}
		if failed {
			ui.Text(c, cr.err).Margin(8, 0, 0, hdsWtTextInset).FillWidth().FontSize(12).LineHeight(1.45).TextColor(p.MutedForeground).TextAlign(ui.Start).MaxLines(6).Ellipsis("…").Selectable()
			ui.Row(c).Margin(10, 0, 0, hdsWtTextInset).Gap(8).Children(func() {
				wt := cr.worktree
				if wt && g4Btn(c, p, g4B{v: g4Outline, label: i18n.T("herdr.worktree.without", "Open without worktree"), disabled: cr.busy}).Clicked() && !cr.busy {
					a.hdsCreate(cr, false)
				}
				if g4Btn(c, p, g4B{v: g4Primary, label: i18n.T("herdr.worktree.retry", "Try again"), disabled: cr.busy}).Clicked() && !cr.busy {
					a.hdsCreate(cr, wt)
				}
			})
		}
	})
}

// hdsWtTextInset is where a timeline step's words start: past its mark.
const hdsWtTextInset = float32(11 + 10)

// hdsWtTimeline is the steps so far on a hairline: a check for each done
// one, with how long it took on the right; a breathing dot on the one in
// hand, or a cross when it failed.
func hdsWtTimeline(c *ui.Context, p *theme.Palette, cr *hdsCreating, failed bool) {
	const lh = float32(22)
	ui.Column(c.Key("hds-wt-timeline")).FillWidth().Margin(6, 0, 0, 0).Children(func() {
		for i := range cr.log {
			ln := &cr.log[i]
			text := hdsWtStepText(ln.WorktreeStep)
			if text == "" {
				continue
			}
			last := i == len(cr.log)-1
			row := ui.Row(c.Key(hdsWtLineKey(i))).FillWidth().Height(lh).Gap(10).AlignItems(ui.Center)
			if !ln.shown {
				row.Jump("in", 0)
				ln.shown = true
			}
			v := row.AnimateWith("in", 1, 220*time.Millisecond, hdsWtEase)
			row.Opacity(v).Translate(0, (1-v)*4)
			row.Children(func() {
				if i > 0 {
					// The hairline from the mark above, stopping short of both marks.
					ui.Box(c.Key("rail")).Absolute().Left(5).Top(-4).Size(1, 8).Background(p.Foreground.Alpha(0.12)).PassThrough()
				}
				ui.Box(c.Key("mark")).Size(11, 11).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
					switch {
					case last && failed:
						ui.Icon(c, hdciXBold).Size(8.5, 8.5).TextColor(p.Destructive.Alpha(0.85))
					case last:
						dot := ui.Box(c.Key("dot")).Size(4, 4).Radius(2)
						t := dot.PaintLoop("breathe", 1400*time.Millisecond, ui.Linear)
						paintBgAlpha(dot, p.Foreground, func(pt *ui.Painter) float32 {
							return float32(0.35 + 0.55*(1-math.Abs(float64(2*t(pt)-1))))
						})
					default:
						ui.Icon(c, hdciCheck).Size(11, 11).TextColor(p.MutedForeground.Alpha(0.6))
					}
				})
				col := p.MutedForeground
				switch {
				case last && failed:
					col = p.Destructive.Alpha(0.85)
				case last:
					col = p.Foreground.Alpha(0.9)
				}
				ui.Text(c.Key("tx"), text).Grow(1).Shrink(1).MinWidth(0).FontSize(12).LineHeight(lh / 12).TextColor(col).MaxLines(1).Ellipsis("…")
				if last {
					return
				}
				d := cr.log[i+1].at.Sub(ln.at)
				if ln.at.IsZero() || d < 0 {
					return
				}
				du := ui.Text(c.Key("dur"), hdsWtStepDur(d)).Shrink(0).FontSize(11).LineHeight(lh / 11).FontFeatures("tnum").TextColor(p.MutedForeground.Alpha(0.55)).SingleLine()
				if !ln.durShow {
					du.Jump("o", 0)
					ln.durShow = true
				}
				du.Opacity(du.AnimateWith("o", 1, 200*time.Millisecond, hdsWtEase))
			})
		}
	})
}

// hdsWtStepDur is how long a step took, in tenths of a second under a
// minute ("0.4s", "12.3s") and minutes and seconds after.
func hdsWtStepDur(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	sec := int(d.Seconds())
	return fmt.Sprintf("%dm %02ds", sec/60, sec%60)
}

func (a *App) hdsLazyComposer(c *ui.Context, p *theme.Palette, sel hdsSel, cr *hdsCreating, ps *hdcPaneSt, pane herdr.ChatPane) {
	d := cr.draft
	if !a.hds.worktree.open {
		a.hdcRedirect(c, ps, d)
	}
	agent := herdr.SlashAgent(pane.Agent, "")
	builtins := herdr.BuiltinSlashCommands(agent)
	query, asked := "", false
	if len(d.atts) == 0 {
		query, asked = herdr.SlashQuery(d.text)
	}
	// Load custom, plugin and project slash commands before the first message
	// is sent (Discord: humorce), passing the workspace cwd since the pane
	// has not been created yet. Prefetch once on tab open and refresh after
	// 60s when "/" is typed.
	var backend *herdr.ChatBackend
	if ps != nil && ps.sel != nil {
		backend = ps.sel.Backend
	}
	ownKey := agent + "\x00" + cr.cwd
	if backend != nil && agent != "" && len(builtins) > 0 && (d.ownFor != ownKey || (asked && time.Since(d.ownAt) >= time.Minute)) {
		d.ownFor, d.ownAt = ownKey, time.Now()
		b, cwd := backend, cr.cwd
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			own := b.CommandsAt(ctx, "", cwd, agent)
			cancel()
			a.update(func() {
				if d.ownFor == ownKey {
					d.own = own
				}
			})
		}()
	}
	var matches []herdr.SlashCommand
	if asked {
		matches = herdr.MatchSlashCommands(herdr.MergeSlashCommands(builtins, d.own), query)
	}
	mSigil := herdr.MentionSigil(agent)
	mQuery, mAt, mAsked := "", 0, false
	if !asked && mSigil != "" {
		mQuery, mAt, mAsked = herdr.MentionQueryOf(mSigil, d.text)
	}
	if backend != nil && mSigil != "" && (d.mentionsFor != ownKey || (mAsked && time.Since(d.mentionsAt) >= time.Minute)) {
		d.mentionsFor, d.mentionsAt = ownKey, time.Now()
		b, cwd := backend, cr.cwd
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			list := b.MentionsAt(ctx, "", cwd, agent)
			cancel()
			a.update(func() {
				if d.mentionsFor == ownKey {
					d.mentions = list
				}
			})
		}()
	}
	sigil := "/"
	if mAsked {
		sigil, matches = mSigil, herdr.MatchMentions(mSigil, d.mentions, mQuery)
	}
	if d.closed && d.closedAt != d.text {
		d.closed = false
	}
	commandsOpen := len(matches) > 0 && !d.closed
	if d.sel >= len(matches) {
		d.sel = 0
	}
	pick := func(cmd herdr.SlashCommand) {
		if mAsked {
			d.text = d.text[:mAt] + herdr.MentionText(mSigil, cmd.Name) + " "
		} else {
			d.text = "/" + cmd.Name + " "
		}
		d.caret, d.focus = utf8.RuneCountInString(d.text), true
	}

	expanded := false
	submit := func() {
		can := d.canSend() && !cr.busy
		a.hdsLazySubmit(cr, sel)
		if can && d.text == "" { // it went
			a.cmpSetExpanded(cmpExpandHdc(ps.key), false)
		}
	}
	col := ui.Column(c.Key("hdc-composer")).FillWidth().Gap(6.5)
	dragging := col.FileDragOver()
	if files := col.DroppedFiles(); len(files) > 0 {
		a.hdcAttachPaths(ps, d, files)
	}
	col.Children(func() {
		if d.err != "" {
			ui.Text(c.Key("err"), d.err).FontSize(12).TextColor(p.Destructive).Padding(0, 3.25).TextAlign(ui.Start).FillWidth()
		}
		card := ui.Column(c.Key("card")).FillWidth()
		cardR := n1ConcentricRadius(c, card.Bounds(), 14)
		card.Radius(cardR)
		bg := p.Background
		if p.Dark {
			bg = p.Foreground.Alpha(.04)
		}
		ring, lift := float32(.5), float32(.04)
		if card.FocusWithin() {
			ring, lift = 1, .06
		}
		card.Background(bg).Shadow(0, 0, 0, ring, p.Border).Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, lift))
		w3Composer(card)
		if dragging {
			card.Border(1, p.Foreground.Alpha(.4)).BorderStyle(ui.BorderDashed)
		}
		card.Children(func() {
			glEdgeOverlay(c, p, cardR, cr.busy && !dragging)
			anchor := ui.Box(c.Key("slash-anchor")).Absolute().Top(0).Left(0).Size(0, 0).PassThrough()
			a.hdcSlashPicker(c, p, d, anchor, matches, commandsOpen, sigil, pick)
			hdcReveal(c, "atts", len(d.atts) > 0, func() {
				ui.ScrollHorizontal(c.Key("atts-scroll")).FillWidth().Children(func() {
					row := ui.Row(c.Key("atts-row")).Gap(6.5).Padding(9.75, 9.75, 0, 9.75)
					kept := hdcKeepOn(c, row, d.atts, func(x *hdcAtt) string { return x.id }, hdcLeaveD)
					keys := make([]string, 0, len(kept))
					for _, k := range kept {
						if !k.Leaving {
							keys = append(keys, k.Key)
						}
					}
					flip := hdcFlipOn(c, row, keys, false)
					row.Children(func() {
						for _, k := range kept {
							a.hdcAttTile(c.Key(k.Key), p, ps, d, k.V, k.Leaving, row, flip)
						}
					})
					flip.Done()
				})
			})
			ph := i18n.T("herdr.composer.placeholder", "Message {{name}}", "name", pane.AgentName())
			// composer_expand.go: opened, Enter breaks the line
			exp := cmpExpandHdc(ps.key)
			expanded = a.cmpExpanded(exp)
			var ta ui.Element
			taBox := ui.Box(c.Key("ta-box")).FillWidth()
			taBox.Children(func() { ta = ui.TextAreaBase(c.Key("ta"), &d.text) })
			ta.Lines(1, 9).MinHeight(44).FillWidth().
				Placeholder(ph).Label(ph).
				PlaceholderColor(p.MutedForeground.Alpha(.6)).TextColor(p.Foreground).FontSize(textBody).LineHeight(1.5).
				Padding(9.75, cmpExpandPad, 3.25, 13).Background(ui.Transparent).BorderWidth(0).
				OnPaste(func(t string) bool { return a.hdcPaste(ps, d, t) }).
				OnTextKey(func(k ui.TextKey) bool {
					if k.Composing() {
						return false
					}
					if commandsOpen {
						n := len(matches)
						switch {
						case k.Key == ui.KeyDown || k.Key == ui.KeyTab && k.Mods&ui.Shift == 0 || k.Key == ui.KeyN && k.Mods == ui.Ctrl:
							d.sel, d.scroll = (d.sel+1)%n, true
							return true
						case k.Key == ui.KeyUp || k.Key == ui.KeyTab || k.Key == ui.KeyP && k.Mods == ui.Ctrl:
							d.sel, d.scroll = (d.sel-1+n)%n, true
							return true
						case k.Key == ui.KeyEnter:
							pick(matches[d.sel])
							k.SetText(d.text)
							return true
						case k.Key == ui.KeyEscape:
							d.closed, d.closedAt = true, k.Text()
							return true
						}
					}
					if k.Key == ui.KeyEnter && k.Mods&ui.Shift == 0 && (!expanded || k.Mods&ui.Cmd != 0) {
						d.text = k.Text()
						submit()
						return true
					}
					if k.Key == ui.KeyEnter && expanded && k.Mods&^ui.Shift == 0 {
						st, en := k.Selection()
						if s, at, ok := cmpMarkdownListEnter(k.Text(), st, en); ok { // composer_mdlist.go
							k.SetText(s)
							d.caret = at
							return true
						}
					}
					return false
				})
			w3Field(ta)
			if d.caret >= 0 {
				ta.SetTextSelection(d.caret, d.caret)
				d.caret = -1
			}
			if cr.typing = ta.Focused(); cr.typing {
				_, cr.caret = ta.TextSelection()
			}
			d.hdcMarks(c, ta, p, builtins, mSigil) // cmp_marks.go
			a.cmpExpandHeight(c, ta, exp, 44, false)
			taBox.Children(func() { a.cmpExpandButton(c, p, taBox, card, ta, exp, 6.5) })
			if d.focus {
				ta.Focus()
				d.focus = false
			}
			ui.Row(c.Key("tools")).FillWidth().AlignItems(ui.Center).Gap(3.25).Padding(0, 6.5, 6.5, 6.5).Children(func() {
				attach := ghostIcon{w: 22.75, radius: 11.375, icon: 13, fg: p.Foreground, disabled: len(d.atts) >= hdcMaxAtts}.
					build(c.Key("attach"), p, hdciPaperclip, i18n.T("herdr.composer.attach", "Attach files"))
				if attach.Clicked() && len(d.atts) < hdcMaxAtts && a.win != nil {
					win := a.win
					go func() {
						paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Multiple: true})
						if err != nil {
							log.Printf("herdr attach files: %v", err)
							a.update(func() { d.err = err.Error() })
							return
						}
						if len(paths) == 0 {
							return
						}
						a.update(func() { a.hdcAttachPaths(ps, d, paths) })
					}()
				}
				if cr.pending == "" {
					l := a.hdsLaunchOf(cr, ps.sel.Backend)
					a.hdsLaunchPickers(c, p, l, cr.busy)
					a.hdsLazyPermChip(c, p, cr, l)
					a.hdsAccountChip(c, p, cr)
				}
				ui.Box(c.Key("spacer")).Grow(1)
				a.hdcPromptOptAction(c, p, ps.key, d)
				a.hdcSendButton(c, p, d, false, expanded, submit)
			})
		})
	})
}

// hdsWtLogRows is how many steps the centered log reserves room for, so the
// heading above it never shifts as lines arrive.
const hdsWtLogRows = 6

// hdsWtStepText is a step as the log says it.
func hdsWtStepText(st herdr.WorktreeStep) string {
	d := st.Detail
	switch st.Step {
	case "repo":
		return i18n.T("herdr.worktree.step.repo", "Checking repository {{name}}", "name", d)
	case "fetch":
		return i18n.T("herdr.worktree.step.fetch", "Pulling the latest from {{remote}}", "remote", d)
	case "base":
		return i18n.T("herdr.worktree.step.base", "Starting from {{ref}}", "ref", d)
	case "dir":
		return i18n.T("herdr.worktree.step.dir", "Creating folder {{path}}", "path", d)
	case "branch":
		return i18n.T("herdr.worktree.step.branch", "Checking out branch {{branch}}", "branch", d)
	case "open":
		return i18n.T("herdr.worktree.step.open", "Opening the tab")
	case "agent":
		return i18n.T("herdr.worktree.step.agent", "Starting {{name}}", "name", d)
	case "send":
		return i18n.T("herdr.worktree.step.send", "Sending message")
	}
	return ""
}

// hdsWtLogW is the most the centred log is wide. Its lines start at its
// left edge, so the marks stand in a column.
const hdsWtLogW = float32(340)

// hdsWtLogWidth is how wide the log is: as its widest line so far, at
// most hdsWtLogW, so the block it makes sits centred under the bar
// rather than leaning left while the long lines are still to come.
func hdsWtLogWidth(c *ui.Context, log []hdsWtLine) float32 {
	w := float32(0)
	for _, ln := range log {
		text := hdsWtStepText(ln.WorktreeStep)
		if text == "" {
			continue
		}
		if tw, _ := c.MeasureText(0, ui.Span{Text: text, Size: 12}); tw > w {
			w = tw
		}
	}
	if w == 0 {
		return 0
	}
	return min(11+6.5+float32(math.Ceil(float64(w))), hdsWtLogW)
}

// hdsCreatingLogRows renders each step line with its status mark: completed
// steps show a check, the active step a breathing dot, and (when failed is
// true) the last step a destructive cross. With a width it is the centred
// log under the bar, as wide as its widest line up to that width; with none
// it fills the card it is in.
func hdsCreatingLogRows(c *ui.Context, p *theme.Palette, cr *hdsCreating, maxRows int, width float32, reserveHeight, failed bool) {
	const lh = float32(19.5)
	lines, off := cr.log, 0
	if len(lines) > maxRows {
		off = len(lines) - maxRows
		lines = lines[off:]
	}
	list := ui.Column(c.Key("hds-creating-log")).AlignItems(ui.Start)
	if width > 0 {
		list.Margin(16.25, 0, 0, 0)
		if w := min(hdsWtLogWidth(c, cr.log), width); w > 0 {
			// The first line sets it at once; a longer one later widens
			// it, the block moving to stay centred.
			if !cr.log[0].shown {
				list.Jump("w", w)
			}
			list.Width(list.AnimateWith("w", w, 240*time.Millisecond, hdsWtMove))
		}
	} else {
		list.Margin(9.75, 0, 0, 0).FillWidth()
	}
	if reserveHeight {
		list.Height(lh * float32(maxRows))
	}
	list.Children(func() {
		for i := range lines {
			ln := &lines[i]
			text := hdsWtStepText(ln.WorktreeStep)
			if text == "" {
				continue
			}
			last := i == len(lines)-1
			row := ui.Row(c.Key(hdsWtLineKey(off + i))).Height(lh).Gap(6.5).AlignItems(ui.Center)
			if width > 0 {
				row.MaxWidth(width)
			} else {
				row.FillWidth()
			}
			if !ln.shown {
				row.Jump("in", 0)
				ln.shown = true
			}
			v := row.AnimateWith("in", 1, 220*time.Millisecond, hdsWtEase)
			row.Opacity(v).Translate(0, (1-v)*4)
			row.Children(func() {
				ui.Box(c.Key("mark")).Size(11, 11).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
					if last && failed {
						ui.Icon(c, hdciXBold).Size(8.5, 8.5).TextColor(p.Destructive.Alpha(0.85))
						return
					}
					if last {
						dot := ui.Box(c.Key("dot")).Size(4, 4).Radius(2)
						t := dot.PaintLoop("breathe", 1400*time.Millisecond, ui.Linear)
						paintBgAlpha(dot, p.Foreground, func(pt *ui.Painter) float32 {
							return float32(0.35 + 0.35*(1-math.Abs(float64(2*t(pt)-1))))
						})
						return
					}
					ui.Icon(c, hdciCheck).Size(11, 11).TextColor(p.MutedForeground.Alpha(0.6))
				})
				col := p.MutedForeground.Alpha(0.6)
				if last && failed {
					col = p.Destructive.Alpha(0.85)
				} else if last {
					col = p.Foreground.Alpha(0.8)
				}
				ui.Text(c, text).Shrink(1).MinWidth(0).FontSize(12).LineHeight(lh / 12).TextColor(col).MaxLines(1).Ellipsis("…")
			})
		}
	})
}

// hdsWtLineKey keys a log line by its place in the whole log.
type hdsWtLineKey int

// hdsWtEase is the log lines' entry: a strong ease-out.
var hdsWtEase = ui.CubicBezier(.23, 1, .32, 1)

// hdsWtMove is the log widening on screen: a strong ease-in-out.
var hdsWtMove = ui.CubicBezier(.77, 0, .175, 1)

// hdsCreatingBar is a hairline with a third of it sweeping across, at a
// constant pace. width <= 0 spans the parent container's width.
func hdsCreatingBar(c *ui.Context, p *theme.Palette, width float32) {
	const h = float32(2)
	track := ui.Box(c.Key("hds-creating-bar")).Height(h).Radius(h / 2).Clip().Background(p.Foreground.Alpha(0.08))
	if width > 0 {
		track.Margin(11.375, 0, 0, 0).Width(width)
	} else {
		track.Margin(10, 0, 0, 0).FillWidth()
	}
	track.Children(func() {
		// A third of the track, from just before it to just past it,
		// swept as it paints (no build a frame).
		t := track.PaintLoop("sweep", 1200*time.Millisecond, ui.Linear)
		ui.Box(c).Absolute().Left(0).Top(0).WidthPercent(100.0 / 3).Height(h).Radius(h / 2).Background(p.Foreground.Alpha(0.5)).
			PaintTranslate(func(pt *ui.Painter, r ui.Rect) (float32, float32) { return r.W * (-1 + 4*t(pt)), 0 })
	})
}
