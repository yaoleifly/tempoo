package herdr

// What a key press on a pane's screen sends to the pane, so the screen
// takes the keyboard as a terminal window would. A port of origin
// src/lib/herdr/terminalKeys.ts. Keys herdr knows go by name, so herdr
// encodes them for the program's own modes (application cursor keys, the
// kitty protocol); the ones it has no name for (Home, End, Page Up/Down,
// Delete, Insert) go as the bytes xterm sends.

import (
	"strconv"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// TerminalInput is what a key sends: keys by name, or text.
type TerminalInput struct {
	Keys []string
	Text string
}

// KeyPress is a key event in the DOM's terms: Key is KeyboardEvent.key for
// the named keys ("Enter", "ArrowLeft", "F5"), Code its physical key
// ("KeyA", "Digit1", "Minus").
type KeyPress struct {
	Key, Code              string
	Meta, Ctrl, Alt, Shift bool
}

var namedKeys = map[string]string{
	"Enter":      "enter",
	"Tab":        "tab",
	"Escape":     "esc",
	"Backspace":  "backspace",
	"ArrowUp":    "up",
	"ArrowDown":  "down",
	"ArrowLeft":  "left",
	"ArrowRight": "right",
}

// xterm's sequences: a final for CSI 1;m <final>, a number for CSI n;m ~.
var xtermFinal = map[string]string{"Home": "H", "End": "F"}
var xtermNum = map[string]int{"Insert": 2, "Delete": 3, "PageUp": 5, "PageDown": 6}

var codeChars = map[string]string{
	"Space":        "space",
	"Minus":        "-",
	"Equal":        "=",
	"BracketLeft":  "[",
	"BracketRight": "]",
	"Backslash":    "\\",
	"Semicolon":    ";",
	"Quote":        "'",
	"Comma":        ",",
	"Period":       ".",
	"Slash":        "/",
	"Backquote":    "`",
}

var fKey = lazyre.New(`^F([1-9]|1[0-2])$`)
var codeKey = lazyre.New(`^(?:Key([A-Z])|Digit([0-9]))$`)

// TerminalKeyInput is what the key press sends, or nil to leave it to the
// view: plain typing arrives as text (input methods included), and ⌘ is
// the app's, but for the line-editing moves a Mac terminal gives it.
func TerminalKeyInput(e KeyPress) *TerminalInput {
	if e.Meta {
		if e.Ctrl || e.Alt {
			return nil
		}
		switch e.Key {
		case "ArrowLeft":
			return &TerminalInput{Keys: []string{"ctrl+a"}}
		case "ArrowRight":
			return &TerminalInput{Keys: []string{"ctrl+e"}}
		case "Backspace":
			return &TerminalInput{Keys: []string{"ctrl+u"}}
		}
		return nil
	}
	m := 1
	if e.Shift {
		m++
	}
	if e.Alt {
		m += 2
	}
	if e.Ctrl {
		m += 4
	}
	if f, ok := xtermFinal[e.Key]; ok {
		if m > 1 {
			return &TerminalInput{Text: "\x1b[1;" + strconv.Itoa(m) + f}
		}
		return &TerminalInput{Text: "\x1b[" + f}
	}
	if n, ok := xtermNum[e.Key]; ok {
		if m > 1 {
			return &TerminalInput{Text: "\x1b[" + strconv.Itoa(n) + ";" + strconv.Itoa(m) + "~"}
		}
		return &TerminalInput{Text: "\x1b[" + strconv.Itoa(n) + "~"}
	}
	var ms []string
	if e.Ctrl {
		ms = append(ms, "ctrl")
	}
	if e.Alt {
		ms = append(ms, "alt")
	}
	if e.Shift {
		ms = append(ms, "shift")
	}
	mods := strings.Join(ms, "+")
	named, ok := namedKeys[e.Key]
	if !ok && fKey.MatchString(e.Key) {
		named, ok = strings.ToLower(e.Key), true
	}
	if ok {
		if mods != "" {
			return &TerminalInput{Keys: []string{mods + "+" + named}}
		}
		return &TerminalInput{Keys: []string{named}}
	}
	// Typing, unless ⌃ or ⌥ (as Meta, the way terminal users set it) makes
	// it a key.
	if !e.Ctrl && !e.Alt {
		return nil
	}
	key := ""
	if sm := codeKey.FindStringSubmatch(e.Code); sm != nil {
		key = strings.ToLower(sm[1] + sm[2])
	} else {
		key = codeChars[e.Code]
	}
	if key == "" {
		return nil
	}
	return &TerminalInput{Keys: []string{mods + "+" + key}}
}

// PastedText is pasted text as a terminal pastes it: line breaks as
// Return, and more than one line bracketed, so a shell or an agent takes it
// whole instead of running it line by line.
func PastedText(text string) string {
	t := strings.ReplaceAll(text, "\r\n", "\r")
	t = strings.ReplaceAll(t, "\n", "\r")
	if strings.Contains(t, "\r") {
		return "\x1b[200~" + t + "\x1b[201~"
	}
	return t
}

// WheelGoesToApp says whether the wheel belongs to the app in the pane
// rather than to the view. Claude Code's full-screen renderer keeps no lines
// above the screen for herdr: it scrolls its own transcript on the mouse
// wheel, as herdr's window passes it on. pi's full-screen mode (its default)
// is the same, and omp's full-screen pages (/changelog, the selectors) too;
// without the wheel their conversations could not be scrolled back. An app
// that tracks no mouse drops the report, as omp's inline prompt does.
func WheelGoesToApp(agent string, scrollback *int) bool {
	switch agent {
	case "claude", "pi", "omp":
		return scrollback != nil && *scrollback == 0
	}
	return false
}

// WheelNotchPx is the pixels of wheel that make one notch sent to the app.
const WheelNotchPx = 40

// WheelInput is wheel notches as a terminal reports them to an app that
// tracks the mouse (SGR encoding, at the screen's top-left cell): up for a
// negative count.
func WheelInput(notches int) string {
	one := "\x1b[<65;1;1M"
	if notches < 0 {
		one = "\x1b[<64;1;1M"
	}
	n := notches
	if n < 0 {
		n = -n
	}
	return strings.Repeat(one, min(n, 10))
}
