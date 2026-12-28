package app

import "testing"

// Settings → Chat → default skill selection "none" must reach a new chat:
// the composer used to answer auto for every chat, so the setting did nothing.
func TestN1DefaultSkillSelection(t *testing.T) {
	for _, c := range []struct {
		set  any
		auto bool
	}{{nil, true}, {"auto", true}, {"none", false}} {
		a := &App{settingsTree: map[string]any{"chat": map[string]any{"defaultSkillSelection": c.set}}}
		sel := a.cmpSkills("")
		if sel.auto != c.auto || len(sel.ids) != 0 {
			t.Errorf("%v: got %+v", c.set, sel)
		}
		if j := cmpSelJSON(sel); !c.auto {
			if ids, ok := j.([]string); !ok || len(ids) != 0 {
				t.Errorf("%v: skillIds = %#v, want []", c.set, j)
			}
		}
	}
	a := &App{settingsTree: map[string]any{"chat": map[string]any{"defaultSkillSelection": "none"}}}
	a.cmp.skills = map[string]*cmpSel{"": {auto: true}}
	if !a.cmpSkills("").auto {
		t.Error("an explicit choice must win over the default")
	}
}

// The server picks skills for a chat only when its skillIds hold the
// skills' own marker; the tools' one was written there, so Auto picked none.
func TestSkillsAutoIsSavedWithItsOwnMarker(t *testing.T) {
	for _, raw := range []string{`"__auto__"`, `"__auto_skill__"`} {
		if s := cmpParseSel([]byte(raw)); s == nil || !s.auto {
			t.Errorf("%s: read as %+v, want auto", raw, s)
		}
	}
	if j := cmpSkillSelJSON(cmpSel{auto: true}); j != "__auto_skill__" {
		t.Errorf("auto skills are saved as %#v", j)
	}
	if j := cmpSelJSON(cmpSel{auto: true}); j != "__auto__" {
		t.Errorf("auto tools are saved as %#v", j)
	}
	for _, c := range []struct {
		set    any
		picked *cmpSel
		want   any
		sent   bool
	}{
		{nil, nil, "__auto_skill__", true},
		{"auto", nil, "__auto_skill__", true},
		{"all", nil, nil, false},
		{"all", &cmpSel{auto: true}, "__auto_skill__", true},
		{"none", &cmpSel{auto: true}, "__auto_skill__", true},
	} {
		a := &App{settingsTree: map[string]any{"chat": map[string]any{"defaultSkillSelection": c.set}}}
		if c.picked != nil {
			a.cmp.skills = map[string]*cmpSel{"": c.picked}
		}
		if ids, ok := a.cmpNewChatSkillIDs(); ok != c.sent || ids != c.want {
			t.Errorf("default %v, picked %+v: got %#v, %v", c.set, c.picked, ids, ok)
		}
	}
	a := &App{settingsTree: map[string]any{"chat": map[string]any{"defaultSkillSelection": "none"}}}
	if ids, ok := a.cmpNewChatSkillIDs(); !ok || len(ids.([]string)) != 0 {
		t.Errorf("default none: got %#v, %v", ids, ok)
	}
}
