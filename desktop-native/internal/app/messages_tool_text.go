package app

// Text-part extras: a user message's system reminders (SystemReminderNote,
// ImageEditMessageCard, PickedElementsCard) and an assistant reply's inline
// artifacts (parseArtifactsWithCleanText, TextWithArtifacts,
// ArtifactIndicator), with the [Tool: X] placeholder lines stripped.

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var (
	msgIcSquareDashedPointer = lucide(`<path d="M12.034 12.681a.498.498 0 0 1 .647-.647l9 3.5a.5.5 0 0 1-.033.943l-3.444 1.068a1 1 0 0 0-.66.66l-1.067 3.443a.5.5 0 0 1-.943.033z"/><path d="M5 3a2 2 0 0 0-2 2"/><path d="M19 3a2 2 0 0 1 2 2"/><path d="M5 21a2 2 0 0 1-2-2"/><path d="M9 3h1"/><path d="M9 21h2"/><path d="M14 3h1"/><path d="M3 9v1"/><path d="M21 9v2"/><path d="M3 14v1"/>`)
	msgIcCode2               = lucide(`<path d="m18 16 4-4-4-4"/><path d="m6 8-4 4 4 4"/><path d="m14.5 4-5 16"/>`)
	msgIcFileCode            = lucide(`<path d="M10 12.5 8 15l2 2.5"/><path d="m14 12.5 2 2.5-2 2.5"/><path d="M14 2v4a2 2 0 0 0 2 2h4"/><path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7z"/>`)
	msgIcGitBranch           = lucide(`<line x1="6" x2="6" y1="3" y2="15"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/>`)
	msgIcImage               = lucide(`<rect width="18" height="18" x="3" y="3" rx="2" ry="2"/><circle cx="9" cy="9" r="2"/><path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21"/>`)
	msgIcTerminal            = lucide(`<polyline points="4 17 10 11 4 5"/><line x1="12" x2="20" y1="19" y2="19"/>`)
	msgIcExternalLink        = lucide(`<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h3"/>`)
)

// ---- system reminders (user messages) ----

var (
	msgReminderRe = lazyre.New(`<system-reminder>([\s\S]*?)</system-reminder>`)
	msgAnsiRe     = lazyre.New("\x1b\\[[0-9;?]*[ -/]*[@-~]")
)

type msgSeg struct {
	reminder bool
	text     string
}

func msgSplitReminders(s string) []msgSeg {
	var out []msgSeg
	last := 0
	for _, m := range msgReminderRe.FindAllStringSubmatchIndex(s, -1) {
		if m[0] > last {
			out = append(out, msgSeg{text: s[last:m[0]]})
		}
		out = append(out, msgSeg{reminder: true, text: s[m[2]:m[3]]})
		last = m[1]
	}
	if last < len(s) {
		out = append(out, msgSeg{text: s[last:]})
	}
	return out
}

type msgImageEditMeta struct {
	R []struct {
		I any    `json:"i"`
		C string `json:"c"`
		L string `json:"l"`
	} `json:"r"`
	N       string `json:"n"`
	mermaid bool
}

func msgMarkerJSON(s, prefix string, v any) bool {
	t := strings.TrimLeft(s, " \t\r\n")
	if !strings.HasPrefix(t, prefix) {
		return false
	}
	line, _, _ := strings.Cut(t[len(prefix):], "\n")
	return json.Unmarshal([]byte(line), v) == nil
}

func msgParseImageEdit(s string) *msgImageEditMeta {
	var m msgImageEditMeta
	switch {
	case msgMarkerJSON(s, "alma-image-edit:", &m):
	case msgMarkerJSON(s, "alma-mermaid-edit:", &m):
		m.mermaid = true
	default:
		return nil
	}
	if m.R == nil {
		return nil
	}
	return &m
}

type msgPickedMeta struct {
	Els []struct {
		Sh  string `json:"sh"`
		L   string `json:"l"`
		Src string `json:"src"`
		B   string `json:"b"`
		N   string `json:"n"`

		Sel string      `json:"sel"` // bz_inspect.go: the hover highlight
		R   *bzPickRect `json:"r"`
		P   *e1PickP    `json:"p"` // e1_ppt.go: a presentation target
	} `json:"els"`
}

func msgParsePicked(s string) *msgPickedMeta {
	var m msgPickedMeta
	if !msgMarkerJSON(s, "alma-picked-elements:", &m) || len(m.Els) == 0 {
		return nil
	}
	return &m
}

// msgUserReminders draws a user message whose text carries reminders: the
// bubble holds the text, the notes and the cards. Without reminders the
// text goes back to the ordinary bubble.
func (a *App) msgUserReminders(c *ui.Context, p *theme.Palette, m *api.Message, txt string) string {
	if !strings.Contains(txt, "<system-reminder>") {
		return txt
	}
	segs := msgSplitReminders(txt)
	var edit *msgImageEditMeta
	for _, sg := range segs {
		if sg.reminder {
			if edit = msgParseImageEdit(sg.text); edit != nil {
				break
			}
		}
	}
	ui.Column(c).Padding(9.75, 13).Radius(24, 4, 24, 24).Background(p.ChatUserBg).MaxWidthPercent(80).Children(func() { // no gap: the blocks' my-* space them (mz_user.go)
		if edit != nil {
			title := i18n.T("chat.imageAnnotate.button", "Annotate & Edit")
			if edit.mermaid {
				title = i18n.T("chat.mermaidAnnotate.cardTitle", "Diagram edit")
			}
			a.msgImageEditCard(c, p, edit, title)
			return
		}
		for i, sg := range segs {
			cc := c.Key(fmt.Sprint(m.ID, "seg", i))
			switch {
			case !sg.reminder:
				t := strings.TrimSpace(sg.text)
				if i == 0 {
					if q, rest := msgParseQuote(t); q != nil {
						ui.Column(cc).FillWidth().Children(func() { a.msgUserQuoteCard(c, p, "uq:"+m.ID, q) })
						t = rest
					}
				}
				if t != "" {
					ui.Text(cc, t).Selectable().FontSize(textBody).LineHeight(czDenLH()).TextColor(p.ChatUserFg)
				}
			case msgParsePicked(sg.text) != nil:
				ui.Column(cc).Children(func() { a.msgPickedCard(c, p, msgParsePicked(sg.text)) })
			default:
				ui.Column(cc).Children(func() { a.msgReminderNote(c, p, m.ID+":"+strconv.Itoa(i), sg.text) })
			}
		}
	})
	return ""
}

// msgReminderNote is SystemReminderNote, drawn as the recovery pill
// (msgRecovery): a rounded chip saying System note, the note itself in a
// card under it when opened (sn_note.go).
func (a *App) msgReminderNote(c *ui.Context, p *theme.Palette, key, content string) {
	ui.Column(c).Margin(4.875, 0).AlignItems(ui.Start).Children(func() {
		a.snNotePill(c, p, key, content, false)
	})
}

func msgLightHex(h string) bool {
	h = strings.TrimPrefix(h, "#")
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	if len(h) < 6 {
		return false
	}
	v, err := strconv.ParseUint(h[:6], 16, 32)
	if err != nil {
		return false
	}
	r, g, b := float64(v>>16&255), float64(v>>8&255), float64(v&255)
	return .299*r+.587*g+.114*b > 160
}

func msgCardHead(c *ui.Context, p *theme.Palette, title string) {
	ui.Row(c).Gap(6.5).AlignItems(ui.Center).Margin(0, 0, 8.125, 0).Children(func() {
		ui.Box(c).Size(19.5, 19.5).Radius(8.125).Background(p.Primary.Alpha(.1)).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, msgIcSquareDashedPointer).Size(11.375, 11.375).TextColor(p.Primary)
		})
		ui.Text(c, title).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground)
	})
}

// msgImageEditCard is ImageEditMessageCard: the numbered, coloured regions
// the user marked, and the note.
func (a *App) msgImageEditCard(c *ui.Context, p *theme.Palette, meta *msgImageEditMeta, title string) {
	ui.Column(c).Margin(6.5, 0).Radius(radiusXl).Border(1, p.Border).Background(p.Card.Alpha(.4)).Padding(9.75).Children(func() {
		msgCardHead(c, p, title)
		ui.Column(c).Gap(4.875).Children(func() {
			for i, r := range meta.R {
				ui.Row(c.Key(i)).Gap(6.5).AlignItems(ui.Start).Children(func() {
					fg := ui.Hex("#fff")
					if msgLightHex(r.C) {
						fg = ui.Hex("#111")
					}
					ui.Box(c).Size(16.25, 16.25).Radius(99).Background(ui.Hex(r.C)).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Margin(1, 0, 0, 0).Children(func() {
						ui.Text(c, msgStr(r.I)).FontSize(11).LineHeight(1).FontWeight(700).TextColor(fg)
					})
					ui.Text(c, r.L).FontSize(textSm).LineHeight(1.625).TextColor(p.Foreground).Shrink(1).MinWidth(0)
				})
			}
		})
		if meta.N != "" {
			ui.Text(c, meta.N).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
				Margin(6.5, 0, 0, 0).Padding(6.5, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(.6))
		}
	})
}

// msgPickedCard is PickedElementsCard: the elements the user marked in the
// preview, each with its picture, chip, source and requested change.
func (a *App) msgPickedCard(c *ui.Context, p *theme.Palette, meta *msgPickedMeta) {
	multi := len(meta.Els) > 1
	title := "Element edit"
	if multi {
		title = fmt.Sprintf("%d element edits", len(meta.Els))
	}
	card := a.bzPickCard(ui.Column(c).Margin(6.5, 0).Radius(radiusXl).Border(1, p.Border).Background(p.Card.Alpha(.4)).Padding(9.75)) // bz_inspect.go
	card.Children(func() {
		msgCardHead(c, p, title)
		ui.Column(c).Gap(3.25).Children(func() {
			for i, el := range meta.Els {
				a.e1PptHiRow(a.bzPickRow(c, p, card, ui.Row(c.Key(i)), el.Sel, el.R), el.Sel, el.R, el.P).Gap(8.125).AlignItems(ui.Start).Padding(3.25, 0).Children(func() {
					if multi {
						ui.Box(c).Size(16.25, 16.25).Radius(99).Background(p.Primary.Alpha(.1)).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Margin(1.625, 0, 0, 0).Children(func() {
							ui.Text(c, strconv.Itoa(i+1)).FontSize(11).LineHeight(1).FontWeight(600).TextColor(p.Primary)
						})
					}
					if el.Sh != "" {
						ui.Box(c).Size(52, 35.75).Radius(radiusMd).Border(1, p.Border.Alpha(.6)).Background(p.Muted.Alpha(.3)).Padding(1.625).Shrink(0).Margin(1.625, 0, 0, 0).Children(func() {
							if pic := a.msgPic(el.Sh); pic.src != nil {
								ui.Image(c, pic.src).Fit(ui.Contain).WidthPercent(100).HeightPercent(100)
							}
						})
					}
					ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(3.25).Children(func() {
						ui.Row(c).Wrap().Gap(4.875).AlignItems(ui.Center).Children(func() {
							ui.Text(c, el.L).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).
								Padding(1.625, 4.875).Radius(radiusMd).Background(p.Muted)
							if el.Src != "" {
								ui.Text(c, el.Src).Font(theme.FontMono).FontSize(11).LineHeight(1.4).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
							}
							if el.B != "" {
								ui.Text(c, el.B).Font(theme.FontMono).FontSize(10).LineHeight(1.4).TextColor(p.MutedForeground).
									Padding(0, 3.25).Radius(radiusXs).Background(p.Muted.Alpha(.6))
							}
						})
						if el.N != "" {
							ui.Text(c, el.N).FontSize(textSm).LineHeight(1.625).TextColor(p.Foreground.Alpha(.9))
						}
					})
				})
			}
		})
	})
}

// ---- inline artifacts (assistant replies) ----

const msgFence3 = "```"

var (
	msgToolLineRe    = lazyre.New(`(?m)^[ \t]*\*?[ \t]*\[Tool:[ \t]*[\w.\- ]+\][ \t]*\*?[ \t]*$`)
	msgBlankRunRe    = lazyre.New(`\n{3,}`)
	msgArtXMLRe      = lazyre.New(`<artifact\s+(?:[^>]*?\s+)?type=["']([^"']+)["'](?:\s+[^>]*?\s+)?(?:title=["']([^"']+)["'])?[^>]*>([\s\S]*?)</artifact>`)
	msgArtFenceRe    = lazyre.New(msgFence3 + `artifact:(\w+)(?::([^\n]+))?\n([\s\S]*?)` + msgFence3)
	msgArtAutoRe     = lazyre.New(msgFence3 + `(\w*)\n([\s\S]*?)` + msgFence3)
	msgArtPlaceRe    = lazyre.New(`<!--artifact:([a-zA-Z0-9-]+)-->`)
	msgArtReactName  = lazyre.New(`(?:export\s+(?:default\s+)?)?(?:function|const)\s+(\w+)`)
	msgArtHTMLTitle  = lazyre.New(`<title>([^<]+)</title>`)
	msgArtJSXReturn  = lazyre.New(`function\s+\w+\s*\([^)]*\)\s*\{[\s\S]*return\s*\(?\s*<`)
	msgArtMermaidPre = lazyre.New(`^(graph|sequenceDiagram|classDiagram|flowchart|erDiagram|gantt|pie|gitGraph|mindmap|timeline|journey)`)
)

// msgStripToolLines is stripToolPlaceholderLines.
func msgStripToolLines(s string) string {
	if !strings.Contains(s, "[Tool:") {
		return s
	}
	return msgBlankRunRe.ReplaceAllString(msgToolLineRe.ReplaceAllString(s, ""), "\n\n")
}

type msgArtifact struct {
	id, typ, title, lang, content string
}

func msgDetectArtifact(lang, content string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	switch {
	case l == "bun" || l == "script":
		return "script"
	case (l == "typescript" || l == "ts" || l == "javascript" || l == "js") &&
		(strings.Contains(content, "Bun.") || (strings.Contains(content, "import { ") && strings.Contains(content, ` from "bun`))):
		return "script"
	case l == "mermaid" || msgArtMermaidPre.MatchString(strings.TrimLeft(content, " \t\r\n")):
		return "mermaid"
	case l == "svg" || (l == "xml" && strings.Contains(content, "<svg")):
		return "svg"
	case l == "html" || l == "htm":
		return "html"
	case (l == "jsx" || l == "tsx") && (strings.Contains(content, "export default") || strings.Contains(content, "export function") ||
		strings.Contains(content, "export const") || msgArtJSXReturn.MatchString(content)):
		return "react"
	}
	return ""
}

func msgArtifactTitle(typ, lang, content string) string {
	switch typ {
	case "react":
		if m := msgArtReactName.FindStringSubmatch(content); m != nil {
			return m[1]
		}
		return "React Component"
	case "html":
		if m := msgArtHTMLTitle.FindStringSubmatch(content); m != nil {
			return strings.TrimSpace(m[1])
		}
		return "HTML Preview"
	case "mermaid":
		return "Mermaid Diagram"
	case "svg":
		return "SVG Image"
	case "script":
		return "Bun Script"
	}
	if lang != "" {
		return "Code (" + lang + ")"
	}
	return "Code"
}

var msgArtTypes = map[string]bool{"code": true, "html": true, "react": true, "mermaid": true, "svg": true, "script": true}

// msgParseArtifacts is parseArtifactsWithCleanText (complete blocks only):
// each artifact becomes a <!--artifact:id--> placeholder.
func msgParseArtifacts(text, msgID string) ([]msgArtifact, string) {
	var arts []msgArtifact
	add := func(typ, title, lang, content string) string {
		id := fmt.Sprintf("%s-%d", strings.Map(func(r rune) rune {
			if r == '-' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				return r
			}
			return '-'
		}, msgID), len(arts))
		if title == "" {
			title = msgArtifactTitle(typ, lang, content)
		}
		arts = append(arts, msgArtifact{id: id, typ: typ, title: title, lang: lang, content: strings.TrimSpace(content)})
		return "<!--artifact:" + id + "-->"
	}
	text = msgArtXMLRe.ReplaceAllStringFunc(text, func(s string) string {
		m := msgArtXMLRe.FindStringSubmatch(s)
		if !msgArtTypes[m[1]] {
			return s
		}
		return add(m[1], m[2], "", m[3])
	})
	text = msgArtFenceRe.ReplaceAllStringFunc(text, func(s string) string {
		m := msgArtFenceRe.FindStringSubmatch(s)
		if !msgArtTypes[m[1]] {
			return s
		}
		return add(m[1], strings.TrimSpace(m[2]), "", m[3])
	})
	text = msgArtAutoRe.ReplaceAllStringFunc(text, func(s string) string {
		m := msgArtAutoRe.FindStringSubmatch(s)
		typ := msgDetectArtifact(m[1], m[2])
		if typ == "" || typ == "mermaid" {
			return s
		}
		return add(typ, "", m[1], m[2])
	})
	return arts, text
}

func msgArtIcon(typ string) *ui.SVG {
	switch typ {
	case "html", "react":
		return msgIcFileCode
	case "mermaid":
		return msgIcGitBranch
	case "svg":
		return msgIcImage
	case "script":
		return msgIcTerminal
	}
	return msgIcCode2
}

var msgArtLabels = map[string]string{"code": "Code", "html": "HTML", "react": "React", "mermaid": "Mermaid", "svg": "SVG", "script": "Script"}

// msgTextWithArtifacts draws text part idx: placeholder lines stripped and,
// unless the thread uses workspace artifacts, inline artifacts as
// indicators. False hands an unchanged part back to the default render.
func (a *App) msgTextWithArtifacts(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message, idx int, live bool) bool {
	pt := &m.Message.Parts[idx]
	text := msgStripToolLines(pt.Text)
	var arts []msgArtifact
	workspace := ts != nil && ts.data != nil && ts.data.EnableArtifacts
	stream := live && pt.State != "done"
	if m.Role() == "assistant" && !workspace {
		if wArts, wText, draw, wStream, ok := a.x1ArtWhole(m, idx, live); ok { // x1_artifacts.go: over the whole message
			if !draw {
				return true
			}
			arts, text, stream = wArts, wText, wStream
		}
	}
	if len(arts) == 0 && text == pt.Text {
		return false
	}
	md := a.msgMarkdown(p)
	top := float32(0)
	if idx > 0 && m.Role() == "assistant" {
		top = chatHeadPad(text)
	}
	byID := map[string]*msgArtifact{}
	for i := range arts {
		byID[arts[i].id] = &arts[i]
	}
	prose := ui.Column(c).Gap(chatBlock).Padding(top, 0, 0, 0)
	a.w5ProseW(c, prose.LayoutBounds()) // w5_media.go: images within text fit it
	prose.Children(func() {
		last := 0
		chunk := func(s string, tail bool) {
			if strings.TrimSpace(s) == "" {
				return
			}
			ui.Column(c.Key(fmt.Sprint("t", last))).Children(func() {
				defer a.findMD(&md.prose, m.ID, fmt.Sprint("t", idx, ":", last))() // ux12_find.go
				if tail && stream {
					markdown.Stream(c, a.srcCiteText(c, m, idx*1000+last, s), &md.prose)
				} else {
					markdown.View(c, a.srcCiteText(c, m, idx*1000+last, s), &md.prose)
				}
			})
		}
		for _, mm := range msgArtPlaceRe.FindAllStringSubmatchIndex(text, -1) {
			chunk(text[last:mm[0]], false)
			if art := byID[text[mm[2]:mm[3]]]; art != nil {
				ui.Column(c.Key("a:" + art.id)).Children(func() { a.msgArtifactIndicator(c, p, art, md) })
			}
			last = mm[1]
		}
		chunk(text[last:], true)
	})
	return true
}

// msgArtifactIndicator is ArtifactIndicator: a click opens the artifact
// in the panel (apOpenMsgArtifact).
func (a *App) msgArtifactIndicator(c *ui.Context, p *theme.Palette, art *msgArtifact, md *msgUIState) {
	ui.Column(c).Gap(6.5).AlignItems(ui.Start).Children(func() {
		b := ui.ButtonBase(c).Gap(6.5).AlignItems(ui.Center).Padding(4.875, 9.75).Radius(8.125).
			Border(1, p.Primary.Alpha(.2)).Background(p.Primary.Alpha(.05)).Label(art.title).Cursor(ui.CursorPointer)
		hov := b.Hovered()
		if hov {
			b.Background(p.Primary.Alpha(.1))
		}
		if b.Clicked() {
			a.apOpenMsgArtifact(art)
		}
		b.Children(func() {
			ui.Icon(c, msgArtIcon(art.typ)).Size(13, 13).TextColor(p.Primary).Shrink(0)
			ui.Text(c, art.title).FontSize(textSm).LineHeight(lhSm).TextColor(p.Primary).MaxLines(1).Ellipsis("…").MaxWidth(162.5)
			ui.Text(c, "("+msgArtLabels[art.typ]+")").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
			ext := ui.Icon(c, msgIcExternalLink).Size(9.75, 9.75).TextColor(p.Primary).Shrink(0)
			ext.Opacity(ext.AnimateWith("op", boolf(hov), hoverDuration, twDefault))
		})
	})
}
