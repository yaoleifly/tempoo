package turns

import (
	"encoding/json"
	"math"
	"sort"
	"strings"
	"unicode/utf16"
	"unsafe"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
)

// tracker is StreamingDeltaTracker (electron/server.ts) for one assistant
// bubble: it diffs consecutive snapshots into message_delta deltas. Lengths
// are byte lengths (Node counts UTF-16 units); both sides only ever compare
// a length with one they computed themselves, and the stream only appends
// whole strings, so the slices stay on character boundaries.
type tracker struct {
	epoch   string
	seq     int
	parts   []partSnap
	nextOut int
	// inputIDs is deltas' inputIdentity of each part, for its update
	// (idUnread: not read).
	inputIDs []uint64
}

// idUnread is an inputIDs slot deltas did not fill: even, and not 0, so
// never an inputIdentity.
const idUnread = 2

type partSnap struct {
	typ       string
	text      string // the text textLen was counted over
	textLen   int
	state     string
	inputLens map[string]int
	// inputStrs are the strings inputLens counted (string keys only), so a
	// grown input is counted over its new tail.
	inputStrs map[string]string
	// inputID is the input's valueIdentity (0 = none read): while it
	// stands, no key of the input changed, and the walk that serializes
	// and hashes each non-string value is skipped. input keeps the
	// identity's strings alive, as output does for outputID.
	inputID  uint64
	input    any
	outputID uint64
	// output keeps the snapshot's output alive while its outputID stands:
	// the ID holds string addresses, which must not be reused meanwhile.
	output             any
	toolCallID         string
	parentToolCallID   string
	asyncAgentLaunched bool
}

const maxNonStringInputBroadcast = 64 * 1024

// outputID mirrors getOutputId: 0 for no output, and the same ID while the
// output is the same value. Node's readUIMessageStream is de-cloned
// (scripts/patch-ai-clone.mjs): it yields the live message, so an output
// that has not changed is the same object chunk after chunk and getOutputId
// sees it once. Go's ReadUIMessageStream deep-copies every snapshot, so the
// identity is taken from the copy itself: its shape, its scalars, and the
// backing arrays of its strings and raw JSON, which every copy shares
// (cloneJS copies containers, never string data). Walking it is cheap — a
// multi-MB base64 image is one string, hashed by address and length.
//
// A fresh ID per snapshot made every streamed chunk re-send every tool
// output of the bubble (tool_output_set): a turn holding an image read back
// or a long Bash result broadcast it tens of times a second, through Node
// and back to every client — ~60 MB/s each way, a frozen UI (Discord:
// tangcuyu, xuetom).
func (t *tracker) outputID(v any) uint64 {
	if v == nil || ai.IsJSNull(v) {
		return 0
	}
	h, ok := valueIdentity(v, fnvOffset)
	if !ok {
		// A value whose identity cannot be read: changed every time, as before.
		t.nextOut++
		return mixID(fnvOffset^0x9e3779b97f4a7c15, uint64(t.nextOut))
	}
	if h == 0 {
		h = 1
	}
	return h
}

const (
	fnvOffset = 14695981039346656037
	fnvPrime  = 1099511628211
)

func mixID(h, x uint64) uint64 {
	for i := 0; i < 8; i++ {
		h ^= x & 0xff
		h *= fnvPrime
		x >>= 8
	}
	return h
}

func mixString(h uint64, s string) uint64 {
	h = mixID(h, uint64(len(s)))
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= fnvPrime
	}
	return h
}

// valueIdentity folds v into h: containers by their contents, keys by
// value, strings and raw JSON by address and length (a new string of equal
// content reads as changed — an extra delta, never a missed one). false: a
// type it does not know.
func valueIdentity(v any, h uint64) (uint64, bool) {
	switch x := v.(type) {
	case nil:
		return mixID(h, 1), true
	case string:
		h = mixID(h, 2)
		h = mixID(h, uint64(len(x)))
		return mixID(h, uint64(uintptr(unsafe.Pointer(unsafe.StringData(x))))), true
	case json.RawMessage:
		return bytesIdentity(mixID(h, 3), x), true
	case []byte:
		return bytesIdentity(mixID(h, 4), x), true
	case bool:
		if x {
			return mixID(h, 5), true
		}
		return mixID(h, 6), true
	case float64:
		return mixID(mixID(h, 7), math.Float64bits(x)), true
	case int:
		return mixID(mixID(h, 8), uint64(x)), true
	case int64:
		return mixID(mixID(h, 8), uint64(x)), true
	case json.Number:
		return mixString(mixID(h, 9), string(x)), true
	case *jsjson.Object:
		if x == nil {
			return mixID(h, 10), true
		}
		h = mixID(h, 11)
		for _, k := range x.Keys() {
			h = mixString(h, k)
			e, _ := x.Get(k)
			var ok bool
			if h, ok = valueIdentity(e, h); !ok {
				return 0, false
			}
		}
		return mixID(h, uint64(x.Len())), true
	case []any:
		h = mixID(mixID(h, 12), uint64(len(x)))
		for _, e := range x {
			var ok bool
			if h, ok = valueIdentity(e, h); !ok {
				return 0, false
			}
		}
		return h, true
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		h = mixID(mixID(h, 13), uint64(len(x)))
		for _, k := range keys {
			h = mixString(h, k)
			var ok bool
			if h, ok = valueIdentity(x[k], h); !ok {
				return 0, false
			}
		}
		return h, true
	}
	if jsjson.IsUndefined(v) {
		return mixID(h, 14), true
	}
	if ai.IsJSNull(v) {
		return mixID(h, 15), true
	}
	return 0, false
}

func bytesIdentity(h uint64, b []byte) uint64 {
	h = mixID(h, uint64(len(b)))
	if len(b) == 0 {
		return h
	}
	return mixID(h, uint64(uintptr(unsafe.Pointer(unsafe.SliceData(b)))))
}

func djb2(s []byte) int {
	var h int32 = 5381
	// Over UTF-16 code units, as charCodeAt walks it.
	for _, c := range utf16.Encode([]rune(string(s))) {
		h = int32(uint32(h)*33) ^ int32(c)
	}
	return int(uint32(h))
}

func serializeInput(v any) ([]byte, bool) {
	b, err := jsjson.Marshal(v)
	if err != nil {
		return nil, false
	}
	return b, true
}

// inputFingerprint is a key's slot: string length, or a hash of the value.
func inputFingerprint(v any) int {
	if s, ok := v.(string); ok {
		return utf16Len(s)
	}
	if v == nil || jsjson.IsUndefined(v) {
		return 0
	}
	b, ok := serializeInput(v)
	if !ok {
		return 0
	}
	return djb2(b)
}

func inputObject(v any) *jsjson.Object {
	o, ok := v.(*jsjson.Object)
	if !ok {
		return nil
	}
	return o
}

// captureInputLens is each input key's inputFingerprint, and the strings
// counted; a string that grew from prevStrs' is counted over its tail.
func captureInputLens(input any, prevLens map[string]int, prevStrs map[string]string) (map[string]int, map[string]string) {
	lens := map[string]int{}
	var strs map[string]string
	if o := inputObject(input); o != nil {
		for _, k := range o.Keys() {
			v, _ := o.Get(k)
			str, ok := v.(string)
			if !ok {
				lens[k] = inputFingerprint(v)
				continue
			}
			if strs == nil {
				strs = map[string]string{}
			}
			strs[k] = str
			lens[k], _ = grownInput(prevLens, prevStrs, k, str)
		}
	}
	return lens, strs
}

// grownInput is utf16Len(s) and s.slice(lens[k]) for input key k, walking
// only what s added to the string counted last time.
func grownInput(lens map[string]int, strs map[string]string, k, s string) (int, string) {
	if prev, ok := strs[k]; ok {
		return grownUTF16(prev, lens[k], s)
	}
	return utf16Len(s), utf16From(s, lens[k])
}

// inputIdentity is valueIdentity of a tool input object (0: none, or one
// it cannot read).
func inputIdentity(input any) uint64 {
	if inputObject(input) == nil {
		return 0
	}
	h, ok := valueIdentity(input, fnvOffset)
	if !ok {
		return 0
	}
	return h | 1
}

func partACPFlags(p *ai.UIMessagePart) (parentToolCallID string, asyncAgentLaunched bool) {
	if p == nil || p.Extra == nil {
		return "", false
	}
	parentToolCallID = p.Extra.GetString("parentToolCallId")
	asyncAgentLaunched, _ = mustGet(p.Extra, "asyncAgentLaunched").(bool)
	return parentToolCallID, asyncAgentLaunched
}

func (t *tracker) snap(p *ai.UIMessagePart) partSnap {
	parent, asyncLaunched := partACPFlags(p)
	lens, strs := captureInputLens(p.Input, nil, nil)
	return partSnap{typ: p.Type, text: p.Text, textLen: utf16Len(p.Text), state: p.State, inputLens: lens, inputStrs: strs,
		inputID: inputIdentity(p.Input), input: p.Input,
		outputID: t.outputID(p.Output), output: p.Output, toolCallID: p.ToolCallID,
		parentToolCallID: parent, asyncAgentLaunched: asyncLaunched}
}

// init sets the baseline (the stored row's parts after the first insert):
// initMessage + a discarded computeDeltas from no parts, so seq already
// counts one part_add per stored part, as in Node.
func (t *tracker) init(parts []ai.UIMessagePart) {
	t.seq = 0
	t.parts = nil
	_ = t.deltas("", "", parts)
}

// terminalNonStringInput is the non-string half of a tool's input for the
// completion delta (nil = none).
func terminalNonStringInput(input any) *jsjson.Object {
	o := inputObject(input)
	if o == nil {
		return nil
	}
	out := jsjson.NewObject()
	for _, k := range o.Keys() {
		v, _ := o.Get(k)
		if _, isStr := v.(string); isStr || jsjson.IsUndefined(v) {
			continue
		}
		b, ok := serializeInput(v)
		if !ok || utf16Len(string(b)) > maxNonStringInputBroadcast {
			continue
		}
		out.Set(k, v)
	}
	if out.Len() == 0 {
		return nil
	}
	return out
}

func partJSON(p ai.UIMessagePart) json.RawMessage {
	b, err := jsjson.Marshal(p)
	if err != nil {
		return json.RawMessage("null")
	}
	return b
}

// setUIValue sets a UI-layer value (nil = undefined, key omitted).
func setUIValue(o *jsjson.Object, k string, v any) {
	if v == nil {
		return
	}
	if ai.IsJSNull(v) {
		o.Set(k, nil)
		return
	}
	o.Set(k, v)
}

// deltas is computeDeltas: the deltas from the last snapshot to parts, each
// already serialized (parts are mutated by the annotations that follow).
func (t *tracker) deltas(messageID, threadID string, parts []ai.UIMessagePart) []json.RawMessage {
	var out []json.RawMessage
	emit := func(o *jsjson.Object) {
		b, err := jsjson.Marshal(o)
		if err == nil {
			out = append(out, b)
		}
	}
	base := func(typ string) *jsjson.Object {
		t.seq++
		o := jsjson.Obj("type", typ, "messageId", messageID, "threadId", threadID, "seq", t.seq)
		if t.epoch != "" {
			o.Set("streamEpoch", t.epoch)
		}
		return o
	}
	prev := t.parts
	t.inputIDs = t.inputIDs[:0]
	for range parts {
		t.inputIDs = append(t.inputIDs, idUnread)
	}
	for i := len(prev); i < len(parts); i++ {
		o := base("part_add")
		o.Set("partIndex", i)
		o.Set("part", partJSON(parts[i]))
		emit(o)
	}
	minLen := min(len(prev), len(parts))
	hasToolMismatch := false
	for i := 0; i < minLen; i++ {
		p := prev[i]
		c := &parts[i]
		if (c.Type == "text" || c.Type == "reasoning") && p.typ == c.Type {
			if n, tail := p.grownText(c.Text); n > p.textLen {
				o := base("text_append")
				o.Set("partIndex", i)
				o.Set("partType", c.Type)
				o.Set("text", tail)
				emit(o)
			}
			if p.state == "streaming" && c.State != "streaming" {
				o := base("text_done")
				o.Set("partIndex", i)
				o.Set("partType", c.Type)
				emit(o)
			}
			continue
		}
		if (strings.HasPrefix(c.Type, "tool-") || c.Type == "dynamic-tool") && p.typ == c.Type {
			changedNonString := false
			// The same input as last time: nothing in it grew or changed.
			in := inputObject(c.Input)
			if in != nil {
				t.inputIDs[i] = inputIdentity(c.Input)
			}
			if in != nil && (p.inputID == 0 || p.inputID != t.inputIDs[i]) {
				for _, k := range in.Keys() {
					v, _ := in.Get(k)
					if s, ok := v.(string); ok {
						if n, tail := grownInput(p.inputLens, p.inputStrs, k, s); n > p.inputLens[k] {
							o := base("tool_input_append")
							o.Set("partIndex", i)
							o.Set("inputKey", k)
							o.Set("text", tail)
							emit(o)
						}
						continue
					}
					if jsjson.IsUndefined(v) {
						continue
					}
					b, ok := serializeInput(v)
					if !ok || utf16Len(string(b)) > maxNonStringInputBroadcast {
						continue
					}
					if p.inputLens[k] != djb2(b) {
						changedNonString = true
					}
				}
			}
			if changedNonString {
				o := base("part_update")
				o.Set("partIndex", i)
				o.Set("toolCallId", c.ToolCallID)
				input := jsjson.NewObject()
				if in := inputObject(c.Input); in != nil {
					input = in.Clone()
				}
				o.Set("updates", jsjson.Obj("input", input))
				emit(o)
			}
			parentID, asyncLaunched := partACPFlags(c)
			if outID := t.outputID(c.Output); p.state != c.State || p.outputID != outID {
				o := base("tool_output_set")
				o.Set("partIndex", i)
				setUIValue(o, "output", c.Output)
				if c.State != "" {
					o.Set("state", c.State)
				}
				if c.ErrorText != nil {
					o.Set("errorText", *c.ErrorText)
				}
				if fi := terminalNonStringInput(c.Input); fi != nil {
					o.Set("input", fi)
				}
				if parentID != "" {
					o.Set("parentToolCallId", parentID)
				}
				if asyncLaunched {
					o.Set("asyncAgentLaunched", true)
				}
				emit(o)
			} else if (parentID != "" && parentID != p.parentToolCallID) || (asyncLaunched && !p.asyncAgentLaunched) {
				updates := jsjson.NewObject()
				if parentID != "" && parentID != p.parentToolCallID {
					updates.Set("parentToolCallId", parentID)
				}
				if asyncLaunched && !p.asyncAgentLaunched {
					updates.Set("asyncAgentLaunched", true)
				}
				o := base("part_update")
				o.Set("partIndex", i)
				o.Set("toolCallId", c.ToolCallID)
				o.Set("updates", updates)
				emit(o)
			}
			continue
		}
		if c.ToolCallID != "" && p.toolCallID != c.ToolCallID {
			hasToolMismatch = true
		}
	}
	if hasToolMismatch {
		type prevTool struct {
			state    string
			outputID uint64
		}
		prevTools := map[string]prevTool{}
		for _, p := range prev {
			if p.toolCallID != "" {
				prevTools[p.toolCallID] = prevTool{p.state, p.outputID}
			}
		}
		handled := map[string]bool{}
		for i := 0; i < minLen; i++ {
			if c := parts[i]; c.ToolCallID != "" && prev[i].toolCallID == c.ToolCallID {
				handled[c.ToolCallID] = true
			}
		}
		for i := range parts {
			c := &parts[i]
			if c.ToolCallID == "" || handled[c.ToolCallID] {
				continue
			}
			pt, ok := prevTools[c.ToolCallID]
			if !ok {
				continue
			}
			if outID := t.outputID(c.Output); pt.state != c.State || pt.outputID != outID {
				parentID, asyncLaunched := partACPFlags(c)
				o := base("tool_output_set")
				o.Set("partIndex", i)
				setUIValue(o, "output", c.Output)
				if c.State != "" {
					o.Set("state", c.State)
				}
				if c.ErrorText != nil {
					o.Set("errorText", *c.ErrorText)
				}
				if fi := terminalNonStringInput(c.Input); fi != nil {
					o.Set("input", fi)
				}
				if parentID != "" {
					o.Set("parentToolCallId", parentID)
				}
				if asyncLaunched {
					o.Set("asyncAgentLaunched", true)
				}
				emit(o)
			}
		}
	}
	t.update(parts)
	return out
}

func (t *tracker) update(parts []ai.UIMessagePart) {
	n := len(parts)
	for i := 0; i < min(len(t.parts), n); i++ {
		s := &t.parts[i]
		c := &parts[i]
		parent, asyncLaunched := partACPFlags(c)
		s.textLen, _ = s.grownText(c.Text)
		s.typ, s.text, s.state, s.toolCallID = c.Type, c.Text, c.State, c.ToolCallID
		s.outputID = t.outputID(c.Output)
		s.output = c.Output
		id := t.inputIDs[i]
		if id == idUnread {
			id = inputIdentity(c.Input)
		}
		if id == 0 || id != s.inputID {
			s.inputLens, s.inputStrs = captureInputLens(c.Input, s.inputLens, s.inputStrs)
			s.inputID = id
		}
		s.input = c.Input
		s.parentToolCallID, s.asyncAgentLaunched = parent, asyncLaunched
	}
	for i := len(t.parts); i < n; i++ {
		t.parts = append(t.parts, t.snap(&parts[i]))
	}
	if n < len(t.parts) {
		t.parts = t.parts[:n]
	}
}

// grownText is text's UTF-16 length and text.slice(s.textLen). A streamed
// text only grows, so when it still starts with the counted text only the
// new tail is walked: counting the whole reply every chunk made a long
// one-word-per-chunk reply quadratic.
func (s *partSnap) grownText(text string) (int, string) {
	return grownUTF16(s.text, s.textLen, text)
}

// grownUTF16 is text's UTF-16 length and text.slice(prevLen), where prevLen
// is prev's UTF-16 length: when text still starts with prev only the new
// tail is walked.
func grownUTF16(prev string, prevLen int, text string) (int, string) {
	if len(text) >= len(prev) && text[:len(prev)] == prev {
		tail := text[len(prev):]
		return prevLen + utf16Len(tail), tail
	}
	return utf16Len(text), utf16From(text, prevLen)
}

// utf16Len is a JS string's length (UTF-16 code units); the tracker's
// offsets are the renderer's, so they must count what JS counts.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// utf16From is s.slice(n) with n in UTF-16 code units. A cut inside a
// surrogate pair (JS would emit a lone low surrogate) keeps the whole
// character.
func utf16From(s string, n int) string {
	if n <= 0 {
		return s
	}
	u := 0
	for i, r := range s {
		w := 1
		if r >= 0x10000 {
			w = 2
		}
		if u+w > n {
			return s[i:]
		}
		u += w
	}
	return ""
}
