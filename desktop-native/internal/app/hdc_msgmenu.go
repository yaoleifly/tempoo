package app

// ---- Herdr chat message card: Read Aloud, Branch, and the "More" menu ----
//
// Aligns herdr chat's user and assistant message cards with Alma's own
// ChatMessageCard (messages_speak.go, msgmenu.go): Read Aloud on agent
// replies, Create Branch (forking the session into a new tab), and the
// same .message-menu portal with Copy as Markdown, Copy as Plain Text,
// Reply, Read Aloud, Retry, Edit, Rewind to here and Create Branch.

import (
	"context"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type hdcMsgMenuSt struct {
	open       string
	last       string
	h          float32
	flash      string
	flashUntil time.Time
	branching  bool
}

type hdcMsgMenuKey struct{}
type hdcTTSSpinKey struct{}

// hdcTTSActive reports whether key is currently synthesizing or playing aloud.
func (a *App) hdcTTSActive(key string) bool {
	if key == "" {
		return false
	}
	st := a.ttsPlayer()
	st.mu.Lock()
	active := st.playID == key && st.playStat != ""
	st.mu.Unlock()
	return active
}

// hdcTTSStat returns the TTS state ("", "loading", "playing") for key.
func (a *App) hdcTTSStat(key string) string {
	if key == "" {
		return ""
	}
	st := a.ttsPlayer()
	st.mu.Lock()
	stat := ""
	if st.playID == key {
		stat = st.playStat
	}
	st.mu.Unlock()
	return stat
}

// hdcReadAloud is Alma's Read Aloud toolbar button (messages_speak.go) for a
// herdr agent reply: spinner while synthesizing, primary ink while playing,
// second click stops.
func (a *App) hdcReadAloud(c *ui.Context, p *theme.Palette, btn ghostIcon, key, text string) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	stat := a.hdcTTSStat(key)
	label := i18n.T("chat.messageMenu.readAloud", "Read aloud")
	if stat != "" {
		label = i18n.T("chat.messageMenu.stopReading", "Stop reading")
	}
	b := btn
	b.dur = 200 * time.Millisecond
	if stat == "playing" {
		b.fg, b.hoverFg = p.Primary, p.Primary
	}
	var e ui.Element
	if stat == "loading" {
		e = ui.ButtonBase(c.Key("hdc-speak")).Size(b.w, b.w).Radius(b.radius).Label(label).Tooltip(label).Justify(ui.Center).AlignItems(ui.Center)
		if e.Hovered() {
			e.Background(b.hoverBg)
		}
		e.Children(func() {
			ic := ui.Icon(c, luLoaderCircle).Size(b.icon, b.icon).TextColor(b.fg)
			ic.Spinning(hdcTTSSpinKey{}, time.Second)
		})
	} else {
		e = b.build(c.Key("hdc-speak"), p, luVolume2, label)
	}
	if e.Clicked() && a.client != nil {
		a.ttsToggleSpeak(a.ttsPlayer(), key, trimmed)
	}
}

// hdcBranch forks ps's chat into a new tab at messageID ("after" keeps turns
// through messageID; "before" cuts before user messageID and pre-fills its
// text in the new tab's composer).
func (a *App) hdcBranch(ps *hdcPaneSt, messageID, mode string) {
	if ps == nil || ps.sel == nil || ps.sel.Backend == nil {
		return
	}
	s := a.hdcSt()
	if s.msgMenu.branching {
		return
	}
	s.msgMenu.branching = true
	b, hostID, paneID := ps.sel.Backend, ps.sel.HostID, ps.sel.Pane.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		res, err := b.Branch(ctx, paneID, messageID, mode)
		cancel()
		a.update(func() {
			s.msgMenu.branching = false
			if err != nil {
				a.pushToast(toastError, i18n.T("chat.branchFailed", "Couldn't create the branch"), err.Error())
				return
			}
			s.msgMenu.flash = "branch"
			s.msgMenu.flashUntil = time.Now().Add(msgFlash)
			if res.Text != "" {
				d := s.draft(hostID + ":" + res.PaneID)
				if d.text == "" && len(d.atts) == 0 {
					clean := hdcDisplayQueued(res.Text)
					d.text, d.caret, d.focus = clean, utf8.RuneCountInString(clean), true
				}
			}
			a.hdsOpenNewPane(hostID, res.PaneID)
		})
	}()
}

// hdcMsgMenuOpts describes the items shown in a herdr message's "More" menu.
type hdcMsgMenuOpts struct {
	key        string           // unique menu id (e.g. "ux58:a1" or "ux58u:u1")
	text       string           // raw markdown text to copy / read aloud
	at         time.Time        // message timestamp (optional)
	isUser     bool             // user bubble vs assistant reply
	ttsKey     string           // non-empty on assistant replies to offer Read Aloud
	reply      func()           // Reply/Quote callback
	retryUser  *herdr.ChatItem  // turn user item to retry (nil if unavailable)
	editUser   *herdr.ChatItem  // user item to edit (nil on assistant replies / unrewindable)
	rewindID   string           // user message ID for Rewind to here (empty if unavailable)
	branchID   string           // message ID to branch at (empty if unavailable)
	branchMode string           // "after" or "before"
}

// hdcMessageMenu is Alma's .message-menu portal (msgmenu.go) for a herdr chat
// message card.
func (a *App) hdcMessageMenu(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, anchor ui.Element, opts hdcMsgMenuOpts) {
	mm := &a.hdcSt().msgMenu
	if mm.open != opts.key {
		if mm.last == opts.key {
			mm.last = ""
		}
		return
	}
	entering := mm.last != opts.key
	if entering {
		mm.last, mm.flash, mm.h = opts.key, "", 0
	}
	measured := !entering
	now := c.Now()
	flash := ""
	if mm.flash != "" {
		if left := mm.flashUntil.Sub(now); left > 0 {
			flash = mm.flash
			c.After(left)
		} else {
			mm.flash, mm.open = "", ""
			return
		}
	}
	ww, wh := c.Size()
	ab := anchor.Bounds()
	place := func(h float32) (top, left, offset float32, up bool) {
		if h <= 0 {
			h = msgMenuFallback
		}
		below, above := wh-(ab.Y+ab.H), ab.Y
		up = below < h && above > below
		top = ab.Y + ab.H + msgMenuGap
		offset = float32(msgMenuOffset)
		if up {
			top, offset = ab.Y-h-msgMenuGap, -msgMenuOffset
		}
		top = min(max(top, msgMenuGap), max(msgMenuGap, wh-h-msgMenuGap))
		left = max(msgMenuGap, ab.X)
		left = a.a1MenuClampX(left, ww)
		dpr := c.DeviceScale()
		top = float32(math.Round(float64(top*dpr))) / dpr
		left = float32(math.Round(float64(left*dpr))) / dpr
		return
	}

	green := ui.Hex("#709476")
	if p.Dark {
		green = ui.Hex("#9ac3a4")
	}
	hover := p.Muted.Alpha(.5)
	fg := p.PopoverForeground
	close := func() { mm.open = "" }
	flashThen := func(kind string) {
		mm.flash, mm.flashUntil = kind, c.Now().Add(msgFlash)
		c.After(msgFlash)
	}
	pick := func(kind string, icon *ui.SVG) (ui.Color, *ui.SVG) {
		if flash == kind {
			return green, luCheck
		}
		return fg, icon
	}

	ui.Overlay(c, func() {
		panel := ui.Scroll(c.Key("hdc-message-menu"))
		if b := panel.Bounds(); measured && b.H > 0 {
			if mm.h == 0 {
				panel.Jump(hdcMsgMenuKey{}, 0)
			}
			mm.h, a.a1().menuW = b.H, b.W
		} else {
			measured = false
		}
		mh := mm.h
		if wh > 0 && mh > 0 {
			mh = min(mh, max(1, wh-2*msgMenuGap))
		}
		top, left, offset, up := place(mh)
		popShadow(panel.Absolute().Left(left).Top(top).MinWidth(msgMenuMinW).
			Radius(radiusXl).Border(1, p.Border).Background(p.Popover.Alpha(.95)).Clip(), p)
		if wh > 0 {
			panel.MaxHeight(max(1, wh-2*msgMenuGap)).ScrollbarInsets(mrCtxPad, 1, mrCtxPad, 0)
		}
		if !measured {
			panel.Jump(hdcMsgMenuKey{}, 0)
		}
		u := panel.AnimateWith(hdcMsgMenuKey{}, 1, msgMenuPop, func(t float32) float32 { return t })
		op, y, sc, blur := messageMenuReveal(u, offset)
		if !measured {
			op = 0
			panel.PassThrough().IgnoreInput(true)
		}
		oy := float32(0)
		if up {
			oy = 1
		}
		panel.Padding(3.25, 0).TransformOrigin(.5, oy).Opacity(op).Scale(sc, sc).Translate(0, y)
		if blur > 0.05 {
			panel.Blur(blur)
		}
		panel.BackdropBlur(24)
		panel.Children(func() {
			if !opts.at.IsZero() {
				at := opts.at.UTC().Format(time.RFC3339Nano)
				ui.Row(c).Height(msgMenuRow).Padding(0, 9.75).AlignItems(ui.Center).Children(func() {
					ui.Text(c, fxSentAtFull(at)).FontSize(textXs).LineHeight(float32(msgMenuRow) / textXs).
						TextColor(p.MutedForeground.Alpha(.8)).MaxLines(1)
				})
				ui.Box(c).Height(1).Margin(3.25, 0).Background(p.Border)
			}
			if col, icon := pick("md", luCopy); a.msgMenuItem(c, p, "copy-md", icon, i18n.T("chat.messageMenu.copyAsMarkdown", "Copy as Markdown"), col, hover, true, nil).Clicked() {
				c.WriteClipboard(opts.text)
				flashThen("md")
			}
			if col, icon := pick("plain", luCopy); a.msgMenuItem(c, p, "copy-plain", icon, i18n.T("chat.messageMenu.copyAsPlainText", "Copy as Plain Text"), col, hover, true, nil).Clicked() {
				c.WriteClipboard(markdownToPlain(opts.text))
				flashThen("plain")
			}
			if opts.reply != nil {
				if a.msgMenuItem(c, p, "reply", n3aIcReply, i18n.T("chat.reply.action", "Reply"), fg, hover, true, nil).Clicked() {
					opts.reply()
					close()
				}
			}
			if !opts.isUser && opts.ttsKey != "" && strings.TrimSpace(opts.text) != "" && a.client != nil {
				stat := a.hdcTTSStat(opts.ttsKey)
				lbl := i18n.T("chat.messageMenu.readAloud", "Read aloud")
				col := fg
				if stat != "" {
					lbl = i18n.T("chat.messageMenu.stopReading", "Stop reading")
					col = p.Primary
				}
				if a.msgMenuItem(c, p, "speak", luVolume2, lbl, col, hover, true, nil).Clicked() {
					a.ttsToggleSpeak(a.ttsPlayer(), opts.ttsKey, strings.TrimSpace(opts.text))
					close()
				}
			}
			canRetry := opts.retryUser != nil && ps != nil && hdcRewindable(ps.sel)
			canEdit := opts.editUser != nil && ps != nil && hdcRewindable(ps.sel)
			canRewind := opts.rewindID != "" && ps != nil && hdcRewindable(ps.sel)
			canBranch := opts.branchID != "" && ps != nil && hdcBranchable(ps.sel)
			if canRetry || canEdit || canRewind || canBranch {
				ui.Box(c).Height(1).Margin(3.25, 0).Background(p.Border)
			}
			if canRetry {
				busy := a.hdcSt().draft(ps.key).sending
				it := a.msgMenuItem(c, p, "retry", hdciRotateCw, i18n.T("common.retry", "Retry"), fg, hover, true, nil)
				if busy {
					it.Opacity(.5)
				}
				if it.Clicked() && !busy {
					a.hdcRetry(ps, opts.retryUser)
					close()
				}
			}
			if canEdit {
				if a.msgMenuItem(c, p, "edit", msgIcPencil, i18n.T("common.edit", "Edit"), fg, hover, true, nil).Clicked() {
					a.hdcStartEdit(ps, opts.editUser)
					close()
				}
			}
			if canRewind {
				if a.msgMenuItem(c, p, "rewind", luRotateCcw, i18n.T("herdr.rewind.toHere", "Rewind to here"), fg, hover, true, nil).Clicked() {
					a.hdcOpenRewind(a.hdcSt(), ps, opts.rewindID)
					close()
				}
			}
			if canBranch {
				branchLabel, branchFg, branchIcon := i18n.T("chat.messageMenu.createBranch", "Create Branch"), fg, luGitBranch
				switch {
				case flash == "branch":
					branchLabel, branchFg, branchIcon = i18n.T("chat.messageMenu.branchCreated", "Branch Created"), green, luCheck
				case mm.branching:
					branchLabel = i18n.T("chat.messageMenu.creatingBranch", "Creating Branch…")
				}
				br := a.msgMenuItem(c, p, "branch", branchIcon, branchLabel, branchFg, hover, true, nil)
				if mm.branching {
					br.Opacity(.7)
				}
				if br.Clicked() && !mm.branching {
					a.hdcBranch(ps, opts.branchID, opts.branchMode)
				}
			}
		})
		if panel.PressedOutside() {
			close()
		}
	})
}
