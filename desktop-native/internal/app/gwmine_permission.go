package app

import (
	"bytes"
	"image"
	"image/png"
	"math"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	xdraw "golang.org/x/image/draw"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Permiso-style permission overlay: src/pages/PermissionOverlay.tsx and
// its window in electron/main.ts (createPermissionOverlayWindow,
// startPermissionOverlayTracking). A 520×76 bar hangs 6px below the System
// Settings window while the user grants Accessibility (drag the Alma tile
// into the list) or Screen Recording (flip the switch next to Alma). It
// follows the system appearance, not the app theme.

func init() {
	orig := permRequest
	permRequest = func(key string) {
		orig(key)
		gwmPermAfterRequest(key)
	}
}

const (
	gwmPermW, gwmPermH = 520, 76
	gwmPermGap         = 6
)

type gwmPermState struct {
	win     *mygo.Window
	key     string
	granted bool
	opened  time.Time
	// tracking
	stop          chan struct{}
	everFound     bool
	misses        int
	last          mygo.Rectangle
	closeSchedule bool
}

var gwmPerm = &gwmPermState{}

// gwmPermDarkOverride lets tests pick the appearance; nil follows the system.
var gwmPermDarkOverride *bool

// gwmPermLocate finds System Settings' window frame (settingsWindowLocator);
// tests replace it.
var gwmPermLocate = gwmPermLocateOS

// gwmPermGranted reads the key's state through permProbe (tests override it).
func gwmPermGranted(key string) bool {
	for _, it := range permProbe().items {
		if it.key == key {
			return it.granted
		}
	}
	return false
}

// gwmPermAfterRequest is the overlay half of permissions:request: macOS
// only, and only while the permission is missing. permRequest runs off the
// main thread (the settings view's goroutine).
func gwmPermAfterRequest(key string) {
	if gwmGOOS != "darwin" || (key != "accessibility" && key != "screen_recording") {
		return
	}
	if gwmPermGranted(key) {
		return
	}
	gwmOnMain(func() { gwmPermOpen(key) })
}

// gwmPermOpen creates the (single) overlay hidden; the tracker reveals it
// once it is anchored to System Settings.
func gwmPermOpen(key string) {
	s := gwmPerm
	if s.win != nil && !s.win.IsDestroyed() {
		if s.key != key {
			s.key, s.granted, s.opened, s.closeSchedule = key, false, time.Now(), false
			gwmPermStartTracking()
		}
		s.win.Invalidate()
		return
	}
	s.key, s.granted, s.opened, s.closeSchedule = key, false, time.Now(), false
	var w *mygo.Window
	w = mygo.NewWindow(mygo.WindowOptions{
		Title: "Tempoo", X: 100, Y: 100, Width: gwmPermW, Height: gwmPermH,
		Frameless: true, Transparent: true, Hidden: true, AlwaysOnTop: true, SkipTaskbar: true,
		DisableResize: true, DisableMove: true, DisableMinimize: true, DisableMaximize: true, DisableFullScreen: true,
		Panel:   true, // focusable:false / type:'panel'
		Content: ui.View(func(c *ui.Context) { gwmPermView(c, w) }),
	})
	s.win = w
	w.SetVisibleOnAllWorkspaces(true)
	c3PermLaunchStart(w) // c3_permlaunch.go: spring from the clicked button; out of Mission Control
	w.OnClosed(func() {
		if s.win == w {
			s.win = nil
			gwmPermStopTracking()
		}
	})
	gwmPermStartTracking()
}

func gwmPermClose() {
	gwmPermStopTracking()
	if w := gwmPerm.win; w != nil {
		gwmPerm.win = nil
		w.Close()
	}
}

// gwmPermTarget is computeOverlayTargetFrame: centred under the frame,
// clamped to its display's work area.
func gwmPermTarget(frame mygo.Rectangle) mygo.Rectangle {
	x := int(math.Round(float64(frame.X) + float64(frame.Width-gwmPermW)/2))
	y := frame.Y + frame.Height + gwmPermGap
	if gwmScreenOK() {
		wa := mygo.Screen.DisplayMatching(mygo.Rectangle{X: frame.X, Y: frame.Y, Width: max(1, frame.Width), Height: max(1, frame.Height)}).WorkArea
		if wa.Width > 0 {
			x = min(max(x, wa.X+4), wa.X+wa.Width-gwmPermW-4)
			y = min(y, wa.Y+wa.Height-gwmPermH-4)
		}
	}
	return mygo.Rectangle{X: x, Y: y, Width: gwmPermW, Height: gwmPermH}
}

// gwmScreenOK is false in headless tests, which have no screen module.
var gwmScreenOK = func() bool { return gwmApp != nil && gwmApp.win != nil }

// gwmPermStartTracking polls every 250ms: anchor, reveal, follow; close
// when Settings goes away (8 misses after a find, or 20s never found) and
// 1.2s after the grant.
func gwmPermStartTracking() {
	gwmPermStopTracking()
	s := gwmPerm
	key := s.key
	stop := make(chan struct{})
	s.stop, s.everFound, s.misses, s.last = stop, false, 0, mygo.Rectangle{}
	started := time.Now()
	go func() {
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			frame, ok := gwmPermLocate()
			granted := gwmPermGranted(key)
			gwmOnMain(func() {
				if s.stop != stop || s.win == nil {
					return
				}
				if granted != s.granted {
					s.granted = granted
					s.win.Invalidate()
				}
				if granted && !s.closeSchedule {
					s.closeSchedule = true
					w := s.win
					time.AfterFunc(1200*time.Millisecond, func() {
						gwmOnMain(func() {
							if s.win == w {
								gwmPermClose()
							}
						})
					})
				}
				if !ok {
					s.misses++
					if (s.everFound && s.misses >= 8) || (!s.everFound && time.Since(started) > 20*time.Second) {
						gwmPermClose()
					}
					return
				}
				s.misses, s.everFound = 0, true
				t := gwmPermTarget(frame)
				if t != s.last {
					s.last = t
					if !c3PermLaunchRetarget(t) { // c3_permlaunch.go: the running spring takes it
						s.win.SetBounds(t)
					}
				}
				if !s.win.IsVisible() {
					s.win.ShowInactive()
				}
			})
		}
	}()
}

func gwmPermStopTracking() {
	if s := gwmPerm; s.stop != nil {
		close(s.stop)
		s.stop = nil
	}
}

// ---- view ----

type gwmPermPalette struct {
	cardBg, cardBorder, tileBg, tileBorder, text, subText, link, green ui.Color
}

func gwmPermPal(dark bool) gwmPermPalette {
	if dark {
		return gwmPermPalette{
			cardBg: ui.RGBA(40, 40, 42, 0.88), cardBorder: ui.RGBA(255, 255, 255, 0.12),
			tileBg: ui.RGBA(255, 255, 255, 0.07), tileBorder: ui.RGBA(255, 255, 255, 0.12),
			text: ui.RGBA(255, 255, 255, 0.92), subText: ui.RGBA(255, 255, 255, 0.55),
			link: ui.Hex("#409cff"), green: ui.Hex("#30d158"),
		}
	}
	return gwmPermPalette{
		cardBg: ui.RGBA(246, 246, 248, 0.88), cardBorder: ui.RGBA(0, 0, 0, 0.10),
		tileBg: ui.RGBA(255, 255, 255, 0.85), tileBorder: ui.RGBA(0, 0, 0, 0.08),
		text: ui.RGBA(0, 0, 0, 0.88), subText: ui.RGBA(0, 0, 0, 0.5),
		link: ui.Hex("#0071e3"), green: ui.Hex("#34c759"),
	}
}

// gwmPermView is PermissionOverlay for w (nil in tests).
func gwmPermView(c *ui.Context, w *mygo.Window) {
	c.Root().Background(ui.Transparent) // around the rounded shell, the desktop
	s := gwmPerm
	dark := c.Theme().Dark
	if gwmPermDarkOverride != nil {
		dark = *gwmPermDarkOverride
	}
	pal := gwmPermPal(dark)
	key := s.key
	if key != "screen_recording" {
		key = "accessibility"
	}
	now := c.Now()
	// OverlayShell: m-1.5, rounded-[14px], border, py-2.5 pl-2.5 pr-2, gap-3
	// (Tailwind units on the renderer's 13px root).
	ui.Box(c).Fill().Padding(4.875).Children(func() {
		ui.Row(c).Fill().AlignItems(ui.Center).Gap(9.75).Radius(14).Border(1, pal.cardBorder).Background(pal.cardBg).
			Padding(8.125, 6.5, 8.125, 8.125).Children(func() {
			if key == "screen_recording" {
				gwmPermSR(c, pal, s.granted, now)
			} else {
				gwmPermAX(c, pal, s.granted)
			}
			// The × dismiss: 22px circle, top-aligned.
			x := ui.ButtonBase(c.Key("dismiss")).Size(22, 22).Radius(11).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Tooltip(i18n.T("common.dismiss", "Dismiss")).FocusRing(false)
			bg := ui.Transparent
			if x.Hovered() {
				if dark {
					bg = ui.RGBA(255, 255, 255, 0.10)
				} else {
					bg = ui.RGBA(0, 0, 0, 0.10)
				}
			}
			x.Background(fadeColor(x, "bg", bg, hoverDuration)).Shrink(0).AlignSelf(ui.Start).Children(func() {
				ui.Text(c, "×").FontSize(13).LineHeight(1).TextColor(pal.subText)
			})
			if x.Clicked() {
				gwmPermClose()
			}
		})
	})
}

func gwmPermTileShell(c *ui.Context, pal gwmPermPalette) ui.Element {
	// h-11 gap-2 px-2.5 pr-3 on the 13px root.
	return ui.Row(c.Key("tile")).Height(35.75).Shrink(0).AlignItems(ui.Center).Gap(6.5).Radius(10).
		Border(1, pal.tileBorder).Background(pal.tileBg).Padding(0, 9.75, 0, 8.125)
}

// gwmPermTile is AppTile: the Alma icon, "Alma", then a check or trailing.
func gwmPermTile(c *ui.Context, pal gwmPermPalette, granted bool, trailing func()) {
	ui.Image(c, theme.AlmaIcon()).Size(22.75, 22.75).Shrink(0)
	ui.Text(c, "Tempoo").FontSize(13).FontWeight(600).TextColor(pal.text).NoWrap()
	if granted {
		ui.Icon(c, gwmiSCheck).Size(13, 13).TextColor(pal.green)
	} else if trailing != nil {
		trailing()
	}
}

func gwmPermTexts(c *ui.Context, pal gwmPermPalette, title string, sub func()) {
	ui.Column(c.Key("texts")).Grow(1).Basis(0).MinWidth(0).Gap(3).Children(func() {
		ui.Text(c, title).FontSize(13).FontWeight(500).LineHeight(1.25).TextColor(pal.text)
		sub()
	})
}

func gwmPermAX(c *ui.Context, pal gwmPermPalette, granted bool) {
	tile := gwmPermTileShell(c, pal)
	if !granted {
		tile.Cursor(ui.CursorGrab).Tooltip("Drag onto the Accessibility list above")
		// The .app bundle as a native file drag (permission-overlay:start-drag).
		tile.DragDataFrom(func() transfer.Data {
			p := gwmOwnBundlePath()
			if p == "" {
				return transfer.Data{}
			}
			d, err := transfer.FileData(p)
			if err != nil {
				return transfer.Data{}
			}
			return d
		}, transfer.DragOptions{Operations: transfer.Copy, Preview: gwmPermDragIcon(), Hotspot: image.Pt(32, 32)})
	} else {
		tile.Tooltip("Access granted")
	}
	tile.Children(func() { gwmPermTile(c, pal, granted, nil) })
	if granted {
		gwmPermTexts(c, pal, "Accessibility enabled", func() {
			ui.Text(c, "All set — this will close itself.").FontSize(11).LineHeight(1.375).TextColor(pal.subText)
		})
		return
	}
	gwmPermTexts(c, pal, "Drag Alma into the Accessibility list above", func() {
		ui.RichText(c.Key("sub"), ui.Span{Text: "Doesn't work? "}).FontSize(11).LineHeight(1.375).TextColor(pal.subText).Children(func() {
			link := ui.Text(c.Key("reveal"), "Show Alma in Finder").TextColor(pal.link).Cursor(ui.CursorPointer)
			if link.Hovered() {
				link.Underline()
			}
			if link.Clicked() {
				go gwmRevealOwnBundle()
			}
			ui.Text(c, " and drag the app from there.")
		})
	})
}

// gwmBob is permission-overlay-bob: 1.4s ease-in-out, translateY 1 → -2
// and opacity 1 → 0.65 at the half.
func gwmBob(now time.Time) (dy, op float32) {
	const period = 1400 * time.Millisecond
	ph := float64(now.UnixNano()%int64(period)) / float64(period)
	seg := ph * 2
	if seg > 1 {
		seg = 2 - seg
	}
	e := gwmBezier([4]float64{0.42, 0, 0.58, 1}, seg)
	return float32(1 - 3*e), float32(1 - 0.35*e)
}

type gwmBobKey struct{}

func gwmPermSR(c *ui.Context, pal gwmPermPalette, granted bool, now time.Time) {
	tile := gwmPermTileShell(c, pal)
	tile.Children(func() {
		gwmPermTile(c, pal, granted, func() {
			// An endless bob, read as the arrow paints (no build a frame):
			// grid asks for the next frame on the 30 fps grid of the
			// window's loops; the phase is the clock's, as before.
			ic := ui.Icon(c, gwmiAArrowUp).Size(13, 13).TextColor(pal.link)
			grid := ic.PaintLoop(gwmBobKey{}, time.Hour, ui.Linear)
			ic.PaintTranslate(func(p *ui.Painter, _ ui.Rect) (float32, float32) {
				dy, _ := gwmBob(p.Now())
				return 0, dy
			}).PaintAlpha(func(p *ui.Painter) float32 {
				grid(p)
				_, op := gwmBob(p.Now())
				return op
			})
		})
	})
	if granted {
		gwmPermTexts(c, pal, "Screen Recording enabled", func() {
			ui.Text(c, "All set — this will close itself.").FontSize(11).LineHeight(1.375).TextColor(pal.subText)
		})
		return
	}
	hint := "Don't see Alma in the list? It appears after the first capture attempt — try scrolling."
	if since := now.Sub(gwmPerm.opened); since >= 8*time.Second {
		hint = "Already on but nothing happens? Quit and relaunch Alma — macOS sometimes caches the old denial."
	} else {
		c.After(8*time.Second - since)
	}
	gwmPermTexts(c, pal, "Turn on the switch next to Alma above", func() {
		ui.Text(c, hint).FontSize(11).LineHeight(1.375).TextColor(pal.subText)
	})
}

var (
	gwmPermIconOnce sync.Once
	gwmPermIconImg  image.Image
)

// gwmPermDragIcon is resolveAlmaIconImage: the Alma icon resized to 64×64,
// the drag image of the .app bundle (startDrag's icon).
func gwmPermDragIcon() image.Image {
	gwmPermIconOnce.Do(func() {
		src, err := png.Decode(bytes.NewReader(menusIconAlma))
		if err != nil {
			return
		}
		dst := image.NewRGBA(image.Rect(0, 0, 64, 64))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
		gwmPermIconImg = dst
	})
	return gwmPermIconImg
}
