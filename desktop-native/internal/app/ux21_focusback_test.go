package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// A thread opened from its sidebar row has the caret in its composer, as
// in T3Code (#29179), going to it and coming back.
func TestUx21FocusBack(t *testing.T) {
	a, _ := liveApp()
	a.threads = append(a.threads, api.Thread{ID: "t2", Title: "Other", UpdatedAt: time.Now().UTC().Format(time.RFC3339)})
	a.state("t2").data = &api.ThreadWithMessages{Thread: a.threads[1]}
	a.defaultModel = "p:m"
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	r, ok := tt.Find("Add files and more")
	if !ok {
		t.Fatalf("no composer: %v", tt.Texts())
	}
	tt.ClickAt(r.X+40, r.Y-30) // the textarea, above the toolbar
	tt.Frame()
	if !a.f6.inCmp {
		t.Fatal("click did not focus the composer")
	}
	o, _ := tt.Find("Other")
	tt.ClickAt(o.X+o.W/2, o.Y+o.H/2)
	tt.Frame()
	tt.Frame()
	if a.current != "t2" {
		t.Fatalf("current %q", a.current)
	}
	if !a.f6.inCmp {
		t.Error("t2 opened from the sidebar without the caret in its composer")
	}
	h, _ := tt.Find("Hello")
	tt.ClickAt(h.X+h.W/2, h.Y+h.H/2)
	tt.Frame()
	tt.Frame()
	if !a.f6.inCmp {
		t.Fatal("back in t1, the composer lost the focus")
	}
}
