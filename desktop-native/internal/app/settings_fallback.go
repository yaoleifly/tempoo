package app

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Backup models (chat.fallbackModels, X: @0x0000001b): when a reply's model
// fails for good (a used-up limit, a bad key, a server that stays down), the
// server goes on with the first of these that works (server-go
// turns/fallback.go). The conversation keeps its own model.

const fallbackModelsPath = "chat.fallbackModels"

// fallbackModelList is the setting as the server reads it: trimmed, once each.
func fallbackModelList(s *settingsWindow) []string {
	raw, _ := s.raw(fallbackModelsPath).([]any)
	var out []string
	for _, v := range raw {
		m, _ := v.(string)
		if m = strings.TrimSpace(m); m != "" && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

func setFallbackModels(s *settingsWindow, list []string) {
	out := make([]any, len(list))
	for i, m := range list {
		out[i] = m
	}
	s.set(fallbackModelsPath, out)
}

// fallbackChoices are the models that can still be added: the enabled ones
// of model providers and of agents (ACP). A plugin's model runs on another
// path, which has no fallback.
func fallbackChoices(models []api.Model, have []string) []api.Model {
	var out []api.Model
	for _, m := range models {
		if m.ProviderType != "plugin" && !slices.Contains(have, m.Key()) {
			out = append(out, m)
		}
	}
	return out
}

func (a *App) chatFallbackModels(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	T := i18n.T
	list := fallbackModelList(s)
	a2Mark(c, p, "settings-chat-fallback-models", sRowOf(c.Key("fallback-models"), p, sRowSpec{
		title: T("settings.chat.fallbackModels.title", "Backup models"),
		desc:  T("settings.chat.fallbackModels.desc", "When a model can't answer, the next one here takes over"),
		control: func() {
			st := &s.fallbackPick
			trig := sButton(c.Key("fallback-add"), p, btnOutlineSm, T("settings.chat.fallbackModels.add", "Add model"), false)
			if trig.Clicked() {
				st.open = !st.open
				if st.open {
					st.search, st.hi, st.focused = "", 0, false
				}
			}
			st.width = 320
			st.pick = func(m api.Model) { setFallbackModels(s, append(slices.Clone(list), m.Key())) }
			a.modelPopover(c, p, st, trig, fallbackChoices(a.models, list), "", "", true)
		},
		below: a.fallbackRows(c, p, list),
	}))
}

// fallbackRows is the list in the order it is tried, or nil while empty.
func (a *App) fallbackRows(c *ui.Context, p *theme.Palette, list []string) func() {
	if len(list) == 0 {
		return nil
	}
	s := &a.sw
	T := i18n.T
	return func() {
		ui.Column(c).Gap(sgTight).Children(func() {
			for i, key := range list {
				var m *api.Model
				for j := range a.models {
					if a.models[j].Key() == key {
						m = &a.models[j]
						break
					}
				}
				ui.Row(c.Key("fallback-" + key)).MinHeight(swControlH).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
					fg := p.Foreground
					if m == nil && len(a.models) > 0 { // switched off or gone: the server skips it
						fg = p.MutedForeground.Alpha(0.6)
					}
					if m != nil {
						provLogo(c, p, m.ProviderType, m.ProviderIcon, 13, p.Foreground.Alpha(0.4))
					}
					ui.Text(c, key[strings.Index(key, ":")+1:]).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(fg).
						Grow(1).MinWidth(0).MaxLines(1).Ellipsis("…")
					swap := func(j int) {
						next := slices.Clone(list)
						next[i], next[j] = next[j], next[i]
						setFallbackModels(s, next)
					}
					if len(list) > 1 {
						if fallbackMove(c.Key("up"), p, siChevronUp, T("herdr.menu.moveUp", "Move up"), i == 0) {
							swap(i - 1)
						}
						if fallbackMove(c.Key("down"), p, siChevronDown, T("herdr.menu.moveDown", "Move down"), i == len(list)-1) {
							swap(i + 1)
						}
					}
					if chatGhostIcon(c.Key("remove"), p, siX, T("common.remove", "Remove"), 24, 13).Clicked() {
						setFallbackModels(s, slices.Delete(slices.Clone(list), i, i+1))
					}
				})
			}
		})
	}
}

func fallbackMove(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, off bool) bool {
	b := chatGhostIcon(c, p, icon, label, 24, 13).Disabled(off)
	return b.Clicked() && !off
}
