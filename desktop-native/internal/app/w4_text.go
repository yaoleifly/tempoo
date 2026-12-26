package app

// w4_text.go: a message's plain text the way ChatMessageCard reads it
// (text parts plus the AttemptCompletion answer, n3aPlainText), for Copy,
// the reference label, and the live-turn test behind Delete.

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// w4CopyButton is the toolbar's Copy: the plain text, completion answer
// included, and no button at all when there is none (canCopy).
func (a *App) w4CopyButton(c *ui.Context, p *theme.Palette, btn ghostIcon, m *api.Message) {
	txt := n3aPlainText(m)
	if strings.TrimSpace(txt) == "" {
		return
	}
	copied := a.copiedMsg == m.ID && c.Now().Before(a.copiedUntil)
	if copied {
		c.After(a.copiedUntil.Sub(c.Now()))
	}
	cb, icon := btn, luCopy
	cb.dur = 200 * time.Millisecond
	if copied {
		cb.fg, cb.scale, icon = ui.Hex("#709476"), 1.1, luCheck
		if p.Dark {
			cb.fg = ui.Hex("#9ac3a4")
		}
	}
	if cb.build(c, p, icon, i18n.T("chat.messageMenu.copy", "Copy")).Clicked() {
		c.WriteClipboard(txt)
		a.copiedMsg, a.copiedUntil = m.ID, c.Now().Add(1500*time.Millisecond)
	}
}

var (
	w4AppshotRe = lazyre.New(`\s*<appshot\b[^>]*>[\s\S]*?</appshot>\s*`)
	w4PickedRe  = lazyre.New(`\s*<picked-element\b[^>]*>[\s\S]*?</picked-element>\s*`)
	w4NewlineRe = lazyre.New(`\n{3,}`)
)

// w4StripBlocks is stripAppshotBlocks / stripElementPickBlocks.
func w4StripBlocks(s string, re *lazyre.Regexp) string {
	s = re.ReplaceAllString(s, "\n")
	return strings.TrimSpace(w4NewlineRe.ReplaceAllString(s, "\n\n"))
}

// w4RefLabelSource is handleReferenceMessage's text: the parts joined by
// one newline, then appshot / picked-element blocks and @[…](alma://…)
// markup stripped, so the first line is what the reader sees.
func w4RefLabelSource(m *api.Message) string {
	var out []string
	for i := range m.Message.Parts {
		pt := &m.Message.Parts[i]
		s := ""
		if pt.Type == "text" {
			s = pt.Text
		} else if (pt.Type == "dynamic-tool" || strings.HasPrefix(pt.Type, "tool-")) && msgIsCompletion(msgToolName(pt)) {
			s = n3aCompletionResult(pt)
		}
		if s != "" {
			out = append(out, s)
		}
	}
	text := strings.Join(out, "\n")
	return srcStripInline(w4StripBlocks(w4StripBlocks(text, w4AppshotRe), w4PickedRe))
}

// w4IsSteering is isSteeringRow: a user message inserted into a running turn.
func w4IsSteering(m *api.Message) bool {
	if m.Role() != "user" {
		return false
	}
	var v bool
	m.Metadata.Get("steering", &v)
	return v
}

// w4InLiveTurn is isInLiveTurn (lib/liveTail.ts findLiveTurnStartIndex):
// the message sits at or after the user message that opened the running
// turn. Deleting anything before it must not stop the reply.
func (a *App) w4InLiveTurn(ts *threadState, id string) bool {
	if ts == nil || ts.data == nil || !a.generating[ts.id] {
		return false
	}
	rows := ts.data.Messages
	idx := indexOf(rows, id)
	if idx < 0 {
		return true // unknown row: origin's `isInLiveTurn ?? true`
	}
	start, fallback := -1, -1
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].Role() != "user" {
			continue
		}
		if w4IsSteering(&rows[i]) {
			if fallback == -1 {
				fallback = i
			}
			continue
		}
		start = i
		break
	}
	if start == -1 {
		start = max(fallback, 0)
	}
	return idx >= start
}
