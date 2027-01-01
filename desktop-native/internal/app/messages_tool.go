package app

// The headless ToolCallBlock a rail row opens: Bash as one quiet block,
// Edit and Write as their diff, every other tool as its Arguments and
// Result sections.

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// msgToolCard is a standalone tool (Task, a question card, generative UI):
// the full tool block.
func (a *App) msgToolCard(c *ui.Context, p *theme.Palette, m *api.Message, pt *api.Part) {
	if a.bpGenUI(c, p, m, pt) { // bp_genui.go
		return
	}
	if a.msgToolCardExt(c, p, m, pt) {
		return
	}
	if n := msgToolName(pt); n == "AskUserQuestion" || strings.EqualFold(n, "ask_user_question") || w6IsAskQuestion(n) {
		a.msgAskResultCard(c, p, pt)
		return
	}
	ui.Column(c).Gap(chatStep).Children(func() {
		a.toolBlock(c, p, pt)
		a.msgApprovalBlock(c, p, pt)
	})
}

func (a *App) msgToolDetail(c *ui.Context, p *theme.Palette, pt *api.Part) {
	pt = y1StripPart(pt) // y1_origin.go: model-only markers
	if a.msgToolDetailExt(c, p, pt) {
		return
	}
	defer a.msgToolDetailAfter(c, p, pt)
	name := msgToolName(pt)
	diff := (name == "Edit" || name == "Write") && msgDiffShaped(msgInput(pt))
	switch {
	case name == "Bash":
		a.msgBashBare(c, p, pt)
	case diff && pt.ErrorText == "":
		a.msgDiffBare(c, p, pt, name)
	case diff:
		a.msgDiffBare(c, p, pt, name)
		a.msgResult(c, p, pt)
	default:
		a.msgArguments(c, p, pt)
		a.msgResult(c, p, pt)
	}
	a.msgApprovalBlock(c, p, pt)
}

// msgDiffShaped reports whether an Edit or Write input is the text-replace
// kind a diff can show (tool.tsx isEditToolInput / isWriteToolInput). The
// hashline Edit ({path, edits: [{op, pos, lines}]}, Settings → Chat →
// Hashline edit mode) names lines by tag and carries no old text: as a
// diff it drew nothing, and its row, open from the start, seemed not to
// answer a click. Like Electron, it shows its arguments and result.
// A call still streaming in has no keys yet and stays a diff.
func msgDiffShaped(in map[string]any) bool {
	for _, k := range []string{"file_path", "old_string", "new_string", "content"} {
		if _, ok := in[k]; ok {
			return true
		}
	}
	_, edits := in["edits"]
	_, path := in["path"]
	return !edits && !path
}

// msgBashBare is BashToolContent bare: `$ command`, then the output under
// a hairline.
func (a *App) msgBashBare(c *ui.Context, p *theme.Palette, pt *api.Part) {
	in := msgInput(pt)
	cmd := msgStr(in["command"])
	out := ""
	if pt.State == "input-available" && pt.Stream != nil && (pt.Stream.Stdout != "" || pt.Stream.Stderr != "") {
		out = msgJoin(pt.Stream.Stdout, pt.Stream.Stderr)
	} else if len(pt.Output) > 0 {
		out = ltDecodeOnce(pt.Output, "bash", func() string {
			var o struct{ Stdout, Stderr string }
			var str string
			if json.Unmarshal(pt.Output, &o) == nil {
				return msgJoin(o.Stdout, o.Stderr)
			} else if json.Unmarshal(pt.Output, &str) == nil {
				return str
			}
			return ""
		})
	}
	mono := func(s string, fg ui.Color) ui.Element {
		return ui.Text(c, s).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(fg).Selectable()
	}
	msgToolBox(c, p).Children(func() {
		if cmd != "" {
			ui.Column(c).Padding(chatBoxY, chatBoxX).Children(func() { mono("$ "+cmd, p.Foreground.Alpha(.9)) })
		}
		if out != "" {
			shown, cut := msgBashTail(out)
			ui.Scroll(c).MaxHeight(234).BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(.5)).Children(func() {
				ui.Column(c).Padding(chatBoxY, chatBoxX).Children(func() {
					if cut > 0 {
						mono(i18n.T("toolBlock.earlierOutput", "… {{size}} earlier output not shown", "size", w6FormatBytes(cut)), p.MutedForeground.Alpha(.7))
					}
					monoLinked(c, p, shown, textXs, lhXs, p.MutedForeground) // codeurl.go
				})
			})
		}
		if pt.ErrorText != "" {
			ui.Column(c).Padding(chatBoxY, chatBoxX).BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(.5)).Children(func() {
				mono(pt.ErrorText, msgRed(p))
			})
		}
	})
}

func msgJoin(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "\n" + b
}

// ---- the diff ----

type msgDiffLine struct {
	op   byte // ' ', '-', '+'
	old  int
	new  int
	text string
}

// msgLineDiff is a line LCS diff, old and new lines numbered apart.
func msgLineDiff(a, b string) []msgDiffLine {
	var x, y []string
	if a != "" {
		x = strings.Split(a, "\n")
	}
	if b != "" {
		y = strings.Split(b, "\n")
	}
	n, m := len(x), len(y)
	if n*m > 4_000_000 {
		// Too big to align: all out, all in.
		var out []msgDiffLine
		for i, s := range x {
			out = append(out, msgDiffLine{op: '-', old: i + 1, text: s})
		}
		for j, s := range y {
			out = append(out, msgDiffLine{op: '+', new: j + 1, text: s})
		}
		return out
	}
	t := make([][]int32, n+1)
	for i := range t {
		t[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if x[i] == y[j] {
				t[i][j] = t[i+1][j+1] + 1
			} else {
				t[i][j] = max(t[i+1][j], t[i][j+1])
			}
		}
	}
	var out []msgDiffLine
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && x[i] == y[j]:
			out = append(out, msgDiffLine{op: ' ', old: i + 1, new: j + 1, text: x[i]})
			i++
			j++
		case j < m && (i == n || t[i][j+1] > t[i+1][j]):
			out = append(out, msgDiffLine{op: '+', new: j + 1, text: y[j]})
			j++
		default:
			out = append(out, msgDiffLine{op: '-', old: i + 1, text: x[i]})
			i++
		}
	}
	return out
}

// msgDiffBare is ToolInput bareDiff: EditToolDiff in a py-1 wrapper.
func (a *App) msgDiffBare(c *ui.Context, p *theme.Palette, pt *api.Part, name string) {
	if a.w6DiffBare(c, p, pt, name) { // w6_diff.go: EditToolDiff
		return
	}
	in := msgInput(pt)
	var lines []msgDiffLine
	if name == "Write" {
		lines = msgLineDiff("", msgStr(in["content"]))
	} else {
		lines = msgLineDiff(msgStr(in["old_string"]), msgStr(in["new_string"]))
	}
	red, green := ui.Hex("#b17d78").Alpha(.15), ui.Hex("#87ae8d").Alpha(.15)
	ui.Column(c).Children(func() {
		ui.Column(c).Radius(radiusMd).Border(1, p.Border.Alpha(.6)).Background(p.Muted.Alpha(.4)).Clip().Children(func() {
			ui.Column(c).Children(func() {
				ui.Column(c).Shrink(0).Grow(1).Children(func() {
					for _, l := range lines {
						bg, mark, num, fg := p.Muted.Alpha(0), "", l.new, p.MutedForeground
						switch l.op {
						case '-':
							bg, mark, num, fg = red, "-", l.old, msgRed(p)
						case '+':
							bg, mark, fg = green, "+", msgGreen(p)
						}
						ui.Row(c).Height(18).Background(bg).Children(func() {
							gutter := p.Muted
							if l.op != ' ' {
								gutter = bg.Over(p.Muted)
							}
							ui.Row(c).Width(45.5).Shrink(0).Background(gutter).Justify(ui.End).PaddingEnd(6.5).Children(func() {
								g := func(s string, ml float32) {
									ui.Text(c, s).Font(theme.FontMono).FontSize(textXs).LineHeight(18.0 / textXs).TextColor(fg).MarginStart(ml).Unselectable()
								}
								g(fmt.Sprint(num), 0)
								if mark != "" {
									g(mark, 3.25)
								}
							})
							ui.Text(c, l.text).Font(theme.FontMono).FontSize(textXs).LineHeight(18.0 / textXs).TextColor(p.Foreground).NoWrap().Selectable()
						})
					}
				})
			})
		})
	})
}

// ---- Arguments and Result ----

var msgCodeLikeKey = map[string]bool{"code": true, "script": true, "source": true, "content": true, "sql": true, "query": true,
	"patch": true, "diff": true, "body": true, "html": true, "css": true, "svg": true, "markdown": true, "md": true, "template": true, "prompt": true}

func msgArgLanguage(key, hint string) string {
	switch k := strings.ToLower(key); k {
	case "code", "script", "source":
		if hint != "" {
			return hint
		}
		return "typescript"
	case "sql", "query":
		return "sql"
	case "patch", "diff":
		return "diff"
	case "html", "css", "markdown":
		return k
	case "svg":
		return "xml"
	case "md":
		return "markdown"
	}
	if hint != "" {
		return hint
	}
	return "plaintext"
}

func (a *App) msgSectionTitle(c *ui.Context, p *theme.Palette, key, fb string) {
	mgLabelText(c, p, i18n.T(key, fb)).Unselectable()
}

// msgFence fences code for the Markdown renderer, longer than any run of
// backticks in it.
func msgFence(code, lang string) string {
	f := "```"
	for strings.Contains(code, f) {
		f += "`"
	}
	return f + lang + "\n" + code + "\n" + f
}

// msgArguments is ToolInput's object view: the scalars as a two-column
// list, then each block value as a code block.
func (a *App) msgArguments(c *ui.Context, p *theme.Palette, pt *api.Part) {
	in := msgInput(pt)
	keys := msgInputKeys(pt)
	name := msgToolName(pt)
	hint, _ := in["language"].(string)
	isBlock := func(k string, v any) bool {
		switch t := v.(type) {
		case []any, map[string]any:
			return true
		case string:
			if strings.EqualFold(strings.NewReplacer("-", "", "_", "").Replace(name), "websearch") && strings.EqualFold(k, "query") {
				return false
			}
			return msgCodeLikeKey[strings.ToLower(k)] || strings.Contains(t, "\n") || len([]rune(t)) > 120
		}
		return false
	}
	msgToolSection(c).Children(func() {
		a.msgSectionTitle(c, p, "toolBlock.arguments", "Arguments")
		if len(keys) == 0 {
			ui.Text(c, i18n.T("toolBlock.noArguments", "No arguments")).FontSize(textSm).LineHeight(lhSm).Italic().TextColor(p.MutedForeground)
			return
		}
		ui.Column(c).Gap(chatStep).Children(func() {
			var scalars, blocks []string
			for _, k := range keys {
				if isBlock(k, in[k]) {
					blocks = append(blocks, k)
				} else {
					scalars = append(scalars, k)
				}
			}
			if len(scalars) > 0 {
				ui.Grid(c).ColumnTracks(ui.FitContent(), ui.Fr(1)).GapX(13).GapY(chatTight).Children(func() {
					for _, k := range scalars {
						ui.Text(c.Key("dt"+k), k).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(.7))
						v := in[k]
						s, ok := v.(string)
						if !ok {
							s = msgStr(v)
						}
						ui.Text(c.Key("dd"+k), s).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).MinWidth(0).Selectable()
					}
				})
			}
			for _, k := range blocks {
				v := in[k]
				code, lang := "", "json"
				if s, ok := v.(string); ok {
					code, lang = s, msgArgLanguage(k, hint)
				} else {
					b, _ := json.MarshalIndent(v, "", "  ")
					code = string(b)
				}
				ui.Column(c.Key("blk" + k)).Gap(chatTight).Children(func() {
					ui.Text(c, k).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(.7))
					a.msgCodeBox(c, p, "arg:"+pt.ToolCallID+":"+k, code, lang)
				})
			}
		})
	})
}

// msgCodeBox is an argument's code in a step's box, the copy button at its
// top right.
func (a *App) msgCodeBox(c *ui.Context, p *theme.Palette, key, code, lang string) {
	s := a.msgMarkdown(p)
	msgToolBox(c, p).Children(func() {
		shown, _ := msgCapText(code) // msg_huge.go: Copy still copies it all
		markdown.View(c, msgFence(shown, lang), &s.code)
		copied := !a.copiedAt[key].IsZero() && c.Now().Sub(a.copiedAt[key]) < 2*time.Second
		icon := luCopy
		if copied {
			icon = luCheck
		}
		ui.Column(c).Absolute().Top(6.5).Right(6.5).Radius(radiusMd).Background(p.Background.Alpha(.8)).BackdropBlur(2).Children(func() {
			if (ghostIcon{w: iconBtn, radius: radiusMd, icon: iconSize, fg: p.MutedForeground}).build(c, p, icon, "Copy").Clicked() {
				c.WriteClipboard(code)
				a.copiedAt[key] = c.Now()
				c.After(2 * time.Second)
			}
		})
	})
}

// msgResult is ToolOutput: the error, or the result highlighted as JSON.
func (a *App) msgResult(c *ui.Context, p *theme.Palette, pt *api.Part) {
	if len(pt.Output) == 0 && pt.ErrorText == "" {
		return
	}
	if pt.ErrorText == "" && a.srcWebSearchResult(c, p, pt) { // src_sources.go
		return
	}
	s := a.msgMarkdown(p)
	out := ltDecodeOnce(pt.Output, "result", func() string {
		if len(pt.Output) == 0 {
			return ""
		}
		var str string
		if json.Unmarshal(pt.Output, &str) == nil {
			return str
		}
		return prettyJSON(pt.Output)
	})
	if a.w6Result(c, p, pt, out) { // w6_tooloutput.go: Skill Markdown, large outputs
		return
	}
	msgToolSection(c).Children(func() {
		if pt.ErrorText != "" {
			a.msgSectionTitle(c, p, "toolBlock.error", "Error")
			ui.Column(c).Radius(radiusMd).Border(1, p.Destructive.Alpha(.4)).Background(p.Destructive.Alpha(.1)).Padding(chatBoxY, chatBoxX).Children(func() {
				ui.Text(c, pt.ErrorText).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive).Selectable()
			})
			return
		}
		a.msgSectionTitle(c, p, "toolBlock.result", "Result")
		msgToolBox(c, p).Children(func() {
			if len(out) > 20000 {
				// Large output: a plain preview, as the Electron view's.
				ui.Column(c).MaxHeight(156).Clip().Padding(chatBoxY, chatBoxX).Children(func() {
					ui.Text(c, out[:5000]).Font(theme.FontMono).FontSize(textXs).LineHeight(1.625).Selectable()
				})
				return
			}
			markdown.View(c, msgFence(out, msgOutputLang(out)), &s.code)
		})
	})
}

// msgOutputLang is the language a result is coloured as: JSON when it looks
// like it, else none. Prose coloured as JSON came out red, as an error.
func msgOutputLang(out string) string {
	if s := strings.TrimLeft(out, " \n\r\t"); s != "" && (s[0] == '{' || s[0] == '[') {
		return "json"
	}
	return "plaintext"
}

// msgBashMax is how much of a command's output its card lays out: the
// end, where a build or test run says how it went. Laying out megabytes
// of log as one text took seconds a frame and hundreds of MB.
const msgBashMax = 64 << 10

// msgBashTail is out's last msgBashMax bytes from a line start, and how
// many bytes came before them.
func msgBashTail(out string) (string, int) {
	if len(out) <= msgBashMax {
		return out, 0
	}
	i := len(out) - msgBashMax
	if j := strings.IndexByte(out[i:], '\n'); j >= 0 && j < 4096 {
		i += j + 1
	} else {
		for i < len(out) && !utf8.RuneStart(out[i]) {
			i++
		}
	}
	return out[i:], i
}
