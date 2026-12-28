package turnprep

import (
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func toolsMsg(parts ...any) *jsonx.Object {
	m := jsonx.NewObject()
	m.Set("role", "user")
	m.Set("parts", parts)
	return m
}

func toolsPart(typ string) *jsonx.Object {
	p := jsonx.NewObject()
	p.Set("type", typ)
	return p
}

func TestToolsFrameBodies(t *testing.T) {
	base := func() ToolsFrameInputs {
		return ToolsFrameInputs{
			ThreadID: "t1", ToolKeys: []any{"__auto__"}, HasThread: true, RawUserText: "hi",
			Messages:    []any{toolsMsg(toolsPart("text"), toolsPart("tool-ToolSearch"))},
			PluginTools: nil, MCPSeq: 3, SkillIDs: []string{}, DefaultSelection: "auto",
		}
	}
	keys := func(in ToolsFrameInputs) *jsonx.Object {
		t.Helper()
		b := ToolsFrameBodies(in)["keys"]
		if b.Why != "" || b.Absent {
			t.Fatalf("keys not built: %+v", b)
		}
		o, _ := jsonx.AsObject(b.Value)
		return o
	}

	// No Go analysis and no tool model: Node's "No tool model configured" falls back.
	in := base()
	in.NoToolModel = true
	k := keys(in)
	if got := string(jsonx.Marshal(k)); got != `{"threadId":"t1","toolKeys":["__auto__"],"auto":true,"analysisTools":["Read","Edit","Write","Bash","BashOutput","KillShell","Task","TaskOutput","Skill"],"analysisMcpTools":[],"enabledMCPServerIds":[],"mcpSeq":3,"toolSearchParts":[{"type":"tool-ToolSearch"}],"noTools":false,"skillRequiredTools":[]}` {
		t.Fatalf("keys = %s", got)
	}
	// A tool model and no Go section: Node's own analysis.
	in = base()
	if b := ToolsFrameBodies(in)["keys"]; b.Why == "" {
		t.Fatal("keys built for Node's own analysis")
	}
	// Go's answer is used as is; a timeout falls back.
	in = base()
	r := jsonx.NewObject()
	r.Set("tools", []any{"Bash"})
	r.Set("mcpTools", []any{"s__x"})
	ans := jsonx.NewObject()
	ans.Set("result", r)
	in.Analysis = &ToolsAnalysis{Asked: true, Answer: ans}
	if got := string(jsonx.Marshal(keys(in).Val("analysisTools"))); got != `["Bash"]` {
		t.Fatalf("analysisTools = %s", got)
	}
	to := jsonx.NewObject()
	to.Set("timeout", true)
	in.Analysis = &ToolsAnalysis{Asked: true, Answer: to}
	if got := string(jsonx.Marshal(keys(in).Val("analysisMcpTools"))); got != `[]` {
		t.Fatalf("timeout analysisMcpTools = %s", got)
	}
	// Not auto: no analysis, nulls.
	in = base()
	in.ToolKeys = nil
	k = keys(in)
	if k.Val("analysisTools") != nil || k.Val("auto") != false || string(jsonx.Marshal(k.Val("toolKeys"))) != `[]` {
		t.Fatalf("not auto: %s", jsonx.Marshal(k))
	}
	if b := ToolsFrameBodies(in)["toolKeys"]; !b.Absent {
		t.Fatal("toolKeys rides without a list")
	}
	// A cron thread is not auto.
	in = base()
	in.Cron = true
	if keys(in).Val("auto") != false {
		t.Fatal("cron thread auto")
	}
	// Parts that are not a list: no keys section.
	in = base()
	bad := jsonx.NewObject()
	bad.Set("parts", "x")
	in.Messages = []any{bad}
	if b := ToolsFrameBodies(in)["keys"]; !b.Absent {
		t.Fatalf("keys with bad parts: %+v", b)
	}
	// Skills: required tools carry over even when SkillIDs is empty (auto mode
	// without always-inject skills); auto/picked tools are included only when
	// non-empty and not gated off; dropSkill when chosen off.
	in = base()
	in.NoToolModel = true
	in.SkillIDs, in.RequiredTools = []string{}, []string{"Bash", "Skill"}
	if k := keys(in); string(jsonx.Marshal(k.Val("skillRequiredTools"))) != `["Bash","Skill"]` || k.Has("skillAutoTools") || k.Has("skillPickedTools") {
		t.Fatalf("empty skillIds keys = %s", jsonx.Marshal(k))
	}
	in.SkillIDs, in.RequiredTools = []string{"a"}, []string{"Bash", "Skill", "WebFetch", "Read"}
	in.AutoRequiredTools, in.PickedRequiredTools = []string{"WebFetch", "Read"}, []string{"Read"}
	if k := keys(in); string(jsonx.Marshal(k.Val("skillRequiredTools"))) != `["Bash","Skill","WebFetch","Read"]` ||
		string(jsonx.Marshal(k.Val("skillAutoTools"))) != `["WebFetch","Read"]` ||
		string(jsonx.Marshal(k.Val("skillPickedTools"))) != `["Read"]` {
		t.Fatalf("auto skill tools keys = %s", jsonx.Marshal(k))
	}
	in.ForceNoTools = true
	if k := keys(in); string(jsonx.Marshal(k.Val("skillRequiredTools"))) != `[]` || k.Has("skillAutoTools") || k.Has("skillPickedTools") {
		t.Fatalf("noTools skillRequiredTools = %s", jsonx.Marshal(k))
	}
	// G279c: an ACP turn's keys carry acp and no skill tools.
	in.ForceNoTools = false
	in.ACP = true
	if k := keys(in); string(jsonx.Marshal(k.Val("skillRequiredTools"))) != `[]` || k.Has("skillAutoTools") || k.Has("skillPickedTools") || k.Val("acp") != true {
		t.Fatalf("acp keys = %s", jsonx.Marshal(k))
	}
	in = base()
	if b := ToolsFrameBodies(in)["dropSkill"]; !b.Absent {
		t.Fatal("dropSkill with auto skills")
	}
	in.ThreadSkillIDs = []any{}
	if b := ToolsFrameBodies(in)["dropSkill"]; b.Value != true {
		t.Fatal("no dropSkill for a cleared pick")
	}
	in.ThreadSkillIDs, in.DefaultSelection = nil, "none"
	if b := ToolsFrameBodies(in)["dropSkill"]; b.Value != true {
		t.Fatal("no dropSkill for the none default")
	}
	in.SkillIDs = []string{"a"}
	if b := ToolsFrameBodies(in)["dropSkill"]; !b.Absent {
		t.Fatal("dropSkill with a turn skill")
	}
	// Catalog.
	in = base()
	if got := string(jsonx.Marshal(ToolsFrameBodies(in)["catalog"].Value)); got != `{"threadId":"t1","pluginTools":[],"mcpSeq":3}` {
		t.Fatalf("catalog = %s", got)
	}
	in.PluginToolsWhy = "x"
	if ToolsFrameBodies(in)["catalog"].Why == "" {
		t.Fatal("catalog built with unknown plugin tools")
	}
	// No skills answer: nothing built.
	in = base()
	in.SkillsWhy = "Go fell back"
	for k, b := range ToolsFrameBodies(in) {
		if b.Why == "" {
			t.Fatalf("%s built without a skills answer", k)
		}
	}
}
