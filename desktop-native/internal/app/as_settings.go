package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The AppshotsSettings component's logic around the service: mount
// (refresh + prewarm), the optimistic setHotkey, the defensive re-arm,
// and the error line with its Accessibility link.

var asAXRe = lazyre.New(`(?i)accessibility`)

// asSettingsMount is the mount effect: read the state now, and prewarm
// the helper (warmingUp) so the first pick does not pay its cold start.
func (a *App) asSettingsMount(st *asState) {
	if st.mounted {
		return
	}
	st.mounted = true
	st.warming = true
	st.snap, st.haveSnap = a.asSvc().state(), true
	if st.snap.err != nil && st.snap.err.message != "" {
		st.err, st.errCode = st.snap.err.message, st.snap.err.code
	}
	go func() {
		ok, msg := a.asPrewarm()
		a.update(func() {
			st.snap = a.asSvc().state()
			if st.snap.err != nil && st.snap.err.message != "" && st.err == "" {
				st.err, st.errCode = st.snap.err.message, st.snap.err.code
			}
			if !ok && msg != "" && msg != "unsupported_platform" {
				st.err, st.errCode = g4T("settings.appshots.helperUnreachable", "Computer Use helper unreachable: {{error}}", "error", msg), ""
			}
			st.warming = false
		})
	}()
}

// asSettingsRearm: a stored hotkey the live state does not know (the
// startup restore failed) is re-armed once the helper is warm.
func (a *App) asSettingsRearm(st *asState, stored string) {
	if st.warming || !st.haveSnap || stored == "" || st.pending != nil || !st.snap.supported ||
		st.snap.hotkey == stored || st.rearmed == stored {
		return
	}
	st.rearmed = stored
	go func() {
		snap := a.asSetHotkey(stored)
		a.update(func() { st.snap = snap })
	}()
}

// asSettingsSetHotkey is setHotkey: the label flips at once, the intent
// is saved to settings, then the daemon answers.
func (a *App) asSettingsSetHotkey(st *asState, hk, target string) {
	pend := hk
	st.pending = &pend
	st.err, st.errCode = "", ""
	var v any
	if hk != "" {
		v = hk
	}
	a.sw.set("appshots", map[string]any{"hotkey": v, "target": target})
	go func() {
		snap := a.asSetHotkey(hk)
		a.update(func() {
			st.snap = snap
			if snap.err != nil && snap.err.message != "" {
				st.err, st.errCode = snap.err.message, snap.err.code
			}
			st.pending = nil
		})
	}()
}

// asHotkeySelect is the enabled hotkey Select, with the Loader2 spinner
// before the value while warming or pending.
func (a *App) asHotkeySelect(c *ui.Context, p *theme.Palette, val string, opts []selOpt, spin bool) (string, bool) {
	a.sw.selState("as-hotkey").spin = spin
	return a.sw.sSelect(c, p, "as-hotkey", val, opts)
}

// asSettingsError is the error line: text-xs text-destructive, flex
// items-center gap-2 flex-wrap, with the Open Accessibility settings link
// (variant link, h-auto p-0 text-xs) when the hotkey needs AX.
func (a *App) asSettingsError(c *ui.Context, p *theme.Palette, st *asState) {
	ui.Row(c).Gap(6.5).AlignItems(ui.Center).Wrap().Children(func() {
		g4Xs(c, st.err, p.Destructive)
		code := st.errCode
		if code == "" && st.snap.err != nil {
			code = st.snap.err.code
		}
		if code == "ax_not_granted" || asAXRe.MatchString(st.err) {
			b := g4Btn(c.Key("as-ax"), p, g4B{v: g4LinkBtn, sm: true, h: 13, px: 0.001, fs: textXs,
				label: g4T("settings.appshots.openAccessibilitySettings", "Open Accessibility settings")})
			if b.Clicked() {
				openExternal(permPrivacyPaneURL("Privacy_Accessibility"))
			}
		}
	})
}
