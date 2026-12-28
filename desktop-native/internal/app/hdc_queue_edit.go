package app

// ---- Edit on the queued messages ----
//
// Messages sent while the agent works wait in the agent, which takes them as
// they are: a slip in one, or a thing left out, went along with it. Edit has
// the agent give them back (herdr TakeQueued) and puts them in the box, ahead
// of what is typed there; sent again, they wait again.

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdcQueuedAct is a button of words in the queued stack's head, after a dot;
// true once clicked.
func hdcQueuedAct(c *ui.Context, p *theme.Palette, key, label string, resting bool) bool {
	ui.Text(c.Key(key+"-dot"), "·").FontSize(11.5).TextColor(p.MutedForeground.Alpha(.6))
	b := ui.ButtonBase(c.Key(key)).AlignItems(ui.Center)
	fg := p.MutedForeground
	if b.Hovered() && !resting {
		fg = p.Foreground
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	if resting {
		b.Opacity(.5)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(fg)
	})
	return b.Clicked() && !resting
}

// hdcQueuedEdit is the queued stack's Edit. All that waits comes back at
// once: the agent has no way to give up one of several.
func (a *App) hdcQueuedEdit(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, queued []herdr.QueuedMessage) {
	sel := ps.sel
	if sel == nil || sel.Backend == nil || !herdr.CanEditQueued(queued) {
		return
	}
	d := a.hdcSt().draft(ps.key)
	if d.edit != "" {
		return // the box holds a sent message being changed
	}
	if !hdcQueuedAct(c, p, "edit", i18n.T("common.edit", "Edit"), d.sending || ps.queuedTaking) {
		return
	}
	// Nothing goes out meanwhile: it would land in the agent's input box
	// among the words on their way back.
	ps.queuedTaking, d.sending, d.err = true, true, ""
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 30*time.Second)
		defer cancel()
		back, err := sel.Backend.TakeQueued(ctx, sel.Pane.ID)
		a.update(func() {
			ps.queuedTaking, d.sending = false, false
			if err != nil {
				if errors.Is(err, herdr.ErrQueueTaken) {
					a.showToast(i18n.T("herdr.chat.queuedTaken", "The agent already has this message, so it can't be changed any more."))
					return
				}
				headline, _ := uxSplitError(err.Error())
				a.showToast(headline)
				return
			}
			text := hdcDisplayQueued(back.Text)
			d.putBack(text, a.hdcSentAtts(sel.Backend, back.Files))
			d.caret, d.focus = utf8.RuneCountInString(text), true
		})
	}()
}

// hdcSentAtts is files that went with a message, by their paths on the
// agent's computer, as attachments again. An image shows its name until its
// picture is here.
func (a *App) hdcSentAtts(b *herdr.ChatBackend, paths []string) []*hdcAtt {
	var out []*hdcAtt
	for _, path := range paths {
		hdcAttSeq++
		name := path[strings.LastIndexAny(path, `/\`)+1:]
		att := &hdcAtt{id: "att-" + strconv.Itoa(hdcAttSeq), name: name, path: path}
		out = append(out, att)
		if !strings.HasPrefix(cmpMediaType(name), "image/") {
			continue
		}
		go func() {
			ctx, cancel := context.WithTimeout(a.ctxOrBg(), 30*time.Second)
			defer cancel()
			data, err := b.File(ctx, path)
			if err != nil {
				return
			}
			thumb, err := ui.DecodeImage(data)
			if err != nil {
				return
			}
			releaseBitmapPixels(thumb)
			a.update(func() { att.thumb, att.data = thumb, data })
		}()
	}
	return out
}
