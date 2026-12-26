package app

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Tailwind colors the TSX names directly.
var (
	spEmerald600 = ui.Hex("#668e79")
	spRed600     = ui.Hex("#a46f67")
	spRed500     = ui.Hex("#b37c77")
	spAmber600   = ui.Hex("#b28a71")
	spAmber500   = ui.Hex("#cba887")
	spAmber400   = ui.Hex("#d3bb93")
	spGreen500   = ui.Hex("#88b08d")
	spGray600    = ui.Hex("#4a5565")
	spEmerald400 = ui.Hex("#8dbba3")
	spRose400    = ui.Hex("#c28e93")
)

// provInput is Input: h-9 (29.25 at the density), the settings shell's
// 12px corners, border-input, px-3 py-1, text-sm, shadow-xs, placeholder
// muted-foreground/60 and the focus-visible ring.
func provInput(c *ui.Context, p *theme.Palette, v *string, placeholder string) ui.Element {
	in := ui.TextInputBase(c, v).Placeholder(placeholder).PlaceholderColor(p.MutedForeground.Alpha(0.6)).
		TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).Height(swControlH).Padding(sgTextY, sgListItemPad).
		Radius(radiusMd)
	bg := ui.Transparent
	if p.Dark {
		bg = p.Input.Alpha(0.3)
	}
	in.Background(bg).Border(1, p.Input)
	if in.Focused() {
		in.Border(1, p.Ring)
	}
	mpRing(in, p, in.Focused()) // mp_settings.go: the border snaps, the ring fades
	return in
}

// provTextarea is Textarea: min-h-16, px-3 py-2, the same border and ring.
func provTextarea(c *ui.Context, p *theme.Palette, v *string, placeholder string, minLines, maxLines int, mono bool) ui.Element {
	if !x2TaInner { // x2_textarea.go: the resizer; field-sizing-content over min-h-[80px]
		return x2TaGrip(c, p, 65, func() ui.Element { return provTextarea(c, p, v, placeholder, 1, 1000, mono).MinHeight(65) })
	}
	in := ui.TextAreaBase(c, v).Lines(minLines, maxLines).Placeholder(placeholder).PlaceholderColor(p.MutedForeground.Alpha(0.6)).
		TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).Padding(sgIconX, sgListItemPad).Radius(radiusMd)
	if mono {
		// font-mono text-xs, though Textarea's own md:text-sm wins.
		in.Font(theme.FontMono)
	}
	bg := ui.Transparent
	if p.Dark {
		bg = p.Input.Alpha(0.3)
	}
	in.Background(bg).Border(1, p.Input)
	if in.Focused() {
		in.Border(1, p.Ring)
	}
	mpRing(in, p, in.Focused()) // mp_settings.go: the border snaps, the ring fades
	return in
}

// provDraft is DebouncedInput's local value: it follows the stored value
// while the field is not focused, writes 500ms after the last keystroke
// and at once on blur.
type provDraft struct {
	val, ext string
	focused  bool
	seq      int
}

func (st *provState) draft(key, value string) *provDraft {
	d := st.drafts[key]
	if d == nil {
		d = &provDraft{val: value, ext: value}
		st.drafts[key] = d
	}
	if !d.focused && d.ext != value {
		d.val = value
	}
	d.ext = value
	return d
}

// provDebounced is DebouncedInput (debounceMs 500).
func (a *App) provDebounced(c *ui.Context, p *theme.Palette, st *provState, key, value, placeholder string, secret bool, commit func(string)) ui.Element {
	d := st.draft(key, value)
	in := provInput(c.Key(key), p, &d.val, placeholder)
	if secret {
		in.Password()
	}
	if in.Changed() {
		d.seq++
		seq, v := d.seq, d.val
		go func() {
			time.Sleep(500 * time.Millisecond)
			a.update(func() {
				if d.seq == seq && v != d.ext {
					commit(v)
				}
			})
		}()
	}
	f := in.Focused()
	if d.focused && !f {
		d.seq++
		if d.val != d.ext {
			commit(d.val)
		}
	}
	d.focused = f
	return in
}

// provDebouncedArea is the debounced Textarea (custom headers).
func (a *App) provDebouncedArea(c *ui.Context, p *theme.Palette, st *provState, key, value, placeholder string, commit func(string)) ui.Element {
	d := st.draft(key, value)
	in := provTextarea(c.Key(key), p, &d.val, placeholder, 5, 12, true)
	if in.Changed() {
		d.seq++
		seq, v := d.seq, d.val
		go func() {
			time.Sleep(500 * time.Millisecond)
			a.update(func() {
				if d.seq == seq && v != d.ext {
					commit(v)
				}
			})
		}()
	}
	f := in.Focused()
	if d.focused && !f {
		d.seq++
		if d.val != d.ext {
			commit(d.val)
		}
	}
	d.focused = f
	return in
}

// provLabel is label.block.text-sm.font-medium.mb-2.
func provLabel(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return sLabel(c, p, s).Margin(0, 0, provFieldGap, 0)
}

// provFieldGap is the space under a label stacked over an input, a
// textarea or a select trigger: index.css gives such a label
// margin-block-end 0.75rem, over its mb-2.
const provFieldGap = sgFieldY

// provPickLabel is a label over any other control (the icon picker, a
// list): its own mb-2.
func provPickLabel(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return sLabel(c, p, s).Margin(0, 0, sgIconX, 0)
}

// provFitSelect is a w-fit SelectTrigger: sSelect at its content width.
func (a *App) provFitSelect(c *ui.Context, p *theme.Palette, id, value string, opts []selOpt) (string, bool) {
	var v string
	var ok bool
	ui.Row(c.Key("fit-" + id)).Children(func() { v, ok = a.sw.sSelect(c, p, id, value, opts) })
	return v, ok
}

// provHintText is p.text-xs.text-muted-foreground.mt-1.
func provHintText(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(sgTextY, 0, 0, 0)
}

// provNote is an amber text-xs warning (text-amber-600).
func provNote(c *ui.Context, p *theme.Palette, s string) ui.Element {
	col := spAmber600
	if p.Dark {
		col = spAmber400
	}
	return ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(col).Margin(sgTextY, 0, 0, 0)
}

// provCodeCopiedAt is when each command was last copied, for the check mark.
var provCodeCopiedAt = map[string]time.Time{}

// provCode is CopyableCode: an inline command (bg-muted px-1 rounded
// font-mono) that copies itself on click, its copy mark turning into a
// check for a moment. A bare one left the user selecting it by hand.
func provCode(c *ui.Context, p *theme.Palette, s string) ui.Element {
	kc := c.Key("code:" + s)
	b := ui.ButtonBase(kc).Padding(0, sgTextY).Gap(sgTight).Radius(radiusXs).AlignItems(ui.Center).Cursor(ui.CursorPointer).
		Label(i18n.T("common.copy", "Copy"))
	if b.Clicked() {
		c.WriteClipboard(s)
		provCodeCopiedAt[s] = c.Now()
	}
	copied := false
	if t, ok := provCodeCopiedAt[s]; ok {
		if left := 1500*time.Millisecond - c.Now().Sub(t); left > 0 {
			copied = true
			c.After(left)
		}
	}
	hov := b.Hovered()
	bg := p.Muted
	if hov {
		bg = p.Muted.Alpha(0.7)
	}
	b.Background(fadeColor(b, "bg", bg, hoverDuration))
	icon, fg, op := artFICopy, p.Foreground, float32(0.4)
	if copied {
		icon, fg, op = artFICheck, spEmerald600, 1
	} else if hov {
		op = 1
	}
	b.Children(func() {
		ui.Text(kc, s).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground)
		ui.Icon(kc, icon).Size(9.75, 9.75).Shrink(0).TextColor(fg).Opacity(op)
	})
	return b
}

// provBadge is Badge (default or secondary): rounded-full border px-2.5
// py-0.5 text-xs font-semibold.
func provBadge(c *ui.Context, p *theme.Palette, s string, primary bool) ui.Element {
	bg, fg := p.Secondary, p.SecondaryFg
	if primary {
		bg, fg = p.Primary, p.PrimaryForeground
	}
	return ui.Box(c).Shrink(0).Padding(sgChipPadY, sgInlineX).Radius(999).Border(1, ui.Transparent).Background(bg).Children(func() {
		ui.Text(c, s).FontSize(textXs).FontWeight(600).LineHeight(lhXs).TextColor(fg).MaxLines(1)
	})
}

// provOutlineBadge is Badge variant="outline".
func provOutlineBadge(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Box(c).Shrink(0).Padding(sgChipPadY, sgInlineX).Radius(999).Border(1, p.Border).Children(func() {
		ui.Text(c, s).FontSize(textXs).FontWeight(600).LineHeight(lhXs).TextColor(p.Foreground).MaxLines(1)
	})
}

// provStatusBadge is the Active / Inactive badge beside a provider title.
func provStatusBadge(c *ui.Context, p *theme.Palette, on bool) ui.Element {
	if on {
		return provBadge(c, p, provT("settings.providersUi.active"), true)
	}
	return provBadge(c, p, provT("settings.providersUi.inactive"), false)
}

// provTitle is h3.text-lg.font-medium.
func provTitle(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(swTitleSize).FontWeight(500).LineHeight(swTitleLH / swTitleSize).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1)
}

// provIconBtn is a Button (secondary fill / ghost) holding one icon, w×h;
// with text it is Alma's one text button (mgBtn) with a leading icon.
func provIconBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, iconSize float32, label, text string, ghost, disabled bool, w, h float32) ui.Element {
	v := btnOutline
	if ghost {
		v = btnGhost
	}
	if text != "" {
		return mgBtn(c, p, btnOpt{V: v, Sm: h <= 26.5, Icon: icon, Label: text, Disabled: disabled})
	}
	b := ui.ButtonBase(c).Height(h).Justify(ui.Center).AlignItems(ui.Center).Gap(sgIconX).Label(label).Disabled(disabled)
	if w > 0 {
		b.Width(w)
	} else {
		b.Padding(0, sgListItemPad)
	}
	if label != "" {
		b.Tooltip(label)
	}
	fg := provBtnSurface(b, p, v, disabled)
	return b.Children(func() {
		if icon != nil {
			mcIconSwap(c, "prov-ic", icon, iconSize, fg, 0, 0, 0)
		}
	})
}

// provBtnSurface paints an icon button of a size of its own the way mgBtn
// paints variant v (corner, fill, hover, press), so it sits beside the
// text buttons as one family; it returns the glyph colour.
func provBtnSurface(b ui.Element, p *theme.Palette, v btnVariant, disabled bool) ui.Color {
	hov := b.Hovered() && !disabled
	bg, fg := btnColors(p, v, hov)
	b.Radius(radiusSm).Background(bg)
	fg = w3Button(b, v, hov, b.Pressed() && !disabled, fg)
	mgPress(b, .96, b.Pressed() && !disabled)
	b.Transition(colorFade(hoverDuration))
	return fg
}

// provSpinner is Loader2 / RefreshCw with animate-spin.
func provSpinner(c *ui.Context, host ui.Element, icon *ui.SVG, size float32, col ui.Color) ui.Element {
	return ui.Icon(c, icon).Size(size, size).Shrink(0).TextColor(col).SpinningOf(host, "spin", time.Second)
}

// ---- BaseURLVersionHint ----

var provVersionTail = lazyre.New(`/v\d+\w*/?$`)

// provVersionHint is BaseURLVersionHint: the amber "add /v1" tip under a
// base URL that has no version segment.
func provVersionHint(c *ui.Context, p *theme.Palette, raw string) {
	s := strings.TrimSpace(raw)
	if s == "" || provVersionTail.MatchString(s) {
		return
	}
	if !strings.HasPrefix(s, "http") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return
	}
	n := 0
	for _, seg := range strings.Split(strings.TrimRight(u.Path, "/"), "/") {
		if seg != "" {
			n++
		}
	}
	if n >= 2 {
		return
	}
	col := spAmber600
	if p.Dark {
		col = spAmber400
	}
	ui.Row(c).Gap(sgTextY).AlignItems(ui.Center).Margin(sgTight, 0, 0, 0).Children(func() {
		ui.Text(c, "💡").Shrink(0).FontSize(textXs).LineHeight(lhXs)
		ui.RichText(c).Grow(1).MinWidth(0).FontSize(textXs).LineHeight(lhXs).TextColor(col).Children(func() {
			ui.Text(c, provT("settings.providersUi.versionHintBefore")+" ")
			ui.Text(c, "/v1").Font(theme.FontMono).FontSize(10).Background(p.Muted)
			ui.Text(c, provT("settings.providersUi.versionHintAfter"))
		})
	})
}

// ---- capability badges ----

type provCapBadge struct {
	key, label, tooltip string
	icon                *ui.SVG
}

func provNum(v any) float64 {
	f, _ := v.(float64)
	return f
}

func provBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func provMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// provCapBadges is getModelCapabilityBadges.
func provCapBadges(caps map[string]any) []provCapBadge {
	if caps == nil {
		return nil
	}
	var out []provCapBadge
	if provBool(caps["vision"]) {
		out = append(out, provCapBadge{"vision", provT("settings.providersUi.capVision"), provT("settings.providersUi.capVisionTooltip"), siProvEye})
	}
	if provBool(caps["imageOutput"]) {
		out = append(out, provCapBadge{"image-gen", provT("settings.providersUi.capImage"), provT("settings.providersUi.capImageTooltip"), siProvImage})
	}
	if provBool(caps["functionCalling"]) {
		out = append(out, provCapBadge{"tools", provT("settings.providersUi.capTools"), provT("settings.providersUi.capToolsTooltip"), siProvWrench})
	} else if provBool(caps["functionCallingViaXml"]) {
		out = append(out, provCapBadge{"tools-xml", provT("settings.providersUi.capTools"), provT("settings.providersUi.capToolsXmlTooltip"), siProvCode2})
	}
	if provBool(caps["reasoning"]) {
		out = append(out, provCapBadge{"reasoning", provT("settings.providersUi.capReasoning"), provT("settings.providersUi.capReasoningTooltip"), siProvBrain})
	}
	if provBool(caps["embedding"]) {
		out = append(out, provCapBadge{"embedding", provT("settings.providersUi.capEmbedding"), provT("settings.providersUi.capEmbeddingTooltip"), siProvDatabase})
	}
	if cw := provNum(caps["contextWindow"]); cw > 0 {
		l := fmt.Sprintf("%dK", int(cw/1000+0.5))
		if cw >= 1000000 {
			l = fmt.Sprintf("%dM", int(cw/1000000+0.5))
		}
		out = append(out, provCapBadge{"context", l, provT("settings.providersUi.contextWindowTooltip", "tokens", provGroup(int64(cw))), siProvMessageSquare})
	}
	return out
}

// provGroup is toLocaleString for an integer (en: 1,234,567).
func provGroup(n int64) string {
	s := fmt.Sprint(n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// ---- quotas ----

type provQuotaSum struct {
	family, model, reset string
	pct                  float64
}

// provSummarizeQuota is summarizeQuotaByFamily, in first-seen order.
func provSummarizeQuota(ms []api.ProvQuotaModel) []provQuotaSum {
	var out []provQuotaSum
	idx := map[string]int{}
	for _, m := range ms {
		n := strings.ToLower(m.Name)
		fam := "Other"
		switch {
		case strings.Contains(n, "claude"):
			fam = "Claude"
		case strings.Contains(n, "gemini"):
			fam = "Gemini"
		case strings.Contains(n, "imagen"):
			fam = "Imagen"
		case strings.Contains(n, "codex"), strings.Contains(n, "gpt"), strings.Contains(n, "chatgpt"):
			fam = "ChatGPT"
		}
		s := provQuotaSum{fam, strings.TrimPrefix(m.Name, "models/"), m.ResetTime, m.Percentage}
		if i, ok := idx[fam]; !ok {
			idx[fam] = len(out)
			out = append(out, s)
		} else if m.Percentage < out[i].pct {
			out[i] = s
		}
	}
	return out
}

// provQuotaTime is formatQuotaTimeRemaining.
func provQuotaTime(s string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return "NaNh NaNm"
	}
	d := time.Until(t)
	if d <= 0 {
		return provT("settings.providersUi.quotaResetNow")
	}
	hrs := int(d.Hours())
	mins := int(d.Minutes()) % 60
	if hrs >= 24 {
		return fmt.Sprintf("%dd %dh", hrs/24, hrs%24)
	}
	return fmt.Sprintf("%dh %dm", hrs, mins)
}

func provQuotaColor(pct float64) ui.Color {
	switch {
	case pct >= 50:
		return spEmerald400.Alpha(0.7)
	case pct >= 20:
		return spAmber400.Alpha(0.7)
	}
	return spRose400.Alpha(0.7)
}

// ---- searchable pick list (Command in a Popover) ----

type provPickItem struct {
	value, label, sub string
	checked, check    bool
}

// provPickList is a Popover holding cmdk's Command: a search input (h-10,
// border-b), then a max-h-[300px] list of items filtered by their label
// and value; arrows move the highlight, Enter picks. It returns the
// picked value.
func (a *App) provPickList(c *ui.Context, p *theme.Palette, pop *provPop, trig ui.Element, width float32, alignEnd bool, placeholder, empty string, items []provPickItem) (string, bool) {
	open := pop.open
	shown := pop.pres.shown(open)
	if !shown {
		return "", false
	}
	q := strings.ToLower(strings.TrimSpace(pop.search))
	var vis []provPickItem
	for _, it := range items {
		if q == "" || strings.Contains(strings.ToLower(it.label+" "+it.value+" "+it.sub), q) {
			vis = append(vis, it)
		}
	}
	if pop.hi >= len(vis) {
		pop.hi = max(len(vis)-1, 0)
	}
	picked, ok := "", false
	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		panel.Margin(sgMenuGap, 0, 0, 0)
		if alignEnd {
			tb := trig.Bounds()
			panel.Margin(sgMenuGap, 0, 0, tb.W-width)
		}
		popShadow(panel.Width(width).Radius(radiusMd).Clip().Background(p.Popover).Border(1, p.Border), p)
		ox := float32(0)
		if alignEnd {
			ox = 1
		}
		pop.pres.radix(panel, open, 0, -slide, ox, 0)
		panel.Children(func() {
			ui.Row(c).Padding(0, sgListItemPad).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Icon(c, siProvSearch).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(0.5)
				in := ui.TextInputBase(c.Key("pick-search"), &pop.search).PlainSelection().Placeholder(placeholder).PlaceholderColor(p.MutedForeground).
					TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).Grow(1).Height(32.5).Padding(0, sgIconX).
					Background(ui.Transparent).BorderWidth(0)
				if pop.pres.entering {
					in.Focus()
				}
				in.OnTextKey(func(k ui.TextKey) bool {
					if k.Mods != 0 {
						return false
					}
					switch k.Key {
					case ui.KeyDown:
						pop.hi = min(pop.hi+1, len(vis)-1)
					case ui.KeyUp:
						pop.hi = max(pop.hi-1, 0)
					case ui.KeyEnter:
						if pop.hi < len(vis) {
							picked, ok = vis[pop.hi].value, true
							pop.open = false
						}
					case ui.KeyEscape:
						pop.open = false
					default:
						return false
					}
					return true
				})
			})
			ui.Scroll(c.Key("pick-list")).MaxHeight(300).Padding(sgTextY).Children(func() {
				if len(vis) == 0 {
					ui.Text(c, empty).Padding(sgEmptyPadY, 0).TextAlign(ui.Center).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
					return
				}
				for i, it := range vis {
					row := ui.ButtonBase(c.Key(fmt.Sprint("i", i, it.value))).Padding(sgMenuItemPadY, sgMenuItemPadX).Gap(sgIconX).Radius(radiusSm).AlignItems(ui.Center).Label(it.label)
					if row.Hovered() && pop.hi != i {
						pop.hi = i
					}
					if i == pop.hi {
						row.Background(hoverFill(p))
					}
					row.Children(func() {
						if it.check {
							op := float32(0)
							if it.checked {
								op = 1
							}
							ui.Icon(c, siProvCheck).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(op)
						}
						ui.Text(c, it.label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1)
						if it.sub != "" {
							ui.Text(c, it.sub).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1)
						}
					})
					if row.Clicked() && open {
						picked, ok = it.value, true
						pop.open = false
					}
				}
			})
		})
	})
	if open && !shown {
		pop.open = false
	}
	if !pop.open {
		pop.search, pop.hi = "", 0
	}
	return picked, ok
}

// provModelCombobox is ModelCombobox: an outline h-8 combobox over the
// linked provider's models.
func (a *App) provModelCombobox(c *ui.Context, p *theme.Palette, st *provState, id string, models []provModel, value, placeholder string) (string, bool) {
	pop := st.pop(id)
	trig := ui.ButtonBase(c.Key(id)).Height(26).Padding(0, sgListItemPad).Radius(swCardRadius).AlignItems(ui.Center).Justify(ui.SpaceBetween).Label(placeholder)
	outlineSurface(trig, p)
	trig.Children(func() {
		if value != "" {
			ui.Text(c, value).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1)
		} else {
			ui.Text(c, placeholder).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1)
		}
		ui.Icon(c, siProvChevronsUpDown).Size(13, 13).Shrink(0).Margin(0, 0, 0, sgIconX).TextColor(p.Foreground).Opacity(0.5)
	})
	if trig.Clicked() {
		pop.open = !pop.open
	}
	var items []provPickItem
	for _, m := range models {
		mid := provMID(m)
		items = append(items, provPickItem{value: mid, label: provDisplayName(m), check: true, checked: mid == value})
	}
	return a.provPickList(c, p, pop, trig, 243.75, false, provT("settings.providersUi.searchModelsPlaceholder"), provT("settings.providersUi.noModelFound"), items)
}

// ---- TestConnectionButton ----

// provTestButton is TestConnectionButton: a 3.5rem × 2.25rem outline
// button (Zap, spinner, or the last result's icon) that tests the default
// model, or, when the provider lists models, opens a w-72 picker of them.
func (a *App) provTestButton(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, disabled bool) {
	var all []provModel
	for _, m := range st.avail[prov.ID] {
		if strings.TrimSpace(provMID(m)) != "" {
			all = append(all, m)
		}
	}
	label := provT("providers.testConnection")
	b := ui.ButtonBase(c.Key("prov-test-"+prov.ID)).Size(45.5, 29.25).Justify(ui.Center).AlignItems(ui.Center).
		Gap(sgTextY).Label(label).Tooltip(label).Disabled(disabled)
	fg := provBtnSurface(b, p, btnOutline, disabled)
	res := st.testRes[prov.ID]
	b.Children(func() {
		switch {
		case st.testing[prov.ID]:
			provSpinner(c, b, siProvLoader2, 13, fg)
		case res != nil && res.success:
			ui.Icon(c, siProvCheckCircle2).Size(13, 13).TextColor(spEmerald600.Alpha(0.7))
		case res != nil:
			ui.Icon(c, siProvXCircle).Size(13, 13).TextColor(spRed500)
		default:
			ui.Icon(c, siProvZap).Size(13, 13).TextColor(fg)
		}
		if len(all) > 0 {
			ui.Icon(c, siProvChevronDown).Size(9.75, 9.75).TextColor(fg).Opacity(0.5)
		}
	})
	if len(all) == 0 {
		if b.Clicked() {
			a.provTest(st, prov.ID, "")
		}
		return
	}
	pop := st.pop("test-" + prov.ID)
	if b.Clicked() {
		pop.open = !pop.open
	}
	var items []provPickItem
	for _, m := range all {
		mid, dn := provMID(m), provDisplayName(m)
		it := provPickItem{value: mid, label: dn}
		if dn != mid {
			it.sub = mid
		}
		items = append(items, it)
	}
	if v, ok := a.provPickList(c, p, pop, b, 234, true, provT("providers.selectModelToTest"), provT("providers.noModelsFound"), items); ok {
		a.provTest(st, prov.ID, v)
	}
}

// provTest is handleTestProvider.
func (a *App) provTest(st *provState, id, modelID string) {
	prov := st.byID(id)
	if prov == nil || a.client == nil {
		return
	}
	if len(prov.Models) == 0 && modelID == "" {
		a.showToast(provT("providers.noModelsEnabled"))
		return
	}
	st.testing[id] = true
	st.testRes[id] = nil
	client := a.client
	go func() {
		r, err := client.ProvTest(a.ctx, id, modelID)
		a.update(func() {
			st.testing[id] = false
			switch {
			case err != nil:
				st.testRes[id] = &provTestRes{success: false, err: err.Error()}
			case r != nil:
				st.testRes[id] = &provTestRes{success: r.Success, err: r.Error, latency: r.LatencyMs, model: r.ModelID}
			default:
				st.testRes[id] = &provTestRes{success: false, err: provT("settings.providersUi.testFailed")}
			}
		})
	}()
}

// provTestLine is the header's result paragraph (mt-2 text-sm break-all).
func provTestLine(c *ui.Context, p *theme.Palette, st *provState, id string) {
	r := st.testRes[id]
	if r == nil {
		return
	}
	var s string
	col := spRed600
	if r.success {
		col = spEmerald600.Alpha(0.7)
		s = provT("providers.connectionSuccess")
		if r.latency > 0 {
			s += fmt.Sprintf(" (%dms)", r.latency)
		}
	} else {
		e := r.err
		if e == "" {
			e = provT("settings.providersUi.unknownError")
		}
		s = provT("providers.connectionFailed") + ": " + e
	}
	ui.Text(c, s).Margin(sgIconX, 0, 0, 0).FontSize(textSm).LineHeight(lhSm).TextColor(col).Wrap()
}

// ---- ProxyEndpointsSection ----

var provProxyTypes = map[string]bool{
	"openai": true, "openrouter": true, "aihubmix": true, "deepseek": true, "azure": true, "moonshot": true,
	"volcengine": true, "zai-coding-plan": true, "opencode-go": true, "custom": true, "cloudflare-ai-gateway": true,
	"plugin": true, "copilot": true,
}

type provChevKey struct{}

// provProxySection is ProxyEndpointsSection: a collapsible bordered card
// with this server's Responses and Anthropic proxy URLs.
func (a *App) provProxySection(c *ui.Context, p *theme.Palette, st *provState, id, name, ptype string, enabled []string, sdkType string) {
	if !provProxyTypes[ptype] {
		return
	}
	if ptype == "plugin" && sdkType != "" && sdkType != "openai" && sdkType != "openai-compatible" && sdkType != "google" {
		return
	}
	base := a.provServerBase(st)
	if base == "" {
		return
	}
	showResp := ptype != "plugin" || sdkType != "google"
	respURL := base + "/proxy/" + id + "/v1/responses"
	anthURL := base + "/anthropic-proxy/" + id + "/v1/messages"
	model := "<model-id>"
	if len(enabled) > 0 {
		model = enabled[0]
	}
	env := "export ANTHROPIC_BASE_URL=" + strings.Replace(anthURL, "/v1/messages", "", 1) +
		"\nexport ANTHROPIC_MODEL=" + model +
		"\nexport ANTHROPIC_SMALL_FAST_MODEL=" + model +
		"\nexport CLAUDE_CODE_SUBAGENT_MODEL=" + model
	open := st.proxyOpen[id]
	ui.Column(c.Key("proxy-"+id)).Radius(swCardRadius).Border(1, p.Border).Clip().Children(func() {
		hdr := ui.ButtonBase(c.Key("proxy-toggle")).Padding(sgListItemPad, sgStackY).AlignItems(ui.Center).Justify(ui.SpaceBetween).
			Label(i18n.T("settings.providers.proxyEndpoints.title", ""))
		bg := p.Muted.Alpha(0.3)
		if hdr.Hovered() {
			bg = p.Muted.Alpha(0.5)
		}
		hdr.Background(bg).Transition(colorFade(hoverDuration))
		hdr.Children(func() {
			ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, siProvServer).Size(13, 13).TextColor(p.MutedForeground)
				ui.Text(c, provT("settings.providers.proxyEndpoints.title")).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
				provBadge(c, p, provT("settings.providers.proxyEndpoints.advanced"), false)
			})
			chev := siProvChevronRight
			if open {
				chev = siProvChevronDown
			}
			ui.Icon(c, chev).Size(13, 13).TextColor(p.MutedForeground)
		})
		if hdr.Clicked() {
			st.proxyOpen[id] = !open
		}
		if !open {
			return
		}
		copyBtn := func(key, text string, size, box float32, ghost bool) {
			icon, col := siProvCopy, p.Foreground
			if st.copied == id+key {
				icon, col = siProvCheck, spGreen500
			}
			b := provIconBtn(c.Key("copy-"+key), p, nil, 0, provT("common.copy"), "", ghost, false, box, box)
			b.Children(func() { ui.Icon(c, icon).Size(size, size).TextColor(col) })
			if b.Clicked() {
				a.provCopy(c, st, id+key, text)
			}
		}
		endpoint := func(key, title, badge, tip, u, desc string) {
			ui.Column(c.Key("ep-" + key)).Gap(sgIconX).Children(func() {
				ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
					ui.Text(c, title).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
					provOutlineBadge(c, p, badge).Tooltip(tip)
				})
				ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Grow(1).MinWidth(0).Padding(sgIconX, sgListItemPad).Radius(radiusMd).Background(p.Muted).Children(func() {
						ui.Text(c, u).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Selectable()
					})
					copyBtn(key, u, 13, 26, false)
				})
				ui.Text(c, desc).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			})
		}
		ui.Column(c).Padding(sgStackY).Gap(sgStackY).Background(p.Background).Children(func() {
			ui.Text(c, provT("settings.providers.proxyEndpoints.description", "providerName", name)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			if showResp {
				endpoint("responses", provT("settings.providers.proxyEndpoints.responsesApi.title"), "OpenAI",
					provT("settings.providers.proxyEndpoints.responsesApi.tooltip"), respURL, provT("settings.providers.proxyEndpoints.responsesApi.description"))
			}
			ui.Column(c).Gap(sgIconX).Children(func() {
				endpoint("anthropic", provT("settings.providers.proxyEndpoints.anthropicApi.title"), "Anthropic",
					provT("settings.providers.proxyEndpoints.anthropicApi.tooltip"), anthURL, provT("settings.providers.proxyEndpoints.anthropicApi.description"))
				ui.Column(c).Margin(sgTextY, 0, 0, 0).Padding(sgListItemPad).Gap(sgIconX).Radius(radiusMd).Background(p.Primary.Alpha(0.05)).
					Border(1, p.Primary.Alpha(0.2)).Children(func() {
					ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
						ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, siProvTerminal).Size(13, 13).Shrink(0).TextColor(p.Primary)
							ui.Text(c, provT("settings.providers.proxyEndpoints.claudeCodeHint.title")).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Primary)
						})
						copyBtn("claudeCode", env, 9.75, 19.5, true)
					})
					ui.Text(c, provT("settings.providers.proxyEndpoints.claudeCodeHint.description")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					ui.Box(c).Padding(sgIconX).Radius(radiusXs).Background(p.Muted).Children(func() {
						ui.Text(c, env).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).Wrap().Selectable()
					})
				})
			})
		})
	})
}

// ---- ProviderIconPicker ----

// provIconPicker is ProviderIconPicker: an outline h-10 trigger showing
// the chosen brand icon over a popover grid (7 columns) of every brand
// icon, searchable, whose first cell is the default glyph. It returns the
// picked icon id ("" for the default) and whether one was picked.
func (a *App) provIconPicker(c *ui.Context, p *theme.Palette, st *provState, id, value string, plugin bool) (string, bool) {
	pop := st.pop("icon-" + id)
	defIcon := siProvBlocks
	if plugin {
		defIcon = siProvPlug
	}
	title := i18n.T("settings.providerIcon.defaultIcon", "Default icon")
	for _, m := range provBrandList {
		if m.id == value {
			title = m.title
		}
	}
	title = w7IconTitle(value, title) // w7_misc.go: an unknown id shows itself
	trig := ui.ButtonBase(c.Key("icon-trig-"+id)).Height(32.5).Padding(0, sgListItemPad).Radius(swCardRadius).AlignItems(ui.Center).Gap(sgIconX).Label(title)
	outlineSurface(trig, p)
	trig.Children(func() {
		if b := provBrand(value); value != "" && b != nil {
			ui.Icon(c, b).Size(16.25, 16.25).Shrink(0).TextColor(p.Foreground.Alpha(0.7))
		} else {
			ui.Icon(c, defIcon).Size(16.25, 16.25).Shrink(0).TextColor(p.Foreground.Alpha(0.4))
		}
		ui.Text(c, title).Grow(1).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
		ui.Icon(c, siProvChevronDown).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(0.5)
	})
	if trig.Clicked() {
		pop.open = !pop.open
	}
	open := pop.open
	shown := pop.pres.shown(open)
	if !shown {
		return "", false
	}
	q := strings.ToLower(strings.TrimSpace(pop.search))
	var list []provBrandMeta
	for _, m := range provBrandList {
		if q == "" || strings.Contains(strings.ToLower(m.title), q) || strings.Contains(strings.ToLower(m.id), q) {
			list = append(list, m)
		}
	}
	picked, ok := "", false
	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		w := max(trig.Bounds().W, 243.75)
		popShadow(panel.Margin(sgMenuGap, 0, 0, 0).Width(w).Radius(radiusMd).Clip().Background(p.Popover).Border(1, p.Border), p)
		pop.pres.radix(panel, open, 0, -slide, 0, 0)
		panel.Children(func() {
			ui.Row(c).Padding(0, sgListItemPad).Gap(sgIconX).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Icon(c, siProvSearch).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(0.5)
				in := ui.TextInputBase(c.Key("icon-search"), &pop.search).Placeholder(i18n.T("settings.providerIcon.searchIcons", "Search icons...")).
					PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).Grow(1).Height(32.5).
					Padding(0).Background(ui.Transparent).BorderWidth(0)
				if pop.pres.entering {
					in.Focus()
				}
				in.OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEscape {
						pop.open = false
						return true
					}
					return false
				})
			})
			ui.Scroll(c.Key("icon-grid")).MaxHeight(227.5).Padding(sgIconX).Children(func() {
				cell := (w - 13 - 2 - 6*3.25) / 7
				ui.Grid(c).Columns(7).Gap(sgTextY).Children(func() {
					tile := func(key, tip string, svg *ui.SVG, sel bool, col ui.Color) bool {
						b := ui.ButtonBase(c.Key(key)).Size(cell, cell).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(tip).Tooltip(tip)
						switch {
						case sel:
							b.Background(p.Primary.Alpha(0.1)).Border(1, p.Primary)
						case b.Hovered():
							b.Background(p.Muted).Border(1, ui.Transparent)
						default:
							b.Border(1, ui.Transparent)
						}
						b.Transition(colorFade(hoverDuration)).Children(func() {
							ui.Icon(c, svg).Size(16.25, 16.25).TextColor(col)
						})
						return b.Clicked()
					}
					// Reset to default: always the first cell, while searching too.
					if tile("icon-default", i18n.T("settings.providerIcon.defaultIcon", "Default icon"), defIcon, value == "", p.Foreground.Alpha(0.4)) { // w7
						picked, ok = "", true
						pop.open = false
					}
					for _, m := range list {
						svg := provBrand(m.id)
						if svg == nil {
							continue
						}
						if tile("icon-"+m.id, m.title, svg, value == m.id, p.Foreground.Alpha(0.8)) {
							picked, ok = m.id, true
							pop.open = false
						}
					}
				})
				if len(list) == 0 { // col-span-7 py-10, under the reset cell
					ui.Text(c, i18n.T("settings.providerIcon.noIconsFound", "No icons found")).Padding(sgEmptyPadY, 0).TextAlign(ui.Center).
						FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				}
			})
		})
	})
	if open && !shown {
		pop.open = false
	}
	if !pop.open {
		pop.search = ""
	}
	return picked, ok
}
