package app

import "slices"

// A new chat starts at its computer's own reasoning effort. This computer
// keeps its last choice in native-composer.json and publishes it as
// settings.ui.lastReasoningEffort; a remote chat starts at the level its
// host published, not this computer's (Discord: Alex). A level picked in a
// remote chat stays with that chat: it moves neither this computer's
// default nor the host's.

const cmpEffortUIKey = "lastReasoningEffort"

func cmpValidEffort(e string) bool { return slices.Contains(cmpEffortOrder, e) }

// cmpPublishEffort writes this computer's last effort into its own
// server's settings.ui: when it was picked here and the server hasn't
// taken it yet (effortUnsent), or when the server holds none.
//
// It must not answer another client's level with its own. Settings are read
// again after every write, so two clients that each insisted on theirs (this
// window, and the same Alma open in a browser, which keeps no
// native-composer.json and stands at medium) wrote over each other some 300
// times a second for as long as both were open (#680, postmortem 714).
func (a *App) cmpPublishEffort() {
	if a.rcRemote() || a.client == nil {
		return
	}
	if !a.cmp.prefsRead {
		a.cmpReadPrefs()
	}
	e := a.cmp.lastEffort
	if !cmpValidEffort(e) {
		return
	}
	ui, _ := a.settingsTree["ui"].(map[string]any)
	held, _ := ui[cmpEffortUIKey].(string)
	if held == e {
		a.cmp.effortUnsent = false
		return
	}
	if !a.cmp.effortUnsent && cmpValidEffort(held) {
		return
	}
	cl := a.client
	go func() {
		if cl.UpdateSettings(a.ctx, map[string]any{"ui": map[string]any{cmpEffortUIKey: e}}) != nil {
			return // still unsent: the next settings read tries again
		}
		a.update(func() {
			if a.cmp.lastEffort == e {
				a.cmp.effortUnsent = false
			}
		})
	}()
}

// rcTakeHostEffort is a remote chat's start level: the one its host
// published (an older host publishes none, and this computer's stays).
func (a *App) rcTakeHostEffort(hostUI map[string]any) {
	e, _ := hostUI[cmpEffortUIKey].(string)
	if !cmpValidEffort(e) {
		return
	}
	a.rc.hostEffort = e
	if a.cmp.prefsRead {
		a.cmp.lastEffort = e
	}
}
