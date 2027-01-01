package app

import (
	"context"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// TestBzSelTakeRedrawsForASelection: the poll of the page's selection
// redraws for one that came, moved or went, and not for a page without one.
func TestBzSelTakeRedrawsForASelection(t *testing.T) {
	a := &App{ctx: context.Background(), client: api.NewClient("http://127.0.0.1:1")}
	z := a.bzS()
	sel := func(key, text string) map[string]any {
		return map[string]any{"key": key, "v": map[string]any{"text": text, "rect": map[string]any{"x": 1.0, "y": 2.0}}}
	}
	for _, s := range []struct {
		what  string
		v     map[string]any
		draws uint64
		shown bool
	}{
		{"a page without a selection", map[string]any{"key": "p:0", "v": nil}, 0, false},
		{"blank text", sel("p:1", "  "), 0, false},
		{"a selection", sel("p:2", "words"), 1, true},
		{"one scrolled along", sel("p:3", "words"), 1, true},
		{"one that went", map[string]any{"key": "p:4", "v": nil}, 1, false},
		{"still none", map[string]any{"key": "p:5", "v": nil}, 0, false},
	} {
		before := a.looks.updates.Load()
		a.bzSelTake(s.v)
		if n := a.looks.updates.Load() - before; n != s.draws {
			t.Errorf("%s redrew %d times, want %d", s.what, n, s.draws)
		}
		if (z.sel != nil) != s.shown || z.selKey != s.v["key"] {
			t.Errorf("%s: shown %v, key %q", s.what, z.sel != nil, z.selKey)
		}
	}
}
