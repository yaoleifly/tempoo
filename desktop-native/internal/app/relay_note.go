package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Alma writes to a lead's chat when its threads stop (<lead-report>) and
// to a commander's as its operation goes (<legion-op>). The agent must get
// those as a message, and its transcript has them as one the user sent; but
// the user never typed them, so they are no bubble of theirs. Each is a
// quiet pill in the middle, as a system note is (sn_note.go), named for
// what it brings, with the threads' last words under it (X: KoKoQwQ46).

// relayThread is one thread in a lead's report.
type relayThread struct {
	n     string // its number, "3"
	title string
	state string // a lead state's name (leadStateLabel)
	body  string // its last reply, what it asks, its pull request
}

// relayNote is one such message, taken apart.
type relayNote struct {
	op      bool // from an operation; otherwise a lead's report
	brief   bool // the operation's opening brief
	threads []relayThread
	body    string // an operation's words
}

const (
	relayReportOpen  = "<lead-report>"
	relayReportClose = "</lead-report>"
	relayOpOpen      = "<legion-op "
	relayOpClose     = "</legion-op>"
)

var (
	relayHeadRe  = lazyre.New(`^#(\d+) "(.*)" \([^()]*(?:\([^()]*\)[^()]*)*\) (is starting|is working|needs the user \(a permission prompt or a question\)|finished|stopped with an error|stopped|was stopped|is gone \(its chat was closed\))\.$`)
	relayCountRe = lazyre.New(`^<lead-report> (?:A thread|(\d+) threads) of yours stopped\.`)
	relayPullRe  = lazyre.New(`^PR #\d+ (?:merged|closed|draft|open)[^(]*\(https?://`)
	relayOpRe    = lazyre.New(`^<legion-op id="[^"]*">\n?`)

	relayStates = map[string]string{
		"is starting": "starting",
		"is working":  "working",
		"needs the user (a permission prompt or a question)": "needs_you",
		"finished":                      "done",
		"stopped":                       "idle",
		"stopped with an error":         "error",
		"was stopped":                   "stopped",
		"is gone (its chat was closed)": "missing",
	}

	relayNoteCache = hdcTwoGenCache[string, *relayNote]{cap: 256}
)

// relayNoteOf is the note a message is, nil for one the user wrote. The
// whole message must be Alma's: words before or after it are the user's.
func relayNoteOf(text string) *relayNote {
	t := strings.TrimSpace(text)
	if !strings.HasPrefix(t, relayReportOpen) && !strings.HasPrefix(t, relayOpOpen) {
		return nil
	}
	if n, ok := relayNoteCache.get(t); ok {
		return n
	}
	n := relayParse(t)
	relayNoteCache.put(t, n)
	return n
}

func relayParse(t string) *relayNote {
	if strings.HasPrefix(t, relayOpOpen) {
		return relayParseOp(t)
	}
	if !strings.HasSuffix(t, relayReportClose) {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(t[len(relayReportOpen):len(t)-len(relayReportClose)]), "\n")
	n := &relayNote{}
	var body []string
	flush := func() {
		if len(n.threads) > 0 {
			n.threads[len(n.threads)-1].body = relayBody(body)
		}
		body = body[:0]
	}
	// The last two lines are the count still at work and what the lead is
	// to do next: words for the lead.
	end := len(lines)
	for i := end - 1; i > 0 && i >= end-3; i-- {
		if l := lines[i]; l == "No other thread is working." || strings.HasSuffix(l, " still working.") {
			end = i
			break
		}
	}
	for i := 1; i < end; i++ {
		if lines[i-1] == "" {
			if m := relayHeadRe.FindStringSubmatch(lines[i]); m != nil {
				flush()
				n.threads = append(n.threads, relayThread{n: m[1], title: m[2], state: relayStates[m[3]]})
				continue
			}
		}
		body = append(body, lines[i])
	}
	flush()
	if len(n.threads) == 0 {
		// Another version's wording: what it says, whole.
		n.body = strings.TrimSpace(strings.Join(lines, "\n"))
	}
	return n
}

// relayBody is a thread's part of a report without the labels it carries
// for the lead.
func relayBody(lines []string) string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		switch l {
		case "Its last reply:":
			continue
		case "It asks the user:":
			l = ""
		}
		// Alma's own line on the pull request, not a part of a list that
		// ends the reply.
		if relayPullRe.MatchString(l) {
			out = append(out, "")
		}
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// relayParseOp takes one or more operation messages sent together.
func relayParseOp(t string) *relayNote {
	n := &relayNote{op: true}
	var parts []string
	for t != "" {
		open := relayOpRe.FindString(t)
		if open == "" {
			return nil
		}
		in, rest, ok := strings.Cut(t[len(open):], relayOpClose)
		if !ok {
			return nil
		}
		if in = strings.TrimSpace(in); in != "" {
			parts = append(parts, in)
		}
		t = strings.TrimSpace(rest)
	}
	n.body = strings.Join(parts, "\n\n")
	n.brief = strings.HasPrefix(n.body, "You command the squad ")
	return n
}

// title is what the pill says.
func (n *relayNote) title() string {
	switch {
	case n.brief:
		return i18n.T("legion.note.brief", "Operation brief")
	case n.op:
		return i18n.T("legion.note.update", "Operation update")
	case len(n.threads) == 1:
		return n.threads[0].title + " · " + leadStateLabel(n.threads[0].state)
	case len(n.threads) > 1:
		return hdcPlural("lead.note.threads", "{{count}} thread reported", "{{count}} threads reported", len(n.threads))
	}
	return i18n.T("lead.note.report", "Thread report")
}

// relayShown is a sent message as a list names it: a note by its title.
func relayShown(text string) string {
	if n := relayNoteOf(text); n != nil {
		return n.title()
	}
	if t := relayCutTitle(text); t != "" {
		return t
	}
	return text
}

// relayCutTitle is the title of a note whose end is missing: the server
// lists the messages of a chat's rail by their first 400 characters. ""
// for anything else.
func relayCutTitle(text string) string {
	t := strings.TrimSpace(text)
	if open := relayOpRe.FindString(t); open != "" && !strings.Contains(t, relayOpClose) {
		n := relayNote{op: true, brief: strings.HasPrefix(strings.TrimSpace(t[len(open):]), "You command the squad ")}
		return n.title()
	}
	m := relayCountRe.FindStringSubmatch(t)
	if m == nil || strings.Contains(t, relayReportClose) {
		return ""
	}
	n := relayNote{}
	if m[1] != "" {
		c, _ := strconv.Atoi(m[1])
		n.threads = make([]relayThread, min(c, 999))
	} else if l := strings.SplitN(t, "\n", 4); len(l) > 2 {
		if h := relayHeadRe.FindStringSubmatch(l[2]); h != nil {
			n.threads = []relayThread{{n: h[1], title: h[2], state: relayStates[h[3]]}}
		}
	}
	return n.title()
}

// relayUserNote is the note an Alma chat's user message is, nil for one
// with anything of the user's own (words, a file, a voice note).
func relayUserNote(m *api.Message) *relayNote {
	if _, ok := m.Voice(); ok {
		return nil
	}
	var n *relayNote
	for k := range m.Message.Parts {
		pt := &m.Message.Parts[k]
		switch pt.Type {
		case "file":
			return nil
		case "text":
			if strings.TrimSpace(pt.Text) == "" {
				continue
			}
			if n != nil {
				return nil
			}
			if n = relayNoteOf(pt.Text); n == nil {
				return nil
			}
		}
	}
	return n
}

// relayNoteRow is the pill, centred in the column, and its card.
func (a *App) relayNoteRow(c *ui.Context, p *theme.Palette, key string, n *relayNote) {
	id := "relay:" + key
	s := a.msgTools()
	open := s.open[id]
	title := n.title()
	icon := leadIcMark
	if n.op {
		icon = lgIFlag
	}
	ui.Column(c.Key(id)).FillWidth().AlignItems(ui.Center).Children(func() {
		b := ui.ButtonBase(c.Key("pill")).Height(28).MaxWidthPercent(100).Padding(0, 13).Gap(9.75).AlignItems(ui.Center).Radius(999).
			Border(1, p.Border.Alpha(.5)).Label(title).Expanded(open)
		bg := p.Muted.Alpha(.5)
		if b.Hovered() {
			bg = p.Muted
		}
		b.Background(bg).Transition(colorFade(hoverDuration))
		if b.Clicked() {
			s.open[id] = !open
		}
		b.Children(func() {
			ui.Row(c).Gap(4.875).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
				ui.Icon(c, icon).Size(11, 11).Shrink(0).TextColor(p.MutedForeground)
				ui.Text(c, title).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).Unselectable()
			})
			ic := ui.Icon(c, msgIcChevronDown).Size(9.75, 9.75).Shrink(0).TextColor(p.MutedForeground)
			ic.Rotate(180 * ic.AnimateWith("rot", boolf(open), hoverDuration, twDefault))
		})
		ui.Column(c.Key("card")).AlignSelf(ui.Stretch).Children(func() {
			a.msgCollapse(c, id, open, func() {
				ui.Row(c).Justify(ui.Center).Children(func() {
					ui.Column(c).Margin(6.5, 0, 0, 0).FillWidth().MaxWidth(546).Radius(8.125).Clip().
						Border(1, p.Border.Alpha(.5)).Background(p.Muted.Alpha(.2)).Children(func() {
						ui.Scroll(c.Key("scroll")).MaxHeight(338).FillWidth().Children(func() {
							ui.Column(c).FillWidth().Padding(11.375, 14.625).Gap(14.625).Children(func() {
								a.relayNoteBody(c, p, n)
							})
						})
					})
				})
			})
		})
	})
}

func (a *App) relayNoteBody(c *ui.Context, p *theme.Palette, n *relayNote) {
	md := a.hdcMarkdown(p) // think: muted, a size down, it is not the chat's own talk
	if len(n.threads) == 0 {
		markdown.View(c, hdcLinkedMarkdown(n.body), &md.relayOp)
		return
	}
	for i := range n.threads {
		t := &n.threads[i]
		ui.Column(c.Key("t" + strconv.Itoa(i))).FillWidth().Gap(4.875).Children(func() {
			if len(n.threads) > 1 || t.body == "" {
				ui.Row(c.Key("head")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, t.title).Grow(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).SingleLine().Ellipsis("…")
					ui.Text(c, leadStateLabel(t.state)).Shrink(0).FontSize(textXs).LineHeight(lhSm).TextColor(p.MutedForeground).NoWrap()
				})
			}
			if t.body != "" {
				markdown.View(c, t.body, &md.think) // an agent's reply is Markdown
			}
		})
	}
}
