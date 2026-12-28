package turnprep

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// PlainChatInputs is what PlainChat reads of a turn.
type PlainChatInputs struct {
	// ToolKeys and EnabledMCP are the send's own (opts.toolKeys,
	// opts.enabledMCPServerIds); HasSource: the turn is not the user's send.
	ToolKeys   any
	EnabledMCP any
	HasSource  bool
	// The model is an ACP agent's; the thread is headless, isolated, a cron
	// job's or a lead's.
	ACP, Headless, Isolated, Cron, Lead bool
	// Artifacts: the thread's Artifacts are on. ThreadSkillIDs: its skills.
	Artifacts      bool
	ThreadSkillIDs any
	// Messages is the history the model gets. Claude: ClaudeModel.
	Messages []*jsonx.Object
	Claude   bool
}

// PlainChat (electron/plainChat.ts isPlainChat) reports whether the user
// switched everything off for this turn: no tool, no MCP server, no skill
// they picked, no Artifacts. Such a turn is sent no tools at all and the
// short system prompt: a small local model that is handed Alma's tools
// answers worse than the same model on its own (X: @SatoshiSilk).
//
// A turn somebody else started keeps what it had, and so does a Claude model
// with tool calls in its history: that request needs its tools list.
func PlainChat(in PlainChatInputs) bool {
	switch {
	case !emptyList(in.ToolKeys) || !emptyList(in.EnabledMCP):
		return false
	case in.HasSource || in.ACP || in.Headless || in.Isolated || in.Cron || in.Lead || in.Artifacts:
		return false
	}
	if ids, ok := in.ThreadSkillIDs.([]any); ok && len(ids) > 0 {
		return false
	}
	return !(in.Claude && hasToolParts(in.Messages))
}

// ClaudeModel reports whether the request goes out in Anthropic's format
// (providerType, a custom provider's apiFormat) or to a Claude model behind
// another one.
func ClaudeModel(providerType, apiFormat, modelID string) bool {
	return providerType == "anthropic" || providerType == "claude-subscription" ||
		(providerType == "custom" && apiFormat == "anthropic") ||
		strings.Contains(strings.ToLower(modelID), "claude")
}

func emptyList(v any) bool {
	l, ok := v.([]any)
	return ok && len(l) == 0
}

func hasToolParts(messages []*jsonx.Object) bool {
	for _, m := range messages {
		parts, _ := m.Val("parts").([]any)
		for _, p := range parts {
			o, ok := jsonx.AsObject(p)
			if !ok || o == nil {
				continue
			}
			if t, _ := o.Val("type").(string); t == "dynamic-tool" || strings.HasPrefix(t, "tool-") {
				return true
			}
		}
	}
	return false
}
