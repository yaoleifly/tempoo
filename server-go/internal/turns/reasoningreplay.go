package turns

import (
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/openaicompat"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// reasoning-replay.ts: the OpenAI-compatible chat model replays every earlier
// assistant reasoning part as plain `reasoning_content`. A Claude model behind
// a Chat Completions gateway can only take thinking as a signed block, and a
// history carrying its raw chain of thought as text is what OpenCode's
// anti-distillation check blocks (Discord: 琪露诺).

var claudeModelRE = lazyre.New(`(?i)claude`)

// replaysReasoningAsText is a Claude model on the OpenAI-compatible chat model.
func replaysReasoningAsText(m provider.LanguageModel) bool {
	cm, ok := m.(*openaicompat.ChatModel)
	return ok && claudeModelRE.MatchString(cm.ModelID())
}

// stripAssistantReasoning drops assistant reasoning parts; an assistant
// message left empty is dropped rather than sent without content.
func stripAssistantReasoning(prompt provider.Prompt) provider.Prompt {
	changed := false
	out := make(provider.Prompt, 0, len(prompt))
	for _, msg := range prompt {
		if msg.Role != provider.RoleAssistant {
			out = append(out, msg)
			continue
		}
		var content []provider.Part
		for _, p := range msg.Content {
			if p.Type != provider.PartReasoning {
				content = append(content, p)
			}
		}
		if len(content) == len(msg.Content) {
			out = append(out, msg)
			continue
		}
		changed = true
		if len(content) > 0 {
			msg.Content = content
			out = append(out, msg)
		}
	}
	if !changed {
		return prompt
	}
	return out
}

// DeepSeek's thinking mode (and Kimi's) refuses a history in which an
// assistant message carries no `reasoning_content`: "The 'reasoning_content'
// in the thinking mode must be passed back to the API". A reply that thought
// nothing (0 reasoning tokens, so no reasoning part was saved) went out with
// the field left off, because the OpenAI-compatible model only writes it for
// non-empty reasoning. A bot room hit it at once: one bot answered with
// thinking, the next without, and every later turn failed (desktop room on
// DeepSeek through a Magpie routing group, magpie:auto/deepseek-flash).
// Mirrors electron/reasoning-replay.ts.

var deepseekModelRE = lazyre.New(`(?i)deepseek`)

// passesBackEmptyReasoning is a DeepSeek model on the OpenAI-compatible chat
// model, or one whose history already replays reasoning there: every
// assistant message has to carry reasoning_content, empty if it thought nothing.
func passesBackEmptyReasoning(m provider.LanguageModel, prompt provider.Prompt) bool {
	cm, ok := m.(*openaicompat.ChatModel)
	if !ok || claudeModelRE.MatchString(cm.ModelID()) {
		return false
	}
	if deepseekModelRE.MatchString(cm.ModelID()) {
		return true
	}
	for _, msg := range prompt {
		if msg.Role == provider.RoleAssistant && assistantReasoning(msg) != "" {
			return true
		}
	}
	return false
}

func assistantReasoning(msg provider.Message) string {
	r := ""
	for _, p := range msg.Content {
		if p.Type == provider.PartReasoning {
			r += p.Text
		}
	}
	return r
}

// withEmptyReasoningContent gives every assistant message without reasoning
// an explicit `reasoning_content: ""` through providerOptions.openaiCompatible,
// which the OpenAI-compatible converter spreads onto the message.
func withEmptyReasoningContent(prompt provider.Prompt) provider.Prompt {
	var out provider.Prompt
	for i, msg := range prompt {
		if msg.Role != provider.RoleAssistant || assistantReasoning(msg) != "" {
			continue
		}
		if o := msg.ProviderOptions.Get("openaiCompatible"); o != nil && o.Has("reasoning_content") {
			continue
		}
		if out == nil {
			out = append(provider.Prompt(nil), prompt...)
		}
		po := msg.ProviderOptions.Clone()
		if po == nil {
			po = provider.ProviderOptions{}
		}
		var compat *jsjson.Object
		if o := po.Get("openaiCompatible"); o != nil {
			compat = o.Clone()
		} else {
			compat = jsjson.Obj()
		}
		compat.Set("reasoning_content", "")
		po["openaiCompatible"] = compat
		msg.ProviderOptions = po
		out[i] = msg
	}
	if out == nil {
		return prompt
	}
	return out
}
