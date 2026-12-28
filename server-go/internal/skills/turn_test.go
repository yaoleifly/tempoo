package skills

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const turnSchema = `CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, timestamp INTEGER, metadata TEXT);
CREATE TABLE channel_mappings (id TEXT PRIMARY KEY, thread_id TEXT, platform TEXT, external_chat_id TEXT, external_user_id TEXT, is_active INTEGER)`

func turnSetup(t *testing.T) (*env, map[string]string) {
	e := setup(t)
	if _, err := e.db.Exec(turnSchema); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, sk := range []struct{ name, extra string }{
		{"alpha", ""},
		{"beta", "allowed-tools:\n  - WebFetch\n  - Bash\n"},
		{"telegram", ""},
		{"Presentations", ""},
		{"herdr", ""},
		{"always", "always-inject: true\n"},
		{"off", ""},
	} {
		ids[sk.name] = skillID(write(t, e.personal(), sk.name, md(sk.name, "Does "+sk.name, sk.extra, "\n# Body\n")))
	}
	return e, ids
}

func (e *env) turnReq(ids map[string]string) TurnRequest {
	e.svc.mu.Lock()
	all, _ := e.svc.load(context.Background(), e.db, wsKey{}, false)
	e.svc.mu.Unlock()
	req := TurnRequest{ThreadID: "t1", HasThread: true}
	for _, sk := range all {
		id, _ := sk.Val("id").(string)
		if sk.Val("enabled") != true {
			continue
		}
		if id == ids["herdr"] {
			req.UnofferedIDs = append(req.UnofferedIDs, id)
		} else {
			req.EnabledIDs = append(req.EnabledIDs, id)
		}
	}
	return req
}

func runTurn(t *testing.T, e *env, req TurnRequest) (TurnResult, error) {
	t.Helper()
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	return e.svc.turn(context.Background(), e.db, req)
}

func TestTurnSkillsAuto(t *testing.T) {
	e, ids := turnSetup(t)
	saveState(context.Background(), e.db, ids["off"], filepath.Join(e.personal(), "off"), false, 6, "2026-01-01T00:00:00.000Z")
	e.db.Exec(`INSERT INTO chat_messages VALUES ('m1','t1',1,'{"autoSelectedSkills":["` + ids["beta"] + `","` + ids["off"] + `",7]}'), ('m2','t1',2,'{"autoSelectedSkills":"x"}'), ('m3','t1',3,NULL), ('m4','t2',0,'{"autoSelectedSkills":["` + ids["alpha"] + `"]}')`)
	e.db.Exec(`INSERT INTO channel_mappings VALUES ('c','t1','telegram','-100','u',1)`)
	req := e.turnReq(ids)
	req.Auto, req.Presentation = true, true
	req.AnalysisSkillIDs = []any{ids["alpha"], ids["beta"], ids["herdr"]}
	r, err := runTurn(t, e, req)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{ids["beta"], ids["alpha"], ids["herdr"], ids["telegram"], ids["Presentations"], ids["always"]}
	if strings.Join(r.SkillIDs, ",") != strings.Join(want, ",") {
		t.Fatalf("ids %v want %v", r.SkillIDs, want)
	}
	// herdr is held back: picked (the analysis said so) but not listed.
	wantPrompt := "\n\n<available_skills>\n- \"always\": Does always\n</available_skills>\n\n<other_skills>\n"
	wantPicked := "<available_skills>\n- \"beta\": Does beta\n- \"alpha\": Does alpha\n- \"telegram\": Does telegram\n- \"Presentations\": Does Presentations\n</available_skills>"
	if !strings.HasPrefix(r.Prompt, wantPrompt) || r.Picked != wantPicked || strings.Join(r.RequiredTools, ",") != "Bash,Skill,WebFetch" ||
		strings.Join(r.AutoRequiredTools, ",") != "WebFetch" || strings.Join(r.PickedRequiredTools, ",") != "WebFetch" || strings.Join(r.AlwaysInject, ",") != "always" {
		t.Fatalf("%q %q %v auto=%v picked=%v %v", r.Prompt, r.Picked, r.RequiredTools, r.AutoRequiredTools, r.PickedRequiredTools, r.AlwaysInject)
	}

	// Next turn with no new analysis pick: beta is still in earlier picks, so
	// WebFetch stays in AutoRequiredTools (still held back on long threads)
	// but drops out of PickedRequiredTools (no stale <tools_to_load> spam).
	req.AnalysisSkillIDs = nil
	r2, err := runTurn(t, e, req)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(r2.AutoRequiredTools, ",") != "WebFetch" || len(r2.PickedRequiredTools) != 0 {
		t.Fatalf("follow-up turn auto=%v picked=%v", r2.AutoRequiredTools, r2.PickedRequiredTools)
	}
	req.AnalysisSkillIDs = []any{ids["alpha"], ids["beta"], ids["herdr"]}

	// The project boundary, and ACP paths.
	req.Allow = []string{"alpha", "presentations"}
	req.ACP = true
	r, _ = runTurn(t, e, req)
	if strings.Join(r.SkillIDs, ",") != ids["alpha"]+","+ids["Presentations"]+","+ids["always"] ||
		!strings.Contains(r.Picked, `- "alpha": Does alpha (read: `+filepath.Join(e.personal(), "alpha", "SKILL.md")+")") || strings.Contains(strings.SplitN(r.Prompt, "<other_skills>", 2)[0], `"alpha"`) || !strings.HasSuffix(r.Prompt, acpSkillsText) {
		t.Fatalf("%v %q, picked %q", r.SkillIDs, r.Prompt, r.Picked)
	}

	// Metadata Node's for…of would throw on.
	e.db.Exec(`INSERT INTO chat_messages VALUES ('m5','t1',4,'{"autoSelectedSkills":{"a":1}}')`)
	if _, err := runTurn(t, e, req); err != errTurnNode {
		t.Fatalf("object picks: %v", err)
	}
	e.db.Exec(`UPDATE chat_messages SET metadata = '{' WHERE id = 'm5'`)
	if _, err := runTurn(t, e, req); err != errTurnNode {
		t.Fatalf("bad JSON: %v", err)
	}
}

func TestTurnSkillsExplicit(t *testing.T) {
	e, ids := turnSetup(t)
	req := e.turnReq(ids)
	req.ThreadSkillIDs = []any{ids["beta"], "gone", ids["beta"]}
	r, err := runTurn(t, e, req)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.SkillIDs, ",") != ids["beta"]+",gone,"+ids["beta"]+","+ids["always"] || strings.Count(r.Prompt, `- "beta"`) != 2 {
		t.Fatalf("%v %q", r.SkillIDs, r.Prompt)
	}
	req.ForceNoTools = true
	if r, _ = runTurn(t, e, req); len(r.SkillIDs) != 0 || r.Prompt != "" || r.RequiredTools != nil {
		t.Fatalf("%+v", r)
	}
	req.ForceNoTools = false
	req.ThreadSkillIDs = []any{1.0}
	if _, err := runTurn(t, e, req); err != errTurnNode {
		t.Fatalf("non-string id: %v", err)
	}
	// A string allowed-tools is Node's (for…of iterates its characters).
	write(t, e.personal(), "beta", md("beta", "Does beta", "allowed-tools: WebFetch\n", ""))
	e.svc.loadedAt = time.Time{}
	req = e.turnReq(ids)
	req.ThreadSkillIDs = []any{ids["beta"]}
	if _, err := runTurn(t, e, req); err != errTurnNode {
		t.Fatalf("string allowed-tools: %v", err)
	}
}

func TestTurnSkillsCacheMismatch(t *testing.T) {
	e, ids := turnSetup(t)
	req := e.turnReq(ids)
	// A skill Node knows and Go has not scanned yet: Go rescans.
	newID := skillID(write(t, e.personal(), "fresh", md("fresh", "Does fresh", "", "")))
	req.EnabledIDs = append(req.EnabledIDs, newID)
	if r, err := runTurn(t, e, req); err != nil || !strings.Contains(r.Prompt, `"always"`) {
		t.Fatalf("rescan: %v", err)
	}
	req.EnabledIDs = append(req.EnabledIDs, "only-node")
	if _, err := runTurn(t, e, req); err != errTurnNode {
		t.Fatalf("mismatch: %v", err)
	}
}

func TestTurnSkillsBridge(t *testing.T) {
	e, ids := turnSetup(t)
	req := e.turnReq(ids)
	body := `{"threadId":"t1","threadSkillIds":["` + ids["alpha"] + `"],"enabledIds":["` + strings.Join(req.EnabledIDs, `","`) + `"],"unofferedIds":["` + ids["herdr"] + `"]}`
	w := httptest.NewRecorder()
	e.svc.ServeTurn(w, httptest.NewRequest(http.MethodPost, TurnPath, strings.NewReader(body)))
	if !strings.HasPrefix(w.Body.String(), `{"result":{"skillIds":["`+ids["alpha"]+`","`+ids["always"]+`"],"prompt":"\n\n<available_skills>\n- \"alpha\": Does alpha`) {
		t.Fatal(w.Body.String())
	}
	w = httptest.NewRecorder()
	e.svc.ServeTurn(w, httptest.NewRequest(http.MethodPost, TurnPath, strings.NewReader(`{"enabledIds":[]}`)))
	if strings.TrimSpace(w.Body.String()) != `{"fallback":"turnskills: node"}` {
		t.Fatal(w.Body.String())
	}
	t.Setenv("ALMA_NODE_TURN_SKILLS", "")
	if got := TurnChildEnv([]string{"A=1", TurnEnv + "=old"}, "u"); strings.Join(got, " ") != "A=1 "+TurnEnv+"=u" {
		t.Fatalf("%v", got)
	}
	t.Setenv("ALMA_NODE_TURN_SKILLS", "1")
	if got := TurnChildEnv([]string{TurnEnv + "=old"}, "u"); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

func TestSubagentSkillsContext(t *testing.T) {
	e, ids := turnSetup(t)
	req := e.turnReq(ids)
	ctx := context.Background()
	got, err := e.svc.SubagentContext(ctx, "", req.EnabledIDs, req.UnofferedIDs)
	if err != nil {
		t.Fatal(err)
	}
	// getEnabledSkills order (sortOrder, then scan order); herdr is held back.
	want := `- "Presentations": Does Presentations` + "\n" + `- "alpha": Does alpha` + "\n" + `- "always": Does always` + "\n" +
		`- "beta": Does beta` + "\n" + `- "off": Does off` + "\n" + `- "telegram": Does telegram`
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	// Node's cache is empty: no block, nothing to check.
	if got, err := e.svc.SubagentContext(ctx, "", nil, nil); got != "" || err != nil {
		t.Fatalf("empty: %q %v", got, err)
	}
	// The same ids in another order, or one Go does not know, are Node's.
	swapped := append([]string{}, req.EnabledIDs...)
	swapped[0], swapped[1] = swapped[1], swapped[0]
	if _, err := e.svc.SubagentContext(ctx, "", swapped, req.UnofferedIDs); err != errTurnNode {
		t.Fatalf("order: %v", err)
	}
	if _, err := e.svc.SubagentContext(ctx, "", append(req.EnabledIDs, "only-node"), req.UnofferedIDs); err != errTurnNode {
		t.Fatalf("unknown id: %v", err)
	}
	// A skill Node scanned before Go: Go rescans.
	fresh := skillID(write(t, e.personal(), "fresh", md("fresh", "Does fresh", "", "")))
	// "fresh" sorts after "beta" at sortOrder 0 (scan order).
	var withFresh []string
	for _, id := range req.EnabledIDs {
		withFresh = append(withFresh, id)
		if id == ids["beta"] {
			withFresh = append(withFresh, fresh)
		}
	}
	req.EnabledIDs = withFresh
	if got, err := e.svc.SubagentContext(ctx, "", req.EnabledIDs, req.UnofferedIDs); err != nil || !strings.Contains(got, `- "fresh": Does fresh`) {
		t.Fatalf("rescan: %q %v", got, err)
	}
}

// A chat whose skills were turned off lists none, the always-inject ones
// included (Discord: Lifesign: image-gen, always-inject, still ran).
func TestTurnSkillsChosenOff(t *testing.T) {
	e, ids := turnSetup(t)
	req := e.turnReq(ids)
	for _, c := range []struct {
		name string
		sel  any
		def  string
		off  bool
	}{
		{"cleared", []any{}, "", true},
		{"cleared, default auto", []any{}, "auto", true},
		{"never chose, default none", nil, "none", true},
		{"never chose, default auto", nil, "auto", false},
		{"picked", []any{ids["alpha"]}, "none", false},
	} {
		req.ThreadSkillIDs, req.DefaultSkillSelection = c.sel, c.def
		r, err := runTurn(t, e, req)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		has := strings.Contains(strings.Join(r.SkillIDs, ","), ids["always"])
		if has == c.off {
			t.Fatalf("%s: ids %v", c.name, r.SkillIDs)
		}
		if c.off && (r.Prompt != "" || len(r.SkillIDs) != 0 || r.RequiredTools != nil) {
			t.Fatalf("%s: %+v", c.name, r)
		}
	}
}

// Auto selection that picks nothing still names the other enabled skills,
// after <available_skills>, so Skill can load one the tool model missed
// (Discord: Appl — only the always-inject skills were listed).
func TestTurnSkillsAutoListsTheOthers(t *testing.T) {
	e, ids := turnSetup(t)
	req := e.turnReq(ids)
	req.Auto = true
	req.AnalysisSkillIDs = []any{ids["beta"]}
	r, err := runTurn(t, e, req)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.SkillIDs, ",") != ids["beta"]+","+ids["always"] {
		t.Fatalf("ids %v", r.SkillIDs)
	}
	if r.Picked != "<available_skills>\n- \"beta\": Does beta\n</available_skills>" {
		t.Fatalf("picked %q", r.Picked)
	}
	head := "\n\n<available_skills>\n- \"always\": Does always\n</available_skills>\n\n<other_skills>\n" + otherSkillsIntro + "\n"
	if !strings.HasPrefix(r.Prompt, head) || !strings.HasSuffix(r.Prompt, "\n</other_skills>") {
		t.Fatalf("%q", r.Prompt)
	}
	other := strings.TrimPrefix(r.Prompt, head)
	for _, n := range []string{"alpha", "beta", "telegram", "Presentations", "off"} {
		if !strings.Contains(other, `- "`+n+`"`) {
			t.Fatalf("%s missing from %q", n, other)
		}
	}
	for _, n := range []string{"always", "herdr"} {
		if strings.Contains(other, `"`+n+`"`) {
			t.Fatalf("%s listed twice or held back skill shown: %q", n, other)
		}
	}

	// Another pick leaves the system prompt as it was: it is in front of the
	// whole history, which a prefix cache bills again when it changes
	// (Discord: xinmm).
	prompt := r.Prompt
	for _, picks := range [][]any{nil, {ids["beta"], ids["alpha"]}} {
		req.AnalysisSkillIDs = picks
		if r, _ = runTurn(t, e, req); r.Prompt != prompt {
			t.Fatalf("picks %v changed the system prompt:\n%q\n%q", picks, r.Prompt, prompt)
		}
	}
	if !strings.Contains(r.Picked, `"alpha": Does alpha`) {
		t.Fatalf("picked %q", r.Picked)
	}
	req.AnalysisSkillIDs = []any{ids["beta"]}

	// A chat that chose its skills lists only those.
	req.Auto = false
	req.ThreadSkillIDs = []any{ids["alpha"]}
	r, _ = runTurn(t, e, req)
	if strings.Contains(r.Prompt, "<other_skills>") {
		t.Fatalf("explicit selection: %q", r.Prompt)
	}
	if !strings.Contains(r.Prompt, `"alpha": Does alpha`) || r.Picked != "" {
		t.Fatalf("explicit selection: %q, picked %q", r.Prompt, r.Picked)
	}

	// ACP has no Skill tool: it reads the listed path.
	req.Auto, req.ThreadSkillIDs, req.ACP = true, nil, true
	r, _ = runTurn(t, e, req)
	if !strings.Contains(r.Prompt, otherSkillsIntroACP) || !strings.Contains(r.Picked, `"beta": Does beta (read: `) || !strings.HasSuffix(r.Prompt, acpSkillsText) {
		t.Fatalf("acp: %q", r.Prompt)
	}

	// Settings → Chat → "List unpicked skills" off: only the picks
	// (Discord: Lifesign — 100+ skills, even their names cost context).
	req.ACP, req.HideOtherSkills = false, true
	r, _ = runTurn(t, e, req)
	if strings.Contains(r.Prompt, "<other_skills>") || !strings.Contains(r.Picked, `"beta": Does beta`) {
		t.Fatalf("hidden others: %q, picked %q", r.Prompt, r.Picked)
	}
}

// Without any always-inject skills enabled, turn 1 (no picks yet) still emits
// <other_skills> and baseline Bash/Skill so the first auto-picked skill does
// not mutate the system prompt or tool list and invalidate the prompt cache.
func TestTurnSkillsAutoWithoutAlwaysInjectKeepsPrefixStable(t *testing.T) {
	e, ids := turnSetup(t)
	saveState(context.Background(), e.db, ids["always"], filepath.Join(e.personal(), "always"), false, 5, "2026-01-01T00:00:00.000Z")
	req := e.turnReq(ids)
	req.Auto = true

	r0, err := runTurn(t, e, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(r0.SkillIDs) != 0 || !strings.Contains(r0.Prompt, "<other_skills>\n"+otherSkillsIntro) || strings.Join(r0.RequiredTools, ",") != "Bash,Skill" || len(r0.AutoRequiredTools) != 0 {
		t.Fatalf("turn1: ids=%v prompt=%q req=%v auto=%v", r0.SkillIDs, r0.Prompt, r0.RequiredTools, r0.AutoRequiredTools)
	}
	for _, picks := range [][]any{{ids["herdr"]}, {ids["beta"]}, {ids["beta"], ids["alpha"]}} {
		req.AnalysisSkillIDs = picks
		r, err := runTurn(t, e, req)
		if err != nil {
			t.Fatal(err)
		}
		if r.Prompt != r0.Prompt {
			t.Fatalf("picks %v changed system prompt:\n%q\nvs\n%q", picks, r.Prompt, r0.Prompt)
		}
		if !strings.HasPrefix(strings.Join(r.RequiredTools, ","), "Bash,Skill") {
			t.Fatalf("picks %v requiredTools=%v", picks, r.RequiredTools)
		}
	}

	// ACP + HideOtherSkills still keeps Prompt byte-identical across empty/picked turns.
	req.ACP, req.HideOtherSkills, req.AnalysisSkillIDs = true, true, nil
	rAcp0, err := runTurn(t, e, req)
	if err != nil {
		t.Fatal(err)
	}
	req.AnalysisSkillIDs = []any{ids["beta"]}
	rAcp1, err := runTurn(t, e, req)
	if err != nil {
		t.Fatal(err)
	}
	if rAcp0.Prompt != acpSkillsText || rAcp1.Prompt != rAcp0.Prompt {
		t.Fatalf("acp hidden others prompt mismatch: %q vs %q", rAcp0.Prompt, rAcp1.Prompt)
	}
}

// The skills auto selection did not pick say what they are for, cut to one
// short line: by name alone a task that needed one halfway through never
// reached for it (Discord: fan).
func TestBriefDescription(t *testing.T) {
	long := strings.Repeat("音", 95)
	for in, want := range map[string]string{
		"":                              "",
		"\n  Listen to audio  \n more":  "Listen to audio",
		"a\tb   c":                      "a b c",
		long:                            strings.Repeat("音", 89) + "…",
		strings.Repeat("x", 88) + " yz": strings.Repeat("x", 88) + "…",
	} {
		if got := briefDescription(in); got != want {
			t.Errorf("briefDescription(%q) = %q, want %q", in, got, want)
		}
	}
	if briefDescription(nil) != "" {
		t.Error("nil")
	}
}
