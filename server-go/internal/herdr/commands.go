package herdr

// B62: GET /api/herdr/commands — listAgentCommands in
// electron/herdr/commands.ts, read here. Only the pane's folder comes from
// Node (the hub's snapshot); the walk, the frontmatter and the order are Go's.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/workspaces"
)

const (
	maxCommandEntries = 400
	maxCommandHead    = 8 * 1024
)

// agentCommand is AgentCommand.
type agentCommand struct {
	name, description, hint, source string
}

type namedFile struct{ name, file string }

// commandHead is head(): the first 8 KB as Buffer.toString('utf8'), "" when
// the file cannot be read.
func commandHead(file string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, maxCommandHead)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return ""
	}
	return workspaces.DecodeUTF8(buf[:n])
}

// jsLineTerminator is what JS `.` does not match.
func jsLineTerminator(r rune) bool { return r == '\n' || r == '\r' || r == 0x2028 || r == 0x2029 }

// splitLines is s.split(/\r?\n/).
func splitLines(s string) []string {
	parts := strings.Split(s, "\n")
	for i := 0; i < len(parts)-1; i++ {
		parts[i] = strings.TrimSuffix(parts[i], "\r")
	}
	return parts
}

// frontmatter is /^---\r?\n([\s\S]*?)\r?\n---\r?\n?/: the group and the
// match's length.
func frontmatter(text string) (group string, length int, ok bool) {
	var start int
	switch {
	case strings.HasPrefix(text, "---\n"):
		start = 4
	case strings.HasPrefix(text, "---\r\n"):
		start = 5
	default:
		return "", 0, false
	}
	for i := start; i < len(text); i++ {
		var end int
		switch {
		case strings.HasPrefix(text[i:], "\r\n---"):
			end = i + 5
		case strings.HasPrefix(text[i:], "\n---"):
			end = i + 4
		default:
			continue
		}
		if strings.HasPrefix(text[end:], "\r") {
			end++
		}
		if strings.HasPrefix(text[end:], "\n") {
			end++
		}
		return text[start:i], end, true
	}
	return "", 0, false
}

var fieldKey = lazyre.New(`^[A-Za-z][A-Za-z0-9_-]*:`)

// fieldLine is /^([A-Za-z][\w-]*):\s*(.*)$/ on one line.
func fieldLine(line string) (key, value string, ok bool) {
	k := fieldKey.FindString(line)
	if k == "" {
		return "", "", false
	}
	rest := strings.TrimLeftFunc(line[len(k):], jsonx.IsJSSpace)
	if strings.IndexFunc(rest, jsLineTerminator) >= 0 {
		return "", "", false
	}
	return k[:len(k)-1], rest, true
}

// unquote is s.trim().replace(/^(['"])(.*)\1$/, '$2').
func unquote(s string) string {
	s = jsonx.TrimJS(s)
	if len(s) >= 2 && (s[0] == '\'' || s[0] == '"') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

// utf16Prefix is s.slice(0, n); ok=false when the cut splits a surrogate
// pair (a lone surrogate Go does not carry).
func utf16Prefix(s string, n int) (string, bool) {
	units := 0
	for i, r := range s {
		w := 1
		if r >= 0x10000 {
			w = 2
		}
		if units+w > n {
			return s[:i], units == n
		}
		units += w
	}
	return s, true
}

// describeCommand is describeCommand in commands.ts.
func describeCommand(text string) (name, description, hint string, ok bool) {
	body := text
	fields := map[string]string{}
	if group, n, found := frontmatter(text); found {
		body = text[n:]
		for _, line := range splitLines(group) {
			k, v, m := fieldLine(line)
			if m && v != "" && v[0] != '|' && v[0] != '>' {
				fields[strings.ToLower(k)] = unquote(v)
			}
		}
	}
	desc, has := fields["description"]
	if !has {
		for _, l := range splitLines(body) {
			l = jsonx.TrimJS(l)
			if l != "" && !strings.HasPrefix(l, "#") && !strings.HasPrefix(l, "<!--") {
				desc = l
				break
			}
		}
	}
	desc, ok = utf16Prefix(desc, 200)
	return fields["name"], desc, fields["argument-hint"], ok
}

// listCommandDir is listDir: readdirSync's entries (sorted, as libuv's
// scandir is), none when the folder cannot be read.
func listCommandDir(dir string) []os.DirEntry {
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	return es
}

func entryIsDir(dir string, e os.DirEntry) bool {
	if e.IsDir() {
		return true
	}
	// A Windows junction is ModeIrregular, not ModeSymlink, since Go 1.23.
	if e.Type()&(os.ModeSymlink|os.ModeIrregular) == 0 {
		return false
	}
	st, err := os.Stat(filepath.Join(dir, e.Name()))
	return err == nil && st.IsDir()
}

// markdownCommands is markdownCommands; ok=false for a name Go would not
// spell as Node does.
func markdownCommands(dir string, nested bool, prefix string, depth int) ([]namedFile, bool) {
	var out []namedFile
	for _, e := range listCommandDir(dir) {
		n := e.Name()
		if !utf8.ValidString(n) {
			return nil, false
		}
		if strings.HasPrefix(n, ".") {
			continue
		}
		if entryIsDir(dir, e) {
			if nested && depth < 3 {
				sub, ok := markdownCommands(filepath.Join(dir, n), nested, prefix+n+":", depth+1)
				if !ok {
					return nil, false
				}
				out = append(out, sub...)
			}
		} else if len(n) >= 3 && strings.EqualFold(n[len(n)-3:], ".md") {
			out = append(out, namedFile{prefix + n[:len(n)-3], filepath.Join(dir, n)})
		}
	}
	return out, true
}

// skillDirs is skills(): a folder each, with a SKILL.md.
func skillDirs(dir string) ([]namedFile, bool) {
	var out []namedFile
	for _, e := range listCommandDir(dir) {
		n := e.Name()
		if strings.HasPrefix(n, ".") || !entryIsDir(dir, e) {
			continue
		}
		if !utf8.ValidString(n) {
			return nil, false
		}
		f := filepath.Join(dir, n, "SKILL.md")
		if _, err := os.Stat(f); err == nil {
			out = append(out, namedFile{n, f})
		}
	}
	return out, true
}

// ancestorsToRepoTop is ancestorsToRepoTop in commands.ts: start and its
// parents, up to the first holding .git (all of them when none does).
func ancestorsToRepoTop(start string) []string {
	var chain []string
	dir, err := filepath.Abs(start)
	if err != nil {
		dir = filepath.Clean(start)
	}
	for {
		chain = append(chain, dir)
		if len(chain) >= 64 {
			return chain
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	for i, d := range chain {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return chain[:i+1]
		}
	}
	return chain
}

var skillOwnName = lazyre.New(`^[A-Za-z0-9_:.-]+$`)

// claudePlugin is a Claude Code plugin's folder and the name its commands
// and skills are typed under.
type claudePlugin struct{ dir, name string }

var pluginName = lazyre.New(`^[A-Za-z0-9_.-]+$`)

// pathWithin is within(): dir is top or inside it.
func pathWithin(dir, top string) bool {
	a, err1 := filepath.Abs(top)
	b, err2 := filepath.Abs(dir)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(a, b)
	return err == nil && (rel == "." || (!strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)))
}

// orderedObject is a JSON object's members in the file's order, as
// Object.entries gives them.
func orderedObject(raw json.RawMessage) (keys []string, values []json.RawMessage) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, nil
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return keys, values
		}
		k, _ := t.(string)
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return keys, values
		}
		keys, values = append(keys, k), append(values, v)
	}
	return keys, values
}

// claudePlugins is claudePlugins: the plugins installed in a Claude Code
// config folder and not switched off; one installed for a project counts
// only in that project (Discord: edc).
func claudePlugins(config, project string) []claudePlugin {
	b, err := os.ReadFile(filepath.Join(config, "plugins", "installed_plugins.json"))
	if err != nil {
		return nil
	}
	var installed struct {
		Plugins json.RawMessage `json:"plugins"`
	}
	if json.Unmarshal(b, &installed) != nil {
		return nil
	}
	var settings struct {
		EnabledPlugins map[string]any `json:"enabledPlugins"`
	}
	if sb, err := os.ReadFile(filepath.Join(config, "settings.json")); err == nil {
		_ = json.Unmarshal(sb, &settings)
	}
	type install struct {
		InstallPath any `json:"installPath"`
		ProjectPath any `json:"projectPath"`
	}
	var out []claudePlugin
	keys, values := orderedObject(installed.Plugins)
	for i, key := range keys {
		if v, ok := settings.EnabledPlugins[key]; ok && v == false {
			continue
		}
		var list []*install
		if json.Unmarshal(values[i], &list) != nil {
			var one *install
			if json.Unmarshal(values[i], &one) != nil {
				continue
			}
			list = []*install{one}
		}
		dir := ""
		for _, in := range list {
			if in == nil {
				continue
			}
			p, ok := in.InstallPath.(string)
			if !ok {
				continue
			}
			if pp, ok := in.ProjectPath.(string); ok && pp != "" && (project == "" || !pathWithin(project, pp)) {
				continue
			}
			dir = p
			break
		}
		if dir == "" {
			continue
		}
		name, _, _ := strings.Cut(key, "@")
		var manifest struct {
			Name any `json:"name"`
		}
		if mb, err := os.ReadFile(filepath.Join(dir, ".claude-plugin", "plugin.json")); err == nil && json.Unmarshal(mb, &manifest) == nil {
			if n, ok := manifest.Name.(string); ok && pluginName.MatchString(n) {
				name = n
			}
		}
		if pluginName.MatchString(name) {
			out = append(out, claudePlugin{dir, name})
		}
	}
	return out
}

// agyPlugin is an Antigravity CLI plugin's folder, the name its skills are
// typed under, and any manifest-declared skill paths.
type agyPlugin struct {
	dir, name string
	skills    []string
	hasSkills bool
}

// agyPlugins lists enabled Antigravity CLI plugins under <config>/plugins.
// Enablement follows agy's precedence: config.json's plugins[dirName].enabled
// overrides the plugin manifest's disabled flag (default enabled).
func agyPlugins(config string) []agyPlugin {
	pluginsDir := filepath.Join(config, "plugins")
	entries := listCommandDir(pluginsDir)
	if len(entries) == 0 {
		return nil
	}
	var cfg struct {
		Plugins map[string]json.RawMessage `json:"plugins"`
	}
	if cb, err := os.ReadFile(filepath.Join(config, "config.json")); err == nil {
		_ = json.Unmarshal(cb, &cfg)
	}
	var out []agyPlugin
	for _, e := range entries {
		dirName := e.Name()
		if strings.HasPrefix(dirName, ".") || !entryIsDir(pluginsDir, e) {
			continue
		}
		dir := filepath.Join(pluginsDir, dirName)
		var manifest struct {
			Name     any             `json:"name"`
			Disabled any             `json:"disabled"`
			Skills   json.RawMessage `json:"skills"`
		}
		for _, mf := range []string{
			filepath.Join(dir, "plugin.json"),
			filepath.Join(dir, ".antigravity-plugin", "plugin.json"),
			filepath.Join(dir, ".gemini-plugin", "plugin.json"),
			filepath.Join(dir, ".claude-plugin", "plugin.json"),
		} {
			mb, err := os.ReadFile(mf)
			if err != nil {
				continue
			}
			_ = json.Unmarshal(mb, &manifest)
			break
		}
		var enabledOverride *bool
		if raw, ok := cfg.Plugins[dirName]; ok {
			var state struct {
				Enabled *bool `json:"enabled"`
			}
			if json.Unmarshal(raw, &state) == nil {
				enabledOverride = state.Enabled
			}
		}
		if enabledOverride != nil {
			if !*enabledOverride {
				continue
			}
		} else if disabled, _ := manifest.Disabled.(bool); disabled {
			continue
		}
		name := dirName
		if n, ok := manifest.Name.(string); ok && pluginName.MatchString(n) {
			name = n
		}
		if !pluginName.MatchString(name) {
			continue
		}
		var skillPaths []string
		hasSkills := false
		if raw := bytes.TrimSpace(manifest.Skills); len(raw) > 0 && string(raw) != "null" {
			var one string
			var many []any
			switch {
			case json.Unmarshal(raw, &one) == nil:
				hasSkills = true
				if one != "" {
					skillPaths = []string{one}
				}
			case json.Unmarshal(raw, &many) == nil:
				hasSkills = true
				for _, v := range many {
					if s, ok := v.(string); ok && s != "" {
						skillPaths = append(skillPaths, s)
					}
				}
			}
		}
		out = append(out, agyPlugin{dir: dir, name: name, skills: skillPaths, hasSkills: hasSkills})
	}
	return out
}

// agyPluginSkills discovers a plugin's skills from either its manifest-declared
// paths (strictly within the plugin root) or the default <pluginDir>/skills.
func agyPluginSkills(pl agyPlugin) ([]namedFile, bool) {
	if !pl.hasSkills {
		return skillDirs(filepath.Join(pl.dir, "skills"))
	}
	realRoot, err := filepath.EvalSymlinks(pl.dir)
	if err != nil {
		realRoot = pl.dir
	}
	var out []namedFile
	for _, raw := range pl.skills {
		if filepath.IsAbs(raw) || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) {
			continue
		}
		target := filepath.Join(pl.dir, filepath.FromSlash(raw))
		if !pathWithin(target, pl.dir) {
			continue
		}
		realTarget, err := filepath.EvalSymlinks(target)
		if err != nil || !pathWithin(realTarget, realRoot) {
			continue
		}
		st, err := os.Stat(realTarget)
		if err != nil || !st.IsDir() {
			continue
		}
		f := filepath.Join(target, "SKILL.md")
		if fst, err := os.Stat(f); err == nil && !fst.IsDir() {
			name := filepath.Base(target)
			if !utf8.ValidString(name) {
				return nil, false
			}
			out = append(out, namedFile{name, f})
			continue
		}
		sub, ok := skillDirs(target)
		if !ok {
			return nil, false
		}
		out = append(out, sub...)
	}
	return out, true
}

// commandRoots is CommandRoots.
type commandRoots struct {
	home, cwd, claudeConfigDir, codexHome string
}

// listAgentCommands is listAgentCommands; ok=false when Go would not give
// Node's answer.
func listAgentCommands(agent string, roots commandRoots) ([]agentCommand, bool) {
	var found []agentCommand
	ok := true
	add := func(items []namedFile, good bool, source string, rename func(string) string) {
		if !good {
			ok = false
		}
		for _, it := range items {
			if len(found) >= maxCommandEntries {
				return
			}
			name, desc, hint, fine := describeCommand(commandHead(it.file))
			if !fine {
				ok = false
			}
			own := it.name
			if source == "skill" && name != "" && skillOwnName.MatchString(name) {
				own = name
			}
			if rename != nil {
				own = rename(own)
			}
			found = append(found, agentCommand{own, desc, hint, source})
		}
	}
	project := roots.cwd
	switch agent {
	case "claude":
		var configs []string
		for _, d := range []string{roots.claudeConfigDir, filepath.Join(roots.home, ".claude")} {
			if d != "" && !contains(configs, d) {
				configs = append(configs, d)
			}
		}
		if project != "" {
			cmds, g := markdownCommands(filepath.Join(project, ".claude", "commands"), true, "", 0)
			add(cmds, g, "command", nil)
			sk, g := skillDirs(filepath.Join(project, ".claude", "skills"))
			add(sk, g, "skill", nil)
		}
		for _, dir := range configs {
			cmds, g := markdownCommands(filepath.Join(dir, "commands"), true, "", 0)
			add(cmds, g, "command", nil)
			sk, g := skillDirs(filepath.Join(dir, "skills"))
			add(sk, g, "skill", nil)
		}
		for _, dir := range configs {
			for _, pl := range claudePlugins(dir, project) {
				under := func(n string) string { return pl.name + ":" + n }
				cmds, g := markdownCommands(filepath.Join(pl.dir, "commands"), true, "", 0)
				add(cmds, g, "command", under)
				sk, g := skillDirs(filepath.Join(pl.dir, "skills"))
				add(sk, g, "skill", under)
			}
		}
	case "codex":
		h := roots.codexHome
		if h == "" {
			h = filepath.Join(roots.home, ".codex")
		}
		cmds, g := markdownCommands(filepath.Join(h, "prompts"), false, "", 0)
		add(cmds, g, "prompt", func(n string) string { return "prompts:" + n })
	case "pi":
		skill := func(n string) string { return "skill:" + n }
		if project != "" {
			cmds, g := markdownCommands(filepath.Join(project, ".pi", "prompts"), false, "", 0)
			add(cmds, g, "prompt", nil)
			sk, g := skillDirs(filepath.Join(project, ".pi", "skills"))
			add(sk, g, "skill", skill)
		}
		cmds, g := markdownCommands(filepath.Join(roots.home, ".pi", "agent", "prompts"), false, "", 0)
		add(cmds, g, "prompt", nil)
		sk, g := skillDirs(filepath.Join(roots.home, ".pi", "agent", "skills"))
		add(sk, g, "skill", skill)
		// The shared .agents ones pi reads too: the project's and its
		// parents' up to the repository's top, then the user's (Discord:
		// earthchen).
		userAgents := filepath.Join(roots.home, ".agents", "skills")
		if project != "" {
			for _, dir := range ancestorsToRepoTop(project) {
				if shared := filepath.Join(dir, ".agents", "skills"); shared != userAgents {
					sk, g := skillDirs(shared)
					add(sk, g, "skill", skill)
				}
			}
		}
		sk, g = skillDirs(userAgents)
		add(sk, g, "skill", skill)
	case "omp":
		// oh-my-pi's own .omp folders, then .agents/.agent, then Claude
		// Code's; skills as skill:<name>.
		skill := func(n string) string { return "skill:" + n }
		own := func(base string) {
			cmds, g := markdownCommands(filepath.Join(base, "commands"), false, "", 0)
			add(cmds, g, "command", nil)
			cmds, g = markdownCommands(filepath.Join(base, "prompts"), false, "", 0)
			add(cmds, g, "prompt", nil)
			sk, g := skillDirs(filepath.Join(base, "skills"))
			add(sk, g, "skill", skill)
		}
		if project != "" {
			own(filepath.Join(project, ".omp"))
		}
		own(filepath.Join(roots.home, ".omp", "agent"))
		for _, dir := range []string{".agents", ".agent"} {
			if project != "" {
				own(filepath.Join(project, dir))
			}
			own(filepath.Join(roots.home, dir))
		}
		if project != "" {
			cmds, g := markdownCommands(filepath.Join(project, ".claude", "commands"), true, "", 0)
			add(cmds, g, "command", nil)
			sk, g := skillDirs(filepath.Join(project, ".claude", "skills"))
			add(sk, g, "skill", skill)
		}
		cmds, g := markdownCommands(filepath.Join(roots.home, ".claude", "commands"), true, "", 0)
		add(cmds, g, "command", nil)
		sk, g := skillDirs(filepath.Join(roots.home, ".claude", "skills"))
		add(sk, g, "skill", skill)
	case "agy":
		// Antigravity CLI: the project's customization folders from the
		// working directory up to the repository's top, then the global
		// ~/.gemini/config, then the user's .agents skills, the order agy
		// gives a name to; skills as /<name>, and the workflows it still
		// reads as commands (yetone/alma-releases#956).
		own := func(base string, workflows string) {
			sk, g := skillDirs(filepath.Join(base, "skills"))
			add(sk, g, "skill", nil)
			cmds, g := markdownCommands(filepath.Join(base, workflows), false, "", 0)
			add(cmds, g, "command", nil)
		}
		if project != "" {
			for _, dir := range ancestorsToRepoTop(project) {
				for _, root := range []string{".agents", "_agents", ".agent", "_agent"} {
					own(filepath.Join(dir, root), "workflows")
				}
			}
		}
		global := filepath.Join(roots.home, ".gemini", "config")
		own(global, "global_workflows")
		cmds, g := markdownCommands(filepath.Join(global, "workflows"), false, "", 0)
		add(cmds, g, "command", nil)
		sk, g := skillDirs(filepath.Join(roots.home, ".agents", "skills"))
		add(sk, g, "skill", nil)
		for _, pl := range agyPlugins(global) {
			under := func(n string) string { return pl.name + ":" + n }
			sk, g := agyPluginSkills(pl)
			add(sk, g, "skill", under)
		}
	}
	seen := map[string]bool{}
	out := found[:0]
	for _, c := range found {
		if seen[c.name] {
			continue
		}
		seen[c.name] = true
		out = append(out, c)
	}
	return out, ok
}

// etcCodexSkills is the machine's codex skills folder (a variable for tests).
var etcCodexSkills = "/etc/codex/skills"

// codexSkills is listCodexSkills: the "$" list of codex's TUI. The project's
// .codex and .agents skills from the folder up to the repository's top,
// then CODEX_HOME's, the user's .agents, codex's bundled .system ones and
// the machine's; the first of a name wins. ok=false when Go would not give
// Node's answer.
func codexSkills(roots commandRoots) ([]agentCommand, bool) {
	var found []agentCommand
	seen := map[string]bool{}
	ok := true
	add := func(dir string) {
		items, good := skillDirs(dir)
		if !good {
			ok = false
		}
		for _, it := range items {
			if len(found) >= maxCommandEntries {
				return
			}
			name, desc, _, fine := describeCommand(commandHead(it.file))
			if !fine {
				ok = false
			}
			if name == "" || !skillOwnName.MatchString(name) {
				name = it.name
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			found = append(found, agentCommand{name: name, description: desc, source: "skill"})
		}
	}
	if roots.cwd != "" {
		for _, dir := range ancestorsToRepoTop(roots.cwd) {
			add(filepath.Join(dir, ".codex", "skills"))
			add(filepath.Join(dir, ".agents", "skills"))
		}
	}
	h := roots.codexHome
	if h == "" {
		h = filepath.Join(roots.home, ".codex")
	}
	add(filepath.Join(h, "skills"))
	add(filepath.Join(roots.home, ".agents", "skills"))
	add(filepath.Join(h, "skills", ".system"))
	if runtime.GOOS != "windows" {
		add(etcCodexSkills)
	}
	return found, ok
}

// claudeBuiltinAgents is CLAUDE_BUILTIN_AGENTS: Claude Code's own
// subagents, which its "@" lists after the user's.
var claudeBuiltinAgents = []agentCommand{
	{name: "general-purpose", description: "Researches complex questions, searches code and runs multi-step tasks", source: "agent"},
	{name: "Explore", description: "Explores a codebase fast: finds files, searches code, answers questions about it", source: "agent"},
	{name: "Plan", description: "Designs an implementation plan before any code is written", source: "agent"},
}

// agentName is AGENT_NAME: a name Claude Code takes after "@agent-".
var agentName = lazyre.New(`^[A-Za-z0-9_:.@-]+$`)

// frontmatterHas is frontmatterHas: whether the frontmatter has key, as
// Claude Code requires name and description of an agent.
func frontmatterHas(text, key string) bool {
	group, _, ok := frontmatter(text)
	if !ok {
		return false
	}
	for _, line := range splitLines(group) {
		if strings.HasPrefix(strings.ToLower(line), key+":") {
			return true
		}
	}
	return false
}

// claudeAgents is listClaudeAgents: Claude Code's subagents, the "@" list
// of its TUI, which runs the one a message names as @agent-<name> (X:
// @Michael25651150). The project's .claude/agents from the folder up to the
// repository's top (not the home folder), the user's, the plugins' as
// plugin:name, then the built-in ones; the first of a name wins. ok=false
// when Go would not give Node's answer.
func claudeAgents(roots commandRoots) ([]agentCommand, bool) {
	var found []agentCommand
	seen := map[string]bool{}
	ok := true
	add := func(dir string, under func(string) string) {
		items, good := markdownCommands(dir, true, "", 0)
		if !good {
			ok = false
		}
		for _, it := range items {
			if len(found) >= maxCommandEntries {
				return
			}
			text := commandHead(it.file)
			if !frontmatterHas(text, "description") {
				continue
			}
			name, desc, _, fine := describeCommand(text)
			if !fine {
				ok = false
			}
			if name == "" || !agentName.MatchString(name) {
				continue
			}
			if under != nil {
				name = under(name)
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			// A description often runs on into examples after a "\n".
			desc, _, _ = strings.Cut(desc, `\n`)
			found = append(found, agentCommand{name: name, description: jsonx.TrimJS(desc), source: "agent"})
		}
	}
	home, err := filepath.Abs(roots.home)
	if err != nil {
		home = filepath.Clean(roots.home)
	}
	if roots.cwd != "" {
		for _, dir := range ancestorsToRepoTop(roots.cwd) {
			if dir == home {
				break
			}
			add(filepath.Join(dir, ".claude", "agents"), nil)
		}
	}
	var configs []string
	for _, d := range []string{roots.claudeConfigDir, filepath.Join(roots.home, ".claude")} {
		if d != "" && !contains(configs, d) {
			configs = append(configs, d)
		}
	}
	for _, dir := range configs {
		add(filepath.Join(dir, "agents"), nil)
	}
	for _, dir := range configs {
		for _, pl := range claudePlugins(dir, roots.cwd) {
			add(filepath.Join(pl.dir, "agents"), func(n string) string { return pl.name + ":" + n })
		}
	}
	for _, a := range claudeBuiltinAgents {
		if !seen[a.name] {
			found = append(found, a)
		}
	}
	return found, ok
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func (s *Service) commands(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.PaneCwd == nil {
		return httpx.ErrDefer
	}
	q, ok := paneQuery(r)
	if !ok {
		return httpx.ErrDefer
	}
	agent := q["agent"]
	if agent != "claude" && agent != "codex" && agent != "pi" && agent != "omp" && agent != "agy" {
		// Node answers this without the hub, but only once the routes are
		// registered: ask whether they are.
		if _, found, err := s.PaneCwd(r.Context(), q["pane"]); err != nil || !found {
			return httpx.ErrDefer
		}
		httpx.JSON(w, r, http.StatusOK, obj("commands", []any{}))
		return nil
	}
	cwd, found, err := s.PaneCwd(r.Context(), q["pane"])
	if err != nil || !found {
		return httpx.ErrDefer
	}
	// A lazy new chat has no pane yet, so it passes its workspace folder
	// (cwd=, absolute) to discover project/plugin slash commands before the
	// first message is sent (Discord: humorce).
	if cwd == "" {
		if asked := q["cwd"]; asked != "" && filepath.IsAbs(asked) {
			cwd = asked
		}
	}
	roots := commandRoots{cwd: cwd, claudeConfigDir: os.Getenv("CLAUDE_CONFIG_DIR"), codexHome: os.Getenv("CODEX_HOME")}
	// An agent inside WSL keeps its commands in the distro's home.
	wsl := false
	if runtime.GOOS == "windows" {
		if home, host, in := wslRoots(cwd, hostDir, wslHomeOf); in {
			roots, wsl = commandRoots{home: home, cwd: host}, true
		}
	}
	// Relative folders resolve against Node's working directory, not ours.
	for _, d := range []string{roots.cwd, roots.claudeConfigDir, roots.codexHome} {
		if d != "" && !filepath.IsAbs(d) {
			return httpx.ErrDefer
		}
	}
	if !wsl {
		if roots.home, err = os.UserHomeDir(); err != nil || roots.home == "" {
			return httpx.ErrDefer
		}
	}
	// kind=mentions: codex's "$" list, its skills (Discord: xsw); Claude
	// Code's "@" one, its subagents (X: @Michael25651150).
	list, ok := []agentCommand(nil), true
	switch {
	case q["kind"] == "mentions" && agent == "codex":
		list, ok = codexSkills(roots)
	case q["kind"] == "mentions" && agent == "claude":
		list, ok = claudeAgents(roots)
	case q["kind"] != "mentions":
		list, ok = listAgentCommands(agent, roots)
	}
	if !ok {
		return httpx.ErrDefer
	}
	out := make([]any, len(list))
	for i, c := range list {
		o := jsonx.NewObject()
		o.Set("name", c.name)
		o.Set("description", c.description)
		if c.hint != "" {
			o.Set("hint", c.hint)
		}
		o.Set("source", c.source)
		out[i] = o
	}
	httpx.JSON(w, r, http.StatusOK, obj("commands", out))
	return nil
}

// obj builds an ordered object from key/value pairs.
func obj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}
