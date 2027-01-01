package app

// Settings → General → "Features to show" (X: @Ecc1esia_: 功能太多了, let us
// choose which to keep): a check for each optional feature. The unchecked
// ones are general.hiddenFeatures, their ids; empty, as it is until someone
// unchecks one, everything shows as before. The phones read the same list
// from the computer they are connected to (ios-native Settings/Features.swift,
// android-native settings/Features.kt), so an id never changes its meaning.
//
// Hiding a feature takes its button or row away and nothing else: its data
// stays, what runs keeps running, and its shortcut and ⌘K entry, where it
// has them, still open it. What is open or set at the moment (the dock's
// tab, a goal, a scheduled send, an optimize under way) stays until done.

import (
	"slices"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	hiddenFeaturesPath   = "general.hiddenFeatures"
	hiddenFeaturesAnchor = "settings-general-features"
)

// The ids in general.hiddenFeatures.
const (
	featBots       = "bots"
	featBoards     = "boards"
	featLegion     = "legion"
	featCrystal    = "crystal"
	featPromptApps = "promptApps"
	featGallery    = "gallery"
	featLiveCoding = "liveCoding"
	featCapture    = "capture"
	featTeam       = "team"
	featTimeClues  = "timeClues"
	featReferences = "references"
	featGoals      = "goals"
	featSchedule   = "scheduledSend"
	featOptimize   = "promptOptimize"
	featPermission = "permissionMode"
	featRunAction  = "runAction"
	featOpenEditor = "openInEditor"
	featSimulator  = "simulator"
	featGit        = "git"
	featTerminal   = "terminal"
	featBrowser    = "browser"
	featOutputs    = "outputs"
	featSideChat   = "sideChat"
	featQuota      = "quota"
)

type featItem struct{ id, key, label string }

type featGroup struct {
	key, title string
	items      []featItem
}

// featGroups are the checks, in groups by where the feature is seen.
var featGroups = []featGroup{
	{"settings.features.sidebar", "Sidebar", []featItem{
		{featBots, "settings.features.bots", "Bots & rooms"},
		{featBoards, "board.title", "Boards"},
		{featLegion, "legion.title", "Legion"},
		{featCrystal, "crystal.dockTitle", "Crystallization"},
		{featQuota, "sidebar.quota.title", "Quota left"},
	}},
	{"settings.features.more", "More menu", []featItem{
		{featPromptApps, "promptApps.title", "Prompt Apps"},
		{featGallery, "gallery.title", "Gallery"},
		{featLiveCoding, "liveCoding.title", "Live Coding"},
		{featCapture, "capture.title", "Capture Window"},
		{featTeam, "team.title", "Team"},
		{featTimeClues, "timeClues.title", "Time clues"},
		{featReferences, "references.scratch.title", "References"},
	}},
	{"settings.features.chat", "Chat", []featItem{
		{featGoals, "settings.features.goals", "Goals & loops"},
		{featSchedule, "chat.scheduledSend.title", "Scheduled send"},
		{featPermission, "herdr.permission.title", "Permission mode"},
		{featOptimize, "chat.optimizePrompt", "Optimize prompt"},
		{featRunAction, "chat.projectActions.run", "Run an action"},
		{featOpenEditor, "settings.features.openInEditor", "Open in editor"},
		{featSimulator, "settings.features.simulator", "Simulator"},
	}},
	{"settings.features.panel", "Side panel", []featItem{
		{featGit, "settings.features.git", "Changes & commit"},
		{featTerminal, "artifactsUi.tabTerminal", "Terminal"},
		{featBrowser, "artifactsUi.tabBrowser", "Browser"},
		{featOutputs, "outputs.files", "Outputs"},
		{featSideChat, "chat.sideChat.label", "Side chat"},
	}},
}

// artTabFeature is the feature a tab of the side panel belongs to. Files is
// where the panel starts, so it always shows; Subagents, Boards, Legion and
// Mentions come only when the chat has them.
var artTabFeature = map[string]string{
	artTabDiff:     featGit,
	artTabCommit:   featGit,
	artTabTerminal: featTerminal,
	artTabPreview:  featBrowser,
	artTabOutputs:  featOutputs,
	artTabSideChat: featSideChat,
}

// featHiddenIn reports whether id is in v, general.hiddenFeatures as the
// settings tree holds it.
func featHiddenIn(v any, id string) bool {
	switch v := v.(type) {
	case []any:
		for _, x := range v {
			if n, ok := x.(string); ok && n == id {
				return true
			}
		}
	case []string:
		return slices.Contains(v, id)
	}
	return false
}

// featHidden is this computer's list, a remote chat's window too: what the
// window shows is the choice of who sits at it.
func (a *App) featHidden() any {
	g, _ := a.rcRoot().localTree()["general"].(map[string]any)
	if v, ok := g["hiddenFeatures"]; ok && v != nil {
		return v
	}
	return tempooDefaultHiddenFeatures
}

// featOn reports whether the feature id is shown.
func (a *App) featOn(id string) bool { return !featHiddenIn(a.featHidden(), id) }

// featTabHidden reports whether the side panel leaves out the tab id: its
// feature is hidden and it is not what the open panel shows.
func (s *artState) featTabHidden(id string) bool {
	f := artTabFeature[id]
	return f != "" && !(s.open && s.tab == id) && featHiddenIn(s.featHidden, f)
}

// hiddenFeatures is the settings window's copy of the list, ids only.
func (s *settingsWindow) hiddenFeatures() []string {
	var out []string
	switch v := s.get(hiddenFeaturesPath).(type) {
	case []any:
		for _, x := range v {
			if n, ok := x.(string); ok {
				out = append(out, n)
			}
		}
	case []string:
		out = append(out, v...)
	}
	return out
}

// featHiddenCount is how many of the features this build has are hidden (a
// newer Alma's id in the list is kept, not counted).
func featHiddenCount(off []string) int {
	n := 0
	for _, g := range featGroups {
		for _, it := range g.items {
			if slices.Contains(off, it.id) {
				n++
			}
		}
	}
	return n
}

// featuresRow is the row: how many are hidden, which opens the checks.
func (a *App) featuresRow(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	T := i18n.T
	const fold = "features"
	if a2Anc.reveal && a2Anc.id == hiddenFeaturesAnchor {
		sAdvOpen[fold] = true
	}
	open := sAdvOpen[fold]
	off := s.hiddenFeatures()
	title := T("settings.features.title", "Features to show")
	spec := sRowSpec{title: title, reset: s.resetFor(hiddenFeaturesPath), control: func() {
		label := T("settings.features.all", "All")
		if n := featHiddenCount(off); n > 0 {
			label = T("settings.features.hidden", "{{count}} hidden", "count", n)
		}
		b := ui.ButtonBase(c.Key("features-toggle")).Height(26).Gap(sgIconX).Padding(0, sgIconX).Radius(radiusSm).
			AlignItems(ui.Center).Label(title + ", " + label)
		fg := p.MutedForeground
		if b.Hovered() || open {
			fg = p.Foreground
		}
		fg = fadeColor(b, fgKey{}, fg, hoverDuration)
		deg := float32(-90)
		if open {
			deg = 0
		}
		deg = b.AnimateWith(advChevKey{}, deg, hoverDuration, a2PulseEase)
		b.Children(func() {
			ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(fg)
			ui.Icon(c, siChevronDown).Size(13, 13).TextColor(fg).Rotate(deg)
		})
		if b.Clicked() || sTakeEnter() {
			sAdvOpen[fold] = !open
			c.Invalidate()
		}
	}}
	if open {
		spec.below = func() {
			ui.Row(c.Key("features")).Wrap().GapX(sgRowGapX).GapY(16).Padding(3.25, 0, 6.5, 0).AlignItems(ui.Start).Children(func() {
				for _, g := range featGroups {
					ui.Column(c.Key(g.key)).Width(150).Gap(sgStackY).Children(func() {
						ui.Text(c, T(g.key, g.title)).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.MutedForeground)
						for _, it := range g.items {
							if sCheckbox(c.Key("feature-"+it.id), p, T(it.key, it.label), !slices.Contains(off, it.id), false) {
								s.set(hiddenFeaturesPath, agentSkillsToggled(off, it.id))
							}
						}
					})
				}
			})
		}
	}
	a2Mark(c, p, hiddenFeaturesAnchor, sRowOf(c.Key(hiddenFeaturesPath), p, spec))
}
