package app

import (
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// ConversationTimeline's toPreview: flatten a turn's text into one clean
// flow for the hover card, dropping the markdown scaffolding (fences,
// inline-code backticks, link syntax, heading/quote/list markers,
// emphasis). Runs only when the turns are rebuilt, never per frame.

const rgTlPreviewCap = 2000 // PREVIEW_INPUT_CAP

var rgTlQuoteTag = lazyre.New(`</?quote\b[^>]*>`)

var rgTlPreviewSteps = []struct {
	re  *lazyre.Regexp
	rep string
}{
	{lazyre.New("(?s)```.*?```"), " "},            // fenced code blocks
	{lazyre.New("`([^`]+)`"), "$1"},               // inline code
	{lazyre.New(`!?\[([^\]]*)\]\([^)]*\)`), "$1"}, // links / images
	{lazyre.New(`(?m)^#{1,6}\s+`), ""},            // headings
	{lazyre.New(`(?m)^\s*>\s?`), ""},              // blockquotes
	{lazyre.New(`(?m)^\s*[-*+]\s+`), ""},          // bullet lists
	{lazyre.New(`(?m)^\s*\d+\.\s+`), ""},          // numbered lists
	{lazyre.New(`[*_~]{1,3}`), ""},                // emphasis markers
	{lazyre.New("```+\\w*"), " "},                 // fence left open by the cap
}

// rgTlPreview is toPreview, then capped at max bytes on a rune boundary
// (the card clamps to 2–3 lines anyway).
func rgTlPreview(s string, max int) string {
	// What the bubble hides the card hides (after T3Code #38250): a
	// reminder or a picked element is markup there, not the turn's words;
	// a quote's passage stays, as its words. Cut wider first so a block
	// the cap would split still closes.
	if len(s) > 4*rgTlPreviewCap {
		s = rgTlCut(s, 4*rgTlPreviewCap)
	}
	if strings.IndexByte(s, '<') >= 0 {
		for _, re := range []*lazyre.Regexp{n3aReAppshot, n3aRePicked, n3aReReminder, n3aReThink} {
			s = re.ReplaceAllString(s, " ")
		}
		s = rgTlQuoteTag.ReplaceAllString(s, " ")
	}
	if len(s) > rgTlPreviewCap {
		s = rgTlCut(s, rgTlPreviewCap)
	}
	for _, st := range rgTlPreviewSteps {
		s = st.re.ReplaceAllString(s, st.rep)
	}
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > max {
		s = rgTlCut(s, max)
	}
	return s
}

func rgTlCut(s string, n int) string {
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// rgTlCardText is the card's title and body: a turn without a prompt
// shows its reply as the title, and an empty one reads "Message".
func rgTlCardText(t *cvTurn) {
	if t.card {
		return
	}
	t.card = true
	body := rgTlPreview(t.body, cvTlPreview)
	if strings.TrimSpace(t.title) == "" {
		t.title, t.body = body, ""
	} else {
		t.title, t.body = rgTlPreview(t.title, cvTlPreview), body
	}
	if t.title == "" {
		t.title = "Message"
	}
}

// rgTlInputLead: Chat.tsx ends the rail's band at paneHeight - inputHeight
// - 12, and its input container starts 16 DIP above the native list pane's
// bottom (measured: Electron's track centre sits 8 DIP higher at 1280x800).
const rgTlInputLead = 16
