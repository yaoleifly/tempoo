package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/skills"
	"github.com/yetone/alma/server-go/internal/turnkeys"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

func wireTools(catalog, active []string) []string {
	set := map[string]bool{}
	for _, a := range active {
		set[a] = true
	}
	var out []string
	for _, c := range catalog {
		if set[c] {
			out = append(out, c)
		}
	}
	return out
}

func fitHash(model string, catalog, active []string) string {
	b, _ := json.Marshal([]any{model, wireTools(catalog, active)})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

type benchSkillsBridge struct{}

func (benchSkillsBridge) SkillsEnv(context.Context) (string, error)               { return "", nil }
func (benchSkillsBridge) SkillsRemoteScan(context.Context, string, string) ([]any, error) { return nil, nil }
func (benchSkillsBridge) SkillsEffect(context.Context, *jsonx.Object) error       { return nil }

func TestMeasureSkillsCacheStability(t *testing.T) {
	runScenario := func(label string, withAlways bool) {
		dir := t.TempDir()
		personalDir := filepath.Join(dir, ".config", "alma", "skills")
		writeSkill := func(skillName, desc, extra string) {
			d := filepath.Join(personalDir, skillName)
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
			md := "---\nname: " + skillName + "\ndescription: " + desc + "\n" + extra + "---\n# " + skillName + "\n"
			if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte(md), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if withAlways {
			writeSkill("image-gen", "Generate images", "always-inject: true\nallowed-tools:\n  - Bash\n")
			writeSkill("programmatic-tools", "Run scripts", "always-inject: true\nallowed-tools:\n  - run_script\n  - Bash\n")
			writeSkill("references", "Use references", "always-inject: true\nallowed-tools:\n  - Bash\n")
		}
		writeSkill("browser", "Automate browser", "allowed-tools:\n  - Bash\n  - Read\n")
		writeSkill("web-fetch", "Fetch web pages", "allowed-tools:\n  - Bash\n  - WebFetch\n")
		writeSkill("web-search", "Search the web", "allowed-tools:\n  - Bash\n  - WebSearch\n  - WebFetch\n")
		writeSkill("file-manager", "Manage files", "allowed-tools:\n  - Bash\n  - Read\n  - Write\n  - Glob\n  - Grep\n")
		writeSkill("plan-weave", "Plan work", "allowed-tools:\n  - Bash\n  - Read\n  - Write\n  - Task\n")
		writeSkill("plugin-creator", "Create plugins", "allowed-tools:\n  - Bash\n  - Read\n  - Write\n  - Edit\n  - Glob\n  - Grep\n")
		writeSkill("presentations", "Create decks", "allowed-tools:\n  - PresentationCreate\n  - PresentationRender\n")

		db := routetest.DB(t, `
			CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL);
			CREATE TABLE workspaces (id TEXT PRIMARY KEY, path TEXT NOT NULL, remote_host_id TEXT);
			CREATE TABLE chat_threads (id TEXT PRIMARY KEY, enable_artifacts INTEGER, metadata TEXT);
			CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT, timestamp INTEGER, metadata TEXT);
			CREATE TABLE channel_mappings (id TEXT PRIMARY KEY, thread_id TEXT, platform TEXT, external_chat_id TEXT, external_user_id TEXT, is_active INTEGER);
			CREATE TABLE skills (id TEXT PRIMARY KEY, path TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1, sort_order INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL);
			INSERT INTO chat_threads VALUES ('t1', 0, '{}');
		`)

		skSvc := &skills.Service{
			DB:     func() *sql.DB { return db },
			Bridge: benchSkillsBridge{},
			Home:   func() (string, error) { return dir, nil },
		}
		list, err := skSvc.TurnSkills(context.Background(), "")
		if err != nil {
			t.Fatal(err)
		}
		byName := map[string]string{}
		var enabledIDs []string
		for _, sk := range list {
			n, _ := sk.Val("name").(string)
			id, _ := sk.Val("id").(string)
			byName[n] = id
			enabledIDs = append(enabledIDs, id)
		}

		catalog := []string{
			"Bash", "BashOutput", "KillShell", "Read", "Write", "Edit", "Glob", "Grep",
			"WebFetch", "WebSearch", "Skill", "Task", "TaskOutput", "ToolSearch",
			"AskUserQuestion", "widgetReadme", "widgetRenderer", "pieChart", "barChart",
			"run_script", "PresentationCreate", "PresentationRender",
		}
		tkSvc := &turnkeys.Service{
			DB:       func() *sql.DB { return db },
			Settings: func(context.Context) (*jsonx.Object, error) { return nil, nil },
		}

		type step struct {
			name         string
			skillPicks   []string
			toolPicks    []string
			presentation bool
			tokens       int
			wantLater    []string
		}
		turns := []step{
			{"turn1-baseline", nil, nil, false, 48000, nil},
			{"turn2-browser", []string{"browser"}, []string{"Read"}, false, 52000, []string{"Read"}},
			{"turn3-web-fetch", []string{"web-fetch"}, []string{"WebFetch"}, false, 56000, []string{"WebFetch"}},
			{"turn4-web-search", []string{"web-search"}, []string{"WebSearch"}, false, 60000, []string{"WebSearch", "WebFetch"}},
			{"turn5-file-manager", []string{"file-manager"}, []string{"Write", "Glob", "Grep"}, false, 64000, []string{"Write", "Glob", "Grep", "Read"}},
			{"turn6-plan-weave", []string{"plan-weave"}, []string{"Task"}, false, 68000, []string{"Read", "Write"}},
			{"turn7-plugin-creator", []string{"plugin-creator"}, []string{"Edit"}, false, 72000, []string{"Edit", "Read", "Write", "Glob", "Grep"}},
			{"turn8-unrelated", nil, nil, false, 76000, nil},
		}

		var prevSys, prevFit string
		sysBreaks, fitBreaks := 0, 0
		totalPrefixTokens, uncachedRereadTokens := 0, 0

		runTurnStep := func(i int, tr step) (*turnprep.Head, *turnkeys.KeysResult, []string) {
			var pickIDs []any
			for _, pn := range tr.skillPicks {
				pickIDs = append(pickIDs, byName[pn])
			}
			reqBody, _ := json.Marshal(skills.TurnRequest{
				ThreadID:         "t1",
				HasThread:        true,
				Auto:             true,
				AnalysisSkillIDs: pickIDs,
				Presentation:     tr.presentation,
				EnabledIDs:       enabledIDs,
				UnofferedIDs:     []string{},
			})
			w := httptest.NewRecorder()
			skSvc.ServeTurn(w, httptest.NewRequest(http.MethodPost, skills.TurnPath, bytes.NewReader(reqBody)))
			skAnsVal, err := jsonx.Parse(w.Body.Bytes())
			if err != nil {
				t.Fatal(err)
			}
			skAnsObj, _ := jsonx.AsObject(skAnsVal)

			promptWrap := jsonx.NewObject()
			pRes := jsonx.NewObject()
			pRes.Set("systemPrompt", "BASE_SYSTEM_PROMPT")
			pRes.Set("dynamicContext", "DYN")
			pRes.Set("fileMemoryContext", "")
			pSec := jsonx.NewObject()
			pSec.Set("result", pRes)
			promptWrap.Set("prompt", pSec)
			promptWrap.Set("skills", skAnsObj)
			emptyStr := jsonx.NewObject()
			emptyStr.Set("result", "")
			promptWrap.Set("project", emptyStr)
			promptWrap.Set("refs", emptyStr)

			guideRes := jsonx.NewObject()
			guideRes.Set("prompt", "+GUIDE")
			guideRes.Set("clues", "")
			guideSec := jsonx.NewObject()
			guideSec.Set("result", guideRes)

			head, why := turnprep.ComposeHead(promptWrap, guideSec)
			if why != "" {
				t.Fatalf("turn %d head failed: %s", i+1, why)
			}

			ids, _ := turnprep.SkillsAnswer(skAnsObj)
			reqTools := turnprep.SkillsRequired(skAnsObj)
			autoTools, pickedTools := turnprep.SkillsAutoTools(skAnsObj)

			var aTools []any
			for _, tp := range tr.toolPicks {
				aTools = append(aTools, tp)
			}
			tAnsRes := jsonx.NewObject()
			tAnsRes.Set("tools", aTools)
			tAnsRes.Set("mcpTools", []any{})
			tAns := jsonx.NewObject()
			tAns.Set("result", tAnsRes)

			tfBodies := turnprep.ToolsFrameBodies(turnprep.ToolsFrameInputs{
				ThreadID:            "t1",
				ToolKeys:            []any{"__auto__"},
				HasThread:           true,
				DefaultSelection:    "auto",
				RawUserText:         "turn",
				Messages:            []any{},
				MCPSeq:              -1,
				Analysis:            &turnprep.ToolsAnalysis{Asked: true, Answer: tAns},
				SkillIDs:            ids,
				RequiredTools:       reqTools,
				AutoRequiredTools:   autoTools,
				PickedRequiredTools: pickedTools,
			})
			var keysReq turnkeys.KeysRequest
			if err := json.Unmarshal(jsonx.Marshal(tfBodies["keys"].Value), &keysReq); err != nil {
				t.Fatal(err)
			}
			keysReq.Catalog = catalog
			kRes, err := tkSvc.Keys(context.Background(), keysReq)
			if err != nil {
				t.Fatal(err)
			}
			return head, kRes, ids
		}

		for i, tr := range turns {
			head, kRes, ids := runTurnStep(i, tr)
			fit := fitHash("gemini-4-neon", catalog, kRes.InitialActiveTools)
			if i > 0 {
				totalPrefixTokens += turns[i-1].tokens
				sysChanged := head.SystemPrompt != prevSys
				fitChanged := fit != prevFit
				if sysChanged {
					sysBreaks++
				}
				if fitChanged {
					fitBreaks++
				}
				if sysChanged || fitChanged {
					uncachedRereadTokens += turns[i-1].tokens
				}
				t.Logf("[%s] %s: sysChanged=%v fitChanged=%v activeTools=%d laterTools=%v",
					label, tr.name, sysChanged, fitChanged, len(kRes.InitialActiveTools), kRes.LaterTools)
				if !reflect.DeepEqual(kRes.LaterTools, tr.wantLater) {
					t.Errorf("[%s] %s: laterTools = %v, want %v", label, tr.name, kRes.LaterTools, tr.wantLater)
				}
			} else {
				t.Logf("[%s] %s: sysLen=%d activeTools=%d (%v)",
					label, tr.name, len(head.SystemPrompt), len(kRes.InitialActiveTools), kRes.InitialActiveTools)
			}
			prevSys, prevFit = head.SystemPrompt, fit

			meta, _ := json.Marshal(map[string]any{
				"autoSelectedSkills": ids,
				"autoSelectedTools":  kRes.EffectiveToolKeys,
				"loadedTools":        kRes.InitialActiveTools,
				"usage":              map[string]any{"inputTokens": tr.tokens},
			})
			if _, err := db.Exec(`INSERT INTO chat_messages VALUES (?, 't1', ?, ?)`, tr.name, i+1, string(meta)); err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("SUMMARY [%s]: follow_up_turns=%d sys_breaks=%d fit_breaks=%d uncached_reread_tokens=%d/%d (%.1f%% wasted)",
			label, len(turns)-1, sysBreaks, fitBreaks, uncachedRereadTokens, totalPrefixTokens,
			float64(uncachedRereadTokens)*100/float64(totalPrefixTokens))
		if sysBreaks != 0 || fitBreaks != 0 || uncachedRereadTokens != 0 {
			t.Fatalf("[%s] prompt prefix broke: sys_breaks=%d fit_breaks=%d uncached_reread_tokens=%d",
				label, sysBreaks, fitBreaks, uncachedRereadTokens)
		}

		// Deterministic presentation turns still eagerly load slide tools even on a long thread.
		_, presRes, _ := runTurnStep(len(turns), step{name: "turn9-presentations", presentation: true, tokens: 80000})
		for _, wantTool := range []string{"PresentationCreate", "PresentationRender"} {
			if !slices.Contains(presRes.InitialActiveTools, wantTool) {
				t.Fatalf("[%s] presentation tool %s was not eagerly loaded: active=%v later=%v",
					label, wantTool, presRes.InitialActiveTools, presRes.LaterTools)
			}
		}
	}

	runScenario("with-always-inject", true)
	runScenario("without-always-inject", false)
}
