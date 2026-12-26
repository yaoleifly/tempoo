package turnprep

import (
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// electron/presentation-routing.ts. JS's \b under the u flag is ASCII
// word based, as RE2's is.
var (
	presentationWord     = lazyre.New(`(?i)(?:\bpptx?\b|\bpower\s*point\b|\bpresentation\b|\bslide\s*deck\b|\bslides\b|演示文稿|幻灯片|课件)`)
	presentationFile     = lazyre.New(`(?i)\.pptx?(?:\b|$)`)
	presentationCreate   = lazyre.New(`(?i)(?:生成|制作|创建|新建|改写|修改|编辑|优化|美化|做(?:一份|个)?|create|generate|make|build|edit|revise|redesign)`)
	presentationReport   = lazyre.New(`(?i)(?:路演|汇报(?:材料)?|pitch\s*deck|keynote)`)
	presentationMime     = lazyre.New(`(?i)application/(?:vnd\.(?:openxmlformats-officedocument\.presentationml\.presentation|ms-powerpoint)|mspowerpoint)`)
	presentationFieldKey = lazyre.New(`(?i)^(?:name|filename|fileName|path|mime|mimeType|mediaType)$`)
)

// ShouldEnablePresentationSkill is shouldEnablePresentationSkill(userText, parts).
func ShouldEnablePresentationSkill(userText string, parts any) bool {
	text := jsonx.TrimJS(userText)
	if presentationWord.MatchString(text) || presentationFile.MatchString(text) {
		return true
	}
	if presentationCreate.MatchString(text) && presentationReport.MatchString(text) {
		return true
	}
	return containsPresentationAttachment(parts, 0)
}

func presentationString(s string) bool {
	return presentationFile.MatchString(s) || presentationMime.MatchString(s)
}

func containsPresentationAttachment(v any, depth int) bool {
	if depth > 5 || v == nil {
		return false
	}
	if r, ok := v.(jsonx.Raw); ok {
		p, err := jsonx.Parse([]byte(r))
		if err != nil {
			return false
		}
		v = p
	}
	switch x := v.(type) {
	case string:
		return presentationString(x)
	case []any:
		for _, e := range x {
			if containsPresentationAttachment(e, depth+1) {
				return true
			}
		}
		return false
	case []*jsonx.Object:
		for _, e := range x {
			if containsPresentationAttachment(e, depth+1) {
				return true
			}
		}
		return false
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return false
	}
	for _, k := range o.Keys() {
		child := o.Val(k)
		if s, ok := child.(string); ok && presentationFieldKey.MatchString(k) {
			if presentationString(s) {
				return true
			}
			continue
		}
		if containsPresentationAttachment(child, depth+1) {
			return true
		}
	}
	return false
}
