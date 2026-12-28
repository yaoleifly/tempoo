package herdrtranscript

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// parseCodex reads a Codex rollout file: Responses API items, one per line
// (`response_item`), tool calls and their outputs as items of their own.
func (t *Transcript) parseCodex(src *span, tools map[string]*Item) []*Item {
	p := t.newParser(tools)
	src.each(func(line []byte, _ int) {
		if !bytes.Contains(line, []byte(`"response_item"`)) && !bytes.Contains(line, []byte(`"turn_aborted"`)) && !bytes.Contains(line, []byte(`"compacted"`)) && !bytes.Contains(line, []byte(`"CommandExecution"`)) {
			return
		}
		e, ok := parseJSON(line)
		if !ok {
			return
		}
		pl := get(e, "payload")
		if !truthy(pl) || !isObj(pl) {
			return
		}
		time := func() string { return timeOf(e) }
		// Not every item carries an ID; the line itself is stable.
		id := func() string {
			if s := orStr(get(pl, "id")); s != "" {
				return s
			}
			sum := sha1.Sum(line)
			return "codex-" + hex.EncodeToString(sum[:])[:16]
		}
		etype := get(e, "type")
		if etype == "compacted" {
			p.codexCompacted(id(), time(), orStr(get(pl, "message")))
			return
		}
		if etype == "event_msg" {
			if get(pl, "type") == "turn_aborted" {
				p.push(&Item{ID: id(), Kind: "notice", Time: time(), Text: "Interrupted"})
			}
			// Not at a turn's end: a command can finish after it (an
			// interrupt doesn't stop one in the background), and reports
			// so then.
			if get(pl, "type") == "item_completed" && is(get(pl, "item"), "type", "CommandExecution") {
				t.codexCommandRan(p, get(pl, "item"), time())
			}
			return
		}
		if etype != "response_item" {
			return
		}
		ptype, _ := get(pl, "type").(string)
		// Code mode: a JavaScript cell that runs the model's tools.
		if ptype == "custom_tool_call" && get(pl, "name") == "exec" {
			itemID := id()
			callID := nz(get(pl, "call_id"), itemID)
			src, _ := get(pl, "input").(string)
			cell := parseCodexCell(src)
			if len(cell.commands) > 0 {
				// Each command it starts is a Bash call of its own; what
				// it ran and printed comes with its CommandExecution.
				for i, c := range cell.commands {
					n := strconv.Itoa(i)
					if c.asks {
						text := "Codex asks to run outside the sandbox"
						if c.justification != "" {
							text += ": " + c.justification
						}
						p.push(&Item{ID: callID + "#" + n + ":ask", Kind: "notice", Time: time(), Text: text})
					}
					var just any = undef
					if c.asks {
						just = c.justification
					}
					input := obj("command", c.command, "justification", just)
					item := &Item{ID: itemID + "#" + n, Kind: "tool", Time: time(), Tool: newTool(
						"id", callID+"#"+n, "name", "Bash", "summary", summaryOrUndef("Bash", input),
						"input", trimInput(input), "done", false)}
					p.local[item.Tool.ID()] = item
					p.push(item)
				}
				return
			}
			// Checking on commands still running: the TUI shows nothing for it.
			if cell.polls {
				return
			}
			name := "exec"
			if len(cell.tools) > 0 {
				name = cell.tools[0]
			}
			input := obj("input", orDefault(getU(pl, "input"), ""))
			item := &Item{ID: itemID, Kind: "tool", Time: time(), Tool: newTool(
				"id", callID, "name", name, "summary", summaryOrUndef(name, input),
				"input", trimInput(input), "done", false)}
			p.local[callID] = item
			p.push(item)
			return
		}
		// A cell that handed back early names itself; what it does after
		// comes back to the `wait` on it, pictures and all (Discord: tangcuyu).
		if callID := nz(get(pl, "call_id"), ""); ptype == "custom_tool_call_output" && callID != "" {
			if cellID := codexRunningCell(get(pl, "output")); cellID != "" {
				p.local["cell:"+cellID] = &Item{ID: "cell:" + cellID, Kind: "tool", Tool: newTool("id", callID, "name", "codex-cell", "done", true)}
			}
		}
		if ptype == "function_call" && get(pl, "name") == "wait" {
			if cellID, callID := codexWaitCell(get(pl, "arguments")), nz(get(pl, "call_id"), ""); cellID != "" && callID != "" {
				if mark := p.find("cell:" + cellID); mark != nil {
					p.local["wait:"+callID] = mark
				}
			}
			return
		}
		if callID := nz(get(pl, "call_id"), ""); ptype == "function_call_output" && callID != "" {
			if mark := p.find("wait:" + callID); mark != nil && mark.Tool != nil {
				t.codexCellWaited(p, mark.Tool.ID(), pl)
				return
			}
		}
		if ptype == "custom_tool_call_output" && t.codexCellEnded(p, nz(get(pl, "call_id"), ""), pl) {
			return
		}
		switch ptype {
		case "message":
			role := get(pl, "role")
			if role != "user" && role != "assistant" {
				return // the TypeScript joins their text only to drop it
			}
			blocks, _ := get(pl, "content").([]any)
			text := codexText(blocks)
			switch role {
			case "user":
				if strings.HasPrefix(trimStart(text), "# AGENTS.md instructions") || isCodexContext(text) {
					return
				}
				images := t.codexImages(blocks)
				if item := userItem(id(), time(), text, images); item != nil {
					p.push(item)
				}
			case "assistant":
				cleaned := trim(stripCodexCitations(text))
				if cleaned != "" && !isGuardianAssessment(cleaned) {
					item := &Item{ID: id(), Kind: "assistant", Time: time(), Text: cleaned}
					p.local[codexSaid] = item
					p.push(item)
				}
			}
		case "reasoning":
			summary := get(pl, "summary")
			var parts []string
			if summary != nil {
				list, ok := summary.([]any)
				if !ok {
					unsure() // `.map` of a non-array throws
				}
				for _, b := range list {
					parts = append(parts, nz(get(b, "text"), ""))
				}
			}
			if text := trim(join(parts, "\n\n")); text != "" {
				p.push(&Item{ID: id(), Kind: "thinking", Time: time(), Text: truncate(text, 8000)})
			}
		case "function_call", "custom_tool_call", "local_shell_call":
			name, input := CodexTool(pl)
			itemID := id()
			callID := nz(get(pl, "call_id"), itemID)
			item := &Item{ID: itemID, Kind: "tool", Time: time(), Tool: newTool(
				"id", callID, "name", name, "summary", summaryOrUndef(name, input),
				"input", trimInput(input), "done", ptype == "local_shell_call" && is(pl, "status", "completed"))}
			p.local[callID] = item
			p.push(item)
		case "function_call_output", "custom_tool_call_output":
			item := p.call(nz(get(pl, "call_id"), ""))
			if item == nil || item.Tool == nil {
				return
			}
			text, images, failed := t.codexOutput(get(pl, "output"))
			// A code-mode cell's output, under Codex's header.
			state, rest, _ := codexCellOutput(text)
			var isError any = undef
			if failed || state == "failed" {
				isError = true
			}
			setResult(item.Tool, stripANSI(rest), images, isError)
		}
	})
	return p.done()
}

// touch emits again an item from an earlier read that this one changed.
func (p *parser) touch(item *Item) {
	if (item.Tool != nil && p.local[item.Tool.ID()] == item) || p.emitted[item.ID] {
		return
	}
	p.emitted[item.ID] = true
	p.out = append(p.out, item)
}

var reCellCallID = lazyre.New(`#[0-9]+$`)

// toolInput is the call's input object, nil when it has none.
func toolInput(tool *Tool) *jsonx.Object {
	in, _ := tool.vals["input"].(*jsonx.Object)
	return in
}

// codexCommandRan: a command a code-mode cell started has finished (an
// `item_completed` CommandExecution). The Bash call the cell showed for it
// gets what it printed, matched by its command (or, when the cell built it
// in a way not read, the first such call still running). One that asked to
// leave the sandbox ran, so the user approved it.
func (t *Transcript) codexCommandRan(p *parser, x any, time string) {
	var argv any = []any{}
	if a, ok := get(x, "command").([]any); ok {
		argv = a
	}
	_, shell := CodexTool(obj("type", "local_shell_call", "action", obj("command", argv)))
	command, _ := get(shell, "command").(string)
	cwd := codexFileURLPath(get(x, "cwd"))

	var open []*Item
	add := func(it *Item) {
		if it.Tool == nil || it.Tool.name() != "Bash" || it.Tool.Done() || !reCellCallID.MatchString(it.Tool.ID()) {
			return
		}
		if in := toolInput(it.Tool); in != nil {
			if _, ok := in.Val("command").(string); ok {
				open = append(open, it)
			}
		}
	}
	if p.tools != nil {
		for _, it := range p.tools {
			add(it)
		}
	}
	for _, it := range p.local {
		add(it)
	}
	// In the order the cells asked for them (by time, then place in the cell).
	place := func(it *Item) (string, float64) {
		id := it.Tool.ID()
		k := strings.LastIndexByte(id, '#')
		n, _ := strconv.ParseFloat(id[k+1:], 64)
		return id[:k], n
	}
	sort.SliceStable(open, func(a, b int) bool {
		x, y := open[a], open[b]
		if x.Time != y.Time {
			return x.Time < y.Time
		}
		xc, xn := place(x)
		yc, yn := place(y)
		if xc != yc {
			return xc < yc
		}
		return xn < yn
	})
	// A command longer than a call's input keeps is matched cut as it was.
	asked := truncate(command, 4000)
	var item *Item
	for _, it := range open {
		if toolInput(it.Tool).Val("command") == asked {
			item = it
			break
		}
	}
	if item == nil {
		for _, it := range open {
			if toolInput(it.Tool).Val("command") == "" {
				item = it
				break
			}
		}
	}
	if item == nil {
		key := orStr(get(x, "id"))
		if key == "" {
			sum := sha1.Sum([]byte(command))
			key = "codex-exec-" + hex.EncodeToString(sum[:])[:16]
		}
		if p.local[key] != nil || (p.tools != nil && p.tools[key] != nil) {
			return
		}
		item = &Item{ID: key, Kind: "tool", Time: time, Tool: newTool("id", key, "name", "Bash", "input", jsonx.NewObject(), "done", false)}
		p.local[key] = item
		p.push(item)
	} else {
		p.touch(item)
	}
	tool := item.Tool
	in := jsonx.NewObject()
	asks := false
	if old := toolInput(tool); old != nil {
		_, asks = old.Get("justification")
		for _, k := range old.Keys() {
			in.Set(k, old.Val(k))
		}
	}
	in.Set("command", command)
	if cwd != "" {
		in.Set("cwd", cwd)
	}
	tool.set("input", trimInput(in))
	tool.set("summary", summaryOrUndef("Bash", tool.vals["input"]))
	output, _ := get(x, "aggregated_output").(string)
	exit, hasExit := get(x, "exit_code").(float64)
	declined := is(x, "status", "declined")
	failed := is(x, "status", "failed") || declined || (hasExit && exit != 0)
	var result any = undef
	if r := truncateResult(stripANSI(output), 6000); r != "" {
		result = r
	} else if failed && hasExit {
		result = "Exited (status " + jsonx.FormatNumber(exit) + ")"
	}
	tool.set("result", result)
	var isError any = undef
	if failed {
		isError = true
	}
	tool.set("is_error", isError)
	tool.set("done", true)
	if asks {
		if declined {
			p.push(&Item{ID: tool.ID() + ":declined", Kind: "notice", Time: time, Text: "You declined Codex's request to run " + command})
		} else {
			p.push(&Item{ID: tool.ID() + ":approved", Kind: "notice", Time: time, Text: "You approved Codex to run " + command})
		}
	}
}

// codexCellEnded: a code-mode cell that ran commands has handed back. Its
// commands report for themselves (one may run on in the background long
// after), so only a request to leave the sandbox the user refused ends
// here: it never ran. False when the output is not such a cell's.
// codexCellWaited: what a cell that handed back early did after: its
// `wait` came back.
func (t *Transcript) codexCellWaited(p *parser, callID string, pl any) {
	if t.codexCellEnded(p, callID, pl) {
		return
	}
	item := p.call(callID)
	if item == nil || item.Tool == nil {
		return
	}
	text, images, failed := t.codexOutput(get(pl, "output"))
	state, rest, _ := codexCellOutput(text)
	if result := truncateResult(strings.TrimSpace(stripANSI(rest)), 6000); result != "" {
		if prev, _ := item.Tool.vals["result"].(string); prev != "" {
			result = truncateResult(prev+"\n"+result, 6000)
		}
		item.Tool.set("result", result)
	}
	if len(images) > 0 {
		prev, _ := item.Tool.vals["result_images"].([]Image)
		item.Tool.set("result_images", append(append([]Image{}, prev...), images...))
	}
	if failed || state == "failed" || item.Tool.IsError() {
		item.Tool.set("is_error", true)
	}
	item.Tool.set("done", true)
}

// codexRunningCell: the cell an `exec` output says still runs ("Script
// running with cell ID g17:1").
func codexRunningCell(output any) string {
	first, _ := output.(string)
	if blocks, ok := output.([]any); ok {
		for _, b := range blocks {
			if is(b, "type", "input_text") || is(b, "type", "output_text") {
				first, _ = get(b, "text").(string)
				break
			}
		}
	}
	if !strings.HasPrefix(first, "Script running") {
		return ""
	}
	if m := reCodexCellHeader.FindStringSubmatch(first); m != nil {
		return m[2]
	}
	return ""
}

// codexWaitCell: the cell a `wait` call waits on.
func codexWaitCell(args any) string {
	s, _ := args.(string)
	if s == "" {
		return ""
	}
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		return ""
	}
	cell, _ := get(v, "cell_id").(string)
	return cell
}

func (t *Transcript) codexCellEnded(p *parser, callID string, pl any) bool {
	var mine []*Item
	for i := 0; ; i++ {
		k := callID + "#" + strconv.Itoa(i)
		item := p.local[k]
		if item == nil && p.tools != nil {
			item = p.tools[k]
		}
		if item == nil {
			break
		}
		mine = append(mine, item)
	}
	if len(mine) == 0 {
		return false
	}
	text, images, _ := t.codexOutput(get(pl, "output"))
	state, rest, results := codexCellOutput(text)
	// The pictures it looked at (view_image) come back in the cell's output,
	// not with any one command: a tool of their own shows them (Discord:
	// tangcuyu).
	if len(images) > 0 {
		key := callID + "#img"
		seen := p.local[key]
		if seen == nil && p.tools != nil {
			seen = p.tools[key]
		}
		img := seen
		if img == nil {
			last := mine[len(mine)-1]
			img = &Item{ID: reCellCallID.ReplaceAllString(last.ID, "") + "#img", Kind: "tool", Time: last.Time,
				Tool: newTool("id", key, "name", "view_image", "done", true)}
		}
		img.Tool.set("result_images", images)
		img.Tool.set("done", true)
		if seen != nil {
			p.touch(img)
		} else {
			p.local[key] = img
			p.push(img)
		}
	}
	// A cell that ran its commands itself reports each of them here, by its
	// place in the cell: that is the only word a command started in
	// `Promise.allSettled` gets when Codex never writes an `item_completed`
	// for it (it did not, when the turn was cut short).
	byIndex := map[int]*Item{}
	for i, item := range mine {
		byIndex[i] = item
	}
	for _, r := range results {
		if r.running {
			continue
		}
		item := byIndex[r.index]
		if item == nil || item.Tool == nil || item.Tool.Done() {
			continue
		}
		// Only a reason: it never ran. One that asked to leave the sandbox
		// was refused, and says so below.
		unrun := !r.hasExit && !r.hasOutput
		if in := toolInput(item.Tool); unrun && in != nil {
			if _, asks := in.Get("justification"); asks {
				continue
			}
		}
		out := stripANSI(r.output)
		if out == "" {
			out = stripANSI(r.reason)
		}
		res := orUndef(truncateResult(out, 6000))
		if res == undef && r.hasExit && r.exit != 0 {
			res = "Exited (status " + jsonx.FormatNumber(r.exit) + ")"
		}
		item.Tool.set("result", res)
		var isError any = undef
		if (r.hasExit && r.exit != 0) || unrun {
			isError = true
		}
		item.Tool.set("is_error", isError)
		item.Tool.set("done", true)
		p.touch(item)
	}
	if state == "running" || !codexCellDeclined(rest) {
		return true
	}
	for _, item := range mine {
		tool := item.Tool
		in := toolInput(tool)
		if tool.Done() || in == nil {
			continue
		}
		if _, asks := in.Get("justification"); !asks {
			continue
		}
		tool.set("done", true)
		tool.set("is_error", true)
		tool.set("result", orUndef(truncateResult(stripANSI(rest), 6000)))
		p.touch(item)
		p.push(&Item{ID: tool.ID() + ":declined", Kind: "notice", Time: item.Time, Text: trim("You declined Codex's request to run " + tool.Command())})
	}
	return true
}

// codexFileURLPath is codexFileUrlPath: `file:///Users/me/repo` as a path;
// a plain path stays as it is; "" for none.
func codexFileURLPath(v any) string {
	s, ok := v.(string)
	if !ok || s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "file://") {
		return s
	}
	// decodeURIComponent throws on a bad escape or bytes that are not UTF-8.
	d, err := url.PathUnescape(s[len("file://"):])
	if err != nil || !utf8.ValidString(d) {
		return ""
	}
	return d
}

// codexText is the input_text and output_text blocks, joined by "\n".
func codexText(blocks []any) string {
	var parts []string
	for _, b := range blocks {
		if is(b, "type", "input_text") || is(b, "type", "output_text") {
			parts = append(parts, nz(get(b, "text"), ""))
		}
	}
	return join(parts, "\n")
}

func (t *Transcript) codexImages(blocks []any) []Image {
	var out []Image
	for _, b := range blocks {
		if is(b, "type", "input_image") {
			if img := t.storeDataURL(get(b, "image_url")); img != nil {
				out = append(out, *img)
			}
		}
	}
	return out
}

// codexOutput is a tool's output: plain text, `{output, metadata}` JSON, or
// content blocks.
func (t *Transcript) codexOutput(raw any) (string, []Image, bool) {
	if blocks, ok := raw.([]any); ok {
		return codexText(blocks), t.codexImages(blocks), false
	}
	s, ok := raw.(string)
	if !ok {
		return "", nil, false
	}
	if strings.HasPrefix(s, "{") {
		if o, ok := parseJSONString(s); ok {
			if out, ok := get(o, "output").(string); ok {
				code := orDefault(getU(get(o, "metadata"), "exit_code"), 0.0)
				return out, nil, code != 0.0
			}
		}
	}
	return s, nil, exitCodeFailed(s)
}

func (t *Transcript) storeDataURL(url any) *Image {
	if !truthy(url) {
		return nil
	}
	s, ok := url.(string)
	if !ok {
		unsure()
	}
	m := reDataURL.FindStringSubmatch(s)
	if m == nil || t.Images == nil {
		return nil
	}
	return t.Images.image(m[2], m[1])
}

// isCodexContext: `<environment_context>…</environment_context>` and its
// kin, what Codex tells the model, not what the user typed.
func isCodexContext(text string) bool {
	if m := reCodexContext.FindStringSubmatch(text); m != nil && strings.Contains(text, "</"+m[1]+">") {
		return true
	}
	return strings.HasPrefix(trimStart(text), "The following is the Codex agent history") || strings.Contains(text, ">>> RETAINED USER INSTRUCTIONS START")
}

// isGuardianAssessment: the verdict Codex's approval reviewer answers with,
// maybe in a json fence; Codex talking to itself, never a reply.
func isGuardianAssessment(text string) bool {
	t := trim(text)
	if m := reGuardianFence.FindStringSubmatch(t); m != nil {
		t = trim(m[1])
	}
	if !strings.HasPrefix(t, "{") || !strings.HasSuffix(t, "}") || !strings.Contains(t, `"risk_level"`) {
		return false
	}
	v, ok := parseJSONString(t)
	if !ok {
		return false
	}
	o, isO := jsonx.AsObject(v)
	if !isO {
		return false
	}
	return o.Has("risk_level") && (o.Has("outcome") || o.Has("user_authorization") || o.Has("rationale"))
}

// codexSaid marks the last thing Codex said, by the key it has in the map of
// calls.
const codexSaid = "codex:said"

// KeepSaid seeds a live read with the last thing said in the items before
// it: a summary written there may be told from a reply only by a line to come.
func (t *Transcript) KeepSaid(tools map[string]*Item, items []*Item) {
	if t.format() != Codex {
		return
	}
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == "assistant" {
			tools[codexSaid] = items[i]
			return
		}
	}
}

// codexCompacted is the context's compaction. Done on the computer (any
// provider but OpenAI's own), it writes the summary the conversation goes on
// from as a reply like any other, then this record with the same text after a
// preface of Codex's. That reply becomes the marker, with the text inside, so
// pages of notes to itself aren't read as an answer (X: elespitter).
func (p *parser) codexCompacted(id, time, message string) {
	const marker = "Context compacted"
	summary := trim(stripCodexCitations(message))
	if summary == "" { // done by OpenAI's servers, which hand back no text
		p.push(&Item{ID: id, Kind: "notice", Time: time, Text: marker})
		return
	}
	if said := p.find(codexSaid); said != nil && strings.HasSuffix("\n"+summary, "\n"+said.Text) {
		if p.local[codexSaid] == said {
			said.Kind, said.Text, said.Summary = "notice", marker, said.Text
		} else { // sent in an earlier read: it goes out again under its id
			p.push(&Item{ID: said.ID, Kind: "notice", Time: said.Time, Summary: said.Text, Text: marker})
		}
		delete(p.local, codexSaid)
		if p.tools != nil {
			delete(p.tools, codexSaid)
		}
		return
	}
	if strings.HasPrefix(summary, "Another language model started") {
		if _, rest, ok := strings.Cut(summary, "\n"); ok {
			summary = trim(rest)
		}
	}
	p.push(&Item{ID: id, Kind: "notice", Time: time, Summary: summary, Text: marker})
}

// codexCutSummary reports a window that may start between a compaction's
// summary and its record: the page before would show the summary as a reply.
func (t *Transcript) codexCutSummary(items []*Item) bool {
	return t.format() == Codex && len(items) > 0 && items[0].Kind == "notice" && items[0].Summary != "" &&
		strings.HasPrefix(items[0].ID, "codex-")
}

// find is a mark this read or an earlier one left, without emitting it.
func (p *parser) find(key string) *Item {
	if it := p.local[key]; it != nil {
		return it
	}
	if p.tools != nil {
		return p.tools[key]
	}
	return nil
}
