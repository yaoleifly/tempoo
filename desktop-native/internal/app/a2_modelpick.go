package app

import (
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ToolModelSelector / VisionModelSelector list every available model of
// each ready provider (isProviderReady; ACP providers never), from
// GET /api/providers/:id/models, falling back to the provider's stored
// availableModels, not GET /api/models' enabled ones. While that loads the
// trigger is disabled and says Loading...; with no ready provider the
// General page shows the "No providers configured" guide.

type a2Pick struct {
	asked, loaded bool
	ready         bool // providers.some(isProviderReady)
	acpOnly       bool // every ready provider is an ACP agent, which never runs a tool model
	models        []api.Model
	noVision      map[string]bool // capabilities.vision === false
}

func (a *App) a2PickSt() *a2Pick { return pageState[a2Pick](&a.sw, "a2pick") }

// a2ProviderReady is isProviderReady.
func a2ProviderReady(p api.ProvConfig) bool {
	switch {
	case !p.Enabled:
		return false
	case p.Type == "plugin":
		return p.IsAuthenticated
	case p.APIKey != "":
		return true
	}
	return p.Type == "custom" && p.BaseURL != ""
}

func (a *App) a2PickLoad() {
	st := a.a2PickSt()
	if st.asked || a.client == nil {
		return
	}
	st.asked = true
	client, ctx := a.client, a.ctx
	go func() {
		ps, err := client.ProvList(ctx)
		if err != nil {
			a.update(func() { st.loaded = true })
			return
		}
		ready := false
		var use []api.ProvConfig
		for _, p := range ps {
			if a2ProviderReady(p) {
				ready = true
				if p.Type != "acp" {
					use = append(use, p)
				}
			}
		}
		lists := make([][]api.A2PickModel, len(use))
		var wg sync.WaitGroup
		for i, p := range use {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ms, err := client.A2ProviderModels(ctx, p.ID)
				if err != nil {
					ms = a2AvailableModels(p.AvailableModels)
				}
				lists[i] = ms
			}()
		}
		wg.Wait()
		var models []api.Model
		noVision := map[string]bool{}
		for i, p := range use {
			for _, m := range lists[i] {
				if m.ID == "" || (m.Capabilities.ImageOutput != nil && *m.Capabilities.ImageOutput) {
					continue
				}
				mm := api.Model{ProviderID: p.ID, ProviderName: p.Name, ProviderType: p.Type, ID: m.ID, Name: m.Name}
				mm.ProviderIcon = provIconFor(p.ID, p.Icon, p.BaseURL) // w7: ProviderLogo in the pickers
				if v := m.Capabilities.Vision; v != nil {
					mm.Capabilities.Vision = *v
					if !*v {
						noVision[mm.Key()] = true
					}
				}
				models = append(models, mm)
			}
		}
		a.update(func() {
			st.loaded, st.ready, st.models, st.noVision = true, ready, models, noVision
			st.acpOnly = ready && len(use) == 0
		})
	}()
}

// a2AvailableModels is the fallback: provider.availableModels' id, name and
// capabilities.
func a2AvailableModels(raw []map[string]any) []api.A2PickModel {
	var out []api.A2PickModel
	for _, m := range raw {
		var pm api.A2PickModel
		pm.ID, _ = m["id"].(string)
		pm.Name, _ = m["name"].(string)
		if caps, ok := m["capabilities"].(map[string]any); ok {
			if v, ok := caps["vision"].(bool); ok {
				pm.Capabilities.Vision = &v
			}
			if img, ok := caps["imageOutput"].(bool); ok {
				pm.Capabilities.ImageOutput = &img
			}
		}
		if ov, ok := m["capabilityOverrides"].(map[string]any); ok {
			if img, ok := ov["imageOutput"].(bool); ok {
				pm.Capabilities.ImageOutput = &img
			}
		}
		out = append(out, pm)
	}
	return out
}

// a2PickModels is the picker's list; vision drops the known non-vision
// models only.
func (a *App) a2PickModels(vision bool) []api.Model {
	st := a.a2PickSt()
	a.a2PickLoad()
	var out []api.Model
	have := map[string]bool{}
	for _, m := range st.models {
		have[m.Key()] = true
		if !vision || !st.noVision[m.Key()] {
			out = append(out, m)
		}
	}
	// A model enabled in the chat picker (GET /api/models) is offered too:
	// a provider whose own list came back empty (a local server, models
	// typed in by hand) left the tool picker with "No models found" while
	// its chats ran fine (Discord: Moon). ACP agents never run a tool model.
	if st.loaded {
		for _, m := range a.models {
			if m.ProviderType == "acp" || have[m.Key()] || (vision && !m.Capabilities.Vision) {
				continue
			}
			have[m.Key()] = true
			out = append(out, m)
		}
	}
	return out
}

// a2PickGate draws the picker's loading trigger, or the General page's
// no-providers guide, in the selector's place; true when it did.
func (a *App) a2PickGate(c *ui.Context, p *theme.Palette, vision, guide bool) bool {
	st := a.a2PickSt()
	a.a2PickLoad()
	T := i18n.T
	if !st.loaded {
		ui.Row(c).Gap(sgInlineX).AlignItems(ui.Stretch).Children(func() {
			mgPick(c, p, "pick-loading", pickOpt{label: T("common.loading", "Loading…"), empty: true, spin: true, disabled: true}).Grow(1)
			if !vision {
				mgBtn(c.Key("pick-test-loading"), p, btnOpt{V: btnOutline, Icon: siFlaskConical, IconOnly: true,
					Label: T("settings.toolModel.test", "Test model"), Disabled: true}).Shrink(0)
			}
		})
		return true
	}
	if st.ready || !guide {
		return false
	}
	ui.Row(c).Gap(sgListItemPad).AlignItems(ui.Start).Padding(sgStackY).Radius(sgRadius).
		Border(sgRule, p.Primary.Alpha(0.2)).Background(p.Primary.Alpha(0.05)).Children(func() {
		ui.Icon(c, siCircleAlert).Size(16.25, 16.25).Shrink(0).Margin(sgTextY, 0, 0, 0).TextColor(p.Primary)
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, T("settings.toolModel.noProviders", "No providers configured")).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
			ui.Text(c, T("settings.toolModel.noProvidersDesc", "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(sgTight, 0, 0, 0)
			ui.Row(c).Margin(sgFieldY, 0, 0, 0).Children(func() {
				b := g4Btn(c.Key("pick-configure"), p, g4B{v: g4Outline, sm: true, icon: siSettings, label: T("settings.toolModel.configureProviders", "Configure providers"), fg: p.Primary})
				if b.Clicked() {
					a.a2GoTab("providers")
				}
			})
		})
	})
	return true
}

// The pickers' lists follow the providers: a revisit of General or Memory
// loads them again (useProviders revalidates on mount).
func init() {
	for _, tab := range []string{"general", "memory"} {
		prev := a2Enter[tab]
		a2Enter[tab] = func(a *App) {
			if prev != nil {
				prev(a)
			}
			if a.a2Visited("a2pick") {
				a.a2PickSt().asked = false
			}
		}
	}
}

// a2NoneValue is what "Use default" writes: General's handlers store
// undefined, Memory's handleMemoryUpdate an empty string.
func a2NoneValue(path string) any {
	if path != "" {
		return ""
	}
	return nil
}
