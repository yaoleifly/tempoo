package turnprep

// G7 part 6c(b), group 2: the turn_prompt skills section's body
// (electron/turn-skills.ts turnSkillsGoBody over prepareTurn's
// turnSkillsRequest), built from Go's state.

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// AutoSkillSelection is AUTO_SKILL_SELECTION.
const AutoSkillSelection = "__auto_skill__"

// AutoSkills is autoSkills (electron/turn-skill-gate.ts): whether the turn's
// skills are picked for it, from the thread's skillIds and settings.chat.
// defaultSkillSelection (nil: unset, which is auto).
func AutoSkills(threadSkillIDs, defaultSelection any) bool {
	def, isStr := "auto", true
	if defaultSelection != nil {
		def, isStr = defaultSelection.(string)
	}
	switch threadSkillIDs {
	case AutoSkillSelection:
		return true
	case nil:
		return isStr && def == "auto"
	case AutoToolSelection:
		// The desktop wrote the tools' marker here until 0.4.3084, both for
		// Auto and for the "all" default (postmortem 576).
		return !isStr || def != "all"
	}
	return false
}

// SkillsAnalysis is the skills answer Go gave the turn's turn_analyses.
type SkillsAnalysis struct {
	// Asked: the frame had a skills section (Go ran it, or fell back).
	Asked bool
	// Answer is the section's answer ({result}|{fallback}|{timeout}).
	Answer any
}

// SkillsBodyInputs is what the skills body reads.
type SkillsBodyInputs struct {
	ThreadID      string
	WorkspacePath string
	HasThread     bool
	// ThreadSkillIDs is the thread row's skillIds (parsed; nil for none).
	ThreadSkillIDs any
	// Settings: chat.defaultSkillSelection (raw, nil when unset) and
	// listUnpickedSkills === false.
	DefaultSelection any
	HideOthers       bool
	Cron             bool
	ForceNoTools     bool
	// ACP is provider?.type === 'acp' (G279c).
	ACP bool
	// Allow is getSkillAllowList: the boundary's list, lowercased (nil:
	// unrestricted).
	Allow []string
	// RawUserText is extractTextFromUIMessage of the turn's last user
	// message; Parts its parts.
	RawUserText string
	Parts       any
	// Analysis is the turn_analyses skills answer (nil: no frame).
	Analysis *SkillsAnalysis
	// NoToolModel: neither chat.skillModel nor getEffectiveToolModel names
	// a model, so an analysis Node runs answers no skills.
	NoToolModel bool
	// Enabled are the cache's enabled skills (getAllSkills order) with
	// Offered whether an offer gate lets each through.
	Enabled []OfferedSkill
}

// OfferedSkill is one enabled skill of the cache.
type OfferedSkill struct {
	ID, Name string
	Offered  bool
}

// SkillsBody builds the skills body.
func SkillsBody(in SkillsBodyInputs) Body {
	// parsedSettings?.chat?.defaultSkillSelection ?? 'auto'
	def, isStr := "auto", true
	if in.DefaultSelection != nil {
		def, isStr = in.DefaultSelection.(string)
	}
	auto := AutoSkills(in.ThreadSkillIDs, in.DefaultSelection)
	if in.Cron {
		auto = false
	}
	// Node loads the skills (and so the split below) only for a turn with
	// text when it selects them itself.
	if auto && jsonx.TrimJS(in.RawUserText) == "" {
		return Body{Why: "auto skills with no typed text (Node may not reload its skills)"}
	}
	var allowSet map[string]bool
	if in.Allow != nil {
		allowSet = map[string]bool{}
		for _, n := range in.Allow {
			allowSet[n] = true
		}
	}
	analysisOffered := 0
	enabled, unoffered := []any{}, []any{}
	for _, sk := range in.Enabled {
		if sk.Offered {
			enabled = append(enabled, sk.ID)
			if allowSet == nil || allowSet[strings.ToLower(sk.Name)] {
				if allowSet != nil && !isASCIIString(sk.Name) {
					return Body{Why: "a non-ASCII skill name under a project allow-list"}
				}
				analysisOffered++
			}
		} else {
			unoffered = append(unoffered, sk.ID)
		}
	}
	var analysis any
	switch a := in.Analysis; {
	case a != nil && a.Asked:
		ans, _ := jsonx.AsObject(a.Answer)
		switch {
		case ans == nil:
			return Body{Why: "skills analysis: no answer"}
		case ans.Has("result"):
			if r, ok := jsonx.AsObject(ans.Val("result")); ok && r.Has("skillIds") {
				analysis = r.Val("skillIds")
			}
		case ans.Val("timeout") == true:
		default:
			return Body{Why: "skills analysis: Node ran its own (Go's fallback)"}
		}
	case auto && analysisOffered > 0 && in.NoToolModel:
		analysis = []any{} // analyzeSkillsForMessage: "No tool model configured"
	case auto && analysisOffered > 0:
		return Body{Why: "skills analysis ran in Node"}
	}
	b := jsonx.NewObject()
	b.Set("threadId", in.ThreadID)
	b.Set("workspacePath", in.WorkspacePath)
	b.Set("hasThread", in.HasThread)
	b.Set("auto", auto)
	b.Set("analysisSkillIds", analysis)
	b.Set("presentation", auto && ShouldEnablePresentationSkill(in.RawUserText, in.Parts))
	b.Set("threadSkillIds", in.ThreadSkillIDs)
	if !isStr {
		def = ""
	}
	b.Set("defaultSkillSelection", def)
	b.Set("hideOtherSkills", in.HideOthers)
	if in.Allow != nil {
		l := make([]any, len(in.Allow))
		for i, n := range in.Allow {
			l[i] = n
		}
		b.Set("allow", l)
	} else {
		b.Set("allow", nil)
	}
	b.Set("forceNoTools", in.ForceNoTools)
	b.Set("acp", in.ACP)
	b.Set("enabledIds", enabled)
	b.Set("unofferedIds", unoffered)
	return Body{Value: b}
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// AllowList is getSkillAllowList over the boundary's list: lowercased,
// first occurrence kept (a Set's order); nil for none. ok false when a
// name is not ASCII (String#toLowerCase is not strings.ToLower there).
func AllowList(list []string) ([]string, bool) {
	if len(list) == 0 {
		return nil, true
	}
	seen := map[string]bool{}
	out := []string{}
	for _, n := range list {
		if !isASCIIString(n) {
			return nil, false
		}
		l := strings.ToLower(n)
		if !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	return out, true
}
