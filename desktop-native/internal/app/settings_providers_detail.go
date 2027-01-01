package app

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// provDetail is the chosen provider, beside the list.
func (a *App) provDetail(c *ui.Context, p *theme.Palette, st *provState) {
	key := c.Key("card-" + st.active)
	if d := provPredefByID(st.active); d != nil {
		a.provPredefCard(key, p, st, d)
		return
	}
	prov := st.byID(st.active)
	if prov == nil {
		return
	}
	switch prov.Type {
	case "plugin":
		a.provPluginCard(key, p, st, prov)
	case "acp":
		a.provCustomACPCard(key, p, st, prov)
	default:
		a.provCustomCard(key, p, st, prov)
	}
}

// ---- built-in providers ----

// provPredefCard is a built-in provider.
func (a *App) provPredefCard(c *ui.Context, p *theme.Palette, st *provState, d *provDef) {
	prov := st.forPredef(d)
	icon, base := "", ""
	if prov != nil {
		icon, base = prov.Icon, prov.BaseURL
	}
	desc := provT(d.descKey)
	if d.id == "monk" && (desc == "" || desc == d.descKey) {
		desc = monkProviderDesc()
	}
	h := provHeading{name: strings.TrimSuffix(d.name, " (ACP)"), desc: desc, ptype: d.typ, icon: provIconFor(d.id, icon, base)}
	if d.id == "magpie" {
		// the gateway is Magpie's: someone without it gets it from here
		h.link, h.linkText = magpieDownloadURL, provT("settings.providersUi.getMagpie")
	}
	if prov == nil {
		h.acts = func() {
			if sButton(c.Key("enable"), p, btnPrimary, provT("settings.providersUi.enableProvider"), false).Clicked() {
				a.provCreatePredefined(st, d)
			}
		}
		a.provFrame(c, p, st, h, nil)
		return
	}
	h.test = prov.ID
	h.acts = func() {
		off := prov.APIKey == ""
		switch prov.Type {
		case "acp":
			off = prov.AcpCommand == ""
		case "ollama":
			off = false
		}
		a.provTestButton(c, p, st, prov, off || st.testing[prov.ID])
		a.provEnableSwitch(c, p, st, prov)
	}
	a.provFrame(c, p, st, h, func() {
		switch d.typ {
		case "copilot", "claude-subscription":
			a.brOaProviderAuth(c, p, st, prov, d.typ) // br_oa_providers.go
		case "acp":
			a.provACPConnection(c, p, st, prov, d)
		default:
			sGroup(c.Key("connection"), p, provT("settings.providersUi.connection"), func() {
				if d.typ == "ollama" {
					a.provBaseURLRow(c, p, st, prov, provT("settings.providersUi.baseUrl"), "", "http://localhost:11434/v1")
					return
				}
				a.provAPIKeyRow(c, p, st, prov, d.id, "")
				a.provTypeRows(c, p, st, prov, d)
			})
			a.monkStatusBox(c, p, prov)
			if d.typ == "ollama" && len(prov.Models) == 0 && len(st.avail[prov.ID]) == 0 {
				provOllamaStart(c, p)
			}
		}
		var more []func()
		if label, desc, ph := provBaseOverride(d.typ); ph != "" {
			more = append(more, func() { a.provBaseURLRow(c, p, st, prov, label, desc, ph) })
		}
		if d.typ == "acp" {
			more = append(more, a.provACPMore(c, p, st, prov, d)...)
		} else if d.typ != "copilot" && d.typ != "claude-subscription" && d.typ != "ollama" && prov.APIKey != "" {
			more = append(more, func() { a.provKeyRoutesRow(c, p, st, prov) }) // settings_providers_keyroutes.go
		}
		more = append(more, a.provProxyRows(c, p, st, prov.ID, d.typ, prov.Models, "")...)
		a.provQuotas(c, p, st, prov)
		provMore(c, p, prov.ID, more)
		if prov.APIKey == "" {
			return
		}
		cfg := provModelsCfg{title: provT("settings.providersUi.models"), fetch: true, search: provT("settings.providersUi.searchModelsPlaceholder")}
		switch d.typ {
		case "azure":
			cfg = provModelsCfg{title: provT("settings.providersUi.deployments"), manual: provT("settings.providersUi.deploymentNamePlaceholder"),
				search: provT("settings.providersUi.searchDeploymentsPlaceholder"), empty: provT("settings.providersUi.azureAddDeploymentsHint")}
		case "acp":
			cfg.manual = provT("settings.providersUi.modelIdAcpPlaceholder")
		}
		a.provModelsSection(c, p, st, prov, cfg)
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
				a.showError(d6ErrText(err))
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

// provOAuthStub is the sign-in of a server without the sign-in routes: its
// state, and the way out.
func (a *App) provOAuthStub(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, typ string) {
	ns := "settings.copilot."
	if typ == "claude-subscription" {
		ns = "settings.claudeSubscription."
	}
	id := prov.ID
	if prov.APIKey == "" {
		provRow(c, p, "oauth", sRowSpec{title: i18n.T(ns+"authTitle", "Sign in"), desc: i18n.T(ns+"authDesc", "")})
		return
	}
	provRow(c, p, "oauth", sRowSpec{title: i18n.T(ns+"authenticated", "Authenticated"), control: func() {
		if sButton(c.Key("logout"), p, btnOutlineSm, i18n.T(ns+"logout", "Log out"), false).Clicked() {
			patch := map[string]any{"apiKey": ""}
			if typ == "copilot" {
				patch["copilotAccountId"] = nil
			}
			a.provPatch(st, id, patch, func(x *api.ProvConfig) { x.APIKey, x.CopilotAccountID = "", "" }, nil)
		}
	}})
}

// ---- type-specific fields ----

var (
	provCFAccount = lazyre.New(`gateway\.ai\.cloudflare\.com/v1/([^/]+)`)
	provCFGateway = lazyre.New(`gateway\.ai\.cloudflare\.com/v1/[^/]+/([^/]+)`)
)

func provMatch(re *lazyre.Regexp, s string) string {
	if m := re.FindStringSubmatch(s); len(m) > 1 {
		return m[1]
	}
	return ""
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

// provModelMapping says which of another provider's models stand in for
// Claude Code's own.
func (a *App) provModelMapping(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, linked *api.ProvConfig) {
	id := prov.ID
	fields := [][3]string{
		{"defaultModel", "settings.providersUi.defaultModelLabel", "settings.providersUi.selectDefaultModel"},
		{"opusModel", "settings.providersUi.opusModel", "settings.providersUi.selectOpusModel"},
		{"sonnetModel", "settings.providersUi.sonnetModel", "settings.providersUi.selectSonnetModel"},
		{"haikuModel", "settings.providersUi.haikuModel", "settings.providersUi.selectHaikuModel"},
		{"subagentModel", "settings.providersUi.subagentModel", "settings.providersUi.selectSubagentModel"},
	}
	sGroup(c.Key("mapping"), p, provT("settings.providersUi.modelMapping"), func() {
		for _, f := range fields {
			field := f[0]
			provFieldRow(c, p, "map-"+field, sRowSpec{title: provT(f[1])}, func() {
				cur := prov.AcpModelMapping[field]
				v, ok := a.provModelCombobox(c, p, st, "map-"+id+"-"+field, linked.AvailableModels, cur, provT(f[2]))
				if !ok {
					return
				}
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
			})
		}
	})
}

// ---- custom providers ----

// provCustomCard is a provider the user added: any endpoint that speaks one
// of the usual formats.
func (a *App) provCustomCard(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig) {
	id := prov.ID
	h := provHeading{name: prov.Name, ptype: "custom", icon: provIconFor(id, prov.Icon, prov.BaseURL), test: id, acts: func() {
		a.provOwnActs(c, p, st, prov, prov.APIKey == "" || prov.BaseURL == "")
	}}
	a.provFrame(c, p, st, h, func() {
		patch := func(m map[string]any, local func(*api.ProvConfig)) { a.provPatch(st, id, m, local, nil) }
		format := prov.APIFormat
		if format == "" {
			format = "openai-chat"
			if prov.IsResponseAPI {
				format = "openai-responses"
			}
		}
		sGroup(c.Key("connection"), p, provT("settings.providersUi.connection"), func() {
			a.provNameRow(c, p, st, prov)
			if prov.Type == "custom" {
				provRow(c, p, "icon", sRowSpec{title: provT("settings.providersUi.icon"), control: func() {
					if v, ok := a.provIconPicker(c, p, st, "icon-"+id, prov.Icon, false); ok {
						a.provSetIcon(st, id, v)
					}
				}})
			}
			a.provBaseURLRow(c, p, st, prov, provT("settings.providersUi.baseUrl"), provVersionHint(prov.BaseURL), "https://api.example.com/v1")
			a.provAPIKeyRow(c, p, st, prov, "", "")
			provRow(c, p, "format", sRowSpec{title: provT("settings.providersUi.apiFormat"), control: func() {
				if v, ok := a.sw.rowSelect(c, p, "prov-format-"+id, format, provAPIFormats); ok && v != format {
					patch(map[string]any{"apiFormat": v}, func(x *api.ProvConfig) { x.APIFormat = v })
				}
			}})
		})
		var more []func()
		if format == "openai-chat" {
			more = append(more, func() {
				label := provT("settings.providersUi.useMaxCompletionTokens")
				provRow(c, p, "maxtok", sRowSpec{title: label, desc: provT("settings.providersUi.maxCompletionTokensHint"), control: func() {
					if sSwitch(c.Key("sw"), p, label, prov.UseMaxCompletionTokens) {
						v := !prov.UseMaxCompletionTokens
						patch(map[string]any{"useMaxCompletionTokens": v}, func(x *api.ProvConfig) { x.UseMaxCompletionTokens = v })
					}
				}})
			})
		}
		more = append(more, func() {
			async, label := prov.ImageGenerationMode == "async", provT("settings.providersUi.asyncImageGeneration")
			provRow(c, p, "async", sRowSpec{title: label, desc: provT("settings.providersUi.asyncImageGenerationHint"), control: func() {
				if sSwitch(c.Key("sw"), p, label, async) {
					mode := "async"
					if async {
						mode = "sync"
					}
					patch(map[string]any{"imageGenerationMode": mode}, func(x *api.ProvConfig) { x.ImageGenerationMode = mode })
				}
			}})
		}, func() {
			provRow(c, p, "headers", sRowSpec{title: provT("settings.providersUi.customHeadersJson"), below: func() {
				a.provDebouncedArea(c, p, st, "headers-"+id, prov.CustomHeaders, "{\n  \"User-Agent\": \"claude-code/0.1.0\"\n}", func(v string) {
					var val any = v
					if v == "" {
						val = nil
					}
					patch(map[string]any{"customHeaders": val}, func(x *api.ProvConfig) { x.CustomHeaders = v })
				})
			}})
		}, func() {
			a.provKeyRoutesRow(c, p, st, prov) // settings_providers_keyroutes.go
		})
		more = append(more, a.provProxyRows(c, p, st, id, prov.Type, prov.Models, "")...)
		a.provQuotas(c, p, st, prov)
		provMore(c, p, id, more)
		a.provModelsSection(c, p, st, prov, provModelsCfg{
			title: provT("settings.providersUi.models"), fetch: true,
			manual: provT("settings.providersUi.modelIdPlaceholder"), search: provT("settings.providersUi.searchModelsPlaceholder"),
			empty: provT("settings.providersUi.addModelsManuallyHint"),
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

// provCustomACPCard is an agent the user added.
func (a *App) provCustomACPCard(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig) {
	h := provHeading{name: prov.Name, ptype: "acp", icon: provIconFor(prov.ID, prov.Icon, prov.BaseURL), test: prov.ID, acts: func() {
		a.provOwnActs(c, p, st, prov, prov.AcpCommand == "")
	}}
	a.provFrame(c, p, st, h, func() {
		a.provACPConnection(c, p, st, prov, nil)
		a.provQuotas(c, p, st, prov)
		provMore(c, p, prov.ID, a.provACPMore(c, p, st, prov, nil))
		a.provModelsSection(c, p, st, prov, provModelsCfg{
			title: provT("settings.providersUi.models"), fetch: true, manual: provT("settings.providersUi.modelIdAcpPlaceholder"),
			empty: provT("settings.providersUi.manualAddHint"),
		})
	})
}

// provAPIKeyRow is the API key with its eye, and the way to get one.
func (a *App) provAPIKeyRow(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, linkID, desc string) {
	id := prov.ID
	spec := sRowSpec{title: provT("settings.providersUi.apiKey"), desc: desc}
	if link, ok := provAPIKeyLinks[linkID]; ok {
		spec.link, spec.linkText = link[0], provT("settings.providersUi.getKey")
		if linkID == "aihubmix" {
			spec.desc = provT("providers.aihubmix.affiliateNoteBefore") + provT("providers.aihubmix.affiliateLinkText") + provT("providers.aihubmix.affiliateNoteAfter")
		}
	}
	provFieldRow(c, p, "apikey", spec, func() {
		show := st.showKey[id]
		a.provDebounced(c, p, st, "key-"+id, prov.APIKey, provT("settings.providersUi.enterApiKeyPlaceholder"), !show, func(v string) {
			a.provPatch(st, id, map[string]any{"apiKey": v}, func(x *api.ProvConfig) { x.APIKey = v }, nil)
		}).Grow(1).MinWidth(0)
		ux23Reveal(c.Key("eye"), p, &show, swControlH)
		st.showKey[id] = show
	})
}

// provTypeRows are the rows a kind of provider needs after its key.
func (a *App) provTypeRows(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, d *provDef) {
	id := prov.ID
	if d.id == "monk" {
		a.provBaseURLRow(c, p, st, prov, provT("settings.providersUi.baseUrl"), "", monkGatewayBaseURL)
	}
	if d.id == "magpie" {
		a.provBaseURLRow(c, p, st, prov, provT("settings.providersUi.baseUrl"), "", magpieGatewayBaseURL)
	}
	switch d.typ {
	case "azure":
		a.provBaseURLRow(c, p, st, prov, provT("settings.providersUi.apiHost"), "", "https://your-resource-name.openai.azure.com")
		provRow(c, p, "resp", sRowSpec{title: provT("settings.providersUi.responseApi"), desc: provT("settings.providersUi.azureResponseApiHint"), control: func() {
			if sSwitch(c.Key("sw"), p, provT("settings.providersUi.responseApi"), prov.IsResponseAPI) {
				v := !prov.IsResponseAPI
				a.provPatch(st, id, map[string]any{"isResponseAPI": v}, func(x *api.ProvConfig) { x.IsResponseAPI = v }, nil)
			}
		}})
		if !prov.IsResponseAPI {
			provFieldRow(c, p, "apiver", sRowSpec{title: provT("settings.providersUi.apiVersion")}, func() {
				a.provDebounced(c, p, st, "apiver-"+id, prov.APIVersion, "2024-08-01-preview", false, func(v string) {
					var val any = v
					if v == "" {
						val = nil
					}
					a.provPatch(st, id, map[string]any{"apiVersion": val}, func(x *api.ProvConfig) { x.APIVersion = v }, nil)
				}).Grow(1).MinWidth(0)
			})
		}
	case "moonshot":
		provRow(c, p, "region", sRowSpec{title: i18n.T("providers.moonshot.region", "Region"), control: func() {
			cur := "china"
			if prov.BaseURL == "https://api.moonshot.ai/v1" {
				cur = "international"
			}
			opts := []selOpt{
				{"china", i18n.T("providers.moonshot.regionChina", "China (api.moonshot.cn)")},
				{"international", i18n.T("providers.moonshot.regionInternational", "International (api.moonshot.ai)")},
			}
			if v, ok := a.sw.rowSelect(c, p, "prov-moonshot-"+id, cur, opts); ok && v != cur {
				u := "https://api.moonshot.cn/v1"
				if v == "international" {
					u = "https://api.moonshot.ai/v1"
				}
				a.provSetBaseURL(st, id, u)
			}
		}})
	case "cloudflare-ai-gateway":
		base := prov.BaseURL
		provFieldRow(c, p, "cf-acc", sRowSpec{title: provT("settings.providersUi.accountId"), desc: provT("settings.providersUi.findInDashboardHint")}, func() {
			a.provDebounced(c, p, st, "cf-acc-"+id, provMatch(provCFAccount, base), "your-account-id", false, func(v string) {
				gw := provMatch(provCFGateway, base)
				u := base
				if v != "" && gw != "" {
					u = "https://gateway.ai.cloudflare.com/v1/" + v + "/" + gw
				}
				a.provSetBaseURL(st, id, u)
			}).Grow(1).MinWidth(0)
		})
		provFieldRow(c, p, "cf-gw", sRowSpec{title: provT("settings.providersUi.gatewayId")}, func() {
			a.provDebounced(c, p, st, "cf-gw-"+id, provMatch(provCFGateway, base), "my-gateway", false, func(v string) {
				acc := provMatch(provCFAccount, base)
				u := base
				if acc != "" && v != "" {
					u = "https://gateway.ai.cloudflare.com/v1/" + acc + "/" + v
				}
				a.provSetBaseURL(st, id, u)
			}).Grow(1).MinWidth(0)
		})
		a.provBaseURLRow(c, p, st, prov, provT("settings.providersUi.gatewayUrlAuto"), provT("settings.providersUi.gatewayUrlHint"), "https://gateway.ai.cloudflare.com/v1/{account_id}/{gateway_id}")
	}
}

// provBaseOverride is the endpoint of a provider that has one of its own:
// the row's title and description, and that endpoint. "" for the others.
func provBaseOverride(typ string) (label, desc, ph string) {
	label = provT("settings.providersUi.baseUrl")
	switch typ {
	case "copilot":
		return provT("settings.providersUi.apiProxyEndpoint"), provT("settings.providersUi.copilotProxyHint"), "https://api.githubcopilot.com"
	case "openai":
		ph = "https://api.openai.com/v1"
	case "anthropic":
		ph = "https://api.anthropic.com/v1"
	case "google":
		ph = "https://generativelanguage.googleapis.com/v1beta"
	case "zai-coding-plan":
		ph = "https://api.z.ai/api/coding/paas/v4"
	case "kimi-coding-plan":
		ph = "https://api.kimi.com/coding/v1"
	case "opencode-go":
		ph = "https://opencode.ai/inference/go/v1"
	}
	return label, "", ph
}

// provBaseURLRow is the endpoint requests go to; left empty it is ph.
func (a *App) provBaseURLRow(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, label, desc, ph string) {
	provFieldRow(c, p, "base", sRowSpec{title: label, desc: desc}, func() {
		a.provBaseURLInput(c, p, st, prov, ph).Grow(1).MinWidth(0)
	})
}

// provOllamaStart is how to get going, while Ollama has no models yet.
func provOllamaStart(c *ui.Context, p *theme.Palette) {
	sGroup(c.Key("start"), p, provT("settings.providersUi.gettingStarted"), func() {
		provRow(c, p, "install", sRowSpec{title: provT("settings.providersUi.installLabel"), control: func() {
			if sLink(c, p, "ollama.com/download").Clicked() {
				openExternal("https://ollama.com/download")
			}
		}})
		provRow(c, p, "serve", sRowSpec{title: provT("settings.providersUi.runLabel"), control: func() { provCode(c, p, "ollama serve") }})
		provRow(c, p, "pull", sRowSpec{title: provT("settings.providersUi.pullModelLabel"), control: func() { provCode(c, p, "ollama pull llama3.2") }})
	})
}

// provACPSelf is an agent's name (the user's own only), command and arguments.
func (a *App) provACPSelf(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, d *provDef) {
	id := prov.ID
	patch := func(m map[string]any, local func(*api.ProvConfig)) { a.provPatch(st, id, m, local, nil) }
	cmdPh, argsPh := provT("settings.providersUi.commandPlaceholder"), provT("settings.providersUi.argsPlaceholder")
	if d != nil {
		if d.acpCommand != "" {
			cmdPh = d.acpCommand
		}
		if len(d.acpArgs) > 0 {
			argsPh = strings.Join(d.acpArgs, " ")
		}
	} else {
		a.provNameRow(c, p, st, prov)
	}
	provFieldRow(c, p, "cmd", sRowSpec{title: provT("settings.providersUi.command")}, func() {
		a.provDebounced(c, p, st, "cmd-"+id, prov.AcpCommand, cmdPh, false, func(v string) {
			var val any = v
			if v == "" {
				val = nil
			}
			patch(map[string]any{"acpCommand": val}, func(x *api.ProvConfig) { x.AcpCommand = v })
		}).Grow(1).MinWidth(0)
	})
	provFieldRow(c, p, "args", sRowSpec{title: provT("settings.providersUi.argumentsLabel")}, func() {
		a.provDebounced(c, p, st, "args-"+id, strings.Join(prov.AcpArgs, " "), argsPh, false, func(v string) {
			args := strings.Fields(v)
			if args == nil {
				args = []string{}
			}
			patch(map[string]any{"acpArgs": args}, func(x *api.ProvConfig) { x.AcpArgs = args })
		}).Grow(1).MinWidth(0)
	})
}

// provNameRow is the name of a provider the user added.
func (a *App) provNameRow(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig) {
	id := prov.ID
	provFieldRow(c, p, "name", sRowSpec{title: provT("settings.providersUi.providerName")}, func() {
		a.provDebounced(c, p, st, "name-"+id, prov.Name, provT("settings.providersUi.providerNamePlaceholder"), false, func(v string) {
			a.provPatch(st, id, map[string]any{"name": v}, func(x *api.ProvConfig) { x.Name = v }, nil)
		}).Grow(1).MinWidth(0)
	})
}

// provACPConnection is what an agent signs in with. d is nil for one the
// user added, whose command is told here too.
func (a *App) provACPConnection(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, d *provDef) {
	id := prov.ID
	patch := func(m map[string]any, local func(*api.ProvConfig)) { a.provPatch(st, id, m, local, nil) }
	var rows []func()
	if d == nil {
		rows = append(rows, func() { a.provACPSelf(c, p, st, prov, nil) })
	}
	if methods := a2ACPAuthMethods(prov.AcpCommand, d == nil); len(methods) > 0 { // a2_settings.go
		rows = append(rows, func() {
			cur := prov.AcpAuthMethodID
			if cur == "" {
				cur = "none"
			}
			opts := []selOpt{{"none", provT("settings.providersUi.noneSkipAuth")}}
			desc := ""
			for _, m := range methods {
				opts = append(opts, selOpt{m.id, provT(m.name)})
				if m.id == prov.AcpAuthMethodID {
					desc = provT(m.desc)
				}
			}
			provRow(c, p, "auth", sRowSpec{title: provT("settings.providersUi.authenticationMethod"), desc: desc, control: func() {
				if v, ok := a.sw.rowSelect(c, p, "prov-acp-auth-"+id, cur, opts); ok && v != cur {
					var val any = v
					if v == "none" {
						val, v = nil, ""
					}
					patch(map[string]any{"acpAuthMethodId": val}, func(x *api.ProvConfig) { x.AcpAuthMethodID = v })
				}
			}})
		})
	}
	signIn := func(text string) {
		rows = append(rows, func() { provRow(c, p, "signin", sRowSpec{title: provT("settings.providersUi.signIn"), desc: text}) })
	}
	// The key is passed to the agent in its own variable: COMMAND_CODE_API_KEY
	// (Discord: ndemonctur), DEEPSEEK_API_KEY (Discord: ivan_lu), CURSOR_API_KEY,
	// CODEBUDDY_API_KEY (X: @wsyfree);
	// without one it uses its own sign-in, which the row says how to do.
	withKey := func(text string) {
		rows = append(rows, func() { a.provAPIKeyRow(c, p, st, prov, "", text) })
	}
	switch prov.AcpCommand {
	case "agy":
		signIn(provT("settings.providersUi.runAgyAcpLoginHint"))
	case "agy-acp":
		// The community adapter drives agy's TUI — what Google's FAQ warns about.
		signIn(provT("settings.providersUi.runAgyLoginHint") + " " + provT("settings.providersUi.agyTermsCaveat"))
	case "commandcode":
		withKey(provT("settings.providersUi.runCommandCodeLoginHint"))
	case "dsh":
		withKey(provT("settings.providersUi.runDshLoginHint"))
	case "cursor-agent":
		withKey(provT("settings.providersUi.runCursorLoginHint"))
	case "codebuddy":
		withKey(provT("settings.providersUi.runCodeBuddyLoginHint"))
	case "claude-code-acp":
		rows = append(rows, func() {
			a.provACPSource(c, p, st, prov, provAnthropicCompat, "settings.providersUi.noneUseAnthropicDirectly", "settings.providersUi.usesProviderKeyClaudeCode",
				"settings.providersUi.runClaudeLoginHint", "settings.providersUi.noCompatibleProvidersAnthropic")
		})
	case "codex-acp":
		rows = append(rows, func() {
			a.provACPSource(c, p, st, prov, provOpenAICompat, "settings.providersUi.noneUseBuiltinAuth", "settings.providersUi.usesProviderKeyCodex",
				"settings.providersUi.usesBuiltinCodexAuth", "settings.providersUi.noCompatibleProvidersOpenai")
		})
	}
	if len(rows) > 0 {
		sGroup(c.Key("connection"), p, provT("settings.providersUi.connection"), func() {
			for _, row := range rows {
				row()
			}
		})
	}
	if prov.AcpCommand != "claude-code-acp" {
		return
	}
	for _, x := range st.compatible(provAnthropicCompat) {
		if x.ID == prov.AcpAPIProviderID && x.Type != "anthropic" {
			a.provModelMapping(c, p, st, prov, x)
		}
	}
}

// provACPSource is the provider whose key an agent runs on, or its own sign-in.
func (a *App) provACPSource(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, types map[string]bool, noneKey, linkedKey, unlinkedKey, emptyKey string) {
	id := prov.ID
	list := st.compatible(types)
	cur := prov.AcpAPIProviderID
	if cur == "" {
		cur = "none"
	}
	opts := []selOpt{{"none", provT(noneKey)}}
	for _, x := range list {
		opts = append(opts, selOpt{x.ID, x.Name})
	}
	desc := provT(unlinkedKey)
	switch {
	case prov.AcpAPIProviderID != "":
		desc = provT(linkedKey)
	case len(list) == 0:
		desc += " " + provT(emptyKey)
	}
	provRow(c, p, "apiprov", sRowSpec{title: provT("settings.providersUi.apiProvider"), desc: desc, control: func() {
		if v, ok := a.sw.rowSelect(c, p, "prov-acp-api-"+id, cur, opts); ok && v != cur {
			var val any = v
			if v == "none" {
				val, v = nil, ""
			}
			a.provPatch(st, id, map[string]any{"acpApiProviderId": val, "acpModelMapping": nil, "models": []string{}}, func(x *api.ProvConfig) {
				x.AcpAPIProviderID, x.AcpModelMapping, x.Models = v, nil, []string{}
			}, nil)
		}
	}})
}

// provACPMore are an agent's rows under Advanced.
func (a *App) provACPMore(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, d *provDef) []func() {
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
	var rows []func()
	if d != nil {
		rows = append(rows, func() { a.provACPSelf(c, p, st, prov, d) })
	}
	rows = append(rows, func() { a.provAcpEnvRow(c, p, st, prov) }) // settings_providers_acpenv.go
	if len(st.mcp) > 0 {
		rows = append(rows, func() { a.provACPServers(c, p, st, prov) })
	}
	if cmd := provACPInstall[prov.AcpCommand]; cmd != "" {
		rows = append(rows, func() {
			provRow(c, p, "install", sRowSpec{title: provT("settings.providersUi.install"), desc: provT("settings.providersUi.installHint"), below: func() {
				ui.Row(c.Key("code")).Wrap().Children(func() { provCode(c, p, cmd) })
			}})
		})
	}
	return rows
}

// provACPServers are the MCP servers an agent may use.
func (a *App) provACPServers(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig) {
	id := prov.ID
	provRow(c, p, "mcp", sRowSpec{title: provT("settings.providersUi.mcpServers"), below: func() {
		ui.Row(c.Key("list")).Wrap().Gap(sgIconX).Children(func() {
			for _, s := range st.mcp {
				sid, name := s.ID, s.Name
				if !s.Enabled {
					name += " · " + provT("settings.providersUi.disabledBadge")
				}
				on := slices.Contains(prov.AcpMcpServerIDs, sid)
				if !sCheckChip(c.Key(sid), p, name, on) {
					continue
				}
				ids := []string{}
				for _, x := range prov.AcpMcpServerIDs {
					if x != sid {
						ids = append(ids, x)
					}
				}
				if !on {
					ids = append(ids, sid)
				}
				a.provPatch(st, id, map[string]any{"acpMcpServerIds": ids}, func(x *api.ProvConfig) { x.AcpMcpServerIDs = ids }, nil)
			}
		})
	}})
}

// provOwnActs are the heading's buttons of a provider the user added.
func (a *App) provOwnActs(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, off bool) {
	if sIconButton(c.Key("delete"), p, siProvTrash2, provT("common.delete"), swControlH, swControlH).Clicked() {
		st.confirmDelete, st.confirmOpen = prov.ID, true
	}
	a.provTestButton(c, p, st, prov, off || st.testing[prov.ID])
	a.provEnableSwitch(c, p, st, prov)
}
