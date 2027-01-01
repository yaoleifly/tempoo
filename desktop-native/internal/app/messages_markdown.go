package app

// The assistant's prose, set as a calm article rather than a dashboard:
// 14px text on 23px lines in a softened ink, headings that bind to what
// follows them, list text in one column beside its markers, code and
// tables without frames, one hue for keywords, one for strings, and the
// table's copy/download floating on hover.

import (
	"encoding/csv"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var msgIcDownload = lucide(`<path d="M12 15V3"></path><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"></path><path d="m7 10 5 5 5-5"></path>`)

// The reply's type and rhythm, in ems of its 14px (Font Size zooms the
// window). Every line is a whole number of pixels, so that on a screen of
// one pixel a point the lines of a paragraph stand evenly: text on 23px,
// code on 20. Blocks are 12px apart (chatBlock), a rule too; a heading is
// 20px below what comes before it and 8px above its text.
const (
	msgProseSize       = 14
	msgProseLine       = 23. / msgProseSize
	msgProseBlockGap   = float32(chatBlock) / msgProseSize
	msgProseHeadTop    = 20. / msgProseSize
	msgProseHeadBottom = 8. / msgProseSize
	msgProseRuleGap    = msgProseBlockGap
	msgProseListIndent = 20. / msgProseSize
	msgProseItemGap    = 4. / msgProseSize
	msgProseCodeSize   = 13 // a code block's code, at msgProseCodeLine
	msgProseCodeLine   = 20. / msgProseCodeSize
)

// msgProseHeads are the sizes and line heights of headings 1 to 6, px.
var msgProseHeads = [6][2]float32{{20, 27}, {18, 25}, {16, 23}, {14, 21}, {14, 21}, {14, 21}}

// msgHangingLists sets th's lists with their markers beside the text
// rather than in it: a wrapped line starts under the text above it, not
// under the number.
func msgHangingLists(th *markdown.Theme) {
	th.InsideMarkers, th.DiscBullets = false, true
	th.ListIndent, th.ItemSpacing = msgProseListIndent, msgProseItemGap
}

// msgProseTheme turns th (a copy of a.md's) into the chat prose look.
func msgProseTheme(th *markdown.Theme, p *theme.Palette) {
	th.FontSize, th.LineHeight = msgProseSize, msgProseLine
	th.CodeLineHeight = msgProseCodeLine
	th.CodeBlockPadding = 14. / msgProseSize // w5_codeblock.go adds 2px at the sides
	// Ink: running text a step softer than the page's foreground, so a
	// screenful of it does not glare; headings, strong text and table
	// headers keep the full colour (strong at 600).
	th.Text, th.Strong, th.StrongWeight = p.Foreground.Alpha(.9), p.Foreground, 600
	// Numbers and discs are the text's own ink.
	th.Marker = th.Text
	msgHangingLists(th)
	for i, h := range msgProseHeads {
		th.Headings[i] = markdown.HeadingStyle{Size: h[0] / msgProseSize, Weight: 600, Color: p.Foreground, Top: msgProseHeadTop, Bottom: msgProseHeadBottom, LineHeight: h[1] / h[0]}
	}
	th.BlockSpacing = msgProseBlockGap
	th.FigureSpacing = 0
	th.Rule, th.RuleSpacing = p.Border.Alpha(.6), msgProseRuleGap
	// Inline code is a tinted word: mono at 12px in 90% ink over the
	// code wash, 4px across, 4px corners.
	bg, fg := fb1InlineCode(p, p.Foreground.Alpha(.9))
	fb1CodePill(th, bg, fg, 12, 4, 1, 4)
	// The table: as wide as the text around it and flush with its sides,
	// no frame, no fills, no column lines; headers in full ink over one
	// hairline, body rows apart by a fainter one, cells 12px across and
	// 7px down.
	th.TableFill, th.TableFit, th.TableFlush, th.TableNoFrame, th.TableNoColumnLines = true, false, true, true, true
	th.TableBorder, th.TableHeaderRule = p.Border.Alpha(.5), p.Border
	// No header fill: a zero colour falls back to the default tint, a clear one paints nothing.
	th.TableHeader, th.TableBody = p.Background.Alpha(0), ui.Color{}
	th.TableHeaderText, th.TableHeaderSize = p.Foreground, 0
	th.TableCellPadding = [2]float32{12. / msgProseSize, 7. / msgProseSize}
	th.TableFontSize = 1
	th.TableLineHeight = 21. / msgProseSize
	th.TableMaxColumn = 30
	// A quote: a 2px bar beside the reply's own ink, upright (italic CJK
	// is ugly). Links: font-medium text-primary.
	th.QuoteBar, th.QuoteBarWidth, th.QuoteText = p.MutedForeground.Alpha(.35), 2, th.Text
	th.QuoteItalic = false
	th.QuotePadding = 13. / msgProseSize
	th.Link, th.LinkWeight = p.Primary, 500
	th.CodeColors = msgCodeColors(th.CodeColors, p.Dark)
}

// msgCodeColors is the reply's code palette: calm and low in chroma, three
// hues at most — keywords and commands one muted blue-violet, strings one
// muted green, numbers and constants a muted amber, comments grey — and
// everything else (names, types, punctuation, operators) the code's own
// ink. Each keeps 4.5:1 or more over its code block. A base46 or custom
// scheme (w2MdSchemeTokens) keeps its own colours.
func msgCodeColors(base *editor.Theme, dark bool) *editor.Theme {
	if base == nil || base.Tokens[editor.TokenKeyword].Color != msgOneLight(dark) {
		return base
	}
	ct := *base
	text, kw, str, num, com := "#3a3a41", "#4f5394", "#3f6f45", "#83612a", "#64646d"
	if dark {
		text, kw, str, num, com = "#d6d6dc", "#a7aade", "#9dbf98", "#cfae74", "#96969f"
	}
	ct.Text = ui.Hex(text)
	set := func(hex string, kinds ...editor.TokenKind) {
		for _, k := range kinds {
			ct.Tokens[k] = editor.TokenStyle{Color: ui.Hex(hex)}
		}
	}
	set(text, editor.TokenText, editor.TokenType, editor.TokenVariable, editor.TokenProperty,
		editor.TokenOperator, editor.TokenPunctuation, editor.TokenAttribute)
	set(kw, editor.TokenKeyword, editor.TokenFunction, editor.TokenTag, editor.TokenMeta)
	set(str, editor.TokenString, editor.TokenEscape, editor.TokenRegexp)
	set(num, editor.TokenNumber, editor.TokenConstant)
	set(com, editor.TokenComment)
	return &ct
}

// msgOneLight is the keyword colour of a.md's default (One Light / One
// Dark) palette, which msgCodeColors calms.
func msgOneLight(dark bool) ui.Color {
	if dark {
		return ui.Hex("#c678dd")
	}
	return ui.Hex("#a626a4")
}

// msgTableOverlay is the table's copy and download: a small toolbar
// floating at its top-right corner, shown while the table is hovered or
// the toolbar has focus, taking no room of its own.
func (a *App) msgTableOverlay(p *theme.Palette) func(c *ui.Context, d *parser.Document, i int, box ui.Element) {
	return func(c *ui.Context, d *parser.Document, i int, box ui.Element) {
		b := d.Block(i)
		if b.Kind != parser.Table || b.Open {
			return
		}
		src := d.Source()
		key := "table:" + itoa(b.Start) + ":" + itoa(len(src))
		btn := ghostIcon{w: 22, radius: radiusSm, icon: 13, fg: p.MutedForeground, hoverFg: p.Foreground}
		// The bar is keyed by where the table starts only: a key with the
		// source's length would be a new element, with new state and
		// transitions, every frame a reply streams below the table.
		bar := ui.Row(c.Key("table:"+itoa(b.Start))).Absolute().Top(5).Right(5).Gap(1).Padding(1).
			Background(p.Background).Border(1, p.Border).Radius(radiusMd)
		copiedAt := a.copiedAt[key]
		copied := !copiedAt.IsZero() && c.Now().Sub(copiedAt) < 2*time.Second
		mcCopySweep(c, box, copiedAt, mcSweepFill(p), 4, 28)
		op := float32(0)
		if box.Hovered() || bar.FocusWithin() || copied {
			op = 1
		}
		// Fades in and out as the pointer comes and goes (ease, 150ms).
		op = bar.AnimateWith("op", op, 150*time.Millisecond, ui.CubicBezier(.25, .1, .25, 1))
		bar.Opacity(op)
		bar.Children(func() {
			copyBtn, icon := btn, luCopy
			if copied {
				okFg := msgGreen(p)
				copyBtn.fg, copyBtn.hoverFg, icon = okFg, okFg, luCheck
			}
			if copyBtn.build(c.Key("copy"), p, icon, i18n.T("streamdown.copyTable", "Copy table")).Clicked() {
				c.WriteClipboard(strings.TrimRight(src[b.Start:b.End], "\n"))
				a.copiedAt[key] = c.Now()
				c.After(2 * time.Second)
			}
			if btn.build(c.Key("dl"), p, msgIcDownload, i18n.T("streamdown.downloadTable", "Download table")).Clicked() {
				a.msgSaveTable(msgTableCSV(d, i))
			}
		})
	}
}

// msgTableCSV is the table's cells as CSV, from their source text.
func msgTableCSV(d *parser.Document, i int) string {
	src := d.Source()
	var sb strings.Builder
	w := csv.NewWriter(&sb)
	for r := i + 1; r < d.Block(i).Next; r = d.Block(r).Next {
		var rec []string
		for cell := r + 1; cell < d.Block(r).Next; cell = d.Block(cell).Next {
			cb := d.Block(cell)
			rec = append(rec, strings.TrimSpace(src[cb.Start:cb.End]))
		}
		_ = w.Write(rec)
	}
	w.Flush()
	return sb.String()
}

// msgSaveTable asks where to save a table's CSV and writes it there.
func (a *App) msgSaveTable(data string) {
	parent := a.win
	go func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: parent, DefaultPath: "table.csv",
			Filters: []mygo.FileFilter{{Name: "CSV", Extensions: []string{"csv"}}}})
		if err == nil && path != "" {
			err = os.WriteFile(path, []byte(data), 0o644)
		}
		if err != nil {
			a.update(func() { a.showToast(err.Error()) })
		}
	}()
}
