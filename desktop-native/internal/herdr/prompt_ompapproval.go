package herdr

// omp (oh-my-pi) draws tool-approval prompts in a framed box docked above its
// composer (ui/styles/panels/approval-dialog.ts, modes/interactive/frame.tsx):
//
//	╭─ Allow tool: bash ─────────────────────────────────────────╮
//	│ Command: git log -n 15 --oneline; echo "---"; ls -la       │
//	│ ❯ Approve                                                  │
//	│   Approve bash for this session                            │
//	│   Deny                                                     │
//	├────────────────────────────────────────────────────────────┤
//	│ ↑/↓ choose · ⏎ select · ⌃⏎/⌃Q approve · ⎋ deny · ⌃O details│
//	╰────────────────────────────────────────────────────────────╯
//	 π > ◕ xhigh > …/alma > ⑂ main ▶─...
//	╰─
//
// Without a dedicated parser, DividerColumn chopped the box's right edge,
// parseBareAt treated "├───" as a wrapped continuation of "Deny", and its
// upward scan blew past "╭─ Allow tool: bash ───" into unrelated transcript
// rows above the box. And under composer shapes with rules around the prompt
// (claude/pi/box) or strict/drafting modes, hints and InputBoxBelow dropped
// the prompt altogether.

import (
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

var (
	reOmpApprovalTopUni   = lazyre.New(`^[╭┌]─\s*(.*?)\s*─+[╮┐]$`)
	reOmpApprovalTopASCII = lazyre.New(`^\+-\s*(.*?)\s*-+\+$`)
	reOmpApprovalHints    = lazyre.New(`(?i)(?:\bchoose\b.*\bselect\b|\bdeny and send\b|\bapprove\b.*\bdeny\b|\bapprove\s*·)`)
	reOmpApprovalSelect   = lazyre.New(`(?i)\b(?:choose|select|deny and send)\b`)
	reOmpApprovalDrafting = lazyre.New(`(?i)\bdeny and send\b`)
	reOmpApprovalCursor   = lazyre.New("^([❯›→▶➤>]|" + "\uf054" + `)\s+(\S.*)$`)
	reOmpApprovalRemember = lazyre.New("^(?:(☐|\\[ \\]|" + "\uf096" + ")|(☑|▣|\\[[xX]\\]|" + "\uf14a" + `))\s+(Rem\S*.*)$`)
	reOmpApprovalApprove  = lazyre.New(`^(?:Always\s+)?Approve(?:\b|…|\.\.\.|$)`)
	reOmpApprovalDeny     = lazyre.New(`^Deny(?:\b|…|\.\.\.|$)`)
)

const ompApprovalDetailRows = 8

// isOmpApprovalBottom reports whether trimmed line t is the bottom border of
// an omp approval box and whether it uses the ASCII preset.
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

// isOmpApprovalRule reports whether trimmed line t is the horizontal divider
// above the hints row inside an omp approval box.
func isOmpApprovalRule(t string, ascii bool) bool {
	if utf8.RuneCountInString(t) < 6 {
		return false
	}
	if ascii {
		return strings.HasPrefix(t, "+") && strings.HasSuffix(t, "+") && allIn(t[1:len(t)-1], "-")
	}
	return strings.HasPrefix(t, "├") && strings.HasSuffix(t, "┤") && allIn(t[len("├"):len(t)-len("┤")], "─")
}

// ompApprovalInner strips the outer vertical frame and 1-cell padding from a
// box content row, keeping internal indentation and any right-edge scrollbar.
func ompApprovalInner(line string, ascii bool) (string, bool) {
	t := strings.TrimSpace(line)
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

// ompApprovalTopTitle extracts the title from the top border of an omp box.
func ompApprovalTopTitle(line string, ascii bool) (string, bool) {
	t := strings.TrimSpace(line)
	if utf8.RuneCountInString(t) < 6 {
		return "", false
	}
	if ascii {
		m := reOmpApprovalTopASCII.FindStringSubmatch(t)
		if m == nil {
			return "", false
		}
		return strings.TrimSpace(m[1]), true
	}
	if !((strings.HasPrefix(t, "╭") && strings.HasSuffix(t, "╮")) || (strings.HasPrefix(t, "┌") && strings.HasSuffix(t, "┐"))) {
		return "", false
	}
	m := reOmpApprovalTopUni.FindStringSubmatch(t)
	if m == nil {
		return "", false
	}
	return strings.TrimSpace(m[1]), true
}

type ompApprovalChoiceKind uint8

const (
	ompChoiceApprove ompApprovalChoiceKind = iota + 1
	ompChoiceRemember
	ompChoiceDeny
)

type ompApprovalChoiceRow struct {
	kind     ompApprovalChoiceKind
	label    string
	selected bool
	checked  *bool
}

func parseOmpApprovalChoice(inner string) (ompApprovalChoiceRow, bool) {
	s := strings.TrimRight(inner, " \t")
	var selected bool
	var rest string
	if m := reOmpApprovalCursor.FindStringSubmatch(s); m != nil {
		selected = true
		rest = strings.TrimSpace(m[2])
	} else if strings.HasPrefix(s, "  ") && len(s) > 2 && s[2] != ' ' && s[2] != '\t' {
		rest = strings.TrimSpace(s[2:])
	} else {
		return ompApprovalChoiceRow{}, false
	}
	if reOmpApprovalDeny.MatchString(rest) {
		return ompApprovalChoiceRow{kind: ompChoiceDeny, label: rest, selected: selected}, true
	}
	if reOmpApprovalApprove.MatchString(rest) {
		return ompApprovalChoiceRow{kind: ompChoiceApprove, label: rest, selected: selected}, true
	}
	if m := reOmpApprovalRemember.FindStringSubmatch(rest); m != nil {
		v := m[2] != ""
		return ompApprovalChoiceRow{kind: ompChoiceRemember, label: strings.TrimSpace(m[3]), selected: selected, checked: &v}, true
	}
	return ompApprovalChoiceRow{}, false
}

// extractOmpApprovalChoices reads the approval choice suffix from rawInner in
// omp's fixed order: [remember?, grants...?, once, session?, deny]. Stopping
// at "Approve" (when no grants exist) or after "Remember..." prevents detail
// lines above the choices from being misread as choices.
func extractOmpApprovalChoices(rawInner []string) ([]ompApprovalChoiceRow, bool) {
	k := len(rawInner) - 1
	if k < 1 {
		return nil, false
	}
	deny, ok := parseOmpApprovalChoice(rawInner[k])
	if !ok || deny.kind != ompChoiceDeny {
		return nil, false
	}
	rev := []ompApprovalChoiceRow{deny}
	k--

	c, ok := parseOmpApprovalChoice(rawInner[k])
	if !ok || c.kind != ompChoiceApprove {
		return nil, false
	}
	once := c
	if c.label != "Approve" && c.label != "Approve Once" {
		// Session choice ("Approve <subject> for this session"); once must sit immediately above it.
		rev = append(rev, c)
		k--
		if k < 0 {
			return nil, false
		}
		once, ok = parseOmpApprovalChoice(rawInner[k])
		if !ok || once.kind != ompChoiceApprove || (once.label != "Approve" && once.label != "Approve Once") {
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
			if g.kind == ompChoiceRemember {
				rev = append(rev, g)
				break
			}
			if g.kind == ompChoiceApprove {
				rev = append(rev, g)
				k--
				continue
			}
			break
		}
	}
	choices := make([]ompApprovalChoiceRow, len(rev))
	for i := range rev {
		choices[i] = rev[len(rev)-1-i]
	}
	return choices, len(choices) >= 2
}

// ompApprovalRow is the hints row of omp's approval box when one stands at
// the bottom of the screen (above the composer), -1 otherwise.
func ompApprovalRow(lines []string) int {
	_, row := parseOmpApproval(lines)
	return row
}

// ompApproval parses omp's framed tool-approval dialog, nil without one.
func ompApproval(lines []string) *PendingPrompt {
	p, _ := parseOmpApproval(lines)
	return p
}

func parseOmpApproval(lines []string) (*PendingPrompt, int) {
	nonBlank := 0
	for bottom := len(lines) - 1; bottom >= 0 && nonBlank < 16; bottom-- {
		t := strings.TrimSpace(lines[bottom])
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
		hints := strings.TrimSpace(hintInner)
		if !reOmpApprovalHints.MatchString(hints) {
			continue
		}
		ruleIdx := bottom - 2
		if !isOmpApprovalRule(strings.TrimSpace(lines[ruleIdx]), ascii) {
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

		// Details sit above the choices; strip the 8-row scrollbar when present.
		choiceStart := len(rawInner) - len(choices)
		detailRaw := append([]string(nil), rawInner[:choiceStart]...)
		if len(detailRaw) == ompApprovalDetailRows {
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
		for len(details) > 0 && strings.TrimSpace(details[0]) == "" {
			details = details[1:]
		}
		for len(details) > 0 && strings.TrimSpace(details[len(details)-1]) == "" {
			details = details[:len(details)-1]
		}

		question := title
		if question == "" {
			question = "Approve this action?"
		}
		strict := !reOmpApprovalSelect.MatchString(hints)
		// In drafting mode with highlight on Deny ("Deny and send message"),
		// omp's internal selection may still be on Approve, so relative ↑/↓
		// navigation would mis-target; use direct chords instead.
		draftingDeny := !strict && reOmpApprovalDrafting.MatchString(hints) && choices[cursor].kind == ompChoiceDeny
		p := &PendingPrompt{
			Question: &question,
			Cursor:   cursor,
			Bare:     true,
			Cancel:   true,
			Hints:    &hints,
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
			p.Cursor = -1
			p.Options = []PromptOption{
				{Number: "1", Label: onceLabel, Keys: [][]string{{"ctrl+q"}}},
				{Number: "2", Label: denyLabel, Keys: [][]string{{denyKey}}},
			}
		} else {
			p.Options = make([]PromptOption, len(choices))
			for i, c := range choices {
				p.Options[i] = PromptOption{
					Number:   chatItoa(i + 1),
					Label:    c.label,
					Selected: c.selected,
					Checked:  c.checked,
				}
			}
		}
		if len(details) > 0 {
			p.Context = ompApprovalContext(details)
		}
		return p, hintIdx
	}
	return nil, -1
}

func ompApprovalContext(details []string) *PromptContext {
	var cmd string
	cmdCount := 0
	detail := []string{}
	notes := []string{}
	canExtract := true
	for _, d := range details {
		if rest, ok := strings.CutPrefix(d, "Command: "); ok && strings.TrimSpace(rest) != "" {
			cmd = strings.TrimSpace(rest)
			cmdCount++
		} else if rest, ok := strings.CutPrefix(d, "Reason: "); ok && strings.TrimSpace(rest) != "" {
			notes = append(notes, strings.TrimSpace(rest))
		} else if strings.HasPrefix(d, "Origin: ") {
			detail = append(detail, d)
		} else {
			canExtract = false
			break
		}
	}
	if canExtract && cmdCount == 1 {
		return &PromptContext{Title: "", Detail: detail, Command: &cmd, Notes: notes}
	}
	raw := strings.Join(details, "\n")
	return &PromptContext{Title: "", Detail: []string{}, Notes: []string{}, Raw: &raw}
}
