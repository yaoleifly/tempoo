package acpsession

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/compaction"
)

// acp-replay-budget.ts: a fresh ACP session gets the whole thread flattened
// into one prompt, so the replay is kept within a token budget — the latest
// user message is never touched, older oversized parts are clipped, and if
// that is still too much the oldest turns are left out at a user boundary.
// agy also keeps only the first ~192 KB of any prompt, so its replay is held
// under a byte budget too, or the newest question is the part it cuts
// (Discord: watsonldac, tovelo).

const (
	// ReplayWindowShare is ACP_REPLAY_WINDOW_SHARE: a quarter, so the first
	// turn of a fresh session has room for its own tools. The replay is one
	// prompt, so that whole turn is one group to Claude Code, and its
	// compaction has nothing to cut (too_few_groups) once the turn's tool
	// output fills the window (Discord: xiaoyumuxi).
	ReplayWindowShare   = 0.25
	ReplayDefaultWindow = 200_000
	ReplayPartCharCap   = 8_000
	// ReplayAgyPromptBytes is ACP_AGY_PROMPT_BYTES.
	ReplayAgyPromptBytes     = 160_000
	replayAgyMinHistoryBytes = 16_000
)

// IsAgyCommand is acp-launch.ts isAgyCommand: agy's own ACP server or the
// community agy-acp adapter.
func IsAgyCommand(command string) bool {
	base := shimExtRE.ReplaceAllString(lastPathSegment(command), "")
	return base == "agy" || base == "agy-acp"
}

// IsDshCommand reports whether command invokes DeepSeek Harness (`dsh`),
// whose ACP model option values are opaque JSON tuples `["provider","model"]`
// that must never be normalized as display names (X: @CNSA0422).
func IsDshCommand(command string) bool {
	base := shimExtRE.ReplaceAllString(lastPathSegment(command), "")
	return base == "dsh"
}

// IsPiCommand is acp-launch.ts isPiCommand: pi-acp, whose model ids are
// `provider/model` with case-sensitive provider ids (GitHub: alma#162).
func IsPiCommand(command string) bool {
	base := shimExtRE.ReplaceAllString(lastPathSegment(command), "")
	return base == "pi-acp"
}

// ReplayBudgetBytes is acpReplayBudgetBytes (0 = no byte limit).
func ReplayBudgetBytes(isAgy bool, systemPrompt string) int {
	if !isAgy {
		return 0
	}
	return max(replayAgyMinHistoryBytes, ReplayAgyPromptBytes-len(systemPrompt))
}

// ReplayResult is AcpReplayResult; Changed is false when Messages is the
// input itself.
type ReplayResult struct {
	Messages        []ai.ModelMessage
	OmittedMessages int
	ClippedParts    int
	Changed         bool
}

// ReplayBudgetTokens is acpReplayBudgetTokens (0 = unknown window).
func ReplayBudgetTokens(contextWindow int) int {
	w := contextWindow
	if w <= 0 {
		w = ReplayDefaultWindow
	}
	return int(float64(w) * ReplayWindowShare)
}

// EstimateTokens is token-counter's estimateTokensFromText.
func EstimateTokens(s string) int {
	return compaction.EstimateTokensFromText(s)
}

// jsStringify is JSON.stringify for these values (no HTML escaping).
func jsStringify(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return "null"
	}
	return string(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
}

// jsLen is a JS string's length (UTF-16 units).
func jsLen(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

func messageTokens(m ai.ModelMessage) int {
	if !m.HasParts() {
		return EstimateTokens(m.Content) + 4
	}
	return EstimateTokens(jsStringify(m.Parts)) + 4
}

// messageBytes is acp-replay-budget.ts messageBytes: the message as the ACP
// flattening writes it, images and files left out.
func messageBytes(m ai.ModelMessage) int {
	if !m.HasParts() {
		return len(m.Content) + 16
	}
	n := 16
	for _, p := range m.Parts {
		switch p.Type {
		case "text", "reasoning":
			n += len(p.Text)
		case "tool-call":
			n += len(p.ToolName) + len(jsStringify(p.Input)) + 16
		case "tool-result":
			if p.Output == nil {
				n += len("null")
			} else {
				n += len(jsStringify(p.Output))
			}
		case "file", "image":
		default:
			n += len(jsStringify(p))
		}
	}
	return n
}

// clipText keeps 70% from the head and the rest from the tail, counted in
// UTF-16 units as JS slices.
func clipText(text string, capChars int) string {
	n := jsLen(text)
	if n <= capChars {
		return text
	}
	u := utf16.Encode([]rune(text))
	head := capChars * 7 / 10
	tail := capChars - head
	return string(utf16.Decode(u[:head])) + "\n…[" + strconv.Itoa(n-capChars) + " characters left out]…\n" + string(utf16.Decode(u[n-tail:]))
}

func clipPart(p ai.ModelPart, capChars int, role string) (ai.ModelPart, bool) {
	switch p.Type {
	case "text", "reasoning":
		if jsLen(p.Text) > capChars {
			p.Text = clipText(p.Text, capChars)
			return p, true
		}
	case "tool-call":
		in := jsStringify(p.Input)
		if jsLen(in) > capChars {
			p.Input = map[string]any{"truncated": clipText(in, capChars)}
			return p, true
		}
	case "tool-result":
		var out any
		if p.Output != nil {
			out = p.Output
		}
		s := jsStringify(out)
		if jsLen(s) > capChars {
			p.Output = &provider.ToolResultOutput{Type: "text", Value: clipText(s, capChars)}
			return p, true
		}
	case "file", "image":
		if role == "tool" {
			return p, false
		}
		mt := p.MediaType
		if mt == "" {
			mt = "file"
		}
		return ai.ModelPart{Type: "text", Text: "[" + mt + " attachment left out of this replay]"}, true
	}
	return p, false
}

func clipMessage(m ai.ModelMessage, capChars int) (ai.ModelMessage, int) {
	if !m.HasParts() {
		if jsLen(m.Content) <= capChars {
			return m, 0
		}
		m.Content = clipText(m.Content, capChars)
		return m, 1
	}
	clipped := 0
	next := make([]ai.ModelPart, len(m.Parts))
	for i, p := range m.Parts {
		out, changed := clipPart(p, capChars, m.Role)
		if changed {
			clipped++
		}
		next[i] = out
	}
	if clipped == 0 {
		return m, 0
	}
	m.Parts = next
	return m, clipped
}

func omittedNote(count int) ai.ModelMessage {
	return ai.UserMessage("[The " + strconv.Itoa(count) + " earliest messages of this conversation were left out to fit the context window.]")
}

// BoundReplayMessages is boundAcpReplayMessages; partCharCap 0 = default.
func BoundReplayMessages(messages []ai.ModelMessage, maxTokens, partCharCap int) ReplayResult {
	return BoundReplayMessagesWithin(messages, maxTokens, 0, partCharCap)
}

// BoundReplayMessagesWithin is boundAcpReplayMessages with maxBytes (0 = no
// byte limit).
func BoundReplayMessagesWithin(messages []ai.ModelMessage, maxTokens, maxBytes, partCharCap int) ReplayResult {
	if maxBytes <= 0 {
		maxBytes = math.MaxInt
	}
	fits := func(list []ai.ModelMessage) bool {
		tokens, bytes := 0, 0
		for _, m := range list {
			tokens += messageTokens(m)
			bytes += messageBytes(m)
		}
		return tokens <= maxTokens && bytes <= maxBytes
	}
	unchanged := ReplayResult{Messages: messages}
	lastUser := -1
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			lastUser = i
			break
		}
	}
	if lastUser < 0 {
		return unchanged
	}
	if fits(messages) {
		return unchanged
	}
	capChars := partCharCap
	if capChars <= 0 {
		capChars = ReplayPartCharCap
	}
	clippedParts := 0
	clipped := make([]ai.ModelMessage, len(messages))
	for i, m := range messages {
		if i == lastUser {
			clipped[i] = m
			continue
		}
		out, n := clipMessage(m, capChars)
		clippedParts += n
		clipped[i] = out
	}
	if fits(clipped) {
		return ReplayResult{Messages: clipped, ClippedParts: clippedParts, Changed: true}
	}
	sizes := make([]int, len(clipped))
	byteSizes := make([]int, len(clipped))
	for i, m := range clipped {
		sizes[i] = messageTokens(m)
		byteSizes[i] = messageBytes(m)
	}
	leadingSystem := 0
	for leadingSystem < lastUser && clipped[leadingSystem].Role == "system" {
		leadingSystem++
	}
	fixed, fixedBytes := 0, 0
	for i := range sizes {
		if i < leadingSystem || i >= lastUser {
			fixed += sizes[i]
			fixedBytes += byteSizes[i]
		}
	}
	note := omittedNote(len(messages))
	remaining := maxTokens - fixed - messageTokens(note)
	remainingBytes := maxBytes - fixedBytes - messageBytes(note)
	start, used, usedBytes := lastUser, 0, 0
	for i := lastUser - 1; i >= leadingSystem; i-- {
		used += sizes[i]
		usedBytes += byteSizes[i]
		if used > remaining || usedBytes > remainingBytes {
			break
		}
		if clipped[i].Role == "user" {
			start = i
		}
	}
	omitted := start - leadingSystem
	if omitted == 0 {
		return ReplayResult{Messages: clipped, ClippedParts: clippedParts, Changed: true}
	}
	out := append(append(append([]ai.ModelMessage{}, clipped[:leadingSystem]...), omittedNote(omitted)), clipped[start:]...)
	return ReplayResult{Messages: out, OmittedMessages: omitted, ClippedParts: clippedParts, Changed: true}
}
