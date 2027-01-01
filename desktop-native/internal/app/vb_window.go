package app

import (
	"encoding/json"
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Window materials and corners, as Electron sets them on macOS, and Mica
// behind the main window on Windows 11 (VbMainVibrancy). Nothing on Linux.

// vbMac is whether the platform materials and corners below apply.
var vbMac = runtime.GOOS == "darwin"

// vbGlassPath is Settings → User Interface → Appearance → Translucent glass
// (macOS, opt-in, default off): when enabled, behind-window vibrancy frosts
// the sidebar while keeping the chat canvas and dock solid monochrome.
const vbGlassPath = "ui.translucentGlass"

var (
	vbGlassOn     = false
	vbGlassSynced = map[*mygo.Window]mygo.Vibrancy{}
)

// VbLaunchGlass reads ui.translucentGlass from the settings read at launch so
// the first window opens with the right material. Call before NewWindow.
func VbLaunchGlass(settingsJSON string) {
	vbGlassOn = false
	if settingsJSON == "" {
		return
	}
	var s struct {
		UI struct {
			TranslucentGlass *bool `json:"translucentGlass"`
		} `json:"ui"`
	}
	if json.Unmarshal([]byte(settingsJSON), &s) == nil && s.UI.TranslucentGlass != nil {
		vbGlassOn = *s.UI.TranslucentGlass
	}
}

// VbMainVibrancy is the main window's material: behind-window vibrancy on
// macOS when Translucent glass is explicitly enabled, Mica on Windows 11,
// none on Linux.
func VbMainVibrancy() mygo.Vibrancy {
	if runtime.GOOS == "windows" {
		return mygo.VibrancyMica
	}
	if vbMac && vbGlassOn {
		return mygo.VibrancyUnderWindow
	}
	return mygo.VibrancyNone
}

// vbSyncGlass follows ui.translucentGlass (and retro theme state) live across
// open windows without restarting.
func (a *App) vbSyncGlass() {
	if !vbMac {
		return
	}
	if a.settingsTree != nil {
		vbGlassOn = a.settingAt(vbGlassPath) == true
	}
	want := mygo.VibrancyNone
	if vbGlassOn && !w3On() {
		want = mygo.VibrancyUnderWindow
	}
	if w := a.win; w != nil && !w.IsDestroyed() {
		if prev, ok := vbGlassSynced[w]; !ok || prev != want {
			vbGlassSynced[w] = want
			w.SetVibrancy(want)
			w.Invalidate()
		}
	}
}

// vbMica is whether the main window's frame shows its material, as View
// last found it: the window's root draws nothing then, the sidebar draws
// a thin veil of its tint (sbFlat) and the conversation stays opaque. A
// retro theme (w3On) keeps its own opaque panes.
var vbMica bool

// vbMicaFill is fill, or its veil where the main window shows Mica/vibrancy.
func vbMicaFill(fill ui.Color, veil float32) ui.Color {
	if vbMica {
		return fill.Alpha(veil)
	}
	return fill
}

// vbSidebarFill is the sidebar's translucent veil over native vibrancy when
// enabled (Windows Mica, or macOS when the user explicitly opts in).
func vbSidebarFill(p *theme.Palette) ui.Color {
	if !vbMica {
		return p.Sidebar
	}
	if vbMac {
		return p.Sidebar.Alpha(0.72)
	}
	return p.Sidebar.Alpha(0.35)
}

// vbMainFill is the conversation canvas background: always solid opaque so
// wallpaper colors behind the window never bleed into prose or create tint.
func vbMainFill(p *theme.Palette) ui.Color {
	return p.Background
}

// vbDockFill is the right-hand workspace dock's background: always solid
// opaque so panes stay crisp and uniform without wallpaper bleed.
func vbDockFill(p *theme.Palette) ui.Color {
	return p.Background.Mix(p.Muted, 0.3)
}

// VbWindowCornerRadius is the 26px corner the main window's page cuts
// itself to on macOS (Layout.tsx, SettingsWindow.tsx: rounded-[26px] on
// the shell and its bg-background backdrop); 0 elsewhere.
func VbWindowCornerRadius() int {
	if vbMac {
		return n1MacWindowRadius() // n1: c1aaeb42 (was 26)
	}
	return 0
}

// vbPipVibrancy is pipStack.ts's vibrancy: 'hud' (visualEffectState
// 'active'), the frosted material in the letterbox around the frame.
func vbPipVibrancy() mygo.Vibrancy {
	if vbMac {
		return mygo.VibrancyHUD
	}
	return mygo.VibrancyNone
}

// vbPipBackdrop is the panel's fill: clear where the HUD material shows
// (pipStackHtml.ts's html/body are transparent), the window's #1c1c1e
// where it does not.
func vbPipBackdrop(c *ui.Context, fill ui.Color) ui.Color {
	if c.Vibrancy() {
		return ui.Transparent
	}
	return fill
}

// vbNtVibrancy is the native toast's NSVisualEffectView (alma-notifications
// addon.mm: Popover material, behind the window, active), cut to the card
// with vbNtRegion.
func vbNtVibrancy() mygo.Vibrancy {
	if vbMac {
		return mygo.VibrancyPopover
	}
	return mygo.VibrancyNone
}

// vbNtCardFill is the card's fill: the addon's toast.html card has none,
// the material is its background; the fallback panel's bg-card/82.
func vbNtCardFill(c *ui.Context, fill ui.Color) ui.Color {
	if c.Vibrancy() {
		return ui.Transparent
	}
	return fill
}

// vbNtInit hides the material of a card's new window until the card shows.
func vbNtInit(it *qwNtItem) {
	if !vbMac || it.win == nil {
		return
	}
	it.vbLast = mygo.VibrancyRegion{}
	it.win.SetVibrancyRegion(&it.vbLast)
}

// vbNtRegion cuts the panel's material to the card in a frame laid out at
// b (qwNtFrame), as the frame's transform (translate x, y; scale about the
// card's top center) and opacity move it; an empty b hides it.
func vbNtRegion(it *qwNtItem, b ui.Rect, x, y, scale, opacity float32) {
	w := it.win
	if !vbMac || w == nil || w.IsDestroyed() {
		return
	}
	var r mygo.VibrancyRegion
	if b.W > 0 && b.H > qwNtHitPad {
		cx, cy := b.X+qwNtHitPad, b.Y+qwNtHitPad
		cw, ch := float32(qwNtCardW), b.H-qwNtHitPad
		ox, oy := cx+cw/2, b.Y // TransformOrigin
		r = mygo.VibrancyRegion{
			X:       float64(ox + (cx-ox)*scale + x),
			Y:       float64(oy + (cy-oy)*scale + y),
			Width:   float64(cw * scale),
			Height:  float64(ch * scale),
			Radius:  float64(qwNtCardRadius * scale),
			Opacity: float64(opacity),
		}
	}
	if r == it.vbLast {
		return
	}
	it.vbLast = r
	w.SetVibrancyRegion(&r)
}
