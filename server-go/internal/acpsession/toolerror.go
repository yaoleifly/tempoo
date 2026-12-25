package acpsession

import (
	"math"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// acp-tool-error.ts: the real error of a failed ACP tool call, not "Unknown
// tool error". Before a failed tool_call_update reaches the model, its
// rawOutput becomes one text block built from whatever the agent sent.

func rec(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok && m != nil
}

func strOf(v any) string {
	s, _ := v.(string)
	return s
}

// blocksText reads ACP content blocks ({type:'content', content:{type:'text'}})
// or MCP ones ({type:'text'}).
func blocksText(blocks any) string {
	arr, ok := blocks.([]any)
	if !ok {
		return ""
	}
	var parts []string
	for _, b := range arr {
		m, ok := rec(b)
		if !ok {
			continue
		}
		var t string
		switch m["type"] {
		case "text":
			t = strOf(m["text"])
		case "content":
			if c, ok := rec(m["content"]); ok && c["type"] == "text" {
				t = strOf(c["text"])
			}
		case "diff":
			if p, ok := m["path"].(string); ok {
				t = "(diff of " + p + ")"
			}
		}
		if t != "" {
			parts = append(parts, t)
		}
	}
	return jsTrim(strings.Join(parts, "\n"))
}

// objectText is the readable part of a rawOutput object.
func objectText(o map[string]any) string {
	for _, key := range []string{"formatted_output", "aggregated_output", "output"} {
		switch v := o[key].(type) {
		case string:
			if jsTrim(v) != "" {
				return jsTrim(v)
			}
		case []any:
			if t := blocksText(v); t != "" {
				return t
			}
		}
	}
	var streams []string
	for _, k := range []string{"stderr", "stdout"} {
		if s := jsTrim(strOf(o[k])); s != "" {
			streams = append(streams, s)
		}
	}
	if len(streams) > 0 {
		return strings.Join(streams, "\n")
	}
	if c := blocksText(o["content"]); c != "" {
		return c
	}
	switch e := o["error"].(type) {
	case string:
		if jsTrim(e) != "" {
			return jsTrim(e)
		}
	case map[string]any:
		if m, ok := e["message"].(string); ok && jsTrim(m) != "" {
			return jsTrim(m)
		}
	}
	if m, ok := o["message"].(string); ok && jsTrim(m) != "" {
		return jsTrim(m)
	}
	return ""
}

func exitCodeOf(o any) (float64, bool) {
	m, ok := rec(o)
	if !ok {
		return 0, false
	}
	v, present := m["exit_code"]
	if !present || v == nil {
		v = m["exitCode"]
	}
	n, ok := v.(float64)
	if !ok || math.IsInf(n, 0) || math.IsNaN(n) {
		return 0, false
	}
	return n, true
}

var exitCodeMentionRE = lazyre.New(`(?i)exit code:?\s*\d`)

// jsNumber is a finite number as JS prints it, for the integers exit codes are.
func jsNumber(n float64) string {
	return strconv.FormatFloat(n, 'f', -1, 64)
}

// ToolErrorText is acpToolErrorText: the failure text for a failed
// tool_call_update; ok is false when it is not one.
func ToolErrorText(update any) (string, bool) {
	u, ok := rec(update)
	if !ok || (u["sessionUpdate"] != "tool_call_update" && u["sessionUpdate"] != "tool_call") || u["status"] != "failed" {
		return "", false
	}
	raw := u["rawOutput"]
	text := ""
	switch r := raw.(type) {
	case string:
		text = jsTrim(r)
	case []any:
		text = blocksText(r)
	case map[string]any:
		text = objectText(r)
	}
	if text == "" {
		text = blocksText(u["content"])
	}
	meta, hasMeta := rec(u["_meta"])
	if text == "" && hasMeta {
		if out, ok := rec(meta["terminal_output"]); ok {
			text = jsTrim(strOf(out["data"]))
		}
	}
	code, hasCode := exitCodeOf(raw)
	if !hasCode && hasMeta {
		if te, ok := rec(meta["terminal_exit"]); ok {
			code, hasCode = exitCodeOf(te)
		}
	}
	exit := ""
	if hasCode && code != 0 {
		exit = "exit code " + jsNumber(code)
	}
	if text == "" {
		if exit != "" {
			return "Command failed (" + exit + ") with no output", true
		}
		return "Tool failed with no output", true
	}
	if exit != "" && !strings.Contains(text, exit) && !exitCodeMentionRE.MatchString(text) {
		return text + "\n(" + exit + ")", true
	}
	return text, true
}

// WithReadableToolError is withReadableToolError: a failed tool_call_update's
// rawOutput replaced by its readable error as one text block, in copies; any
// other notification is returned as it is.
func WithReadableToolError(notification map[string]any) map[string]any {
	text, ok := ToolErrorText(notification["update"])
	if !ok {
		return notification
	}
	update := notification["update"].(map[string]any)
	nu := make(map[string]any, len(update))
	for k, v := range update {
		nu[k] = v
	}
	nu["rawOutput"] = []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": text}}}
	out := make(map[string]any, len(notification))
	for k, v := range notification {
		out[k] = v
	}
	out["update"] = nu
	return out
}
