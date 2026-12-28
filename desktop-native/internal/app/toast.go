package app

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Toasts are sonner's (2.0.7), as the Electron build mounts its Toaster:
// position="top-center", theme="system", the default styled toast.

// sonner's constants.
const (
	toastWidth     = 356
	toastOffset    = 24 // VIEWPORT_OFFSET
	toastGap       = 14 // GAP
	toastLifetime  = 4000 * time.Millisecond
	toastUnmount   = 200 * time.Millisecond // TIME_BEFORE_UNMOUNT
	toastVisible   = 3                      // visibleToasts
	toastMove      = 400 * time.Millisecond // transform, opacity, height 400ms
	toastFontSize  = 13
	toastTitleLH   = 13 * 1.5
	toastDescLH    = 13 * 1.4
	toastPadding   = 16
	toastIconWidth = 16
)

type toastKind int

const (
	toastPlain toastKind = iota
	toastSuccess
	toastError
)

type toastItem struct {
	id          int
	kind        toastKind
	title, desc string
	left        time.Duration // lifetime remaining
	removed     time.Time     // when it was dismissed; zero while live
	h           float32       // its own height, as last laid out
	// action is sonner's action button (toast.success(t, {action})),
	// onAction what it runs before the toast dismisses.
	action   string
	onAction func()
	// mxStacked is .alma-toast-stacked .alma-toast-enter (mx_toast.go):
	// the description takes a full row, the button goes under it.
	mxStacked bool
	// c2Key is sonner's toast id (c2_toast.go): a toast pushed again
	// with the same id updates in place; c2Close is closeButton.
	c2Key   string
	c2Close bool
	// w4Body is a TTS download toast's custom content (w4_tts.go).
	w4Body *w4TtsDl
	// z2W is the toast's own style width (z2_toast.go); 0 is toastWidth.
	z2W float32
}

// sonner's icons (20×20, fill currentColor).
var (
	sonnerSuccess = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 20" fill="currentColor" height="20" width="20"><path fill-rule="evenodd" d="M10 18a8 8 0 100-16 8 8 0 000 16zm3.857-9.809a.75.75 0 00-1.214-.882l-3.483 4.79-1.88-1.88a.75.75 0 10-1.06 1.061l2.5 2.5a.75.75 0 001.137-.089l4-5.5z" clip-rule="evenodd"/></svg>`)
	sonnerError   = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 20" fill="currentColor" height="20" width="20"><path fill-rule="evenodd" d="M18 10a8 8 0 11-16 0 8 8 0 0116 0zm-8-5a.75.75 0 01.75.75v4.5a.75.75 0 01-1.5 0v-4.5A.75.75 0 0110 5zm0 10a1 1 0 100-2 1 1 0 000 2z" clip-rule="evenodd"/></svg>`)
)

// showToast is toast(s); showSuccess toast.success; showError toast.error.
func (a *App) showToast(s string)             { a.pushToast(toastPlain, s, "") }
func (a *App) showSuccess(title, desc string) { a.pushToast(toastSuccess, title, desc) }
func (a *App) showError(s string)             { a.pushToast(toastError, s, "") }

// pushToast pushes a toast and returns it. Callers set the rest on the
// result, never on a.toasts[0]: a push can go to the Settings window's
// stack (n4_swtoast.go), and a.toasts is the main one again by then.
func (a *App) pushToast(k toastKind, t, d string) *toastItem {
	a = a.artHost() // a dock App has no toaster of its own
	var it *toastItem
	if a.n4PushSettingsToast(func() { it = a.pushToast(k, t, d) }) {
		return it
	}
	a.toastSeq++
	it = &toastItem{id: a.toastSeq, kind: k, title: t, desc: d, left: toastLifetime}
	a.toasts = append([]*toastItem{it}, a.toasts...)
	return it
}

// estimate is a toast's height before it is laid out: one line each.
func (it *toastItem) estimate() float32 {
	h := float32(toastPadding*2 + 2 + toastTitleLH)
	if it.desc != "" {
		h += 2 + toastDescLH
	}
	if it.action != "" {
		h = mxToastEstimate(it)
	}
	return h
}

type (
	toastY       struct{}
	toastOpacity struct{}
	toastHeight  struct{}
	toastContent struct{}
)

// sonnerColors are the light --normal-* and description colors. Dark
// takes the theme's popover: sonner's pure black sat on the dark themes'
// grey like a hole cut in the window (Discord: Kotori0629).
func sonnerColors(p *theme.Palette) (bg, border, text, desc ui.Color) {
	if p.Dark {
		return p.Popover, p.Border, p.PopoverForeground, p.PopoverForeground.Alpha(0.82)
	}
	return ui.Hex("#ffffff"), ui.Hex("#ededed"), ui.Hex("#171717"), ui.Hex("#3f3f3f")
}

// toaster lays the toasts out as sonner's collapsed stack: the newest in
// front, the next two behind it 14px lower and 5% smaller each, at its
// height, their content hidden; hovering expands them into a list and
// holds their timers.
func (a *App) toaster(c *ui.Context, p *theme.Palette) {
	now := c.Now()
	if a.toastTick.IsZero() {
		a.toastTick = now
	}
	elapsed := now.Sub(a.toastTick)
	a.toastTick = now
	if len(a.toasts) == 0 {
		a.toastHover = false
		return
	}
	expanded := a.toastHover
	// Timers run while the stack is collapsed; a toast whose time is up is
	// removed, and unmounted 200ms after.
	kept := a.toasts[:0]
	var wake time.Duration = -1
	soon := func(d time.Duration) {
		if d > 0 && (wake < 0 || d < wake) {
			wake = d
		}
	}
	for _, it := range a.toasts {
		if it.removed.IsZero() {
			if !expanded {
				it.left -= elapsed
			}
			if it.left <= 0 {
				it.removed = now
			} else if !expanded {
				soon(it.left)
			}
		}
		if !it.removed.IsZero() {
			gone := now.Sub(it.removed)
			if gone >= toastUnmount {
				continue
			}
			soon(toastUnmount - gone)
		}
		kept = append(kept, it)
	}
	a.toasts = kept
	if wake >= 0 {
		c.After(wake)
	}
	if len(a.toasts) == 0 {
		a.toastHover = false
		return
	}
	bg, border, fg, descFg := sonnerColors(p)
	ww, _ := c.Size()
	front := a.toasts[0]
	frontH := front.h
	if frontH == 0 {
		frontH = front.estimate()
	}
	hover := false
	ui.Overlay(c, func() {
		list := ui.Box(c.Key("sonner-toaster")).Absolute().Left(ww/2 - toastWidth/2).Top(toastOffset).Width(toastWidth).Height(frontH).PassThrough()
		list.Children(func() {
			// sonner's z-index is toasts.length - index: the front toast
			// paints last, over the ones stacked behind it (sz_share.go).
			for i := len(a.toasts) - 1; i >= 0; i-- {
				it := a.toasts[i]
				before, live := szToastAbove(a.toasts, i) // the live toasts above, expanded
				own := it.h
				if own == 0 {
					own = it.estimate()
				}
				isFront := i == 0
				removed := !it.removed.IsZero()
				y, op, h, sc, content := float32(0), float32(1), own, float32(1), float32(1)
				move, fade := toastMove, toastMove
				switch {
				case removed && isFront:
					y, op, sc = -own*0.65, 0, 0.96
				case removed && expanded:
					y, op, sc = before+float32(live)*toastGap-own*0.65, 0, 0.96
				case removed:
					y, op, sc = own*0.35, 0, 0.94
					move, fade = 500*time.Millisecond, 150*time.Millisecond
				case expanded:
					y = before + float32(live)*toastGap
				case !isFront:
					y, h, sc, content = float32(i)*toastGap, frontH, 1-0.05*float32(i), 0
				}
				if i+1 > toastVisible {
					op = 0
				}
				t := ui.Column(c.Key(it.id)).Absolute().Top(0).Left(0).Width(z2ToastW(it))
				y, op = m1ToastSwipeHold(t, y, op) // m1_toast_swipe.go
				if it.h == 0 {
					// Mounting: lift in smoothly from above with a subtle scale settle.
					t.Jump(toastY{}, -own*0.85)
					t.Jump(toastOpacity{}, 0)
					t.Jump(toastHeight{}, h)
					t.Jump(toastContent{}, content)
					t.Jump(mpToastScale{}, 0.95)
				}
				reduce := c.Preferences().ReduceMotion
				switch {
				case reduce:
					y = t.Jump(toastY{}, y)
					h = t.Jump(toastHeight{}, h)
					sc = t.Jump(mpToastScale{}, sc)
					op = t.AnimateWith(toastOpacity{}, op, 120*time.Millisecond, hdcEaseOut)
					content = t.AnimateWith(toastContent{}, content, 120*time.Millisecond, hdcEaseOut)
				case removed:
					_ = move
					y = t.AnimateWith(toastY{}, y, toastUnmount, menuEase)
					op = t.AnimateWith(toastOpacity{}, op, min(fade, 170*time.Millisecond), menuEase)
					h = t.AnimateWith(toastHeight{}, h, toastUnmount, menuEase)
					content = t.AnimateWith(toastContent{}, content, 140*time.Millisecond, menuEase)
					sc = t.AnimateWith(mpToastScale{}, sc, toastUnmount, menuEase)
				default:
					y = t.Spring(toastY{}, y, mcSpringSoft)
					op = t.AnimateWith(toastOpacity{}, op, 180*time.Millisecond, hdcEaseOut)
					h = t.Spring(toastHeight{}, h, mcSpringSoft)
					content = t.AnimateWith(toastContent{}, content, 200*time.Millisecond, hdcEaseOut)
					sc = t.Spring(mpToastScale{}, sc, mcSpringSoft)
				}
				y, op = m1ToastSwipe(c, t, it, own, y, op)
				t.Height(max(0, h)).Padding(toastPadding).Radius(8).Background(bg).Border(1, border).
					Shadow(0, 4, 12, 0, ui.RGBA(0, 0, 0, 0.1)).Justify(ui.Center).
					TransformOrigin(0.5, 0.5).Scale(sc, sc).Translate(0, y).Opacity(min(max(op, 0), 1))
				if removed && !reduce {
					if blur := (1 - min(max(op, 0), 1)) * 1.2; blur > 0.1 {
						t.Blur(blur)
					}
				}
				if !removed && t.Hovered() {
					hover = true
				}
				t.Children(func() {
					defer a.c2ToastClose(c, p, it, fg, content, removed) // c2_toast.go
					if it.action != "" {
						mxToastGrid(c, it, fg, descFg, bg, content, removed)
						return
					}
					if w4ToastBody(c, p, it, fg, descFg, content) { // w4_tts.go
						return
					}
					row := ui.Row(c).Width(z2ToastW(it) - 2*toastPadding - 2).Gap(6).AlignItems(ui.Center).Opacity(content)
					row.Children(func() {
						if icon := toastIcon(it.kind); icon != nil {
							// [data-icon]: 16×16, margins -3 / 4; the 20px svg
							// overflows it from -1.
							ui.Box(c).Size(toastIconWidth, toastIconWidth).Shrink(0).Margin(0, 4, 0, -3).Children(func() {
								ui.Icon(c, icon).Size(20, 20).TextColor(fg).Absolute().Left(-1).Top(-2)
							})
						} else if it.kind == f2ToastLoading {
							ui.Box(c).Shrink(0).Margin(0, 4, 0, -3).Children(func() { f2ToastLoader(c, p.Dark) }) // f2_pl.go
						}
						col := ui.Column(c).Grow(1).Shrink(1).Gap(2)
						col.Children(func() {
							ui.Text(c, it.title).FontSize(toastFontSize).LineHeight(toastTitleLH / toastFontSize).FontWeight(500).TextColor(fg)
							if it.desc != "" {
								ui.Text(c, it.desc).FontSize(toastFontSize).LineHeight(toastDescLH / toastFontSize).TextColor(descFg)
							}
						})
						action, copyErr := it.action, it.action == "" && it.kind == toastError
						if copyErr { // T3Code's error toasts: the message, ready to paste into a report
							action = i18n.T("common.copyError", "Copy error")
						}
						if action != "" {
							// [data-button]: h-24 px-8 12px/500, radius 4, the
							// --normal-text background with --normal-bg text.
							ab := ui.ButtonBase(c).Height(24).Padding(0, 8).Radius(4).Background(fg).Shrink(0).
								Justify(ui.Center).AlignItems(ui.Center).Label(action)
							ab.Children(func() {
								ui.Text(c, action).FontSize(12).FontWeight(500).TextColor(bg).MaxLines(1)
							})
							if ab.Clicked() && !removed {
								if copyErr {
									c.WriteClipboard(strings.TrimSpace(it.title + "\n" + it.desc))
								}
								if it.onAction != nil {
									it.onAction()
								}
								it.removed = c.Now()
							}
						}
						if b := col.Bounds(); b.H > 0 {
							it.h = max(b.H, toastIconWidth) + toastPadding*2 + 2
						}
					})
				})
				if it.h == 0 {
					it.h = own
				}
			}
		})
	})
	a.toastHover = hover
}

func toastIcon(k toastKind) *ui.SVG {
	switch k {
	case toastSuccess:
		return sonnerSuccess
	case toastError:
		return sonnerError
	}
	return szToastIcon(k) // sz_pl.go: warning, info
}
