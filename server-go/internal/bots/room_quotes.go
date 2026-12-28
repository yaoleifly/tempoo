package bots

import (
	"fmt"
	"slices"
	"strings"
)

// RoomQuote is an earlier message a room message replies to, or quotes a
// passage of. Without it "what?" under Designer's message reached every
// member as a bare "what?".
type RoomQuote struct {
	ID string // the quoted message
	// Kind, BotID, Name and Slug are its author, as in RoomLine; Kind is
	// "" when that message is gone.
	Kind  string
	BotID string
	Name  string
	Slug  string
	Text  string // the passage, on one line ("" = the message has no text)
	Note  string // what the sender wrote under this passage
}

// roomQuoteWidth is how much of a quoted passage the one-line forms show.
const roomQuoteWidth = 120

// roomLineLabelFor is roomLineLabel with botID's own lines marked "— you".
func roomLineLabelFor(l RoomLine, botID string) string {
	label := roomLineLabel(l)
	if l.Kind == "bot" && botID != "" && l.BotID == botID {
		label += " — you"
	}
	return label
}

// label is who wrote the quoted message, botID's own marked "— you".
func (q RoomQuote) label(botID string) string {
	if q.Kind == "" {
		return "an earlier message"
	}
	return roomLineLabelFor(RoomLine{Kind: q.Kind, BotID: q.BotID, Name: q.Name, Slug: q.Slug}, botID)
}

func (q RoomQuote) passage() string {
	if q.Text == "" {
		return "(no text — an attachment or tool output)"
	}
	return q.Text
}

// roomLineFull is a room message as a lane reads it: its author, whose
// message it replies to, the quoted passage on a "> " line, then the text.
func roomLineFull(l RoomLine, botID string, maxLen int) string {
	t := l.Text
	if r := []rune(t); len(r) > maxLen {
		t = string(r[:maxLen]) + "…"
	}
	label := roomLineLabelFor(l, botID)
	if len(l.Quotes) == 0 {
		return fmt.Sprintf("[%s]: %s", label, t)
	}
	var b strings.Builder
	one := len(l.Quotes) == 1
	if one {
		fmt.Fprintf(&b, "[%s, replying to %s]:\n", label, l.Quotes[0].label(botID))
	} else {
		fmt.Fprintf(&b, "[%s, quoting %d passages]:\n", label, len(l.Quotes))
	}
	for i, q := range l.Quotes {
		if one {
			fmt.Fprintf(&b, "> %s\n", q.passage())
		} else {
			fmt.Fprintf(&b, "> %d. %s: %s\n", i+1, q.label(botID), q.passage())
		}
		// Notes that are all there is to a message are its text too.
		if q.Note != "" && !strings.Contains(l.Text, q.Note) {
			fmt.Fprintf(&b, "(on this passage: %s)\n", q.Note)
		}
	}
	b.WriteString(t)
	return b.String()
}

// roomLineBrief is the author of a one-line form, with what the message
// replies to: `Owner (User), replying to Designer (@designer) "…"`.
func roomLineBrief(l RoomLine, botID string) string {
	label := roomLineLabel(l)
	if len(l.Quotes) == 0 {
		return label
	}
	var qs []string
	for _, q := range l.Quotes {
		t := strings.Join(strings.Fields(q.passage()), " ")
		if r := []rune(t); len(r) > roomQuoteWidth {
			t = string(r[:roomQuoteWidth]) + "…"
		}
		qs = append(qs, q.label(botID)+` "`+t+`"`)
	}
	return label + ", replying to " + strings.Join(qs, " and ")
}

// roomQuotedBots is the members whose messages l replies to.
func roomQuotedBots(l RoomLine, members []BotProfile) []BotProfile {
	var out []BotProfile
	for _, m := range members {
		if slices.ContainsFunc(l.Quotes, func(q RoomQuote) bool { return q.Kind == "bot" && q.BotID == m.ID }) {
			out = append(out, m)
		}
	}
	return out
}
