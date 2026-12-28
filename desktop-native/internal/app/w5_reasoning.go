package app

// ChatMessageCard's 'reasoning-with-images' group with reasoning.tsx's
// Reasoning collapsible: reasoning followed by two or more images shows
// as its own block (not in the activity rail), with the first image
// inside it:
//   - trigger: py-2 gap-2 text-sm muted/70 (hover muted, 150ms), Brain,
//     "Thinking..." shimmering while it streams, else "Thought for N
//     seconds" (metadata.reasoningDuration, or the streaming time seen
//     here) or "Thought", then a chevron that turns over when open;
//   - it opens by itself while it streams unless chat.autoCollapseReasoning
//     is on, and closes 1s after the stream ends;
//   - content: mt-4 text-sm, border-l-2 gray-300 pl-4, the reasoning as
//     markdown, then the image (max-h-64, rounded-lg, border, mt-2,
//     hover 90%, click opens the lightbox, the image menu).

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// w5GroupReasoning is the group kind, past msgDerive's own.
const w5GroupReasoning = 100

const w5ReasonAutoClose = time.Second

type w5ReasonState struct {
	blocks map[string]*w5ReasonBlock
	opts   *markdown.Options
	base   *markdown.Theme // s.think's theme opts derives from
}

type w5ReasonBlock struct {
	open      bool
	was       bool // streaming at the last frame
	startedAt time.Time
	dur       int
	closeAt   time.Time
}

func w5IsImagePart(pt *api.Part) bool {
	return pt.Type == "file" && strings.HasPrefix(pt.MediaType, "image/")
}

// w5ReasonGroup is msgDerive's hook: it makes part i, reasoning followed by
// two or more images, a reasoning-with-images group, and swallows the
// image that group shows. It reports whether it took part i.
func w5ReasonGroup(d *msgDerived, parts []api.Part, i int, flush func()) bool {
	if n := len(d.groups); n > 0 && d.groups[n-1].kind == w5GroupReasoning && d.groups[n-1].start == i-1 {
		return true // the first image, inside the group
	}
	if parts[i].Type != "reasoning" {
		return false
	}
	imgs := 0
	for j := i + 1; j < len(parts) && w5IsImagePart(&parts[j]); j++ {
		imgs++
	}
	if imgs < 2 {
		return false
	}
	flush()
	d.groups = append(d.groups, msgGroup{kind: w5GroupReasoning, start: i})
	return true
}

// w5Reasoning draws the group of reasoning part g.start and its image.
func (a *App) w5Reasoning(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message, g *msgGroup, streaming bool) {
	parts := m.Message.Parts
	if g.start+1 >= len(parts) {
		return
	}
	rp, ip := &parts[g.start], &parts[g.start+1]
	rs := &a.w5().reason
	if rs.blocks == nil {
		rs.blocks = map[string]*w5ReasonBlock{}
	}
	key := m.ID + ":" + itoa(g.start)
	b := rs.blocks[key]
	if b == nil {
		b = &w5ReasonBlock{}
		rs.blocks[key] = b
	}
	now := c.Now()
	live := rp.State == "streaming" && streaming
	// Duration: from streaming's start to its end.
	if live && b.startedAt.IsZero() {
		b.startedAt = now
	} else if !live && !b.startedAt.IsZero() {
		b.dur = int(math.Round(now.Sub(b.startedAt).Seconds()))
		b.startedAt = time.Time{}
	}
	if live && !b.open && !a.msgFoldsWhileLive(m) {
		b.open = true
	}
	if !live && b.was && b.open {
		b.closeAt = now.Add(w5ReasonAutoClose)
	}
	if live {
		b.closeAt = time.Time{}
	}
	b.was = live
	if !b.closeAt.IsZero() {
		if now.Before(b.closeAt) {
			c.After(b.closeAt.Sub(now))
		} else {
			b.open, b.closeAt = false, time.Time{}
		}
	}
	dur := b.dur
	var md float64
	if msgMeta(m, "reasoningDuration", &md) && md > 0 {
		dur = int(md)
	}

	ui.Column(c.Key("w5reason:" + key)).Children(func() {
		// CollapsibleTrigger
		trig := ui.Row(c).Padding(6.5, 0).Gap(6.5).AlignItems(ui.Center).AlignSelf(ui.Start).Cursor(ui.CursorPointer)
		fg := p.MutedForeground.Alpha(.7)
		if trig.Hovered() {
			fg = p.MutedForeground
		}
		fg = trig.AnimateColor("w5fg", fg, ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.CubicBezier(.4, 0, .2, 1)})
		if trig.Clicked() {
			a.w5FloorLetGo(c)
			b.open, b.closeAt = !b.open, time.Time{}
		}
		trig.Children(func() {
			ui.Icon(c, msgIcBrain).Size(13, 13).TextColor(fg).Shrink(0)
			switch {
			case live:
				m1ShimmerOn(c, p, ui.RichText(c, m1ShimmerSpans(c, p, []ui.Span{{Text: i18n.T("reasoning.thinking", "Thinking..."), Size: textSm}})...).
					FontSize(textSm).LineHeight(lhSm).MaxLines(1))
			case dur > 0:
				ui.Text(c, i18n.T("reasoning.duration", "Thought for {{duration}} seconds", "duration", itoa(dur))).
					FontSize(textSm).LineHeight(lhSm).TextColor(fg).MaxLines(1)
			default:
				ui.Text(c, i18n.T("reasoning.thought", "Thought")).FontSize(textSm).LineHeight(lhSm).TextColor(fg).MaxLines(1)
			}
			ch := ui.Box(c).Size(13, 13).Shrink(0)
			mcChevron(c, ch, b.open)
			ch.Children(func() { ui.Icon(c, luChevronDown).Size(13, 13).TextColor(fg) })
		})
		a.msgCollapse(c, "w5rbody:"+key, b.open, func() {
			body := ui.Column(c.Key("w5rbody")).Margin(13, 0, 0, 0).PaddingStart(13).BorderWidth(0, 0, 0, 2).BorderColor(w5Gray300()).Gap(6.5)
			body.Children(func() {
				shown, cut := msgCapText(rp.Text) // msg_huge.go
				markdown.View(c, shown, a.w5ReasonOptions(p))
				if cut {
					a.msgHugeNote(c, p, p.MutedForeground, m.ID+"-r"+itoa(g.start), shown, rp.Text)
				}
				ui.Box(c).Margin(6.5, 0, 0, 0).AlignSelf(ui.Start).MaxWidthPercent(100).Children(func() {
					a.msgImage(c, p, ts, ip.URL, ip.Filename, 208, 8.125, true)
				})
			})
		})
	})
}

// w5Gray300 is Tailwind's gray-300 (oklch(87.2% .01 258.338)), the same
// in both themes.
func w5Gray300() ui.Color { return ui.Hex("#d1d5dc") }

// w5ReasonOptions is the reasoning's markdown: text-sm in the popover's
// foreground, rebuilt when the reply's markdown theme is.
func (a *App) w5ReasonOptions(p *theme.Palette) *markdown.Options {
	rs := &a.w5().reason
	s := a.msgMarkdown(p)
	if rs.opts != nil && rs.base == s.think.Theme {
		return rs.opts
	}
	o := &markdown.Options{}
	msgCopyOptions(o, &s.think)
	th := *s.think.Theme
	th.Text, th.Strong, th.Marker = p.PopoverForeground, p.PopoverForeground, p.PopoverForeground
	th.LineHeight = lhSm
	th.BlockSpacing = 6.5 / textSm // grid gap-2
	o.Theme = &th
	rs.opts, rs.base = o, s.think.Theme
	return o
}
