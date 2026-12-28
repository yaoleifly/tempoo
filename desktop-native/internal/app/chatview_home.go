package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// cvNoModelCTA is the home screen's guidance when no model is usable
// (Main.tsx's hasNoProviders block); a thread's composer has a line for it
// (cmpNoModelHint). Providers are refetched whenever the model list changes
// (a provider was added or removed), the stand-in for useProviders' SWR
// revalidation, and when a provider change was seen on the socket.
func (a *App) cvNoModelCTA(c *ui.Context, p *theme.Palette) {
	if a.client == nil || a.routed != "" {
		return // a secondary split pane gets the composer hint only
	}
	a.cvProvCheck()
	a.cvNoModelGuide(c, p)
}

// cvProvCheck refreshes the provider list when the model list changed or
// providers may have changed, so the guidance knows whether to offer
// connecting a provider or enabling a model.
func (a *App) cvProvCheck() {
	cl := a.client
	if cl == nil {
		return
	}
	if a.cv.provChecked && a.cv.provModels == len(a.models) && !a.cv.provDirty {
		return
	}
	a.cv.provChecked, a.cv.provModels, a.cv.provDirty = true, len(a.models), false
	go func() {
		ps, err := cl.Providers(a.ctx)
		a.update(func() {
			if err == nil {
				a.cv.provNone = len(ps) == 0
			}
			a.cv.provKnown = true
		})
	}()
}

// cvNoModel reports whether there is no usable model: the model list has
// loaded empty, or there are no providers at all.
func (a *App) cvNoModel() bool {
	if len(a.models) > 0 {
		return false
	}
	return a.modelsLoaded || (a.cv.provKnown && a.cv.provNone)
}

// cvNoModelGuide is the one-step setup card when there are no providers, or a card
// pointing at Settings → Providers when providers exist but no model is
// enabled.
func (a *App) cvNoModelGuide(c *ui.Context, p *theme.Palette) {
	if !a.cvNoModel() || !a.cv.provKnown {
		return
	}
	if a.cv.provNone {
		a.frQuickSetup(c, p) // fr_quicksetup.go: connect a model in one step
		return
	}
	a.frQuickSetupEnable(c, p)
}
