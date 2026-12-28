package app

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ltTargets are the languages live translation writes (electron/live-translate.ts TARGETS).
var ltTargets = []selOpt{
	{"zh-Hans", "简体中文"}, {"zh-Hant", "繁體中文"}, {"ja", "日本語"}, {"ko", "한국어"},
	{"en", "English"}, {"fr", "Français"}, {"de", "Deutsch"}, {"es", "Español"},
}

// ltSources are the languages it reads (electron/live-translate.ts
// SOURCES): Auto-detect first, then the same as the targets.
func ltSources() []selOpt {
	return append([]selOpt{{ltAuto, i18n.T("liveTranslate.auto", "Auto-detect")}},
		selOpt{"en", "English"}, selOpt{"zh-Hans", "简体中文"}, selOpt{"zh-Hant", "繁體中文"}, selOpt{"ja", "日本語"},
		selOpt{"ko", "한국어"}, selOpt{"es", "Español"}, selOpt{"fr", "Français"}, selOpt{"de", "Deutsch"})
}

// chatLiveTranslate is Chat → Live translation: Original (off),
// Translation or Bilingual, for agents' replies in Alma and herdr, which of
// the two stands out in Bilingual, and the languages, from → into, side by side.
func (a *App) chatLiveTranslate(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	T := i18n.T
	const path = "liveTranslation.mode"
	sGroup(c, p, T("liveTranslate.title", "Live translation"), func() {
		a2Mark(c, p, "settings-chat-live-mode", sRowOf(c.Key("lt-mode"), p, sRowSpec{
			title: T("liveTranslate.mode.title", "Agent replies"),
			reset: s.resetFor(path),
			control: func() {
				cur := s.str(path)
				if cur == "" {
					cur = ltOriginal
				}
				opts := []selOpt{{ltOriginal, ltModeLabel(ltOriginal)}, {ltTranslation, ltModeLabel(ltTranslation)}, {ltBilingual, ltModeLabel(ltBilingual)}}
				if v, ok := sSegmented(c, p, path, cur, opts); ok {
					s.set(path, v)
				}
			}}))
		if s.str(path) == ltBilingual {
			const path = "liveTranslation.emphasis"
			sRowOf(c.Key("lt-emphasis"), p, sRowSpec{
				title: T("liveTranslate.emphasis", "Emphasize"),
				reset: s.resetFor(path),
				control: func() {
					cur := s.str(path)
					if cur != ltTranslation {
						cur = ltOriginal
					}
					if v, ok := sSegmented(c, p, path, cur, []selOpt{{ltOriginal, ltModeLabel(ltOriginal)}, {ltTranslation, ltModeLabel(ltTranslation)}}); ok {
						s.set(path, v)
					}
				}})
		}
		src, dst := s.str("liveTranslation.source"), s.str("liveTranslation.target")
		if src == "" {
			src = ltAuto
		}
		if dst == "" {
			dst = ltDefaultTarget(a.msgTranslateTarget())
		}
		alert := ""
		if ltSame(src, dst) {
			alert = T("liveTranslate.same", "Source and target are the same language, so nothing is translated")
		}
		a2Mark(c, p, "settings-chat-live-lang", sRowOf(c.Key("lt-lang"), p, sRowSpec{
			title: T("liveTranslate.languages", "Languages"),
			alert: alert,
			control: func() {
				ui.Column(c.Key("lt-src")).Width(140).AlignItems(ui.Stretch).Children(func() {
					if v, ok := s.sSelect(c, p, "settings-chat-live-source", src, ltSources()); ok {
						s.set("liveTranslation.source", v)
					}
				})
				ui.Icon(c, msgIcArrowRight).Size(13, 13).TextColor(p.MutedForeground)
				ui.Column(c.Key("lt-dst")).Width(140).AlignItems(ui.Stretch).Children(func() {
					if v, ok := s.sSelect(c, p, "settings-chat-live-target", dst, ltTargets); ok {
						s.set("liveTranslation.target", v)
					}
				})
			}}))
	})
}

// ltModelState is which model the server translates with, for the model
// row to say; asked again when either model setting changes.
type ltModelState struct {
	key     string
	info    api.LiveTranslateModel
	known   bool
	asking  bool
	askedAt time.Time
}

var ltModels = map[*App]*ltModelState{}

func (a *App) ltModelInfo() *ltModelState {
	m := ltModels[a]
	if m == nil {
		m = &ltModelState{}
		ltModels[a] = m
	}
	key := a.sw.str("liveTranslation.model") + "|" + a.sw.str("toolModel.model")
	client := a.client
	if client == nil || m.asking || (m.key == key && m.known) || (m.key == key && time.Since(m.askedAt) < 5*time.Second) {
		return m
	}
	m.key, m.asking, m.askedAt = key, true, time.Now()
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
		defer cancel()
		info, err := client.LiveTranslateModelInfo(ctx)
		a.update(func() {
			m.asking = false
			if err == nil {
				m.info, m.known = info, true
			}
		})
	}()
	return m
}

// ltModelLine says the model translations go to and where it comes from.
func ltModelLine(m *ltModelState) string {
	T := i18n.T
	if !m.known {
		return T("liveTranslate.modelDesc", "A small, fast model is plenty")
	}
	if m.info.Model == "" {
		return T("liveTranslate.noModel", "No model to translate with: set a tool model")
	}
	from := T("liveTranslate.from.tool", "the tool model")
	switch m.info.From {
	case "liveTranslation":
		from = T("liveTranslate.from.own", "the live translation model")
	case "toolModelAuto":
		from = T("liveTranslate.from.toolAuto", "the tool model (picked automatically)")
	}
	label := m.info.Label
	if label == "" {
		label = m.info.Model
	}
	return T("liveTranslate.using", "Using {{model}}, from {{from}}", "model", label, "from", from)
}

// chatLiveTranslateAdvanced is the model, set once: a cheap one of its
// own, or the tool model; the row says which is in use.
func (a *App) chatLiveTranslateAdvanced(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	T := i18n.T
	st := &s.ltPick
	st.path = "liveTranslation.model"
	st.placeholder = T("settings.toolModel.useDefault", "Use Default Tool Model")
	a2Mark(c, p, "settings-chat-live-model", sRowOf(c.Key("lt-model"), p, sRowSpec{
		title: T("liveTranslate.model", "Live translation model"),
		desc:  ltModelLine(a.ltModelInfo()),
		reset: a.modelReset(st.path),
		below: func() { a.modelSelector(c, p, st, false) },
	}))
}
