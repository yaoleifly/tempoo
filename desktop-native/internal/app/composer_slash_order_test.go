package app

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Saved prompts are listed above the agent's commands, the plugins' and the
// skills, without taking Enter from a command or a skill the user typed.
func TestCmpSlashPromptsLead(t *testing.T) {
	a, ts := liveApp()
	a.cmpInit()
	ts.data.Model = "claude:opus"
	a.threads[0].Model = "claude:opus"
	a.cmp.models = []api.CmpModel{{ProviderID: "claude", ProviderType: "acp", ID: "opus", Name: "Opus"}}
	a.tk.acp = map[string]*tkACPList{"t1\x00claude": {cmds: []api.TkACPCommand{{Name: "review"}, {Name: "init"}, {Name: "pr-comments"}}}}
	a.tk.plugins = []api.TkPluginCommand{{ID: "lint.run", Title: "Lint"}, {ID: "diff", Title: "Show changes"}}
	a.cmp.skillList = []api.SKSkill{{ID: "pdf", Name: "pdf", Enabled: true}}
	a.cmp.prompts = []api.Prompt{
		{ID: "1", Name: "notes", Content: "Write the review of this pdf"},
		{ID: "2", Name: "review PR", Content: "Look at the diff"},
		{ID: "3", Name: "diff notes", Content: "What changed"},
		{ID: "4", Name: "lint fixes", Content: "Tidy up"},
	}

	for search, want := range map[string][]string{
		"":         {"/prompts:notes", "/prompts:review PR", "/prompts:diff notes", "/prompts:lint fixes", "/review", "/init", "/pr-comments", "/lint.run", "/diff", "/skills:pdf"},
		"rev":      {"/prompts:review PR", "/review", "/prompts:notes"},
		"review":   {"/review", "/prompts:review PR", "/prompts:notes"},
		"Review":   {"/review", "/prompts:review PR", "/prompts:notes"},
		"pd":       {"/skills:pdf", "/prompts:notes"},
		"prompts:": {"/prompts:notes", "/prompts:review PR", "/prompts:diff notes", "/prompts:lint fixes"},
		// Every prompt's label has "pr" in it: that is no match by name.
		"pr": {"/prompts:review PR", "/pr-comments", "/prompts:notes", "/prompts:diff notes", "/prompts:lint fixes"},
		// A plugin's command is typed by its ID, not by its title.
		"diff": {"/diff", "/prompts:diff notes", "/prompts:review PR"},
		"lint": {"/prompts:lint fixes", "/lint.run"},
	} {
		var got []string
		for _, it := range a.cmpSlashRefresh("t1", "/"+search).items {
			if it.kind != cmpSlashBuiltIn {
				got = append(got, it.label)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("/%s lists %q, want %q", search, got, want)
		}
	}

	// The row picked out with the arrow keys is not carried to another query.
	a.cmpSlashRefresh("t1", "/revie").sel = 1
	if s := a.cmpSlashRefresh("t1", "/review"); s.items[s.sel].label != "/review" {
		t.Errorf("/review picks out %s, want /review", s.items[s.sel].label)
	}

	// The chat's own commands stay on top, where they were.
	if it := a.cmpSlashRefresh("t1", "/").items[0]; it.label != "/compact" {
		t.Errorf("the first row is %s, want /compact", it.label)
	}
}

// Another query starts at its first row, in sight: the list stayed scrolled
// to where the arrow keys had taken it, and Enter took a row out of view.
func TestCmpSlashNewQueryScrollsBack(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	t.Setenv("ALMA_DATA_DIR", t.TempDir())
	a, _ := liveApp()
	a.cmpInit()
	a.cmp.models = []api.CmpModel{{ProviderID: "p", ProviderName: "P", ProviderType: "openai", ID: "m", Name: "M"}}
	a.defaultModel = "p:m"
	for i := range 30 {
		a.cmp.prompts = append(a.cmp.prompts, api.Prompt{ID: fmt.Sprint(i), Name: fmt.Sprintf("step %02d", i), Content: "Do it"})
	}
	a.newChat()
	tt := ui.NewTester(a.View, 1100, 760)
	step := func() {
		for range 6 {
			tt.Advance(50 * time.Millisecond)
			tt.Frame()
		}
	}
	step()
	tt.Type("/")
	step()
	first, ok := tt.Find("/prompts:step 00")
	if !ok {
		t.Fatalf("the list is not open: %q", tt.Texts())
	}
	for range 20 {
		tt.Key(0, ui.KeyDown)
		step()
	}
	if r, _ := tt.Find("/prompts:step 00"); r.Y >= first.Y {
		t.Fatalf("the arrow keys did not scroll the list: %v, was %v", r, first)
	}
	tt.Type("s")
	step()
	if s := a.cmp.slash; s.sel != 0 || s.items[0].label != "/prompts:step 00" {
		t.Fatalf("/s picks out %d of %v", s.sel, s.items[0].label)
	}
	if r, ok := tt.Find("/prompts:step 00"); !ok || r.H < first.H {
		t.Errorf("%v of the first row is in sight, want all of %v", r, first)
	}
}
