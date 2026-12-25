// Package fileagents mirrors electron/tools/fileSubagents.ts in Go:
// Alma's built-in Task subagent execution lanes and custom file-based subagent
// definitions (.alma/agents/*.md, .claude/agents/*.md, ~/.config/alma/agents,
// ~/.claude/agents, CLAUDE_CONFIG_DIR/agents, and enabled Claude plugins'
// agents/*.md).
package fileagents

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// BuiltinDef is one built-in Task subagent_type lane.
type BuiltinDef struct {
	ID          string
	Label       string
	Description string
}

// BuiltinDefs mirrors BUILTIN_SUBAGENT_DEFS in electron/tools/fileSubagents.ts.
var BuiltinDefs = []BuiltinDef{
	{ID: "Explore", Label: "Explore", Description: "Fast codebase search and structure discovery."},
	{ID: "Plan", Label: "Plan", Description: "Architecture and rollout planning for multi-step work."},
	{ID: "general-purpose", Label: "Generalist", Description: "Balanced research and execution across files, shell, and the web."},
	{ID: "coder", Label: "Coder", Description: "Implementation-heavy work: code changes, fixes, verification."},
	{ID: "alma-guide", Label: "Alma Guide", Description: "Documentation-focused helper for Alma usage and capabilities."},
	{ID: "alma-operator", Label: "Operator", Description: "Runtime configuration and provider operations through Alma APIs."},
	{ID: "statusline-setup", Label: "Statusline Setup", Description: "Narrow editor configuration specialist for statusline changes."},
}

// FindBuiltin returns the built-in subagent type matching id (exact first, then case-insensitive).
func FindBuiltin(id string) *BuiltinDef {
	for i := range BuiltinDefs {
		if BuiltinDefs[i].ID == id {
			return &BuiltinDefs[i]
		}
	}
	lower := strings.ToLower(id)
	for i := range BuiltinDefs {
		if strings.ToLower(BuiltinDefs[i].ID) == lower {
			return &BuiltinDefs[i]
		}
	}
	return nil
}

// Def is a custom file-based subagent definition discovered on disk.
type Def struct {
	Name        string
	Description string
	Source      string // "project" | "user" | "plugin"
	FilePath    string
	Body        string // populated by Find
}

// Roots configures discovery roots; empty fields default to OS env/home.
type Roots struct {
	Home            string
	WorkspacePath   string
	ClaudeConfigDir *string // nil = read os.Getenv("CLAUDE_CONFIG_DIR")
}

const (
	maxEntries = 400
	maxHead    = 8 * 1024
)

var (
	agentNameRe  = lazyre.New(`^[A-Za-z0-9_:.@-]+$`)
	fieldKeyRe   = lazyre.New(`^[A-Za-z][A-Za-z0-9_-]*:`)
	pluginNameRe = lazyre.New(`^[A-Za-z0-9_.-]+$`)
)

func decodeUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	sb.Grow(len(b))
	for i := 0; i < len(b); {
		r, size := utf8.DecodeRune(b[i:])
		if r != utf8.RuneError || size > 1 {
			sb.Write(b[i : i+size])
			i += size
			continue
		}
		sb.WriteRune(utf8.RuneError)
		i += maximalSubpart(b[i:])
	}
	return sb.String()
}

func maximalSubpart(b []byte) int {
	c := b[0]
	var need int
	lo, hi := byte(0x80), byte(0xBF)
	switch {
	case c >= 0xC2 && c <= 0xDF:
		need = 1
	case c == 0xE0:
		need, lo = 2, 0xA0
	case c >= 0xE1 && c <= 0xEC, c == 0xEE, c == 0xEF:
		need = 2
	case c == 0xED:
		need, hi = 2, 0x9F
	case c == 0xF0:
		need, lo = 3, 0x90
	case c >= 0xF1 && c <= 0xF3:
		need = 3
	case c == 0xF4:
		need, hi = 3, 0x8F
	default:
		return 1
	}
	n := 1
	for k := 0; k < need && n < len(b); k++ {
		x := b[n]
		if x < lo || x > hi {
			break
		}
		lo, hi = 0x80, 0xBF
		n++
	}
	return n
}

func readHead(file string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, maxHead)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return ""
	}
	return decodeUTF8(buf[:n])
}

func readBody(file string) string {
	b, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	text := decodeUTF8(b)
	if _, n, ok := frontmatter(text); ok {
		text = text[n:]
	}
	return jsonx.TrimJS(text)
}

func jsLineTerminator(r rune) bool { return r == '\n' || r == '\r' || r == 0x2028 || r == 0x2029 }

func splitLines(s string) []string {
	parts := strings.Split(s, "\n")
	for i := 0; i < len(parts)-1; i++ {
		parts[i] = strings.TrimSuffix(parts[i], "\r")
	}
	return parts
}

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

func frontmatterHas(text, key string) bool {
	group, _, ok := frontmatter(text)
	if !ok {
		return false
	}
	prefix := strings.ToLower(key) + ":"
	for _, line := range splitLines(group) {
		if strings.HasPrefix(strings.ToLower(line), prefix) {
			return true
		}
	}
	return false
}

func fieldLine(line string) (key, value string, ok bool) {
	k := fieldKeyRe.FindString(line)
	if k == "" {
		return "", "", false
	}
	rest := strings.TrimLeftFunc(line[len(k):], jsonx.IsJSSpace)
	if strings.IndexFunc(rest, jsLineTerminator) >= 0 {
		return "", "", false
	}
	return k[:len(k)-1], rest, true
}

func unquote(s string) string {
	s = jsonx.TrimJS(s)
	if len(s) >= 2 && (s[0] == '\'' || s[0] == '"') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

func utf16Prefix(s string, n int) string {
	units := 0
	for i, r := range s {
		w := 1
		if r >= 0x10000 {
			w = 2
		}
		if units+w > n {
			return s[:i]
		}
		units += w
	}
	return s
}

func describe(text string) (name, description string) {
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
	return fields["name"], utf16Prefix(desc, 200)
}

func entryIsDir(dir string, e os.DirEntry) bool {
	if e.IsDir() {
		return true
	}
	if e.Type()&(os.ModeSymlink|os.ModeIrregular) == 0 {
		return false
	}
	st, err := os.Stat(filepath.Join(dir, e.Name()))
	return err == nil && st.IsDir()
}

func walkMarkdown(dir string, depth int) []string {
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range es {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		if entryIsDir(dir, e) {
			if depth < 3 {
				out = append(out, walkMarkdown(full, depth+1)...)
			}
		} else if strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			out = append(out, full)
		}
	}
	return out
}

func ancestorsToRepoTop(start string) []string {
	dir, err := filepath.Abs(start)
	if err != nil {
		dir = filepath.Clean(start)
	}
	var chain []string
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

type pluginEntry struct{ dir, name string }

func pathWithin(dir, top string) bool {
	a, err1 := filepath.Abs(top)
	b, err2 := filepath.Abs(dir)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(a, b)
	return err == nil && (rel == "." || (!strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)))
}

func orderedObject(raw json.RawMessage) ([]string, []json.RawMessage) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, nil
	}
	var keys []string
	var values []json.RawMessage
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

func claudePlugins(config, project string) []pluginEntry {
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
	var out []pluginEntry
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
		name := ""
		if mb, err := os.ReadFile(filepath.Join(dir, ".claude-plugin", "plugin.json")); err == nil {
			var m struct {
				Name any `json:"name"`
			}
			if json.Unmarshal(mb, &m) == nil {
				if s, ok := m.Name.(string); ok && pluginNameRe.MatchString(s) {
					name = s
				}
			}
		}
		if name == "" {
			name, _, _ = strings.Cut(key, "@")
		}
		if pluginNameRe.MatchString(name) {
			out = append(out, pluginEntry{dir: dir, name: name})
		}
	}
	return out
}

// Discover scans project, user, and Claude plugin directories for custom
// subagent markdown definitions, mirroring discoverFileSubagents.
func Discover(roots Roots) []Def {
	home := roots.Home
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil || h == "" {
			return nil
		}
		home = h
	}
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	} else {
		home = filepath.Clean(home)
	}
	ws := ""
	if roots.WorkspacePath != "" && filepath.IsAbs(roots.WorkspacePath) {
		ws = roots.WorkspacePath
	}
	claudeCfg := ""
	if roots.ClaudeConfigDir != nil {
		claudeCfg = *roots.ClaudeConfigDir
	} else {
		claudeCfg = os.Getenv("CLAUDE_CONFIG_DIR")
	}

	var found []Def
	seen := map[string]bool{}

	addDir := func(dir, source string, under func(string) string) {
		for _, file := range walkMarkdown(dir, 0) {
			if len(found) >= maxEntries {
				return
			}
			text := readHead(file)
			if !frontmatterHas(text, "description") {
				continue
			}
			name, desc := describe(text)
			if name == "" || !agentNameRe.MatchString(name) {
				continue
			}
			if under != nil {
				name = under(name)
			}
			key := strings.ToLower(name)
			if seen[key] {
				continue
			}
			seen[key] = true
			desc, _, _ = strings.Cut(desc, `\n`)
			found = append(found, Def{
				Name:        name,
				Description: jsonx.TrimJS(desc),
				Source:      source,
				FilePath:    file,
			})
		}
	}

	if ws != "" {
		for _, dir := range ancestorsToRepoTop(ws) {
			if dir == home {
				break
			}
			addDir(filepath.Join(dir, ".alma", "agents"), "project", nil)
			addDir(filepath.Join(dir, ".claude", "agents"), "project", nil)
		}
	}

	addDir(filepath.Join(home, ".config", "alma", "agents"), "user", nil)

	var configs []string
	addCfg := func(d string) {
		if d == "" || !filepath.IsAbs(d) {
			return
		}
		for _, existing := range configs {
			if existing == d {
				return
			}
		}
		configs = append(configs, d)
	}
	addCfg(claudeCfg)
	addCfg(filepath.Join(home, ".claude"))

	for _, dir := range configs {
		addDir(filepath.Join(dir, "agents"), "user", nil)
	}
	for _, dir := range configs {
		for _, pl := range claudePlugins(dir, ws) {
			pName := pl.name
			addDir(filepath.Join(pl.dir, "agents"), "plugin", func(n string) string { return pName + ":" + n })
		}
	}

	return found
}

// Find returns the custom file subagent matching id (exact first, then
// case-insensitive) with its full markdown body loaded.
func Find(id string, roots Roots) *Def {
	list := Discover(roots)
	for i := range list {
		if list[i].Name == id {
			d := list[i]
			d.Body = readBody(d.FilePath)
			return &d
		}
	}
	lower := strings.ToLower(id)
	for i := range list {
		if strings.ToLower(list[i].Name) == lower {
			d := list[i]
			d.Body = readBody(d.FilePath)
			return &d
		}
	}
	return nil
}

// SystemPrompt mirrors buildFileSubagentSystemPrompt.
func SystemPrompt(a *Def) string {
	body := a.Body
	if body == "" {
		body = a.Description
	}
	return strings.Join([]string{
		`You are operating as custom subagent "` + a.Name + `".`,
		"Summary: " + a.Description,
		"",
		"Role brief:",
		body,
	}, "\n")
}

// StripMentionPrefix mirrors stripAgentMentionPrefix.
func StripMentionPrefix(raw string) (query string, hadPrefix bool) {
	trimmed := jsonx.TrimJS(raw)
	if len(trimmed) >= 6 && strings.EqualFold(trimmed[:6], "agent-") {
		return trimmed[6:], true
	}
	return trimmed, false
}

var searchAliases = []string{
	"agent",
	"subagent",
	"智能体",
	"子代理",
	"子智能体",
	"子agent",
	"エージェント",
	"サブエージェント",
	"агент",
	"субагент",
}

// IsAliasQuery mirrors isSubagentAliasQuery.
func IsAliasQuery(raw string) bool {
	trimmed := jsonx.TrimJS(raw)
	if trimmed == "" {
		return false
	}
	var sb strings.Builder
	isASCII := true
	runes := 0
	for _, r := range strings.ToLower(trimmed) {
		if jsonx.IsJSSpace(r) {
			continue
		}
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
			isASCII = false
		}
		sb.WriteRune(r)
		runes++
	}
	norm := sb.String()
	if norm == "" {
		return false
	}
	minLen := 2
	if isASCII {
		minLen = 3
	}
	if runes < minLen {
		return false
	}
	for _, alias := range searchAliases {
		if strings.HasPrefix(alias, norm) {
			return true
		}
	}
	return false
}
