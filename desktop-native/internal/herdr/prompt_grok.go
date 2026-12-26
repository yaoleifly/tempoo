package herdr

// Grok Build presents directory-trust and permission confirmations with
// right-aligned single-letter hotkeys instead of numbered options:
//
//	Do you trust the contents of this directory?
//	/path/to/project
//	Grok Build may run or modify contents in this directory,
//	                 posing security risks.
//
//	             Yes, proceed                 y
//	             No, quit                     n
//
// Each choice is answered by pressing its hotkey directly (via PromptOption.Keys).

import (
	"strconv"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

var (
	reGrokHotkeyOpt = lazyre.New(`^\s*(?:([❯›>])\s*)?([A-Za-z][^│┃║\r\n]{1,60}?)\s{4,}([a-z])\s*$`)
	reGrokConfirm   = lazyre.New(`(?i)\b(yes|no|allow|deny|proceed|quit|reject|cancel|approve|trust|accept|skip|always|once)\b`)
)

// grokHotkeyPrompt parses Grok Build's right-aligned hotkey prompt when no
// standard numbered or cursor-navigated prompt matched.
func grokHotkeyPrompt(whole []string) *PendingPrompt {
	off := max(0, len(whole)-40)
	raw := whole[off:]
	lines := make([]string, len(raw))
	for i, l := range raw {
		lines[i] = trimFrame(l)
	}
	type optRow struct {
		idx      int
		label    string
		key      string
		selected bool
	}
	var best []optRow
	var cur []optRow
	seenKey := map[string]bool{}
	flush := func() {
		if len(cur) >= 2 {
			hasY, hasN := false, false
			for _, o := range cur {
				if o.key == "y" {
					hasY = true
				}
				if o.key == "n" {
					hasN = true
				}
			}
			if hasY && hasN {
				best = append([]optRow(nil), cur...)
			}
		}
		cur = nil
		clear(seenKey)
	}
	blanks := 0
	for i, line := range lines {
		if line == "" {
			if len(cur) > 0 {
				blanks++
				if blanks > 1 {
					flush()
				}
			}
			continue
		}
		if m := reGrokHotkeyOpt.FindStringSubmatch(line); m != nil {
			key := m[3]
			if !seenKey[key] {
				blanks = 0
				seenKey[key] = true
				cur = append(cur, optRow{
					idx:      i,
					label:    strings.TrimSpace(m[2]),
					key:      key,
					selected: m[1] != "",
				})
				continue
			}
		}
		if len(cur) > 0 {
			flush()
		}
		blanks = 0
	}
	flush()
	if len(best) < 2 {
		return nil
	}
	start, end := best[0].idx, best[len(best)-1].idx
	if InputBoxBelow(lines, end) {
		return nil
	}
	// Collect the question and detail lines above the hotkey choices.
	var above []string
	for k := start - 1; k >= 0 && start-k <= 12; k-- {
		t := lines[k]
		if t == "" {
			if len(above) > 0 {
				break
			}
			continue
		}
		if isRule(t) || allIn(t, "─━═╭╮╰╯") {
			if len(above) > 0 {
				break
			}
			continue
		}
		above = append(above, t)
	}
	if len(above) == 0 {
		return nil
	}
	// Reverse to top-to-bottom order.
	for l, r := 0, len(above)-1; l < r; l, r = l+1, r-1 {
		above[l], above[r] = above[r], above[l]
	}
	hasQ := false
	qIdx := -1
	for i, t := range above {
		if strings.Contains(t, "?") {
			hasQ = true
			qIdx = i
			break
		}
	}
	confirmCount := 0
	for _, o := range best {
		if reGrokConfirm.MatchString(o.label) {
			confirmCount++
		}
	}
	if !hasQ && confirmCount < 2 {
		return nil
	}
	if qIdx < 0 {
		qIdx = 0
	}
	question := above[qIdx]
	var detail []string
	for i, t := range above {
		if i != qIdx {
			detail = append(detail, t)
		}
	}
	opts := make([]PromptOption, len(best))
	for i, o := range best {
		opts[i] = PromptOption{
			Number:   strconv.Itoa(i + 1),
			Label:    o.label,
			Selected: o.selected,
			Keys:     [][]string{{o.key}},
		}
	}
	p := &PendingPrompt{
		Question: &question,
		Options:  opts,
		Cursor:   -1,
	}
	if len(detail) > 0 {
		p.Context = &PromptContext{Detail: detail, Notes: []string{}}
	}
	return p
}
