package app

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func refFile(name string) api.CmpRefCandidate {
	return api.CmpRefCandidate{URI: "alma://file/src%2F" + name, Kind: "file", ID: "src/" + name, Title: name, Subtitle: "src"}
}

// Several files from one "@": each goes in before what is being typed, the
// same again takes it out, and ending it leaves no "@" behind.
func TestCmpRefToggleSeveral(t *testing.T) {
	a := &App{draft: map[string]string{}}
	s := a.cmpRefS()
	s.key, s.want = "t1", true
	text, at := "看看 @ma 的问题", utf8.RuneCountInString("看看 @ma")
	step := func(name, want string) {
		t.Helper()
		next, n, ok := a.cmpRefToggle("t1", refFile(name), text, at)
		if !ok || next != want || !s.want || !s.multi {
			t.Fatalf("%s: %q ok %v open %v, want %q", name, next, ok, s.want, want)
		}
		if b := cmpRuneByte(next, n); len(next[:b]) < 3 || next[b-3:b] != "@ma" {
			t.Fatalf("%s: caret %d of %q", name, n, next)
		}
		text, at = next, n
	}
	step("main.go", "看看 @main.go @ma 的问题")
	step("map.go", "看看 @main.go @map.go @ma 的问题")
	s.caret = at
	a.cmpRefMarkPicked(s, "t1", text)
	if len(s.picked) != 2 {
		t.Fatalf("picked %v", s.picked)
	}
	step("main.go", "看看 @map.go @ma 的问题")
	step("main.go", "看看 @map.go @main.go @ma 的问题")

	// Enter on a picked row ends it; on another it is picked as well.
	next, n, ok := a.cmpRefEnter("t1", refFile("map.go"), text, at, false)
	if !ok || next != "看看 @map.go @main.go  的问题" || s.want || s.multi || n != utf8.RuneCountInString("看看 @map.go @main.go ") {
		t.Fatalf("end: %q at %d open %v", next, n, s.want)
	}
	s.want, s.multi = true, true
	next, _, _ = a.cmpRefEnter("t1", refFile("max.go"), text, at, false)
	if next != "看看 @map.go @main.go @max.go  的问题" || s.want || s.multi {
		t.Fatalf("add and end: %q open %v", next, s.want)
	}
	if m := a.cmpRefMaterialize("t1", "@map.go @main.go "); m != "@[map.go](alma://file/src%2Fmap.go) @[main.go](alma://file/src%2Fmain.go) " {
		t.Fatalf("sent %q", m)
	}

	// One pick is as it was: the row, the space and a closed picker.
	s.want, s.multi = true, false
	if next, _, _ = a.cmpRefEnter("t1", refFile("map.go"), "@map.go @ma", 11, false); next != "@map.go @map.go " || s.want {
		t.Fatalf("single: %q", next)
	}
}

// What is typed is never taken for a picked reference, though it spells one.
func TestCmpRefPickedIsNotTheQuery(t *testing.T) {
	a := &App{draft: map[string]string{}}
	s := a.cmpRefS()
	s.key, s.want = "t1", true
	text, at, _ := a.cmpRefToggle("t1", refFile("main.go"), "@main.go", 8)
	if text != "@main.go @main.go" {
		t.Fatalf("%q", text)
	}
	text, at, _ = a.cmpRefToggle("t1", refFile("main.go"), text, at)
	s.caret = at
	a.cmpRefMarkPicked(s, "t1", text)
	if text != "@main.go" || at != 8 || len(s.picked) != 0 {
		t.Fatalf("%q at %d, picked %v", text, at, s.picked)
	}

	// A room's bots are picked by their name in the text.
	bot := api.CmpRefCandidate{Kind: cmpRefBotKind, ID: "ada", URI: "bot:ada", Title: "Ada"}
	text, at, _ = a.cmpRefToggle("t1", bot, "@adam @", 7)
	if text != "@adam @ada @" {
		t.Fatalf("bot in: %q", text)
	}
	if text, _, _ = a.cmpRefToggle("t1", bot, text, at); text != "@adam @" {
		t.Fatalf("bot out: %q", text)
	}
}

// The picker itself: the box and the modified click keep it open and tick
// the row, a plain click still picks one, and Escape leaves a clean draft.
func TestCmpRefPickerSeveral(t *testing.T) {
	a, _ := liveApp()
	a.defaultModel = "p:m" // without a model the composer is disabled
	a.settingsTree = map[string]any{}
	s := a.cmpRefS()
	s.kinds = testSubagentKinds()
	s.kindLabel = map[string]string{"file": "File", "agent": "Subagent", "task": "Task"}
	s.items = []api.CmpRefCandidate{refFile("main.go"), refFile("map.go"), refFile("max.go")}
	s.itemsN++
	tt := ui.NewTester(a.View, 1100, 760)
	tt.SetScale(2)
	frames := func() {
		for i := 0; i < 30; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	click := func(mods ui.Modifiers, what string) {
		t.Helper()
		if err := tt.ClickWith(mods, what); err != nil {
			t.Fatal(err)
		}
		frames()
	}
	draft := func(want string, open bool) {
		t.Helper()
		if got := a.draft["t1"]; got != want || s.want != open {
			t.Fatalf("draft %q open %v, want %q open %v", got, s.want, want, open)
		}
	}
	frames()
	click(0, "Type a message...")
	tt.Type("@")
	frames()
	if !s.want || !tt.HasText("map.go") {
		t.Fatalf("the picker did not open: %q %v", a.draft["t1"], tt.Texts())
	}
	revealShot(tt, "refs-1-open")
	r, _ := tt.Find("map.go")
	tt.Move(r.X+4, r.Y+4)
	frames()
	revealShot(tt, "refs-2-hover")
	click(0, "Add map.go and keep picking")
	draft("@map.go @", true)
	click(ui.Shift, "max.go")
	draft("@map.go @max.go @", true)
	revealShot(tt, "refs-3-two")
	click(0, "main.go")
	draft("@map.go @max.go @main.go @", true)
	click(0, "Take map.go out")
	draft("@max.go @main.go @", true)
	revealShot(tt, "refs-4-out")
	tt.Key(0, ui.KeyEscape)
	frames()
	draft("@max.go @main.go ", false)
	revealShot(tt, "refs-5-done")

	tt.Type("@")
	frames()
	revealShot(tt, "refs-6-again")
	click(0, "map.go")
	draft("@max.go @main.go @map.go ", false)

	tt.Type("@")
	frames()
	tt.Key(ui.Cmd, ui.KeyEnter)
	frames()
	if !s.want || !s.multi {
		t.Fatalf("⌘↩ closed the picker: %q", a.draft["t1"])
	}

	// Nothing matches: Enter ends the picking and sends nothing.
	before := a.draft["t1"]
	s.items = nil
	s.itemsN++
	tt.Type("zzz")
	for i := 0; i < 10 && s.query != s.dq; i++ {
		time.Sleep(50 * time.Millisecond)
		frames()
	}
	if len(s.flat) != 0 || a.draft["t1"] != before+"zzz" {
		t.Fatalf("rows %d, draft %q", len(s.flat), a.draft["t1"])
	}
	tt.Key(0, ui.KeyEnter)
	frames()
	draft(strings.TrimSuffix(before, "@"), false)
	if len(a.toasts) != 0 {
		t.Fatalf("Enter tried to send: %v", a.toasts[0].title)
	}
}
