package herdr

// omp's /switch (and alt+p) opens a framed sheet at the bottom of the pane,
// its own list in place of the input box:
//
//	╭─ Switch Model ──────────────────────────────────────────╮
//	│  Session-only switch — role models stay unchanged · …   │
//	│  🔍 >                                                   │
//	│                                                         │
//	│ ❯ anthropic/claude-haiku-5-5     🧠 37  100k ◫  $0.1/0.5█ │
//	│   openai/gpt-5.6-sol                    272k ◫     $5/30│ │
//	│   ───────────────────────────────────────────────────  │ │
//	│   anthropic/claude-opus-5-5 ●    🧠 59    1m ◫     $4/20│ │
//	│                                                         │
//	│   Claude Haiku 5.5 · 100k ctx · 128k out · …            │
//	│   ○ smol · ○ tiny · ○ memory                            │
//	│ ↑/↓ models · ⏎ use for this session · ⇥ provider · …    │
//	╰─────────────────────────────────────────────────────────╯
//
// Its keys ("⏎ use", "⎋ close") aren't the ones a dialog's hints are read
// by, its stats columns read as a field's value, and the rule between the
// recent models and the rest as a row, so the chat showed no list for it
// (X: @Orz_C). The rule is no row to omp's cursor either: ↑/↓ skip it.

import (
	"strings"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

var (
	reOmpSheetTitle  = lazyre.New(`^\s*╭─\s*(\S.*?)\s*─+╮\s*$`)
	reOmpSheetSearch = lazyre.New(`^(\S{1,4}\s+)?>(\s|$)`)
	reOmpSheetCursor = lazyre.New(`^[❯›→▶>]\s+(\S.*)$`)
	reOmpSheetGap    = lazyre.New(`\s{2,}`)
)

// ompSwitchSheet is the list in omp's model sheet when one holds the bottom
// of the screen, nil otherwise.
func ompSwitchSheet(lines []string) *PendingPrompt {
	bottom := len(lines) - 1
	for bottom >= 0 && strings.TrimSpace(lines[bottom]) == "" {
		bottom--
	}
	if bottom < 4 {
		return nil
	}
	if t := strings.TrimSpace(lines[bottom]); !strings.HasPrefix(t, "╰─") || !strings.HasSuffix(t, "╯") {
		return nil
	}
	// The keys row over the bottom edge: "↑/↓ models · ⏎ use …".
	if !strings.HasPrefix(trimFrame(lines[bottom-1]), "↑/↓ ") {
		return nil
	}
	top := -1
	for i := bottom - 1; i >= 0 && bottom-i <= 40; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "╭") {
			top = i
			break
		}
	}
	if top < 0 {
		return nil
	}
	m := reOmpSheetTitle.FindStringSubmatch(lines[top])
	if m == nil {
		return nil
	}
	title := m[1]
	search := -1
	for i := top + 1; i < bottom-1 && i <= top+3; i++ {
		if reOmpSheetSearch.MatchString(trimFrame(lines[i])) {
			search = i
			break
		}
	}
	if search < 0 {
		return nil
	}
	// One blank row between the search and the list.
	first := search + 1
	if first < bottom-1 && ompSheetRow(lines[first]) == "" {
		first++
	}
	p := &PendingPrompt{Question: &title, Cursor: -1, Bare: true, Cancel: true}
	for i := first; i < bottom-1; i++ {
		t := ompSheetRow(lines[i])
		if t == "" {
			break
		}
		if isRule(t) {
			continue
		}
		selected := false
		if c := reOmpSheetCursor.FindStringSubmatch(t); c != nil {
			t, selected = c[1], true
		}
		label := ompSheetName(t)
		if label == "" {
			continue
		}
		if selected {
			p.Cursor = len(p.Options)
		}
		p.Options = append(p.Options, PromptOption{Number: chatItoa(len(p.Options) + 1), Label: label, Selected: selected})
	}
	// "No models match" is no list: a list has a row under the cursor.
	if p.Cursor < 0 {
		return nil
	}
	return p
}

// ompSheetRow is a row of the sheet without its frame and the scroll bar
// at its right edge.
func ompSheetRow(line string) string {
	return strings.TrimRight(trimFrame(line), "█│ \t")
}

// ompSheetName is a list row's model, without the stats right of it; the
// model in use (its ●) gets the ✓ pi's list has.
func ompSheetName(t string) string {
	if loc := reOmpSheetGap.FindStringIndex(t); loc != nil {
		t = t[:loc[0]]
	} else if i := strings.Index(t, "… "); i >= 0 {
		t = t[:i+len("…")]
	}
	t = strings.TrimSpace(t)
	if strings.HasSuffix(t, " ●") {
		t = strings.TrimSpace(strings.TrimSuffix(t, " ●")) + " ✓"
	}
	return t
}
