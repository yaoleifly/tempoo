package herdrtranscript

import (
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// isMachineMessage: harness records that open with a tag (a
// `<task-notification>`, an `<agent-message from="…">`), not a paste.
func isMachineMessage(text string) bool {
	m := reLeadingTag.FindStringSubmatch(text)
	return m != nil && m[1] != "pasted_content" && strings.Contains(text, "</"+m[1]+">")
}

// userItem is userItems' first item, nil for none.
func userItem(id, time, raw string, images []Image) *Item {
	items := userItems(id, time, raw, images)
	if len(items) == 0 {
		return nil
	}
	return items[0]
}

func userItems(id, time, raw string, images []Image) []*Item {
	text := trim(stripPlainMark(stripReminders(raw)))
	if t := teammateItems(id, time, text); len(t) > 0 {
		return t
	}
	if c, ok := commandItems(id, time, text); ok {
		return c
	}
	if m := rePiSkill.FindStringSubmatch(text); m != nil {
		// The skill's text is pi's, not the user's: one line names it, what they typed follows.
		out := []*Item{{ID: id + ":skill", Kind: "notice", Time: time, Text: "/skill:" + m[1], Command: "input"}}
		if it := singleUserItem(id, time, trim(m[2]), images); it != nil {
			out = append(out, it)
		}
		return out
	}
	if it := singleUserItem(id, time, text, images); it != nil {
		return []*Item{it}
	}
	return nil
}

func teammateItems(id, time, text string) []*Item {
	if !reTeammateStart.MatchString(text) {
		return nil
	}
	var out []*Item
	for _, m := range reTeammate.FindAllStringSubmatch(text, -1) {
		attrs := map[string]string{}
		for _, a := range reAttr.FindAllStringSubmatch(m[1], -1) {
			attrs[a[1]] = a[2]
		}
		body := trim(m[2])
		summary := trim(attrs["summary"])
		from := trim(attrs["teammate_id"])
		if strings.HasPrefix(body, "{") {
			if v, ok := parseJSONString(body); ok {
				s := func(k string) string {
					if x, ok := get(v, k).(string); ok {
						return trim(x)
					}
					return ""
				}
				b := s("result")
				for _, k := range []string{"message", "content", "text", "summary", "reason"} {
					if b == "" {
						b = s(k)
					}
				}
				if b == "" {
					b = strings.ReplaceAll(s("type"), "_", " ")
				}
				body = b
				if summary == "" {
					summary = s("summary")
				}
				if from == "" {
					from = s("from")
				}
			}
		}
		if summary == body {
			summary = ""
		}
		iid := id
		if len(out) > 0 {
			iid = id + ":" + strconv.Itoa(len(out))
		}
		out = append(out, &Item{ID: iid, Kind: "teammate", Time: time, From: from, Summary: summary, Text: truncate(body, 8000)})
	}
	return out
}

func commandItems(id, time, text string) ([]*Item, bool) {
	name := reCommandName.FindStringSubmatch(text)
	printed := reCommandOut.FindStringSubmatch(text)
	if name == nil && printed == nil {
		return nil, false
	}
	out := []*Item{}
	if name != nil {
		cmd := trim(name[1])
		if cmd != "" && !strings.HasPrefix(cmd, "/") {
			cmd = "/" + cmd
		}
		if args := reCommandArgs.FindStringSubmatch(text); args != nil && trim(args[1]) != "" {
			cmd += " " + trim(args[1])
		}
		if cmd != "" {
			out = append(out, &Item{ID: id, Kind: "notice", Time: time, Text: cmd, Command: "input"})
		}
	}
	if printed != nil {
		body := stripANSI(printed[1])
		body = strings.ReplaceAll(body, "\r\n", "\n")
		body = strings.ReplaceAll(body, "\r", "\n")
		body = trimLineEnds(body)
		body = trimEnd(strings.TrimLeft(body, "\n"))
		if trim(body) != "" {
			oid := id
			if len(out) > 0 {
				oid = id + ":out"
			}
			out = append(out, &Item{ID: oid, Kind: "notice", Time: time, Text: truncate(body, 8000), Command: "output"})
		}
	}
	return out, true
}

func singleUserItem(id, time, text string, images []Image) *Item {
	if m := reTaskSummary.FindStringSubmatch(text); m != nil {
		return &Item{ID: id, Kind: "notice", Time: time, Text: trim(unescapeXML(m[1]))}
	}
	if m := reAnyTag.FindStringSubmatch(text); m != nil && strings.Contains(text, "</"+m[1]+">") {
		return nil
	}
	if strings.HasPrefix(text, "[Request interrupted") {
		return &Item{ID: id, Kind: "notice", Time: time, Text: "Interrupted"}
	}
	if text == "" && len(images) == 0 {
		return nil
	}
	it := &Item{ID: id, Kind: "user", Time: time, Text: text}
	if len(images) > 0 {
		it.Images = images
	}
	return it
}

// ToolSummary is toolSummary: the one line a tool call shows.
func ToolSummary(name string, input any) string {
	str := func(k string) string { s, _ := get(input, k).(string); return s }
	s := ""
	switch name {
	case "Bash":
		if s = str("description"); s == "" {
			s = str("command")
		}
	case "Read", "Edit", "Write", "MultiEdit", "NotebookEdit":
		if s = str("file_path"); s == "" {
			s = str("notebook_path")
		}
	case "Grep", "Glob":
		s = str("pattern")
	case "WebFetch":
		s = str("url")
	case "WebSearch":
		s = str("query")
	case "Agent", "Task":
		s = str("description")
	case "Skill":
		s = str("skill")
	case "TodoWrite", "todo_write", "todowrite", "update_plan", "update_steps":
		s = planSummary(coalesce(get(input, "todos"), get(input, "plan"), get(input, "steps")))
	case "AskUserQuestion", "ask_user_question":
		if list, ok := get(input, "questions").([]any); ok && len(list) > 0 {
			s, _ = get(list[0], "question").(string)
		}
	case "TaskStop", "TaskOutput", "KillShell", "BashOutput":
		// agy's ids carry the conversation first: `<conversation>/task-64`.
		if s = str("task_id"); s == "" {
			if s = str("shell_id"); s == "" {
				s = str("bash_id")
			}
		}
		s = s[strings.LastIndex(s, "/")+1:]
	case "SendMessage":
		if s = str("summary"); s == "" {
			s = str("message")
		}
	case "invoke_subagent":
		if s = str("Role"); s == "" {
			s = str("Prompt")
		}
	case "schedule":
		s = str("Prompt")
	default:
		// `title`: omp's eval names its cell; `i`: the intent omp gives
		// every call, last, as a line about it when nothing else says.
		for _, k := range []string{"description", "title", "command", "query", "url", "path", "file_path", "pattern", "name", "prompt", "message", "question", "action", "i"} {
			if s = str(k); s != "" {
				break
			}
		}
		// Codex's code-mode calls are a script: the prompt or query in it.
		if s == "" {
			s = scriptArg(str("input"))
		}
	}
	return truncate(collapse(s), 160)
}

// planSummary is a plan's line: the step under way, else how many are
// done (`2/5`).
func planSummary(v any) string {
	list, ok := v.([]any)
	if !ok || len(list) == 0 {
		return ""
	}
	done := 0
	for _, t := range list {
		text := ""
		for _, k := range []string{"content", "step", "title"} {
			if x, ok := get(t, k).(string); ok && strings.TrimFunc(x, jsonx.IsJSSpace) != "" {
				text = x
				break
			}
		}
		if is(t, "status", "in_progress") && text != "" {
			return text
		}
		if is(t, "status", "completed") {
			done++
		}
	}
	return strconv.Itoa(done) + "/" + strconv.Itoa(len(list))
}

var reScriptArg = lazyre.New(`\b(?:prompt|query|description|url|path)[ \t]*:[ \t]*(?:"((?:[^"\\\n\r]|\\[^\n\r])*)"|'([^'\\\n\r]*)'|` + "`" + `([^` + "`" + `\\$]*)` + "`" + `)`)

// scriptArg is the first `prompt: "…"` (or query, url, path; '…' and
// backquoted too) a script passes.
func scriptArg(code string) string {
	if code == "" {
		return ""
	}
	m := reScriptArg.FindStringSubmatchIndex(code)
	if m == nil {
		return ""
	}
	if m[2] < 0 {
		if m[4] >= 0 {
			return code[m[4]:m[5]]
		}
		return code[m[6]:m[7]]
	}
	m1 := code[m[2]:m[3]]
	if v, ok := parseJSONString(`"` + m1 + `"`); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return m1
}

// summaryOrUndef is `toolSummary(...) || undefined`.
func summaryOrUndef(name string, input any) any { return orUndef(ToolSummary(name, input)) }

// trimInput: strings cut to 4000, arrays to 50 entries, nothing past depth
// 3; undefined (undef) for a value that is not an object.
func trimInput(input any) any {
	switch x := input.(type) {
	case *jsonx.Object:
		if x == nil {
			return undef
		}
		out := jsonx.NewObject()
		for _, k := range x.Keys() {
			setTrimmed(out, k, trimValue(x.Val(k), 0))
		}
		return out
	case []any:
		out := jsonx.NewObject() // Object.entries of an array
		for i, v := range x {
			setTrimmed(out, strconv.Itoa(i), trimValue(v, 0))
		}
		return out
	}
	return undef
}

// jsString is a value the TypeScript used as a string but isn't one, read
// leniently: a number or a boolean as JavaScript writes it, anything else
// as its JSON.
func jsString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	if _, ok := v.(undefT); ok {
		return ""
	}
	return jsonx.MarshalString(v)
}

// setTrimmed is `out[k] = v`; `__proto__` would set the prototype instead.
func setTrimmed(out *jsonx.Object, k string, v any) {
	if k == "__proto__" {
		unsure()
	}
	if _, ok := v.(undefT); ok {
		return
	}
	out.Set(k, v)
}

func trimValue(v any, depth int) any {
	switch x := v.(type) {
	case string:
		return truncate(x, 4000)
	case []any:
		if depth > 3 {
			return "…"
		}
		if len(x) > 50 {
			x = x[:50]
		}
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = trimValue(e, depth+1)
		}
		return out
	case *jsonx.Object:
		if x == nil {
			return nil
		}
		if depth > 3 {
			return "…"
		}
		out := jsonx.NewObject()
		for _, k := range x.Keys() {
			setTrimmed(out, k, trimValue(x.Val(k), depth+1))
		}
		return out
	}
	return v
}

// obj builds an object from key/value pairs, leaving out nil-as-undefined
// values passed as undef.
func obj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i < len(kv); i += 2 {
		if _, ok := kv[i+1].(undefT); ok {
			continue
		}
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

// u is a JSON value read from a key: undefined when absent. Absent and
// null are both nil after get; the callers that must tell them apart use
// getU.
func getU(v any, k string) any {
	if o, ok := v.(*jsonx.Object); ok && o != nil {
		if x, ok := o.Get(k); ok {
			return x
		}
	}
	return undef
}

// orDefault is `v ?? def` for a value passed on as is.
func orDefault(v any, def any) any {
	if v == nil {
		return def
	}
	if _, ok := v.(undefT); ok {
		return def
	}
	return v
}

// PiTool is piTool: a pi tool call as the Claude Code tool it matches.
func PiTool(name string, args any) (string, any) {
	a := args
	if !isObj(a) {
		a = jsonx.NewObject()
	}
	edit := func(e any) *jsonx.Object {
		oldS := orDefault(getU(e, "oldText"), orDefault(getU(e, "old_string"), ""))
		newS := orDefault(getU(e, "newText"), orDefault(getU(e, "new_string"), ""))
		return obj("old_string", oldS, "new_string", newS)
	}
	g := func(k string) any { return getU(a, k) }
	switch name {
	case "bash":
		out := obj("command", g("command"), "timeout", g("timeout"))
		if intent, ok := get(a, "i").(string); ok && intent != "" {
			out.Set("description", intent)
		}
		return "Bash", out
	case "read":
		// omp's read also takes a URL.
		if path, ok := g("path").(string); ok && reHTTPURL.MatchString(path) {
			return "WebFetch", obj("url", path)
		}
		return "Read", obj("file_path", g("path"), "offset", g("offset"), "limit", g("limit"))
	case "write":
		return "Write", obj("file_path", g("path"), "content", g("content"))
	case "edit":
		// omp's hashline (`[path#HASH]`) or patch (`@@:open path`) edit:
		// the text it changed arrives with the result (piResultInput).
		if script, ok := get(a, "input").(string); ok && !truthy(get(a, "path")) && !truthy(get(a, "edits")) {
			var file any = undef
			if m := reHashlineHead.FindStringSubmatch(script); m != nil {
				file = m[1]
			} else if m := reOmpPatchOpen.FindStringSubmatch(script); m != nil {
				if p := trim(m[1]); p != "" {
					file = p
				}
			}
			return "Edit", obj("file_path", file, "old_string", "", "new_string", "")
		}
		var edits []any
		if list, ok := g("edits").([]any); ok {
			for _, e := range list {
				edits = append(edits, edit(e))
			}
		} else {
			edits = []any{edit(a)}
		}
		if len(edits) == 1 {
			e := edits[0].(*jsonx.Object)
			return "Edit", obj("file_path", g("path"), "old_string", e.Val("old_string"), "new_string", e.Val("new_string"))
		}
		if edits == nil {
			edits = []any{}
		}
		return "MultiEdit", obj("file_path", g("path"), "edits", edits)
	case "grep":
		return "Grep", obj("pattern", g("pattern"), "path", g("path"), "glob", g("glob"))
	case "find":
		// omp's find puts semantic query in `query`; pi's find puts glob in `pattern`.
		return "Glob", obj("pattern", orDefault(g("pattern"), g("query")), "path", g("path"))
	case "glob":
		// omp's glob puts the pattern in `path`.
		var path any = undef
		if truthy(get(a, "pattern")) {
			path = g("path")
		}
		return "Glob", obj("pattern", orDefault(g("pattern"), g("path")), "path", path)
	case "todo":
		// omp's todo sends changes (`init` with flat `items` or phased `list`);
		// the list as it stands arrives with the result (piResultInput).
		todos := []any{}
		if items, ok := g("items").([]any); ok {
			for _, x := range items {
				if c, ok := x.(string); ok {
					todos = append(todos, obj("content", c, "status", "pending"))
				}
			}
		}
		if list, ok := g("list").([]any); ok {
			for _, ph := range list {
				if items, ok := get(ph, "items").([]any); ok {
					for _, x := range items {
						if c, ok := x.(string); ok {
							todos = append(todos, obj("content", c, "status", "pending"))
						}
					}
				}
			}
		}
		return "TodoWrite", obj("todos", todos)
	case "web_search":
		return "WebSearch", obj("query", g("query"))
	case "ask":
		if s, ok := args.(string); ok {
			return agyAsk, obj("questions", parsePiAskHTML(s))
		}
		return agyAsk, obj("questions", piAskQuestions(a))
	}
	return name, a
}

var (
	reHTTPURL         = lazyre.New(`(?i)^https?://`)
	reHashlineHead    = lazyre.New(`^\[([^\]\n]+?)#[0-9A-Za-z]+\]`)
	reOmpPatchOpen    = lazyre.New(`(?:^|\n)@@:open[ \t]+([^\r\n]+)`)
	reOmpDiffLine     = lazyre.New(`^([ +-])\s*(\d+)\|(.*)$`)
	reHTMLComment     = lazyre.New(`(?s)<!--.*?-->`)
	reHTMLScriptStyle = lazyre.New(`(?is)<(script|style)\b[^>]*>.*?</(?:script|style)>`)
	reHTMLForm        = lazyre.New(`(?is)<form\b[^>]*>(.*?)(?:</form>|$)`)
	reHTMLBooldeck    = lazyre.New(`(?is)<booldeck\b([^>]*)>(.*?)</booldeck>`)
	reHTMLCard        = lazyre.New(`(?is)<card\b([^>]*)>(.*?)</card>`)
	reHTMLPreSvg      = lazyre.New(`(?is)<(?:pre|svg)\b[^>]*>.*?</(?:pre|svg)>`)
	reHTMLParagraph   = lazyre.New(`(?is)<(?:p|h[1-6])\b[^>]*>(.*?)</(?:p|h[1-6])>`)
	reHTMLImg         = lazyre.New(`(?is)<img\b([^>]*)>`)
	reHTMLBr          = lazyre.New(`(?is)<br\s*/?>`)
	reHTMLControlTag  = lazyre.New(`(?i)<(?:input|select|textarea)\b`)
	reHTMLControlDrop = lazyre.New(`(?is)<(?:select|textarea|svg)\b[^>]*>.*?</(?:select|textarea|svg)>|<input\b[^>]*>`)
	reHTMLAnyTag      = lazyre.New(`(?s)<[^>]+>`)
	reHTMLAttr        = lazyre.New(`([a-zA-Z_:][a-zA-Z0-9_.:-]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+)))?`)
	reHTMLLabel       = lazyre.New(`(?is)<label\b([^>]*)>(.*?)</label>`)
	reHTMLOption      = lazyre.New(`(?is)<option\b([^>]*)>(.*?)</option>`)
	reHTMLEntity      = lazyre.New(`&(?:#(\d+)|#x([0-9a-fA-F]+)|(amp|lt|gt|quot|apos|nbsp));`)
	rePiAskJSONHead   = lazyre.New(`^(?:User answers:|No answer before the timeout; submitted the form's current values:|Ask interrupted by message\. Answers the user gave before it:)\s*`)
)

func decodePiHTML(s string) string {
	return reHTMLEntity.ReplaceAllStringFunc(s, func(m string) string {
		sub := reHTMLEntity.FindStringSubmatch(m)
		if sub[1] != "" {
			if n, err := strconv.ParseInt(sub[1], 10, 32); err == nil && n > 0 && n <= 0x10FFFF {
				return string(rune(n))
			}
		} else if sub[2] != "" {
			if n, err := strconv.ParseInt(sub[2], 16, 32); err == nil && n > 0 && n <= 0x10FFFF {
				return string(rune(n))
			}
		} else {
			switch sub[3] {
			case "amp":
				return "&"
			case "lt":
				return "<"
			case "gt":
				return ">"
			case "quot":
				return `"`
			case "apos":
				return "'"
			case "nbsp":
				return " "
			}
		}
		return m
	})
}

func parsePiAttrs(raw string) map[string]string {
	attrs := map[string]string{}
	for _, m := range reHTMLAttr.FindAllStringSubmatch(raw, -1) {
		k := strings.ToLower(m[1])
		v := m[2]
		if v == "" && m[3] != "" {
			v = m[3]
		} else if v == "" && m[4] != "" {
			v = m[4]
		}
		attrs[k] = decodePiHTML(v)
	}
	return attrs
}

func stripPiHTMLText(raw string) string {
	s := reHTMLControlDrop.ReplaceAllString(raw, " ")
	s = reHTMLImg.ReplaceAllStringFunc(s, func(m string) string {
		sub := reHTMLImg.FindStringSubmatch(m)
		if alt := parsePiAttrs(sub[1])["alt"]; alt != "" {
			return " " + alt + " "
		}
		return " "
	})
	s = reHTMLBr.ReplaceAllString(s, " ")
	s = reHTMLAnyTag.ReplaceAllString(s, "")
	return collapse(decodePiHTML(s))
}

func piAskQuestions(a any) []any {
	if html, ok := get(a, "html").(string); ok {
		return parsePiAskHTML(html)
	}
	list, _ := get(a, "questions").([]any)
	if len(list) == 0 {
		if q, ok := get(a, "question").(string); ok && trim(q) != "" {
			list = []any{a}
		}
	}
	questions := []any{}
	for _, q := range list {
		text, ok := get(q, "question").(string)
		if !isObj(q) || !ok || trim(text) == "" {
			continue
		}
		opts, _ := get(q, "options").([]any)
		options := make([]any, 0, len(opts))
		for _, o := range opts {
			if label, isStr := o.(string); isStr {
				options = append(options, obj("label", label))
			} else if isObj(o) {
				label := jsonx.ToString(coalesce(getU(o, "label"), ""))
				var desc any = undef
				if d, ok := get(o, "description").(string); ok && d != "" {
					desc = d
				}
				options = append(options, obj("label", label, "description", desc))
			}
		}
		var header any = undef
		if h, ok := get(q, "header").(string); ok && trim(h) != "" {
			header = trim(h)
		}
		multi := get(q, "multiSelect") == true || get(q, "multi") == true || get(q, "is_multi_select") == true
		questions = append(questions, obj("question", text, "header", header, "options", options, "multiSelect", multi))
	}
	return questions
}

type piHTMLField struct {
	question    string
	options     []any
	multiSelect bool
}

// parsePiAskHTML extracts Claude-shaped AskUserQuestion entries from omp's
// HTML `<form>` ask payload (`<fieldset>`, `<input>`, `<select>`, `<textarea>`,
// and `<booldeck>`/`<card>`).
func parsePiAskHTML(raw string) []any {
	src := reHTMLComment.ReplaceAllString(raw, "")
	src = reHTMLScriptStyle.ReplaceAllString(src, "")
	if m := reHTMLForm.FindStringSubmatch(src); m != nil {
		src = m[1]
	}

	var deckQuestions []any
	srcNoDeck := reHTMLBooldeck.ReplaceAllStringFunc(src, func(m string) string {
		sub := reHTMLBooldeck.FindStringSubmatch(m)
		dAttrs := parsePiAttrs(sub[1])
		deckYes := collapse(dAttrs["yes"])
		if deckYes == "" {
			deckYes = "Yes"
		}
		deckNo := collapse(dAttrs["no"])
		if deckNo == "" {
			deckNo = "No"
		}
		for _, cm := range reHTMLCard.FindAllStringSubmatch(sub[2], -1) {
			cAttrs := parsePiAttrs(cm[1])
			yes := collapse(cAttrs["yes"])
			if yes == "" {
				yes = deckYes
			}
			no := collapse(cAttrs["no"])
			if no == "" {
				no = deckNo
			}
			body := reHTMLPreSvg.ReplaceAllString(cm[2], "")
			q := ""
			if pm := reHTMLParagraph.FindStringSubmatch(body); pm != nil {
				q = stripPiHTMLText(pm[1])
			}
			if q == "" {
				if im := reHTMLImg.FindStringSubmatch(cm[2]); im != nil {
					q = collapse(parsePiAttrs(im[1])["alt"])
				}
			}
			if q == "" {
				q = stripPiHTMLText(body)
			}
			if q == "" {
				q = collapse(cAttrs["name"])
			}
			if q != "" {
				deckQuestions = append(deckQuestions, obj(
					"question", q,
					"options", []any{obj("label", yes), obj("label", no)},
					"multiSelect", false,
				))
			}
		}
		return ""
	})

	// Index `<label for="id">...</label>` elements that don't wrap controls.
	labelFor := map[string]string{}
	for _, lm := range reHTMLLabel.FindAllStringSubmatch(srcNoDeck, -1) {
		if reHTMLControlTag.MatchString(lm[2]) {
			continue
		}
		if target := parsePiAttrs(lm[1])["for"]; target != "" {
			if _, exists := labelFor[target]; !exists {
				labelFor[target] = stripPiHTMLText(lm[2])
			}
		}
	}

	var fields []*piHTMLField
	groups := map[string]*piHTMLField{}
	fieldsetDepth := 0
	sectionTitle := ""
	caption := ""

	addControl := func(tag, attrRaw, inner, wrapLabel string) {
		attrs := parsePiAttrs(attrRaw)
		name := attrs["name"]
		own := wrapLabel
		if own == "" && attrs["id"] != "" {
			own = labelFor[attrs["id"]]
		}
		switch tag {
		case "input":
			typ := strings.ToLower(attrs["type"])
			if typ == "" {
				typ = "text"
			}
			switch typ {
			case "hidden", "button", "submit", "reset", "file", "image":
				return
			case "radio", "checkbox":
				optLabel := own
				if optLabel == "" {
					optLabel = collapse(attrs["value"])
				}
				key := typ + "\x00" + name
				if name != "" {
					if g, ok := groups[key]; ok {
						if optLabel != "" {
							g.options = append(g.options, obj("label", optLabel))
						}
						return
					}
				}
				q := caption
				if q == "" {
					q = sectionTitle
				}
				if q == "" {
					q = optLabel
				}
				if q == "" {
					q = name
				}
				caption = ""
				f := &piHTMLField{question: q, options: []any{}, multiSelect: typ == "checkbox"}
				if optLabel != "" {
					f.options = append(f.options, obj("label", optLabel))
				}
				fields = append(fields, f)
				if name != "" {
					groups[key] = f
				}
			default:
				q := own
				if q == "" {
					q = caption
				}
				if q == "" {
					q = sectionTitle
				}
				if q == "" {
					q = name
				}
				caption = ""
				fields = append(fields, &piHTMLField{question: q, options: []any{}, multiSelect: false})
			}
		case "textarea":
			q := own
			if q == "" {
				q = caption
			}
			if q == "" {
				q = sectionTitle
			}
			if q == "" {
				q = name
			}
			caption = ""
			fields = append(fields, &piHTMLField{question: q, options: []any{}, multiSelect: false})
		case "select":
			q := own
			if q == "" {
				q = caption
			}
			if q == "" {
				q = sectionTitle
			}
			if q == "" {
				q = name
			}
			caption = ""
			_, multi := attrs["multiple"]
			opts := []any{}
			for _, om := range reHTMLOption.FindAllStringSubmatch(inner, -1) {
				lbl := stripPiHTMLText(om[2])
				if lbl == "" {
					lbl = collapse(parsePiAttrs(om[1])["value"])
				}
				if lbl != "" {
					opts = append(opts, obj("label", lbl))
				}
			}
			fields = append(fields, &piHTMLField{question: q, options: opts, multiSelect: multi})
		}
	}

	findClose := func(s string, from int, tag string) (innerEnd, after int) {
		openPat := "<" + tag
		closePat := "</" + tag
		lower := strings.ToLower(s)
		depth := 1
		pos := from
		for pos < len(lower) {
			nextOpen := strings.Index(lower[pos:], openPat)
			nextClose := strings.Index(lower[pos:], closePat)
			if nextClose < 0 {
				return len(s), len(s)
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				abs := pos + nextOpen + len(openPat)
				if abs < len(lower) && (lower[abs] == '>' || lower[abs] == '/' || lower[abs] == ' ' || lower[abs] == '\t' || lower[abs] == '\n' || lower[abs] == '\r') {
					depth++
				}
				pos = pos + nextOpen + len(openPat)
				continue
			}
			cEnd := pos + nextClose
			gt := strings.IndexByte(lower[cEnd:], '>')
			if gt < 0 {
				return cEnd, len(s)
			}
			depth--
			if depth == 0 {
				return cEnd, cEnd + gt + 1
			}
			pos = cEnd + gt + 1
		}
		return len(s), len(s)
	}

	scanControls := func(s, wrapLabel string) {
		pos := 0
		for pos < len(s) {
			lt := strings.IndexByte(s[pos:], '<')
			if lt < 0 {
				break
			}
			pos += lt
			gt := strings.IndexByte(s[pos:], '>')
			if gt < 0 {
				break
			}
			tagBody := s[pos+1 : pos+gt]
			next := pos + gt + 1
			trimmed := strings.TrimSpace(tagBody)
			if trimmed == "" || trimmed[0] == '/' || trimmed[0] == '!' {
				pos = next
				continue
			}
			sp := strings.IndexAny(trimmed, " \t\r\n/")
			tName, attrRaw := trimmed, ""
			if sp >= 0 {
				tName = trimmed[:sp]
				attrRaw = strings.TrimRight(trimmed[sp:], "/ \t\r\n")
			}
			tName = strings.ToLower(tName)
			switch tName {
			case "input":
				addControl("input", attrRaw, "", wrapLabel)
				pos = next
			case "select", "textarea":
				iEnd, after := findClose(s, next, tName)
				addControl(tName, attrRaw, s[next:iEnd], wrapLabel)
				pos = after
			default:
				pos = next
			}
		}
	}

	pos := 0
	for pos < len(srcNoDeck) {
		lt := strings.IndexByte(srcNoDeck[pos:], '<')
		if lt < 0 {
			break
		}
		pos += lt
		gt := strings.IndexByte(srcNoDeck[pos:], '>')
		if gt < 0 {
			break
		}
		tagBody := srcNoDeck[pos+1 : pos+gt]
		next := pos + gt + 1
		trimmed := strings.TrimSpace(tagBody)
		if trimmed == "" || trimmed[0] == '!' {
			pos = next
			continue
		}
		closing := trimmed[0] == '/'
		if closing {
			trimmed = strings.TrimSpace(trimmed[1:])
		}
		sp := strings.IndexAny(trimmed, " \t\r\n/")
		tName, attrRaw := trimmed, ""
		if sp >= 0 {
			tName = trimmed[:sp]
			attrRaw = strings.TrimRight(trimmed[sp:], "/ \t\r\n")
		}
		tName = strings.ToLower(tName)
		if closing {
			if tName == "fieldset" && fieldsetDepth > 0 {
				fieldsetDepth--
				if fieldsetDepth == 0 {
					sectionTitle = ""
					caption = ""
				}
			}
			pos = next
			continue
		}
		switch tName {
		case "fieldset":
			fieldsetDepth++
			if fieldsetDepth == 1 {
				sectionTitle = ""
				caption = ""
			}
			pos = next
		case "legend":
			iEnd, after := findClose(srcNoDeck, next, "legend")
			txt := stripPiHTMLText(srcNoDeck[next:iEnd])
			if fieldsetDepth <= 1 {
				sectionTitle = txt
			} else if txt != "" {
				caption = txt
			}
			pos = after
		case "p", "h1", "h2", "h3", "h4", "h5", "h6":
			iEnd, after := findClose(srcNoDeck, next, tName)
			inner := srcNoDeck[next:iEnd]
			if reHTMLControlTag.MatchString(inner) {
				pos = next
			} else {
				if txt := stripPiHTMLText(inner); txt != "" {
					caption = txt
				}
				pos = after
			}
		case "ul", "ol", "table", "pre":
			iEnd, after := findClose(srcNoDeck, next, tName)
			inner := srcNoDeck[next:iEnd]
			if reHTMLControlTag.MatchString(inner) {
				pos = next
			} else {
				caption = ""
				pos = after
			}
		case "label":
			iEnd, after := findClose(srcNoDeck, next, "label")
			inner := srcNoDeck[next:iEnd]
			if reHTMLControlTag.MatchString(inner) {
				scanControls(inner, stripPiHTMLText(inner))
			}
			pos = after
		case "input":
			addControl("input", attrRaw, "", "")
			pos = next
		case "select", "textarea":
			iEnd, after := findClose(srcNoDeck, next, tName)
			addControl(tName, attrRaw, srcNoDeck[next:iEnd], "")
			pos = after
		default:
			pos = next
		}
	}

	out := make([]any, 0, len(fields)+len(deckQuestions))
	for _, f := range fields {
		if f.question != "" {
			out = append(out, obj("question", f.question, "options", f.options, "multiSelect", f.multiSelect))
		}
	}
	out = append(out, deckQuestions...)
	return out
}

func piAskAnswers(text string, details any, input any) string {
	trimmed := trim(text)
	if strings.HasPrefix(trimmed, "Your questions have been answered:") ||
		strings.HasPrefix(trimmed, "The user answered:") ||
		strings.HasPrefix(trimmed, "The user did not answer") {
		return text
	}
	rawQs, _ := get(input, "questions").([]any)
	qs := make([]string, 0, len(rawQs))
	qOpts := make([][]string, 0, len(rawQs))
	for _, r := range rawQs {
		q, _ := get(r, "question").(string)
		qs = append(qs, q)
		var opts []string
		if rawOpts, ok := get(r, "options").([]any); ok {
			for _, o := range rawOpts {
				if s, ok := o.(string); ok {
					opts = append(opts, s)
				} else if s, ok := get(o, "label").(string); ok {
					opts = append(opts, s)
				}
			}
		}
		qOpts = append(qOpts, opts)
	}
	matchQ := func(cand string, idx int) (string, int) {
		for i, q := range qs {
			if q == cand && q != "" {
				return q, i
			}
		}
		cNorm := collapse(cand)
		if cNorm != "" {
			for i, q := range qs {
				if collapse(q) == cNorm {
					return q, i
				}
			}
		}
		if cand != "" {
			return cand, -1
		}
		if idx >= 0 && idx < len(qs) {
			return qs[idx], idx
		}
		return "", -1
	}
	formatPairs := func(pairs []string) string {
		if len(pairs) == 0 {
			return "The user did not answer the questions."
		}
		return "Your questions have been answered: " + strings.Join(pairs, ", ") + ". You can now continue with these answers in mind."
	}

	if isObj(details) {
		if list, ok := get(details, "answers").([]any); ok {
			var pairs []string
			for i, a := range list {
				if !isObj(a) {
					continue
				}
				ans := trim(nz(get(a, "answer"), ""))
				if ans == "" {
					continue
				}
				q, _ := matchQ(nz(get(a, "question"), ""), i)
				if q != "" {
					pairs = append(pairs, `"`+q+`"="`+ans+`"`)
				}
			}
			if len(pairs) > 0 {
				return formatPairs(pairs)
			}
			if get(details, "timedOut") == true || len(list) > 0 {
				return "The user did not answer the questions."
			}
		} else if ansMap, ok := get(details, "answers").(*jsonx.Object); ok && ansMap != nil {
			var pairs []string
			keys := ansMap.Keys()
			for i, k := range keys {
				v := piAskValStr(ansMap.Val(k), nil)
				if v == "" {
					continue
				}
				q, _ := matchQ(k, -1)
				if q == k && len(qs) == len(keys) {
					q = qs[i]
				} else if q == k && len(qs) == 1 && len(keys) == 1 {
					q = qs[0]
				}
				if q != "" {
					pairs = append(pairs, `"`+q+`"="`+v+`"`)
				}
			}
			if len(pairs) > 0 {
				return formatPairs(pairs)
			}
			if get(details, "timedOut") == true {
				return "The user did not answer the questions."
			}
		}
	}

	if strings.HasPrefix(trimmed, "The ask timed out before the user answered") {
		return "The user did not answer the questions."
	}
	if loc := rePiAskJSONHead.FindStringIndex(trimmed); loc != nil {
		body := trimmed[loc[1]:]
		if noteAt := strings.Index(body, "\nOption notes:"); noteAt >= 0 {
			body = body[:noteAt]
		}
		if parsed, ok := parseJSONString(trim(body)); ok {
			if data, ok := parsed.(*jsonx.Object); ok && data != nil {
				keys := data.Keys()
				var pairs []string
				for i, k := range keys {
					q, qi := matchQ(k, -1)
					if qi < 0 && len(qs) == len(keys) {
						q, qi = qs[i], i
					} else if qi < 0 && len(qs) == 1 && len(keys) == 1 {
						q, qi = qs[0], 0
					}
					var opts []string
					if qi >= 0 && qi < len(qOpts) {
						opts = qOpts[qi]
					}
					v := piAskValStr(data.Val(k), opts)
					if q != "" && v != "" {
						pairs = append(pairs, `"`+q+`"="`+v+`"`)
					}
				}
				return formatPairs(pairs)
			}
		}
	}
	return text
}

func piAskValStr(v any, opts []string) string {
	switch x := v.(type) {
	case string:
		return trim(x)
	case bool:
		if len(opts) == 2 {
			if x {
				return opts[0]
			}
			return opts[1]
		}
		if x {
			return "Yes"
		}
		return "No"
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case []any:
		var parts []string
		for _, el := range x {
			if s := piAskValStr(el, nil); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	}
	return ""
}

type ompDiffHunk struct{ old, new string }

func parseOmpDiff(diff string) []ompDiffHunk {
	var hunks []ompDiffHunk
	var oldLines, newLines []string
	changed := false
	lastOldLine := 0
	flush := func() {
		if changed {
			hunks = append(hunks, ompDiffHunk{old: join(oldLines, "\n"), new: join(newLines, "\n")})
		}
		oldLines = nil
		newLines = nil
		changed = false
		lastOldLine = 0
	}
	for _, raw := range strings.Split(diff, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		m := reOmpDiffLine.FindStringSubmatch(line)
		if m == nil {
			flush()
			continue
		}
		op := m[1]
		num, _ := strconv.Atoi(m[2])
		body := m[3]
		if op == " " && lastOldLine > 0 && num > lastOldLine+1 {
			flush()
		}
		switch op {
		case " ":
			oldLines = append(oldLines, body)
			newLines = append(newLines, body)
			lastOldLine = num
		case "-":
			oldLines = append(oldLines, body)
			changed = true
			lastOldLine = num
		default:
			newLines = append(newLines, body)
			changed = true
		}
	}
	flush()
	return hunks
}

// piResultInput is piResultInput: a tool's input completed from its
// result's details, which omp gives (a hashline/patch edit's old and new text
// or reconstructed diff hunks when snapshots were pruned or multiple files were
// edited, and the todo list after the change). Nil when there is nothing to add.
func piResultInput(name string, input any, details any) any {
	if !truthy(details) || !isObj(details) {
		return nil
	}
	in, _ := input.(*jsonx.Object)
	// piTool's Edit input opens with these three keys, so the spread's
	// order is theirs, then the rest.
	rest := func(out *jsonx.Object) *jsonx.Object {
		if in != nil {
			for _, k := range in.Keys() {
				if !out.Has(k) {
					out.Set(k, in.Val(k))
				}
			}
		}
		return out
	}
	if name == "Edit" && !truthy(get(in, "old_string")) && !truthy(get(in, "new_string")) {
		oldText, okOld := get(details, "oldText").(string)
		newText, okNew := get(details, "newText").(string)
		if okOld && okNew {
			var file any = undef
			if p, ok := get(details, "path").(string); ok && p != "" {
				file = p
			} else if in != nil && in.Has("file_path") {
				file = in.Val("file_path")
			}
			return rest(obj("file_path", file, "old_string", oldText, "new_string", newText))
		}
		if perFile, ok := get(details, "perFileResults").([]any); ok && len(perFile) > 0 {
			type editEntry struct{ fp, old, new string }
			var entries []editEntry
			fallbackPath, _ := get(in, "file_path").(string)
			for _, pf := range perFile {
				if !isObj(pf) {
					continue
				}
				fp, _ := get(pf, "path").(string)
				if fp == "" {
					fp = fallbackPath
				}
				pfOld, okPO := get(pf, "oldText").(string)
				pfNew, okPN := get(pf, "newText").(string)
				if okPO && okPN {
					entries = append(entries, editEntry{fp, pfOld, pfNew})
				} else if diff, ok := get(pf, "diff").(string); ok && diff != "" {
					for _, h := range parseOmpDiff(diff) {
						entries = append(entries, editEntry{fp, h.old, h.new})
					}
				}
			}
			if len(entries) == 1 {
				var file any = undef
				if entries[0].fp != "" {
					file = entries[0].fp
				} else if in != nil && in.Has("file_path") {
					file = in.Val("file_path")
				}
				return rest(obj("file_path", file, "old_string", entries[0].old, "new_string", entries[0].new))
			}
			if len(entries) > 1 {
				distinct := map[string]bool{}
				var firstPath any = undef
				for _, e := range entries {
					if e.fp != "" {
						distinct[e.fp] = true
						if _, isUndef := firstPath.(undefT); isUndef {
							firstPath = e.fp
						}
					}
				}
				if _, isUndef := firstPath.(undefT); isUndef && in != nil && in.Has("file_path") {
					firstPath = in.Val("file_path")
				}
				edits := make([]any, 0, len(entries))
				for _, e := range entries {
					if len(distinct) > 1 {
						edits = append(edits, obj("file_path", e.fp, "old_string", e.old, "new_string", e.new))
					} else {
						edits = append(edits, obj("old_string", e.old, "new_string", e.new))
					}
				}
				return obj("file_path", firstPath, "edits", edits)
			}
		}
		if diff, ok := get(details, "diff").(string); ok && diff != "" {
			hunks := parseOmpDiff(diff)
			var fp any = undef
			if p, ok := get(details, "path").(string); ok && p != "" {
				fp = p
			} else if in != nil && in.Has("file_path") {
				fp = in.Val("file_path")
			}
			if len(hunks) == 1 {
				return rest(obj("file_path", fp, "old_string", hunks[0].old, "new_string", hunks[0].new))
			}
			if len(hunks) > 1 {
				edits := make([]any, 0, len(hunks))
				for _, h := range hunks {
					edits = append(edits, obj("old_string", h.old, "new_string", h.new))
				}
				return obj("file_path", fp, "edits", edits)
			}
			if p, ok := get(details, "path").(string); ok && p != "" && !truthy(get(in, "file_path")) {
				return rest(obj("file_path", p))
			}
		}
	}
	if phases, ok := get(details, "phases").([]any); ok && name == "TodoWrite" {
		todos := []any{}
		for _, ph := range phases {
			tasks, ok := get(ph, "tasks").([]any)
			if !ok {
				continue
			}
			for _, t := range tasks {
				c, ok := get(t, "content").(string)
				if !ok {
					continue
				}
				status := "pending"
				if st, _ := get(t, "status").(string); st == "completed" || st == "in_progress" {
					status = st
				}
				todos = append(todos, obj("content", c, "status", status))
			}
		}
		out := jsonx.NewObject()
		if in != nil {
			for _, k := range in.Keys() {
				out.Set(k, in.Val(k))
			}
		}
		out.Set("todos", todos)
		return out
	}
	if answers, ok := get(details, "answers").([]any); ok && name == agyAsk {
		existing, _ := get(in, "questions").([]any)
		if len(existing) == 0 && len(answers) > 0 {
			qs := []any{}
			for _, a := range answers {
				if q, ok := get(a, "question").(string); ok && trim(q) != "" {
					qs = append(qs, obj("question", q, "options", []any{}, "multiSelect", false))
				}
			}
			if len(qs) > 0 {
				out := jsonx.NewObject()
				if in != nil {
					for _, k := range in.Keys() {
						out.Set(k, in.Val(k))
					}
				}
				out.Set("questions", qs)
				return out
			}
		}
	}
	return nil
}

// piResultText is piResultText: omp's file read heads its text with
// `[path#HASH]` and numbers each line for the model; its details carry the
// text as the user sees it. For ask_user_question, answers from omp's ask
// result are formatted as Claude Code's answer text so every client draws
// the answered question card.
func piResultText(name, text string, details any, input any, isError bool) string {
	if name == "Read" && truthy(get(details, "rowPrefixes")) {
		if shown, ok := get(get(details, "displayContent"), "text").(string); ok {
			return shown
		}
	}
	if name == agyAsk && !isError {
		return piAskAnswers(text, details, input)
	}
	return text
}

// CodexTool is codexTool: a Codex call as the Claude Code tool it matches.
func CodexTool(p any) (string, any) {
	shell := func(cmd, cwd any) (string, any) {
		var argv []string
		switch c := cmd.(type) {
		case []any:
			for _, x := range c {
				argv = append(argv, jsonx.ToString(x))
			}
		case string:
			argv = []string{c}
		}
		var command string
		if len(argv) >= 3 && reShell.MatchString(argv[0]) && strings.HasPrefix(argv[1], "-") {
			command = strings.Join(argv[2:], " ")
		} else {
			command = strings.Join(argv, " ")
		}
		return "Bash", obj("command", command, "cwd", cwd)
	}
	typ, _ := get(p, "type").(string)
	if typ == "local_shell_call" {
		action := get(p, "action")
		return shell(get(action, "command"), getU(action, "workdir"))
	}
	if typ == "custom_tool_call" {
		name := nz(get(p, "name"), "tool")
		in := orDefault(getU(p, "input"), "")
		if name == "apply_patch" {
			return name, obj("patch", in)
		}
		return name, obj("input", in)
	}
	var args any = jsonx.NewObject()
	rawArgs := getU(p, "arguments")
	src := "{}"
	if rawArgs != nil && rawArgs != any(undef) {
		s, ok := rawArgs.(string)
		if !ok {
			unsure()
		}
		src = s
	}
	if v, ok := parseJSONString(src); ok {
		if isObj(v) {
			args = v
		}
	} else {
		args = obj("arguments", rawArgs)
	}
	name := nz(get(p, "name"), "tool")
	if get(p, "name") != nil {
		switch name {
		case "shell", "container.exec":
			return shell(get(args, "command"), getU(args, "workdir"))
		case "exec_command":
			return shell(orDefault(getU(args, "cmd"), get(args, "command")), getU(args, "workdir"))
		}
	}
	return name, args
}
