package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// n1SubagentWords is buildAcpChildMap's subagentWords (c1c2621d): the
// subagent's own text and thinking, nested in its Task card like its tool
// calls when tagged with the Task's parentToolCallId. The byte check keeps
// untagged prose from being decoded on every Task card frame.
func n1SubagentWords(pt *api.Part) bool {
	return (pt.Type == "text" || pt.Type == "reasoning") && bytes.Contains(pt.Raw, []byte(`"parentToolCallId"`))
}

// n1PromoteIndex is promoteTrailingReasoningToAnswer (b00389e4): the index
// of a finished turn's trailing reasoning that stands as its answer, or -1.
// A turn the user stopped (metadata.stopped) keeps its thinking folded, and
// subagent transcripts (sub:/acp: ids) are never promoted. Nor is a turn
// that ended in a refusal, filter, error or abort, or a Claude thinking
// block (signed or redacted): its text summarizes private reasoning and is
// never the answer (Discord: 琪露诺, Claude Opus 5.5 through an
// Anthropic-format gateway — the "I'm …" thinking showed as the reply).
func n1PromoteIndex(m *api.Message, streaming bool) int {
	if streaming || strings.HasPrefix(m.ID, "sub:") || strings.HasPrefix(m.ID, "acp:") || msgMetaBool(m, "stopped") {
		return -1
	}
	var endReason string
	if msgMeta(m, "turnEndReason", &endReason) && n1NonAnswerTurnEnds[endReason] {
		return -1
	}
	parts := m.Message.Parts
	last := -1
	for i := len(parts) - 1; i >= 0; i-- {
		p := &parts[i]
		if p.Type == "step-start" || (p.Type == "text" && strings.TrimSpace(p.Text) == "") {
			continue
		}
		last = i
		break
	}
	if last < 0 || parts[last].Type != "reasoning" || strings.TrimSpace(parts[last].Text) == "" || n1ClaudeThinking(&parts[last]) {
		return -1
	}
	for i := last - 1; i >= 0; i-- {
		p := &parts[i]
		if p.IsTool() {
			break
		}
		if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
			return -1
		}
	}
	return last
}

// n1NonAnswerTurnEnds are the metadata.turnEndReason values after which
// trailing reasoning is cut-off thinking (trailingReasoningAnswer.ts).
var n1NonAnswerTurnEnds = map[string]bool{
	"refusal": true, "content_filter": true, "content-filter": true, "error": true,
	"abort": true, "aborted": true, "SAFETY": true, "PROHIBITED_CONTENT": true,
}

// n1ClaudeThinking reports a reasoning part carrying an Anthropic signature
// or redacted payload in providerMetadata/providerOptions.
func n1ClaudeThinking(pt *api.Part) bool {
	for _, key := range []string{"providerMetadata", "providerOptions"} {
		var meta struct {
			Anthropic *struct {
				Signature    string `json:"signature"`
				RedactedData string `json:"redactedData"`
			} `json:"anthropic"`
		}
		if msgRawField(pt, key, &meta) && meta.Anthropic != nil && (meta.Anthropic.Signature != "" || meta.Anthropic.RedactedData != "") {
			return true
		}
	}
	return false
}

// n1MsgSigExtra widens msgSignature so a late metadata.stopped or
// turnEndReason mark re-derives the groups.
func n1MsgSigExtra(m *api.Message) string {
	extra := ""
	if msgMetaBool(m, "stopped") {
		extra = "|stopped"
	}
	var endReason string
	if msgMeta(m, "turnEndReason", &endReason) && n1NonAnswerTurnEnds[endReason] {
		extra += "|end:" + endReason
	}
	// A file `alma send file` delivers lands in metadata.endResources
	// alone (message_updated, the parts unchanged): its card re-derives
	// (Discord: sukkk).
	var res []json.RawMessage
	if msgMeta(m, "endResources", &res) && len(res) > 0 {
		h := fnv.New64a()
		for _, r := range res {
			h.Write(r)
		}
		extra += fmt.Sprintf("|res:%d:%x", len(res), h.Sum64())
	}
	return extra
}

// n1ImageResultTool flushes an activity segment for dedicated image-generation
// tools so generated images stay inline right where they were created, while
// intermediate tool screenshots stay grouped in one segment and fold cleanly
// into the header's micro-thumbnail strip.
func (a *App) n1ImageResultTool(pt *api.Part) bool {
	return pt.IsTool() && mzIsImageGenTool(msgToolName(pt)) && a.mzToolImagesOf(pt) != nil
}
