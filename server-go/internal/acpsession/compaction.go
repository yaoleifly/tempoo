// Package acpsession is electron/acp-session-manager.ts and the acp-*.ts
// helpers it runs on: one ACP agent per thread and provider, what its
// session/update notifications mean to Alma, and how it is launched,
// guarded and reaped.
package acpsession

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// acp-compaction-status.ts: Claude Code's ACP adapters report the agent's own
// context compaction as plain assistant text. The start and success lines are
// status (Alma shows its compacting indicator); the failure line stays in the
// reply.

// CompactionKind is AcpCompactionStatus.kind.
type CompactionKind string

const (
	CompactionStarted   CompactionKind = "started"
	CompactionCompleted CompactionKind = "completed"
	CompactionFailed    CompactionKind = "failed"
)

// CompactionStatus is AcpCompactionStatus; Text is set for a failure.
type CompactionStatus struct {
	Kind CompactionKind
	Text string
}

var (
	compactionFailedRE   = lazyre.New(`^Compacting failed(?:[.:]|$)`)
	compactionReasonCode = lazyre.New(`(?s)^(Compacting failed:\s*)([a-z0-9]+(?:_[a-z0-9]+)+)([A-Z].*)$`)
)

// CompactionStatusOf is acpCompactionStatus: the status a session/update
// carries, or nil.
func CompactionStatusOf(update any) *CompactionStatus {
	u, ok := update.(map[string]any)
	if !ok || u["sessionUpdate"] != "agent_message_chunk" {
		return nil
	}
	c, _ := u["content"].(map[string]any)
	if c == nil || c["type"] != "text" {
		return nil
	}
	raw, ok := c["text"].(string)
	if !ok {
		return nil
	}
	text := jsTrim(raw)
	switch {
	case text == "Compacting...":
		return &CompactionStatus{Kind: CompactionStarted}
	case text == "Compacting completed.":
		return &CompactionStatus{Kind: CompactionCompleted}
	case compactionFailedRE.MatchString(text):
		return &CompactionStatus{Kind: CompactionFailed, Text: FormatCompactionFailure(text)}
	}
	return nil
}

// FormatCompactionFailure is formatAcpCompactionFailure: "Compacting failed:
// too_few_groupsPrompt is too long" → "Compacting failed: Prompt is too long
// (too_few_groups)".
func FormatCompactionFailure(text string) string {
	m := compactionReasonCode.FindStringSubmatch(jsTrim(text))
	if m == nil {
		return jsTrim(text)
	}
	return m[1] + jsTrim(m[3]) + " (" + m[2] + ")"
}

// IsCompactionStatusOnly is isAcpCompactionStatusOnly.
func IsCompactionStatusOnly(s *CompactionStatus) bool {
	return s != nil && (s.Kind == CompactionStarted || s.Kind == CompactionCompleted)
}

// jsTrim is String.prototype.trim (whitespace and line terminators, BOM).
func jsTrim(s string) string {
	return strings.TrimFunc(s, isJSSpace)
}

func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}
