package turns

import (
	"log"
	"os"
	"strings"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
)

// streamTurn's prepareStep wrapper, after prepareStepBody: the vision strip,
// the per-step cache-marker refresh, and what the step really sent.

// withoutEmptyTextToolOutput removes {type:'text', text:”} items from a tool
// result's content array. Strict Anthropic-compatible endpoints (Kimi coding
// plan among them) reject an explicit empty text block inside
// tool_result.content with HTTP 400 "text content is empty" on every turn once
// it is in history. Whitespace-only text (" ", "\n") is accepted and kept.
// When every item was an empty text block, falls back to a text output holding
// the JSON of the original content output so tool_result still has a non-empty
// body. Returns the original pointer and 0 when nothing changed.
func withoutEmptyTextToolOutput(out *provider.ToolResultOutput) (*provider.ToolResultOutput, int) {
	if out == nil || out.Type != "content" {
		return out, 0
	}
	empty := 0
	for _, c := range out.Content {
		if c.Type == "text" && c.Text == "" {
			empty++
		}
	}
	if empty == 0 {
		return out, 0
	}
	kept := make([]provider.ToolResultContent, 0, len(out.Content)-empty)
	for _, c := range out.Content {
		if c.Type == "text" && c.Text == "" {
			continue
		}
		kept = append(kept, c)
	}
	next := *out
	if len(kept) == 0 {
		next.Type = "text"
		next.Value = jsjson.MarshalString(out)
		next.Content = nil
	} else {
		next.Content = kept
	}
	return &next, empty
}

// stripEmptyToolResultTexts applies withoutEmptyTextToolOutput to tool-role
// tool results. Returns the original slice and 0 when nothing changed; never
// mutates the input messages or their parts in place.
func stripEmptyToolResultTexts(msgs []ai.ModelMessage) ([]ai.ModelMessage, int) {
	total := 0
	out := append([]ai.ModelMessage(nil), msgs...)
	for mi := range out {
		m := &out[mi]
		if m.Role != "tool" {
			continue
		}
		var newParts []ai.ModelPart
		for pi, p := range m.Parts {
			no, n := withoutEmptyTextToolOutput(p.Output)
			if n > 0 {
				if newParts == nil {
					newParts = append([]ai.ModelPart(nil), m.Parts[:pi]...)
				}
				np := p
				np.Output = no
				newParts = append(newParts, np)
				total += n
			} else if newParts != nil {
				newParts = append(newParts, p)
			}
		}
		if newParts != nil {
			m.Parts = newParts
		}
	}
	if total == 0 {
		return msgs, 0
	}
	return out, total
}

// promptCacheProviderOptions is PROMPT_CACHE_PROVIDER_OPTIONS (server.ts).
func promptCacheProviderOptions() []struct {
	provider string
	opts     func() *jsjson.Object
} {
	type entry = struct {
		provider string
		opts     func() *jsjson.Object
	}
	out := []entry{
		{"anthropic", func() *jsjson.Object { return jsjson.Obj("cacheControl", jsjson.Obj("type", "ephemeral")) }},
		{"openrouter", func() *jsjson.Object { return jsjson.Obj("cacheControl", jsjson.Obj("type", "ephemeral")) }},
		{"bedrock", func() *jsjson.Object { return jsjson.Obj("cachePoint", jsjson.Obj("type", "default")) }},
		{"openaiCompatible", func() *jsjson.Object { return jsjson.Obj("cache_control", jsjson.Obj("type", "ephemeral")) }},
		{"copilot", func() *jsjson.Object { return jsjson.Obj("copilot_cache_control", jsjson.Obj("type", "ephemeral")) }},
	}
	if os.Getenv("ALMA_NO_OPENAI_CACHE_CONTROL") == "1" {
		kept := out[:0]
		for _, e := range out {
			if e.provider != "openaiCompatible" {
				kept = append(kept, e)
			}
		}
		out = kept
	}
	return out
}

// stripCacheProviderOptions removes the keys applyCaching merged in; the
// same map comes back (ok=false) when there were none, nil when nothing is left.
func stripCacheProviderOptions(po provider.ProviderOptions) (provider.ProviderOptions, bool) {
	if po == nil {
		return nil, false
	}
	result := make(provider.ProviderOptions, len(po))
	for k, v := range po {
		result[k] = v
	}
	changed := false
	for _, e := range promptCacheProviderOptions() {
		cur := result[e.provider]
		if cur == nil {
			continue
		}
		next := cur.Clone()
		for _, k := range e.opts().Keys() {
			if next.Has(k) {
				next.Delete(k)
				changed = true
			}
		}
		if next.Len() == 0 {
			delete(result, e.provider)
		} else {
			result[e.provider] = next
		}
	}
	if !changed {
		return po, false
	}
	if len(result) == 0 {
		return nil, true
	}
	return result, true
}

// mergeCacheProviderOptions is deepMergeProviderOptions(po ?? {}, PROMPT_CACHE_PROVIDER_OPTIONS).
func mergeCacheProviderOptions(po provider.ProviderOptions) provider.ProviderOptions {
	out := make(provider.ProviderOptions, len(po)+5)
	for k, v := range po {
		out[k] = v
	}
	for _, e := range promptCacheProviderOptions() {
		src := e.opts()
		if cur, ok := out[e.provider]; ok && cur != nil {
			m := cur.Clone()
			for _, k := range src.Keys() {
				v, _ := src.Get(k)
				m.Set(k, v)
			}
			out[e.provider] = m
		} else {
			out[e.provider] = src
		}
	}
	return out
}

// refreshCacheMarkers re-points the conversation cache breakpoints at the
// step's tail: stale non-system markers are stripped and the last two
// non-system messages marked again (applyCaching: message level for
// anthropic/bedrock, else on the last content part). Never mutates msgs.
func refreshCacheMarkers(msgs []ai.ModelMessage, providerType string) []ai.ModelMessage {
	var nonSystem []int
	for i, m := range msgs {
		if m.Role != "system" {
			nonSystem = append(nonSystem, i)
		}
	}
	if len(nonSystem) == 0 {
		return msgs
	}
	next := append([]ai.ModelMessage(nil), msgs...)
	for _, i := range nonSystem {
		m := &next[i]
		if po, changed := stripCacheProviderOptions(m.ProviderOptions); changed {
			m.ProviderOptions = po
		}
		if m.Parts != nil {
			var parts []ai.ModelPart
			for j, part := range m.Parts {
				po, changed := stripCacheProviderOptions(part.ProviderOptions)
				if !changed {
					continue
				}
				if parts == nil {
					parts = append([]ai.ModelPart(nil), m.Parts...)
				}
				parts[j].ProviderOptions = po
			}
			if parts != nil {
				m.Parts = parts
			}
		}
	}
	tail := nonSystem
	if len(tail) > 2 {
		tail = tail[len(tail)-2:]
	}
	messageLevel := strings.Contains(providerType, "anthropic") || strings.Contains(providerType, "bedrock")
	for _, i := range tail {
		m := &next[i]
		if !messageLevel && m.Parts != nil && len(m.Parts) > 0 {
			parts := append([]ai.ModelPart(nil), m.Parts...)
			last := &parts[len(parts)-1]
			last.ProviderOptions = mergeCacheProviderOptions(last.ProviderOptions)
			m.Parts = parts
			continue
		}
		m.ProviderOptions = mergeCacheProviderOptions(m.ProviderOptions)
	}
	return next
}

const (
	toolImageNoticeUnsupported = "[image not loaded: the current model has no vision capability]"
	toolImageNoticeUnconfirmed = "[image not loaded: the current model is not confirmed to support image input]"
)

func isImageType(typ, mediaType string) bool {
	switch typ {
	case "image", "image-data", "image-url":
		return true
	case "file", "file-data", "media":
		return strings.HasPrefix(mediaType, "image/")
	}
	return false
}

// stripImagesForNonVisionModel is visionImagePolicy.ts: only an explicit
// vision === true lets a tool-result image through; a user's own image part
// is withheld only from a model known not to see (vision === false), since
// an unconfirmed model mostly does and a refusal takes the image-rejection
// retry. Returns msgs itself when nothing was stripped.
func stripImagesForNonVisionModel(msgs []ai.ModelMessage, vision *bool) []ai.ModelMessage {
	if vision != nil && *vision {
		return msgs
	}
	notice := toolImageNoticeUnconfirmed
	if vision != nil {
		notice = toolImageNoticeUnsupported
	}
	stripped := 0
	var out []ai.ModelMessage
	set := func(i int, m ai.ModelMessage) {
		if out == nil {
			out = append([]ai.ModelMessage(nil), msgs...)
		}
		out[i] = m
	}
	for i, m := range msgs {
		if m.Parts == nil {
			continue
		}
		switch m.Role {
		case "user":
			if vision == nil {
				continue
			}
			var parts []ai.ModelPart
			for j, p := range m.Parts {
				if !isImageType(p.Type, p.MediaType) {
					continue
				}
				if parts == nil {
					parts = append([]ai.ModelPart(nil), m.Parts...)
				}
				parts[j] = ai.ModelPart{Type: "text", Text: notice}
				stripped++
			}
			if parts != nil {
				m.Parts = parts
				set(i, m)
			}
		case "tool":
			var parts []ai.ModelPart
			for j, p := range m.Parts {
				if p.Output == nil || p.Output.Type != "content" {
					continue
				}
				var content []provider.ToolResultContent
				for k, c := range p.Output.Content {
					if !isImageType(c.Type, c.MediaType) {
						continue
					}
					if content == nil {
						content = append([]provider.ToolResultContent(nil), p.Output.Content...)
					}
					content[k] = provider.ToolResultContent{Type: "text", Text: notice}
					stripped++
				}
				if content == nil {
					continue
				}
				if parts == nil {
					parts = append([]ai.ModelPart(nil), m.Parts...)
				}
				o := *p.Output
				o.Content = content
				parts[j].Output = &o
			}
			if parts != nil {
				m.Parts = parts
				set(i, m)
			}
		}
	}
	if stripped == 0 {
		return msgs
	}
	v := "undefined"
	if vision != nil {
		v = "false"
	}
	log.Printf("[visionImagePolicy] stripped %d image block(s) bound for a model without confirmed vision (vision=%s)", stripped, v)
	return out
}

// messagesContainImages: a user message or tool result still carries an image.
func messagesContainImages(msgs []ai.ModelMessage) bool {
	for _, m := range msgs {
		switch m.Role {
		case "user":
			for _, p := range m.Parts {
				if isImageType(p.Type, p.MediaType) {
					return true
				}
			}
		case "tool":
			for _, p := range m.Parts {
				if p.Output == nil || p.Output.Type != "content" {
					continue
				}
				for _, c := range p.Output.Content {
					if isImageType(c.Type, c.MediaType) {
						return true
					}
				}
			}
		}
	}
	return false
}

// modelPartSignature is thinkingBinding.ts's thinkingSignatureOf on a model
// message part (convertToModelMessages puts it in providerOptions).
func modelPartSignature(p ai.ModelPart) string {
	if p.Type != "reasoning" {
		return ""
	}
	a := p.ProviderOptions["anthropic"]
	if a == nil {
		return ""
	}
	for _, k := range []string{"signature", "redactedData"} {
		if v, ok := a.Get(k); ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

// bindsThinking is thinkingBinding.ts's: whether the provider ties a thinking
// block to the prefix it was made under, as Claude does. Kimi's coding plan
// speaks the same protocol without that rule; dropping the thinking there
// turned thinking off after a compaction, which K3.2 Flash refuses ("does not
// support disabled thinking mode").
func bindsThinking(providerType string) bool {
	return providerType != "kimi-coding-plan"
}

// thinkingDisabledProviderOptions is THINKING_DISABLED_PROVIDER_OPTIONS.
func thinkingDisabledProviderOptions() provider.ProviderOptions {
	return provider.ProviderOptions{"anthropic": jsjson.Obj("thinking", jsjson.Obj("type", "disabled"))}
}

// dropUnboundThinking is thinkingBinding.ts's: the first stale thinking
// block and every thinking block after it go; the same slice comes back when
// nothing is stale. disable reports that the open tool loop lost its thinking.
func dropUnboundThinking(msgs []ai.ModelMessage, isStale func(string) bool) (out []ai.ModelMessage, dropped int, disable bool) {
	firstStale := -1
	for i, m := range msgs {
		if m.Role != "assistant" || m.Parts == nil {
			continue
		}
		for _, p := range m.Parts {
			if s := modelPartSignature(p); s != "" && isStale(s) {
				firstStale = i
				break
			}
		}
		if firstStale >= 0 {
			break
		}
	}
	if firstStale == -1 {
		return msgs, 0, false
	}
	openLoopAssistant := -1
	if len(msgs) > 0 && msgs[len(msgs)-1].Role == "tool" {
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == "assistant" {
				openLoopAssistant = i
				break
			}
		}
	}
	next := make([]ai.ModelMessage, len(msgs))
	for i, m := range msgs {
		next[i] = m
		if i < firstStale || m.Role != "assistant" || m.Parts == nil {
			continue
		}
		var content []ai.ModelPart
		for _, p := range m.Parts {
			if modelPartSignature(p) == "" {
				content = append(content, p)
			}
		}
		removed := len(m.Parts) - len(content)
		if removed == 0 {
			continue
		}
		dropped += removed
		if i == openLoopAssistant {
			disable = true
		}
		if content == nil {
			content = []ai.ModelPart{}
		}
		next[i].Parts = content
	}
	return dropHollowAssistantModelMessages(next), dropped, disable
}
