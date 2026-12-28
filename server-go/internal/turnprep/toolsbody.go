package turnprep

import (
	"os"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// G7 part 6c(b) group 3: the turn_tools frame's sections (catalog, keys,
// dropSkill, toolKeys) from Go's state, compared with Node's frame like
// the prompt bodies (CompareBody) and adopted when they agree. They mirror
// goTurnToolsFrame (electron/turn-tool-keys.ts) as prepareTurnRequest
// calls it: the toolKeysRequest, Object.keys(getPluginToolsForAISDK()),
// mcpClientManager.goStateSeq() and gateSkillTool's Skill.

// BodyToolsInGo is the group's kill switch, ALMA_NODE_GEN_BODY_TOOLS=1
// (and the whole body's).
func BodyToolsInGo() bool {
	return BodyPromptInGo() && os.Getenv("ALMA_NODE_GEN_BODY_TOOLS") != "1"
}

// AutoToolFallback is AUTO_TOOL_FALLBACK (tool-analysis.ts).
var AutoToolFallback = []string{"Read", "Edit", "Write", "Bash", "BashOutput", "KillShell", "Task", "TaskOutput", "Skill"}

// analysisNeverAsked is ANALYSIS_NEVER_ASKED (tool-analysis.ts).
var analysisNeverAsked = map[string]bool{
	"No tool model configured":          true,
	"Invalid tool model format":         true,
	"Tool model provider not available": true,
	"Analysis failed":                   true,
	"Failed to parse response":          true,
}

// ToolsAnalysis is Go's turn_analyses tools answer: whether Node asked
// for the section, and Go's answer to it.
type ToolsAnalysis struct {
	Asked  bool
	Answer any
}

// ToolsFrameInputs are what the sections are read from.
type ToolsFrameInputs struct {
	ThreadID string
	// ToolKeys and EnabledMCP are the send's data.tools and
	// data.enabledMCPServerIds (nil: absent).
	ToolKeys   any
	EnabledMCP any
	// HasThread: the thread row exists (Node's cron check needs one).
	HasThread bool
	Cron      bool
	// ForceNoTools is the model's image-only gate (the send has no noTools).
	ForceNoTools bool
	// ThreadSkillIDs and DefaultSelection are the skill gate's inputs.
	ThreadSkillIDs   any
	DefaultSelection any
	// RawUserText is the last user message's typed text; Messages the
	// turn's UI messages (*jsonx.Object).
	RawUserText string
	Messages    []any
	// PluginTools are the plugin tools' names; PluginToolsWhy when Go
	// cannot tell them.
	PluginTools    []string
	PluginToolsWhy string
	// MCPSeq is Go's published MCP state seq (-1: Node owns MCP).
	MCPSeq int64
	// Analysis is Go's tools analysis answer; NoToolModel: Node's own
	// analysis has no tool model (getEffectiveToolModel names none).
	Analysis    *ToolsAnalysis
	NoToolModel bool
	// SkillIDs, RequiredTools, AutoRequiredTools and PickedRequiredTools are
	// the turn's skills answer (Go's); SkillsWhy when there is none.
	SkillIDs            []string
	RequiredTools       []string
	AutoRequiredTools   []string
	PickedRequiredTools []string
	SkillsWhy           string
	// Guide is the guide body's inputs (group 4), or GuideWhy.
	Guide    *GuideInputs
	GuideWhy string
	// ACP is provider?.type === 'acp' (G279c): the keys body's acp, no
	// skill tools.
	ACP bool
}

// ToolsFrameBodies builds the sections, each a Body for CompareBody.
func ToolsFrameBodies(in ToolsFrameInputs) map[string]Body {
	why := func(w string) map[string]Body {
		return map[string]Body{"catalog": {Why: w}, "keys": {Why: w}, "dropSkill": {Why: w}, "toolKeys": {Why: w}}
	}
	if in.SkillsWhy != "" {
		return why("skills: " + in.SkillsWhy)
	}
	out := map[string]Body{}
	// opts.toolKeys: rides on its own only when it is a list.
	tk, isList := in.ToolKeys.([]any)
	if isList {
		out["toolKeys"] = Body{Value: tk}
	} else {
		out["toolKeys"] = Body{Absent: true}
	}
	// gateSkillTool({Skill: true}, skillGate): Skill goes when the chat has
	// its skills off and the turn none.
	if len(in.SkillIDs) == 0 && skillsChosenOff(in.ThreadSkillIDs, in.DefaultSelection) {
		out["dropSkill"] = Body{Value: true}
	} else {
		out["dropSkill"] = Body{Absent: true}
	}
	if in.PluginToolsWhy != "" {
		out["catalog"] = Body{Why: "plugin tools: " + in.PluginToolsWhy}
	} else {
		c := jsonx.NewObject()
		c.Set("threadId", in.ThreadID)
		pt := make([]any, 0, len(in.PluginTools))
		for _, n := range in.PluginTools {
			pt = append(pt, n)
		}
		c.Set("pluginTools", pt)
		c.Set("mcpSeq", in.MCPSeq)
		out["catalog"] = Body{Value: c}
	}
	out["keys"] = toolsKeysBody(in, tk, isList)
	return out
}

// skillsChosenOff is turn-skill-gate.ts skillsChosenOff.
func skillsChosenOff(threadSkillIDs, def any) bool {
	if l, ok := threadSkillIDs.([]any); ok {
		return len(l) == 0
	}
	return threadSkillIDs == nil && def == "none"
}

// toolsKeysBody is keysBody(toolKeysRequest) (turn-tool-keys.ts).
func toolsKeysBody(in ToolsFrameInputs, tk []any, isList bool) Body {
	parts, ok := toolSearchParts(in.Messages)
	if !ok {
		return Body{Absent: true}
	}
	// opts.toolKeys.length === 1 && opts.toolKeys[0] === AUTO_TOOL_SELECTION, off for a cron thread.
	auto := isList && len(tk) == 1 && tk[0] == "__auto__"
	if in.HasThread && in.Cron {
		auto = false
	}
	var tools, mcpTools any // null: toolAnalysisResult has none
	if auto {
		if jsonx.TrimJS(in.RawUserText) == "" {
			return Body{Why: "auto tools with no typed text (the analysis text reads attachments too)"}
		}
		var res *jsonx.Object
		switch a := in.Analysis; {
		case a != nil && a.Asked:
			ans, _ := jsonx.AsObject(a.Answer)
			switch {
			case ans == nil:
				return Body{Why: "tools analysis: no answer"}
			case ans.Has("result"):
				res, _ = jsonx.AsObject(ans.Val("result"))
			case ans.Val("timeout") == true:
			default:
				return Body{Why: "tools analysis: Node ran its own (Go's fallback)"}
			}
		case in.NoToolModel:
			res = jsonx.NewObject() // analyzeToolsForMessage: "No tool model configured"
			res.Set("tools", []any{})
			res.Set("mcpTools", []any{})
			res.Set("reasoning", "No tool model configured")
		default:
			return Body{Why: "tools analysis ran in Node"}
		}
		tools, mcpTools = toolPicksOrFallback(res)
	}
	enabled := in.EnabledMCP // opts.enabledMCPServerIds || []
	if !jsonx.Truthy(enabled) {
		enabled = []any{}
	}
	toolKeys := any([]any{}) // opts.toolKeys ?? []
	if in.ToolKeys != nil {
		toolKeys = in.ToolKeys
	}
	noTools := in.ForceNoTools
	required := []any{}
	if !noTools && !in.ACP {
		for _, t := range in.RequiredTools {
			required = append(required, t)
		}
	}
	b := jsonx.NewObject()
	b.Set("threadId", in.ThreadID)
	b.Set("toolKeys", toolKeys)
	b.Set("auto", auto)
	b.Set("analysisTools", tools)
	b.Set("analysisMcpTools", mcpTools)
	b.Set("enabledMCPServerIds", enabled)
	b.Set("mcpSeq", in.MCPSeq)
	b.Set("toolSearchParts", parts)
	b.Set("noTools", noTools)
	b.Set("skillRequiredTools", required)
	if !noTools && !in.ACP {
		if len(in.AutoRequiredTools) > 0 {
			autoTools := make([]any, 0, len(in.AutoRequiredTools))
			for _, t := range in.AutoRequiredTools {
				autoTools = append(autoTools, t)
			}
			b.Set("skillAutoTools", autoTools)
		}
		if len(in.PickedRequiredTools) > 0 {
			pickedTools := make([]any, 0, len(in.PickedRequiredTools))
			for _, t := range in.PickedRequiredTools {
				pickedTools = append(pickedTools, t)
			}
			b.Set("skillPickedTools", pickedTools)
		}
	}
	if in.ACP {
		b.Set("acp", true)
	}
	return Body{Value: b}
}

// toolPicksOrFallback is tool-analysis.ts toolPicksOrFallback, as the keys
// body reads it (tools ?? null, mcpTools ?? null).
func toolPicksOrFallback(r *jsonx.Object) (tools, mcpTools any) {
	if r != nil && !jsonx.Truthy(r.Val("error")) {
		reason, _ := r.Val("reasoning").(string)
		if !(reason != "" && analysisNeverAsked[reason]) {
			return r.Val("tools"), r.Val("mcpTools")
		}
	}
	fb := make([]any, 0, len(AutoToolFallback))
	for _, t := range AutoToolFallback {
		fb = append(fb, t)
	}
	mcp := any([]any{})
	if r != nil && r.Val("mcpTools") != nil {
		mcp = r.Val("mcpTools")
	}
	return fb, mcp
}

// toolSearchParts is turn-tool-keys.ts toolSearchParts: the tool-ToolSearch
// parts in order, or false when a message's parts are not a list of objects.
func toolSearchParts(messages []any) ([]any, bool) {
	out := []any{}
	for _, m := range messages {
		msg, ok := jsonx.AsObject(m)
		if !ok {
			continue
		}
		p := msg.Val("parts")
		if !jsonx.Truthy(p) {
			continue
		}
		var list []any
		switch l := p.(type) {
		case []any:
			list = l
		case []*jsonx.Object:
			for _, o := range l {
				list = append(list, o)
			}
		default:
			return nil, false
		}
		for _, part := range list {
			po, ok := jsonx.AsObject(part)
			if !ok || po == nil {
				return nil, false
			}
			if po.Val("type") == "tool-ToolSearch" {
				out = append(out, po)
			}
		}
	}
	return out, true
}

// SkillsRequired is a skills answer's requiredTools (nil: none).
func SkillsRequired(v any) []string {
	sec, _ := jsonx.AsObject(v)
	if sec == nil {
		return nil
	}
	res, _ := jsonx.AsObject(sec.Val("result"))
	if res == nil {
		return nil
	}
	l, _ := stringList(res.Val("requiredTools"))
	return l
}

// SkillsAutoTools is a skills answer's autoRequiredTools and pickedRequiredTools.
func SkillsAutoTools(v any) (autoTools, pickedTools []string) {
	sec, _ := jsonx.AsObject(v)
	if sec == nil {
		return nil, nil
	}
	res, _ := jsonx.AsObject(sec.Val("result"))
	if res == nil {
		return nil, nil
	}
	autoTools, _ = stringList(res.Val("autoRequiredTools"))
	pickedTools, _ = stringList(res.Val("pickedRequiredTools"))
	return autoTools, pickedTools
}
