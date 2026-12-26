package herdr

// An error the agent printed in its terminal and nowhere else. Antigravity
// (agy) keeps a refused turn out of its transcript: the chat would end at
// the message sent, while the screen says why —
// `⚠ This service has been disabled… / Error ID: …`.

import (
	"strings"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// ScreenFailure is the warning and, when given, its error ID.
type ScreenFailure struct {
	Message string
	ErrorID string
}

var reErrorID = lazyre.New(`^Error ID:\s*(\S+)`)

func failureRule(s string) bool {
	if len([]rune(s)) < 3 {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune("─━═-", r) {
			return false
		}
	}
	return true
}

// ParseScreenFailure is the last warning printed below the last line echoing
// a message sent (`> 测试一下`), above the live prompt; nil when the agent
// said anything else after it, or no message was sent.
func ParseScreenFailure(screen string) *ScreenFailure {
	raw := strings.Split(screen, "\n")
	lines := make([]string, len(raw))
	for i, l := range raw {
		lines[i] = strings.TrimSpace(l)
	}
	// The live prompt: the last `>` line.
	live := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i] == ">" || strings.HasPrefix(lines[i], "> ") {
			live = i
			break
		}
	}
	if live < 0 {
		return nil
	}
	sent := -1
	for i := live - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], "> ") && len([]rune(lines[i])) > 2 {
			sent = i
			break
		}
	}
	if sent < 0 {
		return nil
	}
	i := sent + 1
	// The sent message may wrap over several rows.
	for i < live && lines[i] != "" && !strings.HasPrefix(lines[i], "⚠") && !failureRule(lines[i]) {
		i++
	}
	for i < live && lines[i] == "" {
		i++
	}
	if i >= live || !strings.HasPrefix(lines[i], "⚠") {
		return nil
	}
	text := []string{strings.TrimSpace(strings.TrimPrefix(lines[i], "⚠"))}
	f := &ScreenFailure{}
	for i++; i < live && lines[i] != "" && !failureRule(lines[i]); i++ {
		if m := reErrorID.FindStringSubmatch(lines[i]); m != nil {
			f.ErrorID = m[1]
		} else {
			text = append(text, lines[i])
		}
	}
	// Past the block only blank rows and the prompt's rule.
	for ; i < live; i++ {
		if lines[i] != "" && !failureRule(lines[i]) {
			return nil
		}
	}
	f.Message = strings.TrimSpace(strings.Join(text, " "))
	if f.Message == "" {
		return nil
	}
	return f
}
