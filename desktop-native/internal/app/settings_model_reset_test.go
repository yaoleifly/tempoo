package app

import (
	"fmt"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// modelResetHarness opens a settings tab over one provider with two
// models, the tool model p1:gpt-5-mini picked by hand.
func modelResetHarness(t *testing.T, tab string, extra map[string]any) *settingsHarness {
	t.Helper()
	sAdvOpen = map[string]bool{tab: true} // the live translation model is under Advanced
	t.Cleanup(func() { sAdvOpen = map[string]bool{} })
	sh := newSettingsHarnessWith(t, tab, 2400, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/api/providers":
			w.Write([]byte(`[{"id":"p1","name":"OpenAI","type":"openai","enabled":true,"apiKey":"sk-test"}]`))
			return true
		case "/api/providers/p1/models":
			w.Write([]byte(`{"models":[{"id":"gpt-5-mini","name":"GPT-5 Mini"},{"id":"gpt-5-nano","name":"GPT-5 Nano"}]}`))
			return true
		}
		return false
	})
	tree := map[string]any{
		"general":   map[string]any{"theme": "light"},
		"toolModel": map[string]any{"model": "p1:gpt-5-mini"},
	}
	for k, v := range extra {
		tree[k] = v
	}
	sh.a.settingsTree = tree
	sh.a.toolModel, sh.a.toolModelKnown = "p1:gpt-5-mini", true // the server's answer names the one picked
	sh.a.sw.begin(sh.a.settingsTree)
	sh.frames(40)
	return sh
}

// lastPut is group's value in the last save.
func lastPut(sh *settingsHarness, group string) map[string]any {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if len(sh.puts) == 0 {
		return nil
	}
	m, _ := sh.puts[len(sh.puts)-1][group].(map[string]any)
	return m
}

func clickRect(sh *settingsHarness, r ui.Rect) { sh.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2) }

// A tool model picked by hand shows ↺ on its row, which goes back to the
// model Alma picks itself (X: @0x0000001b). The model just cleared is not
// shown on as the detected one.
func TestToolModelReset(t *testing.T) {
	sh := modelResetHarness(t, "general", nil)
	r, ok := resetNear(sh, "Tool Model")
	if !ok {
		t.Fatalf("no reset on a tool model picked by hand: %q", sh.tt.Texts())
	}
	clickRect(sh, r)
	sh.waitPut(t, 1)
	sh.frames(5)
	tm := lastPut(sh, "toolModel")
	if v, has := tm["model"]; !has || v != nil {
		t.Fatalf("saved toolModel = %v, want model null", tm)
	}
	if _, ok := resetNear(sh, "Tool Model"); ok {
		t.Error("the reset stayed after going back to automatic")
	}
	if sh.tt.HasText("gpt-5-mini") {
		t.Errorf("the cleared model is still shown: %q", sh.tt.Texts())
	}
	// The settings load after the save brings the detected one.
	sh.a.toolModel, sh.a.toolModelKnown = "p1:gpt-5-nano", true
	sh.a.sw.win = nil
	sh.frames(5)
	if !sh.tt.HasText("gpt-5-nano") || !sh.tt.HasText("(Auto)") {
		t.Errorf("the detected model is not shown: %q", sh.tt.Texts())
	}
	if _, ok := resetNear(sh, "Tool Model"); ok {
		t.Error("the detected model has a reset")
	}
}

// The first row of the list does the same, and says what it does.
func TestToolModelListPicksAutomatically(t *testing.T) {
	sh := modelResetHarness(t, "general", nil)
	sh.click(t, "gpt-5-mini")
	sh.frames(20)
	if sh.tt.HasText("Use Default Tool Model") {
		t.Error("the tool model's own list offers the default tool model")
	}
	sh.click(t, "Pick automatically")
	sh.waitPut(t, 1)
	if v, has := lastPut(sh, "toolModel")["model"]; !has || v != nil {
		t.Fatalf("saved model = %v (%v), want null", v, has)
	}
	if sh.a.toolModel != "" {
		t.Errorf("toolModel = %q after clearing it", sh.a.toolModel)
	}
}

// The models that fall back to the tool model have the ↺ too; clearing
// one leaves the tool model alone.
func TestFallbackModelResets(t *testing.T) {
	for _, tc := range []struct {
		tab, title, group, key string
		value                  map[string]any
	}{
		{"chat", "Skill Model", "chat", "skillModel", map[string]any{"defaultSkillSelection": "auto", "skillModel": "p1:gpt-5-nano"}},
		{"chat", "Live translation model", "liveTranslation", "model", map[string]any{"mode": "translated", "model": "p1:gpt-5-nano"}},
		{"memory", "Memory Tool Model", "memory", "toolModel", map[string]any{"enabled": true, "toolModel": "p1:gpt-5-nano"}},
	} {
		t.Run(tc.group+"."+tc.key, func(t *testing.T) {
			sh := modelResetHarness(t, tc.tab, map[string]any{tc.group: tc.value})
			r, ok := resetNear(sh, tc.title)
			if !ok {
				t.Fatalf("no reset on %s: %q", tc.title, sh.tt.Texts())
			}
			clickRect(sh, r)
			sh.waitPut(t, 1)
			sh.frames(5)
			if v, has := lastPut(sh, tc.group)[tc.key]; !has || v != "" {
				t.Fatalf("saved %s.%s = %v (%v), want \"\"", tc.group, tc.key, v, has)
			}
			if _, ok := resetNear(sh, tc.title); ok {
				t.Error("the reset stayed after clearing")
			}
			if sh.a.toolModel != "p1:gpt-5-mini" || sh.a.sw.str(toolModelPath) != "p1:gpt-5-mini" {
				t.Errorf("the tool model changed too: %q, %q", sh.a.toolModel, sh.a.sw.str(toolModelPath))
			}
		})
	}
}

// A provider's name in the list folds its models, in the setting the
// composer's picker uses too; a search shows them all the same (X:
// @0x0000001b).
func TestToolModelListFoldsProviders(t *testing.T) {
	sh := modelResetHarness(t, "general", nil)
	sh.click(t, "gpt-5-mini")
	sh.frames(20)
	if !sh.tt.HasText("gpt-5-nano") {
		t.Fatalf("the list does not show the provider's models: %q", sh.tt.Texts())
	}
	sh.click(t, "OpenAI")
	sh.waitPut(t, 1)
	sh.frames(20)
	sh.mu.Lock()
	saved := fmt.Sprint(sh.puts[len(sh.puts)-1]["collapsedModelProviders"])
	sh.mu.Unlock()
	if saved != "[p1]" {
		t.Errorf("saved collapsedModelProviders = %s, want [p1]", saved)
	}
	if sh.tt.HasText("gpt-5-nano") || !sh.tt.HasText("OpenAI") || !sh.a.sw.toolPick.open {
		t.Fatalf("folding OpenAI left: %q (open %v)", sh.tt.Texts(), sh.a.sw.toolPick.open)
	}
	// Typing goes on in the search field and finds the folded model.
	sh.tt.Type("nano")
	sh.frames(20)
	if !sh.tt.HasText("gpt-5-nano") {
		t.Fatalf("a search does not find a folded provider's model: %q", sh.tt.Texts())
	}
	sh.a.sw.toolPick.search = ""
	sh.frames(20)
	if sh.tt.HasText("gpt-5-nano") {
		t.Error("the provider unfolded after a search")
	}
	sh.click(t, "OpenAI")
	sh.waitPut(t, 2)
	sh.frames(20)
	if !sh.tt.HasText("gpt-5-nano") {
		t.Fatalf("a second click does not bring the models back: %q", sh.tt.Texts())
	}
	if len(sh.a.collapsedProv) != 0 {
		t.Errorf("still folded: %v", sh.a.collapsedProv)
	}
}

// Shots of the picker's row and its list, for looking at: set
// ALMA_SETTINGS_SHOTS to a folder.
func TestToolModelResetShots(t *testing.T) {
	dir := os.Getenv("ALMA_SETTINGS_SHOTS")
	if dir == "" {
		t.Skip("ALMA_SETTINGS_SHOTS not set")
	}
	sh := modelResetHarness(t, "general", nil)
	sh.tt.SetScale(2)
	for _, dark := range []bool{false, true} {
		sh.tt.SetDark(dark)
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		sh.a.sw.toolPick.open = false
		sh.frames(40)
		modelResetShot(t, sh, filepath.Join(dir, "model-reset-row-"+mode+".png"))
		sh.click(t, "gpt-5-mini")
		sh.frames(40)
		modelResetShot(t, sh, filepath.Join(dir, "model-reset-list-"+mode+".png"))
		sh.click(t, "OpenAI")
		sh.frames(40)
		modelResetShot(t, sh, filepath.Join(dir, "model-reset-folded-"+mode+".png"))
		sh.click(t, "OpenAI")
		sh.a.sw.toolPick.open = false
		sh.frames(40)
	}
}

func modelResetShot(t *testing.T, sh *settingsHarness, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, sh.tt.Image()); err != nil {
		t.Fatal(err)
	}
}
