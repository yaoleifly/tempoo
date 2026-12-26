package turns

import (
	"errors"
	"log"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/hermes"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Port of electron/tools/toolCallRepair.ts: streamTurn's repairToolCall.
// It heals NoSuchToolError (a wrong tool name) and InvalidToolInputError
// (wrong param names / types, a missing required field with a safe
// fallback) deterministically against the tool's JSON Schema.

func normalizeKey(key string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(key) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var keyAliases = map[string][]string{
	"path":              {"file_path"},
	"file":              {"file_path"},
	"filename":          {"file_path"},
	"targetfile":        {"file_path"},
	"targetpath":        {"file_path"},
	"absolutepath":      {"file_path"},
	"startline":         {"offset"},
	"fromline":          {"offset"},
	"numlines":          {"limit"},
	"maxlines":          {"limit"},
	"linecount":         {"limit"},
	"globpattern":       {"pattern"},
	"searchpattern":     {"pattern"},
	"glob":              {"pattern"},
	"regex":             {"pattern"},
	"regexp":            {"pattern"},
	"keyword":           {"pattern", "query"},
	"query":             {"pattern"},
	"targetdirectory":   {"path"},
	"directory":         {"path"},
	"dir":               {"path"},
	"folder":            {"path"},
	"caseinsensitive":   {"i"},
	"ignorecase":        {"i"},
	"linenumbers":       {"n"},
	"showlinenumbers":   {"n"},
	"aftercontext":      {"a"},
	"beforecontext":     {"b"},
	"context":           {"c"},
	"contextlines":      {"c"},
	"include":           {"glob"},
	"filepattern":       {"glob"},
	"globfilter":        {"glob"},
	"uri":               {"url"},
	"link":              {"url"},
	"maxresults":        {"head_limit", "limit"},
	"maxcount":          {"head_limit", "limit"},
	"cmd":               {"command"},
	"shellcommand":      {"command"},
	"bashcommand":       {"command"},
	"script":            {"command"},
	"desc":              {"description"},
	"summary":           {"description"},
	"background":        {"run_in_background"},
	"async":             {"run_in_background"},
	"shellid":           {"shell_id", "bash_id"},
	"bashid":            {"bash_id", "shell_id"},
	"id":                {"bash_id", "shell_id", "task_id"},
	"skillname":         {"skill"},
	"name":              {"skill"},
	"contents":          {"content"},
	"body":              {"content"},
	"text":              {"content"},
	"data":              {"content"},
	"oldstr":            {"old_string"},
	"oldtext":           {"old_string"},
	"original":          {"old_string"},
	"originalstring":    {"old_string"},
	"targetstring":      {"old_string"},
	"searchtext":        {"old_string"},
	"find":              {"old_string"},
	"before":            {"old_string"},
	"search":            {"old_string", "pattern", "query"},
	"newstr":            {"new_string"},
	"newtext":           {"new_string"},
	"replacement":       {"new_string"},
	"replacementstring": {"new_string"},
	"replacetext":       {"new_string"},
	"replace":           {"new_string"},
	"updated":           {"new_string"},
	"after":             {"new_string"},
	"all":               {"replace_all"},
	"global":            {"replace_all"},
}

var toolNameAliases = map[string][]string{
	"readfile":           {"Read"},
	"readfilecontent":    {"Read"},
	"openfile":           {"Read"},
	"viewfile":           {"Read"},
	"getfile":            {"Read"},
	"showfile":           {"Read"},
	"cat":                {"Read"},
	"writefile":          {"Write"},
	"writetofile":        {"Write"},
	"createfile":         {"Write"},
	"savefile":           {"Write"},
	"createorupdatefile": {"Write"},
	"editfile":           {"Edit"},
	"strreplace":         {"Edit"},
	"strreplaceeditor":   {"Edit"},
	"searchreplace":      {"Edit"},
	"replaceinfile":      {"Edit"},
	"patchfile":          {"Edit"},
	"modifyfile":         {"Edit"},
	"updatefile":         {"Edit"},
	"grepsearch":         {"Grep"},
	"ripgrep":            {"Grep"},
	"rg":                 {"Grep"},
	"searchcontent":      {"Grep"},
	"searchtext":         {"Grep"},
	"findinfiles":        {"Grep"},
	"textsearch":         {"Grep"},
	"findfiles":          {"Glob"},
	"listfiles":          {"Glob"},
	"searchfiles":        {"Glob"},
	"globfiles":          {"Glob"},
	"globsearch":         {"Glob"},
	"fileglob":           {"Glob"},
	"fetch":              {"WebFetch"},
	"fetchurl":           {"WebFetch"},
	"searchweb":          {"WebSearch"},
	"googlesearch":       {"WebSearch"},
	"internetsearch":     {"WebSearch"},
	"shell":              {"Bash"},
	"terminal":           {"Bash"},
	"runcommand":         {"Bash"},
	"bashcommand":        {"Bash"},
	"exec":               {"Bash"},
	"execute":            {"Bash"},
	"executecommand":     {"Bash"},
	"runbash":            {"Bash"},
	"runshell":           {"Bash"},
	"runterminalcommand": {"Bash"},
	"runcmd":             {"Bash"},
	"useskill":           {"Skill"},
	"invokeskill":        {"Skill"},
	"loadskill":          {"Skill"},
	"runskill":           {"Skill"},
}

// errAliasLookup: KEY_ALIASES / TOOL_NAME_ALIASES are plain JS objects, so
// a normalized key of "constructor" finds Object's constructor and the
// for..of over it throws; Node's repair then gives up (returns null).
var errAliasLookup = errors.New("alias lookup hit Object.prototype")

func aliasesFor(table map[string][]string, norm string) ([]string, error) {
	if norm == "constructor" {
		return nil, errAliasLookup
	}
	return table[norm], nil
}

// jsProtoKeys are the names `key in obj` finds on any plain JS object.
var jsProtoKeys = map[string]bool{
	"constructor": true, "hasOwnProperty": true, "isPrototypeOf": true, "propertyIsEnumerable": true,
	"toLocaleString": true, "toString": true, "valueOf": true, "__proto__": true,
	"__defineGetter__": true, "__defineSetter__": true, "__lookupGetter__": true, "__lookupSetter__": true,
}

func jsIn(o *jsjson.Object, key string) bool { return o.Has(key) || jsProtoKeys[key] }

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func summarizeFirstLine(raw any, maxRunes int, fallback string, minRunes int) string {
	s, ok := raw.(string)
	if !ok {
		return fallback
	}
	first := ""
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if c := collapseSpaces(line); c != "" {
			first = c
			break
		}
	}
	if first == "" {
		return fallback
	}
	rs := []rune(first)
	if len(rs) < minRunes {
		return fallback
	}
	if len(rs) <= maxRunes {
		return first
	}
	return string(rs[:maxRunes-3]) + "..."
}

var requiredFallbacks = map[string]map[string]func(input *jsjson.Object) (any, bool){
	"WebFetch": {
		"prompt": func(input *jsjson.Object) (any, bool) {
			if u, ok := mustGet(input, "url").(string); ok && u != "" {
				return "Extract the main content of " + u + " as concise markdown.", true
			}
			return "Extract the main content of this page as concise markdown.", true
		},
	},
	"Bash": {
		"description": func(input *jsjson.Object) (any, bool) {
			if cmd, ok := mustGet(input, "command").(string); ok && jsTrim(cmd) != "" {
				return summarizeFirstLine(cmd, 80, "Run shell command", 1), true
			}
			return nil, false
		},
	},
	"Task": {
		"description": func(input *jsjson.Object) (any, bool) {
			if prompt, ok := mustGet(input, "prompt").(string); ok && jsTrim(prompt) != "" {
				return summarizeFirstLine(prompt, 80, "Run subtask", 3), true
			}
			return nil, false
		},
	},
}

func mustGet(o *jsjson.Object, k string) any {
	v, _ := o.Get(k)
	return v
}

func collectCandidateTypes(prop any) map[string]bool {
	types := map[string]bool{}
	var visit func(node any)
	visit = func(node any) {
		o, ok := node.(*jsjson.Object)
		if !ok {
			return
		}
		switch t := mustGet(o, "type").(type) {
		case string:
			types[t] = true
		case []any:
			for _, x := range t {
				if s, ok := x.(string); ok {
					types[s] = true
				}
			}
		}
		for _, key := range []string{"anyOf", "oneOf", "allOf"} {
			if arr, ok := mustGet(o, key).([]any); ok {
				for _, branch := range arr {
					visit(branch)
				}
			}
		}
	}
	visit(prop)
	return types
}

func matchesType(value any, typ string) bool {
	switch typ {
	case "string":
		_, ok := value.(string)
		return ok
	case "number":
		_, ok := value.(float64)
		return ok
	case "integer":
		f, ok := value.(float64)
		return ok && !math.IsInf(f, 0) && f == math.Trunc(f)
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "object":
		_, ok := value.(*jsjson.Object)
		return ok
	case "null":
		return value == nil
	}
	return false
}

var numericRe = lazyre.New(`^[+-]?(\d+\.?\d*|\.\d+)$`)

func jsTypeof(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	}
	return "object"
}

// coerceValue moves a value toward one of the schema-declared types; the
// bool reports a change (Node compares with !==).
func coerceValue(value any, prop any) (any, bool) {
	po, _ := prop.(*jsjson.Object)
	if po == nil {
		return value, false
	}
	types := collectCandidateTypes(po)
	if len(types) == 0 {
		return value, false
	}
	for t := range types {
		if matchesType(value, t) {
			return maybeFixEnumCase(value, po)
		}
	}
	if s, ok := value.(string); ok {
		trimmed := jsTrim(s)
		if (types["number"] || types["integer"]) && numericRe.MatchString(trimmed) {
			num, err := strconv.ParseFloat(trimmed, 64)
			if err == nil && !math.IsInf(num, 0) && (!types["integer"] || types["number"] || num == math.Trunc(num)) {
				return num, true
			}
		}
		if types["boolean"] {
			switch strings.ToLower(trimmed) {
			case "true", "1", "yes", "on":
				return true, true
			case "false", "0", "no", "off":
				return false, true
			}
		}
		if types["array"] && strings.HasPrefix(trimmed, "[") {
			if v, err := jsjson.DecodeString(trimmed); err == nil {
				if arr, ok := v.([]any); ok {
					return arr, true
				}
			}
		}
		if types["object"] && strings.HasPrefix(trimmed, "{") {
			if v, err := jsjson.DecodeString(trimmed); err == nil {
				if o, ok := v.(*jsjson.Object); ok {
					return o, true
				}
			}
		}
		return maybeFixEnumCase(value, po)
	}
	if types["string"] {
		switch x := value.(type) {
		case float64:
			return jsjson.FormatNumber(x), true
		case bool:
			return strconv.FormatBool(x), true
		}
	}
	return value, false
}

func maybeFixEnumCase(value any, prop *jsjson.Object) (any, bool) {
	s, ok := value.(string)
	if !ok {
		return value, false
	}
	enum, ok := mustGet(prop, "enum").([]any)
	if !ok {
		return value, false
	}
	for _, c := range enum {
		if c == any(s) {
			return value, false
		}
	}
	for _, c := range enum {
		if cs, ok := c.(string); ok && strings.ToLower(cs) == strings.ToLower(s) {
			return cs, cs != s
		}
	}
	return value, false
}

var repairFenceRE = lazyre.New(`(?is)^` + "```" + `(?:json|jsonc|json5)?[ \t]*\r?\n(.*?)\r?\n?` + "```" + `$`)

func stripMarkdownFence(s string) string {
	if m := repairFenceRE.FindStringSubmatch(s); m != nil {
		return jsTrim(m[1])
	}
	return s
}

func hasProtoKeyDeep(v any) bool {
	switch x := v.(type) {
	case *jsjson.Object:
		for _, k := range x.Keys() {
			if k == "__proto__" || k == "constructor" || k == "prototype" {
				return true
			}
			if val, ok := x.Get(k); ok && hasProtoKeyDeep(val) {
				return true
			}
		}
	case map[string]any:
		for k, val := range x {
			if k == "__proto__" || k == "constructor" || k == "prototype" || hasProtoKeyDeep(val) {
				return true
			}
		}
	case []any:
		for _, item := range x {
			if hasProtoKeyDeep(item) {
				return true
			}
		}
	}
	return false
}

// normalizeObjectBraces trims excess trailing `}` (e.g. `{"command":"ls"}}`)
// or appends up to 2 missing closing `}` when the object stopped cleanly
// outside a string literal.
func normalizeObjectBraces(s string) (string, bool) {
	if !strings.HasPrefix(s, "{") {
		return "", false
	}
	var inStr byte
	escaped := false
	depth := 0
	firstBalancedEnd := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr != 0 {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == inStr {
				inStr = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			inStr = c
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				firstBalancedEnd = i + 1
			} else if depth < 0 {
				return "", false
			}
		}
		if firstBalancedEnd > 0 {
			break
		}
	}
	if firstBalancedEnd > 0 {
		tail := jsTrim(s[firstBalancedEnd:])
		for i := 0; i < len(tail); i++ {
			if tail[i] != '}' {
				return "", false
			}
		}
		return s[:firstBalancedEnd], true
	}
	if inStr == 0 && depth > 0 && depth <= 2 {
		last := s[len(s)-1]
		if last == '"' || last == '\'' || last == ']' || last == '}' || (last >= '0' && last <= '9') || last == 'e' || last == 'l' {
			return s + strings.Repeat("}", depth), true
		}
	}
	return "", false
}

func isRepairHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// escapeControlCharsInStrings escapes raw ASCII control characters (\n, \r, \t,
// etc.) AND doubles invalid backslash escapes (such as regex \d, \s, \( or
// Windows C:\Users) inside quoted string literals so JSON / relaxed JSON
// parsers accept them without dropping literal backslashes.
func escapeControlCharsInStrings(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	var inStr byte
	changed := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr != 0 {
			if c == '\\' {
				if i+1 < len(s) {
					next := s[i+1]
					if next == inStr || next == '\\' || next == '/' || next == 'b' || next == 'f' || next == 'n' || next == 'r' || next == 't' {
						b.WriteByte('\\')
						b.WriteByte(next)
						i++
						continue
					}
					if next == 'u' && i+5 < len(s) && isRepairHex(s[i+2]) && isRepairHex(s[i+3]) && isRepairHex(s[i+4]) && isRepairHex(s[i+5]) {
						b.WriteString(s[i : i+6])
						i += 5
						continue
					}
				}
				b.WriteString(`\\`)
				changed = true
				continue
			}
			if c == inStr {
				b.WriteByte(c)
				inStr = 0
				continue
			}
			if c < 0x20 {
				changed = true
				switch c {
				case '\n':
					b.WriteString(`\n`)
				case '\r':
					b.WriteString(`\r`)
				case '\t':
					b.WriteString(`\t`)
				default:
					b.WriteString(`\u00`)
					const hex = "0123456789abcdef"
					b.WriteByte(hex[c>>4])
					b.WriteByte(hex[c&0x0f])
				}
				continue
			}
			b.WriteByte(c)
			continue
		}
		if c == '"' || c == '\'' {
			inStr = c
		}
		b.WriteByte(c)
	}
	if !changed {
		return s
	}
	return b.String()
}

func tryParseRelaxedObject(raw string) *jsjson.Object {
	unfenced := stripMarkdownFence(jsTrim(raw))
	candidate, ok := normalizeObjectBraces(unfenced)
	if !ok {
		return nil
	}
	if v, err := jsjson.DecodeString(candidate); err == nil {
		if o, ok := v.(*jsjson.Object); ok && !hasProtoKeyDeep(o) {
			return o
		}
	}
	escaped := escapeControlCharsInStrings(candidate)
	if escaped != candidate {
		if v, err := jsjson.DecodeString(escaped); err == nil {
			if o, ok := v.(*jsjson.Object); ok && !hasProtoKeyDeep(o) {
				return o
			}
		}
	}
	if v, sawProto, err := hermes.ParseRelaxedJSON(escaped); err == nil && !sawProto {
		if o, ok := v.(*jsjson.Object); ok {
			return o
		}
	}
	return nil
}

// parseRawInput: (nil, false, "") = unparseable.
func parseRawInput(raw string) (*jsjson.Object, bool, string) {
	trimmed := jsTrim(raw)
	if trimmed == "" {
		return jsjson.NewObject(), true, "recovered empty/invalid input as {}"
	}
	if v, err := jsjson.DecodeString(trimmed); err == nil {
		if o, ok := v.(*jsjson.Object); ok {
			return o, false, ""
		}
		if s, ok := v.(string); ok {
			if unwrapped := tryParseRelaxedObject(s); unwrapped != nil {
				return unwrapped, true, "recovered double-encoded JSON tool input"
			}
		}
		return nil, false, ""
	}
	if relaxed := tryParseRelaxedObject(trimmed); relaxed != nil {
		return relaxed, true, "recovered malformed JSON tool input"
	}
	return nil, false, ""
}

// healToolInput is healToolInput (the raw input is the call's JSON text).
func healToolInput(schema any, rawInput string, toolName string) (*jsjson.Object, bool, []string, error) {
	var notes []string
	parsed, reparsed, note := parseRawInput(rawInput)
	if parsed == nil {
		return jsjson.NewObject(), false, notes, nil
	}
	if reparsed && note != "" {
		notes = append(notes, note)
	}
	so, _ := schema.(*jsjson.Object)
	var properties *jsjson.Object
	if so != nil {
		properties, _ = mustGet(so, "properties").(*jsjson.Object)
	}
	if properties == nil {
		return parsed, reparsed, notes, nil
	}
	normalizedToCanonical := map[string]string{}
	for _, name := range properties.Keys() {
		normalizedToCanonical[normalizeKey(name)] = name
	}
	healed := jsjson.NewObject()
	changed := reparsed

	// Bash's limit under its old name, seconds and all.
	if toolName == "Bash" && parsed.Has("timeout") && properties.Has("timeout_ms") {
		parsed = bashInput(parsed).(*jsjson.Object)
		changed = true
		notes = append(notes, "read 'timeout' as 'timeout_ms'")
	}

	// Pass 1: rename misnamed keys onto schema properties.
	for _, key := range parsed.Keys() {
		value := mustGet(parsed, key)
		if jsIn(properties, key) {
			healed.Set(key, value)
			continue
		}
		target, found := normalizedToCanonical[normalizeKey(key)]
		if !found {
			aliases, err := aliasesFor(keyAliases, normalizeKey(key))
			if err != nil {
				return nil, false, nil, err
			}
			for _, candidate := range aliases {
				if canonical, ok := normalizedToCanonical[normalizeKey(candidate)]; ok {
					target, found = canonical, true
					break
				}
			}
		}
		if found && !jsIn(parsed, target) && !jsIn(healed, target) {
			healed.Set(target, value)
			changed = true
			notes = append(notes, "renamed '"+key+"' -> '"+target+"'")
		} else {
			healed.Set(key, value)
		}
	}

	required, _ := mustGet(so, "required").([]any)
	requiredSet := make(map[string]bool, len(required))
	for _, f := range required {
		if field, ok := f.(string); ok {
			requiredSet[field] = true
		}
	}

	// Pass 2: strip null on optional non-nullable fields and coerce values toward declared types.
	for _, key := range healed.Keys() {
		prop, ok := properties.Get(key)
		if !ok {
			continue
		}
		value := mustGet(healed, key)
		if value == nil && !requiredSet[key] {
			types := collectCandidateTypes(prop)
			if len(types) > 0 && !types["null"] {
				healed.Delete(key)
				changed = true
				notes = append(notes, "stripped null optional '"+key+"'")
				continue
			}
		}
		if coerced, did := coerceValue(value, prop); did {
			healed.Set(key, coerced)
			changed = true
			to := jsTypeof(coerced)
			if _, isArr := coerced.([]any); isArr {
				to = "array"
			}
			notes = append(notes, "coerced '"+key+"' ("+jsTypeof(value)+" -> "+to+")")
		}
	}

	// Pass 3: curated fallbacks for still-missing (or blank/null) required fields.
	if fallbacks := requiredFallbacks[toolName]; fallbacks != nil {
		for _, f := range required {
			field, ok := f.(string)
			if !ok {
				continue
			}
			fb := fallbacks[field]
			if fb == nil {
				continue
			}
			cur, has := healed.Get(field)
			blankStr := false
			if s, ok := cur.(string); ok && jsTrim(s) == "" {
				blankStr = true
			}
			if !has || cur == nil || blankStr {
				if val, ok := fb(healed); ok {
					healed.Set(field, val)
					changed = true
					notes = append(notes, "filled required '"+field+"' with fallback")
				}
			}
		}
	}

	// Task.description enforces maxLength: 80; trim verbose descriptions rather than failing the call.
	if toolName == "Task" {
		if desc, ok := mustGet(healed, "description").(string); ok {
			rs := []rune(collapseSpaces(desc))
			if len(rs) > 80 {
				healed.Set("description", string(rs[:77])+"...")
				changed = true
				notes = append(notes, "truncated 'description' to 80 chars")
			}
		}
	}
	return healed, changed, notes, nil
}

var toolNamespaceRe = lazyre.New(`^[A-Za-z0-9_-]+(?:[:.][A-Za-z0-9_-]+)*[:.]([A-Za-z0-9_-]+)$`)

// stripToolNamespace: "default_api:AttemptCompletion" / "functions.Read" →
// the name after the last ':' or '.'.
func stripToolNamespace(name string) string {
	if m := toolNamespaceRe.FindStringSubmatch(name); m != nil {
		return m[1]
	}
	return name
}

// resolveToolName maps a wrong tool name onto an available one ("" = none).
func resolveToolName(requested string, available []string) (string, error) {
	if slices.Contains(available, requested) {
		return requested, nil
	}
	normalizedToCanonical := map[string]string{}
	for _, name := range available {
		normalizedToCanonical[normalizeKey(name)] = name
	}
	norm := normalizeKey(requested)
	if direct, ok := normalizedToCanonical[norm]; ok {
		return direct, nil
	}
	aliases, err := aliasesFor(toolNameAliases, norm)
	if err != nil {
		return "", err
	}
	for _, candidate := range aliases {
		if canonical, ok := normalizedToCanonical[normalizeKey(candidate)]; ok {
			return canonical, nil
		}
	}
	if bare := stripToolNamespace(requested); bare != requested {
		return resolveToolName(bare, available)
	}
	return "", nil
}

// repairToolCall is streamTurn's repairToolCall. A nil result leaves the
// original error to flow back to the model.
func repairToolCall(o ai.RepairToolCallOptions) (*provider.StreamPart, error) {
	tc := o.ToolCall
	toolName := tc.ToolName
	var nst *ai.NoSuchToolError
	if errors.As(o.Error, &nst) {
		var names []string
		if o.Tools != nil {
			names = o.Tools.Names()
		}
		resolved, err := resolveToolName(toolName, names)
		if err != nil {
			log.Printf("[ToolCallRepair] repair attempt failed: %v", err)
			return nil, nil
		}
		if resolved == "" {
			return nil, nil
		}
		toolName = resolved
	}
	var schema any
	if o.InputSchema != nil {
		schema = o.InputSchema(toolName)
	}
	input, changed, notes, err := healToolInput(schema, tc.Input, toolName)
	if err != nil {
		log.Printf("[ToolCallRepair] repair attempt failed: %v", err)
		return nil, nil
	}
	renamed := toolName != tc.ToolName
	if !renamed && !changed {
		return nil, nil
	}
	var summary []string
	if renamed {
		summary = append(summary, "tool '"+tc.ToolName+"' -> '"+toolName+"'")
	}
	summary = append(summary, notes...)
	log.Printf("[ToolCallRepair] healed %s call: %s", tc.ToolName, strings.Join(summary, "; "))
	out := tc
	out.ToolName = toolName
	out.Input = jsjson.MarshalString(input)
	return &out, nil
}
