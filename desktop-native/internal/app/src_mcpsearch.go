package app

import (
	"encoding/json"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/searchlist"
)

// Sources of a search tool an MCP server gave the chat, which the model
// called by its own name ("<server>__web_search"): its answer is the tool's
// (rows, or a text that lists its pages), not Alma's WebSearch output.

// srcIsMCPSearch is whether an MCP server's web search ran here.
func srcIsMCPSearch(pt *api.Part) bool {
	name := srcToolName(pt)
	at := strings.LastIndex(name, "__")
	if at <= 0 {
		return false
	}
	name = strings.ReplaceAll(strings.ToLower(name[at+2:]), "-", "_")
	switch name {
	case "tavily_search", "firecrawl_search":
		return true
	}
	return strings.Contains(name, "web_search") || strings.Contains(name, "websearch")
}

// srcMCPPages is the pages an MCP search's output names.
func srcMCPPages(raw json.RawMessage) []srcResult {
	var texts []string
	var rows []srcResult
	switch {
	case len(raw) == 0:
		return nil
	case raw[0] == '"':
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil
		}
		texts = append(texts, s)
	case raw[0] == '[':
		// The bare content blocks, as some agents keep them.
		var blocks []struct{ Type, Text string }
		if json.Unmarshal(raw, &blocks) != nil {
			return nil
		}
		for _, b := range blocks {
			if b.Type == "text" {
				texts = append(texts, b.Text)
			}
		}
	default:
		var o struct {
			IsError           bool            `json:"isError"`
			StructuredContent json.RawMessage `json:"structuredContent"`
			Content           json.RawMessage `json:"content"`
		}
		if json.Unmarshal(raw, &o) != nil || o.IsError {
			return nil
		}
		if rows = srcSearchRows(o.StructuredContent); len(rows) > 0 {
			return rows
		}
		if len(o.Content) == 0 || o.Content[0] == '{' {
			return srcSearchRows(raw)
		}
		return srcMCPPages(o.Content)
	}
	text := strings.TrimSpace(strings.Join(texts, "\n\n"))
	if strings.HasPrefix(text, "[") || strings.HasPrefix(text, "{") {
		if rows = srcSearchRows(json.RawMessage(text)); len(rows) > 0 {
			return rows
		}
	}
	pages, _ := searchlist.Parse(text)
	for _, p := range pages {
		rows = append(rows, srcResult{Title: p.Title, URL: p.URL, Snippet: p.Text})
	}
	return srcLinked(rows)
}

// srcSearchRows reads a list of {title, url} rows, bare or under one of the
// names search tools give it.
func srcSearchRows(raw json.RawMessage) []srcResult {
	if len(raw) == 0 {
		return nil
	}
	if raw[0] == '{' {
		var o map[string]json.RawMessage
		if json.Unmarshal(raw, &o) != nil {
			return nil
		}
		for _, k := range []string{"results", "items", "organic", "data", "web"} {
			if rows := srcSearchRows(o[k]); len(rows) > 0 {
				return rows
			}
		}
		return nil
	}
	var rows []struct {
		Title, Name, URL, Link, Href, Snippet, Description, Summary any
	}
	if raw[0] != '[' || json.Unmarshal(raw, &rows) != nil {
		return nil
	}
	first := func(vs ...any) string {
		for _, v := range vs {
			if s, _ := v.(string); strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	var out []srcResult
	for _, r := range rows {
		u := first(r.URL, r.Link, r.Href)
		t := first(r.Title, r.Name)
		if t == "" {
			t = u
		}
		out = append(out, srcResult{Title: t, URL: u, Snippet: first(r.Snippet, r.Description, r.Summary)})
	}
	return srcLinked(out)
}

// srcLinked is the results with a web address: one without (an MCP search
// that answered in words) is no source, and its row opened nothing.
func srcLinked(items []srcResult) []srcResult {
	var out []srcResult
	for _, it := range items {
		if it.linked() {
			out = append(out, it)
		}
	}
	return out
}

func (r *srcResult) linked() bool {
	u := r.URL
	return len(u) > 8 && (strings.EqualFold(u[:7], "http://") || strings.EqualFold(u[:8], "https://"))
}

// srcSearchPages is the pages a search part found, Alma's own WebSearch or
// an MCP server's.
func srcSearchPages(pt *api.Part) []srcResult {
	switch {
	case !strings.HasPrefix(pt.Type, "tool-") && pt.Type != "dynamic-tool":
		return nil
	case srcIsWebSearch(pt):
		_, items, _ := srcParseOutput(pt.Output)
		return srcLinked(items)
	case srcIsMCPSearch(pt):
		return srcMCPPages(pt.Output)
	}
	return nil
}
