package app

// w4_team.go: ChatMessageCard's teamAuthor header. A teammate's post in a
// shared thread says who wrote it above the bubble (and the quote it
// carried): `mb-1 flex flex-col items-end gap-1 px-2 text-xs
// text-muted-foreground`.

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type w4TeamAuthorMeta struct {
	Name   string  `json:"name"`
	Avatar *string `json:"avatar"`
}

func (a *App) w4TeamAuthor(c *ui.Context, p *theme.Palette, m *api.Message) {
	if m.Role() != "user" {
		return
	}
	var ta w4TeamAuthorMeta
	if !m.Metadata.Get("teamAuthor", &ta) || ta.Name == "" {
		return
	}
	var quote string
	m.Metadata.Get("quote", &quote)
	st := &a.cvTeam().ts
	ui.Column(c.Key("w4-team-"+m.ID)).FillWidth().AlignItems(ui.End).Gap(chatTight).Margin(0, 0, chatTight, 0).Children(func() {
		ui.Row(c).Gap(4.875).AlignItems(ui.Center).MaxWidthPercent(100).Children(func() {
			a.teamAvatar(c, st, ta.Name, ta.Avatar, 16)
			ui.Text(c, ta.Name).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1)
		})
		if quote != "" {
			// line-clamp-3 max-w-[80%] whitespace-pre-wrap border-l-2
			// border-border pl-2 text-left
			ui.Box(c).MaxWidthPercent(80).BorderWidth(0, 0, 0, 2).BorderColor(p.Border).Padding(0, 0, 0, 6.5).Children(func() {
				ui.Text(c, quote).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(3).Ellipsis("…").TextAlign(ui.Start)
			})
		}
	})
}
