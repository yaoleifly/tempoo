package app

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// MCPSettings.tsx and src/components/mcp/*: the state and the actions
// behind the installed servers, the marketplace and the Install, Add Server,
// Edit, Delete and Resources dialogs. The view is in settings_mcp_view.go,
// the dialogs in settings_mcp_dialogs.go.

func init() { settingsPages["mcp"] = (*App).settingsMCP }

type mcState struct {
	asked, loaded bool
	sockOn        bool

	// useMCPServers
	servers      []api.MCServer
	reconnecting map[string]bool
	// The connected servers' tools, and the cards showing theirs
	// (Discord: xinmm).
	tools     []api.CmpMCPTool
	toolsOpen map[string]bool

	// useMCPMarketplace
	mkLoading, mkValidating bool
	mkErr                   string
	market                  []api.MCRegistryServer
	search                  string
	category                string // "" = all

	// useMCPClientResources
	resources []api.MCResource
	resLoaded bool // its first fetch is back (the viewer's spinner)

	// MCPInstallDialog
	inst       g4Dlg
	instS      api.MCRegistryServer
	instMethod int
	instParams map[string]string
	instBusy   bool
	instMore   bool // Advanced is open
	instErr    string

	// MCPAddServerDialog and MCPServerEditDialog share the form.
	add, edit g4Dlg
	form      mcForm
	editID    string
	clipErr   string

	// Delete AlertDialog
	del      g4Dlg
	delS     api.MCServer
	deleting bool

	// MCPResourceViewer
	res        g4Dlg
	resSel     string // resource id
	resContent *api.MCResourceContent
	resLoading bool
	resErr     string
	resCopied  time.Time
}

// mcForm is the Add / Edit dialogs' fields.
type mcForm struct {
	remote             bool
	name, desc         string
	command, args, env string
	url, headers       string
	transport          string // streamable-http | sse
	oauth              bool
	more               bool // Advanced is open
	saving             bool
	err                string
}

func mcErrMsg(err error, fallback string) string {
	var ae *api.Error
	if errors.As(err, &ae) && ae.Message != "" {
		return ae.Message
	}
	if err != nil && err.Error() != "" {
		return err.Error()
	}
	return fallback
}

func (a *App) mcLoad(st *mcState) {
	client, ctx := a.client, a.ctx
	if client == nil {
		return
	}
	a.mcLoadServers(st)
	a.mcLoadMarket(st)
	a.mcLoadResources(st)
	if !st.sockOn {
		// useMCPClientResources: resources_list_changed revalidates.
		st.sockOn = true
		sock := &api.Socket{URL: client.WSURL("/ws/mcp-resources")}
		sock.OnEvent = func(ev api.Event) {
			if ev.Type == "resources_list_changed" {
				a.update(func() { a.mcLoadResources(st) })
			}
			if ev.Type == "resource_updated" {
				// useMCPResourceContent: the open resource revalidates.
				var d struct {
					ServerName string `json:"serverName"`
					URI        string `json:"uri"`
				}
				if json.Unmarshal(ev.Data, &d) == nil {
					a.update(func() { a.a2MCResourceUpdated(st, d.ServerName, d.URI) })
				}
			}
		}
		go sock.Run(ctx)
	}
}

func (a *App) mcLoadServers(st *mcState) {
	client, ctx := a.client, a.ctx
	go func() {
		list, err := client.MCList(ctx)
		tools, terr := client.CmpMCPTools(ctx)
		a.update(func() {
			if err == nil {
				st.servers = list
			}
			if terr == nil {
				st.tools = tools
			}
			st.loaded = true
		})
	}()
}

func (a *App) mcLoadResources(st *mcState) {
	client, ctx := a.client, a.ctx
	go func() {
		list, err := client.MCResources(ctx)
		a.update(func() {
			st.resLoaded = true
			if err == nil {
				st.resources = list
			}
		})
	}()
}

// mcLoadMarket is the '/api/mcp-marketplace' SWR (and its mutate).
func (a *App) mcLoadMarket(st *mcState) {
	if st.mkValidating {
		return
	}
	client, ctx := a.client, a.ctx
	st.mkValidating = true
	st.mkLoading = len(st.market) == 0
	go func() {
		list, err := client.MCMarketplace(ctx)
		a.update(func() {
			st.mkValidating, st.mkLoading = false, false
			if err != nil {
				st.mkErr = mcErrMsg(err, "")
				return
			}
			st.mkErr = ""
			st.market = list
		})
	}()
}

// mcCategories is the sorted set of the registry's categories.
func mcCategories(st *mcState) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range st.market {
		if s.Category != "" && !seen[s.Category] {
			seen[s.Category] = true
			out = append(out, s.Category)
		}
	}
	sort.Strings(out)
	return out
}

// mcFiltered is useMCPMarketplace's filteredServers: by category and
// search, featured first, then verified, then by name.
func mcFiltered(st *mcState) []api.MCRegistryServer {
	q := strings.ToLower(strings.TrimSpace(st.search))
	var out []api.MCRegistryServer
	for _, s := range st.market {
		if st.category != "" && s.Category != st.category {
			continue
		}
		if q != "" {
			hit := strings.Contains(strings.ToLower(s.Name), q) || strings.Contains(strings.ToLower(s.Description), q) ||
				strings.Contains(strings.ToLower(s.Author), q)
			for _, t := range s.Tags {
				hit = hit || strings.Contains(strings.ToLower(t), q)
			}
			if !hit {
				continue
			}
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool {
		x, y := out[i], out[j]
		if x.Featured != y.Featured {
			return x.Featured
		}
		if x.Verified != y.Verified {
			return x.Verified
		}
		return strings.Compare(x.Name, y.Name) < 0
	})
	return out
}

func mcInstalled(st *mcState, name string) bool {
	for _, s := range st.servers {
		if s.Name == name {
			return true
		}
	}
	return false
}

// mcPollStatus is createMCPServer's poll: every 2s, up to 20 times, while
// the new server is still connecting.
func (a *App) mcPollStatus(st *mcState, name string, left int) {
	if left <= 0 {
		return
	}
	client, ctx := a.client, a.ctx
	go func() {
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
			return
		}
		list, err := client.MCList(ctx)
		if err != nil {
			return
		}
		tools, terr := client.CmpMCPTools(ctx)
		a.update(func() {
			st.servers = list
			if terr == nil {
				st.tools = tools
			}
			for _, s := range list {
				if s.Name == name && s.Status == "connecting" {
					a.mcPollStatus(st, name, left-1)
				}
			}
		})
	}()
}

// mcCreate is useMCPServers.createMCPServer; done runs on the UI thread.
func (a *App) mcCreate(st *mcState, in api.MCInput, done func(error)) {
	client, ctx := a.client, a.ctx
	go func() {
		s, err := client.MCCreate(ctx, in)
		a.update(func() {
			if err == nil {
				st.servers = append(st.servers, s)
				a.mcPollStatus(st, s.Name, 20)
				a.mcLoadServers(st)
			}
			done(err)
		})
	}()
}

func (a *App) mcReconnect(st *mcState, name string) {
	if st.reconnecting == nil {
		st.reconnecting = map[string]bool{}
	}
	st.reconnecting[name] = true
	client, ctx := a.client, a.ctx
	go func() {
		_ = client.MCReconnect(ctx, name)
		list, err := client.MCList(ctx)
		a.update(func() {
			if err == nil {
				st.servers = list
			}
			delete(st.reconnecting, name)
		})
	}()
}

func (a *App) mcDelete(st *mcState) {
	st.deleting = true
	id := st.delS.ID
	client, ctx := a.client, a.ctx
	go func() {
		err := client.MCDelete(ctx, id)
		a.update(func() {
			st.deleting = false
			st.del.open = false
			if err == nil {
				out := st.servers[:0:0]
				for _, s := range st.servers {
					if s.ID != id {
						out = append(out, s)
					}
				}
				st.servers = out
			}
		})
	}()
}

// ---- Install dialog ----

func (a *App) mcOpenInstall(st *mcState, s api.MCRegistryServer) {
	st.instS = s
	st.instMethod = 0
	st.instParams = map[string]string{}
	st.instErr = ""
	st.instBusy, st.instMore = false, false
	st.inst.open = true
}

func (st *mcState) mcMethod() *api.MCMethod {
	if st.instMethod < len(st.instS.Installations) {
		return &st.instS.Installations[st.instMethod]
	}
	return nil
}

func mcParamKey(p api.MCParam) string {
	if p.Key != "" {
		return p.Key
	}
	return p.Name
}

// mcInstall is handleInstall: ${KEY} substituted into the command, args
// and env, or the url and headers.
func (a *App) mcInstall(st *mcState) {
	m := st.mcMethod()
	if m == nil || m.Config == nil || (!m.Config.IsStdio() && !m.Config.IsRemote()) {
		return
	}
	sub := func(s string) string {
		for k, v := range st.instParams {
			s = strings.Replace(s, "${"+k+"}", v, 1)
		}
		return s
	}
	var cfg api.MCConfig
	if m.Config.IsStdio() {
		cfg.Command = sub(m.Config.Command)
		for _, x := range m.Config.Args {
			cfg.Args = append(cfg.Args, sub(x))
		}
		if m.Config.Env != nil {
			cfg.Env = map[string]string{}
			for k, v := range m.Config.Env {
				cfg.Env[k] = sub(v)
			}
		}
	} else {
		cfg.URL = sub(m.Config.URL)
		if m.Config.Headers != nil {
			cfg.Headers = map[string]string{}
			for k, v := range m.Config.Headers {
				cfg.Headers[k] = sub(v)
			}
		}
	}
	on := true
	st.instBusy, st.instErr = true, ""
	a.mcCreate(st, api.MCInput{RegistryID: st.instS.ID, Name: st.instS.Name, Description: st.instS.Description, Config: &cfg, Enabled: &on},
		func(err error) {
			st.instBusy = false
			if err != nil {
				st.instErr = mcErrMsg(err, "Installation failed")
				return
			}
			st.inst.open = false
		})
}

// ---- Add / Edit dialogs ----

func (a *App) mcOpenAdd(st *mcState) {
	st.form = mcForm{transport: "streamable-http"}
	st.clipErr = ""
	st.add.open = true
}

func (a *App) mcOpenEdit(st *mcState, s api.MCServer) {
	f := mcForm{name: s.Name, desc: s.Description, transport: "streamable-http", remote: !s.Config.IsStdio()}
	if s.Config.IsStdio() {
		f.command = s.Config.Command
		f.args = strings.Join(s.Config.Args, " ")
		f.env = mcJoinPairs(s.Config.Env, "=")
	} else {
		f.url = s.Config.URL
		f.headers = mcJoinPairs(s.Config.Headers, ": ")
		if s.Config.Transport != "" {
			f.transport = s.Config.Transport
		}
	}
	st.form = f
	st.editID = s.ID
	st.edit.open = true
}

func mcJoinPairs(m map[string]string, sep string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+sep+m[k])
	}
	return strings.Join(lines, "\n")
}

// mcConfig builds the config the form describes (handleSave).
func (f *mcForm) mcConfig() api.MCConfig {
	if !f.remote {
		env := map[string]string{}
		for _, line := range strings.Split(f.env, "\n") {
			parts := strings.Split(line, "=")
			if parts[0] != "" && len(parts) > 1 {
				env[strings.TrimSpace(parts[0])] = strings.TrimSpace(strings.Join(parts[1:], "="))
			}
		}
		cfg := api.MCConfig{Command: strings.TrimSpace(f.command)}
		if a := strings.TrimSpace(f.args); a != "" {
			cfg.Args = strings.Fields(a)
		}
		if len(env) > 0 {
			cfg.Env = env
		}
		return cfg
	}
	hdr := map[string]string{}
	for _, line := range strings.Split(f.headers, "\n") {
		if i := strings.Index(line, ":"); i > 0 {
			k, v := strings.TrimSpace(line[:i]), strings.TrimSpace(line[i+1:])
			if k != "" && v != "" {
				hdr[k] = v
			}
		}
	}
	cfg := api.MCConfig{URL: strings.TrimSpace(f.url), Transport: f.transport}
	if len(hdr) > 0 {
		cfg.Headers = hdr
	}
	return cfg
}

func (f *mcForm) mcValid() bool {
	if strings.TrimSpace(f.name) == "" {
		return false
	}
	if f.remote {
		// A server that requires OAuth needs it completed first (br_oa_mcp.go).
		return strings.TrimSpace(f.url) != "" && (!f.oauth || brOaMCPCompleted(f))
	}
	return strings.TrimSpace(f.command) != ""
}

func (a *App) mcSave(st *mcState, edit bool) {
	f := &st.form
	T := g4T
	if !f.mcValid() {
		f.err = T("settings.mcp.requiredFieldsError", "Name and command/URL are required")
		return
	}
	f.saving, f.err = true, ""
	cfg := f.mcConfig()
	in := api.MCInput{Name: strings.TrimSpace(f.name), Description: strings.TrimSpace(f.desc), Config: &cfg}
	if !edit {
		on := true
		in.Enabled = &on
		a.mcCreate(st, in, func(err error) {
			f.saving = false
			if err != nil {
				f.err = mcErrMsg(err, T("settings.mcp.failedAddServer", "Failed to add server"))
				return
			}
			st.add.open = false
		})
		return
	}
	client, ctx, id := a.client, a.ctx, st.editID
	go func() {
		s, err := client.MCUpdate(ctx, id, in)
		a.update(func() {
			f.saving = false
			if err != nil {
				f.err = mcErrMsg(err, T("settings.mcp.failedSave", "Failed to save"))
				return
			}
			for i := range st.servers {
				if st.servers[i].ID == id {
					st.servers[i] = s
				}
			}
			st.edit.open = false
		})
	}()
}

// mcFromClipboard is handleFromClipboard: the Claude Desktop
// {"mcpServers": {...}} form or a bare {command} / {url} config.
func (st *mcState) mcFromClipboard(text string) {
	T := g4T
	bad := T("settings.mcp.invalidClipboardJson", "Invalid MCP server JSON in clipboard")
	var j map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &j) != nil {
		st.clipErr = bad
		return
	}
	f := &st.form
	apply := func(name string, raw json.RawMessage) bool {
		var cfg struct {
			Command string            `json:"command"`
			Args    []any             `json:"args"`
			Env     map[string]string `json:"env"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		}
		if json.Unmarshal(raw, &cfg) != nil {
			return false
		}
		switch {
		case cfg.URL != "":
			f.remote, f.name, f.url = true, name, cfg.URL
			if cfg.Headers != nil {
				f.headers = mcJoinPairs(cfg.Headers, ": ")
			}
		case cfg.Command != "":
			f.remote, f.name, f.command = false, name, cfg.Command
			if cfg.Args != nil {
				var parts []string
				for _, x := range cfg.Args {
					b, _ := json.Marshal(x)
					var s string
					if json.Unmarshal(b, &s) != nil {
						s = string(b)
					}
					parts = append(parts, s)
				}
				f.args = strings.Join(parts, " ")
			}
			if cfg.Env != nil {
				f.env = mcJoinPairs(cfg.Env, "=")
			}
		default:
			return false
		}
		return true
	}
	if raw, ok := j["mcpServers"]; ok {
		var servers map[string]json.RawMessage
		if json.Unmarshal(raw, &servers) == nil && len(servers) > 0 {
			// Object.keys order: the first key as written.
			name := mcFirstKey(raw)
			apply(name, servers[name])
			st.clipErr = ""
			return
		}
	}
	name := f.name
	if name == "" {
		name = "MCP Server"
	}
	if apply(name, json.RawMessage(text)) {
		st.clipErr = ""
		return
	}
	st.clipErr = bad
}

// mcFirstKey returns an object's first key in source order.
func mcFirstKey(raw json.RawMessage) string {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return ""
	}
	if t, err := dec.Token(); err == nil {
		if s, ok := t.(string); ok {
			return s
		}
	}
	return ""
}

// ---- Resource viewer ----

func (a *App) mcSelectResource(st *mcState, r api.MCResource) {
	st.resSel = r.ID
	st.resContent, st.resErr, st.resLoading = nil, "", true
	client, ctx := a.client, a.ctx
	go func() {
		c, err := client.MCReadResource(ctx, r.ServerName, r.URI)
		a.update(func() {
			if st.resSel != r.ID {
				return
			}
			st.resLoading = false
			if err != nil {
				st.resErr = mcErrMsg(err, "")
				return
			}
			st.resContent = &c
		})
	}()
}
