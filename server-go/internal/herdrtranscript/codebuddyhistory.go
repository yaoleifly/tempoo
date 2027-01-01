package herdrtranscript

import (
	"bufio"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// CodeBuddy Code (@tencent-ai/codebuddy-code) keeps a session as
// <config>/projects/<folder>/<session>.jsonl, a line per message, thought,
// tool call and result, in the OpenAI Responses shape. Its tools have Claude
// Code's names and arguments, so the chat is read from a copy of the session
// written as Claude Code's lines, as Grok Build's and opencode's are.

// CodeBuddyHome is CodeBuddy's config folder: CODEBUDDY_CONFIG_DIR, or
// ~/.codebuddy.
func CodeBuddyHome(env, home string) string {
	if env != "" && filepath.IsAbs(env) {
		return env
	}
	return filepath.Join(home, ".codebuddy")
}

// CodeBuddyCopiesDir is where the copies are written.
func CodeBuddyCopiesDir() string { return filepath.Join(nodeTmpdir(), "alma-codebuddy-history") }

// A session named by the person ("--session-id review:2") is a letter or
// number, then letters, numbers, '-', '_' and ':'. No path can be made of it.
var reCodeBuddyID = lazyre.New(`^[A-Za-z0-9][A-Za-z0-9_:-]{0,127}$`)

// ValidCodeBuddyID says whether id can be the name of a session.
func ValidCodeBuddyID(id string) bool { return reCodeBuddyID.MatchString(id) }

// CodeBuddyProjectDir is the folder of cwd's sessions in configDir as
// CodeBuddy names it: the path with '-' for each character that isn't a
// letter or a number, without the leading one.
func CodeBuddyProjectDir(cwd, configDir string) string {
	return filepath.Join(configDir, "projects", strings.TrimLeft(claudeProjectDir(cwd), "-"))
}

var (
	cbFoundMu sync.Mutex
	cbFound   jsMapCache[string] // each session's file, by config folder and id
)

// FindCodeBuddyTranscript is the file of session id in configDir, "" for
// none. A file once found stays where it is, so it is only looked at again.
func FindCodeBuddyTranscript(id, cwd, configDir string) string {
	if configDir == "" || !ValidCodeBuddyID(id) {
		return ""
	}
	key := configDir + "\x00" + id
	cbFoundMu.Lock()
	known, _ := cbFound.get(key)
	cbFoundMu.Unlock()
	if known != "" && exists(known) {
		return known
	}
	found := ""
	if cwd != "" {
		if p := filepath.Join(CodeBuddyProjectDir(cwd, configDir), id+".jsonl"); exists(p) {
			found = p
		}
	}
	if found == "" {
		projects, _ := readdirNames(filepath.Join(configDir, "projects"))
		for _, name := range projects {
			if p := filepath.Join(configDir, "projects", name, id+".jsonl"); exists(p) {
				found = p
				break
			}
		}
	}
	if found != "" {
		cbFoundMu.Lock()
		cbFound.set(key, found)
		cbFound.trimTo(256)
		cbFoundMu.Unlock()
	}
	return found
}

// cbImageMax is the largest picture a copy carries.
const cbImageMax = 10 * mb

var (
	reCbReminder = lazyre.New(`(?s)^\s*<system-reminder[^>]*>.*?</system-reminder>\s*`)
	reCbHint     = lazyre.New(`(?s)\s*<system-reminder data-role="tool-hint">.*?</system-reminder>\s*$`)
	reCbAgentID  = lazyre.New(`\s*\[Agent ID: agent-[^\]]*\]\s*$`)
	reCbCommand  = lazyre.New(`(?s)^\s*(?:<command-message>.*?</command-message>\s*)?(<command-name>.*?</command-name>)(\s*<command-args>.*?</command-args>)?`)
	reCbUltra    = lazyre.New("(?s)^\\s*<local-command-stdout>\\s*<system-reminder data-role=\"ultra_effort_(enter|exit)\">(?:.*?now `([A-Za-z]+)`)?")
	reCbAnswer   = lazyre.New(`^\s*·\s*(.*?)\s*→\s*(.*)$`)
)

const (
	cbCaveat      = `<system-reminder data-role="command-caveat">`
	cbInterrupted = "Interrupted by user"
)

// codeBuddyReader turns a session's lines into transcript lines. It keeps the
// calls that have no result yet: a command that was stopped never gets one.
type codeBuddyReader struct {
	blobs string // the folder pictures may be read from
	open  []string
}

// image is a picture as Claude Code writes one, nil when it can't be shown.
func (r *codeBuddyReader) image(part *jsonx.Object) *jsonx.Object {
	block := func(mime, data string) *jsonx.Object {
		return obj("type", "image", "source", obj("type", "base64", "media_type", mime, "data", data))
	}
	ref := part
	if o := grokObj(part.Val("image")); grokStr(o.Val("type")) == "image_blob_ref" {
		ref = o
	}
	if grokStr(ref.Val("type")) == "image_blob_ref" {
		p, mime := filepath.Clean(grokStr(ref.Val("blob_path"))), grokStr(ref.Val("mime"))
		if r.blobs == "" || !strings.HasPrefix(p, r.blobs+string(filepath.Separator)) || !strings.HasPrefix(mime, "image/") {
			return nil
		}
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > cbImageMax {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		return block(mime, base64.StdEncoding.EncodeToString(b))
	}
	uri := grokStr(part.Val("image"))
	if uri == "" {
		uri = grokStr(part.Val("image_url"))
	}
	head, data, ok := strings.Cut(uri, ";base64,")
	if mime := strings.TrimPrefix(head, "data:"); ok && strings.HasPrefix(mime, "image/") && len(data) <= cbImageMax*4/3 {
		return block(mime, data)
	}
	return nil
}

// parts are the text and the pictures of a message's or a result's content.
func (r *codeBuddyReader) parts(content any) (texts []string, images []any) {
	switch v := content.(type) {
	case string:
		return []string{v}, nil
	case *jsonx.Object:
		content = []any{v}
	}
	list, _ := content.([]any)
	for _, c := range list {
		if s, ok := c.(string); ok {
			texts = append(texts, s)
			continue
		}
		o := grokObj(c)
		switch typ := grokStr(o.Val("type")); typ {
		case "input_text", "output_text", "text", "refusal":
			if t := grokStr(orDefault(getU(o, "text"), getU(o, "refusal"))); t != "" {
				texts = append(texts, t)
			}
		case "image_blob_ref", "input_image", "image", "image_url":
			if img := r.image(o); img != nil {
				images = append(images, img)
			} else {
				texts = append(texts, "[image]")
			}
		}
	}
	return texts, images
}

// cbTool is a call under the name and arguments Claude Code has for it.
func cbTool(name string, args any) (string, any) {
	a := grokArgs(args)
	switch name {
	case "DeferExecuteTool": // a tool loaded when needed, an MCP server's among them
		if inner := grokStr(a.Val("toolName")); inner != "" {
			return cbTool(inner, a.Val("params"))
		}
	case "ViewImage":
		return "Read", obj("file_path", getU(a, "image_path"))
	}
	return name, a
}

// cbAnswers is what the person chose as Claude Code tells it, from CodeBuddy's
// " · question → answer" lines; "" when text has none.
func cbAnswers(text string) string {
	var pairs []string
	for _, l := range strings.Split(text, "\n") {
		if m := reCbAnswer.FindStringSubmatch(l); m != nil {
			pairs = append(pairs, jsonx.MarshalString(m[1])+"="+jsonx.MarshalString(m[2]))
		}
	}
	if len(pairs) == 0 {
		return ""
	}
	return "Your questions have been answered: " + strings.Join(pairs, ", ") + ". You can now continue with these answers in mind."
}

// result is what a tool gave back: its text, its pictures and whether it failed.
func (r *codeBuddyReader) result(o *jsonx.Object, name string) (text string, images []any, failed bool) {
	p := grokObj(o.Val("providerData"))
	tool := grokObj(p.Val("toolResult"))
	raw := grokObj(tool.Val("rawResponse"))
	texts, images := r.parts(o.Val("output"))
	text = strings.Join(texts, "\n")
	switch v := tool.Val("content").(type) { // the text without what CodeBuddy adds for the model
	case string:
		text = v
	case []any:
		var list []string
		for _, x := range v {
			s, ok := x.(string)
			if !ok {
				list = nil
				break
			}
			list = append(list, s)
		}
		if len(list) > 0 || len(v) == 0 {
			text = strings.Join(list, "\n")
		}
	}
	failed = grokStr(o.Val("status")) == "incomplete" || jsonx.Truthy(raw.Val("is_error"))
	switch name {
	case "Bash":
		// What was printed, both streams as they came; one too long is kept in a
		// file, and text says which.
		if out, ok := grokObj(tool.Val("renderer")).Val("value").(string); ok && !strings.HasPrefix(text, "<persisted-output>") {
			if text = out; out == "(No content)" {
				text = ""
			}
		}
		if code, ok := raw.Val("exitCode").(float64); ok && code != 0 {
			failed = true
			text = strings.TrimRight("Exit code "+jsonx.FormatNumber(code)+"\n"+text, "\n")
		}
	case "AskUserQuestion":
		if a := cbAnswers(text); a != "" {
			text = a
		}
	case "Agent", "Task":
		text = reCbAgentID.ReplaceAllLiteralString(text, "")
	}
	return reCbHint.ReplaceAllLiteralString(text, ""), images, failed
}

// lines are the transcript lines one line of a session makes.
func (r *codeBuddyReader) lines(raw []byte) []*jsonx.Object {
	v, err := jsonx.Parse(raw)
	if err != nil {
		return nil
	}
	o := grokObj(v)
	typ := grokStr(o.Val("type"))
	if typ != "message" && typ != "reasoning" && typ != "function_call" && typ != "function_call_result" {
		return nil
	}
	key := grokStr(o.Val("id"))
	p := grokObj(o.Val("providerData"))
	skip := jsonx.Truthy(p.Val("skipRun"))
	var at any = undef
	if ms, ok := o.Val("timestamp").(float64); ok {
		if s, err := jsISOString(ms); err == nil {
			at = s
		}
	}
	line := func(typ, k string, more ...any) *jsonx.Object {
		return obj(append([]any{"type", typ, "uuid", k, "timestamp", at, "sessionId", getU(o, "sessionId"), "cwd", getU(o, "cwd")}, more...)...)
	}
	user := func(k string, content any) *jsonx.Object {
		return line("user", k, "message", obj("role", "user", "content", content))
	}
	assistant := func(block *jsonx.Object) *jsonx.Object {
		model := grokStr(p.Val("requestModelId"))
		if model == "" {
			model = grokStr(p.Val("model"))
		}
		return line("assistant", key, "message", obj("role", "assistant", "model", orUndef(model), "content", []any{block}, "usage", cbUsage(p.Val("usage"))))
	}
	// A call that never got its result ended when the turn did.
	closeOpen := func() (out []*jsonx.Object) {
		for i, id := range r.open {
			out = append(out, user(key+":stopped:"+strconv.Itoa(i), []any{obj("type", "tool_result", "tool_use_id", id, "content", cbInterrupted, "is_error", true)}))
		}
		r.open = nil
		return out
	}
	switch typ {
	case "reasoning":
		texts := cbReasoning(o)
		if jsonx.TrimJS(texts) == "" {
			return nil
		}
		return []*jsonx.Object{assistant(obj("type", "thinking", "thinking", texts))}
	case "function_call":
		id := grokStr(o.Val("callId"))
		name, input := cbTool(grokStr(o.Val("name")), o.Val("arguments"))
		if id == "" || name == "" {
			return nil
		}
		r.open = append(r.open, id)
		return []*jsonx.Object{assistant(obj("type", "tool_use", "id", id, "name", name, "input", input))}
	case "function_call_result":
		id := grokStr(o.Val("callId"))
		for i, x := range r.open {
			if x == id {
				r.open = append(r.open[:i:i], r.open[i+1:]...)
				break
			}
		}
		text, images, failed := r.result(o, grokStr(o.Val("name")))
		var content any = text
		if len(images) > 0 {
			content = append([]any{obj("type", "text", "text", text)}, images...)
		}
		block := obj("type", "tool_result", "tool_use_id", id, "content", content)
		if failed {
			block.Set("is_error", true)
		}
		return []*jsonx.Object{user(key, []any{block})}
	}
	texts, images := r.parts(o.Val("content"))
	switch grokStr(o.Val("role")) {
	case "user":
		if jsonx.Truthy(p.Val("isSummary")) || jsonx.Truthy(p.Val("isCompacted")) {
			return []*jsonx.Object{line("user", key, "isCompactSummary", true, "message", obj("role", "user", "content", strings.Join(texts, "\n")))}
		}
		if jsonx.Truthy(p.Val("isManualCompactCommand")) {
			return []*jsonx.Object{user(key, "<command-name>/compact</command-name>")}
		}
		if skip { // a command of CodeBuddy's own and what it printed
			text := strings.Join(texts, "\n")
			if strings.HasPrefix(text, cbCaveat) {
				return nil
			}
			// Ultracode's switch prints what it tells the model.
			if m := reCbUltra.FindStringSubmatch(text); m != nil {
				level := "ultracode"
				if m[1] == "exit" {
					level = m[2]
				}
				if level == "" {
					return nil
				}
				text = "<local-command-stdout>Model reasoning effort set to `" + level + "`.</local-command-stdout>"
			}
			return []*jsonx.Object{user(key, text)}
		}
		out := closeOpen()
		var kept []string
		for _, t := range texts {
			t = reCbReminder.ReplaceAllLiteralString(t, "")
			if m := reCbCommand.FindStringSubmatch(t); m != nil {
				t = m[1] + m[2] // the rest is the command's own prompt
			}
			if jsonx.TrimJS(t) != "" {
				kept = append(kept, t)
			}
		}
		text := strings.Join(kept, "\n")
		switch {
		case len(images) > 0:
			blocks := images
			if text != "" {
				blocks = append([]any{obj("type", "text", "text", text)}, images...)
			}
			return append(out, user(key, blocks))
		case text != "":
			return append(out, user(key, text))
		}
		return out
	case "assistant":
		text := strings.Join(texts, "\n")
		if failure := grokStr(grokObj(p.Val("error")).Val("message")); failure != "" {
			out := closeOpen()
			if failure == cbInterrupted {
				return append(out, user(key, "[Request interrupted by user]"))
			}
			if text == "" {
				text = failure
			}
			return append(out, line("system", key, "subtype", "informational", "level", "error", "content", text))
		}
		if jsonx.TrimJS(text) == "" {
			return nil
		}
		return []*jsonx.Object{assistant(obj("type", "text", "text", text))}
	}
	return nil
}

// cbReasoning is a thought's text: what the model wrote, else its summary.
func cbReasoning(o *jsonx.Object) string {
	for _, k := range []string{"rawContent", "content", "summary"} {
		list, _ := o.Val(k).([]any)
		var parts []string
		for _, c := range list {
			if t := grokStr(grokObj(c).Val("text")); t != "" {
				parts = append(parts, t)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n\n")
		}
	}
	return ""
}

// cbUsage is a request's tokens under Claude Code's names, undefined when the
// line has none.
func cbUsage(v any) any {
	u, ok := v.(*jsonx.Object)
	if !ok {
		return undef
	}
	num := func(v any) float64 { n, _ := v.(float64); return n }
	cached := 0.0
	if list, _ := u.Val("inputTokensDetails").([]any); len(list) > 0 {
		cached = num(grokObj(list[0]).Val("cached_tokens"))
	}
	in := num(u.Val("inputTokens"))
	if cached > in {
		cached = in
	}
	return obj("input_tokens", in-cached, "cache_read_input_tokens", cached, "output_tokens", num(u.Val("outputTokens")))
}

// codeBuddyCopy is a copy being kept: how far the session was read and how
// long the copy was after that. The same session always makes the same copy,
// so a copy that isn't that long is simply written again.
type codeBuddyCopy struct {
	mu     sync.Mutex
	read   int64
	size   int64
	reader codeBuddyReader
}

var (
	cbCopiesMu sync.Mutex
	cbCopies   jsMapCache[*codeBuddyCopy] // by session file and copy
)

// CodeBuddyHistoryCopy is a transcript-shaped copy of the session src in dir,
// brought up to date: what CodeBuddy wrote since is added at its end. blobs is
// the folder src's pictures are in; ok=false when src can't be read or the
// copy can't be written.
func CodeBuddyHistoryCopy(id, src, blobs, dir string) (string, bool) {
	if src == "" || dir == "" || !ValidCodeBuddyID(id) {
		return "", false
	}
	// ':' can't be in a file name on Windows.
	file := filepath.Join(dir, strings.ReplaceAll(id, ":", "_")+".jsonl")
	cbCopiesMu.Lock()
	c, ok := cbCopies.get(src + "\x00" + file)
	if !ok {
		c = &codeBuddyCopy{}
		cbCopies.set(src+"\x00"+file, c)
		cbCopies.trim()
	}
	cbCopiesMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	in, err := os.Open(src)
	if err != nil {
		return "", false
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return "", false
	}
	whole := true
	if have, err := os.Stat(file); err == nil && c.read > 0 && have.Size() == c.size && fi.Size() >= c.read {
		whole = false
	}
	if !whole && fi.Size() == c.read {
		return file, true
	}
	if whole {
		c.read, c.size, c.reader = 0, 0, codeBuddyReader{}
	}
	c.reader.blobs = blobs
	if !c.add(in, file, dir, whole) {
		c.read = 0 // what the copy has now isn't known
		return "", false
	}
	return file, true
}

// add writes what in has after c.read at the copy's end, or a new copy (through
// a temp file, so that nobody reads half of one).
func (c *codeBuddyCopy) add(in *os.File, file, dir string, whole bool) bool {
	if _, err := in.Seek(c.read, io.SeekStart); err != nil {
		return false
	}
	to, flags := file, os.O_WRONLY|os.O_APPEND
	if whole {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return false
		}
		to, flags = file+"."+strconv.Itoa(os.Getpid())+".tmp", os.O_WRONLY|os.O_CREATE|os.O_TRUNC
	}
	f, err := os.OpenFile(to, flags, 0o600)
	if err != nil {
		return false
	}
	w := bufio.NewWriterSize(f, 64<<10)
	r := bufio.NewReaderSize(in, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil { // the end, or a line still being written: it waits
			break
		}
		c.read += int64(len(line))
		for _, l := range c.reader.lines(line) {
			n, _ := w.WriteString(jsonx.MarshalString(l) + "\n")
			c.size += int64(n)
		}
	}
	ferr, cerr := w.Flush(), f.Close()
	if ferr != nil || cerr != nil {
		return false
	}
	return !whole || os.Rename(to, file) == nil
}
