package app

// The image viewer's open motion, error toasts and locale date.
//
// LightboxWindow.tsx has no entrance animation of its own: in Electron
// the viewer is a new macOS window, which the system fades and zooms in.
// The in-window lightbox (cvTeamLightbox, used by the channel and as the
// chat's fallback) and the Lightbox window's image play that here: the
// backdrop fades in and the picture zooms from 95%, 200ms ease-out.

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const mxLbDuration = 200 * time.Millisecond

type mxLbKey struct{}

// mxLbEnter fades the in-window lightbox's root in and zooms its image
// area from 95%. The area has no layout on the first frame (its picture
// sizes itself from it), so that frame asks for another at once.
func mxLbEnter(c *ui.Context, root, area ui.Element, lb *cvTeamLightbox, ab ui.Rect) {
	if lb.mxEnter {
		root.Jump(mxLbKey{}, 0)
		lb.mxEnter = false
	}
	v := root.AnimateWith(mxLbKey{}, 1, mxLbDuration, twEaseOut)
	if v < 1 {
		sc := .95 + .05*v
		root.Opacity(v)
		area.TransformOrigin(.5, .5).Scale(sc, sc)
	}
	if ab.W <= 0 {
		c.After(time.Millisecond)
	}
}

// mxLbFailed is the in-window lightbox's copy (or save) failure toast.
func (a *App) mxLbFailed(isCopy bool) {
	a.mxGwLbFailed(isCopy) // the overlay paints over the main toaster
}

func mxLbFailText(isCopy bool) string {
	if isCopy {
		return i18n.T("share.copyFailed", "Failed to copy image")
	}
	return i18n.T("mx.saveImageFailed", "Failed to save image")
}

// mxLbState is the Lightbox window's: the open its image last zoomed in
// for, and the window's own toast stack.
type mxLbState struct {
	gen    int
	toasts []*toastItem
	tick   time.Time
	hover  bool
}

func (a *App) mxLb() *mxLbState { return pageState[mxLbState](&a.sw, "mx-lb") }

// mxGwLbEnter zooms the Lightbox window's image area in from 95% with a
// fade each time the window opens (or takes a new list of images).
func (a *App) mxGwLbEnter(c *ui.Context, area ui.Element, ab ui.Rect) {
	st, lb := a.mxLb(), &a.gw().lb
	if st.gen != lb.gen {
		st.gen = lb.gen
		area.Jump(mxLbKey{}, 0)
	}
	v := area.AnimateWith(mxLbKey{}, 1, mxLbDuration, twEaseOut)
	if v < 1 {
		sc := .95 + .05*v
		area.TransformOrigin(.5, .5).Opacity(v).Scale(sc, sc)
	}
	if ab.W <= 0 {
		c.After(time.Millisecond)
	}
}

// mxGwLbFailed shows a copy (or save) failure in the Lightbox window.
func (a *App) mxGwLbFailed(isCopy bool) {
	st := a.mxLb()
	a.toastSeq++
	st.toasts = append([]*toastItem{{id: a.toastSeq, kind: toastError, title: mxLbFailText(isCopy), left: toastLifetime}}, st.toasts...)
	if len(st.toasts) == 1 {
		st.tick = time.Time{}
	}
	if w := a.gw().lb.win; w != nil {
		w.Invalidate()
	}
}

// mxLbToaster draws the Lightbox window's (or the in-window overlay's)
// toasts with the main window's toaster, lending it this window's stack for the call.
func (a *App) mxLbToaster(c *ui.Context, p *theme.Palette) {
	st := a.mxLb()
	if len(st.toasts) == 0 {
		return
	}
	a.toasts, st.toasts = st.toasts, a.toasts
	a.toastTick, st.tick = st.tick, a.toastTick
	a.toastHover, st.hover = st.hover, a.toastHover
	a.toaster(c, p)
	a.toasts, st.toasts = st.toasts, a.toasts
	a.toastTick, st.tick = st.tick, a.toastTick
	a.toastHover, st.hover = st.hover, a.toastHover
}

// mxLocaleTimeLayout is toLocaleString()'s layout for the UI language:
// en-US "1/2/2006, 3:04:05 PM"; zh-CN and ja-JP "2006/1/2 15:04:05".
func mxLocaleTimeLayout() string {
	switch i18n.Language() {
	case "zh", "ja":
		return "2006/1/2 15:04:05"
	case "ko":
		return "2006. 1. 2. 15:04:05"
	}
	return "1/2/2006, 3:04:05 PM"
}
