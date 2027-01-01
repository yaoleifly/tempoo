package app

import (
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The palette's registry (palette_gen.go) carries i18n keys with English
// fallbacks; useCommandPaletteItems.ts resolves them with t() on every
// language change, and so does palLocalize: the translated label, and
// the keywords cmdk filters on (the item's keywords + its label, + the
// tab's label for a deep link).

var (
	palLang = "\x00" // the language the registry was last resolved in
	palText paletteTexts
)

// palT is the palette's strings in the current language.
func palT() *paletteTexts {
	palLocalize()
	return &palText
}

// palLocalize re-resolves the registry when the language changed. UI
// thread only.
func palLocalize() {
	l := i18n.Catalog()
	if l == palLang {
		return
	}
	palLang = l
	palText = paletteTextLoad()
	kw := func(base []string, extra ...string) []string {
		out := make([]string, 0, len(base)+len(extra))
		out = append(out, base...)
		return append(out, extra...)
	}
	for i := range paletteNav {
		it := &paletteNav[i]
		it.tr = i18n.T(it.labelKey, it.label)
		it.kw = kw(it.keywords, it.tr)
	}
	for i := range paletteActions {
		it := &paletteActions[i]
		it.tr = i18n.T(it.labelKey, it.label)
		it.kw = kw(it.keywords, it.tr)
	}
	for i := range paletteToggles {
		it := &paletteToggles[i]
		it.tr = i18n.T(it.labelKey, it.label)
		it.kw = kw(it.keywords, it.tr)
		it.cycleTr = nil
		if it.cycleKeys != nil {
			it.cycleTr = map[string]string{}
			for v, key := range it.cycleKeys {
				it.cycleTr[v] = i18n.T(key, it.cycleLabels[v])
			}
		}
	}
	for i := range paletteDeep {
		it := &paletteDeep[i]
		it.tr = i18n.T(it.labelKey, it.label)
		it.tabTr = i18n.T(it.tabKey, it.tabLabel)
		it.kw = kw(it.keywords, it.tr, it.tabTr)
	}
}

// palRetroThemes are useIsWin98Theme's base46 themes: the Minesweeper
// action and menu item exist only under them.
var palRetroThemes = map[string]bool{"win98": true, "winxp": true, "longhorn": true, "longhorn-dark": true, "qq2006": true}

// palRetro reports whether the active color scheme is a retro one
// (themeConfig.darkTheme in dark mode, else themeConfig.lightTheme).
func (a *App) palRetro(dark bool) bool {
	return a.retroName(dark) != ""
}

// palHooks are the actions whose windows or panels live in other areas
// of the native port (Quick Chat, Gallery, Live Coding, the capture
// window, Time clues, References, the Prompt Apps manager and runner,
// Minesweeper, Team). Keyed by the palette action id ("action:gallery")
// or the more-menu/tray/deep-link name ("open-team",
// "prompt-app:<id>"). The area that ports one registers it here; until
// then palRun shows a toast saying so.
var palHooks = map[string]func(a *App){}

// palOpenProjectFile opens a project file in the workspace dock's Files
// tab (ws.setActiveTab('files'); ws.selectFile(path); ws.setIsOpen(true)).
// The artifacts-panel area registers it.
var palOpenProjectFile func(a *App, path string)

// palRun runs the hook name, or says the feature is not native yet.
func (a *App) palRun(name, label string) {
	if fn := palHooks[name]; fn != nil {
		fn(a)
		return
	}
	// Stub: the feature's window is not ported to the native build yet.
	a.showToast(label + " opens in the Electron build for now")
}
