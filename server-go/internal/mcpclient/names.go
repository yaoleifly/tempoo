package mcpclient

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

var (
	nonDNS       = lazyre.New(`[^a-z0-9-]+`)
	hyphens      = lazyre.New(`-+`)
	nonToolName  = lazyre.New(`[^a-zA-Z0-9_-]+`)
	underscores  = lazyre.New(`_+`)
	manyNewlines = lazyre.New(`\n{3,}`)
	// DESCRIPTION_DIRECTIVE_REGEX (JS \s is Unicode whitespace).
	safetyDirective = lazyre.New(`(?i)\[alma-output-safety:[\s\x{0B}\x{A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}]*(exact|compact|passthrough)[\s\x{0B}\x{A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}]*\]`)
)

// ToDNSFormat is toDnsFormat.
func ToDNSFormat(name string) string {
	s := nonDNS.ReplaceAllString(strings.ToLower(name), "-")
	s = hyphens.ReplaceAllString(s, "-")
	s = strings.TrimPrefix(s, "-")
	return strings.TrimSuffix(s, "-")
}

// SanitizeToolName is sanitizeMCPToolName.
func SanitizeToolName(name string) string {
	s := nonToolName.ReplaceAllString(name, "_")
	s = underscores.ReplaceAllString(s, "_")
	s = strings.TrimPrefix(s, "_")
	s = strings.TrimSuffix(s, "_")
	if s == "" {
		return "unnamed_tool"
	}
	return s
}

// ToolID is buildMCPToolId.
func ToolID(server, tool string) string {
	return ToDNSFormat(server) + "__" + SanitizeToolName(tool)
}

// EncodeURIComponent is encodeURIComponent.
func EncodeURIComponent(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

// ToolDescription is resolveMCPToolMetadata(...).description.
func ToolDescription(tool *jsonx.Object, server string) string { return toolDescription(tool, server) }

// toolDescription is resolveMCPToolMetadata(...).description.
func toolDescription(tool *jsonx.Object, server string) string {
	desc, _ := tool.Val("description").(string)
	text := desc
	if m := safetyDirective.FindStringSubmatchIndex(desc); m != nil {
		mode := desc[m[2]:m[3]]
		if mode == "exact" || mode == "compact" || mode == "passthrough" {
			text = desc[:m[0]] + desc[m[1]:]
			text = jsonx.TrimJS(manyNewlines.ReplaceAllString(text, "\n\n"))
		}
	}
	if text != "" {
		return text
	}
	if desc != "" {
		return desc
	}
	return "Tool from MCP server: " + server
}

// SafetyDirective is the mode the description's [alma-output-safety: …]
// directive names, as written ("" for none); extractToolResultSafetyDirective
// keeps it only when parseToolResultSafetyMode accepts it.
func SafetyDirective(desc string) string {
	if m := safetyDirective.FindStringSubmatch(desc); m != nil {
		return m[1]
	}
	return ""
}
