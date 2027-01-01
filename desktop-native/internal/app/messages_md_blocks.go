package app

// The assistant's infographic and Strudel code blocks, as
// infographic-block.tsx and strudel-block.tsx show them: their headers,
// buttons, zoom, and the states between. The infographic draws natively
// from @antv/infographic's DSL, by the family of its template (lists and
// steps, grids, timelines, trees, pies and bars); the Strudel card's
// buttons hand the pattern to the Live Coding window.

import (
	"hash/fnv"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var (
	mdIcZoomIn       = lucide(`<circle cx="11" cy="11" r="8"/><line x1="21" x2="16.65" y1="21" y2="16.65"/><line x1="11" x2="11" y1="8" y2="14"/><line x1="8" x2="14" y1="11" y2="11"/>`)
	mdIcZoomOut      = lucide(`<circle cx="11" cy="11" r="8"/><line x1="21" x2="16.65" y1="21" y2="16.65"/><line x1="8" x2="14" y1="11" y2="11"/>`)
	mdIcMaximize2    = lucide(`<path d="M15 3h6v6"/><path d="m21 3-7 7"/><path d="m3 21 7-7"/><path d="M9 21H3v-6"/>`)
	mdIcPlay         = lucide(`<path d="M5 5a2 2 0 0 1 3.008-1.728l11.997 6.998a2 2 0 0 1 .003 3.458l-12 7A2 2 0 0 1 5 19z"/>`)
	mdIcExternalLink = lucide(`<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>`)
)

// msgMdBlock is what a diagram block keeps across frames: its zoom and
// pan, and when its source was copied.
type msgMdBlock struct {
	zoom       float32
	panX, panY float32
	moved      float32 // how far the press on it has gone (pointer)
	copiedAt   time.Time
	// a Mermaid block's last diagram, kept while the next streams
	mer     *merDiagram
	merCode string
	merAt   time.Time
	used    uint64
}

// pointer is the mouse on a diagram in a chat, at box. At its own size a
// click opens it full screen (open) and a drag leaves it where it is;
// zoomed in, a drag moves it (panning). Let go inside, a press that moved
// counts as a click for the toolkit, but not here.
func (st *msgMdBlock) pointer(box ui.Element) (open, panning bool) {
	zoomed := st.zoom > 1.001
	dx, dy, pressed := box.Dragged()
	if pressed {
		st.moved += max(dx, -dx) + max(dy, -dy)
	}
	if !zoomed {
		st.panX, st.panY = 0, 0
	} else if pressed {
		st.panX += dx
		st.panY += dy
	}
	open = box.Clicked() && st.moved <= 4
	if !pressed {
		st.moved = 0
	}
	switch {
	case !zoomed:
		box.Cursor(ui.CursorZoomIn)
	case pressed:
		box.Cursor(ui.CursorGrabbing)
	default:
		box.Cursor(ui.CursorGrab)
	}
	return open, zoomed && pressed
}

const msgMdBlocksMax = 256

var (
	msgMdBlocks    = map[string]*msgMdBlock{}
	msgMdBlocksSeq uint64
)

// mdBlockState is the state of the block of language lang with code.
func mdBlockState(lang, code string) *msgMdBlock {
	h := fnv.New64a()
	h.Write([]byte(code))
	k := lang + ":" + strconv.FormatUint(h.Sum64(), 36)
	msgMdBlocksSeq++
	s := msgMdBlocks[k]
	if s == nil {
		for len(msgMdBlocks) >= msgMdBlocksMax {
			var oldestKey string
			var oldestUsed uint64
			first := true
			for ek, ev := range msgMdBlocks {
				if first || ev.used < oldestUsed {
					oldestKey, oldestUsed, first = ek, ev.used, false
				}
			}
			if ev := msgMdBlocks[oldestKey]; ev != nil {
				delete(azIgs, ev)
			}
			delete(msgMdBlocks, oldestKey)
		}
		s = &msgMdBlock{zoom: 1, used: msgMdBlocksSeq}
		msgMdBlocks[k] = s
	} else {
		s.used = msgMdBlocksSeq
	}
	return s
}

// mdHeaderBtn is the infographic header's buttons: px-2 py-1 rounded,
// size-3.5 icons, hover:bg-muted hover:text-foreground.
func mdHeaderBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, disabled bool) bool {
	b := ui.ButtonBase(c).Padding(3.25, 6.5).Radius(radiusXs).Label(label).Tooltip(label).Disabled(disabled).AlignItems(ui.Center)
	fg := p.MutedForeground
	if b.Hovered() && !disabled {
		b.Background(p.Muted)
		fg = p.Foreground
	}
	if disabled {
		b.Opacity(0.4)
	}
	b.Children(func() { ui.Icon(c, icon).Size(11.375, 11.375).TextColor(fg) })
	return b.Clicked() && !disabled
}

// mdCopied reports whether st's source was copied in the last 2s.
func mdCopied(c *ui.Context, st *msgMdBlock) bool {
	return !st.copiedAt.IsZero() && c.Now().Sub(st.copiedAt) < 2*time.Second
}

func mdCopy(c *ui.Context, st *msgMdBlock, code string) {
	// the fence's last newline stays behind: a pasted command waits for Return
	c.WriteClipboard(strings.TrimSuffix(code, "\n"))
	st.copiedAt = c.Now()
	c.After(2 * time.Second)
}

func mdDivider(c *ui.Context, p *theme.Palette, mx float32) {
	ui.Box(c).Size(1, 13).Margin(0, mx).Background(p.Border).Shrink(0)
}

// ---- infographic ----

type igItem struct {
	label, desc, value, icon string
	children                 []*igItem
}

type igDoc struct {
	template, title, desc string
	items                 []*igItem
}

// igParse reads @antv/infographic's DSL: "infographic <template>", then
// data's title and items (label, desc, value, icon, children).
func igParse(src string) (*igDoc, string) {
	d := &igDoc{}
	type open struct {
		indent int
		it     *igItem
	}
	var stack []open
	for _, raw := range strings.Split(src, "\n") {
		line := strings.TrimRight(raw, " \t\r")
		text := strings.TrimLeft(line, " \t")
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		indent := len(line) - len(text)
		if d.template == "" {
			f := strings.Fields(text)
			if len(f) < 2 || f[0] != "infographic" {
				return nil, "Invalid infographic syntax: expected \"infographic <template>\""
			}
			d.template = f[1]
			continue
		}
		dash := strings.HasPrefix(text, "- ") || text == "-"
		if dash {
			text = strings.TrimSpace(strings.TrimPrefix(text, "-"))
		}
		at := indent
		if dash {
			for len(stack) > 0 && stack[len(stack)-1].indent >= at {
				stack = stack[:len(stack)-1]
			}
			it := &igItem{}
			if len(stack) > 0 {
				top := stack[len(stack)-1].it
				top.children = append(top.children, it)
			} else {
				d.items = append(d.items, it)
			}
			stack = append(stack, open{at, it})
		} else {
			for len(stack) > 0 && stack[len(stack)-1].indent >= at {
				stack = stack[:len(stack)-1]
			}
		}
		if text == "" {
			continue
		}
		key, val, _ := strings.Cut(text, " ")
		val = strings.TrimSpace(val)
		if len(stack) > 0 && (dash || at > stack[len(stack)-1].indent) {
			it := stack[len(stack)-1].it
			switch key {
			case "label":
				it.label = val
			case "desc":
				it.desc = val
			case "value":
				it.value = val
			case "icon":
				it.icon = val
			}
			continue
		}
		switch key {
		case "title":
			if indent > 0 {
				d.title = val
			}
		case "desc":
			if indent > 0 {
				d.desc = val
			}
		}
	}
	if d.template == "" {
		return nil, "Invalid infographic syntax: expected \"infographic <template>\""
	}
	return d, ""
}

// igPalette is @antv/infographic's default palette.
var igPalette = []ui.Color{
	ui.Hex("#6f8bb1"), ui.Hex("#83b7b6"), ui.Hex("#c39a85"), ui.Hex("#b59bc4"),
	ui.Hex("#7f7fad"), ui.Hex("#91af87"), ui.Hex("#a79470"), ui.Hex("#cb9fb6"),
}

func igColor(i int) ui.Color { return igPalette[i%len(igPalette)] }

func igValue(s string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(s), "%"), 64)
	if err != nil || math.IsNaN(v) || v < 0 {
		return 0
	}
	return v
}

// msgInfographicBlock is InfographicBlock.
func (a *App) msgInfographicBlock(dark bool) func(c *ui.Context, b *markdown.CodeBlockView) {
	return func(c *ui.Context, b *markdown.CodeBlockView) {
		p := paletteLight
		if dark {
			p = paletteDark
		}
		code := b.Code()
		st := mdBlockState("infographic", code)
		doc, perr := igParse(code)
		bg := p.Popover
		if dark {
			bg = p.Background
		}
		ui.Column(c).AlignSelf(ui.Stretch).Margin(13, 0).Background(bg).Border(1, p.Border).Radius(radiusXl).Clip().Children(func() {
			ui.Row(c).Background(p.Muted.Alpha(0.8)).Padding(3.25, 9.75).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "infographic").Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(0, 0, 0, 3.25).Unselectable()
				ui.Row(c).Gap(3.25).AlignItems(ui.Center).Children(func() {
					a.azIgHeaderBtns(c, p, st, code, doc, dark) // az_infographic.go
				})
			})
			azIgBody(c, p, st, doc, perr, b.Open) // az_infographic.go
		})
	}
}

// igDraw lays out doc by its template's family.
func igDraw(c *ui.Context, p *theme.Palette, d *igDoc) {
	t := d.template
	ui.Column(c).Gap(13).AlignItems(ui.Center).Padding(6.5).Children(func() {
		if d.title != "" {
			ui.Text(c, d.title).FontSize(16.25).FontWeight(700).TextColor(p.Foreground)
		}
		if d.desc != "" {
			ui.Text(c, d.desc).FontSize(textSm).TextColor(p.MutedForeground)
		}
		switch {
		case strings.HasPrefix(t, "chart-pie"):
			igPie(c, p, d.items)
		case strings.HasPrefix(t, "chart-"):
			igBars(c, p, d.items, strings.HasPrefix(t, "chart-column"))
		case strings.HasPrefix(t, "hierarchy-"):
			ui.Column(c).AlignSelf(ui.Stretch).Gap(6.5).Children(func() {
				for i, it := range d.items {
					igTree(c, p, it, 0, i)
				}
			})
		case strings.HasPrefix(t, "sequence-timeline"):
			igTimeline(c, p, d.items)
		case strings.HasPrefix(t, "list-grid"), strings.HasPrefix(t, "compare-"), strings.HasPrefix(t, "quadrant-"), strings.HasPrefix(t, "list-column"):
			cols := 4
			if strings.HasPrefix(t, "compare-") || strings.HasPrefix(t, "quadrant-") {
				cols = 2
			}
			if strings.HasPrefix(t, "list-column") {
				cols = 1
			}
			igGrid(c, p, d.items, cols)
		default: // list-row, sequence-steps, -snake, -ascending, and the rest
			igSteps(c, p, d.items, strings.Contains(t, "arrow") || strings.HasPrefix(t, "sequence-"))
		}
	})
}

func igCard(c *ui.Context, p *theme.Palette, it *igItem, i int, w float32) {
	col := igColor(i)
	ui.Column(c).Width(w).Padding(9.75).Gap(4.875).Radius(radiusMd).Background(col.Alpha(0.1)).Border(1, col.Alpha(0.35)).Children(func() {
		ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Size(19.5, 19.5).Shrink(0).Radius(9.75).Background(col).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				if !azIgIcon(c, it) { // az_infographic.go
					ui.Text(c, strconv.Itoa(i+1)).FontSize(textXs).FontWeight(700).TextColor(ui.Hex("#ffffff"))
				}
			})
			ui.Text(c, it.label).FontSize(textBody).FontWeight(600).TextColor(p.Foreground).Grow(1).Shrink(1)
		})
		if it.value != "" {
			ui.Text(c, it.value).FontSize(16.25).FontWeight(700).TextColor(col)
		}
		if it.desc != "" {
			ui.Text(c, it.desc).FontSize(textSm).TextColor(p.MutedForeground)
		}
	})
}

func igSteps(c *ui.Context, p *theme.Palette, items []*igItem, arrows bool) {
	ui.Row(c).Wrap().Gap(6.5).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		for i, it := range items {
			if i > 0 && arrows {
				ui.Box(c).Size(16, 16).Draw(func(pt *ui.Painter, r ui.Rect) {
					y := r.Y + r.H/2
					pt.Line(r.X+2, y, r.X+r.W-3, y, 1.5, p.MutedForeground)
					var pa ui.Path
					pa.MoveTo(r.X+r.W-7, y-4).LineTo(r.X+r.W-2, y).LineTo(r.X+r.W-7, y+4)
					pt.StrokePath(&pa, 1.5, p.MutedForeground)
				})
			}
			igCard(c, p, it, i, 130)
		}
	})
}

func igGrid(c *ui.Context, p *theme.Palette, items []*igItem, cols int) {
	w := float32(150)
	if cols <= 2 {
		w = 220
	}
	if cols == 1 {
		w = 360
	}
	ui.Column(c).Gap(9.75).Children(func() {
		for r := 0; r < len(items); r += cols {
			ui.Row(c).Gap(9.75).Children(func() {
				for i := r; i < min(r+cols, len(items)); i++ {
					igCard(c, p, items[i], i, w)
				}
			})
		}
	})
}

func igTimeline(c *ui.Context, p *theme.Palette, items []*igItem) {
	ui.Column(c).Children(func() {
		for i, it := range items {
			col := igColor(i)
			last := i == len(items)-1
			ui.Row(c).Gap(13).Children(func() {
				ui.Box(c).Width(16).AlignSelf(ui.Stretch).Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
					cx := r.X + r.W/2
					if !last {
						pt.Line(cx, r.Y+12, cx, r.Y+r.H, 2, p.Border)
					}
					pt.Fill(ui.Rect{X: cx - 6, Y: r.Y + 3, W: 12, H: 12}, col, 6)
					pt.Fill(ui.Rect{X: cx - 3, Y: r.Y + 6, W: 6, H: 6}, ui.Hex("#ffffff"), 3)
				})
				ui.Column(c).Padding(0, 0, 16, 0).Gap(3.25).Width(320).Children(func() {
					ui.Text(c, it.label).FontSize(textBody).FontWeight(700).TextColor(col)
					if it.desc != "" {
						ui.Text(c, it.desc).FontSize(textSm).TextColor(p.Foreground)
					}
				})
			})
		}
	})
}

func igTree(c *ui.Context, p *theme.Palette, it *igItem, depth, i int) {
	col := igColor(depth)
	ui.Column(c).Gap(4.875).Padding(0, 0, 0, float32(depth)*19.5).Children(func() {
		ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
			if depth > 0 {
				ui.Box(c).Size(13, 13).Draw(func(pt *ui.Painter, r ui.Rect) {
					var pa ui.Path
					pa.MoveTo(r.X+2, r.Y-4).QuadTo(r.X+2, r.Y+r.H/2, r.X+r.W, r.Y+r.H/2)
					pt.StrokePath(&pa, 1.25, p.Border)
				})
			}
			ui.Row(c).Padding(4.875, 9.75).Radius(radiusMd).Background(col.Alpha(0.12)).Border(1, col.Alpha(0.5)).Gap(6.5).Children(func() {
				ui.Text(c, it.label).FontSize(textBody).FontWeight(600).TextColor(p.Foreground)
				if it.desc != "" {
					ui.Text(c, it.desc).FontSize(textSm).TextColor(p.MutedForeground)
				}
			})
		})
	})
	for j, ch := range it.children {
		igTree(c, p, ch, depth+1, j)
	}
}

func igPie(c *ui.Context, p *theme.Palette, items []*igItem) {
	var total float64
	for _, it := range items {
		total += igValue(it.value)
	}
	ui.Row(c).Gap(26).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(170, 170).Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
			if total <= 0 {
				return
			}
			cx, cy, rad := r.X+r.W/2, r.Y+r.H/2, r.W/2-2
			a0 := -math.Pi / 2
			for i, it := range items {
				sweep := igValue(it.value) / total * 2 * math.Pi
				if sweep <= 0 {
					continue
				}
				var pa ui.Path
				pa.MoveTo(cx, cy)
				n := max(2, int(sweep/(math.Pi/48)))
				for k := 0; k <= n; k++ {
					a := a0 + sweep*float64(k)/float64(n)
					pa.LineTo(cx+rad*float32(math.Cos(a)), cy+rad*float32(math.Sin(a)))
				}
				pa.Close()
				pt.FillPath(&pa, igColor(i))
				pt.StrokePath(&pa, 1.5, p.Background)
				a0 += sweep
			}
		})
		ui.Column(c).Gap(6.5).Children(func() {
			for i, it := range items {
				ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(9.75, 9.75).Radius(2).Background(igColor(i))
					ui.Text(c, it.label).FontSize(textSm).TextColor(p.Foreground)
					pct := ""
					if total > 0 {
						pct = strconv.FormatFloat(igValue(it.value)/total*100, 'f', 0, 64) + "%"
					}
					ui.Text(c, pct).FontSize(textSm).TextColor(p.MutedForeground)
				})
			}
		})
	})
}

func igBars(c *ui.Context, p *theme.Palette, items []*igItem, column bool) {
	var top float64
	for _, it := range items {
		top = max(top, igValue(it.value))
	}
	if top <= 0 {
		top = 1
	}
	if column {
		ui.Row(c).Gap(13).AlignItems(ui.End).Children(func() {
			for i, it := range items {
				h := float32(igValue(it.value) / top * 140)
				ui.Column(c).Gap(4.875).AlignItems(ui.Center).Width(56).Children(func() {
					ui.Text(c, it.value).FontSize(textXs).TextColor(p.MutedForeground)
					ui.Box(c).Size(32, max(h, 2)).Radius(3).Background(igColor(i))
					ui.Text(c, it.label).FontSize(textXs).TextColor(p.Foreground)
				})
			}
		})
		return
	}
	ui.Column(c).Gap(6.5).Children(func() {
		for i, it := range items {
			w := float32(igValue(it.value) / top * 260)
			ui.Row(c).Gap(9.75).AlignItems(ui.Center).Children(func() {
				ui.Text(c, it.label).FontSize(textSm).TextColor(p.Foreground).Width(90).TextAlign(ui.End)
				ui.Box(c).Size(max(w, 2), 16).Radius(3).Background(igColor(i))
				ui.Text(c, it.value).FontSize(textXs).TextColor(p.MutedForeground)
			})
		}
	})
}

// ---- Strudel ----

// msgLiveCodingOpen opens the Live Coding window with code, and plays it
// when play: the Live Coding window's area sets it (gwlOpenLiveCoding,
// and its engine's evaluate-and-play). Unset, the palette's
// open-live-coding opens the window as it is.
var msgLiveCodingOpen func(a *App, code string, play bool)

func (a *App) msgOpenLiveCoding(code string, play bool) {
	if msgLiveCodingOpen != nil {
		msgLiveCodingOpen(a, code, play)
		return
	}
	if fn := palHooks["open-live-coding"]; fn != nil {
		fn(a)
	}
}

// msgStrudelBlock is StrudelBlock: the music card of a strudel or tidal
// block. Its audio plays in the Live Coding window, which has the engine.
func (a *App) msgStrudelBlock(dark bool) func(c *ui.Context, b *markdown.CodeBlockView) {
	return func(c *ui.Context, b *markdown.CodeBlockView) {
		p := paletteLight
		if dark {
			p = paletteDark
		}
		code := strings.TrimRight(b.Code(), "\n")
		if a.polStrudelBlock(c, b, code, dark) { // inline playback (pol_strudel.go)
			return
		}
		st := mdBlockState("strudel", code)
		muted50 := p.MutedForeground.Alpha(0.5)
		ui.Column(c).AlignSelf(ui.Stretch).Margin(13, 0).Background(p.Card).Border(1, p.Border).Radius(6.5).Clip().Children(func() {
			// header: px-3 py-2 border-b bg-muted/30
			ui.Row(c).Padding(6.5, 9.75).Background(p.Muted.Alpha(0.3)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).
				Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(muted50)
					ui.Text(c, i18n.T("liveCoding.musicSnippet", "Music Snippet")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground).Unselectable()
				})
				ui.Row(c).Gap(3.25).AlignItems(ui.Center).Children(func() {
					icon := luCopy
					label := i18n.T("common.copy", "Copy")
					if mdCopied(c, st) {
						icon, label = luCheck, i18n.T("codeBlock.copied", "Copied")
					}
					if (ghostIcon{w: 19.5, radius: radiusMd, icon: 9.75, fg: p.MutedForeground}).build(c, p, icon, label).Clicked() {
						mdCopy(c, st, code)
					}
					if (ghostIcon{w: 19.5, radius: radiusMd, icon: 9.75, fg: p.MutedForeground}).build(c, p, mdIcExternalLink, i18n.T("liveCoding.openInEditor", "Open in editor")).Clicked() {
						a.msgOpenLiveCoding(code, false)
					}
				})
			})
			// the code: max-h-64 p-3 bg-background/50 text-sm, wrapped
			ui.Column(c).Background(p.Background.Alpha(0.5)).MaxHeight(208).Clip().Padding(9.75-3.25, 9.75, 9.75, 9.75).Children(func() {
				b.Body(c)
			})
			// footer: border-t bg-muted/30 px-3 py-2 gap-3
			ui.Row(c).Padding(6.5, 9.75).Gap(9.75).Background(p.Muted.Alpha(0.3)).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).AlignItems(ui.Center).Children(func() {
				label := i18n.T("liveCoding.play", "Play")
				btn := ui.ButtonBase(c).Size(26, 26).Shrink(0).Radius(13).Border(1, p.Input).Background(p.Background).
					Label(label).Tooltip(label).Disabled(b.Open).Justify(ui.Center).AlignItems(ui.Center)
				if btn.Hovered() {
					btn.Background(p.Muted)
				}
				if b.Open {
					btn.Opacity(0.5)
				}
				btn.Children(func() { ui.Icon(c, mdIcPlay).Size(13, 13).TextColor(p.Foreground) })
				if btn.Clicked() && !b.Open {
					a.msgOpenLiveCoding(code, true)
				}
				// The spectrum: flat until the engine plays.
				ui.Box(c).Grow(1).Height(26).Radius(radiusMd).Background(p.Background.Alpha(0.3)).Draw(func(pt *ui.Painter, r ui.Rect) {
					n := int(r.W / 4)
					for i := 0; i < n; i++ {
						pt.Fill(ui.Rect{X: r.X + float32(i)*4 + 1, Y: r.Y + r.H - 3, W: 2, H: 2}, muted50.Alpha(0.4), 1)
					}
				})
			})
		})
	}
}
