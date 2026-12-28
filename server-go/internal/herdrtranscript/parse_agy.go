package herdrtranscript

// Antigravity's (agy's) transcript (transcript.ts parseAgy and the
// HerdrTranscript agy methods): one step per line,
// `brain/<id>/.system_generated/logs/transcript.jsonl`, its branches after
// a rewind, and the steps it cut short there that transcript_full.jsonl
// beside it has whole.

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Agy is Antigravity's format.
const Agy = "agy"

// agyAsk is AGY_ASK: the name agy's question goes by, the one pi's has,
// which every client draws as a question.
const agyAsk = "ask_user_question"

// agyFullWaitMs is AGY_FULL_WAIT_MS: how long a stream holds back a
// cut-short step for its whole copy.
const agyFullWaitMs = 5_000

// agyNow is Date.now(), for tests.
var agyNow = func() float64 { return float64(time.Now().UnixMilli()) }

var (
	reAgyCallStep   = lazyre.New(`^agy:(\d+):`)
	reAgyRequest    = lazyre.New(`(?s)<USER_REQUEST>\r?\n?(.*?)\r?\n?</USER_REQUEST>`)
	reAgyRequestTop = re(`^\s*<USER_REQUEST>\r?\n?`)
	// /<(ADDITIONAL_METADATA|USER_SETTINGS_CHANGE)>[\s\S]*?(<\/\1>|$)/g, the backreference spelled out.
	reAgyMeta        = lazyre.New(`<ADDITIONAL_METADATA>(?s:.*?)(?:</ADDITIONAL_METADATA>|$)|<USER_SETTINGS_CHANGE>(?s:.*?)(?:</USER_SETTINGS_CHANGE>|$)`)
	reAgyResultHead  = lazyre.New(`^(?:(?:Created|Completed) At: [^\n]*\n)+\n?`)
	reAgyAnswer      = re(`^A(\d+):\s?([^\r\n\x{2028}\x{2029}]*)$`)
	reAgyLineEnd     = lazyre.New(`\r?\n`)
	reAgyHeadStep    = re(`"step_index"\s*:\s*(\d+)`)
	reAgyHeadType    = re(`"type"\s*:\s*"([A-Z_]*)"`)
	reAgyHeadAt      = re(`"created_at"\s*:\s*"([^"\\]*)"`)
	reAgyFirstStep   = re(`^\s*\{\s*"step_index"\s*:\s*(\d+)`)
	reAgyTruncMarker = lazyre.New(`<truncated \d+ bytes>`)
)

// ParseAgy is parseAgy without the file: the items of agy's lines, for
// agy's own history (no cut, no whole copies).
func ParseAgy(buf []byte, tools map[string]*Item) (items []*Item, err error) {
	defer guard(&err)
	return parseAgy(buf, tools, nil, nil, nil), nil
}

// parseAgy reads agy's steps. The user's turns are USER_INPUT steps, the
// model's PLANNER_RESPONSE steps (thinking, text, tool calls), and each
// call's result is the GENERIC step that follows, in order: calls carry no
// ID, so a result goes to the oldest call of the latest response still
// waiting for one. SYSTEM_MESSAGE steps and CHECKPOINT steps (the
// compaction summary) are not shown as talk. A line a later line started
// again from (a rewind) is dropped, and cut knows those the rest of the
// file left behind; full is the step whole, for one agy cut short.
func parseAgy(buf []byte, tools map[string]*Item, cut func(at int, step float64) bool, full func(e any) any, onMiss func(at int, raw []byte, e any, toolItem *Item)) []*Item {
	return parseAgySpan(memSpan(buf), tools, cut, full, onMiss)
}

// parseAgySpan is parseAgy of what src reads, in two passes: the steps
// first, for the lines a later one started again from, then the lines
// kept. The caller checks src.err.
func parseAgySpan(src *span, tools map[string]*Item, cut func(at int, step float64) bool, full func(e any) any, onMiss func(at int, raw []byte, e any, toolItem *Item)) []*Item {
	out := []*Item{}
	local := map[string]*Item{}
	var order []string
	// The calls of the last response an earlier read saw, still waiting.
	var waiting []*Item
	if tools != nil {
		stepOf := func(t *Item) float64 {
			m := reAgyCallStep.FindStringSubmatch(t.Tool.ID())
			if m == nil {
				return -1
			}
			n, _ := strconv.ParseFloat(m[1], 64)
			return n
		}
		last := -1.0
		var open []*Item
		for _, t := range tools {
			if t.Tool != nil && !t.Tool.Done() && stepOf(t) >= 0 {
				open = append(open, t)
				last = max(last, stepOf(t))
			}
		}
		for _, t := range open {
			if stepOf(t) == last {
				waiting = append(waiting, t)
			}
		}
		// The Map's order: a response's calls went in by their index.
		sort.SliceStable(waiting, func(i, j int) bool { return agyCallIndex(waiting[i]) < agyCallIndex(waiting[j]) })
	}
	type line struct {
		at, end int
		step    float64
	}
	var steps []line
	for pos, l := range src.lines() {
		l = bytes.TrimSuffix(l, []byte{'\r'})
		steps = append(steps, line{pos, pos + len(l), agyStepOf(l)})
	}
	if src.err != nil {
		return nil
	}
	floor := math.Inf(1)
	keep := make([]bool, len(steps))
	for i := len(steps) - 1; i >= 0; i-- {
		s := steps[i]
		keep[i] = s.step >= 0 && s.step < floor && (cut == nil || !cut(s.at, s.step))
		if s.step >= 0 {
			floor = min(floor, s.step)
		}
	}
	i := -1
	for _, rawLine := range src.lines() {
		i++
		if i >= len(steps) {
			break // the file changed between the passes
		}
		if !keep[i] {
			continue
		}
		s := steps[i]
		rawLine = bytes.TrimSuffix(rawLine, []byte{'\r'})
		e, ok := parseJSON(rawLine)
		if !ok {
			continue
		}
		si, isNum := get(e, "step_index").(float64)
		if !isObj(e) || !isNum {
			continue
		}
		unresolved := false
		if full != nil && agyTruncated(e) {
			if f := full(e); f != nil {
				e = f
				si, _ = get(e, "step_index").(float64)
			} else {
				unresolved = true
			}
		}
		id := "agy:" + jsonx.FormatNumber(si)
		when := orStr(get(e, "created_at"))
		switch get(e, "type") {
		case "USER_INPUT":
			if unresolved && onMiss != nil {
				onMiss(s.at, rawLine, e, nil)
			}
			if text := AgyUserText(nz(get(e, "content"), "")); text != "" {
				out = append(out, &Item{ID: id, Kind: "user", Time: when, Text: text})
			}
		case "PLANNER_RESPONSE":
			if unresolved && onMiss != nil {
				onMiss(s.at, rawLine, e, nil)
			}
			waiting = nil
			if thinking := trim(nz(get(e, "thinking"), "")); thinking != "" {
				out = append(out, &Item{ID: id + ":thinking", Kind: "thinking", Time: when, Text: truncate(thinking, 8000)})
			}
			if text := trim(nz(get(e, "content"), "")); text != "" {
				out = append(out, &Item{ID: id, Kind: "assistant", Time: when, Text: text})
			}
			calls, _ := get(e, "tool_calls").([]any)
			for i, c := range calls {
				if !isObj(c) {
					continue
				}
				args := getU(c, "args")
				if args == nil || args == any(undef) {
					args = jsonx.NewObject()
				}
				name, input := AgyTool(nz(get(c, "name"), ""), args)
				callID := id + ":" + strconv.Itoa(i)
				summary := agySummary(getU(c, "args"))
				if summary == "" {
					summary = ToolSummary(name, input)
				}
				item := &Item{ID: callID, Kind: "tool", Time: when, Tool: newTool(
					"id", callID, "name", name, "summary", orUndef(summary), "input", trimInput(input), "done", false)}
				waiting = append(waiting, item)
				if _, had := local[callID]; !had {
					order = append(order, callID)
				}
				local[callID] = item
				out = append(out, item)
			}
		case "GENERIC":
			if len(waiting) == 0 {
				break
			}
			item := waiting[0]
			waiting = waiting[1:]
			if item.Tool == nil {
				break
			}
			// A call from an earlier read goes out again with its result.
			if _, ok := local[item.ID]; !ok {
				out = append(out, item)
			}
			agyApplyGenericResult(item, e)
			if unresolved && onMiss != nil {
				onMiss(s.at, rawLine, e, item.clone())
			}
		case "ERROR_MESSAGE":
			if unresolved && onMiss != nil {
				onMiss(s.at, rawLine, e, nil)
			}
			if msg := orStr(get(e, "error")); msg != "" { // orStr: unsure on a truthy non-string
				out = append(out, &Item{ID: id, Kind: "notice", Time: when, Text: truncate(msg, 2000)})
			}
		case "CHECKPOINT":
			out = append(out, &Item{ID: id, Kind: "notice", Time: when, Text: "Context compacted"})
		}
	}
	if tools != nil {
		for _, k := range order {
			tools[k] = local[k]
		}
	}
	copies := make([]*Item, len(out))
	for i, it := range out {
		copies[i] = it.clone()
	}
	return copies
}

// agyCallIndex is the i of a call's `agy:<step>:<i>`.
func agyCallIndex(t *Item) int {
	id := t.Tool.ID()
	n, err := strconv.Atoi(id[strings.LastIndexByte(id, ':')+1:])
	if err != nil {
		return math.MaxInt
	}
	return n
}

// agyApplyGenericResult writes a GENERIC step's result onto its matching tool item.
func agyApplyGenericResult(item *Item, e any) {
	raw := orDefault(getU(e, "content"), orDefault(getU(e, "error"), ""))
	text, isStr := raw.(string)
	if !isStr {
		unsure()
		text = jsString(raw)
	}
	result := agyResult(text)
	isError := get(e, "status") == "ERROR"
	if item.Tool.name() == agyAsk && !isError {
		result = AgyAnswers(result, item.Tool.vals["input"])
	}
	item.Tool.set("result", orUndef(truncateResult(result, 6000)))
	if isError {
		item.Tool.set("is_error", true)
	} else {
		item.Tool.set("is_error", undef)
	}
	item.Tool.set("done", true)
}

// agyHasTruncMarker reports whether s contains agy's "<truncated N bytes>" marker.
func agyHasTruncMarker(s string) bool {
	if !strings.Contains(s, "<truncated ") {
		return false
	}
	return reAgyTruncMarker.MatchString(s)
}

// agyTruncated is whether agy cut a field of this compact step short: either
// it names `truncated_fields` or a field's text carries `<truncated N bytes>`
// (which agy can embed in the middle or end of content/thinking/tool_calls).
func agyTruncated(e any) bool {
	switch f := get(e, "truncated_fields").(type) {
	case []any:
		if len(f) > 0 {
			return true
		}
	case *jsonx.Object:
		if f != nil && len(f.Keys()) > 0 {
			return true
		}
	default:
		if jsonx.Truthy(f) {
			return true
		}
	}
	for _, k := range []string{"content", "thinking", "error"} {
		if s, ok := get(e, k).(string); ok && agyHasTruncMarker(s) {
			return true
		}
	}
	if calls, ok := get(e, "tool_calls").([]any); ok {
		for _, c := range calls {
			if args, ok := getU(c, "args").(*jsonx.Object); ok && args != nil {
				for _, k := range args.Keys() {
					if s, ok := args.Val(k).(string); ok && agyHasTruncMarker(s) {
						return true
					}
				}
			}
		}
	}
	return false
}

// agyLineTruncated is a compact line that names truncated fields or embeds
// `<truncated N bytes>`, as a cheap test before parsing it; nil for any other.
func agyLineTruncated(line []byte) any {
	line = bytes.TrimSuffix(line, []byte{'\r'})
	if !bytes.Contains(line, []byte(`"truncated_fields"`)) && !bytes.Contains(line, []byte(`<truncated `)) {
		return nil
	}
	e, ok := parseJSON(line)
	if !ok || !isObj(e) {
		return nil
	}
	if _, isNum := get(e, "step_index").(float64); !isNum || !agyTruncated(e) {
		return nil
	}
	return e
}

// AgyFullPath is agyFullPath: agy's untruncated copy of the compact
// transcript at transcript.
func AgyFullPath(transcript string) string {
	return filepath.Join(filepath.Dir(transcript), "transcript_full.jsonl")
}

// latin1 is buf.toString('latin1').
func latin1(b []byte) string {
	ascii := true
	for _, c := range b {
		if c >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return string(b) // the same string, without a rune each
	}
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}

func agyKeyStr(v any) string {
	if v == nil || v == any(undef) {
		return ""
	}
	return jsonx.ToString(v)
}

// agyStepKey is a step as both files name it: its index, type and when it
// was made (a step redone after a rewind is made again).
func agyStepKey(step float64, typ, at any) string {
	return jsonx.FormatNumber(step) + "|" + agyKeyStr(typ) + "|" + agyKeyStr(at)
}

// agyStepTypeKey is the fallback index key without created_at: step|type.
func agyStepTypeKey(step float64, typ any) string {
	return jsonx.FormatNumber(step) + "|" + agyKeyStr(typ)
}

// agyMetaHead slices head before any large body field so fast regex key
// extraction never matches keys inside message text or misses a field pushed
// past 512 bytes.
func agyMetaHead(head string) string {
	cut := len(head)
	for _, field := range []string{`"content"`, `"thinking"`, `"tool_calls"`, `"error"`} {
		if i := strings.Index(head, field); i >= 0 && i < cut {
			cut = i
		}
	}
	return head[:cut]
}

// agyLineKeys is the top-level exact key (step|type|created_at) and fallback
// key (step|type) for a transcript_full.jsonl line; "" when absent.
func agyLineKeys(line []byte) (exact, byStep string) {
	line = bytes.TrimSuffix(line, []byte{'\r'})
	head := agyMetaHead(latin1(line[:min(512, len(line))]))
	if step := reAgyHeadStep.FindStringSubmatch(head); step != nil {
		if typ := reAgyHeadType.FindStringSubmatch(head); typ != nil && typ[1] != "" {
			if m := reAgyHeadAt.FindStringSubmatch(head); m != nil {
				n, _ := strconv.ParseFloat(step[1], 64)
				return agyStepKey(n, typ[1], m[1]), agyStepTypeKey(n, typ[1])
			}
			if !bytes.Contains(line, []byte(`"created_at"`)) {
				n, _ := strconv.ParseFloat(step[1], 64)
				return agyStepKey(n, typ[1], undef), agyStepTypeKey(n, typ[1])
			}
		}
	}
	e, ok := parseJSON(line)
	if !ok {
		return "", ""
	}
	si, isNum := get(e, "step_index").(float64)
	if !isNum {
		return "", ""
	}
	typ := getU(e, "type")
	return agyStepKey(si, typ, getU(e, "created_at")), agyStepTypeKey(si, typ)
}

// agyBranches is AgyBranches: where an agy transcript turned back, the
// line at `at` starting again from `step`.
type agyBranches struct {
	scanned, size int64
	last          float64
	rewinds       []agyRewind
}

type agyRewind struct {
	at   int64
	step float64
}

// agyFullIndex is where each step's line is in a transcript_full.jsonl,
// read once and then as it grows.
type agyFullIndex struct {
	scanned int64
	ino     uint64
	lines   map[string][2]int64
	byStep  map[string][2]int64
}

// AgyPendingFull records a compact agy step emitted while transcript_full.jsonl
// did not yet have its untruncated copy, so a live stream can re-emit the whole
// item(s) with the same IDs once transcript_full.jsonl catches up.
type AgyPendingFull struct {
	Offset   int64
	Step     float64
	Type     string
	Raw      []byte
	ToolItem *Item
	At       float64
}

type agyIndexStep struct {
	size int64
	step float64
}

const agyPendingMaxAgeMs = 10 * 60 * 1000

// The module's maps: agyIndexes, agyCeilings (rewinds agy's index told of
// that the transcript doesn't show yet), agyFullIndexes, agyFullWaits and
// agyUnresolved (steps emitted truncated, waiting for transcript_full.jsonl).
const maxAgyParseCache = 64

var (
	agyParseMu        sync.Mutex
	agyIndexes        = map[string]*agyBranches{}
	agyIndexOrder     []string
	agyCeilings       = map[string]agyIndexStep{}
	agyCeilingOrder   []string
	agyFullIndexes    = map[string]*agyFullIndex{}
	agyFullOrder      []string
	agyFullWaits      = map[string]float64{}
	agyWaitOrder      []string
	agyUnresolved     = map[string][]AgyPendingFull{}
	agyUnresolvedPath []string
)

func agyCapPut[V any](m map[string]V, order *[]string, key string, val V, limit int) {
	if _, ok := m[key]; ok {
		*order = removeKey(*order, key)
	}
	m[key] = val
	*order = append(*order, key)
	for len(*order) > limit {
		old := (*order)[0]
		*order = (*order)[1:]
		delete(m, old)
	}
}

func readFullIndex(file string, f *os.File) (*agyFullIndex, error) {
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	sz := st.Size()
	ino := fileIno(st)
	agyParseMu.Lock()
	defer agyParseMu.Unlock()
	x := agyFullIndexes[file]
	if x == nil || sz < x.scanned || (x.ino > 0 && ino > 0 && x.ino != ino) {
		x = &agyFullIndex{ino: ino, lines: map[string][2]int64{}, byStep: map[string][2]int64{}}
	}
	end, err := completeLinesEnd(f, sz)
	if err != nil {
		return nil, err
	}
	pos := x.scanned
	for pos < end {
		buf, err := readAt(f, pos, min(8*mb, end-pos))
		if err != nil {
			return nil, err
		}
		if bytes.LastIndexByte(buf, '\n') < 0 {
			// One line longer than the chunk.
			if buf, err = readAt(f, pos, end-pos); err != nil {
				return nil, err
			}
		}
		p := 0
		for {
			nl := bytes.IndexByte(buf[p:], '\n')
			if nl < 0 {
				break
			}
			nl += p
			lineEnd := nl
			if lineEnd > p && buf[lineEnd-1] == '\r' {
				lineEnd--
			}
			// A later line for the same step (agy wrote it again) wins.
			if exact, byStep := agyLineKeys(buf[p:lineEnd]); exact != "" {
				span := [2]int64{pos + int64(p), pos + int64(lineEnd)}
				x.lines[exact] = span
				if byStep != "" {
					x.byStep[byStep] = span
				}
			}
			p = nl + 1
		}
		if p == 0 {
			break
		}
		pos += int64(p)
	}
	x.scanned = pos
	agyCapPut(agyFullIndexes, &agyFullOrder, file, x, maxAgyParseCache)
	return x, nil
}

// agyPrefixMatches checks whether a compact field value (possibly cut short
// with `<truncated N bytes>`) is a prefix of the candidate full value.
func agyPrefixMatches(compact, full string) (matched bool, hadPrefix bool) {
	if compact == "" {
		return true, false
	}
	prefix := compact
	if idx := strings.Index(compact, "<truncated "); idx >= 0 {
		prefix = strings.TrimRight(compact[:idx], "\r\n\uFFFD")
	}
	if prefix == "" {
		return true, false
	}
	return strings.HasPrefix(full, prefix), true
}

// agyFallbackMatches validates a (step_index, type) fallback candidate from
// transcript_full.jsonl when created_at differs or is missing, rejecting stale
// pre-rewind steps that clearly belong to an abandoned branch.
func agyFallbackMatches(compact, full any) bool {
	if agyKeyStr(getU(compact, "type")) != agyKeyStr(getU(full, "type")) {
		return false
	}
	hasTextMatch := false
	for _, field := range []string{"content", "thinking", "error"} {
		cs, ok := get(compact, field).(string)
		if !ok || cs == "" {
			continue
		}
		fs, _ := get(full, field).(string)
		okMatch, hadPrefix := agyPrefixMatches(cs, fs)
		if !okMatch {
			return false
		}
		if hadPrefix {
			hasTextMatch = true
		}
	}
	if !hasTextMatch {
		if cCalls, ok := get(compact, "tool_calls").([]any); ok && len(cCalls) > 0 {
			fCalls, ok := get(full, "tool_calls").([]any)
			if !ok || len(fCalls) == 0 {
				return false
			}
			if agyKeyStr(getU(cCalls[0], "name")) != agyKeyStr(getU(fCalls[0], "name")) {
				return false
			}
		}
	}
	ca, cOk := get(compact, "created_at").(string)
	fa, fOk := get(full, "created_at").(string)
	if cOk && fOk && ca != "" && fa != "" {
		ct, ft := AgyTime(ca), AgyTime(fa)
		if !math.IsNaN(ct) && !math.IsNaN(ft) && math.Abs(ct-ft) > 60_000 {
			// Timestamps differ by more than a minute: only trust if content/thinking
			// prefix matched, otherwise assume a stale pre-rewind step.
			return hasTextMatch
		}
	}
	return true
}

// agyFullStep is the step whole, from the transcript_full.jsonl beside
// the compact transcript; nil when it isn't there (yet).
func agyFullStep(transcript string, e any) any {
	si, isNum := get(e, "step_index").(float64)
	if !isNum {
		return nil
	}
	file := AgyFullPath(transcript)
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	x, err := readFullIndex(file, f)
	if err != nil {
		return nil
	}
	typ := getU(e, "type")
	agyParseMu.Lock()
	hit, ok := x.lines[agyStepKey(si, typ, getU(e, "created_at"))]
	fallback := false
	if !ok {
		hit, ok = x.byStep[agyStepTypeKey(si, typ)]
		fallback = ok
	}
	agyParseMu.Unlock()
	if !ok {
		return nil
	}
	b, err := readAt(f, hit[0], hit[1]-hit[0])
	if err != nil {
		return nil
	}
	w, ok := parseJSON(bytes.TrimSuffix(b, []byte{'\r'}))
	if !ok || !isObj(w) {
		return nil
	}
	if ws, isNum := get(w, "step_index").(float64); !isNum || ws != si {
		return nil
	}
	if fallback && !agyFallbackMatches(e, w) {
		return nil
	}
	return w
}

func (t *Transcript) agyNotePending(offset int64, raw []byte, e any, toolItem *Item) {
	si, isNum := get(e, "step_index").(float64)
	if !isNum || len(raw) == 0 {
		return
	}
	typ, _ := get(e, "type").(string)
	entry := AgyPendingFull{
		Offset:   offset,
		Step:     si,
		Type:     typ,
		Raw:      append([]byte(nil), raw...),
		ToolItem: toolItem,
		At:       agyNow(),
	}
	agyParseMu.Lock()
	defer agyParseMu.Unlock()
	list := agyUnresolved[t.Path]
	replaced := false
	for i := range list {
		if list[i].Offset == offset {
			list[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		if len(list) == 0 {
			agyUnresolvedPath = append(agyUnresolvedPath, t.Path)
			if len(agyUnresolvedPath) > 64 {
				delete(agyUnresolved, agyUnresolvedPath[0])
				agyUnresolvedPath = agyUnresolvedPath[1:]
			}
		}
		list = append(list, entry)
		if len(list) > 32 {
			list = list[len(list)-32:]
		}
	}
	agyUnresolved[t.Path] = list
}

func agyForgetPending(path string, offset int64) {
	agyParseMu.Lock()
	defer agyParseMu.Unlock()
	list := agyUnresolved[path]
	for i := range list {
		if list[i].Offset == offset {
			list = append(list[:i:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(agyUnresolved, path)
		agyUnresolvedPath = removeKey(agyUnresolvedPath, path)
	} else {
		agyUnresolved[path] = list
	}
}

// AgyPendingIn returns recorded truncated steps for this transcript whose file
// offset lies in [fromOffset, toOffset).
func (t *Transcript) AgyPendingIn(fromOffset, toOffset int64) []AgyPendingFull {
	if t.format() != Agy {
		return nil
	}
	now := agyNow()
	agyParseMu.Lock()
	defer agyParseMu.Unlock()
	list := agyUnresolved[t.Path]
	if len(list) == 0 {
		return nil
	}
	var out []AgyPendingFull
	for _, p := range list {
		if now-p.At > agyPendingMaxAgeMs {
			continue
		}
		if p.Offset >= fromOffset && p.Offset < toOffset {
			cp := p
			if cp.ToolItem != nil {
				cp.ToolItem = cp.ToolItem.clone()
			}
			out = append(out, cp)
		}
	}
	return out
}

// AgyUpgradePending checks pending truncated steps against transcript_full.jsonl
// and returns upgraded items (preserving existing item IDs and completed tool
// state) together with the steps still waiting.
func (t *Transcript) AgyUpgradePending(pending []AgyPendingFull, tools map[string]*Item) (upgraded []*Item, remaining []AgyPendingFull) {
	if t.format() != Agy || len(pending) == 0 {
		return nil, nil
	}
	now := agyNow()
	_, statErr := os.Stat(AgyFullPath(t.Path))
	if statErr != nil {
		for _, p := range pending {
			if now-p.At <= agyPendingMaxAgeMs {
				remaining = append(remaining, p)
			} else {
				agyForgetPending(t.Path, p.Offset)
			}
		}
		return nil, remaining
	}
	b, scanErr := t.agyScan()
	if scanErr != nil {
		return nil, pending
	}
	agyParseMu.Lock()
	ceiling, hasCeiling := agyCeilings[t.Path]
	agyParseMu.Unlock()
	top := math.Inf(1)
	if hasCeiling && ceiling.size == b.size {
		top = ceiling.step
	}
	isCut := func(at int64, step float64) bool {
		if step >= top {
			return true
		}
		for _, r := range b.rewinds {
			if r.at > at && r.step <= step {
				return true
			}
		}
		return false
	}
	for _, p := range pending {
		if now-p.At > agyPendingMaxAgeMs {
			agyForgetPending(t.Path, p.Offset)
			continue
		}
		if p.Offset >= b.size || isCut(p.Offset, p.Step) {
			agyForgetPending(t.Path, p.Offset)
			continue
		}
		e, ok := parseJSON(p.Raw)
		if !ok || !isObj(e) {
			agyForgetPending(t.Path, p.Offset)
			continue
		}
		full := agyFullStep(t.Path, e)
		if full == nil {
			remaining = append(remaining, p)
			continue
		}
		agyForgetPending(t.Path, p.Offset)
		if p.Type == "GENERIC" {
			if p.ToolItem != nil && p.ToolItem.Tool != nil {
				var item *Item
				if tools != nil && tools[p.ToolItem.Tool.ID()] != nil {
					item = tools[p.ToolItem.Tool.ID()]
				} else {
					item = p.ToolItem.clone()
				}
				agyApplyGenericResult(item, full)
				upgraded = append(upgraded, item.clone())
			}
			continue
		}
		line := []byte(jsonx.MarshalString(full) + "\n")
		items := parseAgy(line, nil, nil, nil, nil)
		for _, it := range items {
			if it.Tool != nil && tools != nil {
				if prev := tools[it.Tool.ID()]; prev != nil && prev.Tool != nil && prev.Tool.Done() {
					if r, ok := prev.Tool.vals["result"]; ok {
						it.Tool.set("result", r)
					}
					if imgs, ok := prev.Tool.vals["result_images"]; ok {
						it.Tool.set("result_images", imgs)
					}
					if isErr, ok := prev.Tool.vals["is_error"]; ok {
						it.Tool.set("is_error", isErr)
					}
					it.Tool.set("done", true)
				}
				tools[it.Tool.ID()] = it.clone()
			}
			upgraded = append(upgraded, it)
		}
	}
	return upgraded, remaining
}

// agyFirstStep is the step of an agy transcript's first line; -1 when the
// file is empty (or can't be opened), -2 when the line names none.
func agyFirstStep(file string) (float64, error) {
	f, err := os.Open(file)
	if err != nil {
		return -1, nil
	}
	defer f.Close()
	sz, err := size(f)
	if err != nil {
		return 0, err
	}
	head, err := readAt(f, 0, min(4096, sz))
	if err != nil {
		return 0, err
	}
	if len(head) == 0 {
		return -1, nil
	}
	if nl := bytes.IndexByte(head, '\n'); nl >= 0 {
		head = head[:nl]
	}
	head = bytes.TrimSuffix(head, []byte{'\r'})
	if step := agyStepOf(head); step >= 0 {
		return step, nil
	}
	return -2, nil
}

// agyStepOf is a step line's step_index (agy writes it first), or -1.
func agyStepOf(line []byte) float64 {
	line = bytes.TrimSuffix(line, []byte{'\r'})
	if m := reAgyFirstStep.FindStringSubmatch(latin1(line[:min(64, len(line))])); m != nil {
		n, _ := strconv.ParseFloat(m[1], 64)
		return n
	}
	if !bytes.Contains(line, []byte(`"step_index"`)) {
		return -1
	}
	e, ok := parseJSON(line)
	if !ok {
		return -1
	}
	if n, isNum := get(e, "step_index").(float64); isNum {
		return n
	}
	return -1
}

func agyScanLines(b *agyBranches, buf []byte, base int64) {
	for pos := 0; pos < len(buf); {
		nl := bytes.IndexByte(buf[pos:], '\n')
		if nl < 0 {
			nl = len(buf)
		} else {
			nl += pos
		}
		if step := agyStepOf(bytes.TrimSuffix(buf[pos:nl], []byte{'\r'})); step >= 0 {
			if b.last >= 0 && step <= b.last {
				b.rewinds = append(b.rewinds, agyRewind{base + int64(pos), step})
			}
			b.last = step
		}
		pos = nl + 1
	}
}

// AgyUserText is agyUserText: what the user typed, out of the
// `<USER_REQUEST>` agy wraps it in, without the metadata it adds after.
func AgyUserText(raw string) string {
	if m := reAgyRequest.FindStringSubmatch(raw); m != nil {
		return trim(stripPlainMark(m[1]))
	}
	t := reAgyRequestTop.ReplaceAllLiteralString(raw, "")
	t = reAgyMeta.ReplaceAllLiteralString(t, "")
	t = strings.ReplaceAll(t, "</USER_REQUEST>", "")
	return trim(stripPlainMark(t))
}

// agyResult is a tool result without the "Created At: … / Completed At: …"
// lines agy puts first.
func agyResult(raw string) string {
	if loc := reAgyResultHead.FindStringIndex(raw); loc != nil {
		raw = raw[loc[1]:]
	}
	return trim(raw)
}

// agyArg: agy writes each argument as JSON text (`"\"ls\""`, `"false"`,
// `"100"`); one cut short is a string still, without its quotes.
func agyArg(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	if p, ok := parseJSONString(s); ok {
		return p
	}
	if strings.HasPrefix(s, `"`) {
		return strings.TrimSuffix(s[1:], `"`)
	}
	return s
}

// agySummary is the one line agy says the call is for (`toolAction`), the
// name the chat shows.
func agySummary(args any) string {
	if !jsonx.Truthy(args) {
		return ""
	}
	if a, ok := agyArg(getU(args, "toolAction")).(string); ok {
		return truncate(trim(a), 160)
	}
	return ""
}

// coalesce is `a ?? b ?? …`: the first that is neither undefined nor
// null, else the last as it is.
func coalesce(vals ...any) any {
	for _, v := range vals[:len(vals)-1] {
		if v != nil && v != any(undef) {
			return v
		}
	}
	return vals[len(vals)-1]
}

// AgyTool is agyTool: an agy tool call as the Claude Code tool it matches,
// so the phone draws it the same way.
func AgyTool(name string, rawArgs any) (string, *jsonx.Object) {
	a := jsonx.NewObject()
	var summary any = undef
	switch r := rawArgs.(type) {
	case *jsonx.Object:
		if r != nil {
			for _, k := range r.Keys() {
				if k != "toolAction" && k != "toolSummary" {
					if k == "__proto__" {
						unsure()
					}
					a.Set(k, agyArg(r.Val(k)))
				}
			}
			summary = agyArg(getU(r, "toolSummary"))
		}
	case []any:
		unsure() // Object.entries of an array
	}
	av := func(k string) any { return getU(a, k) }
	switch name {
	case "run_command":
		return "Bash", obj("command", coalesce(av("CommandLine"), av("command")), "description", summary, "cwd", av("Cwd"))
	case "view_file", "read_file":
		var limit any = undef
		start, ok1 := av("StartLine").(float64)
		end, ok2 := av("EndLine").(float64)
		if ok1 && ok2 {
			limit = end - start + 1
		}
		return "Read", obj("file_path", coalesce(av("Path"), av("AbsolutePath"), av("TargetFile"), av("path")), "offset", av("StartLine"), "limit", limit)
	case "write_to_file", "write_file":
		return "Write", obj("file_path", coalesce(av("Path"), av("TargetFile")), "content", coalesce(av("Content"), av("CodeContent")))
	case "replace_file_content", "edit_file":
		// agy 2: one change as Path/Target/Replacement, several as Edits.
		file := coalesce(av("Path"), av("TargetFile"))
		if list, ok := av("Edits").([]any); ok {
			edits := make([]any, len(list))
			for i, c := range list {
				edits[i] = obj("old_string", coalesce(getU(c, "Target"), ""), "new_string", coalesce(getU(c, "Replacement"), ""))
			}
			return "MultiEdit", obj("file_path", file, "edits", edits)
		}
		return "Edit", obj("file_path", file, "old_string", coalesce(av("Target"), av("TargetContent"), ""), "new_string", coalesce(av("Replacement"), av("ReplacementContent"), ""))
	case "multi_replace_file_content":
		chunks, _ := av("ReplacementChunks").([]any)
		edits := make([]any, len(chunks))
		for i, c := range chunks {
			edits[i] = obj("old_string", coalesce(getU(c, "TargetContent"), ""), "new_string", coalesce(getU(c, "ReplacementContent"), ""))
		}
		return "MultiEdit", obj("file_path", av("TargetFile"), "edits", edits)
	case "manage_task":
		// A background task stopped or looked at, as Claude Code's own.
		switch av("Action") {
		case "kill", "kill_all":
			return "TaskStop", obj("task_id", av("TaskId"))
		case "status":
			return "TaskOutput", obj("task_id", av("TaskId"))
		}
		return "manage_task", obj("action", av("Action"), "task_id", av("TaskId"))
	case "send_message":
		return "SendMessage", obj("to", av("Recipient"), "message", av("Message"))
	case "call_mcp_tool":
		args, ok := av("Arguments").(*jsonx.Object)
		if !ok || args == nil {
			args = jsonx.NewObject()
		}
		server, _ := av("ServerName").(string)
		tool, _ := av("ToolName").(string)
		if server != "" && tool != "" {
			return "mcp__" + server + "__" + tool, args
		}
		return name, a
	case "search_web":
		return "WebSearch", obj("query", coalesce(av("query"), av("Query")))
	case "read_url_content":
		return "WebFetch", obj("url", coalesce(av("Url"), av("url")))
	case "grep_search":
		return "Grep", obj("pattern", coalesce(av("Query"), av("query")), "path", coalesce(av("SearchPath"), av("SearchDirectory")))
	case "find_by_name":
		return "Glob", obj("pattern", av("Pattern"), "path", av("SearchDirectory"))
	case "ask_question":
		// A question for the person, as the clients know pi's: the chat
		// draws it as one, and a pane with it unanswered waits on them.
		list, _ := av("questions").([]any)
		questions := []any{}
		for _, q := range list {
			text, ok := get(q, "question").(string)
			if !isObj(q) || !ok {
				continue
			}
			opts, _ := get(q, "options").([]any)
			options := make([]any, len(opts))
			for i, o := range opts {
				label, isStr := o.(string)
				if !isStr {
					label = jsonx.ToString(coalesce(getU(o, "label"), ""))
				}
				options[i] = obj("label", label)
			}
			questions = append(questions, obj("question", text, "options", options, "multiSelect", get(q, "is_multi_select") == true))
		}
		return agyAsk, obj("questions", questions)
	}
	// An MCP tool agy calls directly: `mcp_<server>_<tool>`.
	if m := reAgyMCP.FindStringSubmatch(name); m != nil && !strings.HasPrefix(name, "mcp__") {
		return "mcp__" + m[1] + "__" + m[2], a
	}
	if name == "" {
		name = "tool"
	}
	return name, a
}

var reAgyMCP = lazyre.New(`(?s)^mcp_([^_]+)_(.+)$`)

// AgyAnswers is agyAnswers: agy's answers ("A1: …", "A2: User Skipped")
// in the words Claude Code answers with, which the clients read the
// choices out of. A question skipped has no answer; none answered reads as
// Claude's own.
func AgyAnswers(result string, input any) string {
	questions, _ := get(input, "questions").([]any)
	var pairs []string
	seen := false
	for _, line := range reAgyLineEnd.Split(result, -1) {
		m := reAgyAnswer.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		seen = true
		var q any
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 1 && n <= len(questions) {
			q = get(questions[n-1], "question")
		}
		answer := trim(m[2])
		text, ok := q.(string)
		if !ok || answer == "" || answer == "User Skipped" {
			continue
		}
		pairs = append(pairs, `"`+text+`"="`+answer+`"`)
	}
	if !seen {
		return result
	}
	if len(pairs) == 0 {
		return "The user did not answer the questions."
	}
	return "Your questions have been answered: " + strings.Join(pairs, ", ") + ". You can now continue with these answers in mind."
}

// ---- the Transcript's agy methods ---------------------------------------

// agyScan is the agy file's step indexes, read once and then as it grows;
// a copy, so a later scan doesn't change it under the caller.
func (t *Transcript) agyScan() (agyBranches, error) {
	f, err := os.Open(t.Path)
	if err != nil {
		return agyBranches{}, err
	}
	defer f.Close()
	sz, err := size(f)
	if err != nil {
		return agyBranches{}, err
	}
	agyParseMu.Lock()
	defer agyParseMu.Unlock()
	b := agyIndexes[t.Path]
	if b == nil || sz < b.scanned {
		b = &agyBranches{last: -1}
	}
	end, err := completeLinesEnd(f, sz)
	if err != nil {
		return agyBranches{}, err
	}
	pos := b.scanned
	for pos < end {
		buf, err := readAt(f, pos, min(8*mb, end-pos))
		if err != nil {
			return agyBranches{}, err
		}
		lineEnd := bytes.LastIndexByte(buf, '\n')
		if lineEnd < 0 {
			// One line longer than the chunk: read it whole.
			whole, err := readAt(f, pos, end-pos)
			if err != nil {
				return agyBranches{}, err
			}
			if lineEnd = bytes.IndexByte(whole, '\n'); lineEnd < 0 {
				break
			}
			buf = whole
		}
		agyScanLines(b, buf[:lineEnd+1], pos)
		pos += int64(lineEnd) + 1
	}
	b.scanned = pos
	b.size = sz
	agyCapPut(agyIndexes, &agyIndexOrder, t.Path, b, maxAgyParseCache)
	c := *b
	c.rewinds = append([]agyRewind(nil), b.rewinds...)
	return c, nil
}

// AgyBranch is agyBranch: which branch of an agy conversation the file is
// on, "" until it was rewound, then a tag that changes with each rewind,
// so a client holding the abandoned branch starts over.
func (t *Transcript) AgyBranch() (branch string, err error) {
	defer guard(&err)
	if t.format() != Agy {
		return "", nil
	}
	b, err := t.agyScan()
	if err != nil {
		return "", err
	}
	agyParseMu.Lock()
	ceiling, has := agyCeilings[t.Path]
	agyParseMu.Unlock()
	var parts []string
	if n := len(b.rewinds); n > 0 {
		parts = append(parts, "r"+strconv.FormatInt(b.rewinds[n-1].at, 10))
	}
	if has && ceiling.size == b.size {
		parts = append(parts, "c"+jsonx.FormatNumber(ceiling.step))
	}
	return strings.Join(parts, "."), nil
}

// AgyHasCeiling is agyHasCeiling: whether an index-only rewind ceiling is
// currently active for this file.
func (t *Transcript) AgyHasCeiling() (active bool, err error) {
	defer guard(&err)
	if t.format() != Agy {
		return false, nil
	}
	b, err := t.agyScan()
	if err != nil {
		return false, err
	}
	agyParseMu.Lock()
	ceiling, has := agyCeilings[t.Path]
	agyParseMu.Unlock()
	return has && ceiling.size == b.size, nil
}

// AgyRewindAfter is agyRewindAfter: whether the agy transcript turned back
// (a rewind) in a line at or after offset.
func (t *Transcript) AgyRewindAfter(offset int64) (after bool, err error) {
	defer guard(&err)
	b, err := t.agyScan()
	if err != nil {
		return false, err
	}
	for _, r := range b.rewinds {
		if r.at >= offset {
			return true, nil
		}
	}
	return false, nil
}

// AgyIndexed is agyIndexed: takes what agy's conversation index says about
// this conversation. agy's /rewind writes only the index; the transcript
// keeps the abandoned steps until the next one is appended. A count below
// the transcript's last step is a rewind when it fell from prev (seen
// while following; nil for none), or the row changed after the transcript
// did. True when this moved the branch.
func (t *Transcript) AgyIndexed(index *AgyIndex, prev *float64) (moved bool, err error) {
	defer guard(&err)
	if t.format() != Agy || index == nil {
		return false, nil
	}
	b, err := t.agyScan()
	if err != nil {
		return false, err
	}
	fi, err := os.Stat(t.Path)
	if err != nil {
		return false, nil
	}
	mtime := float64(fi.ModTime().UnixNano()) / 1e6
	agyParseMu.Lock()
	defer agyParseMu.Unlock()
	if had, ok := agyCeilings[t.Path]; ok && had.size != b.size {
		delete(agyCeilings, t.Path)
		agyCeilingOrder = removeKey(agyCeilingOrder, t.Path)
	}
	// A count of 0 is also what agy leaves on a conversation it never indexed.
	if b.last < 0 || index.Count < 1 || index.Count > b.last {
		return false, nil
	}
	fell := prev != nil && index.Count < *prev
	if !fell && !(index.At > mtime+500) {
		return false, nil
	}
	if now, ok := agyCeilings[t.Path]; ok && now.step == index.Count {
		return false, nil
	}
	agyCapPut(agyCeilings, &agyCeilingOrder, t.Path, agyIndexStep{size: b.size, step: index.Count}, maxAgyParseCache)
	return true, nil
}

// agyCut is whether a line of this agy file (at rel in a buffer read from
// base) was left behind by a later rewind: a line after it that starts
// again at or before its step, or an index rewind. Nil when there is none.
func (t *Transcript) agyCut(base int64) func(rel int, step float64) bool {
	b, err := t.agyScan()
	if err != nil {
		unsure() // the file went away under the read: Node's throws
		return nil
	}
	agyParseMu.Lock()
	ceiling, has := agyCeilings[t.Path]
	agyParseMu.Unlock()
	top := math.Inf(1)
	if has && ceiling.size == b.size {
		top = ceiling.step
	}
	if len(b.rewinds) == 0 && math.IsInf(top, 1) {
		return nil
	}
	return func(rel int, step float64) bool {
		if step >= top {
			return true
		}
		at := base + int64(rel)
		for _, r := range b.rewinds {
			if r.at > at && r.step <= step {
				return true
			}
		}
		return false
	}
}

// agyWaitFull is how much of buf (new lines from offset) to read now: up
// to a step cut short whose whole copy agy hasn't written to
// transcript_full.jsonl yet, for a few seconds, so the stream doesn't send
// the cut reply for good.
func (t *Transcript) agyWaitFull(buf []byte, offset int64) int {
	if _, err := os.Stat(AgyFullPath(t.Path)); err != nil {
		return len(buf)
	}
	for pos := 0; pos < len(buf); {
		nl := bytes.IndexByte(buf[pos:], '\n')
		if nl < 0 {
			nl = len(buf)
		} else {
			nl += pos
		}
		if e := agyLineTruncated(buf[pos:nl]); e != nil && agyFullStep(t.Path, e) == nil {
			key := t.Path + "\x00" + strconv.FormatInt(offset+int64(pos), 10)
			now := agyNow()
			agyParseMu.Lock()
			since, had := agyFullWaits[key]
			if !had {
				since = now
			}
			if now-since >= agyFullWaitMs {
				delete(agyFullWaits, key)
				agyWaitOrder = removeKey(agyWaitOrder, key)
				agyParseMu.Unlock()
			} else {
				agyFullWaits[key] = since
				if !had {
					agyWaitOrder = append(agyWaitOrder, key)
				}
				if len(agyFullWaits) > 64 {
					delete(agyFullWaits, agyWaitOrder[0])
					agyWaitOrder = agyWaitOrder[1:]
				}
				agyParseMu.Unlock()
				return pos
			}
		}
		pos = nl + 1
	}
	return len(buf)
}

func removeKey(l []string, k string) []string {
	for i, v := range l {
		if v == k {
			return append(l[:i:i], l[i+1:]...)
		}
	}
	return l
}

// Head is what the chat shows before the file's first line: for agy, the
// steps its history db holds from before it; nothing for the others.
func (t *Transcript) Head() (items []*Item, err error) {
	defer guard(&err)
	if t.format() != Agy {
		return nil, nil
	}
	return t.agyHead()
}

// agyHead is the steps of the agy conversation from before the file's
// first line, from agy's own database: a conversation begun in the
// Antigravity app and resumed in a pane has a transcript only from the
// resume on. Empty when the file starts at the first step.
func (t *Transcript) agyHead() ([]*Item, error) {
	first, err := agyFirstStep(t.Path)
	if err != nil {
		return nil, err
	}
	if first == 0 || first == -2 {
		return nil, nil
	}
	before := first
	if first < 0 {
		before = math.Inf(1)
	}
	lines := AgyHistoryLines(AgyDbOf(t.Path), before)
	if len(lines) == 0 {
		return nil, nil
	}
	return parseAgy(lines, nil, nil, nil, nil), nil
}

// agyTrim is the last lines of buf (read from start) that hold at least
// want items, as a page; nil when only the whole of it does. The chunk is
// sized for Claude Code's lines, several KB an item, and agy's run under
// 1 KB.
func (t *Transcript) agyTrim(src *span, start, end int64, want, have int) (*Page, error) {
	var starts []int
	for pos := range src.lines() {
		starts = append(starts, pos)
	}
	if src.err != nil {
		return nil, src.err
	}
	// Lines for a little more than want items at the chunk's rate, then
	// twice as many until they hold enough.
	n := int(math.Ceil(float64(want)*float64(len(starts))/float64(have)*1.25)) + 1
	for ; n < len(starts); n *= 2 {
		at := starts[len(starts)-n]
		sub := &span{f: src.f, off: src.off + int64(at), n: src.n - int64(at)}
		if src.f == nil {
			sub = memSpan(src.buf[at:])
		}
		items := t.parseSpan(sub, nil, start+int64(at))
		if sub.err != nil {
			return nil, sub.err
		}
		if len(items) >= want {
			return &Page{Items: items, Start: start + int64(at), End: end}, nil
		}
	}
	return nil, nil
}
