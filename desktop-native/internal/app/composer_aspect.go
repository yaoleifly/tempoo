package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ImageAspectAction (src/components/ImageAspectAction.tsx): shown for a
// model with imageOutput, it sets settings imageGen.aspectRatio.

var cmpAspectOptions = []string{"auto", "1:1", "16:9", "9:16", "4:3", "3:4"}

// Grok Imagine accepts a wider set, square → landscape → portrait → cinematic.
var cmpAspectGrok = []string{"auto", "1:1", "4:3", "3:2", "16:9", "2:1", "20:9", "19.5:9", "3:4", "2:3", "9:16", "1:2", "9:20", "9:19.5"}

var cmpAspectGrokRe = lazyre.New(`(?i)grok-imagine`)

type cmpAspectFg struct{}

func (a *App) cmpAspect() string {
	if s, ok := a.settingAt("imageGen.aspectRatio").(string); ok && s != "" {
		return s
	}
	return "auto"
}

// cmpSetAspect is updateSettings({imageGen: {...imageGen, aspectRatio}}),
// applied to the local tree at once so the trigger reflects it.
func (a *App) cmpSetAspect(v string) {
	ig := map[string]any{}
	if cur, ok := a.settingsTree["imageGen"].(map[string]any); ok {
		for k, x := range cur {
			ig[k] = x
		}
	}
	ig["aspectRatio"] = v
	if a.settingsTree == nil {
		a.settingsTree = map[string]any{}
	}
	a.settingsTree["imageGen"] = ig
	if c := a.client; c != nil {
		go func() { _ = c.UpdateSettings(a.ctx, map[string]any{"imageGen": ig}) }()
	}
}

// cmpImageAspect is the Proportions action (with the ratio once it is not
// auto) and its HoverCard (openDelay 80, closeDelay 120, w-56, sideOffset 10).
func (a *App) cmpImageAspect(c *ui.Context, p *theme.Palette, key string, m *api.CmpModel, disabled bool) {
	cur := a.cmpAspect()
	active := cur != "auto"
	opts := cmpAspectOptions
	if m != nil && cmpAspectGrokRe.MatchString(m.ID) {
		opts = cmpAspectGrok
	}
	title := i18n.T("chat.imageAspect.title", "Aspect ratio")
	b := cmpAction(c, p, title, disabled)
	fg := p.MutedForeground
	if active {
		fg = p.Foreground.Alpha(0.85)
	}
	if b.Hovered() && !disabled {
		fg = p.Foreground
	}
	fg = fadeColor(b, cmpAspectFg{}, fg, hoverDuration)
	b.Children(func() {
		ui.Icon(c, cmpProportions).Size(13, 13).TextColor(fg)
		if active {
			ui.Text(c, cur).FontSize(11).FontWeight(500).LineHeight(1).TextColor(fg)
		}
	})
	h := &a.cmp.aspectP
	if !h.claim(key, b.Hovered() && !disabled) {
		return
	}
	in := (b.Hovered() && !disabled) || (h.open && a.cmp.aspectIn)
	h.track(a, c, b, in, b.Clicked() && !disabled)
	panel := a.cmpCard(c, p, b, h, 182, 10, func(panel ui.Element) {
		panel.Children(func() {
			ui.Column(c).Padding(9.75, 13).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Shrink(0).Children(func() {
				ui.Text(c, title).FontSize(textSm).FontWeight(500).LineHeight(1.25).TextColor(p.Foreground)
				ui.Text(c, i18n.T("chat.imageAspect.description", "Shape for generated images — applied when the AI generates or edits an image.")).
					FontSize(textXs).LineHeight(1.375).TextColor(p.MutedForeground).Margin(3.25, 0, 0, 0)
			})
			// max-h-72 overflow-y-auto px-2 py-2 space-y-0.5
			// (rows are py-1.5 + text-sm: 26 high; a Scroll's MaxHeight
			// does not bound its natural height, so the height is explicit)
			n := float32(len(opts))
			ui.Scroll(c).Height(min(n*26+(n-1)*1.625+13, 234)).Shrink(0).Children(func() {
				ui.Column(c).Padding(6.5).Gap(1.625).Children(func() {
					for _, o := range opts {
						a.cmpAspectRow(c.Key("asp-"+o), p, o, o == cur, disabled)
					}
				})
			})
		})
	})
	a.cmp.aspectIn = panel.Hovered()
}

func (a *App) cmpAspectRow(c *ui.Context, p *theme.Palette, o string, sel, disabled bool) {
	label := o
	if o == "auto" {
		label = i18n.T("chat.imageAspect.auto", "Auto")
	}
	row := ui.ButtonBase(c).Padding(4.875, 6.5).Gap(6.5).Radius(radiusMd).AlignItems(ui.Center).Label(label).Disabled(disabled)
	if row.Hovered() && !disabled {
		row.Background(rowHover(p))
	}
	fg := p.Foreground
	if sel {
		fg = p.Primary
	}
	row.Transition(colorFade(hoverDuration)).Children(func() {
		ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(fg).Grow(1).Shrink(1).TextAlign(ui.Start)
		if sel {
			ui.Icon(c, cmpCheck).Size(13, 13).TextColor(fg).Shrink(0)
		}
	})
	if row.Clicked() && !disabled && !sel {
		a.cmpSetAspect(o)
	}
}
