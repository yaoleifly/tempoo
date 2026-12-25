package app

// composer_expand.go: a message box that opens into a page to write in
// (X: @DesperateGuts). The button at the field's top right corner gives the
// text area most of the room the conversation has. Opened, Enter breaks the
// line and Cmd+Enter (Ctrl+Enter off macOS) sends, so a long message can't
// go out halfway through; sending, the button again or Esc closes it, and
// Enter sends as before. Alma's composer and a herdr agent's share it; Quick
// Chat's small window has no room for it.

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	cmpExpandDur   = 200 * time.Millisecond
	cmpExpandShowD = 125 * time.Millisecond
	cmpExpandBtn   = 19.5
	// cmpExpandPad is the text's right padding, so that the button never
	// covers a word, nor the text wraps anew as it comes and goes.
	cmpExpandPad = 27
	// cmpExpandTall: from three lines on the button stays without the
	// pointer, when a longer message is likely.
	cmpExpandTall = 66
	// cmpExpandKeep is what the conversation keeps of its room, and
	// cmpExpandHomeH the new chat page's tallest, whose column is narrow.
	cmpExpandKeep  = 96
	cmpExpandHomeH = 520
)

type (
	cmpExpandKey     struct{ key string }
	cmpExpandShowKey struct{}
)

// cmpExpandState is which composers are opened, by chat, while the app runs.
type cmpExpandState struct {
	open   map[string]bool
	moving map[string]bool
	// free is the height the conversation above the composer being built had
	// last frame, all of which the text area can grow into (cmpNoteFree).
	free float32
	last float32 // the opened height last given, for a composer's first frame
	// focus is the composer that had the keyboard last frame, for the
	// window's Esc.
	focus string
}

// cmpExpandHdc is a herdr pane's composer among the opened ones, its key
// as the pane's state has it.
func cmpExpandHdc(paneKey string) string { return "herdr:" + paneKey }

func (a *App) cmpExpanded(key string) bool { return a.cmp.expand.open[key] && !a.qwQuickChat() }

func (a *App) cmpSetExpanded(key string, on bool) {
	if !on {
		delete(a.cmp.expand.open, key)
		return
	}
	if a.cmp.expand.open == nil {
		a.cmp.expand.open = map[string]bool{}
	}
	a.cmp.expand.open[key] = true
}

// cmpExpandSendKey is the chord that sends from an opened composer: the
// user's own, unless that is the plain Enter that breaks the line there.
func cmpExpandSendKey(setting string) string {
	if setting == "Enter" {
		return kbSFormat(ui.Cmd, ui.KeyEnter)
	}
	return setting
}

// cmpExpandEscape closes the opened composer that has the keyboard. The
// window's Esc shortcut takes the key ahead of the text area's OnTextKey, so
// it asks here before it stops a turn.
func (a *App) cmpExpandEscape() bool {
	key := a.cmp.expand.focus
	if key == "" || !a.cmpExpanded(key) {
		return false
	}
	a.cmpSetExpanded(key, false)
	return true
}

// cmpNoteFree takes down the height of the conversation el, built right
// before its composer. Squeezed to nothing it still counts as noted.
func (a *App) cmpNoteFree(el ui.Element) { a.cmp.expand.free = el.LayoutBounds().H + .01 }

// cmpExpandTarget is the opened text area's height, when it is h high now
// and free is left beside it. Their sum stays the same as one grows into the
// other, and so does the target.
func cmpExpandTarget(h, free float32, home bool) float32 {
	room := h + free
	if home {
		return max(0, min(room-40, cmpExpandHomeH))
	}
	return max(0, min(room*.75, room-cmpExpandKeep))
}

// cmpExpandHeight holds the text area ta of the composer key at the opened
// height, from base, its height with no text, on the way there and back.
func (a *App) cmpExpandHeight(c *ui.Context, ta ui.Element, key string, base float32, home bool) {
	st := &a.cmp.expand
	free := st.free
	st.free = 0
	if a.qwQuickChat() {
		return
	}
	if ta.Focused() {
		st.focus = key
	}
	v := ta.AnimateWith(cmpExpandKey{key}, boolf(a.cmpExpanded(key)), cmpExpandDur, hdcEaseOut)
	if v > 0 {
		h := ta.LayoutBounds().H
		target := st.last
		if h > 0 || target == 0 {
			if h == 0 || free == 0 { // the first frame, and hosts with no conversation above
				_, wh := c.Size()
				h, free = wh*.6, 0
			}
			target = cmpExpandTarget(h, free, home)
			st.last = target
		}
		ta.MinHeight(base + max(0, target-base)*v)
	}
	// The caret's line stays in sight as the box closes round it, and one
	// frame past the end, when the text area has its own height again.
	if v > 0 {
		if st.moving == nil {
			st.moving = map[string]bool{}
		}
		st.moving[key] = true
	}
	if v < 1 && st.moving[key] {
		ta.SetTextSelection(ta.TextAnchorCaret())
		if v == 0 {
			delete(st.moving, key)
			c.Invalidate()
		}
	}
}

// cmpExpandButton is the button in the text area's corner: there while the
// pointer is over the composer card, from three lines of text on, and while
// it is opened. top is the text area's own inside box, which c builds.
func (a *App) cmpExpandButton(c *ui.Context, p *theme.Palette, box, card, ta ui.Element, key string, top float32) {
	open := a.cmpExpanded(key)
	o := box.AnimateWith(cmpExpandShowKey{}, boolf(open || card.Hovered() || ta.LayoutBounds().H >= cmpExpandTall), cmpExpandShowD, hdcEaseOut)
	if o == 0 {
		return
	}
	icon, label := apIMaximize2, i18n.T("chat.expandComposer", "Expand the message box")
	if open {
		icon, label = apIMinimize2, i18n.T("chat.collapseComposer", "Collapse the message box")+" (Esc)"
	}
	b := ghostIcon{w: cmpExpandBtn, radius: radiusSm, icon: 11.4, fg: p.MutedForeground.Alpha(.8), hoverFg: p.Foreground}.build(c.Key("cmp-expand"), p, icon, label)
	b.Absolute().Top(top).Right(4.9).Opacity(o)
	if b.Clicked() {
		a.cmpSetExpanded(key, !open)
		ta.Focus()
		c.Invalidate()
	}
}
