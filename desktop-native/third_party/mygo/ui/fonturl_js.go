//go:build js

package ui

import "github.com/egoist/mygo/internal/text"

// RegisterFontURL adds a TrueType or OpenType font at url, that the browser
// fetches the first time text uses Font(family) at about weight (400
// regular, 700 bold). Text draws with the next of its families until then;
// loaded, called off the UI's goroutine, should have the windows draw again
// (alma patch).
func RegisterFontURL(url, family string, weight int, loaded func()) error {
	return text.Shared().RegisterFontURL(url, family, weight, loaded)
}
