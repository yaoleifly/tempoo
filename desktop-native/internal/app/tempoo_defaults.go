package app

import "strings"

// tempooDefaultHiddenFeatures lists Alma-era consumer and experimental feature
// IDs hidden by default in Tempoo when general.hiddenFeatures has not been set.
// Every feature stays functional via ⌘K and 1-click toggleable under
// Settings → General → Features to show.
var tempooDefaultHiddenFeatures = []string{
	featBots,
	featCrystal,
	featBoards,
	featLegion,
	featPromptApps,
	featGallery,
	featLiveCoding,
	featCapture,
	featTeam,
	featTimeClues,
	featReferences,
	featGoals,
	featSchedule,
	featSimulator,
}

func tempooDefaultHiddenFeaturesAny() []any {
	out := make([]any, len(tempooDefaultHiddenFeatures))
	for i, id := range tempooDefaultHiddenFeatures {
		out[i] = id
	}
	return out
}

// provDefaultActive selects the initial active provider in Settings → Providers:
// the first enabled provider if any, otherwise "monk".
func provDefaultActive(items []provSideItem) string {
	for _, it := range items {
		if it.inst != nil && it.inst.Enabled {
			return it.id
		}
	}
	return "monk"
}

// provPartitionSidebar splits the provider sidebar list into primary items
// (Monk, any enabled provider, and any configured custom/ACP/plugin provider)
// and inactive non-Monk built-ins folded under "Other providers".
// When a search query is active, all matching items stay flat in primary.
func provPartitionSidebar(items []provSideItem, search string) (primary, others []provSideItem) {
	if strings.TrimSpace(search) != "" {
		return items, nil
	}
	for _, it := range items {
		if it.id == "monk" || (it.inst != nil && it.inst.Enabled) || it.kind != "predefined" {
			primary = append(primary, it)
		} else {
			others = append(others, it)
		}
	}
	return primary, others
}

// provSyncOthersAutoOpen auto-expands the "Other providers" drawer once when
// st.active switches to an item inside others (e.g. via deep link or after
// clearing search), without overriding manual collapse on subsequent frames.
func provSyncOthersAutoOpen(st *provState, others []provSideItem) {
	inOthers := false
	for _, it := range others {
		if st.active == it.id {
			inOthers = true
			break
		}
	}
	if !inOthers {
		st.othersAutoFor = ""
		return
	}
	if st.active != st.othersAutoFor {
		st.othersOpen = true
		st.othersAutoFor = st.active
	}
}
