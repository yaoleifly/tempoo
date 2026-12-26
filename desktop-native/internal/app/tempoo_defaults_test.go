package app

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestTempooDefaultHiddenFeatures(t *testing.T) {
	// Fresh app with unset general.hiddenFeatures uses Tempoo's curated calm defaults.
	a := &App{settingsTree: map[string]any{"general": map[string]any{}}}
	for _, hidden := range []string{
		featBots, featCrystal, featBoards, featLegion,
		featPromptApps, featGallery, featLiveCoding, featCapture,
		featTeam, featTimeClues, featReferences,
		featGoals, featSchedule, featSimulator,
	} {
		if a.featOn(hidden) {
			t.Errorf("expected %q to be hidden by default", hidden)
		}
	}
	for _, kept := range []string{
		featGit, featTerminal, featBrowser, featOutputs,
		featSideChat, featOpenEditor, featRunAction, featOptimize,
	} {
		if !a.featOn(kept) {
			t.Errorf("expected core harness feature %q to remain enabled by default", kept)
		}
	}

	// Explicit empty slice overrides default and enables all features.
	a.settingsTree["general"].(map[string]any)["hiddenFeatures"] = []any{}
	if !a.featOn(featBots) || !a.featOn(featCrystal) {
		t.Fatal("explicit empty hiddenFeatures must re-enable all features")
	}

	// Settings window default matches tempooDefaultHiddenFeatures.
	s := &settingsWindow{}
	if got := s.hiddenFeatures(); !slices.Equal(got, tempooDefaultHiddenFeatures) {
		t.Fatalf("settingsWindow default hiddenFeatures = %v, want %v", got, tempooDefaultHiddenFeatures)
	}
}

func TestTempooOnboardingGateBypass(t *testing.T) {
	oldPath, oldAuto, oldPerm, oldGOOS := cvLocalPath, cvOnboardingAuto, pjPermAuto, pjPermGOOS
	local := filepath.Join(t.TempDir(), "local.json")
	cvLocalPath = func() string { return local }
	cvOnboardingAuto = func() bool { return true }
	pjPermAuto = func() bool { return true }
	pjPermGOOS = "darwin"
	cvLocal.mu.Lock()
	cvLocal.loaded, cvLocal.m = false, nil
	cvLocal.mu.Unlock()
	t.Cleanup(func() {
		cvLocalPath, cvOnboardingAuto, pjPermAuto, pjPermGOOS = oldPath, oldAuto, oldPerm, oldGOOS
		cvLocal.mu.Lock()
		cvLocal.loaded, cvLocal.m = false, nil
		cvLocal.mu.Unlock()
	})

	a := &App{settingsTree: map[string]any{}}
	a.cvOnboardingGate()

	if a.cvApp().onb.visible {
		t.Fatal("cinematic onboarding must not show on first launch")
	}
	if !a.cvApp().mainShown {
		t.Fatal("mainShown must be true immediately after onboarding gate")
	}
	if a.pj().perm.shown || !a.pj().perm.decided {
		t.Fatalf("first-launch permissions gate must be skipped (decided=%v, shown=%v)", a.pj().perm.decided, a.pj().perm.shown)
	}
	o, _ := a.settingsTree["onboarding"].(map[string]any)
	if !truthy(o["dismissed"]) || !truthy(o["permissionsDismissed"]) {
		t.Fatalf("expected dismissed & permissionsDismissed persisted, got %v", o)
	}
	if v, _ := cvLocalGet(cvLaunchedKey); v != "true" {
		t.Fatalf("expected %s=true, got %q", cvLaunchedKey, v)
	}
}

func TestTempooProvidersDefaultActiveAndFold(t *testing.T) {
	monk := provSideItem{kind: "predefined", id: "monk", label: "Monk"}
	openai := provSideItem{kind: "predefined", id: "openai", label: "OpenAI"}
	anthropic := provSideItem{kind: "predefined", id: "anthropic", label: "Anthropic", inst: &api.ProvConfig{ID: "anthropic", Enabled: true}}
	custom := provSideItem{kind: "custom", id: "my-gw", label: "My Gateway", inst: &api.ProvConfig{ID: "my-gw", Enabled: false}}

	// None enabled → defaults to monk.
	if got := provDefaultActive([]provSideItem{monk, openai}); got != "monk" {
		t.Fatalf("provDefaultActive(none enabled) = %q, want monk", got)
	}
	// Enabled provider wins when loaded.
	if got := provDefaultActive([]provSideItem{anthropic, monk, openai}); got != "anthropic" {
		t.Fatalf("provDefaultActive(anthropic enabled) = %q, want anthropic", got)
	}

	// Empty search partitions Monk + enabled + custom into primary; inactive built-ins into others.
	primary, others := provPartitionSidebar([]provSideItem{anthropic, monk, custom, openai}, "")
	if len(primary) != 3 || len(others) != 1 || others[0].id != "openai" {
		t.Fatalf("partition(empty): primary=%d others=%d", len(primary), len(others))
	}

	// Active search flattens everything into primary so results are immediately visible.
	primary, others = provPartitionSidebar([]provSideItem{monk, openai}, "open")
	if len(primary) != 2 || len(others) != 0 {
		t.Fatalf("partition(search): primary=%d others=%d", len(primary), len(others))
	}

	// Auto-open triggers once when selecting an inactive built-in, and manual collapse stays collapsed.
	gemini := provSideItem{kind: "predefined", id: "gemini", label: "Google Gemini"}
	st := &provState{active: "openai"}
	provSyncOthersAutoOpen(st, []provSideItem{openai, gemini})
	if !st.othersOpen || st.othersAutoFor != "openai" {
		t.Fatalf("expected auto-open for openai, got open=%v autoFor=%q", st.othersOpen, st.othersAutoFor)
	}
	st.othersOpen = false
	provSyncOthersAutoOpen(st, []provSideItem{openai, gemini})
	if st.othersOpen {
		t.Fatal("manual collapse must not snap back open on subsequent frames")
	}
	st.active = "gemini"
	provSyncOthersAutoOpen(st, []provSideItem{openai, gemini})
	if !st.othersOpen || st.othersAutoFor != "gemini" {
		t.Fatalf("expected auto-open on switching to gemini, got open=%v autoFor=%q", st.othersOpen, st.othersAutoFor)
	}
	st.active = "monk"
	provSyncOthersAutoOpen(st, []provSideItem{openai, gemini})
	if st.othersAutoFor != "" {
		t.Fatalf("expected othersAutoFor cleared when active is primary, got %q", st.othersAutoFor)
	}
}

func TestTempooSidebarAlmaCardAndSuggestionsDefaults(t *testing.T) {
	if sidebarAlmaCardOn(nil, true) {
		t.Fatal("sidebarAlmaCardOn must default to false when unset")
	}
	if !sidebarAlmaCardOn(true, false) {
		t.Fatal("sidebarAlmaCardOn must honor explicit true")
	}
	if sidebarAlmaCardOn(false, true) {
		t.Fatal("sidebarAlmaCardOn must honor explicit false")
	}

	a := &App{settingsTree: map[string]any{}}
	if truthy(a.settingAt("chat.showNewChatSuggestions")) {
		t.Fatal("chat.showNewChatSuggestions must default to false")
	}
	if truthy(settingsDefaults["chat.showNewChatSuggestions"]) {
		t.Fatal("settingsDefaults[chat.showNewChatSuggestions] must be false")
	}
}

func TestTempooSettingsNavGroupsBijectionAndFold(t *testing.T) {
	seen := map[string]int{}
	for _, g := range settingsNavGroups {
		for _, id := range g.ids {
			seen[id]++
		}
	}
	for _, tab := range settingsTabs {
		if seen[tab.id] != 1 {
			t.Errorf("section %q appears %d times in settingsNavGroups, want 1", tab.id, seen[tab.id])
		}
		delete(seen, tab.id)
	}
	for id := range seen {
		t.Errorf("unknown section %q in settingsNavGroups", id)
	}
	for _, id := range []string{"channels", "mobileRelay", "whisper"} {
		if !settingsTabFolded(id) {
			t.Errorf("expected %q to be folded under More", id)
		}
	}
	if settingsTabFolded("providers") {
		t.Fatal("providers must remain unfolded in primary settings nav")
	}
}
