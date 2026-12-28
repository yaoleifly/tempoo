package herdrtranscript

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// piMessageID is piMessageId: a pi assistant message's items are named for
// the message's own start time (ms), which the message being written
// already has, so the finished one replaces it in every client; else the
// line's id.
func piMessageID(lineID string, m any) string {
	ts, ok := get(m, "timestamp").(float64)
	if ok && ts > 0 && ts == math.Trunc(ts) && ts <= 1<<53-1 {
		return "pi:" + strconv.FormatInt(int64(ts), 10)
	}
	return lineID
}

// parsePi reads a pi session file: a `message` line per user, assistant and
// tool-result message, tool calls inside the assistant's content, with pi's
// tools given the names and inputs of Claude Code's matching tools.
func (t *Transcript) parsePi(src *span, tools map[string]*Item) []*Item {
	p := t.newParser(tools)
	src.each(func(line []byte, _ int) {
		e, ok := parseJSON(line)
		if !ok {
			return
		}
		uuid := func() string { return lineID(e, "id") }
		time := func() string { return timeOf(e) }
		if get(e, "type") == "compaction" {
			p.push(&Item{ID: uuid(), Kind: "notice", Time: time(), Text: "Context compacted"})
			return
		}
		if get(e, "type") == "custom_message" {
			if truthy(get(e, "display")) {
				var out []string
				var images []Image
				for _, b := range blocksOf(get(e, "content")) {
					switch get(b, "type") {
					case "text":
						out = append(out, nz(get(b, "text"), ""))
					case "image":
						if img := t.storePiImage(b); img != nil {
							images = append(images, *img)
						}
					}
				}
				customType, _ := get(e, "customType").(string)
				for _, item := range piCustomItems(uuid(), time(), customType, join(out, "\n"), images, get(e, "details")) {
					p.push(item)
				}
			}
			return
		}
		var m any
		if get(e, "type") == "message" {
			m = get(e, "message")
		}
		if !truthy(m) || !isObj(m) {
			return
		}
		blocks := blocksOf(get(m, "content"))
		texts := func(push func(*Image)) []string {
			var out []string
			for _, b := range blocks {
				switch get(b, "type") {
				case "text":
					out = append(out, nz(get(b, "text"), ""))
				case "image":
					if push != nil {
						if img := t.storePiImage(b); img != nil {
							push(img)
						}
					}
				}
			}
			return out
		}
		role, _ := get(m, "role").(string)
		switch role {
		case "user":
			var images []Image
			text := join(texts(func(img *Image) { images = append(images, *img) }), "\n")
			for _, item := range userItems(uuid(), time(), text, images) {
				p.push(item)
			}
		case "assistant":
			// Named for the message, not its line: the message being written has the same ids (pi-live.ts).
			base := piMessageID(uuid(), m)
			for i, b := range blocks {
				if !isObj(b) {
					continue
				}
				id := func() string { return blockID(base, i) }
				switch get(b, "type") {
				case "text":
					if text := trim(nz(get(b, "text"), "")); text != "" {
						p.push(&Item{ID: id(), Kind: "assistant", Time: time(), Text: text})
					}
				case "thinking":
					if truthy(get(b, "redacted")) {
						continue
					}
					if text := trim(nz(get(b, "thinking"), "")); text != "" {
						p.push(&Item{ID: id(), Kind: "thinking", Time: time(), Text: truncate(text, 8000)})
					}
				case "toolCall":
					name, input := PiTool(nz(get(b, "name"), ""), get(b, "arguments"))
					callID := nz(get(b, "id"), "")
					item := &Item{ID: id(), Kind: "tool", Time: time(), Tool: newTool(
						"id", callID, "name", name, "summary", summaryOrUndef(name, input),
						"input", trimInput(input), "done", false)}
					p.local[callID] = item
					p.push(item)
				}
			}
			if get(m, "stopReason") == "error" && truthy(get(m, "errorMessage")) {
				msg, ok := get(m, "errorMessage").(string)
				if !ok {
					unsure()
					msg = jsString(get(m, "errorMessage"))
				}
				p.push(&Item{ID: base + ":error", Kind: "notice", Time: time(), Text: truncate(msg, 2000)})
			} else if get(m, "stopReason") == "aborted" {
				p.push(&Item{ID: base + ":aborted", Kind: "notice", Time: time(), Text: "Interrupted"})
			}
		case "toolResult":
			item := p.call(nz(get(m, "toolCallId"), ""))
			if item == nil || item.Tool == nil {
				return
			}
			var images []Image
			text := join(texts(func(img *Image) { images = append(images, *img) }), "\n")
			details := get(m, "details")
			isErr := truthy(get(m, "isError"))
			input := item.Tool.vals["input"]
			if next := piResultInput(item.Tool.name(), input, details); next != nil {
				if item.Tool.name() == "Edit" {
					if _, hasEdits := get(next, "edits").([]any); hasEdits {
						item.Tool.set("name", "MultiEdit")
					}
				}
				input = trimInput(next)
				item.Tool.set("input", input)
				if s, _ := item.Tool.vals["summary"].(string); s == "" {
					if s := ToolSummary(item.Tool.name(), input); s != "" {
						item.Tool.set("summary", s)
					}
				}
			}
			setResult(item.Tool, piResultText(item.Tool.name(), text, details, input, isErr), images, orFalsy(get(m, "isError")))
		case "bashExecution":
			// A command the user ran with `!`.
			command := orDefault(getU(m, "command"), "")
			cmd, ok := command.(string)
			if !ok {
				unsure()
				cmd = jsString(command)
			}
			rawOut := orDefault(getU(m, "output"), "")
			output, ok := rawOut.(string)
			if !ok {
				unsure()
				output = jsString(rawOut)
			}
			var isError any = undef
			ec := getU(m, "exitCode")
			if _, absent := ec.(undefT); !absent && ec != 0.0 {
				isError = true
			} else {
				isError = orFalsy(get(m, "cancelled"))
			}
			p.push(&Item{ID: uuid(), Kind: "tool", Time: time(), Tool: newTool(
				"id", uuid(), "name", "Bash", "summary", orUndef(ToolSummary("Bash", obj("command", cmd))),
				"input", obj("command", cmd),
				"result", orUndef(truncateResult(stripANSI(output), 6000)),
				"is_error", isError, "done", true)})
		case "custom":
			if truthy(get(m, "display")) {
				var images []Image
				text := join(texts(func(img *Image) { images = append(images, *img) }), "\n")
				customType, _ := get(m, "customType").(string)
				for _, item := range piCustomItems(uuid(), time(), customType, text, images, get(m, "details")) {
					p.push(item)
				}
			}
		case "compactionSummary":
			p.push(&Item{ID: uuid(), Kind: "notice", Time: time(), Text: "Context compacted"})
		}
	})
	return p.done()
}

const blobRefPrefix = "blob:sha256:"

var reBlobRef = lazyre.New(`^blob:sha256:([a-f0-9]{64})$`)

func readPiBlob(transcriptPath, hash, mediaType string) []byte {
	if transcriptPath == "" {
		return nil
	}
	ext, ok := imageExt[mediaType]
	if !ok {
		return nil
	}
	var dirs []string
	cur := filepath.Dir(transcriptPath)
	for range 5 {
		if filepath.Base(cur) == "sessions" {
			dirs = append(dirs, filepath.Join(filepath.Dir(cur), "blobs"))
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	dirs = append(dirs, filepath.Join(filepath.Dir(transcriptPath), "blobs"))
	names := [2]string{hash, hash + "." + ext}
	for _, dir := range dirs {
		for _, name := range names {
			p := filepath.Join(dir, name)
			st, err := os.Stat(p)
			if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > maxBlobImageBytes {
				continue
			}
			raw, err := os.ReadFile(p)
			if err == nil && len(raw) > 0 {
				return raw
			}
		}
	}
	return nil
}

func (t *Transcript) storePiImage(b any) *Image {
	if !truthy(get(b, "data")) || !truthy(get(b, "mimeType")) || t.Images == nil {
		return nil
	}
	if data, ok := get(b, "data").(string); ok && strings.HasPrefix(data, blobRefPrefix) {
		m := reBlobRef.FindStringSubmatch(data)
		mt, _ := get(b, "mimeType").(string)
		if m == nil || mt == "" {
			return nil
		}
		raw := readPiBlob(t.Path, m[1], mt)
		if len(raw) == 0 {
			return nil
		}
		return t.Images.imageRaw(raw, mt)
	}
	return t.Images.image(get(b, "data"), get(b, "mimeType"))
}
