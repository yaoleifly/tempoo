package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The pieces the Secrets and Data sections share: the app's own Dialog
// (src/components/ui/dialog.tsx), Radix's AlertDialog, the shadcn Input
// and a Sonner toaster of the Settings window's own.

// ---- Dialog ----

type dataSDlgKey struct{}

// dataSDlgColors are dialog.tsx's panel colors: bg-white text-gray-800
// border-gray-200/60, dark:bg-neutral-800 text-gray-100
// border-neutral-700/50; the title text-gray-700 / dark:text-gray-200 and
// the description text-gray-500 / dark:text-gray-400.
func dataSDlgColors(p *theme.Palette) (bg, border, fg, title, desc ui.Color) {
	if p.Dark {
		return ui.Hex("#262626"), ui.Hex("#404040").Alpha(0.5), ui.Hex("#f3f4f6"), ui.Hex("#e5e7eb"), ui.Hex("#99a1af")
	}
	return ui.Hex("#ffffff"), ui.Hex("#e5e7eb").Alpha(0.6), ui.Hex("#1e2939"), ui.Hex("#364153"), ui.Hex("#6a7282")
}

// dataSDialog is DialogContent with DialogHeader (px-5 pt-5 pb-3,
// space-y-1.5), the body and DialogFooter (px-5 pb-5 pt-3, space-x-2,
// justify-end): a w px wide rounded-xl shadow-2xl panel centred over a
// bg-black/30 backdrop-blur-[3px] backdrop, both fading in over 200ms as
// the panel grows from scale-95. The backdrop and Escape close it. The
// window's own Escape is held off by the key's select state.
func (a *App) dataSDialog(c *ui.Context, p *theme.Palette, key string, pres *presence, open bool, w float32,
	title, desc string, onClose func(), body, footer func()) {
	a.sw.selState(key).open = open
	if !pres.shown(open) {
		return
	}
	bg, border, fg, _, dfg := dataSDlgColors(p)
	ui.Overlay(c, func() {
		root := ui.Box(c.Key(key)).Absolute().Left(0).Top(0).Right(0).Bottom(0).Modal()
		v := pres.progress(root, open, dialogDuration, cssEaseOut)
		if open && root.OverlayShortcut(0, ui.KeyEscape) {
			onClose()
		}
		root.Children(func() {
			back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
			dnFrostFade(back, v, 3, ui.RGBA(0, 0, 0, 0.3)) // dn_modal.go: the panel fades, not the root
			if back.Clicked() && open {
				onClose()
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Justify(ui.Center).AlignItems(ui.Center).PassThrough().Children(func() {
				_, wh := c.Size()
				panel := ui.Column(c).Width(w).MaxHeight(wh*0.9).Radius(12.125).Border(1, border).Background(bg).Clip().
					TextColor(fg).TransformOrigin(0.5, 0.5)
				if p.Dark {
					panel.Shadow(n1DlgShadow(p.Dark))
				} else {
					panel.Shadow(n1DlgShadow(p.Dark))
				}
				pres.dialogPanel(panel, open)
				panel.Children(func() {
					ui.Column(c).Padding(sgDialogPad, sgDialogPad, sgDialogGap, sgDialogPad).Gap(sgStep4).Shrink(0).Children(func() {
						sDlgTitle(c, p, title)
						if desc != "" {
							ui.Text(c, desc).FontSize(textSm).LineHeight(lhSm).TextColor(dfg)
						}
					})
					body()
					ui.Row(c).Padding(sgDialogGap, sgDialogPad, sgDialogPad, sgDialogPad).Gap(sgStep6).Justify(ui.End).Shrink(0).Children(footer)
				})
			})
		})
	})
}

// dataSDlgLabel is a dialog field's label text-sm font-medium (its color
// inherited from the panel), with index.css's caption margin (which, with the field's space-y, sets the label off by 9.75).
func dataSDlgLabel(c *ui.Context, p *theme.Palette, s string) ui.Element {
	_, _, fg, _, _ := dataSDlgColors(p)
	return ui.Text(c, s).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(fg).Margin(0, 0, sgStep4, 0)
}

// ---- AlertDialog ----

// dataSAlert is the shadcn AlertDialog with a cancel and a destructive
// outline action: a max-w-lg p-6 gap-4 bg-background panel with sm
// corners over bg-black/50, fading and zooming in from 95% over 200ms.
// It reports whether the action was clicked.
func (a *App) dataSAlert(c *ui.Context, p *theme.Palette, key string, pres *presence, open bool,
	title, body, cancel, action string, onClose func()) bool {
	a.sw.selState(key).open = open
	if !pres.shown(open) {
		return false
	}
	acted := false
	ui.Overlay(c, func() {
		root := ui.Box(c.Key(key)).Absolute().Left(0).Top(0).Right(0).Bottom(0).Modal()
		v := pres.progress(root, open, dialogDuration, cssEaseOut)
		if v < 1 {
			root.Opacity(v)
		}
		if open && root.OverlayShortcut(0, ui.KeyEscape) {
			onClose()
		}
		root.Children(func() {
			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(lightScrim(ui.RGBA(0, 0, 0, 0.5)))
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Justify(ui.Center).AlignItems(ui.Center).PassThrough().Children(func() {
				// Radix centres it with top-50% translate-y-[-50%]: it is laid
				// out half its height lower than the flex centre puts it.
				panel := ui.Column(c.Key("panel"))
				panel.SnapLifted(panel.LayoutBounds().H/2).Width(416).Padding(sgDialogPad).Gap(sgDialogGap).Radius(sgRadius).Border(1, p.Border).Background(p.Background).
					Shadow(n1DlgShadow(p.Dark)).TransformOrigin(0.5, 0.5)
				pres.dialogPanel(panel, open)
				panel.Children(func() {
					ui.Column(c).Gap(sgStep6).Children(func() {
						ui.Text(c, title).FontSize(swTitleSize).FontWeight(600).LineHeight(swTitleLH / swTitleSize).TextColor(p.Foreground)
						ui.Text(c, body).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
					})
					ui.Row(c).Gap(sgStep6).Justify(ui.End).Children(func() {
						if sButton(c, p, btnOutline, cancel, false).Clicked() && open {
							onClose()
						}
						if dataSDestructiveButton(c, p, action).Clicked() && open {
							acted = true
						}
					})
				})
			})
		})
	})
	return acted
}

// dataSDestructiveButton is a dialog's delete button: the destructive
// fill, as every dialog's confirming destructive action (mgBtn).
func dataSDestructiveButton(c *ui.Context, p *theme.Palette, label string) ui.Element {
	return mgBtn(c, p, btnOpt{V: btnDestructive, Label: label})
}

// ---- Input ----

// dataSInput is the shadcn Input at the density: h-9 (29.25), px-3,
// 6px corners, border-input, shadow-xs, placeholder:text-muted-
// foreground/60; focused, border-ring with the 3px ring/50 ring inset.
func dataSInput(c *ui.Context, p *theme.Palette, key string, v *string, placeholder string, fg ui.Color) ui.Element {
	in := ui.TextInputBase(c.Key(key), v).Placeholder(placeholder).PlaceholderColor(p.MutedForeground.Alpha(0.6)).
		TextColor(fg).FontSize(textSm).LineHeight(lhSm).Height(swControlH).Padding(0, sgStep10).Radius(6.125).
		Border(1, p.Input)
	if p.Dark {
		in.Background(p.Input.Alpha(0.3))
	} else {
		in.Background(ui.Transparent)
	}
	if in.Focused() {
		in.BorderColor(p.Ring)
	}
	mpRing(in, p, in.Focused()) // mp_settings.go: the border snaps, the ring fades
	return in
}

// ---- Toasts ----

// dataSToastState is the Settings window's own Sonner stack: toast.*
// calls from its sections show in it, as the renderer's Toaster in the
// settings window does.
type dataSToastState struct {
	toasts []*toastItem
	tick   time.Time
	hover  bool
}

func (a *App) dataSToast(k toastKind, title string) {
	st := pageState[dataSToastState](&a.sw, "dataS-toasts")
	a.toastSeq++
	st.toasts = append([]*toastItem{{id: a.toastSeq, kind: k, title: title, left: toastLifetime}}, st.toasts...)
	if len(st.toasts) == 1 {
		st.tick = time.Time{} // the clock starts with the first toast
	}
}

// dataSToaster draws the window's stack with the main window's toaster,
// lending it this window's toasts for the call.
func (a *App) dataSToaster(c *ui.Context, p *theme.Palette) {
	st := pageState[dataSToastState](&a.sw, "dataS-toasts")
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
