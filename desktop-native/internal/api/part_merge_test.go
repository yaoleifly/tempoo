package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"testing"
)

// samePart fails when got and want differ in what they say; the order of
// Raw's members and how its strings are escaped may differ.
func samePart(t *testing.T, what string, got, want Part) {
	t.Helper()
	val := func(b json.RawMessage) any {
		if len(b) == 0 {
			return nil
		}
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatalf("%s: not JSON: %v: %.200s", what, err, b)
		}
		return v
	}
	if g, w := val(got.Raw), val(want.Raw); !reflect.DeepEqual(g, w) {
		t.Fatalf("%s: raw\n got  %.400s\n want %.400s", what, got.Raw, want.Raw)
	}
	if g, w := val(got.Input), val(want.Input); !reflect.DeepEqual(g, w) || (len(got.Input) == 0) != (len(want.Input) == 0) {
		t.Fatalf("%s: input got %.200s want %.200s", what, got.Input, want.Input)
	}
	if g, w := val(got.Output), val(want.Output); !reflect.DeepEqual(g, w) || (len(got.Output) == 0) != (len(want.Output) == 0) {
		t.Fatalf("%s: output got %.200s want %.200s", what, got.Output, want.Output)
	}
	got.Raw, want.Raw, got.Input, want.Input, got.Output, want.Output = nil, nil, nil, nil, nil, nil
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s:\n got  %+v\n want %+v", what, got, want)
	}
}

var (
	mergeStrings = []string{"", "a", "read file", "<b>&\"quoted\"\\n", "line\nline\ttab", "中文 😀", "\u2028x", `C:\dir\f`, "\x00\x1f"}
	mergeValues  = []string{`null`, `""`, `"ok"`, `{"a":1,"b":[1,2,{"c":"}"}]}`, `[]`, `[ 1 , "]" ]`, `{ "k" : "v\"}" }`, `true`, `1.5e3`,
		`"\u003cp\u003e\u00e9\ud83d\ude00"`, `{"command":"ls -la","description":"x"}`}
)

func randomPart(r *rand.Rand) string {
	pick := func(v []string) string { return v[r.Intn(len(v))] }
	str := func() string { b, _ := json.Marshal(pick(mergeStrings)); return string(b) }
	ms := []string{fmt.Sprintf(`"type":%q`, pick([]string{"tool-Bash", "tool-Read", "dynamic-tool", "text", "reasoning", "file"}))}
	add := func(name, v string) {
		if r.Intn(3) > 0 {
			ms = append(ms, fmt.Sprintf(`%q:%s`, name, v))
		}
	}
	add("toolCallId", str())
	add("toolName", str())
	add("state", pick([]string{`"input-streaming"`, `"output-available"`, `"output-error"`, `null`}))
	add("input", pick(mergeValues))
	add("output", pick(mergeValues))
	add("errorText", str())
	add("parentToolCallId", str())
	add("callProviderMetadata", pick(mergeValues))
	if r.Intn(6) == 0 {
		add("text", str())
	}
	if r.Intn(8) == 0 {
		add("streamingOutput", `{"stdout":"x","stderr":""}`)
	}
	if r.Intn(20) == 0 {
		add("State", `"odd"`)
	}
	if r.Intn(20) == 0 {
		add("state", `"twice"`)
	}
	r.Shuffle(len(ms), func(i, j int) { ms[i], ms[j] = ms[j], ms[i] })
	sep := pick([]string{",", " , ", ",\n  "})
	var b bytes.Buffer
	b.WriteString("{")
	for i, m := range ms {
		if i > 0 {
			b.WriteString(sep)
		}
		b.WriteString(m)
	}
	b.WriteString("}")
	return b.String()
}

// TestMergeMembersIsMerge: taking a part's members as they stand says what
// decoding and encoding the whole part says.
func TestMergeMembersIsMerge(t *testing.T) {
	r := rand.New(rand.NewSource(581))
	fast := 0
	for n := 0; n < 40000; n++ {
		raw := randomPart(r)
		var p Part
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatalf("%v: %s", err, raw)
		}
		for step := 0; step < 3; step++ {
			up := map[string]json.RawMessage{}
			for _, k := range []string{"state", "output", "input", "errorText", "toolName", "asyncAgentLaunched", "parentToolCallId", "callProviderMetadata", "text", "streamingOutput"} {
				if r.Intn(4) != 0 || k == "text" && r.Intn(5) != 0 || k == "streamingOutput" && r.Intn(5) != 0 {
					continue
				}
				switch k {
				case "state", "errorText", "toolName", "parentToolCallId", "text":
					up[k], _ = json.Marshal(mergeStrings[r.Intn(len(mergeStrings))])
				case "streamingOutput":
					up[k] = json.RawMessage(`{"stdout":"more","stderr":"e"}`)
				default:
					up[k] = json.RawMessage(mergeValues[r.Intn(len(mergeValues))])
				}
				if r.Intn(12) == 0 {
					up[k] = nil // taken away
				}
			}
			if r.Intn(5) == 0 && p.IsTool() {
				p.Input = json.RawMessage(`{"ahead":true}`) // a streamed input is ahead of Raw
			}
			got, want := p, p
			before := string(p.Raw)
			done, err := got.mergeMembers(up)
			errWhole := want.mergeWhole(up)
			if !done {
				samePart(t, "left alone", got, p)
				p = want
				continue
			}
			fast++
			if (err != nil) != (errWhole != nil) {
				t.Fatalf("part %s updates %s: err %v, whole %v", raw, up, err, errWhole)
			}
			if err != nil {
				break
			}
			samePart(t, fmt.Sprintf("part %s updates %s", before, up), got, want)
			if string(p.Raw) != before {
				t.Fatal("the merge wrote into the old part's bytes")
			}
			p = got
		}
	}
	if fast < 40000 {
		t.Fatalf("only %d of the merges took the short way", fast)
	}
}

// TestAppendToInput: a streamed input grows as it does when decoded whole.
func TestAppendToInput(t *testing.T) {
	for _, in := range []string{``, `{}`, `{"command":"ls"}`, `{"command":""}`, `{ "a" : 1 , "command" : "a\"b" }`, `{"command":"中\u00e9"}`, `{"command":5}`,
		`{"command":null}`, `{"a":{"command":"no"}}`, `[1]`, `"x"`, `{"command":"a","command":"b"}`} {
		for _, text := range append(mergeStrings, "x\ud7ffy", "</script>") {
			old := map[string]any{}
			if in != "" && json.Unmarshal([]byte(in), &old) != nil || old == nil {
				old = map[string]any{}
			}
			cur, _ := old["command"].(string)
			old["command"] = cur + text
			got, ok := appendToInput(json.RawMessage(in), "command", text)
			if !ok {
				continue
			}
			var v map[string]any
			if err := json.Unmarshal(got, &v); err != nil {
				t.Fatalf("%s + %q: %v: %s", in, text, err, got)
			}
			if !reflect.DeepEqual(v, old) {
				t.Fatalf("%s + %q = %s, want %v", in, text, got, old)
			}
		}
	}
	if _, ok := appendToInput(json.RawMessage(`{"command":"ls"}`), "command", " -la"); !ok {
		t.Fatal("a plain append took the long way")
	}
}

// TestDecodeDeltaEvent: the one-pass read finds what json.Unmarshal finds.
func TestDecodeDeltaEvent(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	fast := 0
	for n := 0; n < 20000; n++ {
		pick := func(v []string) string { return v[r.Intn(len(v))] }
		var ds []string
		for i := r.Intn(4); i >= 0; i-- {
			ms := []string{}
			add := func(name, v string) {
				if r.Intn(2) == 0 {
					ms = append(ms, fmt.Sprintf(`%q:%s`, name, v))
				}
			}
			str := func() string { b, _ := json.Marshal(pick(mergeStrings)); return string(b) }
			add("type", `"tool_output_set"`)
			add("streamEpoch", str())
			add("seq", pick([]string{"1", "0", "-3", "99999", "null"}))
			add("partIndex", pick([]string{"0", "7", "null"}))
			add("partType", `"text"`)
			add("text", str())
			add("toolCallId", str())
			add("inputKey", str())
			add("output", pick(mergeValues))
			add("input", pick(mergeValues))
			add("state", str())
			add("errorText", str())
			add("part", randomPart(r))
			add("updates", `{"state":"x","output":{"a":[1]}}`)
			add("asyncAgentLaunched", pick([]string{"true", "false", "null"}))
			add("stream", pick([]string{`{"stdout":"x"}`, `null`}))
			add("metadata", pick([]string{`{"model":"m","usage":{"inputTokens":3}}`, `null`}))
			add("notAField", pick(mergeValues))
			if r.Intn(30) == 0 {
				add("Text", str())
			}
			r.Shuffle(len(ms), func(i, j int) { ms[i], ms[j] = ms[j], ms[i] })
			b := "{"
			for i, m := range ms {
				if i > 0 {
					b += pick([]string{",", ", "})
				}
				b += m
			}
			ds = append(ds, b+"}")
		}
		data := `{"messageId":"m1","threadId":"t1","deltas":[`
		for i, d := range ds {
			if i > 0 {
				data += ","
			}
			data += d
		}
		data += `],"context":{"threadId":"t2","subagentMessageId":"s"}}`
		if n%50 == 0 {
			data = pick([]string{`null`, `{}`, `{"deltas":null}`, `{"deltas":[]}`, `{"threadId":"\u0061","deltas":[null]}`, `[]`, `{"deltas":{}}`})
		}
		var want DeltaEvent
		errWant := json.Unmarshal([]byte(data), &want)
		got, err := DecodeDeltaEvent([]byte(data))
		if (err != nil) != (errWant != nil) {
			t.Fatalf("%s: err %v, want %v", data, err, errWant)
		}
		if err == nil && !reflect.DeepEqual(got, want) {
			t.Fatalf("%s:\n got  %+v\n want %+v", data, got, want)
		}
		if _, ok := scanDeltaEvent([]byte(data)); ok {
			fast++
		}
	}
	if fast < 15000 {
		t.Fatalf("only %d of 20000 events were read in one pass", fast)
	}
}

// TestSameOutputAgainChangesNothing: a server that sends every string output
// again with each word costs a comparison, not a merge (#581).
func TestSameOutputAgainChangesNothing(t *testing.T) {
	var p Part
	if err := json.Unmarshal([]byte(`{"type":"tool-Read","toolCallId":"c1","state":"output-available","input":{"p":1},"output":"text \u003c"}`), &p); err != nil {
		t.Fatal(err)
	}
	same := Delta{Type: "tool_output_set", ToolCallID: "c1", State: "output-available", Output: p.Output}
	if !toolOutputSame(&p, same) {
		t.Fatal("the same output is taken for a new one")
	}
	for what, change := range map[string]func(*Delta){
		"output": func(d *Delta) { d.Output = json.RawMessage(`"other"`) },
		"none":   func(d *Delta) { d.Output = nil },
		"state":  func(d *Delta) { d.State = "output-error" },
		"error":  func(d *Delta) { d.ErrorText = "x" },
		"input":  func(d *Delta) { d.Input = json.RawMessage(`{"p":2}`) },
		"parent": func(d *Delta) { d.ParentToolCallID = "c0" },
		"async":  func(d *Delta) { d.AsyncAgentLaunched = true },
	} {
		d := same
		change(&d)
		if toolOutputSame(&p, d) {
			t.Fatalf("a new %s is taken for what the part says", what)
		}
	}
}
