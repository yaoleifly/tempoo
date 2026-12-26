package compaction

// The compaction archive (electron/compaction-archive.ts) for model
// messages: the Markdown dump of what a compaction folds, the file it is
// written to, and the <compaction_archives> pointer block its summary
// carries. Lengths and slices are over UTF-16 code units, as JS counts them.

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	// MaxArchiveChars is MAX_ARCHIVE_CHARS.
	MaxArchiveChars = 32 * 1024 * 1024
	// MaxArchiveValueChars is MAX_ARCHIVE_VALUE_CHARS.
	MaxArchiveValueChars = 2 * 1024 * 1024
	maxStoreBytes        = 2 * 1024 * 1024 * 1024
	archivesTag          = "compaction_archives"
)

// ErrArchiveNode: a message renders in a way this port does not reproduce
// (the caller leaves the compaction to Node).
var ErrArchiveNode = errors.New("compaction archive: node")

// ArchiveRef is CompactionArchiveRef.
type ArchiveRef struct {
	Path         string
	MessageCount int
}

// ArchiveBody is a rendered archive body, before its header.
type ArchiveBody struct {
	text      string
	truncated bool
	count     int
}

var binaryKeys = map[string]bool{"data": true, "image": true, "base64": true, "url": true, "file_data": true, "bytes": true}

var base64Prefix = lazyre.New(`^[A-Za-z0-9+/=\-_]+$`)

func looksBinary(key, v string) bool {
	if jsLen(v) <= 4_000 {
		return false
	}
	if strings.HasPrefix(v, "data:") && strings.Contains(v, ";base64,") {
		return true
	}
	return binaryKeys[key] && base64Prefix.MatchString(sliceUnits(v, 0, 256))
}

// sliceUnits is s.slice(from, to) over UTF-16 units; a split pair becomes
// U+FFFD, as a lone surrogate is written to a UTF-8 file.
func sliceUnits(s string, from, to int) string {
	u := utf16.Encode([]rune(s))
	if to > len(u) {
		to = len(u)
	}
	if from > to {
		return ""
	}
	return string(utf16.Decode(u[from:to]))
}

func binaryOmitted(v string) string {
	return "[binary data omitted from archive: " + strconv.Itoa(jsLen(v)) + " chars]"
}

// replaceBinary applies stringify's replacer (key ” at the root, index
// strings in arrays) to a copy of v.
func replaceBinary(key string, v any) any {
	switch x := v.(type) {
	case string:
		if looksBinary(key, x) {
			return binaryOmitted(x)
		}
		return x
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = replaceBinary(strconv.Itoa(i), e)
		}
		return out
	case *jsonx.Object:
		if x == nil {
			return nil
		}
		out := jsonx.NewRecord(x.Len())
		for _, k := range x.Keys() {
			out.Append(k, replaceBinary(k, x.Val(k)))
		}
		return out
	}
	return v
}

// stringifyArchive is the archive's stringify (a JSON value is never
// undefined here).
func stringifyArchive(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return string(jsonx.MarshalIndent(replaceBinary("", v), "  "))
}

type archiveWriter struct {
	b         strings.Builder
	size      int
	truncated bool
}

func (w *archiveWriter) push(s string) {
	w.b.WriteString(s)
	w.size += jsLen(s)
}

var backtickRun = lazyre.New("`+")

func (w *archiveWriter) value(label, raw string) {
	text := raw
	if n := jsLen(raw); n > MaxArchiveValueChars {
		w.truncated = true
		text = sliceUnits(raw, 0, MaxArchiveValueChars) + "\n[ARCHIVE TRUNCATED: " + strconv.Itoa(n-MaxArchiveValueChars) +
			" more chars of this " + label + " were not archived (per-value cap " + strconv.Itoa(MaxArchiveValueChars) + " chars)]"
	}
	longest := 2
	for _, m := range backtickRun.FindAllString(text, -1) {
		if len(m) > longest {
			longest = len(m)
		}
	}
	fence := strings.Repeat("`", longest+1)
	w.push(fence + "\n" + text + "\n" + fence + "\n\n")
}

// tmpl is `${v}` for a property read (has=false: undefined).
func tmpl(v any, has bool) string {
	if !has {
		return "undefined"
	}
	return jsonx.ToString(v)
}

func (w *archiveWriter) payload(label string, value any, has bool) {
	if !has {
		w.value(label, "") // stringify(undefined)
		return
	}
	if s, ok := value.(string); ok {
		if looksBinary("", s) {
			s = binaryOmitted(s)
		}
		w.value(label, s)
		return
	}
	if v, ok := jsonx.AsObject(value); ok {
		typ, _ := v.Val("type").(string)
		_, typed := v.Val("type").(string)
		inner, hasValue := v.Get("value")
		if typed && (typ == "text" || typ == "error-text") && v.Len() <= 3 {
			if s, ok := inner.(string); ok {
				w.payload(label, s, true)
				return
			}
		}
		if typed && (typ == "json" || typ == "error-json") && hasValue && v.Len() <= 3 {
			w.payload(label, inner, true)
			return
		}
		if typed && typ == "content" {
			if items, ok := inner.([]any); ok {
				for _, it := range items {
					item, isObj := jsonx.AsObject(it)
					if isObj && item.Val("type") == "text" {
						if t, ok := item.Val("text").(string); ok {
							w.payload(label, t, true)
							continue
						}
					}
					// item?.type: a primitive's properties are undefined (a
					// string's would be its own, but none is named type).
					kind, mt := "item", ""
					if isObj {
						if t, has := item.Get("type"); has && t != nil {
							kind = jsonx.ToString(t)
						}
						if m := item.Val("mediaType"); jsonx.Truthy(m) {
							mt = " (" + jsonx.ToString(m) + ")"
						}
					}
					w.push("[" + kind + mt + "]\n\n")
				}
				return
			}
		}
		var raw []string
		rest := jsonx.NewRecord(v.Len())
		for _, k := range v.Keys() {
			f := v.Val(k)
			if s, ok := f.(string); ok && !looksBinary(k, s) && (strings.Contains(s, "\n") || jsLen(s) > 200) {
				raw = append(raw, k)
				continue
			}
			rest.Append(k, f)
		}
		if len(raw) > 0 {
			if rest.Len() > 0 {
				w.value(label, stringifyArchive(rest))
			}
			for _, k := range raw {
				w.push(label + " `" + k + "`:\n\n")
				w.value(label+` field "`+k+`"`, v.Val(k).(string))
			}
			return
		}
	}
	w.value(label, stringifyArchive(value))
}

// orGet is `a ?? b` over two properties.
func orGet(o *jsonx.Object, a, b string) (any, bool) {
	if v, has := o.Get(a); has && v != nil {
		return v, true
	}
	return o.Get(b)
}

func (w *archiveWriter) modelMessage(m any, index int) error {
	msg, ok := jsonx.AsObject(m)
	if !ok || msg.Has("parts") {
		return ErrArchiveNode
	}
	role, ok := msg.Val("role").(string)
	if !ok || !isASCII(role) {
		return ErrArchiveNode
	}
	w.push("## [" + strconv.Itoa(index) + "] " + strings.ToUpper(role) + "\n\n")
	switch c := msg.Val("content").(type) {
	case string:
		w.value("text", c)
		return nil
	case []any:
		for i, part := range c {
			p, ok := jsonx.AsObject(part)
			if !ok {
				return ErrArchiveNode // p?.type of a primitive: left to Node
			}
			typ, has := p.Get("type")
			switch typ {
			case "text":
				if t := p.Val("text"); jsonx.Truthy(t) {
					s, ok := t.(string)
					if !ok {
						return ErrArchiveNode
					}
					w.value("text", s)
				}
			case "reasoning":
				if t := p.Val("text"); jsonx.Truthy(t) {
					s, ok := t.(string)
					if !ok {
						return ErrArchiveNode
					}
					w.push("### reasoning (part " + strconv.Itoa(i) + ")\n\n")
					w.value("reasoning", s)
				}
			case "tool-call", "tool-result":
				name, hasName := p.Get("toolName")
				id, hasID := p.Get("toolCallId")
				if jsonx.IsJSObject(name) || jsonx.IsJSObject(id) {
					return ErrArchiveNode
				}
				if typ == "tool-call" {
					w.push("### tool call: " + tmpl(name, hasName) + " (call `" + tmpl(id, hasID) + "`)\n\n")
					v, has := orGet(p, "input", "args")
					w.payload("tool input", v, has)
				} else {
					w.push("### tool result: " + tmpl(name, hasName) + " (call `" + tmpl(id, hasID) + "`)\n\n")
					v, has := orGet(p, "output", "result")
					w.payload("tool output", v, has)
				}
			case "image", "file":
				mt := ""
				if v := p.Val("mediaType"); jsonx.Truthy(v) {
					if jsonx.IsJSObject(v) {
						return ErrArchiveNode
					}
					mt = " (" + jsonx.ToString(v) + ")"
				}
				w.push("[" + typ.(string) + mt + "]\n\n")
			default:
				if jsonx.IsJSObject(typ) {
					return ErrArchiveNode
				}
				label := "part"
				if has && typ != nil {
					label = jsonx.ToString(typ)
				}
				w.push("### " + label + " (part " + strconv.Itoa(i) + ")\n\n")
				w.value(label, stringifyArchive(p))
			}
		}
		return nil
	}
	return ErrArchiveNode // (msg.content as Array).entries() throws: no archive
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// RenderModelArchive renders the body renderCompactionArchive writes for
// model messages (the header is added at write time).
func RenderModelArchive(messages []any) (*ArchiveBody, error) { return RenderArchive(messages) }

// RenderArchive renders the body renderCompactionArchive writes for UI
// messages (they have parts) and model messages alike.
func RenderArchive(messages []any) (*ArchiveBody, error) {
	w := &archiveWriter{}
	for i, m := range messages {
		if w.size > MaxArchiveChars {
			w.truncated = true
			var ids []string
			for _, r := range messages[i:] {
				if o, ok := jsonx.AsObject(r); ok {
					if id, ok := o.Val("id").(string); ok && id != "" {
						ids = append(ids, "`"+id+"`")
					}
				}
			}
			idList := ""
			if len(ids) > 0 {
				idList = " Their ids: " + strings.Join(ids, ", ") + "."
			}
			w.push("## [ARCHIVE TRUNCATED]\n\nThe file reached its " + strconv.Itoa(MaxArchiveChars) + "-char cap; the remaining " +
				strconv.Itoa(len(messages)-i) + " message(s) were NOT archived." + idList + "\n")
			break
		}
		var err error
		if o, ok := jsonx.AsObject(m); ok && o.Has("parts") {
			err = w.uiMessage(o, i+1)
		} else {
			err = w.modelMessage(m, i+1)
		}
		if err != nil {
			return nil, err
		}
	}
	return &ArchiveBody{text: w.b.String(), truncated: w.truncated, count: len(messages)}, nil
}

// tmplStrict is `${v}` that this port reproduces: no objects or arrays.
func tmplStrict(v any, has bool) (string, error) {
	if jsonx.IsJSObject(v) {
		return "", ErrArchiveNode
	}
	return tmpl(v, has), nil
}

// orChain is `a || b || ...` over properties (the last operand's value when
// none is truthy).
func orChain(o *jsonx.Object, keys ...string) any {
	var v any
	for _, k := range keys {
		v = o.Val(k)
		if jsonx.Truthy(v) {
			return v
		}
	}
	return v
}

// nullish is `a ?? b ?? ...` over properties: the value and whether it is
// defined.
func nullish(o *jsonx.Object, keys ...string) (any, bool) {
	var v any
	var has bool
	for _, k := range keys {
		v, has = o.Get(k)
		if has && v != nil {
			return v, true
		}
	}
	return v, has
}

// uiMessage is writeUIMessage.
func (w *archiveWriter) uiMessage(msg *jsonx.Object, index int) error {
	role, ok := msg.Val("role").(string)
	if !ok || !isASCII(role) {
		return ErrArchiveNode
	}
	id, hasID := msg.Get("id")
	ids, err := tmplStrict(id, hasID)
	if err != nil {
		return err
	}
	var meta *jsonx.Object
	if mv, has := msg.Get("metadata"); has && mv != nil {
		if meta, ok = jsonx.AsObject(mv); !ok {
			return ErrArchiveNode // a primitive's properties: not reproduced
		}
	}
	sentAt := ""
	if meta != nil {
		if s, ok := meta.Val("sentAt").(string); ok {
			sentAt = " · sent-at " + s
		}
	}
	w.push("## [" + strconv.Itoa(index) + "] " + strings.ToUpper(role) + " · id `" + ids + "`" + sentAt + "\n\n")
	if meta != nil {
		if n, ok := meta.Val("compactedPartsBefore").(float64); ok {
			w.push("(parts before #" + jsonx.ToString(n) + " of the stored row were archived by an earlier compaction)\n\n")
		}
	}
	var parts []any
	switch pv := msg.Val("parts").(type) {
	case []any:
		parts = pv
	default:
		if jsonx.Truthy(pv) {
			return ErrArchiveNode
		}
	}
	for i, part := range parts {
		p, ok := jsonx.AsObject(part)
		if !ok {
			return ErrArchiveNode
		}
		typ, ok := p.Val("type").(string)
		if !ok {
			return ErrArchiveNode
		}
		pi := strconv.Itoa(i)
		switch {
		case typ == "step-start":
			w.push("--- step ---\n\n")
		case typ == "text":
			if t := p.Val("text"); jsonx.Truthy(t) {
				s, ok := t.(string)
				if !ok {
					return ErrArchiveNode
				}
				w.value("text", s)
			}
		case typ == "reasoning":
			if t := p.Val("text"); jsonx.Truthy(t) {
				s, ok := t.(string)
				if !ok {
					return ErrArchiveNode
				}
				w.push("### reasoning (part " + pi + ")\n\n")
				w.value("reasoning", s)
			}
		case strings.HasPrefix(typ, "tool-") || typ == "dynamic-tool":
			name := orChain(p, "toolName", "name")
			if !jsonx.Truthy(name) {
				name = strings.TrimPrefix(typ, "tool-")
				if name == "" {
					name = "tool"
				}
			}
			names, err := tmplStrict(name, true)
			if err != nil {
				return err
			}
			head := "### tool: " + names + " (part " + pi
			if c := p.Val("toolCallId"); jsonx.Truthy(c) {
				cs, err := tmplStrict(c, true)
				if err != nil {
					return err
				}
				head += ", call `" + cs + "`"
			}
			if st := p.Val("state"); jsonx.Truthy(st) {
				ss, err := tmplStrict(st, true)
				if err != nil {
					return err
				}
				head += ", " + ss
			}
			w.push(head + ")\n\n")
			if in, has := nullish(p, "input", "args", "arguments"); has {
				w.push("input:\n\n")
				w.payload("tool input", in, true)
			}
			if out, has := nullish(p, "output", "result"); has {
				w.push("output:\n\n")
				w.payload("tool output", out, true)
			}
			if e := p.Val("errorText"); jsonx.Truthy(e) {
				if jsonx.IsJSObject(e) {
					return ErrArchiveNode
				}
				w.push("error:\n\n")
				w.value("tool error", jsonx.ToString(e))
			}
		case typ == "file":
			url := ""
			if u, ok := p.Val("url").(string); ok && !strings.HasPrefix(u, "data:") {
				url = " " + u
			}
			fname := orChain(p, "filename", "name")
			if !jsonx.Truthy(fname) {
				fname = "attachment"
			}
			fs, err := tmplStrict(fname, true)
			if err != nil {
				return err
			}
			mt := ""
			if m := p.Val("mediaType"); jsonx.Truthy(m) {
				ms, err := tmplStrict(m, true)
				if err != nil {
					return err
				}
				mt = " (" + ms + ")"
			}
			w.push("[file: " + fs + mt + url + "]\n\n")
		default:
			w.push("### " + typ + " (part " + pi + ")\n\n")
			w.value(typ, stringifyArchive(p))
		}
	}
	return nil
}

// ISOTime is Date.prototype.toISOString.
func ISOTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func archiveHeader(threadID string, seq int, createdAt time.Time, count int, truncated bool, previous []ArchiveRef) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Compaction archive #%d — thread %s\n\n", seq, threadID)
	fmt.Fprintf(&b, "Archived %s: the full original text of the %d message(s) this compaction folded into its summary, in order.\n", ISOTime(createdAt), count)
	b.WriteString("Sections are `## [n] ROLE · id`; grep for an id, a path or an error string, or Read with offset/limit.\n")
	if truncated {
		b.WriteString("NOTE: parts of this archive were cut by size caps; every cut is marked \"ARCHIVE TRUNCATED\".\n")
	}
	if len(previous) > 0 {
		lines := make([]string, len(previous))
		for i, a := range previous {
			lines[i] = "- `" + a.Path + "` (" + strconv.Itoa(a.MessageCount) + " messages)"
		}
		b.WriteString("Earlier compactions of this thread are archived in:\n" + strings.Join(lines, "\n") + "\n")
	}
	b.WriteString("\n---\n\n")
	return b.String()
}

// sanitizeThreadID is sanitizeThreadId (per UTF-16 unit).
func sanitizeThreadID(id string) string {
	u := utf16.Encode([]rune(id))
	var b strings.Builder
	for i, c := range u {
		if i >= 120 {
			break
		}
		if c < 0x80 && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			b.WriteByte(byte(c))
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

var seqName = lazyre.New(`^(\d+)-`)

func nextSeq(dir string) int {
	max := 0
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 1
	}
	for _, e := range entries {
		if m := seqName.FindStringSubmatch(e.Name()); m != nil {
			if n, err := strconv.ParseFloat(m[1], 64); err == nil && int(n) > max {
				max = int(n)
			}
		}
	}
	return max + 1
}

// ArchiveNow is the archive's clock (tests pin it).
var ArchiveNow = time.Now

// WriteArchive is writeCompactionArchive: nil (with Node's warning) when the
// write fails; the compaction goes on without an archive.
func WriteArchive(root, threadID string, body *ArchiveBody, previous []ArchiveRef) *ArchiveRef {
	if body == nil || body.count == 0 {
		return nil
	}
	ref, err := writeArchive(root, threadID, body, previous)
	if err != nil {
		log.Printf("[CompactionArchive] Could not write the compaction archive; compacting without one: %v", err)
		return nil
	}
	return ref
}

func writeArchive(root, threadID string, body *ArchiveBody, previous []ArchiveRef) (*ArchiveRef, error) {
	dir := filepath.Join(root, sanitizeThreadID(threadID))
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return nil, err
	}
	seq := nextSeq(dir)
	createdAt := ArchiveNow()
	text := archiveHeader(threadID, seq, createdAt, body.count, body.truncated, previous) + body.text
	stamp := strings.NewReplacer(":", "-", ".", "-").Replace(ISOTime(createdAt))
	path := filepath.Join(dir, fmt.Sprintf("%04d-%s.md", seq, stamp))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return nil, err
	}
	_, werr := f.WriteString(text)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return nil, werr
	}
	schedulePrune(root)
	if body.truncated {
		log.Printf("[ContextCompactor] Compaction archive hit its size caps (marked in file): %s", path)
	}
	return &ArchiveRef{Path: path, MessageCount: body.count}, nil
}

var pruneMu sync.Mutex
var prunePending bool

func schedulePrune(root string) {
	pruneMu.Lock()
	if prunePending {
		pruneMu.Unlock()
		return
	}
	prunePending = true
	pruneMu.Unlock()
	go func() {
		pruneMu.Lock()
		prunePending = false
		pruneMu.Unlock()
		pruneStore(root)
	}()
}

func pruneStore(root string) {
	type file struct {
		full  string
		mtime time.Time
		size  int64
	}
	var files []file
	dirs, err := os.ReadDir(root)
	if err != nil {
		return
	}
	var total int64
	for _, d := range dirs {
		full := filepath.Join(root, d.Name())
		names, err := os.ReadDir(full)
		if err != nil {
			continue
		}
		for _, n := range names {
			st, err := os.Stat(filepath.Join(full, n.Name()))
			if err == nil && st.Mode().IsRegular() {
				files = append(files, file{filepath.Join(full, n.Name()), st.ModTime(), st.Size()})
				total += st.Size()
			}
		}
	}
	if total <= maxStoreBytes {
		return
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].mtime.Before(files[j].mtime) })
	for _, f := range files {
		if total <= maxStoreBytes {
			break
		}
		if os.Remove(f.full) == nil {
			total -= f.size
		}
	}
}

// ---- the pointer block -----------------------------------------------------

const archivesOpen, archivesClose = "<" + archivesTag + ">", "</" + archivesTag + ">"

// archiveBlocks are the ARCHIVES_BLOCK_REGEX matches ([start, end) pairs).
func archiveBlocks(text string) [][2]int {
	var out [][2]int
	for i := 0; ; {
		s := strings.Index(text[i:], archivesOpen)
		if s < 0 {
			return out
		}
		s += i
		e := strings.Index(text[s+len(archivesOpen):], archivesClose)
		if e < 0 {
			return out
		}
		e += s + len(archivesOpen) + len(archivesClose)
		out = append(out, [2]int{s, e})
		i = e
	}
}

var archiveLine = lazyre.New("^- `([^`]+)` \\((\\d+) messages?\\)")

// ParseArchiveRefs is parseArchiveRefs. ok false: a block holds a line
// terminator Go's multiline mode does not split on (\r, U+2028, U+2029).
func ParseArchiveRefs(text string) ([]ArchiveRef, bool) {
	var refs []ArchiveRef
	for _, b := range archiveBlocks(text) {
		block := text[b[0]:b[1]]
		if strings.ContainsAny(block, "\r  ") {
			return nil, false
		}
		for _, line := range strings.Split(block, "\n") {
			if m := archiveLine.FindStringSubmatch(line); m != nil {
				n, err := strconv.ParseFloat(m[2], 64)
				if err != nil || n > 1<<53 {
					return nil, false
				}
				refs = append(refs, ArchiveRef{Path: m[1], MessageCount: int(n)})
			}
		}
	}
	return DedupeRefs(refs), true
}

// DedupeRefs is dedupeRefs.
func DedupeRefs(refs []ArchiveRef) []ArchiveRef {
	seen := map[string]bool{}
	out := []ArchiveRef{}
	for _, r := range refs {
		if !seen[r.Path] {
			seen[r.Path] = true
			out = append(out, r)
		}
	}
	return out
}

// StripArchiveBlocks is stripArchiveBlocks.
func StripArchiveBlocks(text string) string {
	var b strings.Builder
	at := 0
	for _, r := range archiveBlocks(text) {
		b.WriteString(text[at:r[0]])
		at = r[1]
	}
	b.WriteString(text[at:])
	return jsTrim(b.String())
}

// MaxRenderedArchiveRefs is MAX_RENDERED_ARCHIVE_REFS: maximum number of
// archive file paths listed in <compaction_archives> inside a summary so very
// long-lived threads don't accumulate an unbounded pointer block (Discord: iamguantik).
const MaxRenderedArchiveRefs = 10

// RenderArchiveBlock is renderArchiveBlock.
func RenderArchiveBlock(refs []ArchiveRef) string {
	if len(refs) == 0 {
		return ""
	}
	truncated := len(refs) > MaxRenderedArchiveRefs
	shown := refs
	if truncated {
		shown = refs[len(refs)-MaxRenderedArchiveRefs:]
	}
	latest := shown[len(shown)-1]
	lines := make([]string, len(shown))
	for i, r := range shown {
		lines[i] = "- `" + r.Path + "` (" + strconv.Itoa(r.MessageCount) + " messages)"
		if i == len(shown)-1 {
			lines[i] += " — latest"
		}
	}
	var scope string
	if truncated {
		slash := strings.LastIndexAny(latest.Path, `/\`)
		dir := latest.Path
		if slash > 0 {
			dir = latest.Path[:slash]
		}
		scope = "showing the latest " + strconv.Itoa(len(shown)) + " files, oldest first; earlier archives live in `" + dir + "` and are linked from `" + shown[0].Path + "`"
	} else if len(shown) == 1 {
		scope = "one file"
	} else {
		scope = strconv.Itoa(len(shown)) + " files, oldest first; each covers one compaction"
	}
	return archivesOpen + "\n" +
		"The full original text of the compacted messages is archived on this machine (" + scope + "):\n" +
		strings.Join(lines, "\n") + "\n" +
		"This summary is lossy. When you need an exact detail — a path, a command, an error message, a tool output, what the user literally said — grep these files or Read them with offset/limit instead of guessing from the summary. Start with `" + latest.Path + "`.\n" +
		archivesClose
}

// WithArchiveBlock is withArchiveBlock.
func WithArchiveBlock(summary string, refs []ArchiveRef) string {
	body := StripArchiveBlocks(summary)
	block := RenderArchiveBlock(DedupeRefs(refs))
	if block == "" {
		return body
	}
	if body == "" {
		return block
	}
	return body + "\n\n" + block
}
