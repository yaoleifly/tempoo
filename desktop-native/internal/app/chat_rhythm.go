package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// One rhythm for everything a chat shows: Alma's own replies (messages_*)
// and the agents' (hdc_*). A reply is a stack of blocks: text, a run of
// steps, a picture, a file, a chart, a card, the Worked for line. The stack
// owns the space between them, and a block brings no margin of its own, so
// any two neighbours stand equally far apart whatever they are. A block that
// adds its own margin is what made one gap 15px and the next 33.
//
// Whole points, so that lines stay sharp on a screen of one pixel a point.
const (
	chatTight   = 4  // between the lines of one thing: a caption and its picture, a message and its toolbar
	chatStep    = 6  // between the rows of an opened run of steps
	chatStepEnd = 3  // under the last of those rows
	chatBlock   = 12 // between two blocks of a reply, inside its text as well (msgProseBlockGap)
	chatLine    = 23 // a line that opens something (steps, thinking): as tall as a line of the reply
	chatInset   = 13 // from the row's left edge to the text; the row's right edge is the reply's, the bubble's and the composer's
	chatToolbar = iconBtn
	chatBoxY    = 7  // inside the box of a step's command, code or output, above and below
	chatBoxX    = 10 // and at its sides
	chatBubbleR = 13 // the corner of cards and framed pages in a reply

	// A turn ends with its toolbar, which is only there under the pointer.
	// What is left between two turns is chatTight + chatToolbar + chatBlock.
	chatTurnGap = chatTight + chatToolbar + chatBlock
)

// chatHeadExtra is what a text that opens with a heading adds above itself
// when another block comes before it, so that the heading stands off as far
// as it does inside a text.
const chatHeadExtra = msgProseHeadTop*msgProseSize - chatBlock

// chatHeadPad is chatHeadExtra for a text that opens with a heading.
func chatHeadPad(text string) float32 {
	s := strings.TrimLeft(text, " \n\r\t")
	n := 0
	for n < len(s) && s[n] == '#' {
		n++
	}
	if n >= 1 && n <= 6 && n < len(s) && (s[n] == ' ' || s[n] == '\t') {
		return chatHeadExtra
	}
	return 0
}

// hdcHeadedGroups are the groups of an agent's chat, by their first item,
// whose text opens with a heading and has another block of the turn above it.
func hdcHeadedGroups(groups [][]herdr.ChatItem) map[string]bool {
	var headed map[string]bool
	for i, g := range groups {
		if len(g) == 0 || g[0].Kind != herdr.KindAssistant || chatHeadPad(g[0].Text) == 0 {
			continue
		}
		// The first of a page has the older ones above it, so that it
		// keeps its height when they come in.
		if i > 0 && groups[i-1][0].Kind == herdr.KindUser {
			continue
		}
		if headed == nil {
			headed = map[string]bool{}
		}
		headed[g[0].ID] = true
	}
	return headed
}

// chatPartGap is the space above a part drawn inside a user's bubble, which
// stacks its parts itself. In a reply the stack makes the space.
func chatPartGap(m *api.Message) float32 {
	if m != nil && m.Role() == "user" {
		return 6.5
	}
	return 0
}

// msgToolSection is one part of an opened step, its arguments or its result:
// a label over what it names. It starts where the step's own line does; the
// detail stacks its sections chatStep apart.
func msgToolSection(c *ui.Context) ui.Element {
	return ui.Column(c).Gap(chatTight)
}

// msgToolBox is the one box a step's command, code or output stands in.
func msgToolBox(c *ui.Context, p *theme.Palette) ui.Element {
	return ui.Column(c).Radius(radiusMd).Border(1, p.Border.Alpha(.6)).Background(p.Muted.Alpha(.3)).Clip()
}
