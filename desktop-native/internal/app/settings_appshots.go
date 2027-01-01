package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// AppshotsSettings.tsx: the hero, the unsupported notice, and the Hotkey /
// Where it lands / Test it rows, driven by the Appshots service
// (as_service.go) in place of window.appshots.

func init() { settingsPages["appshots"] = (*App).settingsAppshots }

// asState is the page's own state, made fresh each time the Settings
// window opens (the component's mount).
type asState struct {
	mounted  bool
	warming  bool    // warmingDaemon: the prewarm ping is in flight
	pending  *string // the optimistic hotkey while setHotkey runs ("" = none)
	err      string
	errCode  string
	snap     asSnapshot // the last getState
	haveSnap bool
	rearmed  string // the stored hotkey the defensive re-arm last tried
}

// asHotkeys is HOTKEY_OPTIONS.
var asHotkeys = []struct{ value, label, hintKey string }{
	{"DoubleCommand", "⌘ + ⌘", "settings.appshots.hintDoubleCommand"},
	{"DoubleOption", "⌥ + ⌥", "settings.appshots.hintDoubleOption"},
	{"DoubleShift", "⇧ + ⇧", "settings.appshots.hintDoubleShift"},
}

func (a *App) settingsAppshots(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[asState](s, "appshots")
	T := g4T

	stored, _ := s.get("appshots.hotkey").(string)
	target := s.str("appshots.target")
	if target == "" {
		target = "current"
	}
	a.asSettingsMount(st)
	a.asSettingsRearm(st, stored)
	current := st.snap.hotkey
	if st.pending != nil {
		current = *st.pending
	}
	currentLabel := T("settings.appshots.none", "None")
	// The hotkey's description says what an appshot is and how to take one.
	desc := T("settings.appshots.hotkeyDesc", "Shows Alma the window in front.")
	for _, o := range asHotkeys {
		if o.value == current {
			currentLabel = n1AsHotkeyLabel(o.value, o.label)
			desc = T("settings.appshots.hotkeyHow", "{{what}} {{how}}", "what", desc, "how", T(o.hintKey, ""))
		}
	}
	if st.warming {
		desc = T("settings.appshots.warmingUp", "Starting the computer use helper…")
	}
	supported := st.snap.supported
	spin := st.warming || st.pending != nil

	sgStack(c, func() {
		sGroup(c, p, "", func() {
			if !supported {
				sRow(c.Key("as-needs"), p, T("settings.appshots.unsupportedTitle", "Permissions needed"), T("settings.appshots.unsupportedNotice", ""), func() {
					if sButton(c.Key("as-open-cu"), p, btnOutlineSm, T("settings.appshots.openComputerUse", "Open computer use"), false).Clicked() {
						a.openSettingsTab("computer-use", "")
					}
				})
			}
			hotkey := sRowSpec{title: T("settings.appshots.hotkey", "Hotkey"), desc: desc, control: func() {
				a.asHotkeyPick(c, p, st, current, currentLabel, target, supported, spin)
			}}
			if st.err != "" {
				hotkey.below = func() { a.asSettingsError(c, p, st) }
			}
			sRowOf(c.Key("as-hotkey-row"), p, hotkey)
			sRow(c.Key("as-target-row"), p, T("settings.appshots.whereItLands", "Add it to"), "", func() {
				if v, ok := s.rowSelect(c, p, "as-target", target, []selOpt{
					{"current", T("settings.appshots.currentThread", "Current chat")},
					{"new", T("settings.appshots.newThread", "New chat")},
				}); ok {
					var hk any
					if stored != "" {
						hk = stored
					}
					s.set("appshots", map[string]any{"hotkey": hk, "target": v})
				}
			})
			sRow(c.Key("as-test-row"), p, T("settings.appshots.testIt", "Try it"), T("settings.appshots.testItDesc", ""), func() {
				if sButton(c.Key("as-capture"), p, btnOutlineSm, T("settings.appshots.captureNow", "Capture now"), !supported).Clicked() && supported {
					go func() {
						if err := a.asCaptureNow(); err != nil {
							a.update(func() { st.err, st.errCode = d6ErrText(err), "" })
						}
					}()
				}
			})
		})
	})
}

// g4SelectTrigger is a SelectTrigger drawn alone, for a disabled Select
// (disabled:opacity-50, no list), with the optional Loader2 12
// opacity-60 spinner before the value.
func g4SelectTrigger(c *ui.Context, p *theme.Palette, label string, spin, disabled bool) ui.Element {
	return mgPick(c, p, "pick-off", pickOpt{label: label, spin: spin, disabled: disabled})
}

// asHotkeyPick is the hotkey row's picker.
func (a *App) asHotkeyPick(c *ui.Context, p *theme.Palette, st *asState, current, label, target string, supported, spin bool) {
	if !supported {
		g4SelectTrigger(c.Key("as-hotkey"), p, label, spin, true).MinWidth(160)
		return
	}
	opts := make([]selOpt, 0, len(asHotkeys)+1)
	for _, o := range asHotkeys {
		opts = append(opts, selOpt{o.value, n1AsHotkeyLabel(o.value, o.label)})
	}
	opts = append(opts, selOpt{"__none__", g4T("settings.appshots.none", "None")})
	val := current
	if val == "" {
		val = "__none__"
	}
	ui.Column(c).MinWidth(160).AlignItems(ui.Stretch).Children(func() {
		if v, ok := a.asHotkeySelect(c, p, val, opts, spin); ok && v != val {
			hk := ""
			if v != "__none__" {
				hk = v
			}
			a.asSettingsSetHotkey(st, hk, target)
		}
	})
}
