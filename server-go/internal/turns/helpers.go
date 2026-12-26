package turns

import (
	"encoding/json"
	"strings"
	"unicode"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Ports of the small pure helpers streamTurn runs on every snapshot
// (electron/alma-notification-channel.ts, assistantOutput.ts,
// assistant-content.ts, cut-off-tool-input.ts, server.ts mergeInjectedParts).

const (
	notificationOpen  = "<alma_notification>"
	notificationClose = "</alma_notification>"
)

// withholdPartialTagSuffix drops the longest suffix of s that is a proper
// prefix of the opening tag (a half-arrived "<alma_no" never flashes).
func withholdPartialTagSuffix(s string) string {
	maxLen := min(len(s), len(notificationOpen)-1)
	for n := maxLen; n > 0; n-- {
		if strings.HasPrefix(notificationOpen, s[len(s)-n:]) {
			return s[:len(s)-n]
		}
	}
	return s
}

// stripNotification is stripAlmaNotification: the text without the hidden
// <alma_notification> channel, plus the last closed notification body.
func stripNotification(text string) (string, string) {
	if !strings.Contains(text, notificationOpen) {
		return withholdPartialTagSuffix(text), ""
	}
	var out strings.Builder
	notification := ""
	i, from := 0, 0
	for {
		rel := strings.Index(text[from:], notificationOpen)
		if rel < 0 {
			out.WriteString(withholdPartialTagSuffix(text[i:]))
			break
		}
		openIdx := from + rel
		contentStart := openIdx + len(notificationOpen)
		if openIdx > 0 && text[openIdx-1] == '`' {
			// "`<alma_notification>`": the tag's name quoted in the reply.
			from = contentStart
			continue
		}
		crel := strings.Index(text[contentStart:], notificationClose)
		if crel < 0 || utf16Len(text[contentStart:contentStart+crel]) > notificationMaxBody {
			if utf16Len(text[contentStart:]) > notificationMaxBody {
				// No close nearby: the name written in the reply (Discord: Ian).
				from = contentStart
				continue
			}
			out.WriteString(text[i:openIdx])
			break // body / close still streaming: hide the rest
		}
		out.WriteString(text[i:openIdx])
		closeIdx := contentStart + crel
		if body := jsTrim(text[contentStart:closeIdx]); body != "" {
			notification = body
		}
		i = closeIdx + len(notificationClose)
		from = i
	}
	return out.String(), notification
}

// notificationMaxBody is ALMA_NOTIFICATION_MAX_BODY: an open tag with no close
// within this many characters (UTF-16 units, as in JS) is text, not the channel.
const notificationMaxBody = 1000

// stripNotificationFromParts applies stripNotification to text parts (new
// text) and tool-AttemptCompletion input/output.result (in place, trimEnd'd
// when changed). It returns the last notification found.
func stripNotificationFromParts(parts []ai.UIMessagePart) string {
	notification := ""
	for i := range parts {
		p := &parts[i]
		switch p.Type {
		case "text":
			text, n := stripNotification(p.Text)
			if n != "" {
				notification = n
			}
			p.Text = text
		case "tool-AttemptCompletion":
			for _, holder := range []any{p.Input, p.Output} {
				o, ok := holder.(*jsjson.Object)
				if !ok || o == nil {
					continue
				}
				v, _ := o.Get("result")
				s, ok := v.(string)
				if !ok {
					continue
				}
				text, n := stripNotification(s)
				if n != "" {
					notification = n
				}
				if text != s {
					o.Set("result", strings.TrimRightFunc(text, isJSSpace))
				}
			}
		}
	}
	return notification
}

// injectedPart is one out-of-band part queued for the assistant row.
type injectedPart struct {
	AfterToolCallID *string          `json:"afterToolCallId"`
	Part            ai.UIMessagePart `json:"part"`
}

// mergeInjectedParts is mergeInjectedParts: each queued part after its tool
// call, the ones whose tool call is not in this snapshot yet at the tail,
// then the trailing ones.
func mergeInjectedParts(parts []ai.UIMessagePart, buf []injectedPart) []ai.UIMessagePart {
	if len(buf) == 0 {
		return parts
	}
	byTool := map[string][]ai.UIMessagePart{}
	var toolOrder []string
	var trailing []ai.UIMessagePart
	for _, inj := range buf {
		if inj.AfterToolCallID != nil && *inj.AfterToolCallID != "" {
			id := *inj.AfterToolCallID
			if _, ok := byTool[id]; !ok {
				toolOrder = append(toolOrder, id)
			}
			byTool[id] = append(byTool[id], inj.Part.Clone())
		} else {
			trailing = append(trailing, inj.Part.Clone())
		}
	}
	out := make([]ai.UIMessagePart, 0, len(parts)+len(buf))
	placed := map[string]bool{}
	for _, p := range parts {
		out = append(out, p)
		if p.ToolCallID != "" {
			if arr, ok := byTool[p.ToolCallID]; ok {
				out = append(out, arr...)
				placed[p.ToolCallID] = true
			}
		}
	}
	for _, id := range toolOrder {
		if !placed[id] {
			out = append(out, byTool[id]...)
		}
	}
	return append(out, trailing...)
}

func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0xfeff, 0x2028, 0x2029:
		return true
	}
	return unicode.Is(unicode.Zs, r)
}

func jsTrim(s string) string { return strings.TrimFunc(s, isJSSpace) }

func nonBlankString(v any) bool {
	s, ok := v.(string)
	return ok && jsTrim(s) != ""
}

func objString(v any, key string) any {
	o, ok := v.(*jsjson.Object)
	if !ok || o == nil {
		return nil
	}
	x, _ := o.Get(key)
	return x
}

func extraValue(p *ai.UIMessagePart, key string) any {
	if p.Extra == nil {
		return nil
	}
	v, _ := p.Extra.Get(key)
	return v
}

// hasUserVisibleOutput is hasUserVisibleAssistantOutput.
func hasUserVisibleOutput(parts []ai.UIMessagePart) bool {
	for i := range parts {
		p := &parts[i]
		switch p.Type {
		case "text", "output_text":
			text := p.Text
			if p.Type == "output_text" {
				if s, ok := extraValue(p, "text").(string); ok {
					text = s
				}
			}
			if jsTrim(text) != "" {
				return true
			}
		case "tool-AttemptCompletion":
			if nonBlankString(objString(p.Output, "result")) || nonBlankString(objString(p.Input, "result")) {
				return true
			}
		case "file", "image", "output_image":
			if jsTrim(p.URL) != "" || nonBlankString(p.Data) || nonBlankString(extraValue(p, "url")) || nonBlankString(extraValue(p, "data")) {
				return true
			}
			if img := extraValue(p, "image"); img != nil && !ai.IsJSNull(img) {
				return true
			}
		}
	}
	return false
}

func isToolType(t string) bool { return t == "dynamic-tool" || strings.HasPrefix(t, "tool-") }

// hasExecutedToolWork is hasExecutedToolWork.
func hasExecutedToolWork(parts []ai.UIMessagePart) bool {
	for _, p := range parts {
		if isToolType(p.Type) && (p.State == ai.ToolStateOutputAvailable || p.State == ai.ToolStateOutputError) {
			return true
		}
	}
	return false
}

// isChannelSource reports whether a turn source originates from an external
// messaging channel bridge (where a model may intentionally stay silent).
func isChannelSource(source string) bool {
	switch source {
	case "feishu", "lark", "telegram", "telegram-group", "discord", "weixin", "dingtalk", "raft":
		return true
	}
	return false
}

func hasClosedNotificationTag(text string) bool {
	openIdx := strings.Index(text, notificationOpen)
	if openIdx < 0 {
		return false
	}
	return strings.Index(text[openIdx+len(notificationOpen):], notificationClose) >= 0
}

// isSilentNotificationOnlyTurn reports whether a channel turn ended cleanly
// (finishReason == "stop") after emitting only a stripped <alma_notification>
// block and no visible reply text. That is intentional voluntary silence, not
// an upstream LLM_EMPTY_STREAM failure.
func isSilentNotificationOnlyTurn(last *ai.StepResult, notification string, isChannel bool) bool {
	if !isChannel || last == nil || last.FinishReason != "stop" {
		return false
	}
	if notification == "" && !hasClosedNotificationTag(last.Text()) {
		return false
	}
	if last.Usage.OutputTokens != nil && *last.Usage.OutputTokens == 0 {
		return false
	}
	return true
}

// assistantResponseText is getAssistantResponseText.
func assistantResponseText(parts []ai.UIMessagePart) string {
	var texts []string
	completion := ""
	for i := range parts {
		p := &parts[i]
		switch p.Type {
		case "text":
			texts = append(texts, p.Text)
		case "tool-AttemptCompletion":
			result := objString(p.Output, "result")
			if !nonBlankString(result) {
				result = objString(p.Input, "result")
			}
			if nonBlankString(result) {
				completion = jsTrim(result.(string))
			}
		}
	}
	text := jsTrim(strings.Join(texts, "\n"))
	if completion == "" || strings.Contains(text, completion) {
		return text
	}
	if text != "" {
		return text + "\n\n" + completion
	}
	return completion
}

var fenceRE = lazyre.New("(?is)^```(?:json)?\\s*(.*?)\\s*```$")

// isToolSelectionPayloadText is isToolSelectionPayloadText: the text is only
// a tool-routing payload ({"tools": [...], "reasoning": "..."}).
func isToolSelectionPayloadText(text string) bool {
	body := jsTrim(text)
	if m := fenceRE.FindStringSubmatch(body); m != nil {
		body = jsTrim(m[1])
	}
	if !strings.HasPrefix(body, "{") || !strings.HasSuffix(body, "}") {
		return false
	}
	v, err := jsjson.Decode([]byte(body))
	if err != nil {
		return false
	}
	o, ok := v.(*jsjson.Object)
	if !ok || o == nil {
		return false
	}
	if !o.Has("tools") {
		return false
	}
	for _, k := range o.Keys() {
		if k != "tools" && k != "mcpTools" && k != "reasoning" {
			return false
		}
	}
	isStringArray := func(v any) bool {
		arr, ok := v.([]any)
		if !ok {
			return false
		}
		for _, x := range arr {
			if _, ok := x.(string); !ok {
				return false
			}
		}
		return true
	}
	if t, _ := o.Get("tools"); !isStringArray(t) {
		return false
	}
	if m, ok := o.Get("mcpTools"); ok && !isStringArray(m) {
		return false
	}
	if r, ok := o.Get("reasoning"); ok {
		if _, isStr := r.(string); !isStr {
			return false
		}
	}
	return true
}

// findCutOffToolInput is findCutOffToolInput: the name of a tool whose input
// was still streaming when the stream ended ("" = none).
func findCutOffToolInput(parts []ai.UIMessagePart) string {
	for i := len(parts) - 1; i >= 0; i-- {
		p := parts[i]
		if p.Type == "step-start" {
			continue
		}
		if !isToolType(p.Type) || p.State != ai.ToolStateInputStreaming {
			return ""
		}
		if p.Type == "dynamic-tool" {
			if p.ToolName == "" {
				return "tool"
			}
			return p.ToolName
		}
		return strings.TrimPrefix(p.Type, "tool-")
	}
	return ""
}

// findCutOffToolCallID is findCutOffToolCallId: the id of the call
// findCutOffToolInput names ("" = none).
func findCutOffToolCallID(parts []ai.UIMessagePart) string {
	if findCutOffToolInput(parts) == "" {
		return ""
	}
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i].Type != "step-start" {
			return parts[i].ToolCallID
		}
	}
	return ""
}

// isHollowAssistant is isHollowAssistantModelMessage.
func isHollowAssistant(m ai.ModelMessage) bool {
	if m.Role != "assistant" {
		return false
	}
	if m.Parts == nil {
		return jsTrim(m.Content) == ""
	}
	for _, p := range m.Parts {
		if p.Type == "text" {
			if jsTrim(p.Text) != "" {
				return false
			}
			continue
		}
		if p.Type != "reasoning" {
			return false
		}
	}
	return true
}

// dropHollowAssistantModelMessages is dropHollowAssistantModelMessages.
func dropHollowAssistantModelMessages(msgs []ai.ModelMessage) []ai.ModelMessage {
	out := msgs[:0:0]
	dropped := 0
	for _, m := range msgs {
		if isHollowAssistant(m) {
			dropped++
			continue
		}
		out = append(out, m)
	}
	if dropped == 0 {
		return msgs
	}
	return out
}

// partsInReasoning reports a reasoning part still streaming.
func partsInReasoning(parts []ai.UIMessagePart) bool {
	for _, p := range parts {
		if p.Type == "reasoning" && p.State == "streaming" {
			return true
		}
	}
	return false
}

// toolPaused is the watchdog's shouldPauseTimer: a tool-* part waiting on
// its execution (state input-available) moves the clock to the tool tier.
func toolPaused(parts []ai.UIMessagePart) bool {
	for _, p := range parts {
		if strings.HasPrefix(p.Type, "tool-") && p.State == ai.ToolStateInputAvailable {
			return true
		}
	}
	return false
}

func decodeInjected(raw json.RawMessage) []injectedPart {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var out []injectedPart
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

// statelessResponseProviderKeys is getStatelessResponseProviderKeys: the
// provider-option namespaces whose request sends store=false.
func statelessResponseProviderKeys(po provider.ProviderOptions) []string {
	var keys []string
	for k, v := range po {
		if v == nil {
			continue
		}
		if s, ok := v.Get("store"); ok && s == false {
			keys = append(keys, k)
		}
	}
	return keys
}

// stripUnpersistedResponseItemIDs is stripUnpersistedResponseItemIds: under
// store=false the Responses item ids (msg_*, fc_*) were never persisted
// upstream, and strict endpoints 404 on a replayed one. Reasoning and
// openai.compaction parts keep theirs (their encrypted replay needs it).
// Returns msgs itself when nothing changed.
func stripUnpersistedResponseItemIDs(msgs []ai.ModelMessage, keys []string) []ai.ModelMessage {
	if len(keys) == 0 {
		return msgs
	}
	var out []ai.ModelMessage
	for i, m := range msgs {
		if m.Role != "assistant" {
			continue
		}
		var parts []ai.ModelPart
		for j, part := range m.Parts {
			if part.Type == "reasoning" || (part.Type == "custom" && part.Kind == "openai.compaction") {
				continue
			}
			var next provider.ProviderOptions
			for _, k := range keys {
				o := part.ProviderOptions[k]
				if o == nil || !o.Has("itemId") {
					continue
				}
				if next == nil {
					next = make(provider.ProviderOptions, len(part.ProviderOptions))
					for kk, vv := range part.ProviderOptions {
						next[kk] = vv
					}
				}
				c := o.Clone()
				c.Delete("itemId")
				next[k] = c
			}
			if next == nil {
				continue
			}
			if parts == nil {
				parts = append([]ai.ModelPart(nil), m.Parts...)
			}
			parts[j].ProviderOptions = next
		}
		if parts == nil {
			continue
		}
		if out == nil {
			out = append([]ai.ModelMessage(nil), msgs...)
		}
		out[i].Parts = parts
	}
	if out == nil {
		return msgs
	}
	return out
}

// firstRowWaits reports a snapshot whose last part is a text or reasoning
// part just opened (empty, streaming): the assistant's first row waits for
// the next chunk, as Node's does (see the stream loop).
func firstRowWaits(parts []ai.UIMessagePart) bool {
	if len(parts) == 0 {
		return false
	}
	last := &parts[len(parts)-1]
	return (last.Type == "text" || last.Type == "reasoning") && last.Text == "" && last.State == "streaming"
}

// hasFinishedStep: parts hold a tool call that ran to its output (the
// retry budget's proof that an attempt moved the task on).
func hasFinishedStep(parts []ai.UIMessagePart) bool {
	for _, p := range parts {
		if isToolType(p.Type) && (p.State == ai.ToolStateOutputAvailable || p.State == ai.ToolStateOutputError) {
			return true
		}
	}
	return false
}

// hasExecutedToolOrFile: parts hold a generated file or any tool call that
// moved past input-streaming (started executing, reached approval, or
// finished). A failed attempt without one only emitted preamble text,
// reasoning, or incomplete tool arguments that never executed, so it can be
// safely discarded before retrying.
func hasExecutedToolOrFile(parts []ai.UIMessagePart) bool {
	for _, p := range parts {
		if p.Type == "file" {
			return true
		}
		if isToolType(p.Type) && p.State != "" && p.State != ai.ToolStateInputStreaming {
			return true
		}
	}
	return false
}
