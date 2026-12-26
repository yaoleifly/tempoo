// Package xmas is the Christmas egg's marker: the prompt (turnprompt) asks
// the model to begin a greeting's reply with it, and the clients draw a
// stocking there and let it snow.
//
// It is an HTML tag because clients from before 2026-12-24 that know no
// marker drop a <span> when they draw Markdown, in a chat and in a bot's
// bubble alike; the older "<--Christmas-->" showed on a phone as typed.
package xmas

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Marker is what the model is asked to write.
const Marker = "<span christmas>"

var re = lazyre.New(`(?i)<span\s+christmas\s*/?>(?:\s*</span>)?|<!?--\s*christmas\s*-->`)

// Strip is text without the marker, for what is read as plain words: a
// notification, another bot's transcript.
func Strip(text string) string {
	if !strings.Contains(text, "hristmas") {
		return text
	}
	return re.ReplaceAllString(text, "")
}
