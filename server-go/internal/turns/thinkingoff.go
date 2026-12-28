package turns

import (
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// electron/thinking-off.ts: how a model behind an OpenAI-style endpoint is
// told not to think. These families think unless the request says otherwise,
// so leaving the effort out, which is what Off used to do, left them thinking
// at the vendor's default (X: @wonderfulvvorld, DeepSeek behind a gateway).
//
// Only families whose vendor documents an off switch are here. A model that
// always reasons (GLM-5.3 and later, Kimi K3, DeepSeek R1, a "-thinking" id)
// refuses the switch, and is sent nothing, as before.

var (
	thinkingOnlyRE = lazyre.New(`(?i)thinking|reasoner|distill|(?:^|[^a-z0-9])(?:r1|qwq)(?:$|[^a-z0-9])`)
	glmVersionRE   = lazyre.New(`(?i)(?:^|[^a-z0-9])glm[-_]?(\d+)(?:[.\-_p](\d{1,2}))?(?:$|[^\d.b])`)
	doubaoSeedRE   = lazyre.New(`(?i)doubao-seed`)
	qwenHybridRE   = lazyre.New(`(?i)(?:^|[^a-z0-9])qwen-?(?:[3-9]|plus|flash|turbo)`)
)

// thinkingOffFields is thinkingOffFields: the Chat Completions fields that
// turn modelID's thinking off, nil when there are none to send.
func thinkingOffFields(modelID string) *jsjson.Object {
	if thinkingOnlyRE.MatchString(modelID) {
		return nil
	}
	disabled := func() *jsjson.Object { return jsjson.Obj("thinking", jsjson.Obj("type", "disabled")) }
	switch {
	case strings.Contains(strings.ToLower(modelID), "deepseek"):
		return disabled()
	case doubaoSeedRE.MatchString(modelID):
		return disabled()
	case qwenHybridRE.MatchString(modelID):
		return jsjson.Obj("enable_thinking", false)
	}
	if v, ok := glmVersion(modelID); ok && v >= 405 && v <= 502 {
		return disabled()
	}
	return nil
}

// glmVersion is a GLM id's version as major*100+minor (glm-5.2, glm-5-2-260617
// → 502).
func glmVersion(modelID string) (int, bool) {
	m := glmVersionRE.FindStringSubmatch(modelID)
	if m == nil {
		return 0, false
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return major*100 + minor, true
}

// thinkingOffResponses is thinkingOffResponses: the same over the Responses
// API, whose word for it is effort "none". Nil for a model with no off switch.
func thinkingOffResponses(modelID string) *jsjson.Object {
	if thinkingOffFields(modelID) == nil {
		return nil
	}
	o := jsjson.Obj("reasoningEffort", "none", "reasoningSummary", nil)
	f := forcedResponsesReasoningOptions(modelID)
	for _, k := range f.Keys() {
		v, _ := f.Get(k)
		o.Set(k, v)
	}
	return o
}

// ThinkingOffFields is thinkingOffFields for the tool-model calls.
func ThinkingOffFields(modelID string) *jsjson.Object { return thinkingOffFields(modelID) }

// ThinkingOffResponses is thinkingOffResponses for the tool-model calls.
func ThinkingOffResponses(modelID string) *jsjson.Object { return thinkingOffResponses(modelID) }
