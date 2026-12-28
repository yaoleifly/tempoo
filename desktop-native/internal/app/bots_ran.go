package app

import (
	"strings"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// What a bot runs on is said as "harness · model": "Claude Code · Opus 5.6",
// "Alma · Sonnet 5.6". The harness is the program that drives the model and
// has the tools. A room showed only who spoke, so which bot was which could
// not be told (X: @ycyc0421). A reply says what it was written with, stamped
// by the server (botran.go); a member says what its next turn runs on.

// almaHarness is every provider's harness but an ACP one's: Alma's own loop,
// by the name Legion gives it (lgAgent).
const almaHarness = "Alma"

// botHarness is the harness m runs in. An ACP provider is an agent of its
// own, by its name: "Claude Code (ACP)" is Claude Code.
func botHarness(m *api.Model) string {
	if m.ProviderType != "acp" {
		return almaHarness
	}
	if name := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(m.ProviderName), "(ACP)")); name != "" {
		return name
	}
	return m.ProviderID
}

// botRanLabel is the two together, beside bot's name: a harness of the same
// name is not said twice, so Alma on Alma's own loop reads "Alma  Opus 5.6".
func botRanLabel(bot, harness, model string) string {
	if harness == "" {
		return ""
	}
	if harness == bot {
		return model
	}
	if model == "" || model == harness {
		return harness
	}
	return harness + " · " + model
}

// botRunsOn is what a turn on key ("provider:model", or the bare id older
// bots were saved with) runs on; harness is "" while the model is not in the
// list, when nothing can be said about it. The chips ask on every frame, so
// no key is put together to compare.
func (a *App) botRunsOn(key string) (harness, model string) {
	if key == "" {
		return "", ""
	}
	pid, id, _ := strings.Cut(key, ":")
	var bare *api.Model
	n := 0
	for i := range a.models {
		m := &a.models[i]
		if m.ProviderID == pid && m.ID == id {
			return botHarness(m), m.DisplayName()
		}
		if m.ID == key {
			bare = m
			n++
		}
	}
	if n == 1 { // more than one provider has it: the server picks
		return botHarness(bare), bare.DisplayName()
	}
	return "", a.ux29ModelName(key)
}

// botRunsLabel is what b is set to run on: its model, else its chat's, else
// the default. A model picked in the chat itself shows in its composer.
func (a *App) botRunsLabel(b *api.BotProfile) string {
	key := ""
	if b.Model != nil {
		key = strings.TrimSpace(*b.Model)
	}
	if key == "" && b.DmThreadID != nil {
		if t := a.threadByID(*b.DmThreadID); t != nil {
			key = t.Model
		}
	}
	if key == "" {
		key = a.defaultModel
	}
	return a.botRuns(b.Name, key)
}

// botRuns is what a turn of bot's on key will run on. A model that is not on
// offer has no harness to name, only itself.
func (a *App) botRuns(bot, key string) string {
	harness, model := a.botRunsOn(key)
	if harness == "" {
		return model
	}
	return botRanLabel(bot, harness, model)
}

// botRoomRuns is what a member's next turn in the room runs on, beside its
// name.
func (a *App) botRoomRuns(room *api.BotRoom, m *api.BotRoomMember) string {
	key, _ := a.botRoomModelKey(room, m.BotID)
	return a.botRuns(m.Name, key)
}
