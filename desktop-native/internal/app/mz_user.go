package app

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// mzURefScheme is a user bubble's inline reference chip in its markdown:
// mz-uref:<n>:<state>:<message>|<alma uri>, the state with the sides that
// touch text (src_chipgap.go) after its letter.
const mzURefScheme = "mz-uref:"

// mzUserMD is the user bubble's markdown options and its text cache.
type mzUserMD struct {
	o                markdown.Options
	ready, dark, dol bool
	x2gen            int // x2_codetheme.go: a base46 change rebuilds
	lh               float32
	texts            map[string]*mzText
	labels           map[string]string
}

// mzUserBubble is MessageContent for a user message: one bubble (flex
// flex-col overflow-clip rounded-[24px_4px_24px_24px] px-4 py-3
// bg-[var(--chat-user-bg)] max-w-80%) holding its parts in order, the
// text first as markdown with its inline chips, sent quote and system
// notes, then its attachments below it. It returns the text Copy writes
// ("" when the bubble drew system reminders: mxCopyText falls back).
func (a *App) mzUserBubble(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message) string {
	full := messageText(m)
	q, rest := msgParseQuote(full)
	rest = msgStripHidden(rest)
	var txt string
	switch {
	case strings.Contains(full, "<system-reminder>"):
	case q != nil:
		txt = rest
	default:
		txt = msgStripHidden(full)
	}
	voice, hasVoice := m.Voice() // vc_voice.go
	draws := hasVoice
	for k := range m.Message.Parts {
		pt := &m.Message.Parts[k]
		if pt.Type == "file" || pt.Type == "text" && strings.TrimSpace(msgStripHidden(pt.Text)) != "" {
			draws = true
			break
		}
	}
	if !draws {
		return txt
	}
	if n := relayUserNote(m); n != nil { // relay_note.go: a lead's report, an operation's word
		ui.Column(c).AlignSelf(ui.Stretch).Padding(13, 13, 0, 13).Children(func() { a.relayNoteRow(c, p, m.ID, n) })
		return txt
	}
	if notes := snNoteBodies(m); len(notes) > 0 { // sn_note.go: notes alone are pills, no bubble
		a.snNotes(c, p, m, notes)
		return txt
	}
	// ux24_filecards.go: attachments alone stand without a bubble.
	cites := ctUserCites(m) // ct_cite.go
	bare := !hasVoice && q == nil && len(cites) == 0 && ux24AttachOnly(m)
	var bubble ui.Element
	if bare {
		bubble = a.mpUserBubble(c, m, ui.Column(c).AlignItems(ui.End).TextColor(p.Foreground).MaxWidthPercent(80))
	} else {
		bubble = a.mpUserBubble(c, m, ui.Column(c).Padding(9.75, 13).Radius(24, 4, 24, 24).Background(p.ChatUserBg).TextColor(p.ChatUserFg).
			MaxWidthPercent(80).Clip()) // mp_messages.go: floatIn
		w3Bubble(bubble, p) // w3_retro.go
	}
	// The notes were the turn's text (ctNotesText): they show under
	// their cards instead.
	notesOnly := ctHasNotes(cites) && strings.TrimSpace(msgStripHidden(txt)) == ctNotesText(cites)
	bubble.Children(func() {
		for i, cite := range cites {
			key := "ct-cite"
			if i > 0 {
				key += "-" + strconv.Itoa(i)
			}
			card := a.ctCard(c, p, ts, key, cite, w3UserFg(p))
			last := i == len(cites)-1 && (notesOnly || strings.TrimSpace(txt) == "") && !hasVoice
			if cite.Note != "" {
				// The reply to this passage, right under it (Discord: 一个喷嚏是思念).
				card.Margin(0, 0, 3.25, 0)
				nt := ui.Text(c.Key(key+":note"), cite.Note).FontSize(textSm).LineHeight(lhSm).TextColor(w3UserFg(p)).
					Selectable().FillWidth().TextAlign(ui.Start)
				if !last {
					nt.Margin(0, 0, 9.75, 0)
				}
			} else if !last {
				card.Margin(0, 0, 6.5, 0)
			}
		}
		if hasVoice {
			// The voice note: its capsule, the transcript under it in
			a.vcCapsule(c, p, m, voice, true)
			if t := strings.TrimSpace(txt); t != "" {
				ui.Text(c.Key("vc:t"), t).FontSize(textSm).LineHeight(lhSm).TextColor(w3UserFg(p).Alpha(.72)).Margin(6.5, 0, 0, 0)
			}
		}
		for k := range m.Message.Parts {
			pt := &m.Message.Parts[k]
			switch pt.Type {
			case "text":
				if hasVoice || notesOnly {
					break
				}
				if path, ok := mzAttachedPath(pt.Text); ok {
					a.mzUserPathChip(c.Key(fmt.Sprint(m.ID, ":p", k)), p, path)
				} else {
					a.mzUserTextPart(c.Key(fmt.Sprint(m.ID, ":t", k)), p, m, k, pt.Text)
				}
			case "file":
				a.msgFilePart(c, p, ts, m, k)
			}
		}
		if !bare {
			a.mpUserSheen(c, m, bubble) // mp_messages.go
		}
	})
	return txt
}

// mzAttachedPath is a text part that is one absolute file path and
// nothing else: what cmpParts (buildMessageContentParts) sends for a
// pasted, dropped or picked non-image file, so the model reads it from
// disk. The bubble shows it as the composer's chip did (a file card, by
// name) instead of the raw path; the part itself is unchanged.
func mzAttachedPath(text string) (string, bool) {
	t := strings.TrimSpace(text)
	if t == "" || strings.ContainsAny(t, "\n\r\t<>\"*?|`") || strings.Contains(t, "://") {
		return "", false
	}
	var rest string
	switch {
	case strings.HasPrefix(t, `\\`): // UNC
		rest = t[2:]
	case strings.HasPrefix(t, "/"):
		rest = t[1:]
	case len(t) > 3 && (t[0]|0x20) >= 'a' && (t[0]|0x20) <= 'z' && t[1] == ':' && (t[2] == '\\' || t[2] == '/'):
		rest = t[3:]
	default:
		return "", false
	}
	// A folder under the root and a file name: "/" or "/compact" is no
	// attachment, and neither is a directory ("/usr/local/").
	if !strings.ContainsAny(rest, `/\`) || strings.HasSuffix(t, "/") || strings.HasSuffix(t, `\`) {
		return "", false
	}
	name := msgBasename(t)
	if name == "" || strings.TrimSpace(name) != name {
		return "", false
	}
	// A space-free path is a path; one with spaces ("…/My Report.pdf")
	// needs an extension, so a sentence that opens with a path stays text.
	if strings.Contains(t, " ") {
		if e := msgExt(t); e == "" || strings.Contains(e, " ") {
			return "", false
		}
	}
	return t, true
}

// mzUserPathChip is the sent attachment as msgFilePart's file card: the
// kind's icon and the file's name, the full path as its tooltip; a click
// previews it in the sidebar, else opens it in the system's app, as the
// composer chip does.
func (a *App) mzUserPathChip(c *ui.Context, p *theme.Palette, path string) {
	name := msgBasename(path)
	card := ui.Row(c).Margin(6.5, 0, 0, 0).Padding(9.75).Gap(9.75).AlignItems(ui.Center).Radius(radiusXl).
		Border(1, p.Border).MaxWidth(312).AlignSelf(ui.Start).Cursor(ui.CursorPointer).Tooltip(path)
	if card.Clicked() {
		a.w4OpenDocChip(path) // w4_open.go
	}
	a.ux59DragFile(card, path) // ux59_dragout.go: into Finder / Explorer as the file
	bg := p.Muted.Alpha(.3)
	if card.Hovered() {
		bg = p.Muted.Alpha(.6)
	}
	card.Background(bg).Transition(colorFade(hoverDuration)).Children(func() {
		ui.Box(c).Padding(6.5).Radius(3.25).Background(p.Background.Alpha(.5)).Children(func() {
			ui.Icon(c, msgFileIcon(msgFileKind(name))).Size(16.25, 16.25)
		})
		ux24CardText(c, p, name, ux24FileMeta(name, ux24PathSize(path)), false) // ux24_filecards.go
	})
}

// mzUserTextPart is one text part as ChatMessageCard renders it: its
// leading <quote> as UserMessageQuote, then (Appshot and picked-element
// blocks hidden) its system reminders as notes, picked-element cards or
// the image edit card, the rest as markdown.
func (a *App) mzUserTextPart(c *ui.Context, p *theme.Palette, m *api.Message, k int, text string) {
	full := text
	text, cut := msgCapText(text) // msg_huge.go: its start, the rest as a file
	if cut {
		defer func() {
			a.msgHugeNote(c, p, w3UserFg(p).Alpha(.72), m.ID+"-u"+strconv.Itoa(k), text, full)
		}()
	}
	q, rest := msgParseQuote(text)
	rest = msgStripHidden(rest)
	if q == nil && strings.TrimSpace(rest) == "" {
		return
	}
	qkey := "uq:" + m.ID
	if k > 0 {
		qkey += ":" + strconv.Itoa(k)
	}
	segs := []msgSeg{{text: rest}}
	rem := strings.Contains(rest, "<system-reminder>")
	if rem {
		segs = msgSplitReminders(rest)
	}
	var edit *msgImageEditMeta
	for _, sg := range segs {
		if sg.reminder {
			if edit = msgParseImageEdit(sg.text); edit != nil {
				break
			}
		}
	}
	// No gap: origin's segments are plain blocks; the note's my-1.5 and
	// the picked card's my-2 space them.
	col := ui.Column(c)
	col.Children(func() {
		if q != nil {
			ui.Column(c.Key("q")).FillWidth().Children(func() { a.msgUserQuoteCard(c, p, qkey, q) })
		}
		if edit != nil {
			title := i18n.T("chat.imageAnnotate.button", "Annotate & Edit")
			if edit.mermaid {
				title = i18n.T("chat.mermaidAnnotate.cardTitle", "Diagram edit")
			}
			a.msgImageEditCard(c, p, edit, title)
			return
		}
		var mg float32 // r1_reminders.go: the last block's bottom margin, collapsed as CSS does
		for i, sg := range segs {
			cc := c.Key(fmt.Sprint(m.ID, "seg", k, ":", i))
			switch {
			case !sg.reminder:
				if t := mzTrimBlank(sg.text); t != "" {
					ui.Column(cc).Children(func() { a.mzUserMarkdown(c, p, m, k, i, t) })
					mg = 0
				}
			case msgParsePicked(sg.text) != nil:
				ui.Column(cc).Margin(r1RemCollapse(&mg, r1RemPickedMargin), 0, 0, 0).Children(func() { a.msgPickedCard(c, p, msgParsePicked(sg.text)) })
			default:
				ui.Column(cc).Margin(r1RemCollapse(&mg, r1RemNoteMargin), 0, 0, 0).Children(func() { a.msgReminderNote(c, p, m.ID+":"+strconv.Itoa(i), sg.text) })
			}
		}
	})
}

// mzUserMarkdown renders text as renderUserText does: ReactMarkdown with
// remark-gfm, remark-breaks and remark-math under preflight (plain
// headings and lists), its @[label](alma://…) tokens as inline chips.
func (a *App) mzUserMarkdown(c *ui.Context, p *theme.Palette, m *api.Message, part, seg int, text string) {
	o := a.mzUserOptions(p)
	a.srcS().ctx = c
	u := &a.mzS().user
	key := m.ID + ":" + strconv.Itoa(part) + ":" + strconv.Itoa(seg)
	gen := a.srcS().gen
	e := u.texts[key]
	if e == nil || e.in != text || e.gen != gen {
		e = &mzText{in: text, out: a.w4UserLinks(m, a.mzUserSource(m.ID, text)), gen: gen} // w4_userlinks.go
		u.texts[key] = e
	}
	defer a.findMD(o, m.ID, "u"+strconv.Itoa(part)+":"+strconv.Itoa(seg))() // ux12_find.go
	markdown.View(c, e.out, o)
}

// mzUserSource is the markdown a user text renders: chips as mz-uref
// links between the text as it was typed, every line break kept
// (remark-breaks). Origin trimmed each piece between two chips, which took
// the space the composer puts after one, and a line break beside it.
func (a *App) mzUserSource(msgID, text string) string {
	if strings.Contains(text, "@[") {
		segs := srcUserSegments(text)
		if len(segs) > 1 || len(segs) == 1 && segs[0].uri != "" {
			var b strings.Builder
			n := 0
			for i, sg := range segs {
				if sg.uri == "" {
					t := sg.text
					if i+1 < len(segs) {
						t = mzChipIndent(t, i == 0)
					}
					b.WriteString(t)
					continue
				}
				n++
				b.WriteString("[")
				b.WriteString(pjEscapeLabel(sg.label))
				b.WriteString("](")
				b.WriteString(mzURefScheme)
				b.WriteString(strconv.Itoa(n))
				b.WriteByte(':')
				b.WriteString(a.mzRefState(sg.uri))
				// Of two chips side by side the first makes the room.
				before, after := "", ""
				if i > 0 {
					before = segs[i-1].text
				}
				if i+1 < len(segs) {
					if after = segs[i+1].text; segs[i+1].uri != "" {
						after = "@"
					}
				}
				b.WriteString(srcChipTouch(before+after, len(before), len(before)))
				b.WriteByte(':')
				b.WriteString(msgID)
				b.WriteByte('|')
				b.WriteString(sg.uri)
				b.WriteString(")")
			}
			text = b.String()
		}
	}
	return mzBreaks(mzBlockEnds(text)) // mz_blockends.go
}

// mzChipIndent is the text before a chip, with the indentation of a chip
// that starts its line kept short of a code block, which would show the
// chip's link as it is written. first tells the text starts the message.
func mzChipIndent(text string, first bool) string {
	i := strings.LastIndexByte(text, '\n')
	if i < 0 && !first {
		return text
	}
	in := text[i+1:]
	if strings.Trim(in, " \t") != "" || len(in) < 4 && !strings.Contains(in, "\t") {
		return text
	}
	return text[:i+1] + "   "
}

// mzBreaks is remark-breaks: a line break within a paragraph is a hard
// break. Fenced code keeps its lines as they are.
func mzBreaks(text string) string {
	if !strings.Contains(text, "\n") {
		return text
	}
	lines := strings.Split(text, "\n")
	fence := ""
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if fence != "" {
			if mdFenceCloses(l, fence) {
				fence = ""
			}
			continue
		}
		if fence = mdFenceOpen(l); fence != "" { // md_fence.go
			continue
		}
		if t == "" || i == len(lines)-1 || strings.HasSuffix(l, "  ") || strings.HasSuffix(l, "\\") {
			continue
		}
		lines[i] = l + "  "
	}
	return strings.Join(lines, "\n")
}

// mzTrimBlank trims the blank lines before a user text and the
// whitespace after it, keeping the indentation typed on its first line
// unless it is wide enough to read as code.
func mzTrimBlank(text string) string {
	text = strings.TrimRight(text, " \t\r\n")
	for {
		i := strings.IndexByte(text, '\n')
		if i < 0 || strings.TrimSpace(text[:i]) != "" {
			break
		}
		text = text[i+1:]
	}
	lead := len(text) - len(strings.TrimLeft(text, " \t"))
	col := 0
	for _, c := range text[:lead] {
		if c == '\t' {
			col += 4 - col%4
		} else {
			col++
		}
	}
	if col >= 4 {
		text = text[lead:]
	}
	return text
}

// mzUserExtensions is the reply's markdown syntax, which keeps the
// spaces and tabs typed at the start of a line: a sent message shows its
// indentation as it was typed and the agent received it. A rule of
// dashes typed under a line stays a rule rather than making the line a
// heading. Only two tildes strike through (after T3Code #35859): a
// single one is how people write a home path, as ~/a or (~/b).
func mzUserExtensions(ext parser.Extensions) parser.Extensions {
	if ext == 0 {
		ext = parser.Default
	}
	return ext | parser.ExtLeadingWhitespace | parser.ExtDashRules | parser.ExtDoubleTildeStrike
}

// mzURef parses a chip destination: its hover key, URI and the sides that
// touch text.
func mzURef(dest string) (key, uri, touch string, ok bool) {
	rest, ok := strings.CutPrefix(dest, mzURefScheme)
	if !ok {
		return "", "", "", false
	}
	head, uri, ok := strings.Cut(rest, "|")
	if !ok {
		return "", "", "", false
	}
	f := strings.SplitN(head, ":", 3)
	if len(f) != 3 || f[1] == "" {
		return "", "", "", false
	}
	// The key srcUserText used: u:<message>:<uri>:<n>.
	return "u:" + f[2] + ":" + uri + ":" + f[0], uri, f[1][1:], true
}

// mzUserOptions derives the bubble's markdown options from the app's:
// 13px at the density's line height in --chat-user-fg; p
// [&:not(:first-child)]:mt-2; strong font-semibold; code rounded bg-muted
// text-foreground px-1.5 py-0.5 font-mono text-sm; links text-current
// underline.
func (a *App) mzUserOptions(p *theme.Palette) *markdown.Options {
	s := a.msgMarkdown(p)
	u := &a.mzS().user
	lh := czDenLH()
	if u.ready && u.dark == p.Dark && u.dol == s.mdDollar && u.lh == lh && u.o.Theme != nil && u.o.Theme.Text == w3UserFg(p) && u.o.Theme.CodeFont == a.md.Theme.CodeFont && u.x2gen == a.x2ThemeGen(p) { // w3: + retro fg; x2: base46 gen
		return &u.o
	}
	u.ready, u.dark, u.dol, u.lh = true, p.Dark, s.mdDollar, lh
	u.x2gen = a.x2ThemeGen(p)
	if u.texts == nil {
		u.texts = map[string]*mzText{}
		u.labels = map[string]string{}
	}
	o := &u.o
	msgCopyOptions(o, &a.md)
	o.Extensions = mzUserExtensions(s.prose.Extensions)
	o.ShareSelection = s.prose.ShareSelection
	o.OnLink, o.OnLinkClick = s.prose.OnLink, s.prose.OnLinkClick
	o.Reveal = nil
	o.Block = nil
	// w4UserLinkOptions wraps the CodeLink it finds; msgCopyOptions leaves
	// CodeLink alone, so on a rebuild it found its own wrapper from the last
	// one and nested another, every theme or density change for the life of
	// the app, until one code span in a bubble ran 140k calls deep and the
	// thread list froze for seconds a frame (Discord: cgyy).
	o.CodeLink = nil
	// w5_codeblock.go: a fence is the reply's code block, over the bubble.
	ubg := p.ChatUserBg
	o.CodeBlock = func(c *ui.Context, b *markdown.CodeBlockView) {
		cp := paletteLight
		if a.mdDark {
			cp = paletteDark
		}
		a.w5CodeBlockOn(c, b, cp, ubg)
	}
	a.x1TxReplace(p, o, a.x1TxOwnerID) // x1_translate.go: translations in place
	th := *a.md.Theme
	const none = 1e-4 // a zero takes the theme default
	fg := w3UserFg(p) // w3_retro.go: p.ChatUserFg, dark on the retro bubbles
	th.FontSize = textBody
	th.LineHeight = lh
	th.Text, th.Strong, th.Link, th.Marker = fg, fg, fg, ui.Transparent
	th.StrongWeight, th.LinkWeight = 600, 400
	th.BlockSpacing = 6.5 / textBody
	th.CodeSize = textSm / textBody
	fb1UserMd(&th, fg) // fb1_markdown.go
	for i := range th.Headings {
		th.Headings[i] = markdown.HeadingStyle{Size: 1, Weight: 400, Color: fg, Top: none, Bottom: none}
	}
	th.InsideMarkers = true
	th.WrittenNumbers = true // 1. 3. 5. stays 1, 3, 5 in your own bubble (Discord: humorce)
	th.ListPadding, th.ListItemPadding, th.NestedListIndent, th.NestedListSpacing = none, none, none, none
	th.QuoteBar, th.QuoteText, th.QuoteBarWidth, th.QuoteItalic = ui.Transparent, fg, none, false
	o.Theme = &th
	o.Math = func(c *ui.Context, tex string) { msgMathBlock(c, tex, textBody, fg, p.MutedForeground, a.uiCodeFont()) }
	o.InlineMath = msgInlineMath(fg)
	o.InlineEmoji = msgInlineEmoji // pol_twemoji.go
	o.LinkIcon, o.LinkLabel = nil, nil
	o.LinkObject = func(dest, text string, size float32) (markdown.InlineObject, bool) {
		key, uri, touch, ok := mzURef(dest)
		if !ok {
			return markdown.InlineObject{}, false
		}
		st := a.srcS()
		ch := a.srcChipOf(uri, text)
		g := a.srcChipGeom(&ch, size)
		u.labels[key] = ch.label
		return srcChipRoom(markdown.InlineObject{Width: g.w, Height: g.ascent, Depth: g.h - g.ascent, Draw: func(pa *ui.Painter, r ui.Rect) {
			if st.pal == nil {
				return
			}
			srcPaintChip(pa, st.pal, r, &ch, &g, st.pal.ChatUserFg, st.hov[key])
		}}, touch), true
	}
	o.LinkElement = func(dest string, l ui.Element) {
		if key, uri, _, ok := mzURef(dest); ok {
			l.Cursor(ui.CursorPointer)
			a.srcChipElement(key, uri, u.labels[key], l)
			return
		}
		l.Underline()
	}
	a.w4UserLinkOptions(p, o) // w4_userlinks.go: skill badges, path links
	return o
}
