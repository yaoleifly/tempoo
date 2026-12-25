package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Origin's herdr views have no shadcn Tooltip at all: their hover hints
// are HTML title= attributes, shown as the system tooltip (szTitleTip),
// and a button with only an aria-label shows none.

// z6Title puts title s on e (nothing for ""), and returns e.
func z6Title(c *ui.Context, p *theme.Palette, e ui.Element, s string) ui.Element {
	if s != "" {
		szTitleTip(c, p, e, s)
	}
	return e
}

// z6HdtIconBtn is pjIconBtn (Button ghost icon-xs) with title= label
// instead of a shadcn tooltip: RemoteSimulator's dock header buttons.
func z6HdtIconBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, sz float32, label string) ui.Element {
	b := ui.ButtonBase(c).Size(19.5, 19.5).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(label).Shrink(0)
	fg := p.MutedForeground
	if b.Hovered() {
		b.Background(p.Muted)
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	szTitleTip(c, p, b, label)
	return b.Children(func() { ui.Icon(c, icon).Size(sz, sz).TextColor(fg) })
}

// z6PinFilled is lucide Pin with fill-current, the pinned window's.
var z6PinFilled = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="currentColor" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 17v5"></path><path d="M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1z"></path></svg>`)

// z6RowSig is rowSignature for a shaped row: each run's style and text,
// whatever face it was shaped in.
func z6RowSig(r *hdtRow) string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	for i, run := range r.runs {
		end := len(r.text)
		if i+1 < len(r.runs) {
			end = r.runs[i+1].rune0
		}
		fmt.Fprintf(&b, "%v\x01%s\x02", run.style, string(r.text[run.rune0:end]))
	}
	return b.String()
}

// z6CardState stands in for the local herdr's state under the chat's
// herdr cards; nil outside tests.
var z6CardState func() *herdr.State
