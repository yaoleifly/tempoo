package app

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The context window, set from the gauge's card: for the open chat
// (chatview_gauge_chatwin.go), or for all chats as the model's Context
// Window override (capabilityOverrides.contextWindow, as in Model Options),
// so it stays for every new chat on that model (Discord: xiaoyumuxi). On a
// Claude Code agent the server also hands it to Claude Code as its
// auto-compact window, so a CLI update that moves a model to 1M does not
// undo it.

// cvWinPresets are the windows offered; 0 is Auto (no override).
var cvWinPresets = []int{0, 200_000, 400_000, 1_000_000}

// cvWin is the card's view of the open model's override.
type cvWin struct {
	key      string // providerID:modelID it was read for
	thread   string // the chat the card was last drawn for
	stale    bool   // the card was opened: read the override again
	loaded   bool   // a DB provider's model: the row shows
	override int
	busy     bool
	seq      int
	editing  bool   // the Custom chip is open as a field
	draft    string // what is typed in it
	focused  bool   // the field had focus (a blur then closes it)
}

// cvWinMin and cvWinMax bound a typed window.
const (
	cvWinMin = 1_000
	cvWinMax = 10_000_000
)

// cvParseWindow reads a typed window: "300K", "1.5M", "256000",
// "256,000". ok is false for anything else or out of range.
func cvParseWindow(s string) (int, bool) {
	s = strings.ToLower(strings.TrimSpace(strings.NewReplacer(",", "", "_", "", " ", "").Replace(s)))
	mul := 1.0
	switch {
	case strings.HasSuffix(s, "k"):
		mul, s = 1_000, strings.TrimSuffix(s, "k")
	case strings.HasSuffix(s, "m"):
		mul, s = 1_000_000, strings.TrimSuffix(s, "m")
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f <= 0 {
		return 0, false
	}
	n := int(f*mul + 0.5)
	if n < cvWinMin || n > cvWinMax {
		return 0, false
	}
	return n, true
}

// cvSplitModel is "provider:model" split at the first colon.
func cvSplitModel(key string) (pid, mid string, ok bool) {
	i := strings.IndexByte(key, ':')
	if i <= 0 || i == len(key)-1 {
		return "", "", false
	}
	return key[:i], key[i+1:], true
}

// cvModelOverride is a stored model's contextWindow override, 0 when none.
func cvModelOverride(m map[string]any) int {
	if o, ok := m["capabilityOverrides"].(map[string]any); ok {
		if n, ok := o["contextWindow"].(float64); ok && n > 0 {
			return int(n)
		}
	}
	return 0
}

// cvWithOverride is availableModels with mid's contextWindow override set
// to n (0 removes it); a model the list lacks gets a manual entry, as
// Model Options does.
func cvWithOverride(models []map[string]any, mid string, n int) []map[string]any {
	edit := func(m map[string]any) map[string]any {
		nm := map[string]any{}
		for k, v := range m {
			nm[k] = v
		}
		caps := map[string]any{}
		if o, ok := m["capabilityOverrides"].(map[string]any); ok {
			for k, v := range o {
				caps[k] = v
			}
		}
		if n > 0 {
			caps["contextWindow"] = float64(n)
		} else {
			delete(caps, "contextWindow")
		}
		if len(caps) > 0 {
			nm["capabilityOverrides"] = caps
		} else {
			nm["capabilityOverrides"] = nil
		}
		return nm
	}
	out := make([]map[string]any, 0, len(models)+1)
	found := false
	for _, m := range models {
		if provMID(m) == mid {
			m, found = edit(m), true
		}
		out = append(out, m)
	}
	if !found {
		out = append(out, edit(map[string]any{"id": mid, "name": mid, "isManual": true}))
	}
	return out
}

func cvFindProv(list []api.ProvConfig, id string) *api.ProvConfig {
	for i := range list {
		if list[i].ID == id {
			return &list[i]
		}
	}
	return nil
}

// cvWinLoad reads the open model's override: once per model, and again each
// time the card opens, as another device may have changed it.
func (a *App) cvWinLoad(key string) {
	w := &a.cv.win
	if w.thread != a.current {
		w.thread, w.editing = a.current, false
	}
	if a.client == nil || w.key == key && (!w.stale || w.busy) {
		return
	}
	if w.key != key {
		*w = cvWin{key: key, thread: w.thread, seq: w.seq}
	}
	w.stale = false
	w.seq++
	pid, mid, ok := cvSplitModel(key)
	if !ok {
		return
	}
	seq, cl, update := w.seq, a.client, a.cvUpdate()
	go func() {
		list, err := cl.ProvList(a.ctx)
		update(func() {
			if a.cv.win.seq != seq || err != nil {
				return
			}
			prov := cvFindProv(list, pid)
			if prov == nil || prov.PluginID != "" {
				return
			}
			a.cv.win.loaded, a.cv.win.override = true, 0
			for _, m := range prov.AvailableModels {
				if provMID(m) == mid {
					a.cv.win.override = cvModelOverride(m)
				}
			}
		})
	}()
}

// cvWinSave stores n as the open model's override, which the open chat then
// follows, and refetches the gauge.
func (a *App) cvWinSave(n int) {
	w := &a.cv.win
	pid, mid, ok := cvSplitModel(w.key)
	if !ok || w.busy || a.client == nil {
		return
	}
	prev := w.override
	w.busy, w.override = true, n
	w.seq++
	seq, key, cl, thread := w.seq, w.key, a.client, a.current
	update := a.cvUpdate()
	go func() {
		err := func() error {
			list, err := cl.ProvList(a.ctx)
			if err != nil {
				return err
			}
			prov := cvFindProv(list, pid)
			if prov == nil {
				return errNoProvider
			}
			_, err = cl.ProvUpdateModels(a.ctx, pid, prov.Models, cvWithOverride(prov.AvailableModels, mid, n))
			return err
		}()
		update(func() {
			if a.cv.win.seq == seq {
				a.cv.win.busy = false
				if err != nil {
					a.cv.win.override = prev
					a.cv.gaugeErr, a.cv.gaugeNotice = i18n.T("settings.providersUi.saveOptionsFailed", "Failed to save model options"), false
				}
			}
			if err == nil {
				if _, own := a.cvChatWindow(thread, key); own && a.cv.win.seq == seq {
					a.cvChatWindowPut(thread, key, 0, false)
				} else {
					a.fetchContextUsage(thread, key)
				}
				a.provModelsChanged()
			}
		})
	}()
}

type cvErr string

func (e cvErr) Error() string { return string(e) }

const errNoProvider = cvErr("provider not found")

// cvWinLabel is a preset's chip text.
func cvWinLabel(n int) string {
	switch {
	case n == 0:
		return i18n.T("chat.contextUsage.windowAuto", "Auto")
	case n >= 1_000_000 && n%1_000_000 == 0:
		return strings.TrimSuffix(fmtTokens(n), ".0M") + "M"
	case n%1000 == 0:
		return strings.TrimSuffix(fmtTokens(n), ".0K") + "K"
	}
	return fmtTokens(n)
}

// cvWinRow is the card's window row: a label, then Auto and the presets
// (plus the stored value when it is none of them) as chips.
func (a *App) cvWinRow(c *ui.Context, p *theme.Palette) {
	a.cvWinLoad(a.pickModel())
	w := &a.cv.win
	if !w.loaded {
		return
	}
	picked, own := a.cvWindows()
	opts := cvWinPresets
	if !slices.Contains(opts, picked) {
		opts = append(slices.Clone(opts), picked)
	}
	ui.Column(c).Gap(3.25).Children(func() {
		ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(6.5).Children(func() {
			ui.Text(c, i18n.T("chat.contextUsage.window", "Context window")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			if own {
				a.cvWinAll(c, p)
			}
		})
		// The chips wrap inside the card: a stored custom window adds a
		// chip, and Custom opens as a field, which would otherwise run
		// past the card's edge (Discord: fan).
		ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(3.25).Children(func() {
			for _, n := range opts {
				sel := n == picked
				b := ui.ButtonBase(c.Key("cv-win-"+strconv.Itoa(n))).Height(20).Padding(0, 6.5, 0, 6.5).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).
					Label(cvWinLabel(n)).Disabled(w.busy)
				switch {
				case sel:
					b.Background(p.Muted)
				case b.Hovered() && !w.busy:
					b.Background(rowHover(p))
				}
				b.Transition(colorFade(hoverDuration))
				fg := p.MutedForeground
				if sel {
					fg = p.PopoverForeground
				}
				b.Children(func() {
					ui.Text(c, cvWinLabel(n)).FontSize(textXs).LineHeight(lhXs).FontWeight(500).FontFeatures("tnum").TextColor(fg)
				})
				if b.Clicked() && !sel {
					a.cvWinPick(n)
				}
			}
			a.cvWinCustom(c, p)
		})
	})
}

// cvWinAll is the row's quiet action while the chat's window is its own.
func (a *App) cvWinAll(c *ui.Context, p *theme.Palette) {
	label := i18n.T("chat.contextUsage.windowForAll", "Use for all chats")
	b := ui.ButtonBase(c.Key("cv-win-all")).Label(label).Disabled(a.cv.win.busy)
	fg := p.MutedForeground
	if b.Hovered() && !a.cv.win.busy {
		fg = p.PopoverForeground
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).NoWrap().TextColor(fg)
	})
	if b.Clicked() {
		a.cvWinForAll()
	}
}

// cvWinCustom is the last chip, Custom: it opens as a field that takes any
// window ("300K", "1.5M", "256000"); Enter stores it, leaving the field
// closes it (Discord: xiaoyumuxi).
func (a *App) cvWinCustom(c *ui.Context, p *theme.Palette) {
	w := &a.cv.win
	if !w.editing {
		label := i18n.T("chat.contextUsage.windowCustom", "Custom")
		b := ui.ButtonBase(c.Key("cv-win-custom")).Height(20).Padding(0, 6.5, 0, 6.5).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).
			Label(label).Disabled(w.busy)
		if b.Hovered() && !w.busy {
			b.Background(rowHover(p))
		}
		b.Transition(colorFade(hoverDuration))
		b.Children(func() {
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground)
		})
		if b.Clicked() {
			w.editing, w.draft, w.focused = true, "", false
			if n, _ := a.cvWindows(); n != 0 {
				w.draft = cvWinLabel(n)
			}
		}
		return
	}
	a.cvWinField(c, p)
}

// cvWinField is the Custom chip opened as a field.
func (a *App) cvWinField(c *ui.Context, p *theme.Palette) {
	w := &a.cv.win
	valid := true
	if strings.TrimSpace(w.draft) != "" {
		_, valid = cvParseWindow(w.draft)
	}
	in := ui.TextInputBase(c.Key("cv-win-in"), &w.draft).Placeholder(i18n.T("chat.contextUsage.windowCustomPlaceholder", "e.g. 300K")).
		PlaceholderColor(p.MutedForeground.Alpha(0.6)).TextColor(p.Foreground).FontSize(textXs).LineHeight(lhXs).
		Height(20).Width(64).Padding(0, 6.5).Radius(radiusMd).Border(1, p.Input).AutoFocus().
		OnSubmit(func() {
			if n, ok := cvParseWindow(w.draft); ok {
				w.editing = false
				if was, _ := a.cvWindows(); n != was {
					a.cvWinPick(n)
				}
			}
		})
	if !valid {
		in.BorderColor(p.Destructive.Alpha(0.6))
	}
	if in.Focused() {
		w.focused = true
	} else if w.focused {
		w.editing = false
	}
}
