package herdr

import (
	"os"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// TestB88Golden runs every case in testdata/b88-cases.json and compares
// each line to testdata/b88-golden.jsonl, which
// electron/herdr/b88.golden.test.ts writes from the TypeScript code
// (HERDR_GOLDEN_UPDATE=1).
func TestB88Golden(t *testing.T) {
	raw, err := os.ReadFile("testdata/b88-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonx.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	cases, _ := doc.([]any)
	goldenRaw, err := os.ReadFile("testdata/b88-golden.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	golden := strings.Split(strings.TrimSuffix(string(goldenRaw), "\n"), "\n")
	if len(golden) != len(cases) {
		t.Fatalf("golden has %d lines, cases %d", len(golden), len(cases))
	}
	for i, c := range cases {
		o, _ := jsonx.AsObject(c)
		name, _ := o.Val("name").(string)
		line := jsonx.NewObject()
		line.Set("name", name)
		line.Set("out", runB88Case(t, o))
		if got := jsonx.MarshalString(line); got != golden[i] {
			t.Errorf("%s:\n got %s\nwant %s", name, got, golden[i])
		}
	}
}

func runB88Case(t *testing.T, c *jsonx.Object) any {
	str := func(k string) string { s, _ := c.Val(k).(string); return s }
	switch str("op") {
	case "parsePrompt":
		if p := parsePrompt(str("screen")); p != nil {
			return p.json()
		}
		return nil
	case "trustPrompt":
		return nullable(trustPrompt(str("screen")))
	case "answerSteps":
		p := parsePrompt(str("screen"))
		if p == nil {
			return nil
		}
		ch, _ := jsonx.AsObject(c.Val("choice"))
		n, _ := ch.Val("option").(float64)
		var text *string
		if s, ok := ch.Val("text").(string); ok {
			text = &s
		}
		steps, why := answerSteps(p, int(n), text, ch.Val("submit") == true)
		if why != "" {
			return why
		}
		out := []any{}
		for _, s := range steps {
			o := jsonx.NewObject()
			if s.until != "" {
				o.Set("until", s.until)
			} else if s.isText {
				o.Set("text", s.text)
			} else {
				o.Set("keys", strs(s.keys))
			}
			out = append(out, o)
		}
		return out
	case "listWorkspaces":
		snap, ok := parseSnap(c.Val("snapshot"))
		if !ok {
			t.Fatalf("%s: off-shape snapshot", str("name"))
		}
		out := []any{}
		for _, ws := range listWorkspaces(snap) {
			out = append(out, ws.json(nil))
		}
		return out
	case "findWorkspace":
		snap, _ := parseSnap(c.Val("snapshot"))
		old := lookupHome
		defer func() { lookupHome = old }()
		home := str("home")
		lookupHome = func() (string, bool) { return home, true }
		ws, ok := findWorkspace(listWorkspaces(snap), str("query"))
		if !ok {
			t.Fatalf("%s: findWorkspace deferred", str("name"))
		}
		if ws == nil {
			return nil
		}
		return ws.id
	case "taskLine":
		r, _ := jsonx.AsObject(c.Val("result"))
		s := func(k string) string { v, _ := r.Val(k).(string); return v }
		res := &taskResult{pane: s("pane_id"), wsID: s("workspace_id"), ws: s("workspace"), agent: s("agent")}
		res.reused, _ = r.Val("reused").(bool)
		return taskLine(res)
	case "appendAttachmentPaths":
		as, _, ok := parseAttachments(c.Val("attachments"))
		if !ok {
			t.Fatalf("%s: off-shape attachments", str("name"))
		}
		return appendAttachmentPaths(str("task"), as)
	case "keptFlags":
		var argv []string
		for _, a := range c.Val("argv").([]any) {
			argv = append(argv, a.(string))
		}
		kept := keptFlags(str("agent"), argv)
		o := jsonx.NewObject()
		o.Set("kept", strs(kept))
		o.Set("resume", strs(resumeArgs(str("agent"), kept, str("session"))))
		return o
	case "parsePR":
		if p := parsePR(str("json"), str("branch")); p != nil {
			return p.object()
		}
		return nil
	case "rollUpChecks":
		return nullable(rollUpChecks(c.Val("rollup")))
	}
	t.Fatalf("unknown op %q", str("op"))
	return nil
}
