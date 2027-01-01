package app

// A code block is one soft surface: a faint wash of the text colour
// (3.5% light, 5% dark) with 10px corners, no edge and no separate header
// bar; the code 13px, 14px in from top and bottom and 16px from the sides.
//   - with a language, its name (11px, muted) sits in the top-left corner
//     on the same surface above the code so the top-right wrap and copy
//     controls never cover the first line (Discord: watsonldac);
//   - with no language, there is no top row and the code reserves right-edge
//     clearance for the corner controls;
//   - the copy button (and wrap toggle on hover) fade in at the top-right
//     corner while the block is hovered or focused (opacity, 150ms ease);
//   - useStickyButton: on a block taller than the message list, the copy
//     button pins below the list's top while the block scrolls past,
//     bare (no background) and always shown;
//   - the button's tooltip is codeBlock.copyCode, codeBlock.copied for 2s
//     after a copy;
//   - prose (text, markdown, plaintext) wraps its lines; other code scrolls
//     sideways. A wrap toggle sits beside copy, and on a block that scrolls
//     sideways it stays shown at rest, so a cut-off line reads as more to
//     see (Discord: 莫扬Moyang: long Chinese paragraphs in a markdown block
//     were cut at the edge with no sign that they scroll).

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// w5CodeState is nothing yet: the blocks' state lives in their elements.
type w5CodeState struct{}

// w5CodeBlock builds b in codeBlock's place and reports that it did.
func (a *App) w5CodeBlock(c *ui.Context, b *markdown.CodeBlockView) bool {
	p := paletteLight
	if a.mdDark {
		p = paletteDark
	}
	return a.w5CodeBlockOn(c, b, p, a.w5Page(p))
}

// w5Page is the colour a reply's code block lies on: the pane's, which in
// the light look is the conversation's white canvas, not the grey window
// paletteLight.Background names. Worked out over the grey, the copy
// button's patch showed as a darker square on the white page.
func (a *App) w5Page(p *theme.Palette) ui.Color {
	if a.mdPal != nil {
		return canvasPalette(a.mdPal).Background
	}
	return canvasPalette(p).Background
}

// w5CodeBlockOn builds b over bg: the page in a reply, the bubble in a
// user message, so that the copy button's patch is the block's own colour
// there too and not a lighter square cut into it.
func (a *App) w5CodeBlockOn(c *ui.Context, b *markdown.CodeBlockView, p *theme.Palette, bg ui.Color) bool {
	msgID := ""
	if a.msgPass.m != nil {
		msgID = a.msgPass.m.ID
	}
	key := fmt.Sprintf("code:%p:%s:%d", &a.md, msgID, b.Index)
	copiedAt := a.copiedAt[key]
	copied := !copiedAt.IsZero() && c.Now().Sub(copiedAt) < 2*time.Second
	fill := w5CodeFill(p)
	col := ui.Column(c).Background(fill).Radius(w5CodeRadius).Clip()
	// Sticky only when the block is taller than the list showing it.
	tall := false
	if ts := a.state(a.current); ts != nil {
		if _, _, vp := ts.list.Metrics(); vp > 0 && float64(col.Bounds().H) > vp {
			tall = true
		}
	}
	hov := col.Hovered()
	choice := ui.Local(col, "w5wrap", func() int8 { return 0 }) // 0: by language, 1: wrap, -1: don't
	b.Wrap = w5WrapsByDefault(b.Language)
	if choice != nil && *choice != 0 {
		b.Wrap = *choice > 0
	}
	hasLang := strings.TrimSpace(b.Language) != ""
	col.Children(func() {
		if hasLang {
			// Quiet 29px top row on the same surface (9.25 + 15.5 + 4.25),
			// aligned vertically with the 24px top-right controls (y = 5..29)
			// so code starts cleanly below them without overlap.
			ui.Row(c.Key("w5lang")).Padding(9.25, 16, 4.25, 16).AlignItems(ui.Center).Children(func() {
				ui.Text(c, b.Language).FontSize(textXs).LineHeight(lhXs).
					TextColor(p.MutedForeground.Alpha(.85)).Unselectable()
			})
		}
		// Body pads em(0.25) on top and the theme's CodeBlockPadding
		// (14px in the reply) round the rest; 2px more at the sides.
		// Without a language row, reserve right clearance for the top-right
		// [wrap] [copy] controls (55px from the block's right edge).
		topPad := float32(10.5)
		rightPad := float32(2)
		sweepPadY := float32(13.75)
		if hasLang {
			topPad = 0
			sweepPadY = 4
		} else if b.Wrap {
			rightPad = 44 // + 14px Body inner pad = 58px > 55px controls
		} else {
			rightPad = 58 // ScrollHorizontal clips cleanly left of controls
		}
		body := ui.Column(c).Padding(topPad, rightPad, 0, 2)
		ui.MarkBlock(body, false) // z6: the <pre> (a capture candidate) holds that padding too
		size := float32(msgProseCodeSize)
		if a.msgClassicProse() {
			size = textSm // classic: a step under the 13px text, as before
		}
		body.Children(func() { b.Body(c).FontSize(size) })
		mcCopySweep(c, body, copiedAt, mcSweepFill(p), sweepPadY, size*msgProseCodeLine)
		a.w5CodeCopy(c, p, b, key, copied, tall, hov, col, fill.Over(bg), choice)
	})
	return true
}

// w5WrapsByDefault tells the languages that are prose, whose lines wrap
// unless the reader turns it off.
func w5WrapsByDefault(lang string) bool {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "text", "txt", "plaintext", "plain", "markdown", "md", "mdx":
		return true
	}
	return false
}

// The code block's corners.
const w5CodeRadius = 10

// w5CodeFill is the code block's wash over the page.
func w5CodeFill(p *theme.Palette) ui.Color {
	if p.Dark {
		return p.Foreground.Alpha(.05)
	}
	return p.Foreground.Alpha(.035)
}

// w5CodeCopy is the copy button, in an overlay down the block's right
// edge, so that it can pin (Sticky) while the block scrolls past.
func (a *App) w5CodeCopy(c *ui.Context, p *theme.Palette, b *markdown.CodeBlockView, key string, copied, tall, hov bool, col ui.Element, surface ui.Color, choice *int8) {
	label := i18n.T("codeBlock.copyCode", "Copy code")
	icon := luCopy
	if copied {
		label, icon = i18n.T("codeBlock.copied", "Copied"), luCheck
	}
	lane := ui.Column(c.Key("w5copy")).Absolute().Top(0).Bottom(0).Right(0).PassThrough()
	lane.Children(func() {
		// 5px in from the corner, over the block's own surface, which
		// hides any code running under it.
		wrap := ui.Row(c).Margin(5, 5, 0, 0).Padding(1).Gap(4).AlignItems(ui.Center)
		if tall {
			wrap.Sticky(6)
		}
		stuck := tall && wrap.Bounds().Y > col.Bounds().Y+5.5
		// 8px before the transient Copied label; with no label the buttons sit
		// symmetrically inside their patch.
		showCopiedCaption := copied && !stuck
		if showCopiedCaption {
			wrap.PaddingStart(8)
		}
		g := ghostIcon{w: 22, radius: radiusSm, icon: 12.5, fg: p.MutedForeground, hoverFg: p.Foreground, hoverBg: p.MutedForeground.Alpha(.1)}
		if copied {
			okFg := msgGreen(p)
			g.fg, g.hoverFg = okFg, okFg
		}
		shown := hov || stuck || copied || wrap.FocusWithin()
		if stuck {
			g.hoverBg = surface.Alpha(0)
		} else if shown {
			wrap.Background(surface).Radius(radiusMd)
		}
		// A block that scrolls sideways keeps its wrap toggle at rest.
		hint := b.Overflows && !b.Wrap && choice != nil
		ease := ui.CubicBezier(.25, .1, .25, 1)
		op := float32(0)
		if shown || hint {
			op = 1
		}
		// Fades in and out with the pointer (ease, 150ms).
		op = wrap.AnimateWith("op", op, 150*time.Millisecond, ease)
		wrap.Opacity(op)
		rest := float32(1) // copy and caption, only with the pointer
		if !shown {
			rest = 0
		}
		rest = wrap.AnimateWith("rest", rest, 150*time.Millisecond, ease)
		wrap.Children(func() {
			if showCopiedCaption {
				caption := strings.TrimRight(i18n.T("codeBlock.copied", "Copied"), "!！")
				capFg := msgGreen(p)
				capEl := ui.Text(c.Key("w5cap"), caption).FontSize(textXs).LineHeight(lhXs).
					TextColor(fadeColor(wrap, "capfg", capFg, hoverDuration)).Unselectable().Opacity(rest)
				mcBlurSettle(c, capEl, caption, false)
			}
			if choice != nil && (b.Wrap || b.Overflows || *choice != 0) {
				wl := i18n.T("codeBlock.wrap", "Wrap lines")
				if b.Wrap {
					wl = i18n.T("codeBlock.noWrap", "Don't wrap lines")
				}
				wg := g
				if b.Wrap {
					wg.fg = p.Foreground
				}
				if wb := wg.build(c.Key("w5wrapbtn"), p, artFIWrapText, wl); wb.Clicked() {
					if b.Wrap {
						*choice = -1
					} else {
						*choice = 1
					}
				}
			}
			btn := g.build(c, p, icon, label)
			btn.Opacity(rest)
			if btn.Clicked() && !b.Open {
				c.WriteClipboard(strings.TrimSuffix(b.Code(), "\n"))
				a.copiedAt[key] = c.Now()
				c.After(2 * time.Second)
			}
		})
	})
}

func b2f(v bool) float32 {
	if v {
		return 1
	}
	return 0
}
