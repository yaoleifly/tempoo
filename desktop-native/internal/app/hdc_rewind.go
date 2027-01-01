package app

// ---- Rewind (herdr/rewind.go): Claude Code's /rewind, for every agent ----
//
// A sent message's hover row has Rewind, and /rewind in the composer asks
// which message first. The dialog offers what the host can do for that
// message — the code and the conversation, the conversation, or the code —
// with what putting the code back would change. Once done, the message
// goes back in the box, as Claude Code's does.

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type hdcRewindSt struct {
	open bool
	pres presence

	b        *herdr.ChatBackend
	pane     string
	draftKey string
	seq      int // the dialog's opening, so a late answer to an old one is dropped

	loading bool
	info    herdr.RewindInfo
	infoErr string

	// picking: opened by /rewind, the message is chosen here; msg is the
	// chosen one ("" while choosing), cursor the list's row.
	picking bool
	cursor  int
	msg     string
	mode    string

	preview        *herdr.RewindChanges
	previewFor     string // msg the preview is of
	previewLoading bool

	busy bool
	err  string

	// focused: the step the keyboard focus was last put on, so Enter
	// takes the row chosen or Rewind, not the Cancel a dialog opens on.
	focused string
}

// hdcRewindable tells a chat whose messages can be rewound to (local or
// paired remote computer — ChatBackend proxies /api/herdr/rewind* to it).
func hdcRewindable(sel *hdcSel) bool {
	return sel != nil && sel.Backend != nil && herdr.BuiltinSlashCommands(herdr.SlashAgent(sel.Pane.Agent, sel.Pane.SessionAgent)) != nil
}

// hdcBranchable tells a chat whose session can be forked into a new tab.
func hdcBranchable(sel *hdcSel) bool {
	return sel != nil && sel.Backend != nil && herdr.BranchableAgent(herdr.SlashAgent(sel.Pane.Agent, sel.Pane.SessionAgent))
}

// hdcOpenRewind opens the dialog on the pane's chat: at msgID, or, with
// none, at the list of messages.
func (a *App) hdcOpenRewind(s *hdcState, ps *hdcPaneSt, msgID string) {
	rw := &s.rewind
	if ps.sel == nil || ps.sel.Backend == nil || rw.busy {
		return
	}
	*rw = hdcRewindSt{
		open: true, pres: rw.pres, seq: rw.seq + 1,
		b: ps.sel.Backend, pane: ps.sel.Pane.ID, draftKey: ps.key,
		loading: true, picking: msgID == "", msg: msgID,
	}
	seq, b, pane := rw.seq, rw.b, rw.pane
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		info, err := b.RewindPoints(ctx, pane)
		cancel()
		a.update(func() {
			if rw.seq != seq {
				return
			}
			rw.loading, rw.info = false, info
			if err != nil {
				rw.infoErr = err.Error()
				return
			}
			if !info.Supported {
				rw.infoErr = hdcRewindReason(info.Reason)
				return
			}
			if rw.picking {
				rw.cursor = 0 // newest first
				return
			}
			a.hdcRewindChoose(rw, rw.msg)
		})
	}()
}

func hdcRewindReason(reason string) string {
	switch reason {
	case "remote":
		return i18n.T("herdr.rewind.remote", "Chats on another computer can't be rewound yet.")
	case "pane_not_found":
		return i18n.T("herdr.rewind.gone", "This chat's agent isn't running any more.")
	}
	return i18n.T("herdr.rewind.none", "This chat has nothing to rewind to yet.")
}

// hdcRewindPoints is the chat's messages, newest first.
func hdcRewindPoints(rw *hdcRewindSt) []herdr.RewindPoint {
	pts := rw.info.Points
	out := make([]herdr.RewindPoint, 0, len(pts))
	for i := len(pts) - 1; i >= 0; i-- {
		out = append(out, pts[i])
	}
	return out
}

func hdcRewindPoint(rw *hdcRewindSt) (herdr.RewindPoint, bool) {
	for _, pt := range rw.info.Points {
		if pt.ID == rw.msg {
			return pt, true
		}
	}
	return herdr.RewindPoint{}, false
}

// hdcRewindChoose picks msg, its best mode, and asks what its code would change.
func (a *App) hdcRewindChoose(rw *hdcRewindSt, msg string) {
	rw.msg, rw.err = msg, ""
	pt, ok := hdcRewindPoint(rw)
	if !ok {
		rw.infoErr = herdr.RewindErrorMessage("message_not_found", "")
		return
	}
	rw.mode = ""
	if len(pt.Modes) > 0 {
		rw.mode = pt.Modes[0]
	}
	if rw.previewFor == msg || !(pt.Can(herdr.RewindCode) || pt.Can(herdr.RewindBoth)) {
		return
	}
	rw.preview, rw.previewFor, rw.previewLoading = nil, msg, true
	seq, b, pane := rw.seq, rw.b, rw.pane
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		ch, _ := b.RewindPreview(ctx, pane, msg)
		cancel()
		a.update(func() {
			if rw.seq == seq && rw.previewFor == msg {
				rw.preview, rw.previewLoading = ch, false
			}
		})
	}()
}

func (a *App) hdcRewindRun(s *hdcState) {
	rw := &s.rewind
	if rw.busy || rw.msg == "" || rw.mode == "" {
		return
	}
	rw.busy, rw.err = true, ""
	seq, b, pane, msg, mode, key := rw.seq, rw.b, rw.pane, rw.msg, rw.mode, rw.draftKey
	was := a.ux34AgentOf(a.hdcSelection())
	go func() {
		// A restart of the agent on the cut session can take a while.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		res, err := b.Rewind(ctx, pane, msg, mode)
		cancel()
		a.update(func() {
			if err == nil && was != nil && was.Pane == pane {
				a.ux34SessionMoved(was.Host, was.Session, res.Session) // ux34_side_agent.go
			}
			if rw.seq != seq {
				return
			}
			rw.busy = false
			if err != nil {
				rw.err = err.Error()
				return
			}
			rw.open = false
			if mode != herdr.RewindCode {
				// Claude Code's way: the message is back, to send again or change.
				d := s.draft(key)
				d.text = res.Text
				d.caret, d.focus = utf8.RuneCountInString(res.Text), true
			}
			a.showToast(hdcRewindDone(mode, res.Files))
		})
	}()
}

func hdcRewindDone(mode string, files int) string {
	switch mode {
	case herdr.RewindCode:
		return i18n.T("herdr.rewind.doneCode", "The code is back as it was. {{count}} files changed.", "count", fmt.Sprint(files))
	case herdr.RewindConversation:
		return i18n.T("herdr.rewind.doneChat", "Rewound the conversation. Your message is back in the box.")
	}
	return i18n.T("herdr.rewind.doneBoth", "Rewound the conversation and the code. Your message is back in the box.")
}

func hdcRewindModeLabel(mode string) string {
	switch mode {
	case herdr.RewindConversation:
		return i18n.T("herdr.rewind.modeChat", "Restore conversation")
	case herdr.RewindCode:
		return i18n.T("herdr.rewind.modeCode", "Restore code")
	}
	return i18n.T("herdr.rewind.modeBoth", "Restore code and conversation")
}

// hdcRewindSummary is the first line of a message, for a row.
func hdcRewindSummary(text string) string {
	t := strings.TrimSpace(hdcUserText(text))
	if i := strings.IndexByte(t, '\n'); i >= 0 {
		t = t[:i]
	}
	return t
}

// hdcRewindDialog is the dialog, built while open and as it leaves.
func (a *App) hdcRewindDialog(c *ui.Context, p *theme.Palette, s *hdcState) {
	rw := &s.rewind
	closeIt := func() {
		if !rw.busy {
			rw.open = false
		}
	}
	msgDialog(c, p, "hdc-rewind", &rw.pres, rw.open, closeIt, 480, func() {
		g4DlgHeader(c, p, i18n.T("herdr.rewind.title", "Rewind"), "")
		body := ui.Column(c.Key("rw-body")).Gap(6.5).Padding(0, sgStep16, 3.25, sgStep16)
		choosing := rw.msg == ""
		pts := hdcRewindPoints(rw)
		pt, havePt := hdcRewindPoint(rw)
		if rw.open && !rw.loading && rw.infoErr == "" && !rw.busy {
			// Keys, wherever the focus is: ↑↓ move, Enter goes on.
			switch {
			case choosing && len(pts) > 0:
				if body.OverlayShortcut(0, ui.KeyUp) && rw.cursor > 0 {
					rw.cursor--
				}
				if body.OverlayShortcut(0, ui.KeyDown) && rw.cursor < len(pts)-1 {
					rw.cursor++
				}
				if body.OverlayShortcut(0, ui.KeyEnter) {
					a.hdcRewindChoose(rw, pts[rw.cursor].ID)
				}
			case !choosing && havePt && len(pt.Modes) > 0:
				i := hdcIndexOf(pt.Modes, rw.mode)
				if body.OverlayShortcut(0, ui.KeyUp) && i > 0 {
					rw.mode = pt.Modes[i-1]
				}
				if body.OverlayShortcut(0, ui.KeyDown) && i < len(pt.Modes)-1 {
					rw.mode = pt.Modes[i+1]
				}
				if body.OverlayShortcut(0, ui.KeyEnter) {
					a.hdcRewindRun(s)
				}
			}
		}
		body.Children(func() {
			switch {
			case rw.loading:
				g4Sm(c, i18n.T("common.loading", "Loading…"), p.MutedForeground)
			case rw.infoErr != "":
				g4Sm(c, rw.infoErr, p.MutedForeground)
			case choosing:
				if len(pts) == 0 {
					g4Sm(c, hdcRewindReason(""), p.MutedForeground)
					return
				}
				hdcRewindList(c, p, rw, pts, func(id string) { a.hdcRewindChoose(rw, id) })
			case havePt:
				hdcRewindOptions(c, p, rw, pt)
			}
			if rw.err != "" {
				g4Xs(c, rw.err, p.Destructive)
			}
		})
		g4DlgFooter(c, func() {
			if rw.picking && !choosing {
				if g4Btn(c.Key("back"), p, g4B{v: g4Outline, label: i18n.T("common.back", "Back"), disabled: rw.busy}).Clicked() {
					rw.msg, rw.err = "", ""
				}
			} else if g4Btn(c.Key("cancel"), p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
				closeIt()
			}
			if choosing {
				return
			}
			label := i18n.T("herdr.rewind.action", "Rewind")
			if rw.busy {
				label = i18n.T("herdr.rewind.busy", "Rewinding…")
			}
			can := havePt && rw.mode != "" && !rw.loading && rw.infoErr == ""
			btn := g4Btn(c.Key("go"), p, g4B{v: g4Primary, label: label, disabled: rw.busy || !can})
			if step := "go:" + rw.msg; can && rw.focused != step {
				rw.focused = step
				btn.Focus()
			}
			if btn.Clicked() {
				a.hdcRewindRun(s)
			}
		})
	})
}

func hdcIndexOf(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return 0
}

// hdcRewindList is the chat's messages to choose from, newest first.
func hdcRewindList(c *ui.Context, p *theme.Palette, rw *hdcRewindSt, pts []herdr.RewindPoint, pick func(string)) {
	list := ui.Scroll(c.Key("rw-list")).MaxHeight(312).Margin(0, -6.5, 0, -6.5)
	list.Children(func() {
		ui.Column(c).Gap(1.625).Children(func() {
			for i, pt := range pts {
				row := ui.ButtonBase(c.Key(pt.ID)).Height(32.5).Padding(0, 8.125).Radius(swCardRadius).AlignItems(ui.Center).Gap(8.125).
					Label(hdcRewindSummary(pt.Text)).FocusRing(false) // the row's fill shows the choice
				if row.Hovered() && i != rw.cursor {
					rw.cursor = i
				}
				if i == rw.cursor {
					row.Background(p.Muted.Alpha(0.7))
					row.ScrollIntoView()
					if step := "pick:" + pt.ID; rw.focused != step {
						rw.focused = step
						row.Focus()
					}
				}
				row.Children(func() {
					ui.Text(c, hdcRewindSummary(pt.Text)).Grow(1).Shrink(1).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
					if !pt.Time.IsZero() {
						ui.Text(c, clockTime(pt.Time.UTC().Format(time.RFC3339Nano))).Shrink(0).FontSize(textXs).TextColor(p.MutedForeground)
					}
				})
				if row.Clicked() {
					pick(pt.ID)
				}
			}
		})
	})
}

// hdcRewindOptions is the message and the ways back.
func hdcRewindOptions(c *ui.Context, p *theme.Palette, rw *hdcRewindSt, pt herdr.RewindPoint) {
	quote := ui.Column(c.Key("rw-quote")).FillWidth().Radius(swCardRadius).Background(p.Muted).Padding(6.5, 9.75)
	quote.Children(func() {
		ui.Text(c, strings.TrimSpace(hdcUserText(pt.Text))).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(3)
	})
	if len(pt.Modes) == 0 {
		g4Sm(c, i18n.T("herdr.rewind.cannot", "This message can't be rewound to."), p.MutedForeground)
		return
	}
	ui.Column(c.Key("rw-modes")).Gap(1.625).Margin(3.25, -6.5, 0, -6.5).Children(func() {
		for _, m := range pt.Modes {
			on := m == rw.mode
			row := ui.ButtonBase(c.Key(m)).Height(32.5).Padding(0, 8.125).Radius(swCardRadius).AlignItems(ui.Center).Gap(8.125).
				Label(hdcRewindModeLabel(m)).Disabled(rw.busy)
			if on {
				row.Background(p.Muted.Alpha(0.7))
			} else if row.Hovered() {
				row.Background(rowHover(p))
			}
			row.Transition(colorFade(hoverDuration))
			row.Children(func() {
				hdcRewindRadio(c, p, on)
				ui.Text(c, hdcRewindModeLabel(m)).Grow(1).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
			})
			if row.Clicked() {
				rw.mode, rw.err, rw.focused = m, "", "" // Enter goes on to Rewind
			}
		}
	})
	if rw.mode == herdr.RewindConversation {
		return
	}
	var line string
	switch {
	case rw.previewLoading:
		line = i18n.T("herdr.rewind.checking", "Checking the code…")
	case rw.preview == nil:
	case rw.preview.Files == 0:
		line = i18n.T("herdr.rewind.noChanges", "The code hasn't changed since then.")
	default:
		line = i18n.T("herdr.rewind.changes", "{{count}} files go back (+{{add}} −{{del}}): {{paths}}",
			"count", fmt.Sprint(rw.preview.Files), "add", fmt.Sprint(rw.preview.Insertions), "del", fmt.Sprint(rw.preview.Deletions),
			"paths", hdcRewindPaths(rw.preview))
	}
	if line != "" {
		g4Xs(c, line, p.MutedForeground).MaxLines(2)
	}
}

func hdcRewindPaths(ch *herdr.RewindChanges) string {
	s := strings.Join(ch.Paths, ", ")
	if more := ch.Files - len(ch.Paths); more > 0 {
		s += fmt.Sprintf(" +%d", more)
	}
	return s
}

// hdcRewindRadio is a radio's dot.
func hdcRewindRadio(c *ui.Context, p *theme.Palette, on bool) {
	ring := ui.Box(c).Size(13, 13).Radius(6.5).Border(1.3, p.MutedForeground.Alpha(0.6)).Shrink(0).Justify(ui.Center).AlignItems(ui.Center)
	if on {
		ring.Border(1.3, p.Primary)
	}
	ring.Children(func() {
		if on {
			ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(p.Primary)
		}
	})
}
