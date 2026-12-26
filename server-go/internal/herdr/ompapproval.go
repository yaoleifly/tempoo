package herdr

// omp (oh-my-pi) framed tool-approval box parser: exact port of
// shared/lib/herdr/prompt.ts ompApproval / ompApprovalRow.

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

var (
	ompApprovalTopUniRe   = lazyre.New(`^[╭┌]─` + jsS + `*(.*?)` + jsS + `*─+[╮┐]$`)
	ompApprovalTopASCIIRe = lazyre.New(`^\+-` + jsS + `*(.*?)` + jsS + `*-+\+$`)
	ompApprovalHintsRe    = lazyre.New(`(?:\bchoose\b.*\bselect\b|\bdeny and send\b|\bapprove\b.*\bdeny\b|\bapprove` + jsS + `*·)`)
	ompApprovalSelectRe   = lazyre.New(`\b(?:choose|select|deny and send)\b`)
	ompApprovalDraftingRe = lazyre.New(`\bdeny and send\b`)
	ompApprovalCursorRe   = lazyre.New("^([❯›→▶➤>]|" + "\uf054" + `)` + jsS + `+([^` + jsS[1:] + jsDot + `*)$`)
	ompApprovalRememberRe = lazyre.New("^(?:(☐|\\[ \\]|" + "\uf096" + ")|(☑|▣|\\[[xX]\\]|" + "\uf14a" + `))` + jsS + `+(Rem[^` + jsS[1:] + `*` + jsDot + `*)$`)
	ompApprovalApproveRe  = lazyre.New(`^(?:Always` + jsS + `+)?Approve(?:\b|…|\.\.\.|$)`)
	ompApprovalDenyRe     = lazyre.New(`^Deny(?:\b|…|\.\.\.|$)`)
)

type ompChoiceKind uint8

const (
	ompChoiceKindApprove ompChoiceKind = iota + 1
	ompChoiceKindRemember
	ompChoiceKindDeny
)

type ompChoiceRow struct {
	kind     ompChoiceKind
	label    string
	selected bool
	checked  *bool
}

func isOmpApprovalBottom(t string) (ascii, ok bool) {
	if utf8.RuneCountInString(t) < 6 {
		return false, false
	}
	if strings.HasPrefix(t, "╰") && strings.HasSuffix(t, "╯") {
		return false, allIn(t[len("╰"):len(t)-len("╯")], "─")
	}
	if strings.HasPrefix(t, "└") && strings.HasSuffix(t, "┘") {
		return false, allIn(t[len("└"):len(t)-len("┘")], "─")
	}
	if strings.HasPrefix(t, "+") && strings.HasSuffix(t, "+") {
		return true, allIn(t[1:len(t)-1], "-")
	}
	return false, false
}

func isOmpApprovalRule(t string, ascii bool) bool {
	if utf8.RuneCountInString(t) < 6 {
		return false
	}
	if ascii {
		return strings.HasPrefix(t, "+") && strings.HasSuffix(t, "+") && allIn(t[1:len(t)-1], "-")
	}
	return strings.HasPrefix(t, "├") && strings.HasSuffix(t, "┤") && allIn(t[len("├"):len(t)-len("┤")], "─")
}

func ompApprovalInner(line string, ascii bool) (string, bool) {
	t := jsTrim(line)
	v := "│"
	if ascii {
		v = "|"
	}
	if len(t) < 2*len(v) || !strings.HasPrefix(t, v) || !strings.HasSuffix(t, v) {
		return "", false
	}
	s := t[len(v) : len(t)-len(v)]
	s = strings.TrimPrefix(s, " ")
	s = strings.TrimSuffix(s, " ")
	return s, true
}

func ompApprovalTopTitle(line string, ascii bool) (string, bool) {
	t := jsTrim(line)
	if utf8.RuneCountInString(t) < 6 {
		return "", false
	}
	if ascii {
		m := ompApprovalTopASCIIRe.FindStringSubmatch(t)
		if m == nil {
			return "", false
		}
		return jsTrim(m[1]), true
	}
	if !((strings.HasPrefix(t, "╭") && strings.HasSuffix(t, "╮")) || (strings.HasPrefix(t, "┌") && strings.HasSuffix(t, "┐"))) {
		return "", false
	}
	m := ompApprovalTopUniRe.FindStringSubmatch(t)
	if m == nil {
		return "", false
	}
	return jsTrim(m[1]), true
}

func parseOmpApprovalChoice(inner string) (ompChoiceRow, bool) {
	s := strings.TrimRight(inner, " \t")
	var selected bool
	var rest string
	if m := ompApprovalCursorRe.FindStringSubmatch(s); m != nil {
		selected = true
		rest = jsTrim(m[2])
	} else if strings.HasPrefix(s, "  ") && len(s) > 2 && s[2] != ' ' && s[2] != '\t' {
		rest = jsTrim(s[2:])
	} else {
		return ompChoiceRow{}, false
	}
	if ompApprovalDenyRe.MatchString(rest) {
		return ompChoiceRow{kind: ompChoiceKindDeny, label: rest, selected: selected}, true
	}
	if ompApprovalApproveRe.MatchString(rest) {
		return ompChoiceRow{kind: ompChoiceKindApprove, label: rest, selected: selected}, true
	}
	if m := ompApprovalRememberRe.FindStringSubmatch(rest); m != nil {
		v := m[2] != ""
		return ompChoiceRow{kind: ompChoiceKindRemember, label: jsTrim(m[3]), selected: selected, checked: &v}, true
	}
	return ompChoiceRow{}, false
}

func extractOmpApprovalChoices(rawInner []string) ([]ompChoiceRow, bool) {
	k := len(rawInner) - 1
	if k < 1 {
		return nil, false
	}
	deny, ok := parseOmpApprovalChoice(rawInner[k])
	if !ok || deny.kind != ompChoiceKindDeny {
		return nil, false
	}
	rev := []ompChoiceRow{deny}
	k--
	c, ok := parseOmpApprovalChoice(rawInner[k])
	if !ok || c.kind != ompChoiceKindApprove {
		return nil, false
	}
	once := c
	if c.label != "Approve" && c.label != "Approve Once" {
		rev = append(rev, c)
		k--
		if k < 0 {
			return nil, false
		}
		once, ok = parseOmpApprovalChoice(rawInner[k])
		if !ok || once.kind != ompChoiceKindApprove || (once.label != "Approve" && once.label != "Approve Once") {
			return nil, false
		}
	}
	rev = append(rev, once)
	k--
	if once.label == "Approve Once" {
		for k >= 0 {
			g, ok := parseOmpApprovalChoice(rawInner[k])
			if !ok {
				break
			}
			if g.kind == ompChoiceKindRemember {
				rev = append(rev, g)
				break
			}
			if g.kind == ompChoiceKindApprove {
				rev = append(rev, g)
				k--
				continue
			}
			break
		}
	}
	choices := make([]ompChoiceRow, len(rev))
	for i := range rev {
		choices[i] = rev[len(rev)-1-i]
	}
	return choices, len(choices) >= 2
}

func ompApprovalContextOf(details []string) *promptContext {
	var cmd string
	cmdCount := 0
	detail := []string{}
	notes := []string{}
	canExtract := true
	for _, d := range details {
		if rest, ok := strings.CutPrefix(d, "Command: "); ok && jsTrim(rest) != "" {
			cmd = jsTrim(rest)
			cmdCount++
		} else if rest, ok := strings.CutPrefix(d, "Reason: "); ok && jsTrim(rest) != "" {
			notes = append(notes, jsTrim(rest))
		} else if strings.HasPrefix(d, "Origin: ") {
			detail = append(detail, d)
		} else {
			canExtract = false
			break
		}
	}
	if canExtract && cmdCount == 1 {
		return &promptContext{title: "", detail: detail, command: &cmd, notes: notes}
	}
	raw := strings.Join(details, "\n")
	return &promptContext{title: "", detail: []string{}, notes: []string{}, raw: &raw}
}

func parseOmpApproval(lines []string) (*pendingPrompt, int) {
	nonBlank := 0
	for bottom := len(lines) - 1; bottom >= 0 && nonBlank < 16; bottom-- {
		t := jsTrim(lines[bottom])
		if t == "" {
			continue
		}
		nonBlank++
		ascii, ok := isOmpApprovalBottom(t)
		if !ok || bottom < 5 {
			continue
		}
		hintIdx := bottom - 1
		hintInner, ok := ompApprovalInner(lines[hintIdx], ascii)
		if !ok {
			continue
		}
		hints := jsTrim(hintInner)
		hintsLower := asciiLower(hints)
		if !ompApprovalHintsRe.MatchString(hintsLower) {
			continue
		}
		ruleIdx := bottom - 2
		if !isOmpApprovalRule(jsTrim(lines[ruleIdx]), ascii) {
			continue
		}
		top := -1
		title := ""
		for i := ruleIdx - 1; i >= 0 && ruleIdx-i <= 32; i-- {
			if tt, ok := ompApprovalTopTitle(lines[i], ascii); ok {
				top = i
				title = tt
				break
			}
			if _, ok := ompApprovalInner(lines[i], ascii); !ok {
				break
			}
		}
		if top < 0 || ruleIdx-top-1 < 2 {
			continue
		}
		rawInner := make([]string, 0, ruleIdx-top-1)
		for i := top + 1; i < ruleIdx; i++ {
			s, _ := ompApprovalInner(lines[i], ascii)
			rawInner = append(rawInner, s)
		}
		choices, ok := extractOmpApprovalChoices(rawInner)
		if !ok {
			continue
		}
		cursor, cursorCount := -1, 0
		for i, c := range choices {
			if c.selected {
				cursor = i
				cursorCount++
			}
		}
		if cursorCount != 1 {
			continue
		}

		choiceStart := len(rawInner) - len(choices)
		detailRaw := append([]string(nil), rawInner[:choiceStart]...)
		if len(detailRaw) == 8 {
			allBar, hasThumb := true, false
			for _, d := range detailRaw {
				if strings.HasSuffix(d, "█") {
					hasThumb = true
				} else if !strings.HasSuffix(d, "│") {
					allBar = false
					break
				}
			}
			if allBar && hasThumb {
				for i, d := range detailRaw {
					if strings.HasSuffix(d, "█") {
						detailRaw[i] = strings.TrimSuffix(d, "█")
					} else {
						detailRaw[i] = strings.TrimSuffix(d, "│")
					}
				}
			}
		}
		details := make([]string, len(detailRaw))
		for i, d := range detailRaw {
			details[i] = strings.TrimRight(d, " \t")
		}
		for len(details) > 0 && jsTrim(details[0]) == "" {
			details = details[1:]
		}
		for len(details) > 0 && jsTrim(details[len(details)-1]) == "" {
			details = details[:len(details)-1]
		}

		question := title
		if question == "" {
			question = "Approve this action?"
		}
		strict := !ompApprovalSelectRe.MatchString(hintsLower)
		draftingDeny := !strict && ompApprovalDraftingRe.MatchString(hintsLower) && choices[cursor].kind == ompChoiceKindDeny
		p := &pendingPrompt{
			question: &question,
			hints:    &hints,
		}
		if strict || draftingDeny {
			onceLabel := "Approve"
			for _, c := range choices {
				if c.label == "Approve" || c.label == "Approve Once" {
					onceLabel = c.label
					break
				}
			}
			denyLabel := choices[len(choices)-1].label
			denyKey := "esc"
			if draftingDeny {
				denyKey = "enter"
			}
			p.options = []promptOption{
				{number: "1", label: onceLabel, keys: [][]string{{"ctrl+q"}}},
				{number: "2", label: denyLabel, keys: [][]string{{denyKey}}},
			}
		} else {
			p.options = make([]promptOption, len(choices))
			for i, c := range choices {
				p.options[i] = promptOption{
					number:   strconv.Itoa(i + 1),
					label:    c.label,
					selected: c.selected,
					checked:  c.checked,
				}
			}
			c := cursor
			p.cursor = &c
		}
		if len(details) > 0 {
			p.context = ompApprovalContextOf(details)
		}
		return p, hintIdx
	}
	return nil, -1
}

// OmpApprovalRow is prompt.ts ompApprovalRow: the hints row of omp's framed
// tool-approval box when one stands over its composer, -1 otherwise.
func OmpApprovalRow(lines []string) int {
	_, row := parseOmpApproval(lines)
	return row
}

func ompApproval(lines []string) *pendingPrompt {
	p, _ := parseOmpApproval(lines)
	return p
}
