package app

// tool.tsx ToolOutput's large-output branches and SkillResultView: an
// output past 8,000 characters shows a 2,000-character preview under a
// fade, its size, and a Show full output / Collapse output toggle; past
// 50,000 a smaller preview, an amber size warning and "Show full output
// (may be slow)". A Skill's string result renders as Markdown.

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	w6LargeOutput     = 8_000  // LARGE_OUTPUT_CHAR_THRESHOLD
	w6VeryLargeOutput = 50_000 // VERY_LARGE_OUTPUT_THRESHOLD
	w6OutputPreview   = 2_000  // PREVIEW_LENGTH
)

// w6OutState is one tool call's showFullOutput, reset when its output
// changes (as the useEffect on formattedOutput does).
type w6OutState struct {
	full bool
	n    int
}

var w6Out = map[string]*w6OutState{}

// w6Skill is the Skill result's Markdown look (RESULT_MARKDOWN_CLASS:
// the reply's prose at text-sm), rebuilt when the prose theme is.
var w6Skill struct {
	of   *markdown.Theme
	opts markdown.Options
}

// w6FormatBytes is tool.tsx's formatBytes.
func w6FormatBytes(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	kb := float64(n) / 1024
	if kb < 1024 {
		if kb >= 100 {
			return fmt.Sprintf("%.0f KB", kb)
		}
		return fmt.Sprintf("%.1f KB", kb)
	}
	mb := kb / 1024
	if mb >= 100 {
		return fmt.Sprintf("%.0f MB", mb)
	}
	return fmt.Sprintf("%.1f MB", mb)
}

// w6Result draws the Skill and large-output results; false leaves the
// result to msgResult.
func (a *App) w6Result(c *ui.Context, p *theme.Palette, pt *api.Part, out string) bool {
	if pt.ErrorText != "" {
		return false
	}
	if diffs := toolACPDiffs(pt.Output); len(diffs) > 0 {
		// ToolOutput's ACP diff content: File Changes, each path over its
		// highlighted EditToolDiff.
		msgToolSection(c).Clip().Children(func() {
			a.msgSectionTitle(c, p, "toolBlock.fileChanges", "File Changes")
			for i, d := range diffs {
				ui.Column(c.Key(fmt.Sprint("w6acp", i))).Gap(3.25).Children(func() {
					ui.Text(c, d.Path).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
					a.w6ACPDiff(c, p, pt.ToolCallID, i, d.Path, d.OldText, d.NewText)
				})
			}
		})
		return true
	}
	if msgToolName(pt) == "Skill" && len(pt.Output) > 0 && pt.Output[0] == '"' && strings.TrimSpace(out) != "" {
		a.w6SkillResult(c, p, out)
		return true
	}
	if len(out) <= w6LargeOutput {
		return false
	}
	st := w6Out[pt.ToolCallID]
	if st == nil {
		st = &w6OutState{}
		w6Out[pt.ToolCallID] = st
	}
	if st.n != len(out) {
		st.full, st.n = false, len(out)
	}
	_, wh := c.Size()
	size := w6FormatBytes(len(out))
	mono := func(s string) {
		ui.Text(c, s).Font(theme.FontMono).FontSize(textXs).LineHeight(1.625).TextColor(p.Foreground).Selectable()
	}
	bg := p.Muted.Alpha(.3).Over(p.Background)
	fade := func(h float32) {
		// bg-gradient-to-t from-background to-transparent
		ui.Box(c).Absolute().Left(0).Right(0).Bottom(0).Height(h).Gradient(bg.Alpha(0), bg, 180).PassThrough()
	}
	link := func(label string) bool {
		b := ui.ButtonBase(c).Label(label).Cursor(ui.CursorPointer)
		hov := b.Hovered()
		b.Children(func() {
			t := ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Primary)
			if hov {
				t.Underline()
			}
		})
		return b.Clicked()
	}
	msgToolSection(c).Children(func() {
		a.msgSectionTitle(c, p, "toolBlock.result", "Result")
		msgToolSection(c).Children(func() {
			box := func() ui.Element {
				return msgToolBox(c, p).Padding(chatBoxY, chatBoxX)
			}
			footer := func(left func(), label string) {
				ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
					left()
					if link(label) {
						st.full = !st.full
					}
				})
			}
			switch {
			case len(out) > w6VeryLargeOutput && !st.full:
				box().MaxHeight(104).Clip().Children(func() {
					mono(w6Prefix(out, w6OutputPreview))
					fade(26)
				})
				footer(func() {
					amber := ui.Hex("#b28a71")
					if p.Dark {
						amber = ui.Hex("#d3bb93")
					}
					ui.Text(c, i18n.T("chat.outputLarge", "⚠ Large output: {{size}}", "size", size)).FontSize(textXs).LineHeight(lhXs).TextColor(amber)
				}, i18n.T("chat.outputShowAll", "Show full output (may be slow)"))
			case st.full:
				ui.Scroll(c.Key("w6-out-full")).MaxHeight(wh*.6).Radius(radiusMd).Border(1, p.Border.Alpha(.6)).Background(p.Muted.Alpha(.3)).
					Children(func() {
						ui.Column(c).Padding(chatBoxY, chatBoxX).Children(func() { mono(out) })
					})
				footer(func() {
					ui.Text(c, size+" total").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				}, "Collapse output")
			default:
				box().MaxHeight(156).Clip().Children(func() {
					mono(w6Prefix(out, w6OutputPreview))
					fade(32.5)
				})
				footer(func() {
					ui.Text(c, size+" total").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				}, "Show full output")
			}
		})
	})
	return true
}

// w6Prefix is s's first n UTF-16-ish characters, cut on a rune boundary.
func w6Prefix(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := n
	for i > 0 && i < len(s) && s[i]&0xC0 == 0x80 {
		i--
	}
	return s[:i]
}

// w6SkillResult is SkillResultView: a Result heading over the Markdown,
// at most 60vh tall.
func (a *App) w6SkillResult(c *ui.Context, p *theme.Palette, md string) {
	s := a.msgMarkdown(p)
	if w6Skill.of != s.prose.Theme {
		msgCopyOptions(&w6Skill.opts, &s.prose)
		th := *s.prose.Theme
		th.FontSize = textSm
		th.LineHeight = lhSm
		w6Skill.opts.Theme, w6Skill.of = &th, s.prose.Theme
	}
	_, wh := c.Size()
	msgToolSection(c).Children(func() {
		mgLabelText(c, p, i18n.T("toolBlock.result", "Result")).Unselectable()
		ui.Scroll(c.Key("w6-skill")).MaxHeight(wh * .6).Children(func() {
			markdown.View(c, md, &w6Skill.opts)
		})
	})
}
