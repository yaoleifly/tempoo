package app

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// PluginsSettings.tsx: the state and the actions behind the Installed /
// Marketplace tabs and the Install, Uninstall and Configuration dialogs.
// The view is in settings_plugins_view.go, the dialogs in
// settings_plugins_dialogs.go.

func init() { settingsPages["plugins"] = (*App).settingsPlugins }

type plState struct {
	asked, loaded bool
	sockOn        bool
	plugins       []api.PLPlugin
	path          string

	// marketplace registry (useSWR 'marketplace-registry')
	mkAsked, mkLoading bool
	mkErr              string
	market             []api.PLMarket

	updates      []api.PLUpdate
	updatesAsked bool

	tab        string // installed | marketplace
	category   string
	refreshing bool
	expanded   string
	toggling   map[string]bool
	updating   map[string]bool
	installing map[string]bool // marketplace installs
	permBusy   map[string]bool
	mkInstErr  string // why the marketplace install of mkInstID failed
	mkInstID   string
	search     string

	// Install dialog
	inst       g4Dlg
	instSrc    string // url | npm | local
	instInput  string
	instBusy   bool
	instErr    string
	instPicked bool

	// Uninstall AlertDialog
	del      g4Dlg
	delP     api.PLPlugin
	deleting bool

	// Configuration dialog
	cfg       g4Dlg
	cfgP      api.PLPlugin
	cfgVals   map[string]any
	cfgSaving bool
	cfgErr    string
	cfgText   map[string]string // string and number drafts
	cfgFocus  map[string]bool
}

func plSet(m *map[string]bool, k string, on bool) {
	if *m == nil {
		*m = map[string]bool{}
	}
	if on {
		(*m)[k] = true
	} else {
		delete(*m, k)
	}
}

func (a *App) plLoad(st *plState) {
	client, ctx := a.client, a.ctx
	if client == nil {
		return
	}
	go func() {
		list, err := client.PLList(ctx)
		path, _ := client.PLPath(ctx)
		a.update(func() {
			if err == nil {
				st.plugins = list
			}
			st.loaded = true
			st.path = path
			a.plLoadUpdates(st, false)
		})
	}()
	if !st.sockOn {
		// settingsSyncClient: plugin_updates_available from the periodic
		// checker or another window.
		st.sockOn = true
		sock := &api.Socket{URL: client.WSURL("/ws/settings")}
		sock.OnEvent = func(ev api.Event) {
			if ev.Type != "plugin_updates_available" {
				return
			}
			var ups []api.PLUpdate
			if json.Unmarshal(ev.Data, &ups) == nil {
				a.update(func() { st.updates = ups })
			}
		}
		go sock.Run(ctx)
	}
}

// plLoadUpdates is the 'plugin-updates' SWR: asked once there are
// plugins, again when forced.
func (a *App) plLoadUpdates(st *plState, force bool) {
	if len(st.plugins) == 0 || (st.updatesAsked && !force) {
		return
	}
	st.updatesAsked = true
	client, ctx := a.client, a.ctx
	go func() {
		ups, err := client.PLUpdates(ctx)
		if err == nil {
			a.update(func() { st.updates = ups })
		}
	}()
}

func (a *App) plLoadMarket(st *plState) {
	st.mkAsked, st.mkLoading = true, true
	ctx := a.ctx
	go func() {
		list, err := api.PLRegistry(ctx, plRegistryHTTP)
		a.update(func() {
			st.mkLoading = false
			if err != nil {
				st.mkErr = d6ErrText(err)
				return
			}
			st.mkErr = ""
			st.market = list
		})
	}()
}

func plReplace(st *plState, p api.PLPlugin) {
	for i := range st.plugins {
		if st.plugins[i].ID == p.ID {
			st.plugins[i] = p
		}
	}
}

func (a *App) plReloadList(st *plState, then func()) {
	client, ctx := a.client, a.ctx
	go func() {
		list, err := client.PLList(ctx)
		a.update(func() {
			if err == nil {
				st.plugins = list
				a.plLoadUpdates(st, false)
			}
			if then != nil {
				then()
			}
		})
	}()
}

// plCreateWithAI opens a fresh chat pre-filled with a prompt that invokes the
// bundled plugin-creator skill, then closes Settings and brings the main
// window forward so the user can describe the plugin they want to build.
func (a *App) plCreateWithAI() {
	prompt := g4T("settings.plugins.createWithAIPrompt",
		"Use the plugin-creator skill to guide me step by step through creating a custom Alma plugin.")
	if a.draft == nil {
		a.draft = map[string]string{}
	}
	a.menusNewChatLink(prompt)
	a.closeSettings()
	a.rcRoot().menusShowWindow()
}

func (a *App) plToggle(st *plState, id string, on bool) {
	if st.toggling[id] {
		return
	}
	plSet(&st.toggling, id, true)
	client, ctx := a.client, a.ctx
	go func() {
		p, err := client.PLSetEnabled(ctx, id, on)
		a.update(func() {
			plSet(&st.toggling, id, false)
			if err == nil {
				plReplace(st, p)
			}
		})
	}()
}

func (a *App) plTogglePerm(st *plState, id, perm string, granted bool) {
	key := id + ":" + perm
	if st.permBusy[key] {
		return
	}
	plSet(&st.permBusy, key, true)
	status := "granted"
	if granted {
		status = "denied"
	}
	client, ctx := a.client, a.ctx
	go func() {
		_ = client.PLPutPermission(ctx, id, perm, status)
		a.update(func() { a.plReloadList(st, func() { plSet(&st.permBusy, key, false) }) })
	}()
}

func (a *App) plDelete(st *plState) {
	if st.deleting {
		return
	}
	st.deleting = true
	id := st.delP.ID
	client, ctx := a.client, a.ctx
	go func() {
		err := client.PLUninstall(ctx, id)
		a.update(func() {
			if err == nil {
				out := st.plugins[:0:0]
				for _, p := range st.plugins {
					if p.ID != id {
						out = append(out, p)
					}
				}
				st.plugins = out
			}
			st.deleting = false
			st.del.open = false
		})
	}()
}

func (a *App) plRefresh(st *plState) {
	if st.refreshing {
		return
	}
	st.refreshing = true
	client, ctx := a.client, a.ctx
	a.plLoadMarket(st)
	go func() {
		list, err := client.PLRefresh(ctx)
		var ups []api.PLUpdate
		var uerr error = errSkip
		if err == nil && len(list) > 0 {
			ups, uerr = client.PLUpdates(ctx)
		}
		a.update(func() {
			st.refreshing = false
			if err == nil {
				st.plugins = list
			}
			if uerr == nil {
				st.updates, st.updatesAsked = ups, true
			}
		})
		// Plugins may have registered or dropped providers.
		time.Sleep(500 * time.Millisecond)
		a.update(func() {
			a.sw.providersAsked = false
			a.sw.loadProviders(a)
		})
	}()
}

type plSkipErr struct{}

func (plSkipErr) Error() string { return "skipped" }

var errSkip error = plSkipErr{}

func (a *App) plUpdate(st *plState, id string, done func()) {
	plSet(&st.updating, id, true)
	client, ctx := a.client, a.ctx
	go func() {
		_ = client.PLUpdate(ctx, id)
		list, lerr := client.PLList(ctx)
		ups, uerr := client.PLUpdates(ctx)
		a.update(func() {
			plSet(&st.updating, id, false)
			if lerr == nil {
				st.plugins = list
			}
			if uerr == nil {
				st.updates = ups
			}
			if done != nil {
				done()
			}
		})
	}()
}

// plUpdateAll updates one plugin after another: each update reloads
// plugins in the main process, and concurrent reloads would race.
func (a *App) plUpdateAll(st *plState) {
	ids := make([]string, 0, len(st.updates))
	for _, u := range st.updates {
		ids = append(ids, u.PluginID)
	}
	var next func(i int)
	next = func(i int) {
		if i < len(ids) {
			a.plUpdate(st, ids[i], func() { next(i + 1) })
		}
	}
	next(0)
}

func (a *App) plOpenInstall(st *plState) {
	st.instInput, st.instErr, st.instSrc = "", "", "url"
	st.inst.open = true
}

func (a *App) plInstall(st *plState) {
	in := strings.TrimSpace(st.instInput)
	if in == "" {
		st.instErr = g4T("settings.plugins.installErrorEmpty", "Please enter a valid source")
		return
	}
	if st.instBusy {
		return
	}
	st.instBusy, st.instErr = true, ""
	src := st.instSrc
	client, ctx := a.client, a.ctx
	go func() {
		_, err := client.PLInstall(ctx, in, src)
		var list []api.PLPlugin
		var lerr error = errSkip
		if err == nil {
			list, lerr = client.PLList(ctx)
		}
		a.update(func() {
			st.instBusy = false
			if err != nil {
				st.instErr = plErrText(err, g4T("settings.plugins.installErrorUnknown", "Failed to install plugin"))
				return
			}
			if lerr == nil {
				st.plugins = list
				a.plLoadUpdates(st, false)
			}
			st.inst.open = false
			st.instInput = ""
		})
	}()
}

func (a *App) plInstallMarket(st *plState, m api.PLMarket) {
	if st.installing[m.ID] {
		return
	}
	plSet(&st.installing, m.ID, true)
	st.mkInstErr = ""
	client, ctx := a.client, a.ctx
	go func() {
		_, err := client.PLInstall(ctx, m.Repository+"/tree/main/"+m.Path, "marketplace")
		var list []api.PLPlugin
		var lerr error = errSkip
		if err == nil {
			list, lerr = client.PLList(ctx)
		}
		a.update(func() {
			plSet(&st.installing, m.ID, false)
			if err != nil {
				st.mkInstErr, st.mkInstID = plErrText(err, "?"), m.ID
				return
			}
			if lerr == nil {
				st.plugins = list
				a.plLoadUpdates(st, false)
			}
		})
	}()
}

// plErrText is err.message as the API client's thrown Error carries it.
func plErrText(err error, fallback string) string {
	if err == nil {
		return fallback
	}
	if s := d6ErrText(err); s != "" {
		return s
	}
	return fallback
}

func (a *App) plOpenConfig(st *plState, p api.PLPlugin) {
	st.cfgP = p
	st.cfgVals = map[string]any{}
	for k, v := range p.Settings {
		st.cfgVals[k] = v
	}
	st.cfgText, st.cfgFocus = map[string]string{}, map[string]bool{}
	st.cfgErr = ""
	st.cfg.open = true
}

func (a *App) plSaveConfig(st *plState) {
	if st.cfgSaving {
		return
	}
	st.cfgSaving, st.cfgErr = true, ""
	id := st.cfgP.ID
	vals := map[string]any{}
	for k, v := range st.cfgVals {
		vals[k] = v
	}
	client, ctx := a.client, a.ctx
	go func() {
		err := client.PLPutSettings(ctx, id, vals)
		var list []api.PLPlugin
		var lerr error = errSkip
		if err == nil {
			list, lerr = client.PLList(ctx)
		}
		a.update(func() {
			st.cfgSaving = false
			if err != nil {
				st.cfgErr = plErrText(err, g4T("settings.plugins.configSaveError", "Failed to save settings"))
				return
			}
			if lerr == nil {
				st.plugins = list
			}
			st.cfg.open = false
		})
	}()
}

// ---- derived ----

func plIsProvider(p api.PLPlugin) bool {
	if plHas(p.Type, "provider") {
		return true
	}
	return p.Manifest.Contributes != nil && len(p.Manifest.Contributes.Providers) > 0
}

func plHas(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func plMatchInstalled(cat string, p api.PLPlugin) bool {
	switch cat {
	case "", "all":
		return true
	case "provider":
		return plIsProvider(p)
	}
	return plHas(p.Type, cat)
}

func plMatchMarket(cat, q string, m api.PLMarket) bool {
	if cat != "" && cat != "all" && !plHas(m.Type, cat) {
		return false
	}
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return true
	}
	if strings.Contains(strings.ToLower(m.Name), q) || strings.Contains(strings.ToLower(m.Description), q) {
		return true
	}
	for _, t := range m.Tags {
		if strings.Contains(strings.ToLower(t), q) {
			return true
		}
	}
	return false
}

// plCategoryOrder is CATEGORY_ORDER.
var plCategoryOrder = []string{"provider", "tool", "ui", "theme", "transform", "integration", "composite"}

var plCategoryLabels = map[string][2]string{
	"all":         {"settings.plugins.categoryAll", "All"},
	"provider":    {"settings.plugins.categoryProvider", "Providers"},
	"tool":        {"settings.plugins.categoryTool", "Tools"},
	"ui":          {"settings.plugins.categoryUi", "Interface"},
	"theme":       {"settings.plugins.categoryTheme", "Themes"},
	"transform":   {"settings.plugins.categoryTransform", "Transforms"},
	"integration": {"settings.plugins.categoryIntegration", "Integrations"},
	"composite":   {"settings.plugins.categoryComposite", "Composite"},
}

func plCategoryLabel(cat string) string {
	if l, ok := plCategoryLabels[cat]; ok {
		return g4T(l[0], l[1])
	}
	return cat
}

func plCategories(st *plState) []string {
	present := map[string]bool{}
	for _, p := range st.plugins {
		for _, t := range p.Type {
			present[t] = true
		}
	}
	for _, m := range st.market {
		for _, t := range m.Type {
			present[t] = true
		}
	}
	out := []string{"all"}
	for _, t := range plCategoryOrder {
		if present[t] {
			out = append(out, t)
		}
	}
	return out
}

func plUpdateFor(st *plState, id string) *api.PLUpdate {
	for i := range st.updates {
		if st.updates[i].PluginID == id {
			return &st.updates[i]
		}
	}
	return nil
}

func plInstalled(st *plState, id string) bool {
	for _, p := range st.plugins {
		if p.ID == id {
			return true
		}
	}
	return false
}

// plConfigLabel is the dialog's label: "promptEnhancer.maxItems" →
// "Max Items".
func plConfigLabel(key string) string {
	name := key
	if i := strings.LastIndex(key, "."); i >= 0 && i < len(key)-1 {
		name = key[i+1:]
	}
	if name == "" {
		return key
	}
	var b strings.Builder
	for i, r := range name {
		if i == 0 {
			b.WriteString(strings.ToUpper(string(r)))
			continue
		}
		if r >= 'A' && r <= 'Z' {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func plCap(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
