package acpsession

import "github.com/yetone/alma/server-go/internal/lazyre"

// acp-proxy-model.ts: which model the local Anthropic proxy sends upstream
// for a Claude Code ACP session linked to another provider.

// ModelMapping is provider.acpModelMapping.
type ModelMapping struct {
	DefaultModel  string `json:"defaultModel,omitempty"`
	OpusModel     string `json:"opusModel,omitempty"`
	SonnetModel   string `json:"sonnetModel,omitempty"`
	HaikuModel    string `json:"haikuModel,omitempty"`
	SubagentModel string `json:"subagentModel,omitempty"`
}

// MappedModelIDs is acpMappedModelIds: the explicit mapping entries, once each.
func MappedModelIDs(m *ModelMapping) []string {
	if m == nil {
		return []string{}
	}
	ids := []string{}
	seen := map[string]bool{}
	for _, v := range []string{m.DefaultModel, m.OpusModel, m.SonnetModel, m.HaikuModel, m.SubagentModel} {
		if id := jsTrim(v); id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

var contextSuffixRE = lazyre.New(`\[[^\]]*\]$`)

// ResolveProxyModel is resolveAcpProxyModel.
func ResolveProxyModel(requestModel any, sessionTarget string, knownModels []string) string {
	requested := ""
	if s, ok := requestModel.(string); ok {
		requested = jsTrim(s)
	}
	if requested != "" {
		known := map[string]bool{}
		for _, m := range knownModels {
			if t := jsTrim(m); t != "" {
				known[t] = true
			}
		}
		if known[requested] {
			return requested
		}
		if base := contextSuffixRE.ReplaceAllString(requested, ""); known[base] {
			return base
		}
	}
	if sessionTarget != "" {
		return sessionTarget
	}
	return requested
}
