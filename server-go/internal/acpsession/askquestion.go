package acpsession

import (
	"sort"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// acp-ask-user-question.ts: Claude's AskUserQuestion (and Codex's
// requestUserInput) arrives over ACP as a form elicitation (elicitation/create)
// or, from older agents, as questions under a session/request_permission's
// _meta. Both parse into one UI shape, and the answers fold back into the wire
// response the agent expects. Inputs are JSON values as jsjson.Decode gives
// them (objects keep their key order) or plain map[string]any.

// QuestionOption is AskUserQuestionOption.
type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Preview     string `json:"preview,omitempty"`
}

// QuestionItem is AskUserQuestionItem.
type QuestionItem struct {
	Header            string           `json:"header"`
	Question          string           `json:"question"`
	MultiSelect       bool             `json:"multiSelect"`
	AllowCustomAnswer bool             `json:"allowCustomAnswer"`
	IsSecret          *bool            `json:"isSecret,omitempty"`
	Options           []QuestionOption `json:"options"`
}

// QuestionAnswer is AskUserQuestionAnswer.
type QuestionAnswer struct {
	Selected []string `json:"selected"`
	Custom   string   `json:"custom,omitempty"`
}

// ParsedQuestion is AskUserQuestionParsed.
type ParsedQuestion struct {
	Source          string         `json:"source"` // claude | codex
	Kind            string         `json:"kind"`   // elicitation | permission
	Questions       []QuestionItem `json:"questions"`
	FieldKeys       []string       `json:"fieldKeys"`
	CustomFieldKeys []*string      `json:"customFieldKeys"`
	AnswerKeys      []string       `json:"answerKeys"`
	// OptionValues: per question, the wire value (const) of each option shown
	// by its title (MCP's oneOf; agy's consts are "1", "2", …).
	OptionValues []map[string]string `json:"optionValues,omitempty"`
}

// jrec is a JSON object, ordered when it came from jsjson.
type jrec struct {
	o *jsjson.Object
	m map[string]any
}

func asRec(v any) (jrec, bool) {
	switch x := v.(type) {
	case *jsjson.Object:
		return jrec{o: x}, x != nil
	case map[string]any:
		return jrec{m: x}, x != nil
	}
	return jrec{}, false
}

func (r jrec) get(k string) any {
	if r.o != nil {
		v, _ := r.o.Get(k)
		return v
	}
	return r.m[k]
}

func (r jrec) has(k string) bool {
	if r.o != nil {
		return r.o.Has(k)
	}
	_, ok := r.m[k]
	return ok
}

func (r jrec) keys() []string {
	if r.o != nil {
		return r.o.Keys()
	}
	ks := make([]string, 0, len(r.m))
	for k := range r.m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func (r jrec) str(k string) (string, bool) {
	s, ok := r.get(k).(string)
	return s, ok
}

const optionMetaKey = "_claude/askUserQuestionOption"

func enumOptionSource(prop jrec) []any {
	if a, ok := prop.get("oneOf").([]any); ok {
		return a
	}
	if a, ok := prop.get("enum").([]any); ok {
		return a
	}
	if items, ok := asRec(prop.get("items")); ok {
		if a, ok := items.get("anyOf").([]any); ok {
			return a
		}
		if a, ok := items.get("enum").([]any); ok {
			return a
		}
	}
	return nil
}

func isFreeText(prop jrec) bool {
	_, oneOf := prop.get("oneOf").([]any)
	_, enum := prop.get("enum").([]any)
	return prop.get("type") == "string" && !oneOf && !enum
}

// agyFreeQuestion is agy-acp's question without options: a plain text field
// under a question's own key (q0, q1, …), not the "other" beside one.
var agyFreeQuestion = lazyre.New(`^q\d+$`)

func isMultiSelect(prop jrec) bool {
	_, items := asRec(prop.get("items"))
	return prop.get("type") == "array" || items
}

func parseElicitationOptions(src []any) ([]QuestionOption, map[string]string) {
	out := []QuestionOption{}
	values := map[string]string{}
	for _, e := range src {
		if s, ok := e.(string); ok {
			out = append(out, QuestionOption{Label: s})
			continue
		}
		r, ok := asRec(e)
		if !ok {
			continue
		}
		label, ok := r.str("const")
		if !ok {
			continue
		}
		title, _ := r.str("title")
		var desc, preview string
		descSet := false
		if meta, ok := asRec(r.get("_meta")); ok {
			if d, ok := asRec(meta.get(optionMetaKey)); ok {
				desc, descSet = d.str("description")
				preview, _ = d.str("preview")
			}
		}
		// Claude: "label — description". Any other title is the option's
		// display name and the agent wants the const back (Discord: tovelo).
		if title != "" && title != label {
			if rest, ok := strings.CutPrefix(title, label+" — "); ok {
				if !descSet {
					desc = rest
				}
			} else if !descSet && !hasLabel(out, title) {
				values[title] = label
				label = title
			}
		}
		out = append(out, QuestionOption{Label: label, Description: desc, Preview: preview})
	}
	return out, values
}

func hasLabel(opts []QuestionOption, label string) bool {
	for _, o := range opts {
		if o.Label == label {
			return true
		}
	}
	return false
}

// ParseElicitation is parseAskUserQuestionElicitation: nil for an
// elicitation that is not AskUserQuestion-shaped (url mode, or a form with
// neither a choice nor one of agy-acp's own text questions).
func ParseElicitation(request any) *ParsedQuestion {
	req, ok := asRec(request)
	if !ok || req.get("mode") != "form" {
		return nil
	}
	schema, ok := asRec(req.get("requestedSchema"))
	if !ok {
		return nil
	}
	props, ok := asRec(schema.get("properties"))
	if !ok {
		return nil
	}
	type entry struct {
		key  string
		prop jrec
	}
	var questions []entry
	freeText := map[string]bool{}
	for _, k := range props.keys() {
		p, ok := asRec(props.get(k))
		if !ok {
			continue
		}
		switch {
		case enumOptionSource(p) != nil || (isFreeText(p) && agyFreeQuestion.MatchString(k)):
			questions = append(questions, entry{k, p})
		case isFreeText(p):
			freeText[k] = true
		}
	}
	if len(questions) == 0 {
		return nil
	}
	single := len(questions) == 1
	message, _ := req.str("message")
	out := &ParsedQuestion{Source: "claude", Kind: "elicitation", Questions: []QuestionItem{}, FieldKeys: []string{}, CustomFieldKeys: []*string{}, OptionValues: []map[string]string{}}
	for _, q := range questions {
		header, _ := q.prop.str("title")
		desc, _ := q.prop.str("description")
		// Claude's free-text sibling is key_custom, agy's key_other.
		var customKey *string
		for _, suffix := range []string{"_custom", "_other"} {
			if freeText[q.key+suffix] {
				k := q.key + suffix
				customKey = &k
				break
			}
		}
		question := firstNonEmpty(desc, message, header)
		if single {
			question = firstNonEmpty(message, desc, header)
		}
		// agy titles each field with the whole question; its message is only
		// "The agent has 2 questions.".
		if customKey != nil && strings.HasSuffix(*customKey, "_other") && desc == "" {
			question, header = header, ""
		}
		// agy-acp has the question both as the title and as the message
		// ("[Question 1/2] …" when there are several).
		if header != "" && (question == header || strings.HasSuffix(question, "] "+header)) {
			header = ""
		}
		opts, values := parseElicitationOptions(enumOptionSource(q.prop))
		out.Questions = append(out.Questions, QuestionItem{
			Header: header, Question: question, MultiSelect: isMultiSelect(q.prop),
			AllowCustomAnswer: customKey != nil || len(freeText) > 0 || len(opts) == 0,
			Options:           opts,
		})
		out.FieldKeys = append(out.FieldKeys, q.key)
		out.CustomFieldKeys = append(out.CustomFieldKeys, customKey)
		out.OptionValues = append(out.OptionValues, values)
	}
	out.AnswerKeys = append([]string{}, out.FieldKeys...)
	return out
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

type rawQ struct{ id, question, header string }

func uniqueNonEmpty(qs []rawQ, v string, get func(rawQ) string) bool {
	if strings.TrimSpace(v) == "" {
		return false
	}
	n := 0
	for _, q := range qs {
		if get(q) == v {
			n++
		}
	}
	return n == 1
}

// answerKeyFor: id, then question, then header, then the index.
func answerKeyFor(qs []rawQ, i int) string {
	q := qs[i]
	if q.id != "" && uniqueNonEmpty(qs, q.id, func(x rawQ) string { return x.id }) {
		return q.id
	}
	if uniqueNonEmpty(qs, q.question, func(x rawQ) string { return x.question }) {
		return q.question
	}
	if uniqueNonEmpty(qs, q.header, func(x rawQ) string { return x.header }) {
		return q.header
	}
	return strconv.Itoa(i)
}

func permissionShape(source string, items []QuestionItem, raws []rawQ) *ParsedQuestion {
	out := &ParsedQuestion{Source: source, Kind: "permission", Questions: items, FieldKeys: []string{}, CustomFieldKeys: make([]*string, len(items))}
	for i := range raws {
		out.AnswerKeys = append(out.AnswerKeys, answerKeyFor(raws, i))
	}
	return out
}

func parseClaudePermission(cc jrec) *ParsedQuestion {
	raw, ok := asRec(cc.get("askUserQuestion"))
	if !ok {
		return nil
	}
	rqs, ok := raw.get("questions").([]any)
	if !ok || len(rqs) == 0 {
		return nil
	}
	allowCustom := raw.get("allowCustomAnswer") == true
	var items []QuestionItem
	var raws []rawQ
	for _, x := range rqs {
		rq, ok := asRec(x)
		if !ok {
			return nil
		}
		question, ok1 := rq.str("question")
		header, ok2 := rq.str("header")
		ros, ok3 := rq.get("options").([]any)
		if !ok1 || !ok2 || !ok3 {
			return nil
		}
		opts := []QuestionOption{}
		for _, y := range ros {
			ro, ok := asRec(y)
			label, ok2 := ro.str("label")
			if !ok || !ok2 {
				return nil
			}
			d, _ := ro.str("description")
			p, _ := ro.str("preview")
			opts = append(opts, QuestionOption{Label: label, Description: d, Preview: p})
		}
		items = append(items, QuestionItem{Header: header, Question: question, MultiSelect: rq.get("multiSelect") == true, AllowCustomAnswer: allowCustom, Options: opts})
		raws = append(raws, rawQ{question: question, header: header})
	}
	return permissionShape("claude", items, raws)
}

func boolField(r jrec, camel, snake string) bool { return r.get(camel) == true || r.get(snake) == true }

func parseCodexPermission(cx jrec) *ParsedQuestion {
	raw, ok := asRec(cx.get("requestUserInput"))
	if !ok {
		return nil
	}
	rqs, ok := raw.get("questions").([]any)
	if !ok || len(rqs) == 0 {
		return nil
	}
	var items []QuestionItem
	var raws []rawQ
	for _, x := range rqs {
		rq, ok := asRec(x)
		if !ok {
			return nil
		}
		id, ok1 := rq.str("id")
		question, ok2 := rq.str("question")
		header, ok3 := rq.str("header")
		if !ok1 || !ok2 || !ok3 {
			return nil
		}
		opts := []QuestionOption{}
		if rq.has("options") {
			ros, ok := rq.get("options").([]any)
			if !ok {
				return nil
			}
			for _, y := range ros {
				ro, ok := asRec(y)
				label, ok2 := ro.str("label")
				if !ok || !ok2 {
					return nil
				}
				d, _ := ro.str("description")
				opts = append(opts, QuestionOption{Label: label, Description: d})
			}
		}
		secret := boolField(rq, "isSecret", "is_secret")
		items = append(items, QuestionItem{Header: header, Question: question, AllowCustomAnswer: boolField(rq, "isOther", "is_other"), IsSecret: &secret, Options: opts})
		raws = append(raws, rawQ{id: id, question: question, header: header})
	}
	return permissionShape("codex", items, raws)
}

// ParsePermissionMeta is parseAskUserQuestionPermissionMeta.
func ParsePermissionMeta(meta any) *ParsedQuestion {
	m, ok := asRec(meta)
	if !ok {
		return nil
	}
	if cc, ok := asRec(m.get("claudeCode")); ok {
		if p := parseClaudePermission(cc); p != nil {
			return p
		}
	}
	if cx, ok := asRec(m.get("codex")); ok {
		if p := parseCodexPermission(cx); p != nil {
			return p
		}
	}
	return nil
}

// normalizedAnswer: the custom text, the selection (an array for
// multi-select), or nil.
func normalizedAnswer(q QuestionItem, answers []QuestionAnswer, i int) any {
	if i >= len(answers) {
		return nil
	}
	a := answers[i]
	if c := jsTrim(a.Custom); c != "" {
		return c
	}
	sel := []string{}
	for _, s := range a.Selected {
		if s != "" {
			sel = append(sel, s)
		}
	}
	if len(sel) == 0 {
		return nil
	}
	if q.MultiSelect {
		return sel
	}
	return sel[0]
}

// ElicitationResponseContent is buildElicitationResponseContent.
func ElicitationResponseContent(p *ParsedQuestion, answers []QuestionAnswer) *jsjson.Object {
	content := jsjson.NewObject()
	for i, q := range p.Questions {
		custom := ""
		if i < len(answers) {
			custom = jsTrim(answers[i].Custom)
		}
		fieldKey := ""
		if i < len(p.FieldKeys) {
			fieldKey = p.FieldKeys[i]
		}
		var customKey *string
		if i < len(p.CustomFieldKeys) {
			customKey = p.CustomFieldKeys[i]
		}
		if custom != "" {
			if customKey != nil {
				content.Set(*customKey, custom)
			} else if fieldKey != "" {
				content.Set(fieldKey, custom)
			}
			continue
		}
		if v := normalizedAnswer(q, answers, i); v != nil && fieldKey != "" {
			var values map[string]string
			if i < len(p.OptionValues) {
				values = p.OptionValues[i]
			}
			wire := func(l string) string {
				if w, ok := values[l]; ok {
					return w
				}
				return l
			}
			switch x := v.(type) {
			case string:
				v = wire(x)
			case []string:
				ws := make([]string, len(x))
				for j, l := range x {
					ws[j] = wire(l)
				}
				v = ws
			}
			content.Set(fieldKey, v)
		}
	}
	return content
}

// PermissionOutcomeMeta is buildPermissionOutcomeMeta.
func PermissionOutcomeMeta(p *ParsedQuestion, answers []QuestionAnswer) *jsjson.Object {
	out := jsjson.NewObject()
	for i, q := range p.Questions {
		v := normalizedAnswer(q, answers, i)
		if v == nil {
			continue
		}
		if p.Source == "codex" {
			arr, ok := v.([]string)
			if !ok {
				arr = []string{v.(string)}
			}
			out.Set(p.AnswerKeys[i], jsjson.Obj("answers", arr))
		} else {
			out.Set(p.AnswerKeys[i], v)
		}
	}
	if p.Source == "codex" {
		return jsjson.Obj("codex", jsjson.Obj("requestUserInput", jsjson.Obj("answers", out)))
	}
	return jsjson.Obj("claudeCode", jsjson.Obj("askUserQuestion", jsjson.Obj("answers", out)))
}
