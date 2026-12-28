// Package jsonx is JSON with JavaScript's semantics, for code that must
// read and write the same documents as the Node server byte for byte.
//
// Values are: nil (null), bool, float64 (every JS number), string, []any,
// and *Object. An *Object keeps JavaScript's own-property order: keys that
// are array indices ("0", "1", ... up to 2^32-2) first in ascending numeric
// order, then the other keys in insertion order. Re-assigning a key keeps
// its position; deleting and re-adding moves it to the end. That is what
// `JSON.parse` + spread + `JSON.stringify` do, so a Go port that edits a
// settings document produces the same text as the TypeScript it replaces.
//
// Parse is JSON.parse (duplicate keys: the last value wins, at the first
// key's position; numbers become float64). Marshal is JSON.stringify
// (numbers as Number.prototype.toString, non-finite numbers as null, no
// HTML escaping, U+2028/2029 left raw).
package jsonx

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Object is a JSON object with JavaScript property order.
//
// Most objects have a handful of keys, so lookups scan the two ordered
// lists; an index map is built only once an object grows past
// indexAfter keys (and dropped when a key moves), which keeps a parsed
// object to two slice allocations instead of a map per object.
type Object struct {
	idx  []kv           // array-index keys, kept sorted numerically
	keys []kv           // other keys, insertion order
	pos  map[string]int // key -> position (idx: -1-i, keys: i); nil until large
}

type kv struct {
	k string
	v any
}

// indexAfter is 32: herdr's panes and terminals have a dozen to a few
// dozen keys, and a map for each of the hundreds parsed every 2 s cost
// more than scanning them (about 1 MB a read at HQ's scale).
const indexAfter = 32

// NewObject returns an empty object.
func NewObject() *Object { return &Object{} }

// NewRecord is an object with room for n keys, for Append.
func NewRecord(n int) *Object { return &Object{keys: make([]kv, 0, n)} }

// Append adds k, which the caller knows is new and not an array index (a
// table row's column keys): Set without the lookup, whose index a row of
// more than indexAfter columns would otherwise build for every row.
func (o *Object) Append(k string, v any) {
	o.keys = append(o.keys, kv{k, v})
	if o.pos != nil {
		o.pos[k] = len(o.keys) - 1
	}
}

// arrayIndex reports whether k is a canonical array index (JS ToString(ToUint32(k)) === k, k != 2^32-1).
func arrayIndex(k string) (uint64, bool) {
	if k == "" || len(k) > 10 {
		return 0, false
	}
	if k != "0" && k[0] == '0' {
		return 0, false
	}
	var n uint64
	for i := 0; i < len(k); i++ {
		c := k[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + uint64(c-'0')
	}
	if n >= 1<<32-1 {
		return 0, false
	}
	return n, true
}

// newObjectFrom builds an object from entries in source order, as Set
// would one by one. The common case (no array-index key, no repeated key)
// takes the entries as they are.
func newObjectFrom(es []kv) *Object {
	plain := len(es) <= 32
	for i := 0; plain && i < len(es); i++ {
		if _, isIdx := arrayIndex(es[i].k); isIdx {
			plain = false
		}
		for j := 0; plain && j < i; j++ {
			if es[j].k == es[i].k {
				plain = false
			}
		}
	}
	if plain {
		return &Object{keys: append([]kv(nil), es...)}
	}
	o := NewObject()
	for _, e := range es {
		o.Set(e.k, e.v)
	}
	return o
}

// find returns the entry for k, nil when absent. A nil object reads as
// empty (JS `o?.[k]`), so Get, Val and Has on one give nothing rather than
// a nil dereference: a herdr pane whose foreground is not filled in yet
// took the whole server down (Discord: 莫扬Moyang).
func (o *Object) find(k string) *kv {
	if o == nil {
		return nil
	}
	if o.pos == nil && len(o.idx)+len(o.keys) > indexAfter {
		o.reindex()
	}
	if o.pos != nil {
		p, ok := o.pos[k]
		switch {
		case !ok:
			return nil
		case p < 0:
			return &o.idx[-1-p]
		default:
			return &o.keys[p]
		}
	}
	for i := range o.keys {
		if o.keys[i].k == k {
			return &o.keys[i]
		}
	}
	for i := range o.idx {
		if o.idx[i].k == k {
			return &o.idx[i]
		}
	}
	return nil
}

func (o *Object) reindex() {
	o.pos = make(map[string]int, len(o.idx)+len(o.keys))
	for i, e := range o.idx {
		o.pos[e.k] = -1 - i
	}
	for i, e := range o.keys {
		o.pos[e.k] = i
	}
}

// Share readies v for reading from several goroutines at once: an object of
// many keys builds its index on its first lookup, which is a write.
func Share(v any) {
	switch x := v.(type) {
	case *Object:
		if x == nil {
			return
		}
		if x.pos == nil && len(x.idx)+len(x.keys) > indexAfter {
			x.reindex()
		}
		for i := range x.idx {
			Share(x.idx[i].v)
		}
		for i := range x.keys {
			Share(x.keys[i].v)
		}
	case []any:
		for _, e := range x {
			Share(e)
		}
	}
}

// Len is the number of keys.
func (o *Object) Len() int {
	if o == nil {
		return 0
	}
	return len(o.idx) + len(o.keys)
}

// Has reports whether key is present (JS `key in o` for own keys).
func (o *Object) Has(k string) bool { return o.find(k) != nil }

// Get returns the value for k (nil, false when absent).
func (o *Object) Get(k string) (any, bool) {
	if e := o.find(k); e != nil {
		return e.v, true
	}
	return nil, false
}

// Val returns the value for k, nil when absent (like JS `o[k]` giving undefined).
func (o *Object) Val(k string) any {
	if e := o.find(k); e != nil {
		return e.v
	}
	return nil
}

// Set assigns k, keeping its position when it already exists.
func (o *Object) Set(k string, v any) {
	if e := o.find(k); e != nil {
		e.v = v
		return
	}
	if n, isIdx := arrayIndex(k); isIdx {
		i := sort.Search(len(o.idx), func(i int) bool { m, _ := arrayIndex(o.idx[i].k); return m >= n })
		o.idx = append(o.idx, kv{})
		copy(o.idx[i+1:], o.idx[i:])
		o.idx[i] = kv{k, v}
		o.pos = nil // positions after i moved
		return
	}
	o.keys = append(o.keys, kv{k, v})
	if o.pos != nil {
		o.pos[k] = len(o.keys) - 1
	}
}

// Delete removes k.
func (o *Object) Delete(k string) {
	if o.find(k) == nil {
		return
	}
	list := &o.keys
	if _, isIdx := arrayIndex(k); isIdx {
		list = &o.idx
	}
	for i, e := range *list {
		if e.k == k {
			*list = append((*list)[:i], (*list)[i+1:]...)
			break
		}
	}
	o.pos = nil
}

// Keys returns the keys in JS order (Object.keys).
func (o *Object) Keys() []string {
	if o == nil {
		return []string{}
	}
	out := make([]string, 0, len(o.idx)+len(o.keys))
	for _, e := range o.idx {
		out = append(out, e.k)
	}
	for _, e := range o.keys {
		out = append(out, e.k)
	}
	return out
}

// Assign is `{ ...o, ...more }`: Clone then Set of each of more's keys,
// in one go. The copy has room for more's keys, and finding them takes no
// index (Set on a clone of a large object builds its key map first).
func Assign(o, more *Object) *Object {
	if more.Len() == 0 {
		return o.Clone()
	}
	keys := make([]kv, len(o.keys), len(o.keys)+len(more.keys))
	copy(keys, o.keys)
	res := &Object{idx: append([]kv(nil), o.idx...), keys: keys}
	for _, e := range more.idx {
		res.Set(e.k, e.v) // array-index keys: rare, kept sorted by Set
	}
	if res.pos != nil {
		for _, e := range more.keys {
			res.Set(e.k, e.v)
		}
		return res
	}
next:
	for _, e := range more.keys {
		for i := range res.keys {
			if res.keys[i].k == e.k {
				res.keys[i].v = e.v
				continue next
			}
		}
		res.keys = append(res.keys, e)
	}
	return res
}

// Clone is a shallow copy (JS `{ ...o }`).
func (o *Object) Clone() *Object {
	return &Object{idx: append([]kv(nil), o.idx...), keys: append([]kv(nil), o.keys...)}
}

// DeepClone copies v recursively.
func DeepClone(v any) any {
	switch x := v.(type) {
	case *Object:
		c := x.Clone()
		for i := range c.idx {
			c.idx[i].v = DeepClone(c.idx[i].v)
		}
		for i := range c.keys {
			c.keys[i].v = DeepClone(c.keys[i].v)
		}
		return c
	case []any:
		c := make([]any, len(x))
		for i, vv := range x {
			c[i] = DeepClone(vv)
		}
		return c
	}
	return v
}

// AsObject returns v as an object when it is a non-array object.
func AsObject(v any) (*Object, bool) { o, ok := v.(*Object); return o, ok && o != nil }

// Truthy is JS truthiness for a JSON value.
func Truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0 && !math.IsNaN(x)
	case string:
		return x != ""
	}
	return true
}

// IsJSObject is `v && typeof v === 'object'` (arrays included).
func IsJSObject(v any) bool {
	switch x := v.(type) {
	case *Object:
		return x != nil
	case []any:
		return true
	}
	return false
}

// ---- marshal -----------------------------------------------------------

// Marshal encodes v as JSON.stringify would.
func Marshal(v any) []byte {
	var b bytes.Buffer
	est := estimateJSONSize(v, 0)
	if est < 256 {
		est = 256
	}
	b.Grow(est)
	write(&b, v)
	return b.Bytes()
}

// estimateJSONSize computes a fast lower-bound byte size so large responses
// (e.g. 400-message threads with jsonx.Raw payloads) allocate one buffer
// instead of repeatedly doubling bytes.Buffer.
func estimateJSONSize(v any, depth int) int {
	if depth > 6 {
		return 64
	}
	switch x := v.(type) {
	case nil:
		return 4
	case bool:
		return 5
	case float64, int, int64:
		return 12
	case string:
		return len(x) + 4
	case Raw:
		return len(x)
	case []any:
		n := 2 + len(x)
		for _, e := range x {
			n += estimateJSONSize(e, depth+1)
		}
		return n
	case *Object:
		if x == nil {
			return 4
		}
		n := 2 + (len(x.idx)+len(x.keys))*4
		for _, e := range x.idx {
			n += len(e.k) + estimateJSONSize(e.v, depth+1)
		}
		for _, e := range x.keys {
			n += len(e.k) + estimateJSONSize(e.v, depth+1)
		}
		return n
	default:
		return 64
	}
}

// MarshalJSON writes o as Marshal does, so an *Object reached through
// encoding/json — inside a map[string]any or a struct — keeps its
// fields. Without it encoding/json saw only unexported fields and wrote
// {}: a bot's Routines list came back as 7 empty objects, rows with no
// name, schedule, id or state (yetone 2026-12-20).
func (o *Object) MarshalJSON() ([]byte, error) {
	if o == nil {
		return []byte("null"), nil
	}
	return Marshal(o), nil
}

// MarshalTo appends Marshal(v) to b.
func MarshalTo(b *bytes.Buffer, v any) { write(b, v) }

// MarshalString is Marshal as a string.
func MarshalString(v any) string { return string(Marshal(v)) }

func write(b *bytes.Buffer, v any) {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case float64:
		if i, ok := smallInt(x); ok {
			var d [24]byte
			b.Write(strconv.AppendInt(d[:0], i, 10))
		} else {
			b.WriteString(FormatNumber(x))
		}
	case int:
		b.WriteString(strconv.Itoa(x))
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case string:
		writeString(b, x)
	case Raw:
		b.WriteString(string(x))
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			write(b, e)
		}
		b.WriteByte(']')
	case []string:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			writeString(b, e)
		}
		b.WriteByte(']')
	case *Object:
		if x == nil {
			b.WriteString("null")
			return
		}
		b.WriteByte('{')
		first := true
		for _, list := range [2][]kv{x.idx, x.keys} {
			for _, e := range list {
				if !first {
					b.WriteByte(',')
				}
				first = false
				writeString(b, e.k)
				b.WriteByte(':')
				write(b, e.v)
			}
		}
		b.WriteByte('}')
	default:
		// Foreign values (structs, maps): encoding/json, without HTML escaping.
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v); err != nil {
			b.WriteString("null")
			return
		}
		b.Write(bytes.TrimRight(buf.Bytes(), "\n"))
	}
}

// MarshalIndent encodes v as JSON.stringify(v, null, indent) would, for
// the values Parse returns (nil, bool, float64, string, []any, *Object).
// Other values are written compactly, as Marshal writes them.
func MarshalIndent(v any, indent string) []byte {
	var b bytes.Buffer
	writeIndent(&b, v, indent, "")
	return b.Bytes()
}

func writeIndent(b *bytes.Buffer, v any, indent, cur string) {
	switch x := v.(type) {
	case []any:
		if len(x) == 0 {
			b.WriteString("[]")
			return
		}
		inner := cur + indent
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
			b.WriteString(inner)
			writeIndent(b, e, indent, inner)
		}
		b.WriteByte('\n')
		b.WriteString(cur)
		b.WriteByte(']')
	case *Object:
		if x == nil || x.Len() == 0 {
			write(b, v)
			return
		}
		inner := cur + indent
		b.WriteByte('{')
		for i, k := range x.Keys() {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
			b.WriteString(inner)
			writeString(b, k)
			b.WriteString(": ")
			writeIndent(b, x.Val(k), indent, inner)
		}
		b.WriteByte('\n')
		b.WriteString(cur)
		b.WriteByte('}')
	default:
		write(b, v)
	}
}

const hexDigits = "0123456789abcdef"

// writeString quotes s like JSON.stringify (well-formed: invalid UTF-8
// becomes U+FFFD, as wellFormedJsonStringify does for lone surrogates).
func writeString(b *bytes.Buffer, s string) {
	b.WriteByte('"')
	for i := 0; i < len(s); {
		// Copy the run that needs no escaping in one write.
		j := i
		for j < len(s) && s[j] >= 0x20 && s[j] < utf8.RuneSelf && s[j] != '"' && s[j] != '\\' {
			j++
		}
		if j > i {
			b.WriteString(s[i:j])
			i = j
			continue
		}
		c := s[i]
		if c < utf8.RuneSelf {
			switch c {
			case '"':
				b.WriteString(`\"`)
			case '\\':
				b.WriteString(`\\`)
			case '\b':
				b.WriteString(`\b`)
			case '\f':
				b.WriteString(`\f`)
			case '\n':
				b.WriteString(`\n`)
			case '\r':
				b.WriteString(`\r`)
			case '\t':
				b.WriteString(`\t`)
			default:
				if c < 0x20 {
					b.WriteString(`\u00`)
					b.WriteByte(hexDigits[c>>4])
					b.WriteByte(hexDigits[c&0xf])
				} else {
					b.WriteByte(c)
				}
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteString("�")
		} else {
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	b.WriteByte('"')
}

// smallInt is f as an int64 when it is a whole number below 1e15 in
// size, whose Number#toString is its plain decimal digits (-0 is "0").
// Timestamps, pids and sizes, most of the numbers written, take this way.
func smallInt(f float64) (int64, bool) {
	if f > -1e15 && f < 1e15 {
		if i := int64(f); float64(i) == f {
			return i, true
		}
	}
	return 0, false
}

// FormatNumber is Number.prototype.toString() (radix 10) for a finite
// number; NaN and ±Infinity give "null", as in JSON.stringify.
func FormatNumber(f float64) string {
	if i, ok := smallInt(f); ok {
		return strconv.FormatInt(i, 10)
	}
	return formatNumber(f)
}

func formatNumber(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "null"
	}
	if f == 0 {
		return "0" // also -0
	}
	neg := f < 0
	if neg {
		f = -f
	}
	// Shortest round-trip digits and exponent: f = 0.d1d2...dk × 10^n.
	e := strconv.FormatFloat(f, 'e', -1, 64) // d.ddde±XX
	mant, expStr, _ := strings.Cut(e, "e")
	digits := strings.Replace(mant, ".", "", 1)
	exp, _ := strconv.Atoi(expStr)
	k := len(digits)
	n := exp + 1
	var s string
	switch {
	case k <= n && n <= 21:
		s = digits + strings.Repeat("0", n-k)
	case 0 < n && n <= 21:
		s = digits[:n] + "." + digits[n:]
	case -6 < n && n <= 0:
		s = "0." + strings.Repeat("0", -n) + digits
	default:
		sign := "+"
		if n-1 < 0 {
			sign = "-"
		}
		ev := n - 1
		if ev < 0 {
			ev = -ev
		}
		if k == 1 {
			s = digits + "e" + sign + strconv.Itoa(ev)
		} else {
			s = digits[:1] + "." + digits[1:] + "e" + sign + strconv.Itoa(ev)
		}
	}
	if neg {
		return "-" + s
	}
	return s
}

// ---- JS coercions ------------------------------------------------------

// jsWhitespace is the set String.prototype.trim and Number() strip.
func jsWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// TrimJS is String.prototype.trim.
func TrimJS(s string) string { return strings.TrimFunc(s, jsWhitespace) }

// IsJSSpace reports whether r matches JS `\s`.
func IsJSSpace(r rune) bool { return jsWhitespace(r) }

// ToNumber is JS Number(v) for a JSON value.
func ToNumber(v any) float64 {
	switch x := v.(type) {
	case nil:
		return 0
	case bool:
		if x {
			return 1
		}
		return 0
	case float64:
		return x
	case string:
		return StringToNumber(x)
	case []any:
		return StringToNumber(ToString(x))
	}
	return math.NaN() // objects: "[object Object]"
}

// ToString is JS String(v) for a JSON value.
func ToString(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		if math.IsNaN(x) {
			return "NaN"
		}
		if math.IsInf(x, 1) {
			return "Infinity"
		}
		if math.IsInf(x, -1) {
			return "-Infinity"
		}
		return FormatNumber(x)
	case string:
		return x
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			if e != nil {
				parts[i] = ToString(e)
			}
		}
		return strings.Join(parts, ",")
	}
	return "[object Object]"
}

// StringToNumber is JS StringToNumber.
func StringToNumber(s string) float64 {
	s = TrimJS(s)
	if s == "" {
		return 0
	}
	switch s {
	case "Infinity", "+Infinity":
		return math.Inf(1)
	case "-Infinity":
		return math.Inf(-1)
	}
	if len(s) > 2 && s[0] == '0' {
		base := 0
		switch s[1] {
		case 'x', 'X':
			base = 16
		case 'o', 'O':
			base = 8
		case 'b', 'B':
			base = 2
		}
		if base != 0 {
			var f float64
			for _, c := range s[2:] {
				d := strings.IndexRune("0123456789abcdef", toLower(c))
				if d < 0 || d >= base {
					return math.NaN()
				}
				f = f*float64(base) + float64(d)
			}
			return f
		}
	}
	// StrDecimalLiteral: [+-] digits [. digits] [e[+-]digits], or [+-] . digits ...
	body := s
	if body[0] == '+' || body[0] == '-' {
		body = body[1:]
	}
	if body == "" {
		return math.NaN()
	}
	seenDigit, seenDot, seenE := false, false, false
	for i := 0; i < len(body); i++ {
		c := body[i]
		switch {
		case c >= '0' && c <= '9':
			seenDigit = true
		case c == '.' && !seenDot && !seenE:
			seenDot = true
		case (c == 'e' || c == 'E') && seenDigit && !seenE:
			seenE = true
			if i+1 < len(body) && (body[i+1] == '+' || body[i+1] == '-') {
				i++
			}
			if i+1 >= len(body) {
				return math.NaN()
			}
		default:
			return math.NaN()
		}
	}
	if !seenDigit {
		return math.NaN()
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return math.NaN()
	}
	return f
}

func toLower(r rune) rune {
	if r >= 'A' && r <= 'Z' {
		return r + 32
	}
	return r
}

// String is the object's JSON, for %s and %v.
func (o *Object) String() string { return MarshalString(o) }
