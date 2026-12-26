// Package agentplugins reads Agent Plugins 1.0 (agent-plugins.org): a folder
// with a plugin.json, skills in skills/<name>/SKILL.md and MCP servers in
// mcp.json. Alma looks for them in ~/.agents/plugins/<plugin>/, the spec's
// own example place, so a plugin installed there for any agent works here
// too (Discord: xsw). electron/agentPlugins.ts is the same in Node.
package agentplugins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Plugin is one plugin folder whose plugin.json is valid.
type Plugin struct {
	Name string
	Root string
}

// Dir is ~/.agents/plugins.
func Dir(home string) string { return filepath.Join(home, ".agents", "plugins") }

// DataDir is the plugin's ${PLUGIN_DATA}: ~/.agents/plugins/data/<name>.
func DataDir(home, name string) string { return filepath.Join(Dir(home), "data", name) }

var nameRe = lazyre.New(`^[a-z0-9]([a-z0-9.-]{0,62}[a-z0-9])?$`)

// ValidName is the spec's plugin name: 1–64 of a-z 0-9 - ., alphanumeric at
// both ends, no "--" or "..".
func ValidName(s string) bool {
	return nameRe.MatchString(s) && !strings.Contains(s, "--") && !strings.Contains(s, "..")
}

const schemaPrefix = "https://agent-plugins.org/schemas/"

// List is every plugin under ~/.agents/plugins, in folder-name order. A
// folder whose plugin.json is missing, unparseable, without the spec's
// $schema or with a bad name is not a plugin.
func List(home string) []Plugin {
	entries, err := os.ReadDir(Dir(home))
	if err != nil {
		return nil
	}
	var out []Plugin
	seen := map[string]bool{}
	for _, e := range entries {
		root := filepath.Join(Dir(home), e.Name())
		if st, err := os.Stat(root); err != nil || !st.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, "plugin.json"))
		if err != nil {
			continue
		}
		var m struct {
			Schema any `json:"$schema"`
			Name   any `json:"name"`
		}
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		schema, _ := m.Schema.(string)
		name, _ := m.Name.(string)
		if !strings.HasPrefix(schema, schemaPrefix) || !ValidName(name) || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, Plugin{Name: name, Root: root})
	}
	return out
}

// SkillDirs is each plugin's skills/ folder that exists.
func SkillDirs(home string) []string {
	var out []string
	for _, p := range List(home) {
		d := filepath.Join(p.Root, "skills")
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			out = append(out, d)
		}
	}
	return out
}

// ServerName is the name an MCP server of a plugin gets in Alma: the plugin's
// name when the server is named the same, else "<plugin>-<server>".
func ServerName(plugin, server string) string {
	if server == plugin {
		return plugin
	}
	return plugin + "-" + server
}

// MCPServers is every plugin's mcp.json, as entries of Alma's mcp.json:
// stdio {command, args, env, cwd}, remote {url, headers, transport}. A "./"
// command is made absolute; ${PLUGIN_ROOT} and ${PLUGIN_DATA} are expanded in
// args, env values and cwd, and set in env. A server the spec says is invalid
// is left out.
func MCPServers(home string) *jsonx.Object {
	out := jsonx.NewObject()
	for _, p := range List(home) {
		raw, err := os.ReadFile(filepath.Join(p.Root, "mcp.json"))
		if err != nil {
			continue
		}
		var f struct {
			Servers map[string]map[string]any `json:"mcpServers"`
		}
		if json.Unmarshal(raw, &f) != nil {
			continue
		}
		keys := make([]string, 0, len(f.Servers))
		for k := range f.Servers {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if c := convert(home, p, f.Servers[k]); c != nil {
				out.Set(ServerName(p.Name, k), c)
			}
		}
	}
	return out
}

func convert(home string, p Plugin, s map[string]any) *jsonx.Object {
	if s == nil {
		return nil
	}
	typ, _ := s["type"].(string)
	switch typ {
	case "stdio":
		cmd, _ := s["command"].(string)
		if cmd == "" {
			return nil
		}
		data := DataDir(home, p.Name)
		expand := strings.NewReplacer("${PLUGIN_ROOT}", p.Root, "${PLUGIN_DATA}", data).Replace
		if strings.HasPrefix(cmd, "./") {
			cmd = filepath.Join(p.Root, filepath.FromSlash(cmd[2:]))
		}
		o := jsonx.NewObject()
		o.Set("command", cmd)
		args := []any{}
		if a, ok := s["args"].([]any); ok {
			for _, v := range a {
				str, ok := v.(string)
				if !ok {
					return nil
				}
				args = append(args, expand(str))
			}
		}
		o.Set("args", args)
		env := jsonx.NewObject()
		if e, ok := s["env"].(map[string]any); ok {
			ks := make([]string, 0, len(e))
			for k := range e {
				ks = append(ks, k)
			}
			sort.Strings(ks)
			for _, k := range ks {
				str, ok := e[k].(string)
				if !ok || k == "PLUGIN_ROOT" || k == "PLUGIN_DATA" {
					return nil
				}
				env.Set(k, expand(str))
			}
		}
		env.Set("PLUGIN_ROOT", p.Root)
		env.Set("PLUGIN_DATA", data)
		o.Set("env", env)
		cwd := p.Root
		if c, ok := s["cwd"].(string); ok && c != "" {
			cwd = expand(c)
			if !filepath.IsAbs(cwd) {
				cwd = filepath.Join(p.Root, cwd)
			}
		}
		o.Set("cwd", cwd)
		_ = os.MkdirAll(data, 0o755)
		return o
	case "streamable-http", "sse":
		url, _ := s["url"].(string)
		if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
			return nil
		}
		o := jsonx.NewObject()
		o.Set("url", url)
		if h, ok := s["headers"].(map[string]any); ok {
			hs := jsonx.NewObject()
			ks := make([]string, 0, len(h))
			for k := range h {
				ks = append(ks, k)
			}
			sort.Strings(ks)
			for _, k := range ks {
				if str, ok := h[k].(string); ok {
					hs.Set(k, str)
				}
			}
			o.Set("headers", hs)
		}
		o.Set("transport", typ)
		return o
	}
	return nil
}

// Merge is the servers Alma starts: mcp.json's own, then each plugin server
// whose name mcp.json does not use (the user's entry wins).
func Merge(servers *jsonx.Object, home string) *jsonx.Object {
	plugins := MCPServers(home)
	if len(plugins.Keys()) == 0 {
		return servers
	}
	out := jsonx.NewObject()
	if servers != nil {
		for _, k := range servers.Keys() {
			out.Set(k, servers.Val(k))
		}
	}
	for _, k := range plugins.Keys() {
		if _, ok := out.Get(k); !ok {
			out.Set(k, plugins.Val(k))
		}
	}
	return out
}
