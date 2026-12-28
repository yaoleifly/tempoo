//go:build darwin

package darwin

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/internal/platform"
)

// A key that types nothing is the input method's first, and comes to the
// content once, after what the input method commits. The answers are those
// macOS 26's 2-Set Korean, Pinyin and press and hold give.
func TestKeysTheInputMethodHasFirst(t *testing.T) {
	none := nsRange{Location: nsNotFound}
	const ctrl, option, command = 1 << 18, 1 << 19, 1 << 20
	pass := func(s *surface) { send(s.view, "doCommandBySelector:", uintptr(sel("noop:"))) }
	for _, c := range []struct {
		name, marked string
		code         uint16
		chars        string
		flags        uint
		answer       func(*surface) bool
		want         string
		keys         []platform.Key
	}{
		{"Korean: Command+Left commits the syllable and is passed on", "녕", 123, "\uf702", command, func(s *surface) bool {
			s.insertText("녕", none)
			pass(s)
			return true
		}, "ab녕", []platform.Key{platform.KeyLeft}},
		{"Korean: a key AppKit has no command for", "녕", 36, "\r", command | option, func(s *surface) bool {
			s.insertText("녕", none)
			return false
		}, "ab녕", []platform.Key{platform.KeyEnter}},
		{"Korean: a chord AppKit types as a control character", "녕", 40, "\x0b", ctrl | option, func(s *surface) bool {
			s.insertText("녕", none)
			s.insertText("\x0b", none)
			return true
		}, "ab녕", []platform.Key{platform.KeyK}},
		{"Pinyin: Command+Left moves in the composition", "ni", 123, "\uf702", command, func(s *surface) bool {
			s.setMarkedText("ni", nsRange{}, none)
			return true
		}, "ab", nil},
		{"Pinyin: Command and a letter is a shortcut", "ni", 40, "k", command, func(*surface) bool {
			t.Error("the input method got the key")
			return true
		}, "ab", []platform.Key{platform.KeyK}},
		{"press and hold: Escape closes the accents without an answer", "", 53, "\x1b", 0, func(*surface) bool { return true }, "ab", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, _ := newIMEField(t, "ab")
			if c.marked != "" {
				f.s.setMarkedText(c.marked, nsRange{Location: uint(len([]rune(c.marked)))}, none)
			}
			interpretKeys = func(id, id) bool { return c.answer(f.s) }
			withPool(func() {
				chars, plain := nsString(c.chars), nsString(c.chars)
				if c.flags&ctrl != 0 {
					plain = nsString("k")
				}
				send(f.s.view, "keyDown:", uintptr(msgKeyEvent(class("NSEvent"), sel("keyEventWithType:location:modifierFlags:timestamp:windowNumber:context:characters:charactersIgnoringModifiers:isARepeat:keyCode:"),
					10, NSPoint{}, c.flags, 0, 0, 0, chars, plain, false, c.code)))
			})
			if got := string(f.text); got != c.want || !slices.Equal(f.keys, c.keys) {
				t.Fatalf("the key left %q and sent %v, want %q and %v", got, f.keys, c.want, c.keys)
			}
		})
	}
}

// The input method gives up a composition that the content ended.
func TestContentEndsComposition(t *testing.T) {
	f, _ := newIMEField(t, "ab")
	f.s.setMarkedText("녕", nsRange{Location: 1}, nsRange{Location: nsNotFound})
	if !f.s.hasMarkedText() {
		t.Fatal("nothing is composed")
	}
	f.s.SetTextInput(platform.TextInputState{Active: true, Text: "ab녕", Start: 0, End: 3})
	if f.s.hasMarkedText() {
		t.Fatal("the input method still composes what the content has as text")
	}
}

// imeText is a client of text without marked text.
type imeText struct {
	platform.TextInputClient
	text  []rune
	caret int
	typed func()
}

func (c *imeText) MarkedRange() (platform.TextRange, bool) { return platform.TextRange{}, false }
func (c *imeText) Selection() platform.TextSelection {
	return platform.TextSelection{Range: platform.TextRange{Start: c.caret, End: c.caret}}
}
func (c *imeText) TextForRange(r platform.TextRange) (string, platform.TextRange) {
	return string(c.text[r.Start:r.End]), r
}
func (c *imeText) ReplaceText(r *platform.TextRange, s string) {
	if r == nil {
		r = &platform.TextRange{Start: c.caret, End: c.caret}
	}
	c.text = slices.Replace(c.text, r.Start, r.End, []rune(s)...)
	c.caret = r.Start + len([]rune(s))
	if c.typed != nil {
		c.typed()
	}
}

// The 2-Set Korean input method composes without marked text by replacing
// the character before the caret, wherever the caret went since: ㄱ typed
// between 안 and 녀 made 녁녀.
func TestCaretLeavesSyllable(t *testing.T) {
	discard := discardMarkedText
	t.Cleanup(func() { discardMarkedText = discard })
	for _, c := range []struct {
		name string
		edit func(*imeText)
		want string
	}{
		{"it stays", func(*imeText) {}, "안녁"},
		{"a click moves it", func(c *imeText) { c.caret = 1 }, "안ㄱ녀"},
		{"other text comes before it", func(c *imeText) { c.text = []rune("가나") }, "가나ㄱ"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, _ := newIMEField(t, "")
			text := &imeText{text: []rune("안"), caret: 1}
			state := platform.TextInputState{Active: true, Client: text}
			composes := false
			discardMarkedText = func(id) { composes = false }
			f.s.SetTextInput(state)
			f.s.insertText("녀", nsRange{Location: nsNotFound})
			composes = true
			f.s.SetTextInput(state)
			c.edit(text)
			f.s.SetTextInput(state)
			if composes {
				f.s.insertText("녁", nsRange{Location: uint(text.caret - 1), Length: 1})
			} else {
				f.s.insertText("ㄱ", nsRange{Location: nsNotFound})
			}
			if got := string(text.text); got != c.want {
				t.Fatalf("the next key left %q, want %q", got, c.want)
			}
		})
	}
}

// An input method that passes a key on has ended its composition itself.
func TestPassedKeyEndsSyllable(t *testing.T) {
	discard := discardMarkedText
	t.Cleanup(func() { discardMarkedText = discard })
	f, _ := newIMEField(t, "")
	text := &imeText{}
	state := platform.TextInputState{Active: true, Client: text}
	f.s.SetTextInput(state)
	f.s.insertText("가", nsRange{Location: nsNotFound})
	f.s.SetTextInput(state)
	discardMarkedText = func(id) { t.Error("the input method was told to give up what it had ended") }
	send(f.s.view, "doCommandBySelector:", uintptr(sel("moveLeft:")))
	text.caret = 0
	f.s.SetTextInput(state)
}

// What is typed may move the keyboard to an element without a client, as a
// terminal is.
func TestTypingMovesTheFocus(t *testing.T) {
	f, _ := newIMEField(t, "")
	terminal := platform.TextInputState{Active: true}
	f.s.SetTextInput(platform.TextInputState{Active: true, Client: &imeText{typed: func() { f.s.SetTextInput(terminal) }}})
	f.s.insertText("가", nsRange{Location: nsNotFound})
	f.s.SetTextInput(terminal)
}
