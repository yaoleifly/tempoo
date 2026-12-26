package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// msgQuote is ParsedQuote (src/atoms/quote.ts).
type msgQuote struct {
	filePath, content string
	start, end        int
}

var (
	msgQuoteRe       = lazyre.New(`^<quote><file_path>([\s\S]*?)</file_path><start_line>(\d+)</start_line><end_line>(\d+)</end_line><content>([\s\S]*?)</content></quote>`)
	msgQuoteLegacyRe = lazyre.New(`^<quote><file_path>([\s\S]*?)</file_path><content>([\s\S]*?)</content></quote>`)
)

// msgParseQuote is parseQuoteFromText: a leading <quote> block and the
// trimmed text after it.
func msgParseQuote(txt string) (*msgQuote, string) {
	if !strings.HasPrefix(txt, "<quote>") {
		return nil, txt
	}
	if m := msgQuoteRe.FindStringSubmatch(txt); m != nil {
		s, _ := strconv.Atoi(m[2])
		e, _ := strconv.Atoi(m[3])
		return &msgQuote{filePath: m[1], start: s, end: e, content: m[4]}, strings.TrimSpace(txt[len(m[0]):])
	}
	if m := msgQuoteLegacyRe.FindStringSubmatch(txt); m != nil {
		return &msgQuote{filePath: m[1], start: 1, end: 1, content: m[2]}, strings.TrimSpace(txt[len(m[0]):])
	}
	return nil, txt
}

// msgStripHidden is stripElementPickBlocks(stripAppshotBlocks(t)).
func msgStripHidden(t string) string {
	if !strings.Contains(t, "<appshot") && !strings.Contains(t, "<picked-element") {
		return t
	}
	return strings.TrimSpace(cmpHiddenCtx.ReplaceAllString(t, ""))
}

type msgQuoteSpans struct {
	dark  bool
	spans [][]ui.Span
	x2gen int // x2_codetheme.go
	used  uint64
}

const msgQuoteHLMax = 256

// msgQuoteHL caches the highlighted lines per message.
var (
	msgQuoteHL    = map[string]*msgQuoteSpans{}
	msgQuoteHLSeq uint64
)

func msgQuoteSpansFor(key string, q *msgQuote, dark bool) [][]ui.Span {
	msgQuoteHLSeq++
	if h := msgQuoteHL[key]; h != nil && h.dark == dark && h.x2gen == x2CodeGen(dark) {
		h.used = msgQuoteHLSeq
		return h.spans
	}
	colors := x2CodePal(dark) // x2_codetheme.go: the base46 scheme's colours
	lines := artTokenize(editor.LanguageFor(q.filePath), q.content)
	out := make([][]ui.Span, len(lines))
	for i, runs := range lines {
		for _, r := range runs {
			out[i] = append(out[i], ui.Span{Text: r.text, Color: colors[r.role], Italic: r.role == artRComment})
		}
	}
	for len(msgQuoteHL) >= msgQuoteHLMax {
		var oldestKey string
		var oldestUsed uint64
		first := true
		for k, v := range msgQuoteHL {
			if first || v.used < oldestUsed {
				oldestKey, oldestUsed, first = k, v.used, false
			}
		}
		delete(msgQuoteHL, oldestKey)
	}
	msgQuoteHL[key] = &msgQuoteSpans{dark: dark, spans: out, x2gen: x2CodeGen(dark), used: msgQuoteHLSeq}
	return out
}

// msgUserQuoteCard is UserMessageQuote: the quoted lines inside the user
// bubble, every line shown, with a line-number gutter.
func (a *App) msgUserQuoteCard(c *ui.Context, p *theme.Palette, key string, q *msgQuote) {
	bg := p.Muted.Alpha(.6)
	if p.Dark {
		bg = p.Muted.Alpha(.4)
	}
	lines := strings.Split(q.content, "\n")
	spans := msgQuoteSpansFor(key, q, p.Dark)
	maxN := q.start + len(lines) - 1
	numW := max(3, len(strconv.Itoa(maxN))+1)
	adv := tkMonoAdvance(11.375)
	gutter := max((float32(numW)+1.5)*adv, float32(len(strconv.Itoa(maxN)))*adv+19.5)
	info := "L" + strconv.Itoa(q.start)
	if q.start != q.end {
		info += "-" + strconv.Itoa(q.end)
	}
	ui.Column(c.Key(key)).FillWidth().Margin(0, 0, 6.5, 0).Radius(8.125).
		Border(1, p.Border.Alpha(.4)).Background(bg).Clip().Children(func() {
		hdr := ui.RGBA(0, 0, 0, 0.05)
		if p.Dark {
			hdr = ui.RGBA(255, 255, 255, 0.05)
		}
		ui.Row(c).FillWidth().Padding(4.875, 9.75).Gap(6.5).AlignItems(ui.Center).
			Background(hdr).BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(.3)).Children(func() {
			ui.Icon(c, tkQuoteIcon).Size(9.75, 9.75).TextColor(p.Primary.Alpha(.7)).Shrink(0)
			ui.Text(c, i18n.T("common.quote", "Quote")).FontSize(11).LineHeight(1.4).FontWeight(500).
				TextColor(p.Foreground.Alpha(.7)).NoWrap()
			ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Justify(ui.End).Gap(4.875).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, tkFileCode).Size(9.75, 9.75).TextColor(p.MutedForeground.Alpha(.7)).Shrink(0)
				ui.Text(c, q.filePath).Font(theme.FontMono).FontSize(10).LineHeight(1.4).TextColor(p.MutedForeground.Alpha(.7)).
					MaxLines(1).MaxWidth(250).Shrink(1).MinWidth(0).Tooltip(q.filePath)
				ui.Text(c, info).Font(theme.FontMono).FontSize(9).LineHeight(1.4).TextColor(p.MutedForeground.Alpha(.5)).
					Background(p.Muted.Alpha(.5)).Padding(1.625, 3.25).Radius(radiusXs).NoWrap().Shrink(0)
			})
		})
		ui.Column(c).FillWidth().Padding(3.25, 0).Children(func() {
			for i, line := range lines {
				ui.Row(c).FillWidth().AlignItems(ui.Start).Children(func() {
					ui.Text(c, strconv.Itoa(q.start+i)).Font(theme.FontMono).FontSize(11.375).LineHeight(1.5).
						TextColor(p.MutedForeground.Alpha(.3)).TextAlign(ui.End).Width(gutter).Padding(0, 9.75).
						Shrink(0).Unselectable()
					var t ui.Element
					if i < len(spans) && len(spans[i]) > 0 {
						t = ui.RichText(c, spans[i]...)
					} else {
						t = ui.Text(c, line).TextColor(p.Foreground.Alpha(.7))
					}
					t.Font(theme.FontMono).FontSize(11.375).LineHeight(1.5).NoWrap().MaxLines(1).
						Grow(1).Shrink(1).MinWidth(0).Padding(0, 9.75, 0, 0)
				})
			}
		})
	})
}
