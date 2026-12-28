package app

import (
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The title strip: TitleBar (macOS layout), HistoryNav and
// ThreadMetaSummary.

const (
	cvTitleH      = 2 * chromeMid // the hairline under the strip: as far below its line as the window's top is above it
	cvMetaW       = 240           // ThreadMetaSummary's w-[240px]
	cvMetaH       = 18            // h-[18px]
	cvTitleMaxW   = 200           // the collapsed title's max-w-[200px]
	cvNavMid      = chromeMid     // the middle of topBar's buttons, from its top
	cvTitleSlide  = 3.25
	cvTitleDur    = 500 * time.Millisecond // transition-all duration-500 ease-out
	cvShadowDur   = 200 * time.Millisecond // transition-shadow duration-200
	cvNavDur      = 200 * time.Millisecond // HistoryNav's transition-opacity duration-200
	cvSettleDelay = 70 * time.Millisecond
	cvSettleDur   = 160 * time.Millisecond
)

var cvSettleEase = ui.CubicBezier(.22, 1, .36, 1)

type (
	cvTitleKey  struct{}
	cvSettleKey struct{}
)

// cvTitleShadow is showBottomShadow: once the message list is scrolled
// past 10px, shadow-[0_2px_8px_rgba(0,0,0,0.15)] border-b border-border/50
// fade in over 200ms. Build it first in the strip, so it paints under.
func (a *App) cvTitleShadow(c *ui.Context, p *theme.Palette) {
	on := false
	if a.tdShowing(a.current) {
		on = a.td.scroll[a.td.seg].Y > 10 // td_today.go
	} else if a.current != "" {
		if ts := a.states[a.current]; ts != nil && ts.data != nil && len(ts.data.Messages) > 0 {
			on = ts.list.Offset() > 10
		}
	}
	bar := ui.Box(c.Key("cv-title-shadow")).Absolute().Left(0).Right(0).Top(0).Height(cvTitleH).PassThrough()
	v := fadeValue(bar, cvTitleKey{}, boolf(on), cvShadowDur)
	if v <= 0 {
		return
	}
	// The strip is transparent, and its shadow falls past the h-12 box,
	// where the main column's overflow clips it: only the border shows.
	// (A filled bar would also paint over the HistoryNav buttons.)
	bar.BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.5 * v))
}

// cvNavButton is HistoryNav's ghost icon button: opacity-60, hover
// opacity-100, disabled opacity-20, all over 200ms, with its Radix
// tooltip in place of the native one.
func (a *App) cvNavButton(c *ui.Context, p *theme.Palette, icon *ui.SVG, back bool) ui.Element {
	enabled := a.canGoForward()
	if back {
		enabled = a.canGoBack()
	}
	label := a.cvNavLabel(back)
	b := ui.ButtonBase(c).Size(iconBtn, iconBtn).Radius(radiusXl).Label(label).Disabled(!enabled).Justify(ui.Center).AlignItems(ui.Center)
	hovered := b.Hovered() && enabled
	if hovered {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(cvNavDur))
	mgPress(b, .9, b.Pressed() && enabled)
	o := float32(0.6)
	switch {
	case !enabled:
		o = 0.2
	case hovered:
		o = 1
	}
	if o = fadeValue(b, dimKey{}, o, cvNavDur); o < 1 {
		b.Opacity(o)
	}
	b.Children(func() {
		ui.Icon(c, icon).Size(iconSize, iconSize).TextColor(p.Foreground)
	})
	// The tooltip shows only while there is an entry to go to.
	tip := &a.cv.fwdTip
	id := "goForward"
	if back {
		tip, id = &a.cv.backTip, "goBack"
	}
	tip.hover(c, hovered, cvTipDelay)
	sc := a.kbTipKeys(id) // as every other tip spells its keys: ⌘[ on a Mac, Ctrl+[ elsewhere
	a.cvTooltip(c, p, tip, b, "cv-nav-tip-"+id, 0, func() {
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground).MaxWidth(240).MaxLines(1).Ellipsis("…")
		if sc != "" {
			ui.Text(c, sc).Font(theme.FontMono).FontSize(8.667).LineHeight(11.25/8.667).TextColor(p.MutedForeground).
				Padding(1.625, 4.875).Radius(radiusXs).Background(p.Muted.Alpha(0.5)).MarginStart(6.5)
		}
	})
	return b
}

// cvNavLabel is HistoryNav's label: "Back to “title”" when the entry is
// another thread, else plain "Back" / "Forward".
func (a *App) cvNavLabel(back bool) string {
	stack := a.navFwd
	if back {
		stack = a.navBack
	}
	target := ""
	found := false
	for i := len(stack) - 1; i >= 0; i-- {
		if a.routeAlive(stack[i]) && stack[i] != a.cvRoute() {
			target, found = stack[i], true
			break
		}
	}
	if found && target != "" && !strings.HasPrefix(target, "/") && target != a.current {
		// With another computer picked, a chat in this one's history comes
		// back as that computer's open one (rcFront).
		of := a
		if k := a.rc.kids[a.rc.sel]; k != nil {
			of, target = k, k.current
		}
		if t := of.threadByID(target); t != nil {
			title := of.threadName(t)
			if title == "New Chat" || title == "" {
				title = i18n.T("chat.newChat", "New Chat")
			}
			if back {
				return i18n.T("chat.historyBackTo", "Back to “{{title}}”", "title", title)
			}
			return i18n.T("chat.historyForwardTo", "Forward to “{{title}}”", "title", title)
		}
	}
	if back {
		return i18n.T("chat.historyBack", "Back")
	}
	return i18n.T("chat.historyForward", "Forward")
}

// cvTitleCenter is the TitleBar's centered column: the collapsed thread
// title over ThreadMetaSummary in a thread, the "Alma" heading at home.
// Both fade and rise in over 500ms ease-out while the sidebar is hidden.
func (a *App) cvTitleCenter(c *ui.Context, p *theme.Palette) {
	collapsed := !a.sidebarShown
	// Centred on the line through the back/forward buttons, the window
	// buttons and the strip's right-hand icons, so the meta row sits level
	// with them (centred in the 39pt strip it rode 6pt above them).
	col := ui.Column(c.Key("cv-title-center")).Absolute().Left(0).Right(0).Top(0).Height(2 * cvNavMid).
		AlignItems(ui.Center).Justify(ui.Center).PassThrough()
	w3TitleCenter(col) // w3_retro.go: centred on the window, in the band
	if a.current == "" {
		if a.cv.page != "" || w3On() { // z6: retro hides the title bar's h1
			return
		}
		col.Children(func() {
			h := ui.Text(c.Key("cv-home-h1"), "Tempoo").FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground)
			ui.MarkBlock(h, false) // z6: an <h1>, a capture candidate even while faded out
			v := h.AnimateWith(cvTitleKey{}, boolf(collapsed), cvTitleDur, twEaseOut)
			if v < 1 {
				h.Opacity(v).Translate(0, cvTitleSlide*(1-v))
			}
		})
		return
	}
	if a.tbStripOn() {
		// The title strip (tb_strip.go) has the breadcrumb and the meta at
		// its ends; only Alma's Chat | Today stays in the middle.
		if a.tdPersonal() {
			col.Children(func() { a.tdSwitch(c, p) }) // td_today.go
		}
		return
	}
	t := a.threadByID(a.current)
	ts := a.states[a.current]
	col.Children(func() {
		box := ui.Column(c).Width(max(cvMetaW, cvTitleMaxW))
		box.Children(func() {
			if t != nil && !w3On() { // z6: retro hides the collapsed title
				title := t.Title
				if title == "New Chat" {
					title = i18n.T("chat.newChat", "New Chat")
				}
				pers := a.persThread(t.ID) // Alma's own conversation goes by her name, as its card does
				w := ui.Box(c.Key("cv-collapsed-title")).Width(cvTitleMaxW).Justify(ui.Center)
				v := w.AnimateWith(cvTitleKey{}, boolf(collapsed), cvTitleDur, twEaseOut)
				if !collapsed {
					// h-0: it collapses at once and fades out over the meta.
					w.Height(0)
				}
				if v > 0 {
					w.Opacity(v).Translate(0, cvTitleSlide*(1-v))
					w.Children(func() {
						if pers {
							ui.Text(c, persName()).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).
								MaxLines(1).Ellipsis("…").TextAlign(ui.Center).Grow(1)
							return
						}
						if bot := a.botTitled(t.ID); bot != nil {
							ui.Row(c.Key("cv-collapsed-bot")).Grow(1).MinWidth(0).Justify(ui.Center).AlignItems(ui.Center).Gap(6).Children(func() {
								botTitleFace(c, p, bot, 18, "collapsed")
								a.gwcRedact(ui.Text(c, bot.Name).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).
									MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0), p.Foreground, gwcCenter)
							})
							return
						}
						tt := ui.Text(c, m1TitleText(c, t.ID, title)).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).
							MaxLines(1).Ellipsis("…").TextAlign(ui.Center).Grow(1)
						m1TitleDecorate(c, p, tt, t.ID, title, true, true) // m1_title.go: .thread-title-thinking, the caret
						a.gwcRedact(tt, p.Foreground, gwcCenter)
					})
				}
			}
			if a.tdPersonal() { // td_today.go: Alma's conversation has Chat | Today there
				a.tdSwitch(c, p)
				return
			}
			a.cvMeta(c, p, t != nil && t.IsIncognito, ts)
		})
	})
}

// cvMetaLook is the meta's sizes. In the title strip its words sit on the
// breadcrumb's line and each icon is a tool's (tbToolIcon in a tbToolW
// box, the same hover): the centred band's 11pt words and 10pt icons
// were smaller than the tools at the strip's end and rode above the
// title's line (Discord: WuSix).
type cvMetaLook struct {
	strip   bool
	fs, lh  float32
	icon    float32
	iconTop float32 // the icon's nudge down to the words' line
}

func (a *App) cvMetaLook() cvMetaLook {
	if a.tbStripOn() {
		return cvMetaLook{strip: true, fs: textSm, lh: cvCrumbFs * cvCrumbLH / textSm, icon: tbToolIcon}
	}
	return cvMetaLook{fs: textXs, lh: lhXs, icon: 10, iconTop: 1.5}
}

// button styles b, one of the meta's buttons, and gives its colour: in
// the strip a tool's box, padded when it holds words.
func (l cvMetaLook) button(b ui.Element, p *theme.Palette, words bool) ui.Color {
	fg := z6rCrumbFg(p.MutedForeground, 0.8) // z6: #fff under retro
	if l.strip {
		l.box(b, p, words)
	}
	if b.Hovered() {
		fg = p.Foreground
	}
	return fadeColor(b, fgKey{}, fg, hoverDuration)
}

// box gives b a tool's box, padded when it holds words, and its hover fill.
func (l cvMetaLook) box(b ui.Element, p *theme.Palette, words bool) {
	b.Height(tbToolW).Radius(radiusMd).Justify(ui.Center)
	if words {
		b.Padding(0, 6)
	} else {
		b.Width(tbToolW)
	}
	if b.Hovered() {
		b.Background(p.Muted.Alpha(0.7))
	}
	b.Transition(colorFade(hoverDuration))
}

// cvMetaCount is the messages the meta counts.
func cvMetaCount(ts *threadState) int {
	n := 0
	if ts != nil && ts.data != nil {
		n = len(ts.data.Messages) + ts.lt.earlier // lt_window.go: the whole path
		for i := range ts.data.Messages {
			if recoveryInjected(&ts.data.Messages[i]) { // recovery_chip.go: not a message anyone sent
				n--
			}
		}
	}
	return n
}

func cvMetaCountText(n int) string {
	unit := i18n.T("chat.messages", "messages")
	if n == 1 {
		unit = i18n.T("chat.messageOne", "message")
	}
	return i18n.Counted(strconv.Itoa(n), unit)
}

// cvMetaCountPad is the room between the marks and the count in the title
// strip, as wide as a dot's.
const cvMetaCountPad = 3

// cvMetaCountW is the room the count takes in the title strip's meta,
// with the dot after it.
func (a *App) cvMetaCountW(c *ui.Context, ts *threadState) float32 {
	l := a.cvMetaLook()
	w, _ := c.MeasureText(0, ui.Span{Text: cvMetaCountText(cvMetaCount(ts)), Size: l.fs})
	d, _ := c.MeasureText(0, ui.Span{Text: "·", Size: l.fs})
	return cvMetaCountPad + w + d + 2*3 + 2*tbToolGap
}

// cvMeta is ThreadMetaSummary: incognito eye, message count, workspace
// and the session Outputs button.
func (a *App) cvMeta(c *ui.Context, p *theme.Palette, incognito bool, ts *threadState) {
	n := cvMetaCount(ts)
	ws := a.cvThreadWorkspace()
	l := a.cvMetaLook()
	row := ui.Row(c.Key("cv-meta")).Height(cvMetaH).AlignItems(ui.Center).Gap(4.875)
	if l.strip {
		// The buttons' boxes hold their own room, as the tools' do.
		row.Height(tbToolW).Gap(tbToolGap)
	} else {
		row.Width(cvMetaW).Clip().Justify(ui.Center) // centred in the title band
	}
	// The breadcrumb names the project already: the workspace button keeps
	// its icon, its path tip and its click, without saying the name twice.
	crumbed := false
	if a.tbStripOn() && ws != nil {
		if pw := a.threadProjectWS(a.current); pw != nil && pw.Path == ws.Path {
			crumbed = true
		}
	}
	n, incognito, ws = a.mrMetaDip(c, row, n, incognito, ws) // mr_title.go: the identity settle, with its blur
	row.Children(func() {
		a.cvMarks(c, p) // sb_marks.go: the chat's star (and pin)
		if incognito {
			eye := ui.Box(c).Size(12, 12).Margin(0.5, 0, 0, 0).Children(func() {
				ui.Icon(c, cviEyeOff).Size(12, 12).TextColor(p.Primary)
			})
			a.cv.incogTip.hover(c, eye.Hovered(), 0)
			a.cvTooltip(c, p, &a.cv.incogTip, eye, "cv-incog-tip", 0, func() {
				ui.Text(c, i18n.T("chat.incognito.enabled", "Incognito mode is ON - Memory features are disabled for this chat")).
					FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground)
			})
		}
		sep := !a.cv.metaLean // a dot goes before the next part
		if sep {
			count := ui.Text(c, cvMetaCountText(n)).FontSize(l.fs).LineHeight(l.lh).
				TextColor(p.MutedForeground).Shrink(0)
			if l.strip {
				count.Margin(0, 0, 0, cvMetaCountPad)
			}
		}
		if ws == nil {
			return
		}
		name := ws.Name
		if ws.IsSession && ws.Path != "" {
			name = filepath.Base(ws.Path)
		}
		dot := func() {
			if !sep {
				sep = true
				return
			}
			d := ui.Text(c, "·").FontSize(l.fs).LineHeight(l.lh).TextColor(z6rCrumbFg(p.MutedForeground, 0.5)).Shrink(0)
			if l.strip {
				d.Margin(0, 3)
			}
		}
		icon := func(svg *ui.SVG, fg ui.Color) {
			ui.Icon(c, svg).Size(l.icon, l.icon).TextColor(fg).Margin(l.iconTop, 0, 0, 0)
		}
		remote := a.cvWorkspaceIsRemote(ws)
		if name != "" && name != "Default" {
			title := ws.Path
			if ws.IsWorktree {
				title = i18n.T("workspace.worktree.badge", "Worktree") + " · " + ws.Path
			}
			if remote {
				// Remote SSH workspaces live on another host: hide the local
				// "Open folder" icon button so clicking it never opens the local
				// Finder / Windows user folder.
				if !crumbed {
					dot()
					ui.Row(c).Gap(3.25).AlignItems(ui.Center).Tooltip(title).Shrink(1).Children(func() {
						if ws.IsWorktree {
							icon(cviGitBranch, p.Primary.Alpha(0.8))
						}
						ui.Text(c, name).FontSize(l.fs).LineHeight(l.lh).TextColor(z6rCrumbFg(p.MutedForeground, 0.8)).MaxWidth(w3Num(80, 260)).MaxLines(1).Ellipsis("…")
					})
				} else if ws.Path != "" {
					dot()
				}
				a.ux35Crumb(c, p, ws.Path) // ux35_actions.go
			} else {
				dot()
				b := ui.ButtonBase(c).Gap(3.25).AlignItems(ui.Center).Label(title).Tooltip(title).Shrink(1)
				fg := l.button(b, p, !crumbed)
				b.Children(func() {
					if ws.IsWorktree {
						icon(cviGitBranch, p.Primary.Alpha(0.8))
					} else {
						icon(cviFolderOpen, fg)
					}
					if !crumbed {
						ui.Text(c, name).FontSize(l.fs).LineHeight(l.lh).TextColor(fg).MaxWidth(w3Num(80, 260)).MaxLines(1).Ellipsis("…")
					}
				})
				if b.Clicked() && ws.Path != "" && mygo.App.IsReady() {
					a.rcReveal(ws.Path) // rc_files.go
				}
				a.ux17EditorCrumb(c, p, ws.Path) // ux17_editor.go
				a.ux35Crumb(c, p, ws.Path)       // ux35_actions.go
			}
		}
		if !remote && ws.IsSession && ws.Path != "" {
			dot()
			b := ui.ButtonBase(c).Gap(3.25).AlignItems(ui.Center).Label(i18n.T("workspace.outputs.label", "Outputs")).Shrink(0)
			fg := l.button(b, p, true)
			b.Children(func() {
				icon(cviPackage, fg)
				ui.Text(c, i18n.T("workspace.outputs.label", "Outputs")).FontSize(l.fs).LineHeight(l.lh).TextColor(fg)
			})
			a.cv.outTip.hover(c, b.Hovered(), 0)
			a.cvTooltip(c, p, &a.cv.outTip, b, "cv-out-tip", 0, func() {
				ui.Text(c, i18n.T("workspace.outputs.tooltip", "Open this session's Outputs folder")).FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground)
			})
			if b.Clicked() {
				openExternal("file://" + strings.TrimRight(ws.Path, `/\`) + "/outputs")
			}
		}
	})
}

// cvWorkspaceIsRemote reports whether ws lives on a remote SSH host where
// opening ws.Path in the local Finder / File Explorer is impossible.
func (a *App) cvWorkspaceIsRemote(ws *api.CVWorkspace) bool {
	if ws == nil {
		return false
	}
	if ws.RemoteHostID != nil && *ws.RemoteHostID != "" {
		return true
	}
	if ws.ID != "" {
		if w := a.sbWorkspace(ws.ID); w != nil && w.RemoteHostID != nil && *w.RemoteHostID != "" {
			return true
		}
	}
	return false
}

// cvShowWorkspaceFolderButton reports whether the header's local open-folder
// button should be rendered for ws.
func (a *App) cvShowWorkspaceFolderButton(ws *api.CVWorkspace) bool {
	return ws != nil && ws.Name != "" && ws.Name != "Default" && !a.cvWorkspaceIsRemote(ws)
}

// cvThreadWorkspace is ChatLayout's workspace fetch for the open thread:
// its artifact workspace when artifacts are on, else its workspace,
// fetched once per id.
func (a *App) cvThreadWorkspace() *api.CVWorkspace {
	t := a.threadByID(a.current)
	if t == nil {
		return nil
	}
	id := ""
	if t.EnableArtifacts && t.ArtifactWorkspaceID != nil {
		id = *t.ArtifactWorkspaceID
	} else if t.WorkspaceID != nil {
		id = *t.WorkspaceID
	}
	if id == "" {
		return nil
	}
	if a.cv.ws == nil {
		a.cv.ws = map[string]*cvWorkspace{}
	}
	w := a.cv.ws[id]
	if w == nil {
		w = &cvWorkspace{}
		a.cv.ws[id] = w
		if cl := a.client; cl != nil {
			go func() {
				res, err := cl.CVWorkspace(a.ctx, id)
				a.update(func() {
					w.loaded = true
					if err == nil {
						w.w = res
					}
				})
			}()
		}
	}
	return w.w
}
