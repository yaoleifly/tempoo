package turnprep

// G7 step 4.2c: the turn's usedMemories, effectiveSkillIds and
// effectiveToolKeys, and the finalize window's selections
// (postGenSelections, electron/server.ts), built from Go's own answers to the
// prepare's frames: the memory retrieval of the turn_analyses, the skills
// section of the turn_prompt and the keys of the turn_tools that name the
// prepareId. Each is compared with turn_run's and adopted when they agree.
// The window's perfOffsetMs and generationRequestedAt are Node's clock and
// stay Node's.

import (
	"bytes"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// MemoryAnswer is usedMemories from a turn_analyses memory answer
// (Go's): its result's list, [] after a timeout (Node's noMemories), or why
// Node read its own.
func MemoryAnswer(v any) ([]any, string) {
	sec, ok := jsonx.AsObject(v)
	switch {
	case v == nil:
		return nil, "memory retrieval not asked of Go"
	case !ok:
		return nil, "a memory answer that is not an object"
	case sec.Val("timeout") == true:
		return []any{}, ""
	case !sec.Has("result"):
		return nil, "Go fell back"
	}
	res, ok := jsonx.AsObject(sec.Val("result"))
	if !ok {
		return nil, "a memory result that is not an object"
	}
	l, ok := res.Val("usedMemories").([]any)
	if !ok {
		return nil, "no usedMemories list"
	}
	return l, ""
}

// SkillsAnswer is effectiveSkillIds from a turn_prompt skills answer (Go's).
func SkillsAnswer(v any) ([]string, string) {
	sec, ok := jsonx.AsObject(v)
	switch {
	case v == nil:
		return nil, "no skills section"
	case !ok || !sec.Has("result"):
		return nil, "Go fell back"
	}
	res, ok := jsonx.AsObject(sec.Val("result"))
	if !ok {
		return nil, "a skills result that is not an object"
	}
	ids, ok := stringList(res.Val("skillIds"))
	if !ok {
		return nil, "no skillIds list"
	}
	return ids, ""
}

// KeysAnswer is effectiveToolKeys from a turn_tools keys answer (Go's);
// toolKeys is the turn's (the frame's), whose "__auto__" makes the keys
// autoSelectedTools.
func KeysAnswer(v, toolKeys any) (keys []string, auto bool, why string) {
	tk, ok := stringList(toolKeys) // absent: the turn's toolKeys are undefined
	if !ok && toolKeys != nil {
		return nil, false, "toolKeys that are not strings"
	}
	for _, k := range tk {
		auto = auto || k == "__auto__"
	}
	// Tools picked by hand: the keys are turnToolKeys' without the
	// analysis; gateChosenTools narrows them at turn_run (applyChosen).
	sec, ok := jsonx.AsObject(v)
	if !ok || !sec.Has("result") {
		return nil, false, "no keys answer"
	}
	res, ok := jsonx.AsObject(sec.Val("result"))
	if !ok {
		return nil, false, "a keys result that is not an object"
	}
	keys, ok = stringList(res.Val("effectiveToolKeys"))
	if !ok {
		return nil, false, "no effectiveToolKeys list"
	}
	return keys, auto, ""
}

// ActiveToolsAnswer is the keys answer's initialActiveTools (nil: unset).
func ActiveToolsAnswer(v any) []string { return keysList(v, "initialActiveTools") }

// LaterToolsAnswer is the keys answer's laterTools: new picks a long thread
// names instead of loading (turnkeys LongThreadTokens).
func LaterToolsAnswer(v any) []string { return keysList(v, "laterTools") }

func keysList(v any, key string) []string {
	sec, _ := jsonx.AsObject(v)
	if sec == nil {
		return nil
	}
	res, _ := jsonx.AsObject(sec.Val("result"))
	if res == nil {
		return nil
	}
	l, _ := stringList(res.Val(key))
	return l
}

func stringList(v any) ([]string, bool) {
	switch l := v.(type) {
	case []string:
		return l, true
	case []any:
		out := make([]string, 0, len(l))
		for _, e := range l {
			s, ok := e.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	return nil, false
}

// BuildSelections is postGenSelections: the auto-selected tools (a turn
// with "__auto__"), the skills' ids and names (name: skillsManager's, else
// the id) and the used memories as {id, content, type: "used"}.
func BuildSelections(keys []string, auto bool, skillIDs []string, name func(id string) string, memories []any) *jsonx.Object {
	o := jsonx.NewObject()
	if len(keys) > 0 && auto {
		o.Set("autoSelectedTools", stringsAny(keys))
	}
	if len(skillIDs) > 0 {
		o.Set("autoSelectedSkills", stringsAny(skillIDs))
		names := make([]any, len(skillIDs))
		for i, id := range skillIDs {
			names[i] = id
			if n := name(id); n != "" {
				names[i] = n
			}
		}
		o.Set("autoSelectedSkillNames", names)
	}
	if len(memories) > 0 {
		l := make([]any, 0, len(memories))
		for _, m := range memories {
			mo, _ := jsonx.AsObject(m)
			e := jsonx.NewObject()
			if mo != nil && mo.Has("id") {
				e.Set("id", mo.Val("id"))
			}
			if mo != nil && mo.Has("content") {
				e.Set("content", mo.Val("content"))
			}
			e.Set("type", "used")
			l = append(l, e)
		}
		o.Set("usedMemories", l)
	}
	return o
}

func checkMemories(q *Request, p *nodebridge.TurnPrepareResponse) Outcome {
	o := Outcome{Part: "used memories"}
	if q.MemoriesWhy != "" || q.Memories == nil {
		o.Why = q.MemoriesWhy
		if o.Why == "" {
			o.Why = "memory retrieval not asked of Go"
		}
		return o
	}
	a, b := jsonx.Marshal(q.Memories), []byte(p.UsedMemories)
	if !bytes.Equal(a, b) {
		o.Diff = firstDiff(a, b)
		return o
	}
	o.Agrees = true
	p.UsedMemories = a // adopted
	return o
}

func checkSkillIDs(q *Request, p *nodebridge.TurnPrepareResponse) Outcome {
	o := Outcome{Part: "skill ids"}
	if q.SkillsWhy != "" || q.SkillIDs == nil {
		o.Why = q.SkillsWhy
		if o.Why == "" {
			o.Why = "no skills section"
		}
		return o
	}
	a, b := jsonx.Marshal(stringsAny(q.SkillIDs)), jsonx.Marshal(stringsAny(p.EffectiveSkillIDs))
	if !bytes.Equal(a, b) {
		o.Diff = firstDiff(a, b)
		return o
	}
	o.Agrees = true
	p.EffectiveSkillIDs = append([]string{}, q.SkillIDs...) // adopted
	return o
}

func checkToolKeys(q *Request, p *nodebridge.TurnPrepareResponse) Outcome {
	o := Outcome{Part: "tool keys"}
	if q.KeysWhy != "" || q.Keys == nil {
		o.Why = q.KeysWhy
		if o.Why == "" {
			o.Why = "no turn_tools"
		}
		return o
	}
	if q.chosenWhy != "" {
		o.Why = q.chosenWhy
		return o
	}
	keys := q.effectiveKeys()
	a, b := jsonx.Marshal(stringsAny(keys)), jsonx.Marshal(stringsAny(p.EffectiveToolKeys))
	if !bytes.Equal(a, b) {
		o.Diff = firstDiff(a, b)
		return o
	}
	o.Agrees = true
	p.EffectiveToolKeys = append([]string{}, keys...) // adopted
	return o
}

// checkSelections runs after the three above: Go's selections from Go's
// parts, compared with the finalize window's (sent when the window is Go's).
func checkSelections(q *Request, p *nodebridge.TurnPrepareResponse, parts []Outcome) Outcome {
	o := Outcome{Part: "selections"}
	for _, x := range parts {
		if !x.Agrees {
			o.Why = x.Part + " not Go's"
			return o
		}
	}
	name := q.SkillName
	if name == nil {
		name = func(string) string { return "" }
	}
	a := jsonx.Marshal(BuildSelections(q.effectiveKeys(), q.Auto, q.SkillIDs, name, q.Memories))
	b := []byte(p.FinalizeWindow.Selections)
	if !bytes.Equal(a, b) {
		o.Diff = firstDiff(a, b)
		return o
	}
	o.Agrees = true
	p.FinalizeWindow.Selections = a // adopted
	return o
}

// SystemCache, set by package turns, is buildSystemWithCacheControl as
// JSON (turns/promptcache.go).
var SystemCache func(systemPrompt, providerType string) []byte

// checkSystemCache compares the system messages with their cache markers
// when Node placed them (promptCacheInGo: Go's runner places them already).
func checkSystemCache(p *nodebridge.TurnPrepareResponse) (Outcome, bool) {
	if p.PromptCacheInGo || SystemCache == nil {
		return Outcome{}, false
	}
	o := Outcome{Part: "system cache"}
	a, b := SystemCache(p.SystemPrompt, p.EffectiveProviderType), []byte(p.SystemWithCache)
	if !bytes.Equal(a, b) {
		o.Diff = firstDiff(a, b)
		return o, true
	}
	o.Agrees = true
	p.SystemWithCache = a // adopted
	return o, true
}
