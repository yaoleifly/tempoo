package app

import (
	"fmt"
	"log"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// EmbeddingModelSelector.tsx: local models plus every capable provider's
// embedding models in a searchable combobox.

const memDefaultEmbed = "text-embedding-3-small"

var (
	memOpenAIEmbeds = []string{"text-embedding-3-small", "text-embedding-3-large", "text-embedding-ada-002"}
	memGoogleEmbeds = []string{"text-embedding-004", "embedding-001"}
	memEmbedTypes   = map[string]bool{"openai": true, "google": true, "aihubmix": true, "openrouter": true, "deepseek": true,
		"azure": true, "moonshot": true, "volcengine": true, "custom": true, "ollama": true}
	memEmbedNames = []string{"embed", "bge-", "e5-", "gte-", "instructor", "minilm", "nomic-embed", "mxbai-embed"}
)

type memEmbedOpt struct {
	modelID, name, providerID, providerName, providerType, value string
	local                                                        *api.MemoryLocalModel
}

type memEmbed struct {
	providers     []api.MemoryProvider
	provModels    map[string][]api.MemoryProviderModel
	local         []api.MemoryLocalModel
	provLoading   bool
	modelsLoading bool
	open          bool
	pres          presence
	search        string
	hi            int
	h             float32
	focused       bool
}

type memEmbedRow struct {
	header string
	local  bool
	opt    *memEmbedOpt
	clear  bool
}

func memIsEmbedModel(m api.MemoryProviderModel) bool {
	if m.Capabilities.Embedding != nil {
		return *m.Capabilities.Embedding
	}
	id := strings.ToLower(m.ID)
	for _, k := range memEmbedNames {
		if strings.Contains(id, k) {
			return true
		}
	}
	return false
}

func (a *App) memEmbedMount(st *memState) {
	client := a.client
	if client == nil {
		return
	}
	st.embed.provLoading, st.embed.modelsLoading = true, false
	go func() {
		ls, err := client.MemoryLocalModels(a.ctx)
		a.update(func() {
			if err == nil {
				st.embed.local = ls
			}
		})
	}()
	go func() {
		ps, err := client.MemoryProviders(a.ctx)
		if err != nil {
			log.Printf("Failed to fetch providers: %v", err)
			a.update(func() { st.embed.provLoading = false })
			return
		}
		a.update(func() {
			st.embed.providers, st.embed.provLoading = ps, false
			st.embed.modelsLoading = true
		})
		models := map[string][]api.MemoryProviderModel{}
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, pr := range ps {
			if !pr.Enabled || !memEmbedTypes[pr.Type] {
				continue
			}
			wg.Add(1)
			go func(pr api.MemoryProvider) {
				defer wg.Done()
				ms, err := client.MemoryProviderModels(a.ctx, pr.ID)
				if err != nil {
					ms = pr.AvailableModels
				}
				mu.Lock()
				models[pr.ID] = ms
				mu.Unlock()
			}(pr)
		}
		wg.Wait()
		a.update(func() { st.embed.provModels, st.embed.modelsLoading = models, false })
	}()
}

func (e *memEmbed) options() []memEmbedOpt {
	T := i18n.T
	var out []memEmbedOpt
	for i := range e.local {
		m := &e.local[i]
		out = append(out, memEmbedOpt{modelID: m.ID, name: m.Name, providerID: "__local__",
			providerName: T("settings.memory.localModels", "Local Models"), providerType: "custom", value: "__local__:" + m.ID, local: m})
	}
	for _, pr := range e.providers {
		if !pr.Enabled || !memEmbedTypes[pr.Type] {
			continue
		}
		if pr.APIKey == "" && !(pr.Type == "custom" && pr.BaseURL != "") {
			continue
		}
		var found []api.MemoryProviderModel
		for _, m := range e.provModels[pr.ID] {
			if memIsEmbedModel(m) {
				found = append(found, m)
			}
		}
		add := func(id, name string) {
			if name == "" {
				name = id
			}
			out = append(out, memEmbedOpt{modelID: id, name: name, providerID: pr.ID, providerName: pr.Name, providerType: pr.Type, value: pr.ID + ":" + id})
		}
		var fallback []string
		switch pr.Type {
		case "openai", "aihubmix", "openrouter":
			fallback = memOpenAIEmbeds
		case "google":
			fallback = memGoogleEmbeds
		}
		// Magpie says which models embed, and runs no other: OpenAI's names
		// picked here failed every time (X: @OoopsHh).
		magpie := isMagpieProv(&api.ProvConfig{ID: pr.ID, BaseURL: pr.BaseURL, APIKey: pr.APIKey})
		if len(found) == 0 && !magpie {
			for _, id := range fallback {
				add(id, id)
			}
		}
		for _, m := range found {
			add(m.ID, m.Name)
		}
	}
	return out
}

func (e *memEmbed) defaultValue() string {
	for _, p := range e.providers {
		if p.Type == "openai" && p.Enabled && p.APIKey != "" {
			return p.ID + ":" + memDefaultEmbed
		}
	}
	for _, p := range e.providers {
		if (p.Type == "aihubmix" || p.Type == "openrouter") && p.Enabled && p.APIKey != "" {
			return p.ID + ":" + memDefaultEmbed
		}
	}
	for _, p := range e.providers {
		if p.Enabled && p.APIKey != "" && memEmbedTypes[p.Type] {
			if p.Type == "google" {
				return p.ID + ":" + memGoogleEmbeds[0]
			}
			return p.ID + ":" + memDefaultEmbed
		}
	}
	return memDefaultEmbed
}

func (e *memEmbed) normalize(value string, opts []memEmbedOpt) string {
	if value == "" || strings.Contains(value, ":") {
		return value
	}
	for _, o := range opts {
		if o.modelID == value {
			return o.value
		}
	}
	for _, p := range e.providers {
		if p.Type == "openai" && p.Enabled && p.APIKey != "" {
			return p.ID + ":" + value
		}
	}
	for _, p := range e.providers {
		if (p.Type == "aihubmix" || p.Type == "openrouter") && p.Enabled && p.APIKey != "" {
			return p.ID + ":" + value
		}
	}
	return value
}

func (a *App) memEmbedSelector(c *ui.Context, p *theme.Palette, st *memState) {
	T := i18n.T
	e := &st.embed
	value := a.sw.str("memory.embeddingModel")
	opts := e.options()
	def := e.defaultValue()
	eff := e.normalize(value, opts)
	if eff == "" {
		eff = def
	}
	var selected *memEmbedOpt
	for i := range opts {
		if opts[i].value == eff {
			selected = &opts[i]
			break
		}
	}
	display := ""
	switch {
	case selected != nil:
		display = selected.name
	case eff != "":
		display = eff[strings.Index(eff, ":")+1:]
	}
	loading := e.provLoading || e.modelsLoading

	trig := ui.ButtonBase(c.Key("embed-trigger")).FillWidth().Height(32.5).Padding(0, sgStackY).Radius(swCardRadius).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).Label(display).Disabled(loading)
	outlineSurface(trig, p)
	trig.Children(func() {
		ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
			switch {
			case loading:
				memSpinner(c, 13, p.Foreground)
				ui.Text(c, T("common.loading", "Loading...")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			case display != "":
				if strings.HasPrefix(eff, "__local__:") {
					ui.Icon(c, siMemHardDrive).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
				} else if selected != nil && selected.providerType != "" {
					// ProviderLogo (w7).
					provLogo(c, p, selected.providerType, e.w7EmbedProvIcon(selected.providerID), 13, p.Foreground.Alpha(0.4))
				}
				ui.Text(c, display).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
				if value == "" {
					ui.Text(c, "("+T("settings.memory.defaultModel", "default")+")").Shrink(0).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				}
			default:
				ui.Text(c, T("settings.memory.selectEmbeddingModel", "Select embedding model")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			}
		})
		if !loading {
			ui.Icon(c, siMemChevronDown).Size(13, 13).Shrink(0).Margin(0, 0, 0, sgIconX).TextColor(p.Foreground).Opacity(0.5)
		}
	})
	if trig.Clicked() && !loading {
		e.open = !e.open
		if e.open {
			e.search, e.hi, e.focused = "", 0, false
			x2EmbedReset(e) // x2_embedorder.go: a new popover session
		}
	}
	a.memEmbedPopover(c, p, st, trig, opts, value, eff, def, selected)
}

func (a *App) memEmbedPopover(c *ui.Context, p *theme.Palette, st *memState, trig ui.Element, opts []memEmbedOpt, value, eff, def string, selected *memEmbedOpt) {
	T := i18n.T
	e := &st.embed
	open := e.open
	shown := e.pres.shown(open)
	if !shown {
		return
	}
	// w7_pickers.go: cmdk's filter, sort and selection.
	rows, selectable, reveal := a.w7EmbedRows(e, opts, value, eff, selected)
	choose := func(r memEmbedRow) {
		e.open = false
		if r.clear {
			a.memSelectEmbedding(st, "")
			return
		}
		if r.opt == nil {
			return
		}
		if l := r.opt.local; l != nil && !l.Downloaded {
			if client := a.client; client != nil {
				id := l.ID
				go func() {
					if err := client.MemoryLocalDownload(a.ctx, id); err != nil {
						log.Printf("local embedding download: %v", err)
					}
				}()
			}
		}
		a.memSelectEmbedding(st, r.opt.value)
	}

	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		panel.Margin(sgMenuGap, 0, 0, 0)
		popShadow(panel.Width(trig.Bounds().W).Radius(radiusMd).Clip().Background(p.Popover).Border(1, p.Border), p)
		_, wh := c.Size()
		ab := trig.Bounds()
		if h := panel.Bounds().H; h > 0 {
			e.h = h
		}
		if e.h > 0 && ab.Y+ab.H+4+e.h > wh {
			e.pres.radix(panel, open, 0, slide, 0, 1)
		} else {
			e.pres.radix(panel, open, 0, -slide, 0, 0)
		}
		panel.Children(func() {
			ui.Row(c).Padding(0, sgListItemPad).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Icon(c, siMemSearch).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(0.5)
				in := ui.TextInputBase(c.Key("embed-search"), &e.search).PlainSelection().Placeholder(T("settings.memory.searchEmbeddingModels", "Search embedding models...")).
					PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).
					Grow(1).Height(32.5).Padding(0, sgIconX).Background(ui.Transparent).BorderWidth(0)
				if !e.focused {
					in.Focus()
					e.focused = true
				}
				in.OnTextKey(func(k ui.TextKey) bool {
					if k.Mods != 0 {
						return false
					}
					switch k.Key {
					case ui.KeyDown:
						e.hi = min(e.hi+1, len(selectable)-1)
						w7EmbedNav(e)
					case ui.KeyUp:
						e.hi = max(e.hi-1, 0)
						w7EmbedNav(e)
					case ui.KeyEnter:
						if e.hi < len(selectable) {
							choose(rows[selectable[e.hi]])
						}
					case ui.KeyEscape:
						e.open = false
					default:
						return false
					}
					return true
				})
			})
			ui.Scroll(c.Key("embed-list")).MaxHeight(300).Padding(sgTextY).Children(func() {
				if len(rows) == 0 {
					ui.Text(c, T("settings.memory.noEmbeddingModelsFound", "No embedding models found")).Padding(sgEmptyPadY, 0).TextAlign(ui.Center).
						FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
					return
				}
				si := 0
				for i, r := range rows {
					if r.header != "" {
						ui.Row(c.Key(fmt.Sprint("h", i))).Height(25.75).Padding(0, sgIconX).Gap(sgTight).AlignItems(ui.Center).Children(func() {
							if r.local {
								ui.Icon(c, siMemHardDrive).Size(13, 13).TextColor(p.MutedForeground)
							} else {
								pt, pi := e.w7EmbedGroupLogo(r.header) // w7: ProviderLogo
								provLogo(c, p, pt, pi, 13, p.Foreground.Alpha(0.4))
							}
							ui.Text(c, r.header).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.MutedForeground)
						})
						continue
					}
					idx := si
					si++
					hi := idx == e.hi
					label := "__clear__"
					if r.opt != nil {
						label = r.opt.name
					}
					wrap := ui.ButtonBase(c.Key(fmt.Sprint("r", i))).Height(26).Margin(0, 0, sgChipPadY, 0).Label(label)
					if hi && reveal {
						wrap.ScrollIntoView() // w7: cmdk scrollSelectedIntoView (block 'nearest')
					}
					if wrap.Hovered() && e.hi != idx {
						e.hi = idx
					}
					sel := r.opt != nil && r.opt.value == eff
					wrap.Children(func() {
						inner := ui.Row(c).Grow(1).AlignSelf(ui.Stretch).Padding(0, sgIconX).Gap(sgIconX).AlignItems(ui.Center).Radius(radiusSm) // h-full: ButtonBase centres its children, so the highlight would only cover the text line
						if hi { // cmdk's data-selected: bg-primary/15, dark /25
							a := float32(0.15)
							if p.Dark {
								a = 0.25
							}
							inner.Background(p.Primary.Alpha(a))
						}
						inner.Children(func() {
							if r.clear {
								ui.Icon(c, siMemCheck).Size(13, 13).Shrink(0).Opacity(0)
								ui.Text(c, T("settings.memory.useDefaultEmbeddingModel", "Use default (text-embedding-3-small)")).
									FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
								return
							}
							op := float32(0)
							if sel {
								op = 1
							}
							ui.Icon(c, siMemCheck).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(op)
							ui.Text(c, r.opt.name).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).
								MaxLines(1).Ellipsis("…").Grow(1).TextAlign(ui.Start)
							if l := r.opt.local; l != nil {
								ui.Row(c).Gap(sgTextY).AlignItems(ui.Center).Shrink(0).Children(func() {
									ui.Text(c, l.SizeLabel).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
									if !l.Downloaded {
										ui.Icon(c, siMemDownload).Size(13, 13).TextColor(p.MutedForeground)
									}
								})
							}
							if r.opt.value == def {
								ui.Text(c, "("+T("settings.memory.defaultModel", "default")+")").Shrink(0).
									FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
							}
						})
					})
					if wrap.Clicked() && open {
						choose(r)
					}
				}
			})
		})
	})
	if open && !shown {
		e.open = false
	}
}
