package jsonx

import (
	"errors"
	"math"
	"math/rand"
	"strings"
	"testing"
)

// sameValue is structural equality of two parsed values, key order and the
// sign of zero included.
func sameValue(a, b any) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case float64:
		y, ok := b.(float64)
		return ok && x == y && math.Signbit(x) == math.Signbit(y)
	case string:
		y, ok := b.(string)
		return ok && x == y
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) || (x == nil) != (y == nil) {
			return false
		}
		for i := range x {
			if !sameValue(x[i], y[i]) {
				return false
			}
		}
		return true
	case *Object:
		y, ok := b.(*Object)
		if !ok {
			return false
		}
		kx, ky := x.Keys(), y.Keys()
		if len(kx) != len(ky) {
			return false
		}
		for i := range kx {
			if kx[i] != ky[i] || !sameValue(x.Val(kx[i]), y.Val(ky[i])) {
				return false
			}
		}
		return true
	}
	return false
}

func checkSame(t *testing.T, in []byte) {
	t.Helper()
	want, werr := refParse(in)
	got, gerr := Parse(in)
	if (werr == nil) != (gerr == nil) {
		t.Fatalf("%q: error %v, encoding/json's %v", in, gerr, werr)
	}
	if werr == nil && !sameValue(got, want) {
		t.Fatalf("%q: %s, encoding/json's %s", in, Marshal(got), Marshal(want))
	}
}

var parseSeeds = []string{
	``, ` `, `null`, `true`, `false`, `nul`, `tru`, `nulll`, `0`, `-0`, `-`, `01`, `1.`, `.5`, `1e`, `1e+`, `1E-2`,
	`-1.5e300`, `1e400`, `-1e400`, `1e-400`, `123456789012345678901234567890`, `0.1`, `+1`, `NaN`, `Infinity`,
	`""`, `"a"`, `"é"`, `"😀"`, `"\ud83d"`, `"\ude00"`, `"\ud83dA"`, `"\ud83dx"`,
	`"\ud83d😀"`, `"😀"`, `"\u12"`, `"\uZZZZ"`, `"\x"`, `"\'"`, `"\/\b\f\n\r\t\"\\"`,
	"\"\xff\"", "\"a\xc3\"", "\"\xe2\x82\"", "\"é\xffb\\n\"", "\"\x01\"", "\"\x7f\"", "\"tab\there\"",
	`"unterminated`, `"esc at end\`, `[]`, `[ ]`, `[1,]`, `[,1]`, `[1 2]`, `[1,2]`, `[[[]]]`, `{}`, `{ }`,
	`{"a":1,}`, `{"a" 1}`, `{a:1}`, `{"a":1,"a":2}`, `{"b":1,"10":2,"a":3,"2":4,"01":5}`, `{"":0}`,
	`{"k":[1,{"x":null}],"s":"t"}`, " \t\r\n{\"a\" : [ 1 , 2 ] } \n", `1 2`, `1x`, `[1]]`, `{}}`, `{"a":1}x`,
	"\xef\xbb\xbf{}", `{"\ud800":1}`, `{"a\u0000b":"c\u0000"}`, `[-]`, `[-a]`, `[1e5,-0.0,2.50]`,
}

func TestParseMatchesEncodingJSON(t *testing.T) {
	for _, s := range parseSeeds {
		checkSame(t, []byte(s))
	}
	// Deep nesting is bounded at maxDepth, matching encoding/json's own
	// scanner limit. Assert directly rather than against refParse's
	// Decoder.Token, whose depth limit depends on the Go toolchain version.
	for _, n := range []int{1000, maxDepth} {
		for _, s := range []string{strings.Repeat("[", n) + strings.Repeat("]", n), strings.Repeat(`{"a":`, n) + "1" + strings.Repeat("}", n)} {
			v, err := Parse([]byte(s))
			if err != nil {
				t.Fatalf("depth %d rejected: %v", n, err)
			}
			if _, err := Parse(Marshal(v)); err != nil {
				t.Fatalf("depth %d round-trip rejected: %v", n, err)
			}
		}
	}
	for _, n := range []int{maxDepth + 1, 50000, 500000} {
		for _, s := range []string{strings.Repeat("[", n) + strings.Repeat("]", n), strings.Repeat(`{"a":`, n) + "1" + strings.Repeat("}", n)} {
			if _, err := Parse([]byte(s)); !errors.Is(err, ErrMaxDepth) {
				t.Fatalf("depth %d error = %v, want ErrMaxDepth", n, err)
			}
		}
	}
	// Mutations of the seeds: inserted, deleted and replaced bytes.
	alphabet := []byte("{}[]\":,\\/ \t\n0123456789-+.eEtruefalsnulxXaAdDuU\x00\x1f\x7f\xc3\xa9\xed\xa0\x80\xff")
	r := rand.New(rand.NewSource(1))
	for range 200000 {
		b := []byte(parseSeeds[r.Intn(len(parseSeeds))])
		for range 1 + r.Intn(3) {
			c := alphabet[r.Intn(len(alphabet))]
			switch i := r.Intn(len(b) + 1); r.Intn(3) {
			case 0:
				b = append(b[:i], append([]byte{c}, b[i:]...)...)
			case 1:
				if i < len(b) {
					b = append(b[:i], b[i+1:]...)
				}
			default:
				if i < len(b) {
					b[i] = c
				}
			}
		}
		checkSame(t, b)
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range parseSeeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) { checkSame(t, b) })
}

func TestMarshalRoundTrip(t *testing.T) {
	for _, s := range []string{
		`{"a":"x\"y\\z\n\u0001\u001f é 😀","b":[1,-0,1.5e+300,null,true],"2":{},"1":[]}`,
		"\"bad \xff utf8\"",
	} {
		v, err := Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		w, _ := refParse([]byte(s))
		if got, want := string(Marshal(v)), string(Marshal(w)); got != want {
			t.Fatalf("%s != %s", got, want)
		}
	}
	if got := string(Marshal(map[string]any{"a": "<b>"})); got != `{"a":"<b>"}` {
		t.Fatal(got)
	}
	if got := string(Marshal("\x01a\"b\\c ")); got != "\"\\u0001a\\\"b\\\\c \"" {
		t.Fatal(got)
	}
}

func BenchmarkParse(b *testing.B) {
	doc := []byte(`{"id":"m1","role":"assistant","parts":[{"type":"text","text":"` + strings.Repeat("kubernetes rollout é latency ", 40) + `"},{"type":"tool","input":{"n":1.5,"ok":true,"xs":[1,2,3]}}],"metadata":{"model":"x:y","usage":{"in":120,"out":4000}}}`)
	b.Run("new", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			Parse(doc)
		}
	})
	b.Run("ref", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			refParse(doc)
		}
	})
}
