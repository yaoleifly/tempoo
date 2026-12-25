package app

// A card's text is Markdown (X: @JonahFu: "opening a card doesn't render
// markdown"): a card written by hand, an issue synced in, an agent's last
// reply. The details draw it as the herdr chat draws a note (links to the
// browser, code in the chat's blocks, selectable); its source is edited in
// the plain field, behind a pencil. A tile in a column keeps to one quiet
// line, the syntax taken out (bdPlain), as iOS and Android do.

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var bdIPencil = lucide(`<path d="M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z"/><path d="m15 5 4 4"/>`)

// bdPlainRules take a card's Markdown down to its words, rule for rule
// the same as iOS's and Android's BoardText.plain.
var bdPlainRules = []struct {
	re  *lazyre.Regexp
	rep string
}{
	{lazyre.New(`(?s)<!--.*?-->`), ""},          // an issue template's comments
	{lazyre.New("(?m)^[ \t]*(```|~~~).*$"), ""}, // fence lines; the code stays
	{lazyre.New(`!\[([^\]]*)\]\([^)]*\)`), ""},  // images
	{lazyre.New(`\[([^\]]+)\]\([^)]*\)`), "$1"}, // links: their text
	{lazyre.New(`(?i)</?(details|summary|img|br|p|div|span|sub|sup|kbd|b|i|em|strong|a|picture|source|video|hr)\b[^>]*>`), " "},
	{lazyre.New(`(?m)^[ \t]*([-*_][ \t]*){3,}$`), ""},                      // rules
	{lazyre.New(`(?m)^[ \t]*#{1,6}[ \t]+`), ""},                            // headings
	{lazyre.New(`(?m)^[ \t]*(>[ \t]?)+`), ""},                              // quotes
	{lazyre.New(`(?m)^[ \t]*([-*+]|\d+[.)])[ \t]+(\[[ xX]\][ \t]+)?`), ""}, // list markers, task boxes
	{lazyre.New(`\*\*([^*\n]+)\*\*`), "$1"},
	{lazyre.New(`__([^_\n]+)__`), "$1"},
	{lazyre.New(`~~([^~\n]+)~~`), "$1"},
	{lazyre.New(`\*([^*\s][^*\n]*)\*`), "$1"},
	{lazyre.New("`+"), ""},
}

// bdPlain is a card's Markdown as one plain line, for a tile: no `**`, `#`
// or fences, a link its text.
func bdPlain(s string) string {
	for _, r := range bdPlainRules {
		s = r.re.ReplaceAllString(s, r.rep)
	}
	return bdOneLine(s)
}

// bdCardBody is the card's text in its details: drawn as Markdown, with a
// pencil that turns it into its source; the source turns back once the
// field lets go of the focus. A card with no text opens on the field.
func (a *App) bdCardBody(c *ui.Context, p *theme.Palette, st *bdState, f *bdForm, paste func(string) bool) {
	if strings.TrimSpace(f.body) == "" {
		st.detEdit = true
	}
	if st.detEdit {
		ta := g3Textarea(c.Key("bd-det-body"), p, &f.body, i18n.T("board.cardBody", "Details"), 10)
		ta.OnPaste(paste)
		if st.detFocus && g3Mounted(ta) {
			ta.Focus()
			st.detFocus = false
		}
		focused := ta.Focused()
		if st.detFocused && !focused && strings.TrimSpace(f.body) != "" {
			st.detEdit = false
		}
		st.detFocused = focused
		return
	}
	st.detFocused = false
	md := a.hdcMarkdown(p)
	box := ui.Box(c.Key("bd-det-md")).FillWidth().Radius(radiusMd).Border(1, p.Input)
	if p.Dark {
		box.Background(p.Input.Alpha(0.3))
	}
	box.Children(func() {
		ui.Scroll(c.Key("bd-det-md-scroll")).FillWidth().MaxHeight(320).Children(func() {
			ui.Column(c).FillWidth().Padding(sgStep6, 34, sgStep6, sgStep10).Selectable().Children(func() {
				markdown.View(c.Key("md"), strings.TrimSpace(f.body), &md.note)
			})
		})
		g := ghostIcon{w: 22, radius: 6, icon: 12, fg: p.MutedForeground, hoverFg: p.Foreground}
		eb := g.build(c.Key("bd-det-edit"), p, bdIPencil, i18n.T("board.editBody", "Edit text"))
		eb.Absolute().Top(5).Right(5)
		if eb.Clicked() {
			st.detEdit, st.detFocus = true, true
		}
	})
}

// bdReplyBody is the card's last reply, as the chat drew it.
func (a *App) bdReplyBody(c *ui.Context, p *theme.Palette, text string) {
	md := a.hdcMarkdown(p)
	ui.Column(c).FillWidth().Padding(8, 9.75).Selectable().Children(func() {
		markdown.View(c.Key("bd-reply-md"), strings.TrimSpace(text), &md.note)
	})
}
