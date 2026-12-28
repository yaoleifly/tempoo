//go:build darwin

package darwin

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/internal/platform"
)

// imeField is a text field with the caret at its end, as the content of a
// surface.
type imeField struct {
	platform.WindowHandler
	s    *surface
	text []rune
	keys []platform.Key
}

func (f *imeField) SurfaceEvent(ev platform.SurfaceEvent) bool {
	switch ev.Kind {
	case platform.KeyPressed:
		f.keys = append(f.keys, ev.Key)
		if ev.Key == platform.KeyBackspace && len(f.text) > 0 {
			f.text = f.text[:len(f.text)-1]
		}
	case platform.TextInput:
		from, to := len(f.text), len(f.text)
		if ev.Replace {
			from, to = ev.From, ev.To
		}
		f.text = slices.Replace(f.text, from, to, []rune(ev.Text)...)
	}
	n := len(f.text)
	f.s.SetTextInput(platform.TextInputState{Active: true, Text: string(f.text), Start: n, End: n, Composing: f.s.marked != ""})
	return false
}

// newIMEField returns a field whose keys go through keyDown: of a surface's
// view that is in no window, and press, which presses a key that the input
// method answers with answer.
func newIMEField(t *testing.T, text string) (f *imeField, press func(code uint16, chars string, answer func(*surface))) {
	load()
	loadSurface()
	registerClasses()
	b, interpret := theBackend, interpretKeys
	theBackend = New()
	view := send(send(class("MyGoSurfaceView"), "alloc"), "init")
	f = &imeField{text: []rune(text)}
	f.s = &surface{view: view, w: &window{h: f}}
	n := len(f.text)
	f.s.input = platform.TextInputState{Active: true, Text: text, Start: n, End: n}
	theBackend.bySurface[view] = f.s
	t.Cleanup(func() {
		theBackend, interpretKeys = b, interpret
		release(view)
	})
	return f, func(code uint16, chars string, answer func(*surface)) {
		interpretKeys = func(id, id) bool { answer(f.s); return true }
		withPool(func() {
			c := nsString(chars)
			send(view, "keyDown:", uintptr(msgKeyEvent(class("NSEvent"), sel("keyEventWithType:location:modifierFlags:timestamp:windowNumber:context:characters:charactersIgnoringModifiers:isARepeat:keyCode:"),
				10, NSPoint{}, 0, 0, 0, 0, c, c, false, code)))
		})
	}
}

// The answers are those macOS 26's 2-Set Korean gives to Backspace.
func TestKoreanBackspace(t *testing.T) {
	none := nsRange{Location: nsNotFound}
	command := func(s *surface, name string) {
		send(s.view, "doCommandBySelector:", uintptr(sel(name)))
	}
	for _, c := range []struct {
		name, text, marked string
		answer             func(*surface)
		want               string
		keys               int
	}{
		{"a lone jamo", "abㄱ", "", func(s *surface) {
			s.insertText("ㄱ", nsRange{Location: 2, Length: 1})
			command(s, "deleteBackward:")
		}, "ab", 1},
		{"a syllable gives up a jamo", "ab가", "", func(s *surface) {
			s.insertText("ㄱ", nsRange{Location: 2, Length: 1})
		}, "abㄱ", 0},
		{"a lone jamo as marked text", "ab", "ㄱ", func(s *surface) {
			s.setMarkedText("ㄱ", nsRange{Location: 1}, none)
			s.insertText("ㄱ", none)
			command(s, "deleteBackward:")
		}, "ab", 1},
		{"marked text the input method keeps", "ab", "가", func(s *surface) {
			s.setMarkedText("ㄱ", nsRange{Location: 1}, none)
		}, "ab", 0},
		{"nothing composed", "ab", "", func(s *surface) {
			command(s, "deleteBackward:")
		}, "a", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, press := newIMEField(t, c.text)
			if c.marked != "" {
				f.s.setMarkedText(c.marked, nsRange{Location: 1}, none)
			}
			press(51, "\x7f", c.answer)
			if got := string(f.text); got != c.want || len(f.keys) != c.keys {
				t.Fatalf("one Backspace left %q and sent %d keys, want %q and %d", got, len(f.keys), c.want, c.keys)
			}
		})
	}
}

// Input methods that show what they compose as marked text, as the Chinese
// and Japanese ones do, keep the keys they use: the content gets none of
// them. A key they have no use for comes on once.
func TestInputMethodKeys(t *testing.T) {
	none := nsRange{Location: nsNotFound}
	mark := func(text string) func(*surface) {
		return func(s *surface) { s.setMarkedText(text, nsRange{Location: uint(len([]rune(text)))}, none) }
	}
	commit := func(text string) func(*surface) {
		return func(s *surface) { s.insertText(text, none) }
	}
	command := func(name string) func(*surface) {
		return func(s *surface) { send(s.view, "doCommandBySelector:", uintptr(sel(name))) }
	}
	both := func(a, b func(*surface)) func(*surface) {
		return func(s *surface) { a(s); b(s) }
	}
	const backspace, enter, escape = 51, 36, 53
	for _, c := range []struct {
		name, marked string
		code         uint16
		chars        string
		answer       func(*surface)
		want         string
		keys         []platform.Key
	}{
		{"Pinyin: Backspace takes a letter back", "ni", backspace, "\x7f", mark("n"), "ab", nil},
		{"Pinyin: Backspace takes the last letter back", "n", backspace, "\x7f", mark(""), "ab", nil},
		{"Pinyin: Return inserts the letters", "ni", enter, "\r", commit("ni"), "abni", nil},
		{"Pinyin: Escape gives the letters up", "ni", escape, "\x1b", mark(""), "ab", nil},
		{"Pinyin: Backspace with nothing composed", "", backspace, "\x7f", command("deleteBackward:"), "a", []platform.Key{platform.KeyBackspace}},
		{"Japanese: Backspace takes a kana back", "にほ", backspace, "\x7f", mark("に"), "ab", nil},
		{"Japanese: Return chooses the candidate", "日本", enter, "\r", commit("日本"), "ab日本", nil},
		{"Korean: Return inserts the syllable and is passed on", "한", enter, "\r", both(commit("한"), command("insertNewline:")), "ab한", []platform.Key{platform.KeyEnter}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, press := newIMEField(t, "ab")
			if c.marked != "" {
				mark(c.marked)(f.s)
			}
			press(c.code, c.chars, c.answer)
			if got := string(f.text); got != c.want || !slices.Equal(f.keys, c.keys) {
				t.Fatalf("the key left %q and sent %v, want %q and %v", got, f.keys, c.want, c.keys)
			}
		})
	}
}
