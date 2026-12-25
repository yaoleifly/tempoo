package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Element picks wait in the composer (as Codex's browser comments do):
// Done in the picker puts each note there as a chip instead of sending
// it, so notes from several rounds of picking, and words of the user's
// own, go out as one message on Return (Discord: JoeyBase). A herdr
// chat's dock already stages its picks (art_conv.go stage).

// pkItem is one staged pick.
type pkItem struct {
	id         string
	el         bpPickEl
	url, title string
	attID      string // its region shot's chip, removed with it
}

// pkScriptLabels makes the picker's primary button read as what it now
// does: the picks go to the composer, Return there sends them.
var pkScriptLabels = strings.NewReplacer(
	"<span>Send</span>", "<span>Done</span>",
	"'Send ' + pending : 'Send'", "'Done · ' + pending : 'Done'",
)

var bpInspectScriptStaged = pkScriptLabels.Replace(bpInspectScript)

// pkStage puts items in key's composer. attIDs are the region shots'
// chips by item index.
func (a *App) pkStage(key string, items []bpPickEl, url, title string, attIDs map[int]string) {
	if a.cmp.picks == nil {
		a.cmp.picks = map[string][]*pkItem{}
	}
	for i := range items {
		a.cmp.pickSeq++
		a.cmp.picks[key] = append(a.cmp.picks[key], &pkItem{
			id: "pk-" + strconv.Itoa(a.cmp.pickSeq), el: items[i], url: url, title: title, attID: attIDs[i],
		})
	}
	a.cmp.pickFocus = true
	a.showSuccess(i18n.T("artifactsUi.pickStaged", "Added to the message — press Return to send"), "")
}

// pkTakeFocus is a fresh stage's focus for the composer, taken once.
func (a *App) pkTakeFocus() bool {
	f := a.cmp.pickFocus
	a.cmp.pickFocus = false
	return f
}

func (a *App) pkRemove(key string, it *pkItem) {
	list := a.cmp.picks[key]
	for i, x := range list {
		if x == it {
			a.cmp.picks[key] = append(list[:i:i], list[i+1:]...)
			break
		}
	}
	if len(a.cmp.picks[key]) == 0 {
		delete(a.cmp.picks, key)
	}
	if it.attID != "" {
		a.cmpRemoveAtt(key, it.attID)
	}
}

// pkBlock is the staged picks as the message's hidden block, one
// bpPickMessage per run of picks from the same page; "" with none.
func pkBlock(list []*pkItem) string {
	var out []string
	for i := 0; i < len(list); {
		j := i
		var items []bpPickEl
		for j < len(list) && list[j].url == list[i].url {
			items = append(items, list[j].el)
			j++
		}
		out = append(out, bpPickMessage(items, list[i].url, list[i].title))
		i = j
	}
	return strings.Join(out, "\n\n")
}

// pkWithText is the turn's text: the picks' block, then what was typed.
// A leading file quote stays first, where msgParseQuote reads it.
func pkWithText(block, text string) string {
	head := ""
	for _, re := range []*lazyre.Regexp{msgQuoteRe, msgQuoteLegacyRe} {
		if m := re.FindStringIndex(text); m != nil && m[0] == 0 {
			head, text = text[:m[1]], strings.TrimSpace(text[m[1]:])
			break
		}
	}
	if strings.TrimSpace(text) == "" {
		return head + block
	}
	return head + block + "\n\n" + text
}

// pkChips draws the staged picks over the textarea: the note, and what
// was picked under it.
func (a *App) pkChips(c *ui.Context, p *theme.Palette, key string) {
	list := a.cmp.picks[key]
	if len(list) == 0 {
		return
	}
	ui.Row(c.Key("pk-chips")).Wrap().Gap(6.5).Padding(9.75, 9.75, 0, 9.75).Children(func() {
		for _, it := range list {
			a.pkChip(c.Key(it.id), p, key, it)
		}
	})
}

func (a *App) pkChip(c *ui.Context, p *theme.Palette, key string, it *pkItem) {
	note := strings.TrimSpace(it.el.Message)
	what := bpPickLabel(&it.el)
	chip := ui.Row(c).Radius(radiusXl).Background(p.Muted.Alpha(0.6)).Border(1, p.Border.Alpha(0.5)).
		Padding(4.875, 6.5, 4.875, 6.5).Gap(6.5).AlignItems(ui.Center).MaxWidth(260)
	if it.el.Selector != "" {
		chip.Tooltip(it.el.Selector)
	}
	chip.Children(func() {
		ui.Box(c).Size(32.5, 32.5).Radius(cmpRadiusLg).Shrink(0).Background(p.Background).Border(1, p.Border.Alpha(0.6)).
			Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, bpISquareDashedMousePointer).Size(16.25, 16.25).TextColor(p.MutedForeground)
		})
		ui.Column(c).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, note).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
			ui.Text(c, what).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
		})
		x := ui.ButtonBase(c).Shrink(0).Width(19.5).Height(19.5).Margin(0).Radius(9.75).
			Justify(ui.Center).AlignItems(ui.Center).Label(i18n.T("common.remove", "Remove"))
		if x.Hovered() {
			x.Background(p.MutedForeground.Alpha(0.2))
		}
		x.Transition(colorFade(hoverDuration)).Children(func() {
			ui.Icon(c, luX).Size(13, 13).TextColor(p.Foreground)
		})
		if x.Clicked() {
			a.pkRemove(key, it)
		}
	})
}
