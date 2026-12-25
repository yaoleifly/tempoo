package turnprep

// G7 (d) step 5, the idle entry's analyses: the sections of the
// turn_analyses frame prepareTurnRequestInSession sends for a Go-driven
// turn (electron/server.ts goSections, Node base 0.4.1425), built from Go's
// state. Shadowed against Node's frame first; the idle driver will send them
// to Go's own analyses.

import (
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/memplatform"
)

// AutoToolSelection is AUTO_TOOL_SELECTION.
const AutoToolSelection = "__auto__"

// AnalysisMCPTool is one mcpToolsForAnalysis entry.
type AnalysisMCPTool struct {
	ID, Name, Description, ServerName string
}

// ChannelMapping is the thread's active channel_mappings row.
type ChannelMapping struct {
	Platform, ExternalUserID string
}

// AnalysesInputs is what the sections read.
type AnalysesInputs struct {
	ThreadID string
	// Messages is turn.messages (TurnMessages' Prompt).
	Messages []*jsonx.Object
	// ToolKeys is opts.toolKeys; Source opts.source (HasSource: present).
	ToolKeys  any
	Source    any
	HasSource bool
	// The thread row (HasThread false: getThreadById found none).
	HasThread      bool
	ThreadSkillIDs any
	Cron           bool
	// DefaultSelection is settings chat.defaultSkillSelection (nil: unset).
	DefaultSelection any
	// Skills are getEnabledSkills() inside the project allow list, in its
	// order: each skill's object (id, name, description).
	Skills []*jsonx.Object
	// MCP is mcpToolsForAnalysis: the enabled servers' tools.
	MCP []AnalysisMCPTool
	// ToolModel / MemoryToolModel are getEffectiveToolModel's and
	// getMemoryToolModel's model ("" for none); a *Why says Go cannot
	// resolve it as Node would.
	ToolModel, ToolModelWhy             string
	MemoryToolModel, MemoryToolModelWhy string
	// Mapping is the channel_mappings row (nil: none).
	Mapping        *ChannelMapping
	RelayConnected bool
}

var idTag = lazyre.New(`\[id:([0-9]+)\]`)

// messageText is extractTextFromUIMessage; ok=false where it throws.
func messageText(m *jsonx.Object) (string, bool) {
	if m == nil {
		return "", false
	}
	pv := m.Val("parts")
	if !jsonx.Truthy(pv) {
		return "", true
	}
	parts, isArr := pv.([]any)
	if !isArr {
		return "", false // .filter of a non-array
	}
	out, first := "", true
	for _, p := range parts {
		if p == nil {
			return "", false
		}
		o, _ := jsonx.AsObject(p)
		if o == nil {
			continue
		}
		if t, isStr := o.Val("text").(string); o.Val("type") == "text" && isStr {
			if !first {
				out += "\n"
			}
			out += t
			first = false
		}
	}
	return out, true
}

// substring16 is text.substring(0, n); ok=false where it leaves half a
// surrogate pair.
func substring16(text string, n int) (string, bool) {
	u := utf16.Encode([]rune(text))
	if len(u) <= n {
		return text, true
	}
	if splitsPair(u, n) {
		return "", false
	}
	return string(utf16.Decode(u[:n])), true
}

// AnalysesSections builds the frame's sections (tools, memory, skills; an
// absent one is not set). why != "": Go cannot build them as Node would.
func AnalysesSections(in AnalysesInputs) (*jsonx.Object, string) {
	idx := -1
	for i := len(in.Messages) - 1; i >= 0; i-- {
		if in.Messages[i] != nil && in.Messages[i].Val("role") == "user" {
			idx = i
			break
		}
	}
	var last *jsonx.Object
	if idx >= 0 {
		last = in.Messages[idx]
	}
	text, ok := AnalysisInputText(last)
	if !ok {
		return nil, "analysis input: a null part or a cut surrogate pair"
	}
	raw := ""
	if last != nil {
		if raw, ok = messageText(last); !ok {
			return nil, "the user message's text: Node throws"
		}
	}
	has := jsonx.TrimJS(text) != ""
	context := []any{}
	if has && idx >= 2 {
		for i := idx - 2; i < idx; i++ {
			m := in.Messages[i]
			if m == nil {
				return nil, "context: a null message"
			}
			role := m.Val("role")
			if role != "user" && role != "assistant" {
				continue
			}
			t, ok := messageText(m)
			if !ok {
				return nil, "context: Node throws on a message's parts"
			}
			if jsonx.TrimJS(t) == "" {
				continue
			}
			cut, ok := substring16(t, 500)
			if !ok {
				return nil, "context: a cut surrogate pair"
			}
			c := jsonx.NewObject()
			c.Set("role", role)
			c.Set("text", cut)
			context = append(context, c)
		}
	}
	autoTool := false
	if keys, isArr := in.ToolKeys.([]any); isArr && len(keys) == 1 && keys[0] == AutoToolSelection {
		autoTool = true
	}
	def, isStr := "auto", true
	if in.DefaultSelection != nil {
		def, isStr = in.DefaultSelection.(string)
	}
	autoSkill := in.ThreadSkillIDs == AutoSkillSelection || (in.ThreadSkillIDs == nil && isStr && def == "auto")
	if in.HasThread && in.Cron {
		autoTool, autoSkill = false, false
	}
	skills := []any{}
	if autoSkill {
		for _, sk := range in.Skills {
			o := jsonx.NewObject()
			for _, k := range []string{"id", "name", "description"} {
				if v, present := sk.Get(k); present {
					o.Set(k, v)
				}
			}
			skills = append(skills, o)
		}
	}
	newPicks := !(in.HasSource && in.Source == "background-resume")
	analyzesTools := newPicks && autoTool && has
	analyzesSkills := newPicks && autoSkill && has && len(skills) > 0
	toolModel := ""
	if analyzesTools || analyzesSkills { // needsToolModel
		if in.ToolModelWhy != "" {
			return nil, "tool model: " + in.ToolModelWhy
		}
		toolModel = in.ToolModel
	}
	_, _, goRuns := SplitModel(toolModel)
	out := jsonx.NewObject()
	if analyzesTools && goRuns {
		mcp := make([]any, len(in.MCP))
		for i, t := range in.MCP {
			o := jsonx.NewObject()
			o.Set("id", t.ID)
			o.Set("name", t.Name)
			desc := t.Description
			if desc == "" {
				desc = t.Name
			}
			o.Set("description", desc)
			o.Set("serverName", t.ServerName)
			mcp[i] = o
		}
		s := jsonx.NewObject()
		s.Set("message", text)
		s.Set("context", context)
		s.Set("mcpTools", mcp)
		s.Set("model", toolModel)
		s.Set("relayConnected", in.RelayConnected)
		out.Set("tools", s)
	}
	if has {
		if in.MemoryToolModelWhy != "" {
			return nil, "memory tool model: " + in.MemoryToolModelWhy
		}
		userID, platform := "", ""
		if in.Mapping != nil {
			platform = in.Mapping.Platform
			userID = in.Mapping.Platform + ":" + in.Mapping.ExternalUserID
		}
		if m := idTag.FindStringSubmatch(raw); m != nil {
			userID = memplatform.ForID(platform, m[1]) + ":" + m[1]
		}
		s := jsonx.NewObject()
		s.Set("message", text)
		s.Set("threadId", in.ThreadID)
		if in.Mapping != nil || userID != "" {
			s.Set("userId", userID)
		}
		if in.MemoryToolModel != "" {
			s.Set("toolModel", in.MemoryToolModel)
		}
		out.Set("memory", s)
	}
	if analyzesSkills && goRuns {
		s := jsonx.NewObject()
		s.Set("message", text)
		s.Set("skills", skills)
		s.Set("context", context)
		s.Set("model", toolModel)
		out.Set("skills", s)
	}
	return out, ""
}
