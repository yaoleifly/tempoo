package herdrtranscript

import (
	"bytes"
	"strconv"
)

var reRecapHint = re(`\s*\(disable recaps in /config\)\s*$`)

// lineID is `e.uuid ?? ”` and timeOf `e.timestamp || undefined`.
func lineID(e any, k string) string { return nz(get(e, k), "") }

func timeOf(e any) string { return orStr(get(e, "timestamp")) }

func blockID(uuid string, i int) string {
	if i > 0 {
		return uuid + ":" + strconv.Itoa(i)
	}
	return uuid
}

func (t *Transcript) parseClaude(src *span, tools map[string]*Item, base int64) []*Item {
	p := t.newParser(tools)
	src.each(func(line []byte, pos int) {
		// Where this line starts in the file, when known.
		lineOffset := int64(-1)
		if base >= 0 {
			lineOffset = base + int64(pos)
		}
		queued := bytes.Contains(line, []byte(`"queued_command"`))
		recap := bytes.Contains(line, []byte(`"away_summary"`))
		command := bytes.Contains(line, []byte(`"local_command"`))
		info := bytes.Contains(line, []byte(`"informational"`))
		if !queued && !recap && !command && !info && !bytes.Contains(line, []byte(`"message"`)) {
			return
		}
		e, ok := parseJSON(line)
		if !ok {
			return
		}
		side := truthy(get(e, "isSidechain"))
		meta := truthy(get(e, "isMeta"))
		typ := get(e, "type")
		if queued && typ == "attachment" && !side {
			if item := t.queuedItem(e, get(e, "attachment")); item != nil {
				p.push(item)
			}
			return
		}
		if recap && typ == "system" && is(e, "subtype", "away_summary") && !side {
			text := ""
			if s, ok := get(e, "content").(string); ok {
				text = trim(reRecapHint.ReplaceAllString(s, ""))
			}
			if text != "" {
				p.push(&Item{ID: lineID(e, "uuid"), Kind: "recap", Time: timeOf(e), Text: truncate(text, 4000)})
			}
			return
		}
		if command && typ == "system" && is(e, "subtype", "local_command") && !side && !meta {
			if s, ok := get(e, "content").(string); ok {
				p.push(userItems(lineID(e, "uuid"), timeOf(e), s, nil)...)
			}
			return
		}
		if info && typ == "system" && is(e, "subtype", "informational") && !side && !meta {
			text := ""
			if s, ok := get(e, "content").(string); ok {
				text = trim(stripANSI(s))
			}
			if text != "" && (is(e, "level", "warning") || is(e, "level", "error")) {
				p.push(&Item{ID: lineID(e, "uuid"), Kind: "notice", Time: timeOf(e), Text: truncate(text, 2000)})
			}
			return
		}
		if !truthy(e) || (side && !t.Sidechain) || meta || (typ != "user" && typ != "assistant") {
			return
		}
		if truthy(get(e, "isCompactSummary")) {
			p.push(&Item{ID: lineID(e, "uuid"), Kind: "notice", Time: timeOf(e), Text: "Context compacted"})
			return
		}
		if truthy(get(e, "isVisibleInTranscriptOnly")) {
			return
		}
		blocks := blocksOf(get(get(e, "message"), "content"))
		if len(blocks) == 0 {
			return
		}
		uuid := lineID(e, "uuid")
		time := timeOf(e)
		var userText []string
		var userImages []Image
		for i, b := range blocks {
			if !isObj(b) {
				continue
			}
			id := blockID(uuid, i)
			btype := get(b, "type")
			switch {
			case typ == "assistant" && btype == "text":
				if text := trim(nz(get(b, "text"), "")); text != "" {
					p.push(&Item{ID: id, Kind: "assistant", Time: time, Text: text})
				}
			case typ == "assistant" && btype == "thinking":
				if text := trim(nz(get(b, "thinking"), "")); text != "" {
					p.push(&Item{ID: id, Kind: "thinking", Time: time, Text: truncate(text, 8000)})
				}
			case typ == "assistant" && btype == "tool_use":
				name := nz(get(b, "name"), "")
				input := get(b, "input")
				callID := nz(get(b, "id"), "")
				item := &Item{ID: id, Kind: "tool", Time: time, Tool: newTool(
					"id", callID, "name", name, "summary", summaryOrUndef(name, input),
					"input", trimInput(getU(b, "input")), "done", false)}
				p.local[callID] = item
				p.push(item)
			case btype == "tool_result":
				item := p.call(nz(get(b, "tool_use_id"), ""))
				if item == nil || item.Tool == nil {
					continue
				}
				if n := item.Tool.name(); n == "Agent" || n == "Task" {
					tr := get(e, "toolUseResult")
					if get(tr, "isAsync") == true || get(tr, "status") == "async_launched" {
						item.Tool.set("background", true)
						item.Tool.set("done", false)
						continue
					}
				}
				text, images := t.resultContent(get(b, "content"))
				if text == "" && len(images) == 0 && item.Tool.name() == "Bash" {
					text = scriptedOutput(blocks, get(e, "toolUseResult"))
				}
				setResult(item.Tool, text, images, orFalsy(get(b, "is_error")))
			case typ == "user" && btype == "text":
				userText = append(userText, nz(get(b, "text"), ""))
			case typ == "user" && btype == "image":
				if img := t.storeImage(b); img != nil {
					userImages = append(userImages, *img)
				}
			}
		}
		if len(userText) > 0 || len(userImages) > 0 {
			raw := join(userText, "\n")
			items := userItems(uuid, time, raw, userImages)
			if !t.noJobs && len(items) == 1 && items[0].Kind == "notice" && bytes.Contains([]byte(raw), []byte("<task-notification>")) {
				if job := t.backgroundJob(raw, lineOffset); job != nil {
					items[0].Tool = job
				}
			}
			p.push(items...)
		}
	})
	return p.done()
}

// queuedItem: a message the user sent while Claude was working, which
// Claude Code absorbed mid-turn (recorded only as this attachment).
// The line's uuid and timestamp are read only once they are used: a value
// the TypeScript would never turn into text is no reason to give up.
func (t *Transcript) queuedItem(e, a any) *Item {
	if !truthy(a) || get(a, "type") != "queued_command" {
		return nil
	}
	if origin := get(a, "origin"); truthy(origin) && get(origin, "kind") != "human" {
		return nil
	}
	if mode := get(a, "commandMode"); truthy(mode) && mode != "prompt" {
		return nil
	}
	blocks := blocksOf(get(a, "prompt"))
	var texts []string
	var images []Image
	for _, b := range blocks {
		switch get(b, "type") {
		case "text":
			texts = append(texts, nz(get(b, "text"), ""))
		case "image":
			if img := t.storeImage(b); img != nil {
				images = append(images, *img)
			}
		}
	}
	text := join(texts, "\n")
	if isMachineMessage(text) {
		return nil
	}
	item := userItem(lineID(e, "uuid"), timeOf(e), text, images)
	if item != nil && item.Kind == "user" {
		item.Queued = true
	}
	return item
}

func (t *Transcript) resultContent(raw any) (string, []Image) {
	if s, ok := raw.(string); ok {
		return s, nil
	}
	blocks, ok := raw.([]any)
	if !ok {
		return "", nil
	}
	var texts []string
	var images []Image
	for _, b := range blocks {
		switch get(b, "type") {
		case "text":
			texts = append(texts, nz(get(b, "text"), ""))
		case "image":
			if img := t.storeImage(b); img != nil {
				images = append(images, *img)
			}
		}
	}
	return join(texts, "\n"), images
}

// scriptedOutput is what a command printed whose tool_result is empty: Claude
// Code leaves it so for a Bash call made from a script (Code Mode), and has
// the output only in the line's toolUseResult. A line has one of those, so
// with several results it is nobody's.
func scriptedOutput(blocks []any, result any) string {
	results := 0
	for _, b := range blocks {
		if get(b, "type") == "tool_result" {
			results++
		}
	}
	if results != 1 || get(result, "isImage") == true {
		return ""
	}
	var out []string
	for _, k := range []string{"stdout", "stderr"} {
		if s, _ := get(result, k).(string); s != "" {
			out = append(out, s)
		}
	}
	return join(out, "\n")
}

func (t *Transcript) storeImage(b any) *Image {
	src := get(b, "source")
	if !truthy(src) || get(src, "type") != "base64" || !truthy(get(src, "data")) || !truthy(get(src, "media_type")) || t.Images == nil {
		return nil
	}
	return t.Images.image(get(src, "data"), get(src, "media_type"))
}
