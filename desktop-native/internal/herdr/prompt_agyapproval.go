package herdr

// agy (Antigravity) asks for a subagent's call in a panel of its own, a "┃"
// bar over its input box, the box still up under it:
//
//	┃ self needs approval for Bash
//	┃ ──────────────────────────────
//	┃
//	┃ ● Bash(touch s5.txt)
//	┃
//	┃ ctrl+k approve · alt+j manage
//	──────────────────────────────────
//	>
//
// No numbers, no cursor: ctrl+k approves, and a No goes through the
// subagent's page (alt+j), whose own question is "1. Yes, approve /
// 2. No, deny". The input box under it read as no dialog up, so the chat
// showed the turn finished, and the next message met herdr-core's
// "is blocked (permission)" (X: @_Orion0o).

import (
	"strings"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

var (
	reAgyApprovalKeys = lazyre.New(`^ctrl\+k approve\b.*\balt\+j manage\b`)
	reAgyApprovalCall = lazyre.New(`(?s)^[●•]\s*([\w.:-]+)\((.*)\)$`)
)

// agyApprovalRow is the keys row of agy's approval panel when one stands
// right over the input box, -1 otherwise.
func agyApprovalRow(lines []string) int {
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-40; i-- {
		if !agyBar(lines[i]) || !reAgyApprovalKeys.MatchString(trimFrame(lines[i])) {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			t := trimFrame(lines[j])
			if t == "" {
				continue
			}
			if isRule(t) {
				return i
			}
			break
		}
		return -1
	}
	return -1
}

// agyBar: the line is drawn in the panel's bar.
func agyBar(line string) bool {
	return strings.HasPrefix(strings.TrimLeft(line, " "), "┃")
}

// AgyApprovalOptions are the answers to agy's approval panel, each the keys
// it takes, a pause between the groups: the subagent's page has to open
// before its question takes a number.
func AgyApprovalOptions() []PromptOption {
	return []PromptOption{
		{Number: "1", Label: "Yes, approve", Keys: [][]string{{"ctrl+k"}}},
		{Number: "2", Label: "No, deny", Keys: [][]string{{"alt+j"}, {"2"}, {"esc"}}},
	}
}

// agyApproval is the question in agy's approval panel, nil without one.
func agyApproval(lines []string) *PendingPrompt {
	k := agyApprovalRow(lines)
	if k < 0 {
		return nil
	}
	top := k
	for top > 0 && agyBar(lines[top-1]) {
		top--
	}
	var question string
	var body []string
	for i := top; i < k; i++ {
		t := trimFrame(lines[i])
		switch {
		case question == "" && t != "" && !isRule(t):
			question = t
		case question != "" && !isRule(t):
			body = append(body, t)
		}
	}
	if question == "" {
		question = "Approve this action?"
	}
	for len(body) > 0 && body[0] == "" {
		body = body[1:]
	}
	for len(body) > 0 && body[len(body)-1] == "" {
		body = body[:len(body)-1]
	}
	p := &PendingPrompt{Question: &question, Options: AgyApprovalOptions(), Cursor: -1}
	if len(body) > 0 {
		ctx := &PromptContext{Detail: []string{}, Notes: []string{}}
		if m := reAgyApprovalCall.FindStringSubmatch(strings.Join(body, "\n")); m != nil {
			cmd := m[2]
			ctx.Title = m[1]
			ctx.Command = &cmd
		} else {
			ctx.Detail = body
		}
		p.Context = ctx
	}
	return p
}

// OptionKeys is the keys an option takes in place of its number or a move
// to its row (agy's approval panel), nil for none.
func (p *PendingPrompt) OptionKeys(number string) [][]string {
	for _, o := range p.Options {
		if o.Number == number {
			return o.Keys
		}
	}
	return nil
}
