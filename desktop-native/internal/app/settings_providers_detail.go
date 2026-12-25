package app

import (
	"regexp"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// provDetail is the active TabsContent: a built-in provider's card, a
// custom one, a custom ACP one or a plugin one.
func (a *App) provDetail(c *ui.Context, p *theme.Palette, st *provState) {
	if d := provPredefByID(st.active); d != nil {
		a.provPredefCard(c.Key("card-"+d.id), p, st, d)
		return
	}
	prov := st.byID(st.active)
	if prov == nil {
		return
	}
	key := c.Key("card-" + prov.ID)
	switch prov.Type {
	case "plugin":
		a.provPluginCard(key, p, st, prov)
	case "acp":
		a.provCustomACPCard(key, p, st, prov)
	default:
		a.provCustomCard(key, p, st, prov)
	}
}

// provCardFrame is Card className="flex h-full w-full flex-col
// overflow-hidden p-6": the header over a scrolling space-y-4 p-1 pb-3
// pr-3 body under it, on the grid (sgCardBox).
func provCardFrame(c *ui.Context, p *theme.Palette, header func(), body func()) {
	sgCardBox(c.Key("frame"), p).Grow(1).MinHeight(0).Padding(sgPadY(), sgCardPadX).Gap(sgStackY).Clip().Children(func() {
		header()
		if body == nil {
			return
		}
		ui.Scroll(c.Key("body")).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(0, sgScrollGutter, 0, 0).Gap(sgStackY).Children(body)
		})
	})
}

// provField is a block label (text-sm font-medium mb-2) over a control.
func provField(c *ui.Context, p *theme.Palette, key, label string, fn func()) {
	ui.Column(c.Key(key)).Children(func() {
		provLabel(c, p, label)
		fn()
	})
}

// provPickField is provField over a control that isn't an input (the
// icon picker, a list): the label keeps its mb-2.
func provPickField(c *ui.Context, p *theme.Palette, key, label string, fn func()) {
	ui.Column(c.Key(key)).Children(func() {
		provPickLabel(c, p, label)
		fn()
	})
}

// provDeleteBtn is the 3.5rem × 2.25rem outline Trash2 button.
func provDeleteBtn(c *ui.Context, p *theme.Palette) bool {
	return provIconBtn(c.Key("delete"), p, siProvTrash2, 13, provT("common.delete"), "", false, false, 45.5, 29.25).Clicked()
}

// ---- built-in providers ----

// provPredefCard is a PREDEFINED_PROVIDERS card.
func (a *App) provPredefCard(c *ui.Context, p *theme.Palette, st *provState, d *provDef) {
	prov := st.forPredef(d)
	header := func() {
		ui.Row(c.Key("hdr")).Wrap().AlignItems(ui.Start).Justify(ui.SpaceBetween).Gap(sgStackY).Children(func() {
			ui.Column(c).Grow(1).Shrink(1).Basis(sgHeadMinW).MinWidth(0).Children(func() {
				ui.Row(c).Wrap().Gap(sgIconX).AlignItems(ui.Center).Children(func() {
					provTitle(c, p, d.name)
					provStatusBadge(c, p, prov != nil && prov.Enabled)
				})
				desc := provT(d.descKey)
				if d.id == "monk" && (desc == "" || desc == d.descKey) {
					desc = monkProviderDesc()
				}
				ui.Text(c, desc).Margin(sgTextY, 0, 0, 0).FontSize(textSm).LineHeight(lhSm).TextColor(spGray600)
				if d.id == "monk" {
					a.monkProviderHeaderLinks(c, p)
				}
				if d.id == "magpie" {
					// the gateway is Magpie's: someone without it gets it from here
					ui.Row(c.Key("get")).Margin(sgTextY, 0, 0, 0).Children(func() {
						if provTextLink(c.Key("link"), p, provT("settings.providersUi.getMagpie"), true).Clicked() {
							openExternal(magpieDownloadURL)
						}
					})
				}
				if prov != nil {
					provTestLine(c, p, st, prov.ID)
				}
			})
			ui.Row(c).Shrink(0).Gap(sgIconX).AlignItems(ui.Center).Padding(sgTextY, 0, 0, 0).Children(func() {
				if prov == nil {
					if sButton(c.Key("enable"), p, btnPrimary, provT("settings.providersUi.enableProvider"), false).Clicked() {
						a.provCreatePredefined(st, d)
					}
					return
				}
				var disabled bool
				switch prov.Type {
				case "acp":
					disabled = prov.AcpCommand == "" || st.testing[prov.ID]
				case "ollama":
					disabled = st.testing[prov.ID]
				default:
					disabled = prov.APIKey == "" || st.testing[prov.ID]
				}
				a.provTestButton(c, p, st, prov, disabled)
				a.provEnableSwitch(c, p, st, prov)
			})
		})
	}
	if prov == nil {
		provCardFrame(c, p, header, nil)
		return
	}
	provCardFrame(c, p, header, func() {
		a.provProxySection(c, p, st, prov.ID, prov.Name, d.typ, prov.Models, "")
		switch d.typ {
		case "copilot", "claude-subscription":
			a.brOaProviderAuth(c, p, st, prov, d.typ) // br_oa_providers.go
		case "ollama":
			provField(c, p, "base", provT("settings.providersUi.baseUrl"), func() {
				a.provBaseURLInput(c, p, st, prov, "http://localhost:11434/v1")
				provHintText(c, p, provT("settings.providersUi.ollamaBaseUrlHint"))
			})
			provInfoBox(c, p, "ollama-help", provT("settings.providersUi.gettingStarted"), func() {
				provInfoText(c, p, provT("settings.providersUi.ollamaEnsureRunning"))
			}, []provInfoItem{
				{label: provT("settings.providersUi.installLabel"), link: "ollama.com/download", url: "https://ollama.com/download"},
				{label: provT("settings.providersUi.pullModelLabel"), code: "ollama pull llama3.2"},
				{label: provT("settings.providersUi.runLabel"), code: "ollama serve"},
			})
		case "acp":
			a.provACPFields(c, p, st, prov, d, nil)
			a.agyQuotaBox(c, p, st, prov)
			a.ccQuotaBox(c, p, st, prov)
		default:
			a.provAPIKeyField(c, p, st, prov, d.id)
			a.monkStatusBox(c, p, prov)
			if d.id == "monk" {
				a.monkGuideBox(c, p)
			}
			a.gwQuotaBox(c, p, st, prov)
		}
		a.provTypeFields(c, p, st, prov, d)
		switch d.typ {
		case "copilot", "claude-subscription", "ollama", "acp":
		default:
			if prov.APIKey != "" {
				a.provKeyRoutesSection(c, p, st, prov) // settings_providers_keyroutes.go
			}
		}
		if prov.APIKey != "" {
			cfg := provModelsCfg{
				title: provT("settings.providersUi.models"), fetch: true, search: true, headerMb: sgFieldY,
				searchPh: provT("settings.providersUi.searchModelsPlaceholder"), loading: provT("settings.providersUi.loadingModels"),
				big: true, showing: "settings.providersUi.showingModelsEnabledFirst", empty: true,
			}
			switch d.typ {
			case "azure":
				cfg.title, cfg.fetch, cfg.empty = provT("settings.providersUi.deployments"), false, false
				cfg.manual, cfg.manualPh, cfg.manualHint = true, provT("settings.providersUi.deploymentNamePlaceholder"), provT("settings.providersUi.azureAddDeploymentsHint")
				cfg.searchPh = provT("settings.providersUi.searchDeploymentsPlaceholder")
				cfg.showing = "settings.providersUi.showingDeploymentsEnabledFirst"
			case "acp":
				cfg.manual, cfg.manualPh, cfg.manualHint = true, provT("settings.providersUi.modelIdAcpPlaceholder"), provT("settings.providersUi.manualAddHint")
			}
			a.provModelsSection(c, p, st, prov, cfg)
		}
	})
}

// provEnableSwitch is the header Switch (handleProviderToggle).
func (a *App) provEnableSwitch(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig) {
	if sSwitch(c.Key("enabled"), p, provT("settings.providersUi.active"), prov.Enabled) {
		v, id := !prov.Enabled, prov.ID
		a.provPatch(st, id, map[string]any{"enabled": v}, func(x *api.ProvConfig) { x.Enabled = v }, func() {
			if x := st.byID(id); x != nil {
				x.Enabled = !v
			}
		})
	}
}

// provCreatePredefined is createPredefinedProvider.
func (a *App) provCreatePredefined(st *provState, d *provDef) {
	if a.client == nil {
		return
	}
	body := provPredefBody(d, "")
	client := a.client
	go func() {
		_, err := client.ProvCreate(a.ctx, body)
		a.update(func() {
			if err != nil {
				a.showError(err.Error())
			}
			a.provLoad(st)
			a.provModelsChanged()
		})
	}()
}

// provPredefBody is the POST /api/providers body for a predefined
// provider, with apiKey when given (otherwise the placeholder the type
// needs, or none).
func provPredefBody(d *provDef, apiKey string) map[string]any {
	key := apiKey
	if key == "" {
		switch d.typ {
		case "acp":
			key = "acp-provider"
		case "ollama":
			key = "ollama"
		}
		if d.id == "magpie" {
			key = magpieGatewayAPIKey
		}
	}
	body := map[string]any{"id": d.id, "name": d.name, "type": d.typ, "apiKey": key, "models": []string{}, "enabled": true}
	if d.id == "monk" {
		body["apiFormat"] = "openai-chat"
		body["icon"] = provMonkIconID
	}
	if d.id == "magpie" {
		body["apiFormat"] = "openai-chat"
		body["icon"] = provMagpieIconID
	}
	if d.baseURL != "" {
		body["baseURL"] = d.baseURL
	}
	if d.typ == "acp" {
		if d.acpCommand != "" {
			body["acpCommand"] = d.acpCommand
		}
		args := d.acpArgs
		if args == nil {
			args = []string{}
		}
		body["acpArgs"] = args
	}
	return body
}

// provAutoFillACP is the effect that fills a built-in ACP provider's
// empty command (and args) from its definition.
func (a *App) provAutoFillACP(st *provState) {
	for i := range st.list {
		prov := &st.list[i]
		if prov.Type != "acp" || prov.AcpCommand != "" || st.autoACP[prov.ID] {
			continue
		}
		d := provPredefByID(prov.ID)
		if d == nil || d.acpCommand == "" {
			continue
		}
		st.autoACP[prov.ID] = true
		patch := map[string]any{"acpCommand": d.acpCommand}
		if len(prov.AcpArgs) == 0 && len(d.acpArgs) > 0 {
			patch["acpArgs"] = d.acpArgs
		}
		cmd, args := d.acpCommand, d.acpArgs
		a.provPatch(st, prov.ID, patch, func(x *api.ProvConfig) {
			x.AcpCommand = cmd
			if len(x.AcpArgs) == 0 && len(args) > 0 {
				x.AcpArgs = args
			}
		}, nil)
	}
}

// provBaseURLInput is the DebouncedInput bound to baseURL
// (handleBaseURLChange: an empty value stores null).
func (a *App) provBaseURLInput(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, ph string) ui.Element {
	id := prov.ID
	return a.provDebounced(c, p, st, "base-"+id, prov.BaseURL, ph, false, func(v string) {
		a.provSetBaseURL(st, id, v)
	})
}

func (a *App) provSetBaseURL(st *provState, id, v string) {
	var val any = v
	if v == "" {
		val = nil
	}
	a.provPatch(st, id, map[string]any{"baseURL": val}, func(x *api.ProvConfig) { x.BaseURL = v }, nil)
}

// provAPIKeyField is the API key Input with its Eye toggle and the
// "Get your API key from" link.
func (a *App) provAPIKeyField(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, linkID string) {
	id := prov.ID
	provField(c, p, "apikey", provT("settings.providersUi.apiKey"), func() {
		ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
			show := st.showKey[id]
			in := a.provDebounced(c, p, st, "key-"+id, prov.APIKey, provT("settings.providersUi.enterApiKeyPlaceholder"), !show, func(v string) {
				a.provPatch(st, id, map[string]any{"apiKey": v}, func(x *api.ProvConfig) { x.APIKey = v }, nil)
			})
			in.Grow(1).MinWidth(0)
			ux23Reveal(c.Key("eye"), p, &show, 26)
			st.showKey[id] = show
		})
		link, ok := provAPIKeyLinks[linkID]
		if !ok {
			return
		}
		ui.Column(c.Key("keylink")).Margin(sgTight, 0, 0, 0).Children(func() {
			ui.Row(c).Gap(sgTextY).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, provT("settings.providersUi.getApiKeyFrom")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				if provTextLink(c.Key("link"), p, link[1], true).Clicked() {
					openExternal(link[0])
				}
			})
			if linkID == "aihubmix" {
				ui.Row(c.Key("aff")).Margin(sgTextY, 0, 0, 0).AlignItems(ui.Center).Wrap().Children(func() {
					col := p.MutedForeground.Alpha(0.8)
					ui.Text(c, provT("providers.aihubmix.affiliateNoteBefore")).FontSize(textXs).LineHeight(lhXs).TextColor(col)
					if provTextLink(c.Key("afflink"), p, provT("providers.aihubmix.affiliateLinkText"), true).Clicked() {
						openExternal(link[0])
					}
					ui.Text(c, provT("providers.aihubmix.affiliateNoteAfter")).FontSize(textXs).LineHeight(lhXs).TextColor(col)
				})
			}
		})
	})
}

// provTextLink is an inline text-primary hover:underline link, with an
// ExternalLink h-3 icon when ext.
func provTextLink(c *ui.Context, p *theme.Palette, s string, ext bool) ui.Element {
	b := ui.ButtonBase(c).Gap(sgTextY).AlignItems(ui.Center).Label(s).Cursor(ui.CursorPointer)
	hov := b.Hovered()
	return b.Children(func() {
		t := ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.Primary)
		if hov {
			t.Underline()
		}
		if ext {
			ui.Icon(c, siProvExternalLink).Size(9.75, 9.75).TextColor(p.Primary)
		}
	})
}

// provInfoItem is one li of a help box: a bold label and a code or link.
type provInfoItem struct{ label, code, link, url string }

// provInfoBox is the text-xs text-muted-foreground bg-muted/50
// rounded-md p-3 space-y-2 help box with its list-disc list.
func provInfoBox(c *ui.Context, p *theme.Palette, key, title string, intro func(), items []provInfoItem) {
	ui.Column(c.Key(key)).Padding(sgListItemPad).Gap(sgIconX).Radius(swCardRadius).Background(p.Muted.Alpha(0.5)).Children(func() {
		ui.Text(c, title).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.MutedForeground)
		if intro != nil {
			intro()
		}
		ui.Column(c).Gap(sgTextY).Margin(0, 0, 0, sgTextY).Children(func() {
			for i, it := range items {
				ui.Row(c.Key(i)).Gap(sgTextY).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(c, "•").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(0, sgTextY, 0, 0)
					ui.Text(c, it.label).FontSize(textXs).FontWeight(700).LineHeight(lhXs).TextColor(p.MutedForeground)
					if it.code != "" {
						provCode(c, p, it.code)
					}
					if it.link != "" {
						if provTextLink(c.Key("a"), p, it.link, false).Clicked() {
							openExternal(it.url)
						}
					}
				})
			}
		})
	})
}

func provInfoText(c *ui.Context, p *theme.Palette, s string) {
	ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap()
}

// provOAuthStub stands in for GithubCopilotSettings and
// ClaudeSubscriptionSettings: their device / PKCE flows run over the
// Electron preload, which the native app has no counterpart for. It shows
// the sign-in state and keeps the log out.
func (a *App) provOAuthStub(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, typ string) {
	ns := "settings.copilot."
	if typ == "claude-subscription" {
		ns = "settings.claudeSubscription."
	}
	id := prov.ID
	authed := prov.APIKey != ""
	ui.Column(c.Key("oauth")).Padding(sgStackY).Gap(sgIconX).Radius(swCardRadius).Border(1, p.Border).Children(func() {
		if authed {
			ui.Row(c).Gap(sgCardListGap).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, siProvCheckCircle2).Size(13, 13).TextColor(spEmerald600)
					sLabel(c, p, i18n.T(ns+"authenticated", "Authenticated"))
				})
				if sButton(c.Key("logout"), p, btnOutlineSm, i18n.T(ns+"logout", "Log out"), false).Clicked() {
					patch := map[string]any{"apiKey": ""}
					if typ == "copilot" {
						patch["copilotAccountId"] = nil
					}
					a.provPatch(st, id, patch, func(x *api.ProvConfig) { x.APIKey, x.CopilotAccountID = "", "" }, nil)
				}
			})
			return
		}
		sLabel(c, p, i18n.T(ns+"authTitle", "Sign in"))
		ui.Text(c, i18n.T(ns+"authDesc", "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap()
	})
}

// ---- type-specific fields ----

var (
	provCFAccount = regexp.MustCompile(`gateway\.ai\.cloudflare\.com/v1/([^/]+)`)
	provCFGateway = regexp.MustCompile(`gateway\.ai\.cloudflare\.com/v1/[^/]+/([^/]+)`)
)

func provMatch(re *regexp.Regexp, s string) string {
	if m := re.FindStringSubmatch(s); len(m) > 1 {
		return m[1]
	}
	return ""
}

// provTypeFields are the per-type fields after the API key.
func (a *App) provTypeFields(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, d *provDef) {
	id := prov.ID
	baseField := func(label, ph, hint string) {
		provField(c, p, "base-field", label, func() {
			a.provBaseURLInput(c, p, st, prov, ph)
			if hint != "" { // Magpie's has none: an empty line would stand under it
				provHintText(c, p, hint)
			}
		})
	}
	if d.id == "monk" {
		baseField(provT("settings.providersUi.baseUrl"), monkGatewayBaseURL, "")
	}
	if d.id == "magpie" {
		baseField(provT("settings.providersUi.baseUrl"), magpieGatewayBaseURL, "")
	}
	switch d.typ {
	case "copilot":
		baseField(provT("settings.providersUi.apiProxyEndpoint"), "https://api.githubcopilot.com", provT("settings.providersUi.copilotProxyHint"))
	case "openai", "anthropic", "google":
		ph, name := "https://api.openai.com/v1", "OpenAI"
		switch d.typ {
		case "anthropic":
			ph, name = "https://api.anthropic.com/v1", "Anthropic"
		case "google":
			ph, name = "https://generativelanguage.googleapis.com/v1beta", "Google Gemini"
		}
		baseField(provT("settings.providersUi.baseUrlOptional"), ph, provT("settings.providersUi.defaultEndpointHint", "name", name))
	case "azure":
		baseField(provT("settings.providersUi.apiHost"), "https://your-resource-name.openai.azure.com", provT("settings.providersUi.azureEndpointHint"))
		ui.Box(c.Key("resp")).Padding(sgIconX, 0).Children(func() {
			if provSwitchRow(c, p, provT("settings.providersUi.responseApi"), provT("settings.providersUi.azureResponseApiHint"), prov.IsResponseAPI, false) {
				v := !prov.IsResponseAPI
				a.provPatch(st, id, map[string]any{"isResponseAPI": v}, func(x *api.ProvConfig) { x.IsResponseAPI = v }, nil)
			}
		})
		if !prov.IsResponseAPI {
			provField(c, p, "apiver", provT("settings.providersUi.apiVersion"), func() {
				a.provDebounced(c, p, st, "apiver-"+id, prov.APIVersion, "2024-08-01-preview", false, func(v string) {
					var val any = v
					if v == "" {
						val = nil
					}
					a.provPatch(st, id, map[string]any{"apiVersion": val}, func(x *api.ProvConfig) { x.APIVersion = v }, nil)
				})
				provHintText(c, p, provT("settings.providersUi.azureApiVersionHint"))
			})
		}
	case "moonshot":
		provField(c, p, "region", i18n.T("providers.moonshot.region", "Region"), func() {
			cur := "china"
			if prov.BaseURL == "https://api.moonshot.ai/v1" {
				cur = "international"
			}
			opts := []selOpt{
				{"china", i18n.T("providers.moonshot.regionChina", "China (api.moonshot.cn)")},
				{"international", i18n.T("providers.moonshot.regionInternational", "International (api.moonshot.ai)")},
			}
			if v, ok := a.sw.sSelect(c, p, "prov-moonshot-"+id, cur, opts); ok && v != cur {
				u := "https://api.moonshot.cn/v1"
				if v == "international" {
					u = "https://api.moonshot.ai/v1"
				}
				a.provSetBaseURL(st, id, u)
			}
			provHintText(c, p, i18n.T("providers.moonshot.regionHint", "Select China for mainland China users, International for users outside China"))
		})
	case "zai-coding-plan":
		baseField(provT("settings.providersUi.baseUrl"), "https://api.z.ai/api/coding/paas/v4", provT("settings.providersUi.zaiEndpointHint"))
	case "kimi-coding-plan":
		baseField(provT("settings.providersUi.baseUrl"), "https://api.kimi.com/coding/v1", provT("settings.providersUi.kimiEndpointHint"))
	case "opencode-go":
		baseField(provT("settings.providersUi.baseUrl"), "https://opencode.ai/inference/go/v1", provT("settings.providersUi.opencodeEndpointHint"))
	case "cloudflare-ai-gateway":
		ui.Column(c.Key("cf")).Gap(sgCardListGap).Children(func() {
			base := prov.BaseURL
			provField(c, p, "acc", provT("settings.providersUi.accountId"), func() {
				a.provDebounced(c, p, st, "cf-acc-"+id, provMatch(provCFAccount, base), "your-account-id", false, func(v string) {
					gw := provMatch(provCFGateway, base)
					u := base
					if v != "" && gw != "" {
						u = "https://gateway.ai.cloudflare.com/v1/" + v + "/" + gw
					}
					a.provSetBaseURL(st, id, u)
				})
				provHintText(c, p, provT("settings.providersUi.findInDashboardHint"))
			})
			provField(c, p, "gw", provT("settings.providersUi.gatewayId"), func() {
				a.provDebounced(c, p, st, "cf-gw-"+id, provMatch(provCFGateway, base), "my-gateway", false, func(v string) {
					acc := provMatch(provCFAccount, base)
					u := base
					if acc != "" && v != "" {
						u = "https://gateway.ai.cloudflare.com/v1/" + acc + "/" + v
					}
					a.provSetBaseURL(st, id, u)
				})
			})
			provField(c, p, "url", provT("settings.providersUi.gatewayUrlAuto"), func() {
				a.provBaseURLInput(c, p, st, prov, "https://gateway.ai.cloudflare.com/v1/{account_id}/{gateway_id}")
				provHintText(c, p, provT("settings.providersUi.gatewayUrlHint"))
			})
		})
	}
}

// ---- ACP ----

type provACPAuth struct{ id, name, desc string }

// provACPAuthMethods is ACP_AUTH_METHODS (i18n keys).
var provACPAuthMethods = map[string][]provACPAuth{
	"gemini": {
		{"google-account", "settings.providersUi.acpAuth.googleAccount", "settings.providersUi.acpAuth.googleAccountDesc"},
		{"gemini-api-key", "settings.providersUi.acpAuth.geminiApiKey", "settings.providersUi.acpAuth.geminiApiKeyDesc"},
	},
	"codex-acp": {
		{"chatgpt", "settings.providersUi.acpAuth.chatgptLogin", "settings.providersUi.acpAuth.chatgptLoginDesc"},
		{"codex-api-key", "settings.providersUi.acpAuth.codexApiKey", "settings.providersUi.acpAuth.codexApiKeyDesc"},
		{"openai-api-key", "settings.providersUi.acpAuth.openaiApiKey", "settings.providersUi.acpAuth.openaiApiKeyDesc"},
	},
}

var (
	provAnthropicCompat = map[string]bool{
		"anthropic": true, "openrouter": true, "moonshot": true, "aihubmix": true, "openai": true, "deepseek": true, "azure": true,
		"volcengine": true, "zai-coding-plan": true, "kimi-coding-plan": true, "custom": true, "cloudflare-ai-gateway": true,
	}
	provOpenAICompat = map[string]bool{
		"openai": true, "openrouter": true, "aihubmix": true, "deepseek": true, "azure": true, "moonshot": true, "volcengine": true, "custom": true,
	}
)

// compatible is anthropicCompatibleProviders / openaiCompatibleProviders.
func (st *provState) compatible(types map[string]bool) []*api.ProvConfig {
	var out []*api.ProvConfig
	for i := range st.list {
		x := &st.list[i]
		if types[x.Type] && x.Enabled && x.APIKey != "" {
			out = append(out, x)
		}
	}
	return out
}

// provACPFields are an ACP provider's command, arguments, auth method,
// API provider, model mapping and MCP servers, then (models, for a custom
// ACP provider) the installation help.
func (a *App) provACPFields(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, d *provDef, models func()) {
	id := prov.ID
	if !st.mcpAsked && a.client != nil {
		st.mcpAsked = true
		client := a.client
		go func() {
			ms, err := client.ProvMCPServers(a.ctx)
			if err == nil {
				a.update(func() { st.mcp = ms })
			}
		}()
	}
	patch := func(m map[string]any, local func(*api.ProvConfig)) { a.provPatch(st, id, m, local, nil) }
	cmdPh, argsPh := provT("settings.providersUi.commandPlaceholder"), provT("settings.providersUi.argsPlaceholder")
	if d != nil {
		if d.acpCommand != "" {
			cmdPh = d.acpCommand
		}
		if len(d.acpArgs) > 0 {
			argsPh = strings.Join(d.acpArgs, " ")
		}
	}
	if d == nil {
		provField(c, p, "name", provT("settings.providersUi.providerName"), func() {
			a.provDebounced(c, p, st, "name-"+id, prov.Name, provT("settings.providersUi.providerNamePlaceholder"), false, func(v string) {
				patch(map[string]any{"name": v}, func(x *api.ProvConfig) { x.Name = v })
			})
		})
	}
	ui.Column(c.Key("cmd")).Children(func() {
		ui.Row(c).Gap(sgTight).AlignItems(ui.Center).Margin(0, 0, sgIconX, 0).Children(func() {
			ui.Icon(c, siProvTerminal).Size(13, 13).TextColor(p.Foreground)
			sLabel(c, p, provT("settings.providersUi.command"))
		})
		a.provDebounced(c, p, st, "cmd-"+id, prov.AcpCommand, cmdPh, false, func(v string) {
			var val any = v
			if v == "" {
				val = nil
			}
			patch(map[string]any{"acpCommand": val}, func(x *api.ProvConfig) { x.AcpCommand = v })
		})
		provHintText(c, p, provT("settings.providersUi.cliCommandHint")).Margin(sgTight, 0, 0, 0)
	})
	provField(c, p, "args", provT("settings.providersUi.argumentsLabel"), func() {
		a.provDebounced(c, p, st, "args-"+id, strings.Join(prov.AcpArgs, " "), argsPh, false, func(v string) {
			args := strings.Fields(v)
			if args == nil {
				args = []string{}
			}
			patch(map[string]any{"acpArgs": args}, func(x *api.ProvConfig) { x.AcpArgs = args })
		})
		provHintText(c, p, provT("settings.providersUi.argsHint")).Margin(sgTight, 0, 0, 0)
	})
	if methods := a2ACPAuthMethods(prov.AcpCommand, models != nil); len(methods) > 0 { // a2_settings.go
		provField(c, p, "auth", provT("settings.providersUi.authenticationMethod"), func() {
			cur := prov.AcpAuthMethodID
			if cur == "" {
				cur = "none"
			}
			opts := []selOpt{{"none", provT("settings.providersUi.noneSkipAuth")}}
			desc := provT("settings.providersUi.selectAuthMethodHint")
			for _, m := range methods {
				opts = append(opts, selOpt{m.id, provT(m.name)})
				if m.id == prov.AcpAuthMethodID {
					desc = provT(m.desc)
				}
			}
			if v, ok := a.provFitSelect(c, p, "prov-acp-auth-"+id, cur, opts); ok && v != cur {
				var val any = v
				if v == "none" {
					val, v = nil, ""
				}
				patch(map[string]any{"acpAuthMethodId": val}, func(x *api.ProvConfig) { x.AcpAuthMethodID = v })
			}
			provHintText(c, p, desc).Margin(sgTight, 0, 0, 0)
		})
	}
	switch prov.AcpCommand {
	case "agy":
		ui.Text(c.Key("agy"), provT("settings.providersUi.runAgyAcpLoginHint")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap()
	case "commandcode":
		// Its own key, passed as COMMAND_CODE_API_KEY in place of `cmd login` (Discord: ndemonctur).
		a.provAPIKeyField(c, p, st, prov, "")
		ui.Text(c.Key("commandcode"), provT("settings.providersUi.runCommandCodeLoginHint")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap()
	case "dsh":
		// A DeepSeek key, passed as DEEPSEEK_API_KEY; else dsh's own sign-in (Discord: ivan_lu).
		a.provAPIKeyField(c, p, st, prov, "")
		ui.Text(c.Key("dsh"), provT("settings.providersUi.runDshLoginHint")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap()
	case "cursor-agent":
		a.provAPIKeyField(c, p, st, prov, "")
		ui.Text(c.Key("cursor"), provT("settings.providersUi.runCursorLoginHint")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap()
	case "agy-acp":
		// The community adapter drives agy's TUI — what Google's FAQ warns about.
		ui.Column(c.Key("agy")).Gap(sgTextY).Children(func() {
			ui.Text(c, provT("settings.providersUi.runAgyLoginHint")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap()
			provNote(c, p, provT("settings.providersUi.agyTermsCaveat")).Margin(0)
		})
	}
	apiProvider := func(types map[string]bool, noneKey, linkedKey, unlinkedKey, emptyKey string) []*api.ProvConfig {
		list := st.compatible(types)
		provField(c, p, "apiprov", provT("settings.providersUi.apiProvider"), func() {
			cur := prov.AcpAPIProviderID
			if cur == "" {
				cur = "none"
			}
			opts := []selOpt{{"none", provT(noneKey)}}
			for _, x := range list {
				opts = append(opts, selOpt{x.ID, x.Name + " (" + x.Type + ")"})
			}
			if v, ok := a.provFitSelect(c, p, "prov-acp-api-"+id, cur, opts); ok && v != cur {
				var val any = v
				if v == "none" {
					val, v = nil, ""
				}
				patch(map[string]any{"acpApiProviderId": val, "acpModelMapping": nil, "models": []string{}}, func(x *api.ProvConfig) {
					x.AcpAPIProviderID, x.AcpModelMapping, x.Models = v, nil, []string{}
				})
			}
			hint := provT(unlinkedKey)
			if prov.AcpAPIProviderID != "" {
				hint = provT(linkedKey)
			}
			provHintText(c, p, hint).Margin(sgTight, 0, 0, 0)
			if len(list) == 0 {
				provNote(c, p, provT(emptyKey))
			}
		})
		return list
	}
	if prov.AcpCommand == "claude-code-acp" {
		list := apiProvider(provAnthropicCompat, "settings.providersUi.noneUseAnthropicDirectly", "settings.providersUi.usesProviderKeyClaudeCode",
			"settings.providersUi.runClaudeLoginHint", "settings.providersUi.noCompatibleProvidersAnthropic")
		var linked *api.ProvConfig
		for _, x := range list {
			if x.ID == prov.AcpAPIProviderID {
				linked = x
			}
		}
		if linked != nil && linked.Type != "anthropic" {
			a.provModelMapping(c, p, st, prov, linked)
		}
	}
	if prov.AcpCommand == "codex-acp" {
		apiProvider(provOpenAICompat, "settings.providersUi.noneUseBuiltinAuth", "settings.providersUi.usesProviderKeyCodex",
			"settings.providersUi.usesBuiltinCodexAuth", "settings.providersUi.noCompatibleProvidersOpenai")
	}
	a.provAcpEnvSection(c, p, st, prov) // settings_providers_acpenv.go
	if len(st.mcp) > 0 {
		provPickField(c, p, "mcp", provT("settings.providersUi.mcpServers"), func() {
			ui.Scroll(c.Key("mcp-list")).MaxHeight(130).Radius(swCardRadius).Border(1, p.Border).Children(func() {
				ui.Column(c).Padding(sgListItemPad).Gap(sgIconX).Children(func() {
					for _, s := range st.mcp {
						on := false
						for _, x := range prov.AcpMcpServerIDs {
							if x == s.ID {
								on = true
							}
						}
						sid := s.ID
						ui.Row(c.Key(sid)).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
							if sCheckbox(c.Key("cb"), p, s.Name, on, false) {
								var ids []string
								for _, x := range prov.AcpMcpServerIDs {
									if x != sid {
										ids = append(ids, x)
									}
								}
								if !on {
									ids = append(ids, sid)
								}
								if ids == nil {
									ids = []string{}
								}
								patch(map[string]any{"acpMcpServerIds": ids}, func(x *api.ProvConfig) { x.AcpMcpServerIDs = ids })
							}
							ui.Box(c).Grow(1)
							if !s.Enabled {
								provBadge(c, p, provT("settings.providersUi.disabledBadge"), false)
							}
						})
					}
				})
			})
			provHintText(c, p, provT("settings.providersUi.selectMcpServersHint")).Margin(sgTight, 0, 0, 0)
		})
	}
	if models != nil {
		models()
	}
	provInfoBox(c, p, "acp-install", provT("settings.providersUi.installation"), func() {
		ui.Row(c).Gap(sgTextY).AlignItems(ui.Center).Wrap().Children(func() {
			provInfoText(c, p, provT("settings.providersUi.installNoSetupBefore"))
			provCode(c, p, "npx")
			provInfoText(c, p, provT("settings.providersUi.installNoSetupAfter"))
		})
	}, []provInfoItem{
		{label: "Claude Code:", code: "npm i -g acp-extension-claude"},
		{label: "Gemini CLI:", code: "npm i -g @google/gemini-cli"},
		{label: "Antigravity CLI:", code: "curl -fsSL https://antigravity.google/cli/install.sh | bash"},
		{label: "Codex CLI:", code: "npm i -g @agentclientprotocol/codex-acp"},
	})
}

// provModelMapping is the Claude Code ACP model mapping grid for a
// third-party Anthropic-compatible provider.
func (a *App) provModelMapping(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, linked *api.ProvConfig) {
	id := prov.ID
	fields := [][3]string{
		{"defaultModel", "settings.providersUi.defaultModelLabel", "settings.providersUi.selectDefaultModel"},
		{"opusModel", "settings.providersUi.opusModel", "settings.providersUi.selectOpusModel"},
		{"sonnetModel", "settings.providersUi.sonnetModel", "settings.providersUi.selectSonnetModel"},
		{"haikuModel", "settings.providersUi.haikuModel", "settings.providersUi.selectHaikuModel"},
		{"subagentModel", "settings.providersUi.subagentModel", "settings.providersUi.selectSubagentModel"},
	}
	ui.Column(c.Key("mapping")).Padding(sgListItemPad).Gap(sgCardListGap).Radius(swCardRadius).Border(1, p.Border).Background(p.Muted.Alpha(0.3)).Children(func() {
		sLabel(c, p, provT("settings.providersUi.modelMapping"))
		ui.Text(c, provT("settings.providersUi.mapClaudeTiers", "name", linked.Name)).Margin(-sgTextY, 0, 0, 0).
			FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap()
		ui.Grid(c.Key("grid")).Columns(2).Gap(sgCardListGap).Children(func() {
			for i, f := range fields {
				cell := ui.Column(c.Key(f[0]))
				if i == 4 {
					cell.ColumnSpan(2)
				}
				field := f[0]
				cell.MinWidth(0).Children(func() {
					ui.Text(c, provT(f[1])).Margin(0, 0, sgTextY, 0).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					cur := prov.AcpModelMapping[field]
					if v, ok := a.provModelCombobox(c, p, st, "map-"+id+"-"+field, linked.AvailableModels, cur, provT(f[2])); ok {
						m := map[string]string{}
						for k, x := range prov.AcpModelMapping {
							if x != "" {
								m[k] = x
							}
						}
						if v == "" {
							delete(m, field)
						} else {
							m[field] = v
						}
						var val any = m
						if len(m) == 0 {
							val, m = nil, nil
						}
						a.provPatch(st, id, map[string]any{"acpModelMapping": val}, func(x *api.ProvConfig) { x.AcpModelMapping = m }, nil)
					}
				})
			}
		})
	})
}

// ---- custom providers ----

// provCustomCard is a custom (OpenAI-compatible / Anthropic) provider.
func (a *App) provCustomCard(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig) {
	id := prov.ID
	header := func() {
		ui.Row(c.Key("hdr")).Wrap().AlignItems(ui.Start).Justify(ui.SpaceBetween).Gap(sgStackY).Children(func() {
			ui.Column(c).Grow(1).Shrink(1).Basis(sgHeadMinW).MinWidth(0).Children(func() {
				ui.Row(c).Wrap().Gap(sgIconX).AlignItems(ui.Center).Children(func() {
					provTitle(c, p, prov.Name)
					provListBadge(c, p, strings.ToUpper(provT("settings.providersUi.custom")))
					provStatusBadge(c, p, prov.Enabled)
				})
				t := ui.Text(c, prov.BaseURL).Margin(sgTextY, 0, 0, 0).FontSize(textSm).LineHeight(lhSm).TextColor(spGray600).MaxLines(1).Ellipsis("…")
				if prov.BaseURL != "" {
					t.Tooltip(prov.BaseURL)
				}
				provTestLine(c, p, st, id)
			})
			ui.Row(c).Shrink(0).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
				if provDeleteBtn(c, p) {
					st.confirmDelete, st.confirmOpen = id, true
				}
				a.provTestButton(c, p, st, prov, prov.APIKey == "" || prov.BaseURL == "" || st.testing[id])
				a.provEnableSwitch(c, p, st, prov)
			})
		})
	}
	provCardFrame(c, p, header, func() {
		patch := func(m map[string]any, local func(*api.ProvConfig)) { a.provPatch(st, id, m, local, nil) }
		a.provProxySection(c, p, st, id, prov.Name, prov.Type, prov.Models, "")
		provField(c, p, "name", provT("settings.providersUi.providerName"), func() {
			a.provDebounced(c, p, st, "name-"+id, prov.Name, provT("settings.providersUi.providerNamePlaceholder"), false, func(v string) {
				patch(map[string]any{"name": v}, func(x *api.ProvConfig) { x.Name = v })
			})
		})
		if prov.Type == "custom" {
			provPickField(c, p, "icon", provT("settings.providersUi.icon"), func() {
				if v, ok := a.provIconPicker(c, p, st, "icon-"+id, prov.Icon, false); ok {
					a.provSetIcon(st, id, v)
				}
			})
		}
		provField(c, p, "base", provT("settings.providersUi.baseUrl"), func() {
			a.provBaseURLInput(c, p, st, prov, "https://api.example.com/v1")
			provVersionHint(c, p, prov.BaseURL)
		})
		a.provAPIKeyField(c, p, st, prov, "")
		a.gwQuotaBox(c, p, st, prov)
		format := prov.APIFormat
		if format == "" {
			format = "openai-chat"
			if prov.IsResponseAPI {
				format = "openai-responses"
			}
		}
		provField(c, p, "format", provT("settings.providersUi.apiFormat"), func() {
			if v, ok := a.provFitSelect(c, p, "prov-format-"+id, format, provAPIFormats); ok && v != format {
				patch(map[string]any{"apiFormat": v}, func(x *api.ProvConfig) { x.APIFormat = v })
			}
			provHintText(c, p, provT("settings.providersUi.apiFormatHint")).Margin(sgTight, 0, 0, 0)
		})
		if format == "openai-chat" {
			if provSwitchRow(c.Key("maxtok"), p, provT("settings.providersUi.useMaxCompletionTokens"), provT("settings.providersUi.maxCompletionTokensHint"), prov.UseMaxCompletionTokens, false) {
				v := !prov.UseMaxCompletionTokens
				patch(map[string]any{"useMaxCompletionTokens": v}, func(x *api.ProvConfig) { x.UseMaxCompletionTokens = v })
			}
		}
		async := prov.ImageGenerationMode == "async"
		if provSwitchRow(c.Key("async"), p, provT("settings.providersUi.asyncImageGeneration"), provT("settings.providersUi.asyncImageGenerationHint"), async, true) {
			mode := "async"
			if async {
				mode = "sync"
			}
			patch(map[string]any{"imageGenerationMode": mode}, func(x *api.ProvConfig) { x.ImageGenerationMode = mode })
		}
		ui.Column(c.Key("headers")).Margin(sgStackY, 0, sgStackY, 0).Children(func() {
			provLabel(c, p, provT("settings.providersUi.customHeadersJson"))
			a.provDebouncedArea(c, p, st, "headers-"+id, prov.CustomHeaders, "{\n  \"User-Agent\": \"claude-code/0.1.0\"\n}", func(v string) {
				var val any = v
				if v == "" {
					val = nil
				}
				patch(map[string]any{"customHeaders": val}, func(x *api.ProvConfig) { x.CustomHeaders = v })
			})
			provHintText(c, p, provT("settings.providersUi.customHeadersHint")).Margin(sgTight, 0, 0, 0)
		})
		a.provKeyRoutesSection(c, p, st, prov) // settings_providers_keyroutes.go
		a.provModelsSection(c, p, st, prov, provModelsCfg{
			title: provT("settings.providersUi.models"), fetch: true, search: true, headerMb: sgFieldY,
			manual: true, manualPh: provT("settings.providersUi.modelIdPlaceholder"), manualHint: provT("settings.providersUi.addModelsManuallyHint"),
			searchPh: provT("settings.providersUi.searchModelsPlaceholder"), loading: provT("settings.providersUi.fetchingModels"), big: true,
			showing: "settings.providersUi.showingModelsEnabledShownFirst",
		})
	})
}

// provSetIcon is handleProviderIconChange.
func (a *App) provSetIcon(st *provState, id, v string) {
	var val any = v
	if v == "" {
		val = nil
	}
	a.provPatch(st, id, map[string]any{"icon": val}, func(x *api.ProvConfig) { x.Icon = v }, nil)
}

// provCustomACPCard is a user-added ACP agent.
func (a *App) provCustomACPCard(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig) {
	id := prov.ID
	header := func() {
		ui.Row(c.Key("hdr")).Wrap().AlignItems(ui.Start).Justify(ui.SpaceBetween).Gap(sgStackY).Children(func() {
			ui.Column(c).Grow(1).Shrink(1).Basis(sgHeadMinW).MinWidth(0).Children(func() {
				ui.Row(c).Wrap().Gap(sgIconX).AlignItems(ui.Center).Children(func() {
					provTitle(c, p, prov.Name)
					provListBadge(c, p, "ACP")
					provStatusBadge(c, p, prov.Enabled)
				})
				ui.Text(c, prov.AcpCommand+" "+strings.Join(prov.AcpArgs, " ")).Margin(sgTextY, 0, 0, 0).FontSize(textSm).LineHeight(lhSm).TextColor(spGray600).Wrap()
				provTestLine(c, p, st, id)
			})
			ui.Row(c).Shrink(0).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
				if provDeleteBtn(c, p) {
					st.confirmDelete, st.confirmOpen = id, true
				}
				a.provTestButton(c, p, st, prov, prov.AcpCommand == "" || st.testing[id])
				a.provEnableSwitch(c, p, st, prov)
			})
		})
	}
	provCardFrame(c, p, header, func() {
		a.provACPFields(c, p, st, prov, nil, func() {
			a.agyQuotaBox(c, p, st, prov)
			a.ccQuotaBox(c, p, st, prov)
			a.provModelsSection(c, p, st, prov, provModelsCfg{
				title: provT("settings.providersUi.models"), fetch: true, headerMb: sgFieldY,
				manual: true, manualPh: provT("settings.providersUi.modelIdAcpPlaceholder"), manualHint: provT("settings.providersUi.manualAddHint"),
				loading: provT("settings.providersUi.loadingModels"), showing: "settings.providersUi.showingModelsEnabledFirst",
			})
		})
	})
}
