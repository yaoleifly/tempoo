package app

import (
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Minimalist geometric bot avatar system (12 shapes × 8 expressions + blink,
// 12 quiet low-saturation colors). Stored directly in the existing `avatar`
// string field as `f:<shape>:<expr>` (always <= 16 ASCII bytes so older
// servers never truncate it); any non-`f:` string renders as a custom emoji
// or glyph inside a restrained monochrome badge.

const (
	botAvatarDefaultColor = "#52647a"
	botAvatarBlinkCycleMs = 2600
	botAvatarBlinkDurMs   = 140
)

type botAvatarShapeDef struct {
	id       string
	fallback string
	eyeY     float64
	eyeScale float64
	pathD    string
}

type botAvatarExprDef struct {
	id       string
	fallback string
}

type botAvatarColorDef struct {
	id  string
	hex string
}

var botAvatarPalette = []botAvatarColorDef{
	{"ink", "#1f1f23"},
	{"stone", "#6b6b70"},
	{"cream", "#eceae4"},
	{"slate", "#52647a"},
	{"indigo", "#565e8a"},
	{"sage", "#527966"},
	{"teal", "#447478"},
	{"ochre", "#a8844c"},
	{"terra", "#a86452"},
	{"rose", "#9a6374"},
	{"plum", "#735f84"},
	{"umber", "#7c6352"},
}

var botAvatarShapes = []botAvatarShapeDef{
	{"orb", "Orb", 16.0, 1.0,
		"M16 3.6 C22.85 3.6 28.4 9.15 28.4 16 C28.4 22.85 22.85 28.4 16 28.4 C9.15 28.4 3.6 22.85 3.6 16 C3.6 9.15 9.15 3.6 16 3.6 Z"},
	{"squircle", "Squircle", 16.0, 1.0,
		"M16 3.8 C24.8 3.8 28.2 7.2 28.2 16 C28.2 24.8 24.8 28.2 16 28.2 C7.2 28.2 3.8 24.8 3.8 16 C3.8 7.2 7.2 3.8 16 3.8 Z"},
	{"pebble", "Pebble", 16.8, 1.0,
		"M16 5.6 C23.6 5.6 29.4 10.2 29.4 17.0 C29.4 23.4 24.8 27.2 16 27.2 C7.2 27.2 2.6 23.4 2.6 17.0 C2.6 10.2 8.4 5.6 16 5.6 Z"},
	{"pill", "Pill", 15.0, 0.94,
		"M16 3.0 C21.41 3.0 25.8 7.39 25.8 12.8 L25.8 19.2 C25.8 24.61 21.41 29.0 16 29.0 C10.59 29.0 6.2 24.61 6.2 19.2 L6.2 12.8 C6.2 7.39 10.59 3.0 16 3.0 Z"},
	{"bean", "Bean", 16.0, 0.96,
		"M12.4 6.6 L19.6 6.6 C24.8 6.6 29.0 10.8 29.0 16.0 C29.0 21.2 24.8 25.4 19.6 25.4 L12.4 25.4 C7.2 25.4 3.0 21.2 3.0 16.0 C3.0 10.8 7.2 6.6 12.4 6.6 Z"},
	{"dome", "Dome", 17.6, 0.98,
		"M16 3.8 C22.96 3.8 28.4 9.24 28.4 16.2 L28.4 23.4 C28.4 26.2 26.2 28.2 23.4 28.2 L8.6 28.2 C5.8 28.2 3.6 26.2 3.6 23.4 L3.6 16.2 C3.6 9.24 9.04 3.8 16 3.8 Z"},
	{"egg", "Egg", 17.3, 0.94,
		"M16 3.2 C21.8 3.2 27.0 10.6 27.0 18.2 C27.0 24.6 22.4 28.8 16 28.8 C9.6 28.8 5.0 24.6 5.0 18.2 C5.0 10.6 10.2 3.2 16 3.2 Z"},
	{"drop", "Drop", 19.1, 0.90,
		"M16 3.6 C17.8 3.6 27.2 12.4 27.2 19.2 C27.2 24.9 22.4 28.8 16 28.8 C9.6 28.8 4.8 24.9 4.8 19.2 C4.8 12.4 14.2 3.6 16 3.6 Z"},
	{"cloud", "Cloud", 18.0, 0.92,
		"M16 5.8 C19.9 5.8 22.9 8.4 23.4 12.0 C26.8 12.3 29.2 14.9 29.2 18.4 C29.2 22.4 26.2 25.4 22.0 25.4 L10.0 25.4 C5.8 25.4 2.8 22.4 2.8 18.4 C2.8 14.9 5.2 12.3 8.6 12.0 C9.1 8.4 12.1 5.8 16 5.8 Z"},
	{"hex", "Hex", 16.0, 0.96,
		"M13.6 4.2 C15.1 3.3 16.9 3.3 18.4 4.2 L25.6 8.4 C27.1 9.3 28.0 10.9 28.0 12.6 L28.0 19.4 C28.0 21.1 27.1 22.7 25.6 23.6 L18.4 27.8 C16.9 28.7 15.1 28.7 13.6 27.8 L6.4 23.6 C4.9 22.7 4.0 21.1 4.0 19.4 L4.0 12.6 C4.0 10.9 4.9 9.3 6.4 8.4 Z"},
	{"diamond", "Diamond", 16.0, 0.88,
		"M16 3.4 C19.6 3.4 28.6 12.4 28.6 16.0 C28.6 19.6 19.6 28.6 16.0 28.6 C12.4 28.6 3.4 19.6 3.4 16.0 C3.4 12.4 12.4 3.4 16 3.4 Z"},
	{"shield", "Shield", 14.8, 0.96,
		"M16 3.6 C20.8 3.6 25.0 4.6 26.8 5.6 C27.8 6.2 28.2 7.2 28.2 8.4 L28.2 15.4 C28.2 22.2 22.8 26.8 17.6 28.4 C16.6 28.7 15.4 28.7 14.4 28.4 C9.2 26.8 3.8 22.2 3.8 15.4 L3.8 8.4 C3.8 7.2 4.2 6.2 5.2 5.6 C7.0 4.6 11.2 3.6 16 3.6 Z"},
}

var botAvatarExprs = []botAvatarExprDef{
	{"calm", "Calm"},
	{"happy", "Happy"},
	{"wink", "Wink"},
	{"keen", "Keen"},
	{"focus", "Focus"},
	{"wow", "Wide"},
	{"doze", "Sleepy"},
	{"curio", "Curious"},
}

const botAvatarBlinkIdx = 8 // index after the 8 selectable expressions

type botAvatarSpec struct {
	shapeIdx int
	exprIdx  int
	custom   string // non-empty when the user chose a custom emoji/glyph

	picture string // the id of the bot's own picture (bots_picture.go)
}

func (s botAvatarSpec) isFace() bool { return s.custom == "" }

func (s botAvatarSpec) token() string {
	if s.custom != "" {
		return s.custom
	}
	if s.picture != "" {
		return botAvatarToken(s.shapeIdx, s.exprIdx) + ":" + s.picture
	}
	return botAvatarToken(s.shapeIdx, s.exprIdx)
}

func botAvatarToken(shapeIdx, exprIdx int) string {
	if shapeIdx < 0 || shapeIdx >= len(botAvatarShapes) {
		shapeIdx = 0
	}
	if exprIdx < 0 || exprIdx >= len(botAvatarExprs) {
		exprIdx = 0
	}
	return "f:" + botAvatarShapes[shapeIdx].id + ":" + botAvatarExprs[exprIdx].id
}

func botAvatarHash(seed string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(seed))
	return h.Sum32()
}

func botAvatarDefaultShape(seed string) int {
	if seed == "" {
		return 0
	}
	return int(botAvatarHash(seed) % uint32(len(botAvatarShapes)))
}

func botAvatarDefaultToken(seed string) string {
	return botAvatarToken(botAvatarDefaultShape(seed), 0)
}

func botAvatarShapeIndex(id string) (int, bool) {
	for i, s := range botAvatarShapes {
		if s.id == id {
			return i, true
		}
	}
	return 0, false
}

func botAvatarExprIndex(id string) (int, bool) {
	for i, e := range botAvatarExprs {
		if e.id == id {
			return i, true
		}
	}
	return 0, false
}

func isBotFaceAvatar(raw string) bool {
	return strings.HasPrefix(strings.TrimSpace(raw), "f:")
}

// resolveBotAvatar decodes `raw` into either a geometric face spec or a custom
// emoji/glyph. Empty strings and unknown `f:` tokens resolve to a deterministic
// geometric face so raw `f:` identifiers never leak into the UI.
func resolveBotAvatar(raw *string, seed string) botAvatarSpec {
	s := ""
	if raw != nil {
		s = strings.TrimSpace(*raw)
	}
	if s == "" {
		return botAvatarSpec{shapeIdx: botAvatarDefaultShape(seed), exprIdx: 0}
	}
	if strings.HasPrefix(s, "f:") {
		parts := strings.Split(s[2:], ":")
		si := botAvatarDefaultShape(seed)
		ei := 0
		if len(parts) >= 1 {
			if idx, ok := botAvatarShapeIndex(parts[0]); ok {
				si = idx
			}
		}
		if len(parts) >= 2 {
			if idx, ok := botAvatarExprIndex(parts[1]); ok {
				ei = idx
			}
		}
		return botAvatarSpec{shapeIdx: si, exprIdx: ei, picture: botAvatarPicture(s)}
	}
	return botAvatarSpec{custom: s}
}

func botColorLuminance(col ui.Color) float64 {
	return (0.299*float64(col.R) + 0.587*float64(col.G) + 0.114*float64(col.B)) / 255.0
}

// botReadableAccent ensures a bot's color stays legible as text or a border on
// the active theme (e.g. dark ink on a dark surface, cream on a light surface).
func botReadableAccent(col ui.Color, p *theme.Palette) ui.Color {
	lum := botColorLuminance(col)
	if p.Dark && lum < 0.30 {
		return p.Foreground.Alpha(0.75)
	}
	if !p.Dark && lum > 0.72 {
		return p.Foreground.Alpha(0.68)
	}
	return col
}

func botAvatarEyeColor(body ui.Color) ui.Color {
	if botColorLuminance(body) > 0.62 {
		return ui.RGB(0x1f, 0x1f, 0x23)
	}
	return ui.RGB(0xfa, 0xf9, 0xf6)
}

func botAvatarRimColor(body ui.Color, dark bool) (ui.Color, bool) {
	lum := botColorLuminance(body)
	if !dark && lum > 0.80 {
		return ui.RGBA(0x1f, 0x1f, 0x23, 0.22), true
	}
	if dark && lum < 0.22 {
		return ui.RGBA(0xfa, 0xf9, 0xf6, 0.34), true
	}
	return ui.Transparent, false
}

// Pre-parsed monochrome SVG layers (using currentColor) cached once so drawing
// avatars of any color performs zero allocations or SVG parsing per frame.
var (
	botAvatarSVGOnce sync.Once
	botBodySVGs      [12]*ui.SVG
	botRimSVGs       [12]*ui.SVG
	botEyeSVGs       [12][9]*ui.SVG
)

func ensureBotAvatarSVGs() {
	botAvatarSVGOnce.Do(func() {
		for si, sh := range botAvatarShapes {
			botBodySVGs[si] = ui.MustParseSVG([]byte(fmt.Sprintf(
				`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><path fill="currentColor" d="%s"/></svg>`,
				sh.pathD,
			)))
			botRimSVGs[si] = ui.MustParseSVG([]byte(fmt.Sprintf(
				`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><path fill="none" stroke="currentColor" stroke-width="1.2" d="%s"/></svg>`,
				sh.pathD,
			)))
			for ei := 0; ei <= botAvatarBlinkIdx; ei++ {
				botEyeSVGs[si][ei] = ui.MustParseSVG([]byte(fmt.Sprintf(
					`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32">%s</svg>`,
					botEyeMarkupBaked(ei, sh.eyeY, sh.eyeScale),
				)))
			}
		}
	})
}

func botEyeMarkupBaked(exprIdx int, ey, es float64) string {
	tx := func(x float64) float64 { return 16.0 + x*es }
	ty := func(y float64) float64 { return ey + y*es }
	rect := func(x, y, w, h, rx float64) string {
		return fmt.Sprintf(`<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="%.2f" fill="currentColor"/>`,
			tx(x), ty(y), w*es, h*es, rx*es)
	}
	circ := func(cx, cy, r float64) string {
		return fmt.Sprintf(`<circle cx="%.2f" cy="%.2f" r="%.2f" fill="currentColor"/>`,
			tx(cx), ty(cy), r*es)
	}
	arc := func(x0, y0, x1, y1, x2, y2, x3, y3, sw float64) string {
		return fmt.Sprintf(`<path d="M%.2f %.2f C%.2f %.2f %.2f %.2f %.2f %.2f" fill="none" stroke="currentColor" stroke-width="%.2f" stroke-linecap="round"/>`,
			tx(x0), ty(y0), tx(x1), ty(y1), tx(x2), ty(y2), tx(x3), ty(y3), sw*es)
	}
	switch exprIdx {
	case 0: // calm
		return rect(-5.55, -3.1, 2.7, 6.2, 1.35) + rect(2.85, -3.1, 2.7, 6.2, 1.35)
	case 1: // happy
		return arc(-6.4, 1.1, -5.4, -1.9, -3.0, -1.9, -2.0, 1.1, 2.4) +
			arc(2.0, 1.1, 3.0, -1.9, 5.4, -1.9, 6.4, 1.1, 2.4)
	case 2: // wink
		return rect(-5.55, -3.1, 2.7, 6.2, 1.35) +
			arc(2.0, 1.0, 3.0, -1.9, 5.4, -1.9, 6.4, 1.0, 2.4)
	case 3: // keen
		return rect(-4.15, -4.1, 2.7, 6.6, 1.35) + rect(3.95, -4.1, 2.7, 6.6, 1.35)
	case 4: // focus
		return rect(-6.4, -1.15, 4.4, 2.3, 1.15) + rect(2.0, -1.15, 4.4, 2.3, 1.15)
	case 5: // wow
		return circ(-4.45, 0, 2.55) + circ(4.45, 0, 2.55)
	case 6: // doze
		return arc(-6.4, -0.4, -5.3, 2.0, -3.1, 2.0, -2.0, -0.4, 2.2) +
			arc(2.0, -0.4, 3.1, 2.0, 5.3, 2.0, 6.4, -0.4, 2.2)
	case 7: // curio
		return rect(-5.6, -3.8, 2.7, 7.2, 1.35) + circ(4.35, 0.4, 1.95)
	case botAvatarBlinkIdx:
		return rect(-6.0, -0.65, 3.8, 1.3, 0.65) + rect(2.2, -0.65, 3.8, 1.3, 0.65)
	default:
		return rect(-5.55, -3.1, 2.7, 6.2, 1.35) + rect(2.85, -3.1, 2.7, 6.2, 1.35)
	}
}

// botAvatarMotion computes an optional blink & gentle vertical bob while a bot
// is actively speaking. Returns (false, 0) and schedules nothing when idle.
func botAvatarMotion(c *ui.Context, seed string, size float32, speaking bool) (blink bool, dy float32) {
	if !speaking || c.Preferences().ReduceMotion || w3On() {
		return false, 0
	}
	offset := int64(botAvatarHash(seed) % botAvatarBlinkCycleMs)
	pos := (c.Now().UnixMilli() + offset) % botAvatarBlinkCycleMs
	if pos < 0 {
		pos += botAvatarBlinkCycleMs
	}
	blink = pos >= botAvatarBlinkCycleMs-botAvatarBlinkDurMs
	phase := float64(pos) / float64(botAvatarBlinkCycleMs)
	dy = float32(math.Sin(phase*2*math.Pi)) * (size * 0.045)
	c.LoopFrame() // endless while it speaks: on the 30 fps grid of the window's loops
	return blink, dy
}

// botAvatar renders a bot's geometric face avatar (or custom emoji/glyph in a
// quiet monochrome circle) at size × size DIPs.
// Speaking, it thinks (botMoodThinking); see botAvatarLive for the other
// moods.
func botAvatar(c *ui.Context, p *theme.Palette, avatar *string, colorHex string, seed string, size float32, speaking bool) ui.Element {
	mood := botMoodIdle
	if speaking {
		mood = botMoodThinking
	}
	return botAvatarLive(c, p, avatar, colorHex, seed, size, mood, "", false)
}

func botAvatarSpecView(c *ui.Context, p *theme.Palette, spec botAvatarSpec, body ui.Color, seed string, size float32, speaking, forceBlink bool) ui.Element {
	if !spec.isFace() {
		fs := max(float32(9), size*0.56)
		return ui.Box(c).Size(size, size).Shrink(0).Radius(999).
			Background(p.Foreground.Alpha(0.06)).
			Border(1, p.Foreground.Alpha(0.14)).
			AlignItems(ui.Center).Justify(ui.Center).
			Children(func() {
				ui.Text(c, spec.custom).FontSize(fs).LineHeight(1.0).TextColor(p.Foreground).Unselectable()
			})
	}
	if el, ok := botPictureView(c, p, spec, size, botMoodIdle); ok {
		return el
	}
	ensureBotAvatarSVGs()
	blink, dy := botAvatarMotion(c, seed, size, speaking)
	eyeIdx := spec.exprIdx
	if forceBlink || blink {
		eyeIdx = botAvatarBlinkIdx
	}
	eyeCol := botAvatarEyeColor(body)
	rimCol, hasRim := botAvatarRimColor(body, p.Dark)

	box := ui.Box(c).Size(size, size).Shrink(0)
	if dy != 0 {
		box.Translate(0, dy)
	}
	return box.Children(func() {
		ui.Icon(c.Key("b"), botBodySVGs[spec.shapeIdx]).Absolute().Top(0).Left(0).Size(size, size).TextColor(body).PassThrough()
		if hasRim {
			ui.Icon(c.Key("r"), botRimSVGs[spec.shapeIdx]).Absolute().Top(0).Left(0).Size(size, size).TextColor(rimCol).PassThrough()
		}
		ui.Icon(c.Key("e"), botEyeSVGs[spec.shapeIdx][eyeIdx]).Absolute().Top(0).Left(0).Size(size, size).TextColor(eyeCol).PassThrough()
	})
}

// botChipButton is a compact pill/outline button with a leading bot avatar and
// single-line label (matching d6SmButton height and hover styling).
func botChipButton(c *ui.Context, p *theme.Palette, v btnVariant, avatar *string, colorHex, seed, label string, disabled bool) ui.Element {
	b := ui.ButtonBase(c).Height(26).Radius(radiusSm).Padding(0, 8.5).
		Justify(ui.Center).AlignItems(ui.Center).Gap(5).
		Label(label).Disabled(disabled)
	hovered := b.Hovered() && !disabled
	bg, fg := btnColors(p, v, hovered)
	b.Background(bg)
	fg = w3Button(b, v, hovered, b.Pressed() && !disabled, fg)
	mgPress(b, .96, b.Pressed() && !disabled)
	b.Transition(colorFade(hoverDuration))
	return b.Children(func() {
		botAvatar(c.Key("av"), p, avatar, colorHex, seed, 16, false)
		ui.Text(c.Key("lbl"), label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(fg).MaxLines(1).Unselectable()
	})
}

type botAvatarPickerState struct {
	emojiMode bool
	lastShape int
	lastExpr  int
	lastEmoji string
	blinkAt   time.Time
	randStep  uint32
	syncedFor string

	picture string // the picture on show, or the last one (bots_picture.go)
	picMode bool
}

func (ps *botAvatarPickerState) sync(key, avatar, seed string) {
	if ps.syncedFor == key {
		return
	}
	ps.syncedFor = key
	if isBotFaceAvatar(avatar) || strings.TrimSpace(avatar) == "" {
		spec := resolveBotAvatar(&avatar, seed)
		ps.emojiMode = false
		ps.lastShape = spec.shapeIdx
		ps.lastExpr = spec.exprIdx
		ps.picture, ps.picMode = spec.picture, spec.picture != ""
	} else {
		ps.picture, ps.picMode = "", false
		ps.emojiMode = true
		ps.lastShape = botAvatarDefaultShape(seed)
		ps.lastExpr = 0
		ps.lastEmoji = strings.TrimSpace(avatar)
	}
}

// botAvatarPicker draws the compact avatar studio: live interactive preview,
// Geometric/Emoji mode switch, Randomize button, 12 shapes, 8 expressions, and
// 12 quiet color swatches (plus custom emoji text input in Emoji mode).
// pick has the user choose a picture and gives its id (App.botPicPick).
func botAvatarPicker(c *ui.Context, p *theme.Palette, key string, pick func(got func(id string)), ps *botAvatarPickerState, avatar, color *string, seed string) {
	T := i18n.T
	ps.sync(key, *avatar, seed)
	if strings.TrimSpace(*color) == "" {
		*color = botAvatarDefaultColor
	}
	curColor := botAccentColor(*color, ui.Hex(botAvatarDefaultColor))
	spec := resolveBotAvatar(avatar, seed)
	if spec.isFace() {
		ps.lastShape = spec.shapeIdx
		ps.lastExpr = spec.exprIdx
	} else if ps.emojiMode {
		ps.lastEmoji = spec.custom
	}

	forceBlink := false
	if !ps.blinkAt.IsZero() && !c.Preferences().ReduceMotion {
		rem := botAvatarBlinkDurMs*time.Millisecond - c.Now().Sub(ps.blinkAt)
		if rem > 0 {
			forceBlink = true
			c.After(rem)
		} else {
			ps.blinkAt = time.Time{}
		}
	}

	ui.Column(c.Key(key)).FillWidth().Gap(9).Padding(10, 12).Radius(radiusMd).
		Background(p.Foreground.Alpha(0.025)).Border(1, p.Border).Children(func() {
		// Header: live preview + controls
		ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(10).Wrap().Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
				prev := ui.ButtonBase(c.Key("prev")).Size(52, 52).Radius(radiusMd).
					AlignItems(ui.Center).Justify(ui.Center).
					Background(p.Background).Border(1, p.Border).
					Label(T("settings.bots.avatar", "Avatar"))
				mgPress(prev, 0.94, prev.Pressed())
				if prev.Clicked() {
					ps.blinkAt = c.Now()
					c.Invalidate()
				}
				prev.Children(func() {
					botAvatarSpecView(c.Key("face"), p, spec, curColor, seed, 40, false, forceBlink)
				})
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, T("settings.bots.avatar", "Avatar")).FontSize(textXs).FontWeight(600).TextColor(p.Foreground).Unselectable()
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						faceV, emojiV, picV := btnOutline, btnOutline, btnOutline
						switch {
						case ps.emojiMode:
							emojiV = btnPrimary
						case ps.picMode:
							picV = btnPrimary
						default:
							faceV = btnPrimary
						}
						face := func() string { return botAvatarToken(ps.lastShape, ps.lastExpr) }
						choose := func() {
							pick(func(id string) {
								if ps.syncedFor != key {
									return // another bot's page by now
								}
								ps.picture, ps.picMode, ps.emojiMode = id, true, false
								*avatar = face() + ":" + id
							})
						}
						if d6SmButton(c.Key("mode-face"), p, faceV, T("settings.bots.avatarFace", "Geometric"), false).Clicked() {
							ps.emojiMode, ps.picMode = false, false
							*avatar = face()
						}
						if d6SmButton(c.Key("mode-emoji"), p, emojiV, T("settings.bots.avatarEmoji", "Emoji"), false).Clicked() {
							ps.emojiMode, ps.picMode = true, false
							*avatar = ps.lastEmoji
						}
						if d6SmButton(c.Key("mode-pic"), p, picV, T("settings.bots.avatarPicture", "Picture"), false).Clicked() {
							// The button also picks another one when a picture is on show.
							if ps.picture == "" || ps.picMode {
								choose()
							} else {
								ps.emojiMode, ps.picMode = false, true
								*avatar = face() + ":" + ps.picture
							}
						}
					})
				})
			})
			if d6SmButton(c.Key("rand"), p, btnOutline, T("settings.bots.randomize", "Randomize"), false).Clicked() {
				ps.randStep++
				h := botAvatarHash(fmt.Sprintf("%s:%d:%d", seed, c.Now().UnixNano(), ps.randStep))
				ps.emojiMode, ps.picMode = false, false
				ps.lastShape = int(h % uint32(len(botAvatarShapes)))
				ps.lastExpr = int((h >> 8) % uint32(len(botAvatarExprs)))
				*avatar = botAvatarToken(ps.lastShape, ps.lastExpr)
				*color = botAvatarPalette[int((h>>16)%uint32(len(botAvatarPalette)))].hex
				ps.blinkAt = c.Now()
			}
		})

		if !ps.emojiMode && !ps.picMode {
			// 12 shapes
			ui.Column(c).Gap(4.5).Children(func() {
				ui.Text(c, T("settings.bots.shape", "Shape")).FontSize(10.5).FontWeight(500).TextColor(p.MutedForeground).Unselectable()
				ui.Row(c).Gap(4.5).Wrap().Children(func() {
					for i, sh := range botAvatarShapes {
						idx := i
						sel := spec.isFace() && spec.shapeIdx == idx
						lbl := T("settings.bots.shapes."+sh.id, sh.fallback)
						tile := ui.ButtonBase(c.Key("sh-"+sh.id)).Size(32, 32).Radius(radiusSm).
							AlignItems(ui.Center).Justify(ui.Center).Label(lbl).Tooltip(lbl)
						if sel {
							tile.Background(p.Foreground.Alpha(0.08)).Border(1.5, p.Foreground.Alpha(0.65))
						} else if tile.Hovered() {
							tile.Background(p.Foreground.Alpha(0.04)).Border(1, p.Border)
						} else {
							tile.Background(p.Background).Border(1, p.Border.Alpha(0.75))
						}
						if tile.Clicked() {
							ps.lastShape = idx
							*avatar = botAvatarToken(idx, ps.lastExpr)
						}
						tile.Children(func() {
							botAvatarSpecView(c.Key("ic"), p, botAvatarSpec{shapeIdx: idx, exprIdx: ps.lastExpr}, curColor, seed, 22, false, false)
						})
					}
				})
			})

			// 8 expressions
			ui.Column(c).Gap(4.5).Children(func() {
				ui.Text(c, T("settings.bots.expression", "Expression")).FontSize(10.5).FontWeight(500).TextColor(p.MutedForeground).Unselectable()
				ui.Row(c).Gap(4.5).Wrap().Children(func() {
					for i, ex := range botAvatarExprs {
						idx := i
						sel := spec.isFace() && spec.exprIdx == idx
						lbl := T("settings.bots.expressions."+ex.id, ex.fallback)
						tile := ui.ButtonBase(c.Key("ex-"+ex.id)).Size(32, 32).Radius(radiusSm).
							AlignItems(ui.Center).Justify(ui.Center).Label(lbl).Tooltip(lbl)
						if sel {
							tile.Background(p.Foreground.Alpha(0.08)).Border(1.5, p.Foreground.Alpha(0.65))
						} else if tile.Hovered() {
							tile.Background(p.Foreground.Alpha(0.04)).Border(1, p.Border)
						} else {
							tile.Background(p.Background).Border(1, p.Border.Alpha(0.75))
						}
						if tile.Clicked() {
							ps.lastExpr = idx
							*avatar = botAvatarToken(ps.lastShape, idx)
						}
						tile.Children(func() {
							botAvatarSpecView(c.Key("ic"), p, botAvatarSpec{shapeIdx: ps.lastShape, exprIdx: idx}, curColor, seed, 22, false, false)
						})
					}
				})
			})
		} else if ps.emojiMode {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				g3ShellInput(c.Key("emoji-in"), p, avatar, T("settings.bots.customEmojiPlaceholder", "Custom emoji (optional)")).Width(200)
			})
		}

		// 12 quiet color swatches
		ui.Column(c).Gap(4.5).Children(func() {
			ui.Text(c, T("settings.bots.colorLabel", "Color")).FontSize(10.5).FontWeight(500).TextColor(p.MutedForeground).Unselectable()
			ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				for _, sw := range botAvatarPalette {
					hx := sw.hex
					col := ui.Hex(hx)
					sel := strings.EqualFold(strings.TrimSpace(*color), hx)
					ring := ui.ButtonBase(c.Key("sw-"+sw.id)).Size(22, 22).Radius(999).
						AlignItems(ui.Center).Justify(ui.Center).Label(sw.id).Tooltip(hx)
					if sel {
						ring.Border(1.5, p.Foreground)
					} else if ring.Hovered() {
						ring.Border(1, p.Foreground.Alpha(0.35))
					}
					if ring.Clicked() {
						*color = hx
					}
					ring.Children(func() {
						dot := ui.Box(c).Size(16, 16).Radius(999).Background(col).PassThrough()
						if rim, ok := botAvatarRimColor(col, p.Dark); ok {
							dot.Border(1, rim)
						}
					})
				}
			})
		})
	})
}
