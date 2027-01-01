package app

// A saved partial answer must still show why it ended after navigation or a
// restart: generation_error is transient, turnEndReason lives with the reply.

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// msgInterruptedText is the notice, or "" where it has nothing to add: a
// reply the person already answered, one whose error card is still up
// (ts.lastError), and a genfail- row, which is itself the error.
func msgInterruptedText(ts *threadState, m *api.Message, streaming bool) string {
	if streaming || m.Role() != "assistant" || msgMetaBool(m, "stopped") || metaString(m, "turnEndReason") != "error" ||
		ts.lastError != "" || strings.HasPrefix(m.Message.ID, "genfail-") {
		return ""
	}
	if ts.data == nil {
		return ""
	}
	if n := len(ts.data.Messages); n == 0 || ts.data.Messages[n-1].ID != m.ID {
		return "" // the chat went on
	}
	return i18n.T("chat.responseInterrupted", "Response interrupted. The content above may be incomplete; send another message to continue.")
}

func (a *App) msgInterrupted(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message, streaming bool) {
	text := msgInterruptedText(ts, m, streaming)
	if text == "" {
		return
	}
	ui.Row(c.Key("msg-interrupted")).Margin(chatBlock, 0, 0, chatInset).Padding(8, 10).Gap(6).Radius(radiusMd).Role(ui.RoleStatus).
		Background(p.Destructive.Alpha(.06)).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, luCircleAlert).Size(13, 13).TextColor(p.Destructive).Shrink(0)
		ui.Text(c, text).FontSize(textSm).LineHeight(1.5).TextColor(p.Destructive).Grow(1).Shrink(1)
		switch a.retryTurnKind(ts.id) { // retry_key.go
		case retryTurnAgain:
			if a.a1ErrKeyed(c, p, "retry", i18n.T("chat.retryTurn", "Retry"), a.retryTurnKeys(ts.id, retryTurnAgain)) {
				a.retryTurn(ts.id, c.Now())
			}
		case retryTurnContinue:
			if a.a1ErrKeyed(c, p, "continue", i18n.T("chat.continueTurn", "Continue"), a.retryTurnKeys(ts.id, retryTurnContinue)) {
				a.retryTurn(ts.id, c.Now())
			}
		}
	})
}
