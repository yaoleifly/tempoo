package app

import (
	"context"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// NewProvidersSettings.tsx: a search box and the two "Add custom"
// buttons over a w-64 list of every provider (built-in, plugin, custom,
// custom ACP) beside the active provider's detail card.
//
// settings_providers.go        state, data, list, header, logo
// settings_providers_detail.go the four detail cards and their fields
// settings_providers_models.go models section, VirtualModelsList, model options
// settings_providers_dialogs.go custom / custom ACP dialogs, dialog frame
// settings_providers_widgets.go inputs, badges, comboboxes, test button, proxy, icon picker
// settings_providers_oauth.go  plugin sign-in, accounts, RemoteSignInDialog

func init() { settingsPages["providers"] = (*App).settingsProviders }

// provT is i18n.T with the TSX key; the English fallback comes from the
// embedded en.json (every key here exists there).
func provT(key string, args ...any) string { return i18n.T(key, "", args...) }

// provModel is ProviderModel / ModelWithCapabilities: an entry of a
// provider's availableModels, kept raw so a save round-trips every field.
type provModel = map[string]any

func provMID(m provModel) string   { return provExtractID(m["id"]) }
func provMName(m provModel) string { return provExtractID(m["name"]) }

// provExtractID is extractModelId.
func provExtractID(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case map[string]any:
		if s, ok := x["id"].(string); ok {
			return s
		}
		if s, ok := x["name"].(string); ok {
			return s
		}
		for _, v := range x {
			if s, ok := v.(string); ok {
				return s
			}
		}
	}
	return ""
}

// provDisplayName is getModelDisplayName.
func provDisplayName(m provModel) string {
	name, id := provMName(m), provMID(m)
	if name != "" && name != id {
		return api.ShortModelName(name)
	}
	if id == "" {
		return provT("settings.providersUi.unknownModel")
	}
	return api.ShortModelName(id)
}

type provTestRes struct {
	success bool
	err     string
	latency int64
	model   string
}

type provModelsErr struct{ msg, details string }

// provState is the tab's state (pageState "providers").
type provState struct {
	agyQuota   agyQuotaState            // agy_quota.go
	ccQuota    ccQuotaState             // agy_quota.go
	gwQuota    map[string]*gwQuotaState // magpie_quota.go, by provider
	asked      bool
	loaded     bool
	loadSeq    int
	list       []api.ProvConfig
	active        string
	activeInit    bool
	othersOpen    bool     // Tempoo: collapsible drawer for inactive non-Monk built-ins
	othersAutoFor string   // Tempoo: active id that already triggered auto-expand
	search        string   // provider search
	found         []string // ids found on this computer (frQsProbe)
	lastActive string

	modelSearch string
	avail       map[string][]provModel // availableModelsWithCapabilities
	loadingMod  map[string]bool
	modelsErr   map[string]provModelsErr
	errDetails  map[string]bool // the error's details are open
	testing     map[string]bool
	testRes     map[string]*provTestRes
	showKey     map[string]bool
	manual      map[string]*[2]string // id, name
	drafts      map[string]*provDraft
	updating    map[string]time.Time // optimistic writes in flight

	// sortAt is each provider's models as they stood when it was opened:
	// the list sorts enabled-first by that, not by each tick, so a model
	// ticked or unticked stays under the pointer (Discord: Wakkana).
	sortAt map[string]*provSortSnap

	connecting string // plugin provider signing in
	refreshing string // plugin provider refreshing quotas

	mcp      []api.ProvMCPServer
	mcpAsked bool

	serverBase  string
	serverAsked bool
	proxyOpen   map[string]bool
	copied      string
	copiedSeq   int

	confirmDelete string
	confirmOpen   bool

	custom  provCustomDlg
	acpDlg  provACPDlg
	opts    provOptsDlg
	signin  provSignIn
	pops    map[string]*provPop
	hoverQ  string // plugin account whose quota list is shown
	autoACP map[string]bool
	// acpAsked: an ACP agent with no models yet, asked for its list once
	// when its card first shows (provModelsSection).
	acpAsked map[string]bool
}

// provPop is one open popover (combobox, test-model picker, icon picker).
type provPop struct {
	open   bool
	pres   presence
	search string
	hi     int
}

func (st *provState) pop(id string) *provPop {
	if st.pops == nil {
		st.pops = map[string]*provPop{}
	}
	p := st.pops[id]
	if p == nil {
		p = &provPop{}
		st.pops[id] = p
	}
	return p
}

func (a *App) provState() *provState {
	st := pageState[provState](&a.sw, "providers")
	if st.avail == nil {
		st.avail = map[string][]provModel{}
		st.loadingMod = map[string]bool{}
		st.modelsErr = map[string]provModelsErr{}
		st.errDetails = map[string]bool{}
		st.testing = map[string]bool{}
		st.testRes = map[string]*provTestRes{}
		st.showKey = map[string]bool{}
		st.manual = map[string]*[2]string{}
		st.drafts = map[string]*provDraft{}
		st.updating = map[string]time.Time{}
		st.proxyOpen = map[string]bool{}
		st.autoACP = map[string]bool{}
		st.acpAsked = map[string]bool{}
	}
	return st
}

// ---- predefined providers ----

type provDef struct {
	id, name, typ, descKey, baseURL string
	models                          []string
	acpCommand                      string
	acpArgs                         []string
	isACP, isOAuth                  bool
	requiresBaseURL, noAPIKey       bool
}

// magpie's local gateway: every model the user has in magpie under one id
// each, in any API format; magpie-alma names Alma in magpie's Usage.
const (
	magpieGatewayBaseURL = "http://127.0.0.1:3425/v1"
	magpieGatewayAPIKey  = "magpie-alma"
	magpieDownloadURL    = "https://usemagpie.ai/?utm_source=alma&utm_medium=app&utm_campaign=providers&utm_content=get_magpie"
)

var provOpenExternal = openExternal

// provPredefined is PREDEFINED_PROVIDERS, in order.
var provPredefined = []provDef{
	{id: "monk", name: "Monk", typ: "custom", descKey: "settings.providersUi.providerDescriptions.monk", baseURL: monkGatewayBaseURL, models: []string{"monk", "monk-coding", "monk-fast", "monk-free", "monk-opus", "monk-astra", "monk-neon"}},
	{id: "magpie", name: "Magpie", typ: "custom", descKey: "settings.providersUi.providerDescriptions.magpie", baseURL: magpieGatewayBaseURL},
	{id: "openai", name: "OpenAI", typ: "openai", descKey: "settings.providersUi.providerDescriptions.openai", baseURL: "https://api.openai.com/v1", models: []string{"gpt-4o-mini", "gpt-4o", "gpt-4-turbo", "gpt-3.5-turbo"}},
	{id: "anthropic", name: "Anthropic", typ: "anthropic", descKey: "settings.providersUi.providerDescriptions.anthropic", models: []string{"claude-3-5-sonnet-20241022", "claude-3-7-sonnet-20250219", "claude-3-5-haiku-20241022", "claude-3-7-sonnet-latest"}},
	{id: "gemini", name: "Google Gemini", typ: "google", descKey: "settings.providersUi.providerDescriptions.gemini", models: []string{"gemini-1.5-pro", "gemini-1.5-flash", "gemini-1.0-pro"}},
	{id: "aihubmix", name: "AiHubMix", typ: "aihubmix", descKey: "providers.aihubmix.description", baseURL: "https://api.inferera.com/v1", models: []string{"gpt-4o-mini", "gpt-4o", "claude-3-5-sonnet-20241022", "gemini-1.5-pro", "deepseek-chat"}},
	{id: "deepseek", name: "DeepSeek", typ: "deepseek", descKey: "settings.providersUi.providerDescriptions.deepseek", baseURL: "https://api.deepseek.com", models: []string{"deepseek-flash", "deepseek-v4-pro"}},
	{id: "moonshot", name: "Moonshot", typ: "moonshot", descKey: "settings.providersUi.providerDescriptions.moonshot", baseURL: "https://api.moonshot.cn/v1"},
	{id: "zai-coding-plan", name: "Z.AI Coding Plan", typ: "zai-coding-plan", descKey: "settings.providersUi.providerDescriptions.zaiCodingPlan", baseURL: "https://api.z.ai/api/coding/paas/v4", models: []string{"glm-4.7", "glm-4.6", "glm-4.5"}},
	{id: "kimi-coding-plan", name: "Kimi Coding Plan", typ: "kimi-coding-plan", descKey: "settings.providersUi.providerDescriptions.kimiCodingPlan", baseURL: "https://api.kimi.com/coding/v1", models: []string{"kimi-for-coding"}},
	{id: "opencode-go", name: "OpenCode Go", typ: "opencode-go", descKey: "settings.providersUi.providerDescriptions.opencodeGo", baseURL: "https://opencode.ai/inference/go/v1"},
	{id: "openrouter", name: "OpenRouter", typ: "openrouter", descKey: "settings.providersUi.providerDescriptions.openrouter", baseURL: "https://openrouter.ai/api/v1", models: []string{"openai/gpt-4o-mini", "openai/gpt-4o", "anthropic/claude-3.5-sonnet", "google/gemini-pro-1.5", "meta-llama/llama-3.2-90b-instruct"}},
	{id: "azure", name: "Azure OpenAI", typ: "azure", descKey: "settings.providersUi.providerDescriptions.azure", models: []string{"gpt-4o-mini", "gpt-4o", "gpt-4", "gpt-4-turbo", "gpt-35-turbo", "model-router"}, requiresBaseURL: true},
	{id: "copilot", name: "GitHub Copilot", typ: "copilot", descKey: "settings.providersUi.providerDescriptions.copilot", baseURL: "https://api.githubcopilot.com", models: []string{"gpt-4o-mini", "gpt-4o", "claude-3.5-sonnet", "claude-sonnet-4", "o1", "o1-mini", "o3-mini"}, isOAuth: true},
	{id: "claude-subscription", name: "Claude Subscription", typ: "claude-subscription", descKey: "settings.providersUi.providerDescriptions.claudeSubscription", baseURL: "https://api.anthropic.com", models: []string{"claude-sonnet-4-20250514", "claude-3-5-sonnet-20241022", "claude-3-5-haiku-20241022", "claude-3-opus-20240229", "claude-opus-4-20250514"}, isOAuth: true},
	{id: "claude-code-acp", name: "Claude Code (ACP)", typ: "acp", descKey: "settings.providersUi.providerDescriptions.claudeCodeAcp", acpCommand: "claude-code-acp", acpArgs: []string{}, isACP: true},
	{id: "gemini-acp", name: "Gemini CLI (ACP)", typ: "acp", descKey: "settings.providersUi.providerDescriptions.geminiAcp", acpCommand: "gemini", acpArgs: []string{"--experimental-acp"}, isACP: true},
	{id: "antigravity-acp", name: "Antigravity CLI (ACP)", typ: "acp", descKey: "settings.providersUi.providerDescriptions.antigravityAcp", acpCommand: "agy", acpArgs: []string{"acp"}, isACP: true}, // agy 1.5.1+ serves ACP itself (Discord: 思维怪怪); older rows keep agy-acp
	{id: "codex-acp", name: "Codex CLI (ACP)", typ: "acp", descKey: "settings.providersUi.providerDescriptions.codexAcp", acpCommand: "codex-acp", acpArgs: []string{}, isACP: true},
	{id: "pi-acp", name: "Pi (ACP)", typ: "acp", descKey: "settings.providersUi.providerDescriptions.piAcp", acpCommand: "pi-acp", acpArgs: []string{}, isACP: true},                                        // pi through svkozak's pi-acp adapter (Discord: Nondirectional)
	{id: "command-code-acp", name: "Command Code (ACP)", typ: "acp", descKey: "settings.providersUi.providerDescriptions.commandCodeAcp", acpCommand: "commandcode", acpArgs: []string{"acp"}, isACP: true}, // `cmd acp` is its own ACP server; "cmd" would be cmd.exe on Windows (Discord: ndemonctur)
	{id: "cursor-acp", name: "Cursor CLI (ACP)", typ: "acp", descKey: "settings.providersUi.providerDescriptions.cursorAcp", acpCommand: "cursor-agent", acpArgs: []string{"acp"}, isACP: true}, // the Cursor CLI serves ACP itself, `agent acp` (Discord: AAA)
	{id: "deepseek-harness-acp", name: "DeepSeek Harness (ACP)", typ: "acp", descKey: "settings.providersUi.providerDescriptions.deepseekHarnessAcp", acpCommand: "dsh", acpArgs: []string{"--profile", "acp"}, isACP: true}, // `dsh --profile acp` is its own ACP server (Discord: ivan_lu)
	{id: "volcengine", name: "Volcengine", typ: "volcengine", descKey: "providers.volcengine.description", baseURL: "https://ark.cn-beijing.volces.com/api/v3"},
	{id: "ollama", name: "Ollama", typ: "ollama", descKey: "settings.providersUi.providerDescriptions.ollama", baseURL: "http://localhost:11434/v1", noAPIKey: true},
	{id: "cloudflare-ai-gateway", name: "Cloudflare AI Gateway", typ: "cloudflare-ai-gateway", descKey: "settings.providersUi.providerDescriptions.cloudflareAiGateway", requiresBaseURL: true},
}

func provPredefOrder(id string) int {
	for i, d := range provPredefined {
		if d.id == id {
			return i
		}
	}
	return len(provPredefined)
}

func provPredefByID(id string) *provDef {
	for i := range provPredefined {
		if provPredefined[i].id == id {
			return &provPredefined[i]
		}
	}
	return nil
}

// provAPIKeyLinks is PROVIDER_API_KEY_LINKS.
var provAPIKeyLinks = map[string][2]string{
	"monk":                  {monkAccountURL, "Monk Console"},
	"openai":                {"https://platform.openai.com/api-keys", "OpenAI API Keys"},
	"anthropic":             {"https://console.anthropic.com/settings/keys", "Anthropic Console"},
	"gemini":                {"https://aistudio.google.com/apikey", "Google AI Studio"},
	"deepseek":              {"https://platform.deepseek.com/api_keys", "DeepSeek Platform"},
	"moonshot":              {"https://platform.moonshot.cn/console/api-keys", "Moonshot Console"},
	"aihubmix":              {"https://aihubmix.com/?aff=pb1N", "AiHubMix"},
	"openrouter":            {"https://openrouter.ai/keys", "OpenRouter Keys"},
	"azure":                 {"https://portal.azure.com/#view/Microsoft_Azure_ProjectOxford/CognitiveServicesHub/~/OpenAI", "Azure OpenAI Portal"},
	"zai-coding-plan":       {"https://z.ai/manage-apikey/apikey-list", "Z.AI API Keys"},
	"kimi-coding-plan":      {"https://www.kimi.com/code/console", "Kimi Coding Plan Console"},
	"opencode-go":           {"https://opencode.ai/auth", "OpenCode Go"},
	"cloudflare-ai-gateway": {"https://dash.cloudflare.com/?to=/:account/ai/ai-gateway/general", "Cloudflare AI Gateway"},
	"volcengine":            {"https://console.volcengine.com/ark/region:ark+cn-beijing/apiKey", "Volcengine Ark Console"},
}

// ---- membership ----

func (st *provState) byID(id string) *api.ProvConfig {
	for i := range st.list {
		if st.list[i].ID == id {
			return &st.list[i]
		}
	}
	return nil
}

// forPredef is getProviderForPredefined.
func (st *provState) forPredef(d *provDef) *api.ProvConfig {
	if d.id == "magpie" {
		return st.magpieInst()
	}
	if p := st.byID(d.id); p != nil {
		return p
	}
	if d.typ == "acp" {
		return nil
	}
	for i := range st.list {
		p := &st.list[i]
		if p.Type == d.typ && (p.BaseURL == "" || p.BaseURL == d.baseURL) {
			return p
		}
	}
	return nil
}

// magpieInst is the record the Magpie card shows: its own (id "magpie"),
// or the one Magpie wired up itself at its gateway — an older Magpie made
// that under an id of its own and typed openai. When the card's own
// record is switched off and Magpie's is on, the card takes Magpie's: a
// Magpie preset tried once and left off held the card, and the working
// one sat among the custom ones as a second "magpie" (Discord: Lifesign).
func (st *provState) magpieInst() *api.ProvConfig {
	own := st.byID("magpie")
	if own != nil && own.Enabled {
		return own
	}
	var wired *api.ProvConfig
	for i := range st.list {
		p := &st.list[i]
		if p.ID == "magpie" || (p.Type != "custom" && p.Type != "openai") || !provAtMagpieGateway(p.BaseURL) {
			continue
		}
		if wired == nil || (p.Enabled && !wired.Enabled) {
			wired = p
		}
	}
	if own == nil || (wired != nil && wired.Enabled) {
		return wired
	}
	return own
}

// provAtMagpieGateway says u is Magpie's local gateway on this computer.
func provAtMagpieGateway(u string) bool {
	x, err := url.Parse(strings.TrimSpace(u))
	if err != nil || x.Port() != "3425" {
		return false
	}
	switch x.Hostname() {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

// customList is customProvidersList: type custom, plus any record no
// built-in card claims.
func (st *provState) customList() []*api.ProvConfig {
	claimed := map[string]bool{}
	for i := range provPredefined {
		if m := st.forPredef(&provPredefined[i]); m != nil {
			claimed[m.ID] = true
		}
	}
	var out []*api.ProvConfig
	for i := range st.list {
		p := &st.list[i]
		// the Magpie card's own record, left off beside the one Magpie
		// wired up, is the card's and never a custom one (magpieInst)
		if p.Type != "acp" && p.Type != "plugin" && !claimed[p.ID] && p.ID != "magpie" {
			out = append(out, p)
		}
	}
	return out
}

func (st *provState) customACPList() []*api.ProvConfig {
	var out []*api.ProvConfig
	for i := range st.list {
		p := &st.list[i]
		if p.Type == "acp" && provPredefByID(p.ID) == nil {
			out = append(out, p)
		}
	}
	return out
}

func (st *provState) pluginList() []*api.ProvConfig {
	var out []*api.ProvConfig
	for i := range st.list {
		if st.list[i].Type == "plugin" {
			out = append(out, &st.list[i])
		}
	}
	return out
}

// provSideItem is one sidebarProviders entry.
type provSideItem struct {
	kind  string // predefined | custom | customACP | plugin
	id    string
	label string
	ptype string
	def   *provDef
	inst  *api.ProvConfig
	here  bool // found on this computer and not set up yet
}

// sidebar is sidebarProviders: filtered by name, enabled first, then
// those found on this computer, then built-in, plugin, custom, custom ACP; built-ins in their order, the
// rest by name.
func (st *provState) sidebar() []provSideItem {
	q := strings.ToLower(strings.TrimSpace(st.search))
	match := func(name string) bool { return q == "" || strings.Contains(strings.ToLower(name), q) }
	var items []provSideItem
	for i := range provPredefined {
		d := &provPredefined[i]
		if match(d.name) {
			inst := st.forPredef(d)
			items = append(items, provSideItem{kind: "predefined", id: d.id, label: d.name, ptype: d.typ, def: d, inst: inst,
				here: inst == nil && slices.Contains(st.found, d.id)})
		}
	}
	for _, p := range st.customList() {
		if match(p.Name) {
			items = append(items, provSideItem{kind: "custom", id: p.ID, label: p.Name, ptype: "custom", inst: p})
		}
	}
	for _, p := range st.customACPList() {
		if match(p.Name) {
			items = append(items, provSideItem{kind: "customACP", id: p.ID, label: p.Name, ptype: "acp", inst: p})
		}
	}
	for _, p := range st.pluginList() {
		if match(p.Name) {
			items = append(items, provSideItem{kind: "plugin", id: p.ID, label: p.Name, ptype: "plugin", inst: p})
		}
	}
	typeOrder := map[string]int{"predefined": 0, "plugin": 1, "custom": 2, "customACP": 3}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		ae, be := a.inst != nil && a.inst.Enabled, b.inst != nil && b.inst.Enabled
		if ae != be {
			return ae
		}
		if a.here != b.here {
			return a.here
		}
		if a.kind != b.kind {
			return typeOrder[a.kind] < typeOrder[b.kind]
		}
		if a.kind == "predefined" {
			return provPredefOrder(a.id) < provPredefOrder(b.id)
		}
		return provLocaleLess(a.label, b.label)
	})
	return items
}

// provLocaleLess approximates localeCompare: case-insensitive first.
func provLocaleLess(a, b string) bool {
	la, lb := strings.ToLower(a), strings.ToLower(b)
	if la != lb {
		return la < lb
	}
	return a < b
}

// ---- data ----

// provLoad is the providers fetch (useProvidersWithSync). Every write
// reloads the list, and so does /ws/providers (sync_ws.go).
func (a *App) provLoad(st *provState) {
	if a.client == nil {
		return
	}
	st.loadSeq++
	seq := st.loadSeq
	client := a.client
	go func() {
		ps, err := client.ProvList(a.ctx)
		if err != nil {
			return
		}
		a.update(func() {
			if seq != st.loadSeq {
				return
			}
			st.loaded = true
			st.mergeList(ps)
			// The rest of the app reads the same list.
			a.sw.providers = nil
			for _, p := range ps {
				a.sw.providers = append(a.sw.providers, api.Provider{ID: p.ID, Name: p.Name, Type: p.Type, Enabled: p.Enabled})
			}
			a.sw.providersAsked = true
		})
	}()
}

// mergeList is the rawProviders → providers transform: records under an
// optimistic write keep their local copy; stored availableModels seed the
// capability list unless a fetch already filled it.
func (st *provState) mergeList(ps []api.ProvConfig) {
	now := time.Now()
	out := make([]api.ProvConfig, 0, len(ps))
	for _, p := range ps {
		if t, ok := st.updating[p.ID]; ok && now.Before(t) {
			if old := st.byID(p.ID); old != nil {
				out = append(out, *old)
				continue
			}
		}
		if p.Models == nil {
			p.Models = []string{}
		}
		if _, ok := st.avail[p.ID]; !ok || !st.availFetched(p.ID) {
			var ms []provModel
			for _, m := range p.AvailableModels {
				c := provModel{}
				for k, v := range m {
					c[k] = v
				}
				if _, ok := c["name"]; !ok || provMName(c) == "" {
					c["name"] = provMID(c)
				}
				if c["capabilities"] == nil {
					c["capabilities"] = map[string]any{}
				}
				ms = append(ms, c)
			}
			st.avail[p.ID] = ms
		}
		out = append(out, p)
	}
	st.list = out
}

// availFetched tells a fetched capability list (kept across reloads)
// from one seeded from the stored record.
func (st *provState) availFetched(id string) bool {
	_, ok := st.avail[id+"\x00fetched"]
	return ok
}

// provPatch is apiClient.updateProvider: optimistic local edit, then the
// PATCH, then a reload. onErr runs (on the UI goroutine) when it fails.
func (a *App) provPatch(st *provState, id string, patch map[string]any, local func(*api.ProvConfig), onErr func()) {
	if local != nil {
		if p := st.byID(id); p != nil {
			local(p)
		}
		st.updating[id] = time.Now().Add(2 * time.Second)
	}
	if a.client == nil {
		return
	}
	client := a.client
	go func() {
		_, err := client.ProvUpdate(a.ctx, id, patch)
		a.update(func() {
			delete(st.updating, id)
			if err == nil {
				a.gb1ProvPatched(st, id, patch) // gb1_analytics.go: provider_builtin_activated
			}
			if err != nil && onErr != nil {
				onErr()
			}
			a.provLoad(st)
			a.provModelsChanged()
		})
	}()
}

// provModelsChanged refreshes the app's model list after a provider or
// model change (the renderer's providers socket does this).
func (a *App) provModelsChanged() {
	a.cv.provDirty = true
	if a.client != nil {
		go a.loadModels(a.client)
	}
}

// ---- the page ----

func (a *App) settingsProviders(c *ui.Context, p *theme.Palette) {
	st := a.provState()
	if !st.asked {
		st.asked = true
		a.provLoad(st)
		a.frQsLook()
	}
	st.found = nil
	if st.loaded {
		st.found = a.cv.qs.found
	}
	items := st.sidebar()
	// Tempoo: show Monk immediately before providers load; once loaded, pick
	// the first enabled provider (or stay on Monk).
	if st.active == "" {
		st.active = "monk"
	}
	if !st.activeInit && st.loaded {
		st.activeInit = true
		st.active = provDefaultActive(items)
	}
	if st.active != st.lastActive {
		st.lastActive = st.active
		st.modelSearch = "" // setSearchQuery('') on switch
		st.sortAt = nil     // opened again: enabled ones sort first afresh
	}
	a.provAutoFillACP(st)

	_, wh := c.Size()
	// The page fills the window's height: the list and the card scroll
	// on their own, and end a page padding above the window's bottom.
	top := float32(sgChromeH)
	if a.sw.pageTop > 0 {
		top = a.sw.pageTop
	}
	h := wh - top - 2*sgPagePadY
	a.provSignInDialog(c, p, st)
	ui.Column(c.Key("providers-root")).Height(h).MinHeight(0).Gap(sgCardGap).Children(func() {
		a.provHeader(c, p, st)
		sgMark(sgProbeBlock, ui.Row(c.Key("providers-body")).Grow(1).MinHeight(0).Gap(sgCardGap).AlignItems(ui.Stretch)).Children(func() {
			a.provSidebar(c, p, st, items)
			ui.Column(c.Key("providers-detail")).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
				a.provDetail(c, p, st)
			})
		})
	})
	a.provCustomDialog(c, p, st)
	a.provACPDialog(c, p, st)
	a.provOptionsDialog(c, p, st)
	a.provConfirmDelete(c, p, st)
}

// provHeader is the search Input (pl-10, Search icon left-3) and the
// two ml-auto buttons, mb-6.
func (a *App) provHeader(c *ui.Context, p *theme.Palette, st *provState) {
	sgMark(sgProbeBlock, ui.Row(c.Key("prov-header")).Shrink(0).Gap(sgCardListGap).AlignItems(ui.Center)).Children(func() {
		ui.Box(c.Key("prov-search")).Basis(208).Shrink(1).MinWidth(104).MaxWidth(208).Children(func() {
			ph := i18n.T("settings.providers.searchProvidersPlaceholder", "Search providers...")
			in := provInput(c.Key("prov-search-in"), p, &st.search, ph)
			in.Padding(sgTextY, sgListItemPad, sgTextY, sgSearchInsetX)
			ui.Icon(c, siProvSearch).Size(13, 13).Absolute().Left(9.75).Top(8.125).PassThrough().
				TextColor(ui.Hex("#99a1af"))
		})
		ui.Box(c).Grow(1)
		ui.Row(c).Shrink(0).Gap(sgIconX).Children(func() {
			label := provT("settings.providersUi.addCustomAcpProvider")
			if sButtonIcon(c.Key("prov-add-acp"), p, btnOutline, siProvTerminal, false, label, false).Clicked() {
				st.acpDlg.open = true
				st.acpDlg.name, st.acpDlg.cmd, st.acpDlg.args = "", "", ""
			}
			if sButton(c.Key("prov-add-custom"), p, btnPrimary, provT("settings.providersUi.addCustomProvider"), false).Clicked() {
				a.provOpenCustomDialog(st)
			}
		})
	})
}

// provSidebar is the w-64 rounded-xl list card: the scrolling p-2 gap-2
// TabsList over the pinned plugin hint.
func (a *App) provSidebar(c *ui.Context, p *theme.Palette, st *provState, items []provSideItem) {
	primary, others := provPartitionSidebar(items, st.search)
	provSyncOthersAutoOpen(st, others)
	sgCardBox(c.Key("prov-list"), p).Width(sgSplitListW).Shrink(0).MinHeight(0).Clip().Children(func() {
		ui.Scroll(c.Key("prov-list-scroll")).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(sgStep6).Gap(mgListGap).Children(func() {
				for _, it := range primary {
					if a.provTrigger(c.Key("prov-tab-"+it.id), p, st, it) {
						st.active, st.activeInit = it.id, true
					}
				}
				if len(others) > 0 {
					a.provOthersFold(c, p, st, len(others))
					if st.othersOpen {
						for _, it := range others {
							if a.provTrigger(c.Key("prov-tab-"+it.id), p, st, it) {
								st.active, st.activeInit = it.id, true
							}
						}
					}
				}
			})
		})
		a.provPluginHint(c, p)
	})
}

type provFoldChevKey struct{}

func (a *App) provOthersFold(c *ui.Context, p *theme.Palette, st *provState, count int) {
	label := tempooPick("其他供应商", "Other providers") + " (" + strconv.Itoa(count) + ")"
	b := ui.ButtonBase(c.Key("prov-others-fold")).Height(mgRowH).Margin(sgStep4, 0, 0, 0).Padding(0, sgStep8).
		Radius(mgRowRadius).Gap(sgIconX).AlignItems(ui.Center).Label(label)
	fg := p.MutedForeground
	if b.Hovered() {
		b.Background(p.Muted)
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	deg := float32(-90)
	if st.othersOpen {
		deg = 0
	}
	deg = b.AnimateWith(provFoldChevKey{}, deg, hoverDuration, a2PulseEase)
	b.Children(func() {
		ui.Icon(c, siChevronDown).Size(12, 12).Shrink(0).TextColor(fg).Rotate(deg)
		ui.Text(c, label).Grow(1).TextAlign(ui.Start).FontSize(textXs).FontWeight(500).LineHeight(lhXs).
			TextColor(fg).MaxLines(1).Ellipsis("…")
	})
	if b.Clicked() {
		st.othersOpen = !st.othersOpen
	}
}

// provTrigger is one TabsTrigger, drawn as a Magpie list row.
func (a *App) provTrigger(c *ui.Context, p *theme.Palette, st *provState, it provSideItem) bool {
	active := st.active == it.id
	// Magpie's list row: no edge; --pill under the pointer, the chosen one
	// on --pill-hover in --fg at 500.
	b := ui.ButtonBase(c).Height(mgRowH+2).Padding(0, sgStep8).Radius(mgRowRadius).AlignItems(ui.Center).Gap(sgCardListGap).Label(it.label)
	bg, fg := ui.Transparent, p.SecondaryFg
	switch {
	case active:
		bg, fg = pillHover(p), p.Foreground
	case b.Hovered():
		bg = p.Muted
	}
	b.Background(bg).Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	weight := sbRowWeight(active)
	var icon, base string
	if it.inst != nil {
		icon, base = it.inst.Icon, it.inst.BaseURL
	}
	icon = provIconFor(it.id, icon, base)
	b.Children(func() {
		provLogo(c, p, it.ptype, icon, 16.25, p.Foreground.Alpha(0.6))
		ui.Row(c).Grow(1).MinWidth(0).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
			ui.Text(c, it.label).FontSize(mgText).FontWeight(weight).LineHeight(lhSm).TextColor(fg).MaxLines(1).Ellipsis("…").Shrink(1)
			switch it.kind {
			case "custom":
				ui.Box(c).Grow(1)
				provListBadge(c, p, strings.ToUpper(provT("settings.providersUi.custom")))
			case "customACP":
				ui.Box(c).Grow(1)
				provListBadge(c, p, "ACP")
			}
		})
		if it.here {
			a.provUseHere(c, p, st, it.def)
			return
		}
		dot := ui.Hex("#d1d5dc") // bg-gray-300
		if p.Dark {
			dot = ui.Hex("#4a5565") // dark:bg-gray-600
		}
		if it.inst != nil && it.inst.Enabled {
			dot = p.Primary
		}
		ui.Box(c).Size(8.125, 8.125).Radius(4.0625).Shrink(0).Background(dot)
	})
	return b.Clicked()
}

// provUseHere is the first run's one-click "Use" on the row of a provider
// this computer already has (Claude Code, Codex, Magpie, Ollama). That card
// is gone once any provider is set up, so one passed over there had to be
// found in the list, added, and its models fetched by hand
// (X: @Tom75921632).
func (a *App) provUseHere(c *ui.Context, p *theme.Palette, st *provState, d *provDef) {
	qs := &a.cv.qs
	if qs.busy == d.id {
		ui.Spinner(c).FontSize(textXs).TextColor(p.MutedForeground).Shrink(0)
		return
	}
	use := mgBtn(c.Key("use"), p, btnOpt{V: btnOutline, Sm: true, Label: i18n.T("main.quickSetup.use", "Use"), Disabled: qs.busy != ""})
	use.Height(22).Padding(0, sgStep8).Shrink(0)
	if use.Clicked() && qs.busy == "" {
		st.active = d.id
		a.frQsConnectThen(d, "", func(failed string) {
			if failed != "" {
				a.showError(failed)
			}
			a.provLoad(st)
		})
	}
}

// provListBadge is Badge variant="secondary" text-[10px] uppercase
// tracking-wide.
func provListBadge(c *ui.Context, p *theme.Palette, s string) {
	ui.Box(c).Shrink(0).Padding(sgChipPadY, sgInlineX).Radius(999).Border(1, ui.RGBA(0, 0, 0, 0)).Background(p.Secondary).Children(func() {
		ui.Text(c, s).FontSize(10).FontWeight(600).LineHeight(1 / 0.7).LetterSpacing(0.25).TextColor(p.SecondaryFg).MaxLines(1)
	})
}

// provPluginHint is the border-t hint pinned under the list, its
// "Plugins" word a link to the Plugins tab.
func (a *App) provPluginHint(c *ui.Context, p *theme.Palette) {
	hint := i18n.T("settings.providers.pluginHint", "Can't find a provider? Install the plugin from the Plugins page first.")
	ui.Row(c.Key("prov-hint")).Shrink(0).Gap(sgTight).AlignItems(ui.Start).Padding(sgInlineX, sgListItemPad).
		BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(0.5)).Children(func() {
		ui.Icon(c, siProvInfo).Size(11.375, 11.375).Shrink(0).Margin(sgChipPadY, 0, 0, 0).TextColor(p.MutedForeground)
		idx := strings.Index(hint, "Plugins")
		if idx < 0 {
			ui.Text(c, hint).Grow(1).MinWidth(0).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			return
		}
		ui.RichText(c).Grow(1).MinWidth(0).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Children(func() {
			ui.Text(c, hint[:idx])
			link := ui.Text(c.Key("prov-hint-link"), "Plugins").FontWeight(500).TextColor(p.Primary)
			if link.Hovered() {
				link.Underline()
			}
			if link.Clicked() {
				// window.__almaPendingPluginCategory = 'provider'
				a.a2St().pendingPluginCategory = "provider"
				a.sw.tab, a.settingsTab = "plugins", "plugins"
			}
			ui.Text(c, hint[idx+len("Plugins"):])
		})
	})
}

// ---- ProviderLogo ----

var provBrandCache = map[string]*ui.SVG{}

// provBrand is ProviderBrandIcon's SVG for a brand id, or nil.
func provBrand(id string) *ui.SVG {
	if s, ok := provBrandCache[id]; ok {
		return s
	}
	var s *ui.SVG
	if d, ok := provBrandData[id]; ok {
		s, _ = ui.ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="` + d[0] + `" fill="currentColor">` + d[1] + `</svg>`))
	}
	provBrandCache[id] = s
	return s
}

type provBrandMeta struct{ id, title, group string }

var (
	provZAIIcon      = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor"><path d="M12.105 2L9.927 4.953H.653L2.83 2h9.276zM23.254 19.048L21.078 22h-9.242l2.174-2.952h9.244zM24 2L9.264 22H0L14.736 2H24z"/></svg>`)
	provOpenCodeIcon = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 300 300" fill="none"><g transform="translate(30)"><path d="M180 240H60V120H180V240Z" fill="currentColor" opacity="0.35"/><path d="M180 60H60V240H180V60ZM240 300H0V0H240V300Z" fill="currentColor"/></g></svg>`)
	provKimiIcon     = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor"><path d="` + provKimiPath + `"/></svg>`)
	// Star with fill-current (a favorite).
	provStarFilled = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M11.525 2.295a.53.53 0 0 1 .95 0l2.31 4.679a2.123 2.123 0 0 0 1.595 1.16l5.166.756a.53.53 0 0 1 .294.904l-3.736 3.638a2.123 2.123 0 0 0-.611 1.878l.882 5.14a.53.53 0 0 1-.771.56l-4.618-2.428a2.122 2.122 0 0 0-1.973 0L6.396 21.01a.53.53 0 0 1-.77-.56l.881-5.139a2.122 2.122 0 0 0-.611-1.879L2.16 9.795a.53.53 0 0 1 .294-.906l5.165-.755a2.122 2.122 0 0 0 1.597-1.16z"/></svg>`)
)

var provTypeBrand = map[string]string{
	"openai": "OpenAI", "anthropic": "Anthropic", "google": "Gemini", "aihubmix": "AiHubMix",
	"openrouter": "OpenRouter", "deepseek": "DeepSeek", "copilot": "GithubCopilot", "azure": "AzureAI",
	"moonshot": "Moonshot", "volcengine": "Volcengine", "ollama": "Ollama", "claude-subscription": "Claude",
}

// provLogo is ProviderLogo at size with color (the list's size-5
// text-foreground/60; elsewhere size-4 text-foreground/40). Custom and
// plugin providers get their brand icon (or Blocks / Plug) and the "*".
func provLogo(c *ui.Context, p *theme.Palette, ptype, icon string, size float32, color ui.Color) {
	if ptype == "" {
		return
	}
	if icon == provMonkIconID {
		// Monk's built-in gateway emblem: no "*".
		ui.Icon(c, provMonkIcon).Size(size, size).Shrink(0).TextColor(color)
		return
	}
	if icon == provMagpieIconID {
		// Magpie's own gateway, not a custom provider borrowing a brand: no "*".
		ui.Icon(c, provMagpieIcon).Size(size, size).Shrink(0).TextColor(color)
		return
	}
	if ptype == "custom" || ptype == "plugin" {
		svg := siProvBlocks
		if ptype == "plugin" {
			svg = siProvPlug
		}
		if icon != "" {
			if b := provBrand(icon); b != nil {
				svg = b
			}
		}
		ui.Box(c).Shrink(0).Size(size, size).Children(func() {
			ui.Icon(c, svg).Size(size, size).TextColor(color)
			// absolute -right-1 -top-1.5 text-[11px] font-bold leading-none
			ui.Text(c, "*").Absolute().Right(-3.25).Top(-4.875).PassThrough().
				FontSize(11).FontWeight(700).LineHeight(1).TextColor(p.Foreground.Alpha(0.45))
		})
		return
	}
	var svg *ui.SVG
	switch ptype {
	case "acp":
		svg = siProvTerminal
	case "zai-coding-plan":
		svg = provZAIIcon
	case "kimi-coding-plan":
		svg = provKimiIcon
	case "opencode-go":
		svg = provOpenCodeIcon
	default:
		if id, ok := provTypeBrand[ptype]; ok {
			svg = provBrand(id)
		}
	}
	if svg == nil {
		svg = siProvBlocks
	}
	ui.Icon(c, svg).Size(size, size).Shrink(0).TextColor(color)
}

// provCopy writes s to the clipboard and marks key copied for 2s.
func (a *App) provCopy(c *ui.Context, st *provState, key, s string) {
	c.WriteClipboard(s)
	st.copied = key
	st.copiedSeq++
	seq := st.copiedSeq
	go func() {
		time.Sleep(2 * time.Second)
		a.update(func() {
			if st.copiedSeq == seq {
				st.copied = ""
			}
		})
	}()
}

// provServerBase is window.apiServer.getInfo().baseURL: the API server
// this window talks to.
func (a *App) provServerBase(st *provState) string {
	if !st.serverAsked {
		st.serverAsked = true
		if a.client != nil {
			st.serverBase = strings.TrimRight(a.client.Base, "/")
		}
	}
	return st.serverBase
}

// provCtx is a context for a write that should not hang the UI forever.
func (a *App) provCtx(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(a.ctx, d)
}
