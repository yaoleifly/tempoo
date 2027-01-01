package turns

import (
	"reflect"
	"testing"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/turnprompt"
)

// The cases of electron/turnContext.test.ts, plus string content and a
// message without a text part.
func tcUser(text string) ai.ModelMessage {
	return ai.ModelMessage{Role: "user", Parts: []ai.ModelPart{ai.TextPart(text)}}
}

func tcAssistant(text string) ai.ModelMessage {
	return ai.ModelMessage{Role: "assistant", Parts: []ai.ModelPart{ai.TextPart(text)}}
}

func TestApplyTurnContext(t *testing.T) {
	m := tcUser("hi")
	applyTurnContext(&m, turnContext{memory: "MEM", dynamic: "DYN"})
	want := []ai.ModelPart{ai.TextPart("[Context: DYN]\n\nMEM"), ai.TextPart("hi")}
	if !reflect.DeepEqual(m.Parts, want) {
		t.Fatalf("parts = %#v", m.Parts)
	}
	s := ai.UserMessage("hi")
	applyTurnContext(&s, turnContext{memory: "MEM", dynamic: "DYN"})
	if s.Content != "[Context: DYN]\n\nMEM\n\nhi" || s.HasParts() {
		t.Fatalf("string content = %q", s.Content)
	}
	img := ai.ModelMessage{Role: "user", Parts: []ai.ModelPart{{Type: "image", Data: "x"}}}
	applyTurnContext(&img, turnContext{dynamic: "D"})
	if len(img.Parts) != 2 || !reflect.DeepEqual(img.Parts[0], ai.TextPart("[Context: D]")) {
		t.Fatalf("no text part: %#v", img.Parts)
	}
	// The part keeps its other fields; the caller's slice is not written.
	orig := []ai.ModelPart{{Type: "text", Text: "a", ProviderOptions: provider.ProviderOptions{"x": nil}}}
	keep := ai.ModelMessage{Role: "user", Parts: orig}
	applyTurnContext(&keep, turnContext{dynamic: "D"})
	if keep.Parts[0].Text != "[Context: D]\n\na" || keep.Parts[0].ProviderOptions == nil || orig[0].Text != "a" {
		t.Fatalf("part = %#v, orig %#v", keep.Parts[0], orig[0])
	}
}

func TestPlaceTurnContexts(t *testing.T) {
	file := "\n\nFILE-BASED MEMORY — FILE"
	fresh := turnContext{memory: "MEM2", dynamic: "date2" + file}

	saved := map[string]turnContext{"u1": {memory: "MEM1", dynamic: "date1"}}
	first := []ai.ModelMessage{tcUser("one")}
	placeTurnContexts(first, []string{"u1"}, saved, fresh, file, nil)
	second := []ai.ModelMessage{tcUser("one"), tcAssistant("ok"), tcUser("two")}
	c, isNew, ok := placeTurnContexts(second, []string{"u1", "u2"}, saved, fresh, file, nil)
	if !reflect.DeepEqual(second[0], first[0]) || c != fresh || !isNew || !ok {
		t.Fatalf("replay: %#v vs %#v; %v %v %v", second[0], first[0], c, isNew, ok)
	}

	cont := []ai.ModelMessage{tcUser("one"), tcAssistant("calling a tool")}
	c, isNew, _ = placeTurnContexts(cont, []string{"u1"}, saved, fresh, file, nil)
	if c != saved["u1"] || isNew || cont[0].Parts[0].Text != "[Context: date1]\n\nMEM1" {
		t.Fatalf("continuing: %v %v %q", c, isNew, cont[0].Parts[0].Text)
	}

	dup := map[string]turnContext{"u1": {memory: "MEM2", dynamic: "date1" + file}}
	c, _, _ = placeTurnContexts([]ai.ModelMessage{tcUser("one"), tcAssistant("ok"), tcUser("two")}, []string{"u1", "u2"}, dup, fresh, file, nil)
	if c != (turnContext{memory: "", dynamic: "date2"}) {
		t.Fatalf("dedupe: %#v", c)
	}

	unknown := []ai.ModelMessage{tcUser("one"), tcAssistant("ok"), tcUser("two")}
	placeTurnContexts(unknown, []string{"u0", "u1", "u2"}, map[string]turnContext{"u1": {dynamic: "date1"}}, fresh, file, nil)
	if !reflect.DeepEqual(unknown[0], tcUser("one")) {
		t.Fatalf("unknown pairing touched the first message: %#v", unknown[0])
	}

	if _, _, ok := placeTurnContexts([]ai.ModelMessage{tcAssistant("x")}, []string{"u1"}, nil, fresh, file, nil); ok {
		t.Fatal("no user message: want Node's null")
	}
}

// The skills picked and the cards of the objects mentioned are said once, and
// again only when they change or the message that said them is gone.
func TestPlaceTurnContextsOnce(t *testing.T) {
	a, a2, r := "<a>\n1\n</a>", "<a>\n1\n2\n</a>", "<r>\nrules\n</r>"
	saved := map[string]turnContext{}
	ask := func(id string, ids []string, once ...string) string {
		var msgs []ai.ModelMessage
		for range ids {
			msgs = append(msgs, tcUser("q"), tcAssistant("ok"))
		}
		msgs = append(msgs, tcUser("q"))
		c, _, _ := placeTurnContexts(msgs, append(append([]string{}, ids...), id), saved, turnContext{dynamic: "date"}, "", once)
		saved[id] = c
		return c.dynamic
	}
	for _, tc := range []struct {
		name, id string
		earlier  []string
		once     []string
		want     string
	}{
		{"first", "u1", nil, []string{a, r}, "date\n\n" + a + "\n\n" + r},
		{"unchanged", "u2", []string{"u1"}, []string{a, r}, "date"},
		{"one grew", "u3", []string{"u1", "u2"}, []string{a2, r}, "date\n\n" + a2},
		{"back to an older one: the newer one is what stands", "u4", []string{"u1", "u2", "u3"}, []string{a, r}, "date\n\n" + a},
		{"compacted away", "u5", []string{"u4"}, []string{a, r}, "date\n\n" + r},
	} {
		if got := ask(tc.id, tc.earlier, tc.once...); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// What was said once stands until something else of its kind was said after
// it: a note or a list that changed and changed back is said again, while an
// unchanged one is not (X: @ycyc0421).
func TestPlaceTurnContextsFileMemoryStands(t *testing.T) {
	mem := func(day, notes string) string {
		return "\n\nFILE-BASED MEMORY — Today is " + day + ".\n\n" + notes
	}
	a, b := mem("Monday", "- deploy to blue"), mem("Monday", "- deploy to green")
	longer := a + "\n- ask before pushing"
	nextDay := mem("Tuesday", "- deploy to blue")
	plain := "\n\nMEMORY — What you remember from earlier conversations:\n- blue"
	thread, tags := "\n\nTHREAD ID - t1", "\n\n<active_tasks>\nx\n</active_tasks>"
	for _, tc := range []struct {
		name    string
		earlier []string
		file    string
		said    bool // again, in this turn
	}{
		{"never said", []string{"date"}, a, true},
		{"unchanged", []string{"date" + a, "date"}, a, false},
		{"unchanged, other sections behind it", []string{"date" + a + thread + tags}, a, false},
		{"unchanged, a once block behind it", []string{"date" + a + tags}, a, false},
		{"changed", []string{"date" + a}, b, true},
		{"changed and changed back", []string{"date" + a, "date" + b}, a, true},
		{"back, then unchanged", []string{"date" + a, "date" + b, "date" + a, "date"}, a, false},
		{"twice unchanged, then the other", []string{"date" + a, "date", "date" + b, "date"}, a, true},
		{"a new day", []string{"date" + a}, nextDay, true},
		{"one line fewer", []string{"date" + longer}, a, true},
		{"the copies were compacted away", []string{"date"}, a, true},
		{"plain chat memory, unchanged", []string{"date" + plain}, plain, false},
		{"another kind of memory said later", []string{"date" + a, "date" + plain}, a, false},
	} {
		var msgs []ai.ModelMessage
		var ids []string
		saved := map[string]turnContext{}
		for i, d := range tc.earlier {
			id := string(rune('a' + i))
			ids, saved[id] = append(ids, id), turnContext{dynamic: d}
			msgs = append(msgs, tcUser("q"), tcAssistant("ok"))
		}
		c, _, _ := placeTurnContexts(append(msgs, tcUser("q")), append(ids, "now"), saved, turnContext{dynamic: "date" + tc.file + thread}, tc.file, nil)
		want := "date" + thread
		if tc.said {
			want = "date" + tc.file + thread
		}
		if c.dynamic != want {
			t.Errorf("%s: %q, want %q", tc.name, c.dynamic, want)
		}
	}
}

// The task list rides once until it changes; that none is left is said only
// to a history that names some (X: @ycyc0421).
func TestPlaceTurnContextsTasks(t *testing.T) {
	list := func(s string) string { return "<active_tasks>\nACTIVE TASKS — " + s + "\n</active_tasks>" }
	one, two, none := list("1. ship"), list("1. ship\n2. reply"), turnprompt.NoTasksBlock
	for _, tc := range []struct {
		name    string
		earlier []string
		block   string
		said    bool
	}{
		{"a fresh chat without tasks", nil, none, false},
		{"never any", []string{"date", "date"}, none, false},
		{"the first list", []string{"date"}, one, true},
		{"unchanged", []string{"date\n\n" + one, "date"}, one, false},
		{"one more", []string{"date\n\n" + one}, two, true},
		{"back to one", []string{"date\n\n" + one, "date\n\n" + two}, one, true},
		{"all done", []string{"date\n\n" + one, "date"}, none, true},
		{"all done, said", []string{"date\n\n" + one, "date\n\n" + none, "date"}, none, false},
		{"all done after the old inline list", []string{"date\n\nACTIVE TASKS — 1. ship\n\nTHREAD ID - t1"}, none, true},
		{"the list was compacted away", []string{"date"}, one, true},
	} {
		var msgs []ai.ModelMessage
		var ids []string
		saved := map[string]turnContext{}
		for i, d := range tc.earlier {
			id := string(rune('a' + i))
			ids, saved[id] = append(ids, id), turnContext{dynamic: d}
			msgs = append(msgs, tcUser("q"), tcAssistant("ok"))
		}
		c, _, _ := placeTurnContexts(append(msgs, tcUser("q")), append(ids, "now"), saved, turnContext{dynamic: "date"}, "", []string{tc.block})
		want := "date"
		if tc.said {
			want += "\n\n" + tc.block
		}
		if c.dynamic != want {
			t.Errorf("%s: %q, want %q", tc.name, c.dynamic, want)
		}
	}
}

func TestTurnContextsChildEnv(t *testing.T) {
	for _, tc := range []struct {
		key  string
		want bool
	}{{"", true}, {"ALMA_NODE_GEN_TURN_CONTEXTS", false}, {"ALMA_NODE_GEN_OWNER", false}, {"ALMA_NODE_GEN_REGISTRY", false}} {
		if tc.key != "" {
			t.Setenv(tc.key, "1")
		}
		env := TurnContextsChildEnv([]string{"A=1", TurnContextsEnv + "=1"}, true)
		got := len(env) == 2 && env[1] == TurnContextsEnv+"=1"
		if got != tc.want || env[0] != "A=1" {
			t.Fatalf("%s: env %v", tc.key, env)
		}
		if tc.key != "" {
			t.Setenv(tc.key, "")
		}
	}
	if env := TurnContextsChildEnv(nil, false); len(env) != 0 {
		t.Fatalf("no go turns: %v", env)
	}
}
