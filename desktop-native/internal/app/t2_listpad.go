package app

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type t2ListPadRKey struct{}

var t2CSSEaseOut = ui.CubicBezier(0, 0, .58, 1)

// t2ListPadR is the message list's right padding (Chat.tsx's messages
// container): 51px cleared the floating artifact rail. The dock's tools are
// in the title strip now (tb_strip.go), so only the rows' own pr-[39px]
// gutter remains — unless the conversation timeline ruler (cvTlWanted)
// docks at the pane's edge. padding-right moves
// with a 300ms CSS ease-out, like the dock's width.
func (a *App) t2ListPadR(list ui.Element, ts *threadState, def float32) float32 {
	if a.qwQuickChat() {
		return def
	}
	target := a.t2ListPadRTarget(ts, def)
	return list.AnimateWith(t2ListPadRKey{}, target, 300*time.Millisecond, t2CSSEaseOut)
}

// t2ListPadRTarget returns the settled right padding for t2ListPadR.
func (a *App) t2ListPadRTarget(ts *threadState, def float32) float32 {
	if a.qwQuickChat() {
		return def
	}
	if a.current != "" && (a.artS().open || a.tbStripOn()) && !t2TimelineShown(ts) {
		return 0
	}
	return def
}

// t2TimelineShown: whether the chat shows its timeline (cvTlWanted).
func t2TimelineShown(ts *threadState) bool {
	if ts == nil || ts.data == nil {
		return false
	}
	n, asked := 0, 0
	for i := range ts.data.Messages {
		switch ts.data.Messages[i].Role() {
		case "user":
			n, asked = n+1, asked+1
		case "assistant":
			n++
		default:
			continue
		}
		if cvTlWanted(n, asked) {
			return true
		}
	}
	return false
}

// t2ShareZoomRadius is the share preview's zoom buttons' corner: Button
// size="icon" carries rounded-xl under the UI density CSS (12.125px, a
// circle on the 22.75 box), not rounded-md.
const t2ShareZoomRadius float32 = 12.125

// t2ShareTitlePadL is the share header's left padding on macOS: px-4 plus
// the title's pl-16 wrapper (13 + 52).
const t2ShareTitlePadL float32 = 65

// t2ShareTitleLH is text-lg's line-height (1.75rem / 1.125rem).
const t2ShareTitleLH float32 = 1.75 / 1.125

// t2ShareCheckbox is sCheckbox with the share options' Label gap-2 (6.5)
// instead of the settings rows' gap-3.
func t2ShareCheckbox(c *ui.Context, p *theme.Palette, label string, on bool) bool {
	row := ui.ButtonBase(c).Gap(6.5).AlignItems(ui.Center).Label(label).AlignSelf(ui.Start)
	row.Children(func() {
		box := ui.Box(c).Size(13, 13).Radius(4).Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
		if on {
			box.Background(p.Primary).Border(1, p.Primary)
		} else {
			box.Border(1, p.Foreground.Alpha(0.5))
			if p.Dark {
				box.Background(p.Input.Alpha(0.3))
			}
		}
		box.Children(func() {
			if on {
				ui.Icon(c, siCheck).Size(11.375, 11.375).TextColor(p.PrimaryForeground)
			}
		})
		ui.Text(c, label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
	})
	return row.Clicked()
}
