package herdrtranscript

import (
	"errors"
	"sync/atomic"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// ErrUnsure is what this port does not reproduce: a value of a type where
// the TypeScript would call a string method on it or coerce it, a lone
// surrogate escape (V8 keeps it, Go's decoder replaces it), and non-ASCII
// text the TypeScript lowercases. The route hands those requests to Node.
var ErrUnsure = errors.New("herdrtranscript: input this port does not reproduce")

type unsureT struct{}

// unsure bails out to Node, or, with herdr on Go (lenient: no Node to take
// it), returns and the caller reads on as best it can.
func unsure() {
	if lenient.Load() {
		return
	}
	panic(unsureT{})
}

// lenient: herdr runs on Go and Node's herdr routes are off, so a request
// handed to Node ended in a 404 and the chat never opened ("The computer
// answered with HTTP 404", Discord: Zhu_Low_Key). What the port would have
// left to Node is read here instead (SetLenient).
var lenient atomic.Bool

// SetLenient says whether there is no Node to hand an unsure input to: the
// transcript is then read as well as it can be, a lone surrogate as U+FFFD
// and a value of an unexpected type as its text.
func SetLenient(on bool) {
	lenient.Store(on)
	replaceLoneSurrogates.Store(on)
}

// Lenient is whether there is no Node to hand a request to (SetLenient).
func Lenient() bool { return lenient.Load() }

// guard turns an unsure() panic into ErrUnsure.
func guard(err *error) {
	if r := recover(); r != nil {
		if _, ok := r.(unsureT); !ok {
			panic(r)
		}
		*err = ErrUnsure
	}
}

// Image is HerdrChatImage.
type Image struct{ URL, MediaType string }

// Item is HerdrChatItem. Its keys are written in the order the TypeScript
// object literals create them: id, kind, time, from, summary, text,
// images, tool, queued, command. Every kind but "tool" has a text.
type Item struct {
	ID      string
	Kind    string
	Time    string // "" is undefined (`e.timestamp || undefined`)
	From    string // teammate; "" is undefined
	Summary string // teammate, or what a compaction's notice kept; "" is undefined
	Text    string
	Images  []Image // nil is undefined
	Tool    *Tool
	Queued  bool
	Command string // notice: "input" or "output"
	// Streaming marks pi's message while it is written (parsePiLive's
	// `{...item, streaming: true}`, so its key comes last).
	Streaming bool
}

// undef is a key the TypeScript assigned `undefined`: it holds its place
// in the key order and JSON.stringify leaves it out.
type undefT struct{}

var undef = undefT{}

// Tool is HerdrChatTool: its keys in the order they were first assigned.
type Tool struct {
	keys []string
	vals map[string]any
}

func newTool(kv ...any) *Tool {
	t := &Tool{vals: map[string]any{}}
	for i := 0; i < len(kv); i += 2 {
		t.set(kv[i].(string), kv[i+1])
	}
	return t
}

// NewTool is a tool with these keys and values, in order.
func NewTool(kv ...any) *Tool { return newTool(kv...) }

func (t *Tool) set(k string, v any) {
	if _, ok := t.vals[k]; !ok {
		t.keys = append(t.keys, k)
	}
	t.vals[k] = v
}

func (t *Tool) ID() string { s, _ := t.vals["id"].(string); return s }

func (t *Tool) name() string { s, _ := t.vals["name"].(string); return s }

func (t *Tool) Done() bool { b, _ := t.vals["done"].(bool); return b }

// Name is `tool.name`.
func (t *Tool) Name() string { return t.name() }

// Command is `tool.input.command` when it is a string.
func (t *Tool) Command() string {
	in, _ := t.vals["input"].(*jsonx.Object)
	if in == nil {
		return ""
	}
	s, _ := in.Val("command").(string)
	return s
}

// Input is `tool.input` when it is an object, else nil.
func (t *Tool) Input() *jsonx.Object { o, _ := t.vals["input"].(*jsonx.Object); return o }

// Summary is `tool.summary` when it is a string.
func (t *Tool) Summary() string { s, _ := t.vals["summary"].(string); return s }

// Result is `tool.result` when it is a string: what the call answered,
// clipped by the parsers.
func (t *Tool) Result() string { s, _ := t.vals["result"].(string); return s }

// IsError is whether the call's result says it failed.
func (t *Tool) IsError() bool {
	switch v := t.vals["is_error"].(type) {
	case nil, undefT:
		return false
	case bool:
		return v
	default:
		return truthy(v)
	}
}

// Background is `tool.background` (only ever set to true).
// MarkDone is `tool.done = true`.
func (t *Tool) MarkDone() { t.set("done", true) }

func (t *Tool) Background() bool { b, _ := t.vals["background"].(bool); return b }

func (t *Tool) clone() *Tool {
	c := &Tool{keys: append([]string(nil), t.keys...), vals: make(map[string]any, len(t.vals))}
	for k, v := range t.vals {
		c.vals[k] = v
	}
	return c
}

func (it *Item) clone() *Item {
	c := *it
	if it.Tool != nil {
		c.Tool = it.Tool.clone()
	}
	return &c
}

func orUndef(s string) any {
	if s == "" {
		return undef
	}
	return s
}

func imagesJS(imgs []Image) []any {
	out := make([]any, len(imgs))
	for i, im := range imgs {
		o := jsonx.NewObject()
		o.Set("url", im.URL)
		o.Set("media_type", im.MediaType)
		out[i] = o
	}
	return out
}

// ImagesJS is the images as res.json writes them.
func ImagesJS(imgs []Image) []any { return imagesJS(imgs) }

// JS is the item as res.json writes it.
func (it *Item) JS() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("id", it.ID)
	o.Set("kind", it.Kind)
	if it.Time != "" {
		o.Set("time", it.Time)
	}
	if it.From != "" {
		o.Set("from", it.From)
	}
	if it.Summary != "" {
		o.Set("summary", it.Summary)
	}
	if it.Kind != "tool" {
		o.Set("text", it.Text)
	}
	if it.Images != nil {
		o.Set("images", imagesJS(it.Images))
	}
	if it.Queued {
		o.Set("queued", true)
	}
	if it.Command != "" {
		o.Set("command", it.Command)
	}
	// Last: a task notification's notice gets `.tool = job` after it was
	// built, and a tool item has nothing after its tool.
	if it.Tool != nil {
		o.Set("tool", it.Tool.JS())
	}
	if it.Streaming {
		o.Set("streaming", true)
	}
	return o
}

// JS is the tool as JSON.stringify writes it.
func (t *Tool) JS() *jsonx.Object {
	o := jsonx.NewObject()
	for _, k := range t.keys {
		switch v := t.vals[k].(type) {
		case undefT:
		case []Image:
			o.Set(k, imagesJS(v))
		default:
			o.Set(k, v)
		}
	}
	return o
}

// ItemsJS is a list of items as JSON values.
func ItemsJS(items []*Item) []any {
	out := make([]any, len(items))
	for i, it := range items {
		out[i] = it.JS()
	}
	return out
}

// ---- JS value access ---------------------------------------------------

// get is `v?.k` (and `v.k` on a value known not to be nullish) for a JSON
// value: only objects have the keys the TypeScript reads.
func get(v any, k string) any {
	if o, ok := v.(*jsonx.Object); ok && o != nil {
		return o.Val(k)
	}
	return nil
}

func is(v any, k, want string) bool { s, ok := get(v, k).(string); return ok && s == want }

// nz is `v ?? def` where the TypeScript then uses the value as a string.
func nz(v any, def string) string {
	if v == nil {
		return def
	}
	s, ok := v.(string)
	if !ok {
		unsure()
		return jsString(v)
	}
	return s
}

// orStr is `v || undefined` (or `v || fallback`) used as a string: "" for
// a falsy value.
func orStr(v any) string {
	if !jsonx.Truthy(v) {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		unsure()
		return jsString(v)
	}
	return s
}

func isObj(v any) bool { return jsonx.IsJSObject(v) }

func isArr(v any) ([]any, bool) { a, ok := v.([]any); return a, ok }

// parseJSON is JSON.parse(buf.toString('utf8')); ok=false when it throws.
func parseJSON(b []byte) (any, bool) {
	if !utf8.Valid(b) {
		return parseJSONString(jsonx.DecodeUTF8(b))
	}
	if !replaceLoneSurrogates.Load() && loneSurrogate(string(b)) {
		unsure()
	}
	v, err := jsonx.Parse(b)
	return v, err == nil
}

func parseJSONString(s string) (any, bool) {
	if !replaceLoneSurrogates.Load() && loneSurrogate(s) {
		unsure()
	}
	v, err := jsonx.ParseString(s)
	return v, err == nil
}

// replaceLoneSurrogates: with herdr on Go there is no Node to hand a lone
// surrogate to (Node's herdr routes are off and the request ended in a 404),
// so the decoder's U+FFFD stands in for it (SetReplaceLoneSurrogates).
var replaceLoneSurrogates atomic.Bool

// SetReplaceLoneSurrogates says whether a lone surrogate escape is read as
// U+FFFD (herdr on Go) or handed to Node as unsure.
func SetReplaceLoneSurrogates(on bool) { replaceLoneSurrogates.Store(on) }

// loneSurrogate reports a `\uD800`–`\uDFFF` escape that is not half of a
// pair; V8 keeps it as a lone surrogate, Go's decoder writes U+FFFD. An
// escaped backslash is skipped whole: `\\ud83d` is the text \ud83d, as a
// chat about code quotes it, not a surrogate. Counting it made every page
// of such a chat unsure, a 404 with herdr on Go (Discord: Zhu_Low_Key).
func loneSurrogate(s string) bool {
	hexv := func(i int) (int, bool) {
		if i+6 > len(s) || s[i] != '\\' || s[i+1] != 'u' {
			return 0, false
		}
		n := 0
		for _, c := range []byte(s[i+2 : i+6]) {
			switch {
			case c >= '0' && c <= '9':
				n = n*16 + int(c-'0')
			case c >= 'a' && c <= 'f':
				n = n*16 + int(c-'a'+10)
			case c >= 'A' && c <= 'F':
				n = n*16 + int(c-'A'+10)
			default:
				return 0, false
			}
		}
		return n, true
	}
	for i := 0; i+6 <= len(s); i++ {
		if s[i] != '\\' {
			continue
		}
		if s[i+1] == '\\' {
			i++
			continue
		}
		n, ok := hexv(i)
		if !ok || n < 0xD800 || n > 0xDFFF {
			continue
		}
		if n >= 0xDC00 {
			return true
		}
		lo, ok := hexv(i + 6)
		if !ok || lo < 0xDC00 || lo > 0xDFFF {
			return true
		}
		i += 11
	}
	return false
}
