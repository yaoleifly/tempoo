package chromelive

import (
	"strings"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// CDP's modifier bits.
const (
	modAlt   = 1
	modCtrl  = 2
	modMeta  = 4
	modShift = 8
)

// chordCommands is CHORD_COMMANDS: Chrome's editing commands for the
// shortcuts a page never sees as keys (a dispatched ⌘A is only a key
// event; the selection needs selectAll).
var chordCommands = map[string][]string{
	"a":                {"selectAll"},
	"c":                {"copy"},
	"x":                {"cut"},
	"v":                {"paste"},
	"z":                {"undo"},
	"shift+z":          {"redo"},
	"ArrowLeft":        {"moveToBeginningOfLine"},
	"ArrowRight":       {"moveToEndOfLine"},
	"shift+ArrowLeft":  {"moveToBeginningOfLineAndModifySelection"},
	"shift+ArrowRight": {"moveToEndOfLineAndModifySelection"},
	"Backspace":        {"deleteToBeginningOfLine"},
}

// jsLen is a string's JavaScript length (UTF-16 units).
func jsLen(s string) int { return len(utf16.Encode([]rune(s))) }

// chord is chordOf's answer.
type chord struct {
	key       string
	modifiers int
	commands  []string
}

// chordOf is chrome-live.ts chordOf: "cmd+shift+z" → the key, CDP's
// modifier bits and editing commands; a bare key ("Enter", "a") has none.
func chordOf(s string) chord {
	parts := []string{s}
	if jsLen(s) > 1 {
		parts = strings.Split(s, "+")
	}
	// "+" itself, or a chord ending in it ("cmd++").
	key := parts[len(parts)-1]
	parts = parts[:len(parts)-1]
	if key == "" {
		key = "+"
	}
	mods := 0
	for _, p := range parts {
		switch strings.ToLower(p) {
		case "cmd", "meta":
			mods |= modMeta
		case "ctrl", "control":
			mods |= modCtrl
		case "alt", "opt", "option":
			mods |= modAlt
		case "shift":
			mods |= modShift
		}
	}
	k := key
	if jsLen(key) == 1 {
		k = strings.ToLower(key)
	}
	var commands []string
	if mods&(modMeta|modCtrl) != 0 && mods&modAlt == 0 {
		name := k
		if mods&modShift != 0 {
			name = "shift+" + k
		}
		commands = chordCommands[name]
	}
	if jsLen(key) == 1 && mods&^modShift != 0 {
		key = strings.ToLower(key)
	}
	return chord{key: key, modifiers: mods, commands: commands}
}

// keyFields is keyInfo's answer.
type keyFields struct {
	key, code string
	vk        int
	text      string // "": none
}

var namedKeys = map[string]keyFields{
	// Enter carries a character: a keyDown without text never produces the
	// keypress that submits a form.
	"Enter":      {"Enter", "Enter", 13, "\r"},
	"Tab":        {"Tab", "Tab", 9, ""},
	"Escape":     {"Escape", "Escape", 27, ""},
	"Backspace":  {"Backspace", "Backspace", 8, ""},
	"Delete":     {"Delete", "Delete", 46, ""},
	"ArrowUp":    {"ArrowUp", "ArrowUp", 38, ""},
	"ArrowDown":  {"ArrowDown", "ArrowDown", 40, ""},
	"ArrowLeft":  {"ArrowLeft", "ArrowLeft", 37, ""},
	"ArrowRight": {"ArrowRight", "ArrowRight", 39, ""},
	"Home":       {"Home", "Home", 36, ""},
	"End":        {"End", "End", 35, ""},
	"PageUp":     {"PageUp", "PageUp", 33, ""},
	"PageDown":   {"PageDown", "PageDown", 34, ""},
	"Space":      {" ", "Space", 32, " "},
}

// keyInfo is iabManager.ts keyInfo: a key name as CDP's
// Input.dispatchKeyEvent fields.
func keyInfo(key string) keyFields {
	if f, ok := namedKeys[key]; ok {
		return f
	}
	if jsLen(key) == 1 {
		up := strings.ToUpper(key)
		code := ""
		switch {
		case up >= "A" && up <= "Z":
			code = "Key" + up
		case key >= "0" && key <= "9":
			code = "Digit" + key
		}
		return keyFields{key: key, code: code, vk: int(utf16.Encode([]rune(up))[0]), text: key}
	}
	return keyFields{key: key}
}

var (
	schemeRe    = lazyre.New(`(?i)^[a-z][a-z0-9+.-]*:`)
	localhostRe = lazyre.New(`(?i)^localhost(:\d+)?(/|$)`)
	hostRe      = lazyre.New(`^[\w-]+(\.[\w-]+)+(:\d+)?(/|$)`)
	ipRe        = lazyre.New(`^\d{1,3}(\.\d{1,3}){3}(:\d+)?(/|$)`)
)

// resolveTypedAddress is iab-live.ts resolveTypedAddress: what was typed
// in the address bar as a URL, a search when it is not one.
func resolveTypedAddress(raw string) string {
	s := jsonx.TrimJS(raw)
	if s == "" {
		return "about:blank"
	}
	if schemeRe.MatchString(s) {
		return s
	}
	if strings.IndexFunc(s, jsonx.IsJSSpace) < 0 && (localhostRe.MatchString(s) || hostRe.MatchString(s) || ipRe.MatchString(s)) {
		return "https://" + s
	}
	return "https://www.google.com/search?q=" + encodeURIComponent(s)
}

// encodeURIComponent is JS encodeURIComponent over valid UTF-8.
func encodeURIComponent(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || strings.IndexByte("-_.!~*'()", ch) >= 0 {
			b.WriteByte(ch)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[ch>>4])
		b.WriteByte(hex[ch&15])
	}
	return b.String()
}
