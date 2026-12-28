package herdrtranscript

import (
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLinesBack(t *testing.T) {
	file := filepath.Join(t.TempDir(), "s.jsonl")
	back := func(text string, most, stretch, longest int64) (got []string, cut bool) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		cut, err := (&Transcript{Path: file}).linesBack(context.Background(), most, stretch, longest, func(line []byte, _ int64) bool {
			got = append(got, string(line))
			return true
		})
		if err != nil {
			t.Fatal(err)
		}
		return got, cut
	}
	// Whatever the stretches, the lines are the file's, the last one first,
	// without the empty ones, those longer than allowed, and an unfinished
	// last one.
	rnd := rand.New(rand.NewSource(1))
	for n := range 3000 {
		var text strings.Builder
		var want []string
		const longest = 64 // of one read
		for i := range rnd.Intn(9) {
			size := rnd.Intn(14)
			if rnd.Intn(4) == 0 {
				size = 200 + rnd.Intn(200)
			}
			line := strings.Repeat(string(rune('a'+i)), size)
			text.WriteString(line + "\n")
			if size > 0 && size < longest {
				want = append(want, line)
			}
		}
		if rnd.Intn(3) == 0 && text.Len() > 0 {
			text.WriteString("unfinished")
		}
		slices.Reverse(want)
		stretch := int64(1 + rnd.Intn(16))
		if stretch == 1 {
			stretch = 16
		}
		got, cut := back(text.String(), 1<<20, stretch, longest)
		if len(want) > 0 {
			// A line near the limit may be passed over; none here is.
			got = slices.DeleteFunc(got, func(l string) bool { return len(l) >= longest })
		}
		if cut || !slices.Equal(got, want) {
			t.Fatalf("%d: stretch %d of %q:\n got %q\nwant %q (cut %v)", n, stretch, text.String(), got, want, cut)
		}
	}

	// Only so much is read, and it says so.
	if got, cut := back("one\ntwo\nthree\nfour\n", 5, 6, 64); !cut || !slices.Equal(got, []string{"four"}) {
		t.Fatal(got, cut)
	}
	// It stops when told to, and that is no cut.
	var got []string
	cut, err := (&Transcript{Path: file}).LinesBack(context.Background(), 1<<20, func(line []byte) bool {
		got = append(got, string(line))
		return len(got) < 2
	})
	if err != nil || cut || !slices.Equal(got, []string{"four", "three"}) {
		t.Fatal(got, cut, err)
	}
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if cut, err := (&Transcript{Path: file}).LinesBack(ctx, 1<<20, func([]byte) bool { t.Fatal("read after the end"); return true }); err != nil || !cut {
		t.Fatal(cut, err)
	}
	if _, err := (&Transcript{Path: file + ".gone"}).LinesBack(context.Background(), 1, nil); err == nil {
		t.Fatal("a file that isn't there")
	}
}

// MayHoldMessage never says no to a line Parse takes a message from.
func TestMayHoldMessage(t *testing.T) {
	for _, c := range []struct {
		format, line string
		may          bool
	}{
		{Claude, `{"type":"user","uuid":"1","message":{"role":"user","content":"hi"}}`, true},
		{Claude, `{"type":"user","uuid":"1","message":{"role":"user","content":[{"type":"text","text":"hi"}]}}`, true},
		{Claude, `{"message":{"role":"assistant","content":[{"type":"text","text":"yes"}]},"type":"assistant","uuid":"2"}`, true},
		{Claude, `{"message":{"role":"assistant","content":"yes"},"type":"assistant","uuid":"2"}`, true},
		{Claude, `{"message":{"role":"assistant","content":[{"type":"tool_use","id":"t","name":"Bash","input":{}}]},"type":"assistant","uuid":"3"}`, false},
		{Claude, `{"type":"user","uuid":"4","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":"out"}]}}`, false},
		{Claude, `{"type":"file-history-snapshot","messageId":"5","snapshot":{}}`, false},
		{Codex, `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"yes"}]}}`, true},
		{Codex, `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}}`, true},
		{Codex, `{"type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"{\"role\":\"user\"}"}}`, false},
		{Pi, `{"type":"message","id":"a","message":{"role":"assistant","content":[{"type":"text","text":"yes"}]}}`, true},
		{Pi, `{"type":"message","id":"a","message":{"role":"toolResult","content":[{"type":"text","text":"out"}]}}`, false},
		{Agy, `anything`, true},
	} {
		tr := &Transcript{Format: c.format}
		if got := tr.MayHoldMessage([]byte(c.line)); got != c.may {
			t.Errorf("%s %s: %v", c.format, c.line, got)
		}
		if c.format == Agy {
			continue
		}
		items, err := tr.Parse([]byte(c.line), nil)
		if err != nil {
			t.Fatal(err)
		}
		has := slices.ContainsFunc(items, func(i *Item) bool { return i.Kind == "user" || i.Kind == "assistant" })
		if has != c.may {
			t.Errorf("%s %s: Parse gives a message: %v", c.format, c.line, has)
		}
	}
}
