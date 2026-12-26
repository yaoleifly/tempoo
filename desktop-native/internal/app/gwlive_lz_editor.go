package app

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Live Coding editor laid out as CodeMirror's basicSetup with the
// Strudel theme (codemirror-theme.ts) lays it out: the editor is as high
// as its lines plus .cm-content's 12px padding (which scrolls with the
// text), in a scroll view whose overlay bar shows only while scrolling;
// below it the page's background. The gutter is drawn here, as the
// mygo editor's own is narrower than CodeMirror's:
//
//	.cm-lineNumbers .cm-gutterElement  padding 0 8px 0 12px, digits wide
//	.cm-foldGutter                     10.4 wide
//	.cm-gutters                        padding-right 8
//	.cm-line                           padding-left 6
const (
	lzFontSize   = 14
	lzPadY       = 12
	lzNumPadL    = 12
	lzNumPadR    = 8
	lzFoldW      = 10.4
	lzGuttersPad = 8
	lzLinePadL   = 6
	lzEditorPadL = 8 // the mygo editor's text inset without its gutter
	lzMarkH      = 16
	lzOutline    = 1.5
)

// lzFont is the editor font: CodeMirror's monospace stack resolves to SF
// Mono on macOS, which is what "monospace" is to mygo there.
var lzFont = ui.Font{Family: "monospace", Size: lzFontSize}

// lzLiveState is the editor's own: the caret line last revealed.
type lzLiveState struct {
	line int
	ver  uint64
	init bool
}

// lzConfigure sets the editor's options for this layout, once.
func lzConfigure(st *editor.State) {
	st.Font = lzFont
	st.LineNumbers = editor.LineNumbersOff
	st.NoFolding = true
	st.InlineFolds = true // fb1_lz.go
	st.FitContent = true
	st.NoScrollPastEnd = true
	// bracketMatching(): the bracket by the caret and its match, filled.
	st.AdjacentBrackets, st.FillBrackets = true, true
	if st.OnCompletion == nil {
		st.OnCompletion = func(r editor.CompletionRequest) { lzComplete(st, r) }
	}
}

// lzEditorView builds the editor in its scroll view; focus is called with
// the editor's element as the frame builds it.
func (a *App) lzEditorView(c *ui.Context, p *theme.Palette, s *gwlState, focus func(e ui.Element)) {
	st := s.ed
	lzConfigure(st)
	t := st.Theme
	st.RenderCompletions = func(c *ui.Context, panel ui.Element, m *editor.CompletionMenu) {
		lzRenderCompletions(c, panel, m, p.Dark)
	}
	// The marks' fills go under the text, as the editor's
	// TextBackgrounds; their outlines, which those cannot draw, are boxes.
	marks := s.highlights()
	st.TextBackgrounds = marks

	cw, _ := c.MeasureText(0, ui.Span{Text: "0000000000", Font: lzFont.Family, Size: lzFontSize})
	cw /= 10
	n := st.Buffer.LineCount()
	digits := len(strconv.Itoa(n))
	numW := lzNumPadL + float32(digits)*cw + lzNumPadR
	guttersW := numW + lzFoldW + lzGuttersPad
	textX := guttersW + lzLinePadL
	cur := st.CursorPos()

	ui.Scroll(c.Key("lz-scroll")).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Row(c.Key("lz-cm")).FillWidth().Background(t.Background).Padding(lzPadY, 0).Children(func() {
			ui.Box(c.Key("lz-gutter-space")).Width(textX - lzEditorPadL).Shrink(0)
			e := editor.View(c.Key("editor"), st).Grow(1).MinWidth(0)
			focus(e)

			lineTop := func(i int) float32 { return lzPadY + float32(st.LineTop(i)) }
			lh := float32(st.LineTop(1) - st.LineTop(0))
			if lh <= 0 {
				lh = float32(lzFontSize) * 1.6
			}
			// .cm-activeLineGutter: the gutter elements of the caret's line.
			ui.Box(c.Key("lz-active-gutter")).Absolute().Left(0).Top(lineTop(cur.Line)).Width(numW + lzFoldW).Height(lh).
				Background(t.ActiveLine).PassThrough()
			for i := 0; i < n; i++ {
				if st.LineTop(i+1) <= st.LineTop(i) {
					continue // in a fold
				}
				lzFoldMarker(c, st, i, numW, lineTop(i), lh)
				col := t.LineNumber
				if i == cur.Line {
					col = t.ActiveLineNumber
				}
				ui.Text(c.Key([2]any{"lz-ln", i}), strconv.Itoa(i+1)).Font(lzFont.Family).FontSize(lzFontSize).LineHeight(lh / lzFontSize).
					TextColor(col).TextAlign(ui.End).NoWrap().Absolute().Left(lzNumPadL).Width(float32(digits) * cw).Top(lineTop(i)).Height(lh).PassThrough()
			}
			// .cm-strudel-active: 1.5px #98c379 outline, radius 2, around the 15%
			// fill under the text (TextBackgrounds).
			for i, m := range marks {
				lzMarkBoxes(c, i, st, m.Start, m.End, textX, cw, lineTop, lh)
			}
			// .cm-focused: outline 1px dotted #212121. The scroller clips it
			// but for its bottom edge.
			if st.Focused() {
				ui.Box(c.Key("lz-focus")).Absolute().Left(-1).Top(-1).Right(-1).Bottom(0).
					BorderWidth(0, 0, 1, 0).BorderColor(ui.RGBA(33, 33, 33, 1)).BorderStyle(ui.BorderDotted).PassThrough()
			}
			// Keep the caret in view as CodeMirror's scrollIntoView does:
			// the editor, as high as its lines, does not scroll itself.
			ls := &s.lz
			ver := st.Buffer.Version()
			if !ls.init {
				ls.init, ls.line, ls.ver = true, cur.Line, ver
			} else if st.Focused() && (cur.Line != ls.line || ver != ls.ver) {
				ls.line, ls.ver = cur.Line, ver
				ui.Box(c.Key("lz-caret")).Absolute().Left(0).Width(1).Top(lineTop(cur.Line) - 4).Height(lh + 8).PassThrough().ScrollIntoView()
			}
		})
	})
}

// lzFoldMarker is foldGutter()'s marker of line: ⌄ on a line that folds,
// › on one folded, in the gutter's color, a click folding or unfolding it.
// The fold is the mygo editor's: the lines after the opening bracket up
// to the closing one, shown as its ⋯ (CodeMirror's folds from the
// bracket, a … in the line).
func lzFoldMarker(c *ui.Context, st *editor.State, line int, x, y, lh float32) {
	folded := slices.Contains(st.Folded(), line)
	if !folded && !st.Foldable(line) {
		return
	}
	// CodeMirror's phrases, which the app does not translate.
	mark, tip := "⌄", "Fold line"
	if folded {
		mark, tip = "›", "Unfold line"
	}
	b := ui.Box(c.Key([2]any{"lz-fold", line})).Absolute().Left(x).Top(y).Width(lzFoldW).Height(lh).
		Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(tip).Children(func() {
		ui.Text(c, mark).Font(lzFont.Family).FontSize(lzFontSize).LineHeight(lh / lzFontSize).TextColor(st.Theme.LineNumber).NoWrap()
	})
	if b.Clicked() {
		if folded {
			st.Unfold(line)
		} else {
			st.Fold(line)
		}
		c.Invalidate()
	}
}

// lzMarkBoxes draws a mark from byte offset start to end, a box per line.
func lzMarkBoxes(c *ui.Context, idx int, st *editor.State, start, end int, textX, cw float32, lineTop func(int) float32, lh float32) {
	b := st.Buffer
	p0, p1 := b.Pos(start), b.Pos(end)
	for ln := p0.Line; ln <= p1.Line; ln++ {
		text := b.Line(ln)
		c0, c1 := 0, len(text)
		if ln == p0.Line {
			c0 = min(p0.Col, len(text))
		}
		if ln == p1.Line {
			c1 = min(p1.Col, len(text))
		}
		if c1 <= c0 {
			continue
		}
		x0 := textX + float32(lzColumns(text[:c0], st.TabSize))*cw
		w := float32(lzColumns(text[c0:c1], st.TabSize)) * cw
		y := lineTop(ln) + (lh-lzMarkH)/2
		ui.Box(c.Key([3]any{"lz-mark", idx, ln})).Absolute().Left(x0-lzOutline).Top(y-lzOutline).Width(w+2*lzOutline).Height(lzMarkH+2*lzOutline).
			Border(lzOutline, ui.RGBA(162, 182, 149, 1)).Radius(2 + lzOutline).PassThrough()
	}
}

// lzColumns is how many cells s takes, tabs to the next stop.
func lzColumns(s string, tab int) int {
	if tab <= 0 {
		tab = 2
	}
	n := 0
	for _, r := range s {
		if r == '\t' {
			n += tab - n%tab
		} else {
			n++
		}
	}
	return n
}

// ---- completions: @codemirror/lang-javascript's ----

// lzSnippet is one of lang-javascript's snippets: ${name} is a field,
// the same name the same field, ${} a field of its own.
type lzSnippet struct{ label, detail, body string }

var lzSnippets = []lzSnippet{
	{"function", "definition", "function ${name}(${params}) {\n\t${}\n}"},
	{"for", "loop", "for (let ${index} = 0; ${index} < ${bound}; ${index}++) {\n\t${}\n}"},
	{"for", "of loop", "for (let ${name} of ${collection}) {\n\t${}\n}"},
	{"do", "loop", "do {\n\t${}\n} while (${})"},
	{"while", "loop", "while (${}) {\n\t${}\n}"},
	{"try", "/ catch block", "try {\n\t${}\n} catch (${error}) {\n\t${}\n}"},
	{"if", "block", "if (${}) {\n\t${}\n}"},
	{"if", "/ else block", "if (${}) {\n\t${}\n} else {\n\t${}\n}"},
	{"class", "definition", "class ${name} {\n\tconstructor(${params}) {\n\t\t${}\n\t}\n}"},
	{"import", "named", "import {${names}} from \"${module}\"\n${}"},
	{"import", "default", "import ${name} from \"${module}\"\n${}"},
}

// lzExpandSnippet gives the text of a snippet, its tabs unit and its new
// lines followed by indent, with its fields' ranges in that text, in the
// order they first appear, as CodeMirror's snippet() numbers them.
func lzExpandSnippet(tpl, unit, indent string) (string, [][]editor.Range) {
	var b strings.Builder
	var fields [][]editor.Range
	named := map[string]int{}
	for i := 0; i < len(tpl); i++ {
		switch ch := tpl[i]; {
		case ch == '\t':
			b.WriteString(unit)
		case ch == '\n':
			b.WriteString("\n" + indent)
		case ch == '$' && i+1 < len(tpl) && tpl[i+1] == '{':
			j := strings.IndexByte(tpl[i:], '}')
			name := tpl[i+2 : i+j]
			at := b.Len()
			b.WriteString(name)
			r := editor.Range{Start: at, End: b.Len()}
			if k, ok := named[name]; ok && name != "" {
				fields[k] = append(fields[k], r)
			} else {
				if name != "" {
					named[name] = len(fields)
				}
				fields = append(fields, []editor.Range{r})
			}
			i += j
		default:
			b.WriteByte(ch)
		}
	}
	return b.String(), fields
}

var lzKeywords = strings.Fields("break case const continue default delete export extends false finally in instanceof let new return static super switch this throw true typeof var yield")

// lzDeclRe finds the names the code declares, as localCompletionSource
// does from the syntax tree.
var lzDeclRe = lazyre.New(`\b(const|let|var|function|class)\s+([A-Za-z_$][\w$]*)`)

// lzComplete answers a completion request as CodeMirror's JavaScript
// sources do: snippets, keywords and the names declared, never in a
// string or a comment, and only once a word is begun.
func lzComplete(st *editor.State, r editor.CompletionRequest) {
	if r.Prefix == "" && !r.Explicit {
		st.ShowCompletions(-1, nil)
		return
	}
	b := st.Buffer
	pos := b.Pos(r.Offset)
	line := b.Line(pos.Line)
	if lzInStringOrComment(line[:min(pos.Col, len(line))]) {
		st.ShowCompletions(-1, nil)
		return
	}
	indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	unit := strings.Repeat(" ", max(st.TabSize, 1))
	var items []editor.Completion
	for _, sn := range lzSnippets {
		body, fields := lzExpandSnippet(sn.body, unit, indent)
		items = append(items, editor.Completion{Label: sn.label, Detail: sn.detail, Kind: editor.CompletionKeyword, Insert: body, Fields: fields})
	}
	for _, k := range lzKeywords {
		items = append(items, editor.Completion{Label: k, Kind: editor.CompletionKeyword})
	}
	seen := map[string]bool{}
	for _, m := range lzDeclRe.FindAllStringSubmatch(b.String(), -1) {
		name := m[2]
		if seen[name] || name == r.Prefix {
			continue
		}
		seen[name] = true
		kind := editor.CompletionVariable
		switch m[1] {
		case "function":
			kind = editor.CompletionFunction
		case "class":
			kind = editor.CompletionType
		}
		items = append(items, editor.Completion{Label: name, Kind: kind})
	}
	// CodeMirror's matcher drops scattered matches ("co" in "function");
	// offer the labels the prefix starts, as it does.
	lp := strings.ToLower(r.Prefix)
	kept := items[:0]
	for _, it := range items {
		if strings.HasPrefix(strings.ToLower(it.Label), lp) {
			kept = append(kept, it)
		}
	}
	st.ShowCompletions(r.Offset-len(r.Prefix), kept)
}

// lzInStringOrComment reports whether the end of s, a line up to the
// caret, is in a string or a line comment.
func lzInStringOrComment(s string) bool {
	var q byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case q != 0:
			if ch == '\\' {
				i++
			} else if ch == q {
				q = 0
			}
		case ch == '"' || ch == '\'' || ch == '`':
			q = ch
		case ch == '/' && i+1 < len(s) && s[i+1] == '/':
			return true
		}
	}
	return q != 0
}

// lzRenderCompletions is .cm-tooltip-autocomplete with the Strudel theme:
// #1e2127 / #fff, a 1px #3e4451 / #e5e5e6 border, radius 4, 250 wide at
// least; rows 1px 3px (the theme's 4px 8px loses to the base theme's
// selector, as the reference shows) in the editor font at line-height
// 1.2, the chosen one in the selection color with the theme's text,
// the others in the tooltip's (white in dark); CodeMirror's icon (90%,
// .8em wide, .6em after), the label with the typed text underlined, the
// detail in italics.
func lzRenderCompletions(c *ui.Context, panel ui.Element, m *editor.CompletionMenu, dark bool) {
	ct := m.Theme()
	bg, border, fg := ui.Hex("#ffffff"), ui.Hex("#e5e5e6"), ui.Hex("#383a42")
	if dark {
		bg, border, fg = ui.Hex("#1e2127"), ui.Hex("#3e4451"), ui.Hex("#ffffff")
	}
	fs := float32(lzFontSize)
	// CodeMirror hangs the tooltip from the bottom of the caret's glyph
	// box, 3.5px above the bottom of the 22.5px line.
	panel.Background(bg).Border(1, border).Radius(4).MinWidth(250).MaxWidth(700).Margin(-3.5, 0, 0, 0)
	items := m.Items()
	prefix := m.Prefix()
	panel.Children(func() {
		ui.Scroll(c.Key("lz-rows")).MaxHeight(fs * 10).Scrollbars(false).Children(func() {
			for i, it := range items {
				row := m.Item(i).Row().Justify(ui.Start).AlignItems(ui.Center).Padding(1, 3).FillWidth().Cursor(ui.CursorPointer)
				col := fg
				if i == m.Selected() {
					row.Background(ct.Selection)
					col = ct.Text
				}
				row.Children(func() {
					ui.Text(c, lzCompletionIcon(it.Kind)).FontSize(fs*0.9).LineHeight(1.2).TextColor(col).Opacity(0.6).
						Width(fs*0.9*0.8).TextAlign(ui.Center).Margin(0, fs*0.9*0.6, 0, 0).NoWrap()
					label := it.Label
					n := 0
					if strings.HasPrefix(label, prefix) {
						n = len(prefix)
					}
					ui.RichText(c,
						ui.Span{Text: label[:n], Font: lzFont.Family, Size: fs, Color: col, Underline: true},
						ui.Span{Text: label[n:], Font: lzFont.Family, Size: fs, Color: col},
					).LineHeight(1.2).NoWrap()
					if it.Detail != "" {
						ui.Text(c, it.Detail).Font(lzFont.Family).FontSize(fs).LineHeight(1.2).Italic().TextColor(col).
							Margin(0, 0, 0, fs*0.5).NoWrap()
					}
				})
			}
		})
	})
}

// lzCompletionIcon is .cm-completionIcon-<type>'s content.
func lzCompletionIcon(k editor.CompletionKind) string {
	switch k {
	case editor.CompletionFunction, editor.CompletionMethod:
		return "ƒ"
	case editor.CompletionVariable:
		return "𝑥"
	case editor.CompletionType:
		return "○"
	case editor.CompletionKeyword, editor.CompletionSnippet:
		return "🔑︎"
	}
	return "□"
}
