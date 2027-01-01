package app

// Markdown extras for the assistant's prose (owned by the md fork): link
// favicons and chips, math, Mermaid, infographic and Strudel blocks, and
// the streaming word fade, and Twemoji for emoji (pol_twemoji.go).

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// msgWordFadeEase is the crisp ease-out curve for newly streamed words.
var msgWordFadeEase = ui.CubicBezier(.23, 1, .32, 1)

// msgMdExtras adjusts the derived Markdown options after msgMarkdown
// builds them (s.prose, s.think, s.summary, s.code).
func (a *App) msgMdExtras(p *theme.Palette, s *msgUIState) {
	// Reveal words quickly with a crisp 320ms opacity settle (disabled under
	// reduced motion inside mygo/ui/markdown).
	if a.md.Reveal != nil {
		a.md.Reveal.CatchUp = 180 * time.Millisecond
		a.md.Reveal.Fade = 320 * time.Millisecond
		a.md.Reveal.Ease = msgWordFadeEase
	}
	code := map[string]func(c *ui.Context, b *markdown.CodeBlockView){}
	for k, v := range a.md.Code {
		code[k] = v
	}
	code["mermaid"] = a.msgMermaidBlock(p.Dark)
	code["infographic"] = a.msgInfographicBlock(p.Dark)
	code["strudel"] = a.msgStrudelBlock(p.Dark)
	code["tidal"] = code["strudel"]
	for _, l := range []string{"svg", "xml", "html"} { // ms_svgblock.go: an SVG shows as its image
		code[l] = a.msSvgBlock(p.Dark, code[l])
	}
	icon := a.msgLinkIcon(p.MutedForeground, p.Dark) // n1: p.Dark for the favicon plate
	for _, o := range []struct {
		o    *markdown.Options
		size float32
		fg   ui.Color
	}{{&s.prose, msgProseSize, p.Foreground}, {&s.think, textSm, p.MutedForeground}} {
		o.o.Code = code
		size, fg := o.size, o.fg
		o.o.Math = func(c *ui.Context, tex string) { msgMathBlock(c, tex, size, fg, p.MutedForeground, a.uiCodeFont()) }
		o.o.InlineMath = msgInlineMath(fg)
		o.o.InlineEmoji = msgInlineEmoji // pol_twemoji.go: as MessageContent's twemoji.parse
		o.o.LinkIcon, o.o.LinkLabel = icon, msgLinkLabel
		o.o.Appear = m1MdAppear // m1_mdappear.go: blocks rise 4px as they stream in
	}
	s.summary.InlineEmoji = msgInlineEmoji
}
