package app

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Startup recovery (postmortem 096) resumes an interrupted turn with a
// role:user message the user never wrote: an envelope for the model, with
// the last tool calls' JSON in it. It never shows as a bubble; the list
// draws one compaction-style chip in its place (shared/lib/recoveryMessage.ts).

// recoveryPrefixes are RECOVERY_TEXT_PREFIXES: old rows carry no mark.
var recoveryPrefixes = []string{
	"[System: The app was restarted while you were in the middle of a task",
	"[System: The app was restarted mid-task",
}

func recoveryText(s string) bool {
	for _, p := range recoveryPrefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// recoveryInjected is isRecoveryInjected: the mark, the source, or (rows
// from before either) the envelope.
func recoveryInjected(m *api.Message) bool {
	if m.Role() != "user" {
		return false
	}
	if len(m.Metadata.Extra) > 0 || len(m.Message.Metadata) > 0 {
		if msgMetaBool(m, "isRecoveryInjected") {
			return true
		}
		if src, ok := msgMetaString(m, "source"); ok && src == "recovery" {
			return true
		}
	}
	for i := range m.Message.Parts {
		if m.Message.Parts[i].Type == "text" {
			return recoveryText(m.Message.Parts[i].Text)
		}
	}
	return false
}

// recoveryChipShown: a run of recoveries (a restart that hit the resumed
// turn too) is one chip, the first.
func recoveryChipShown(msgs []api.Message, i int) bool {
	return i == 0 || !recoveryInjected(&msgs[i-1])
}

// msgRecovery is the compaction divider's pill (msgCompaction), same box,
// same colours, saying the task went on after a restart. A click opens a
// line of explanation; the injected text itself is never shown.
func (a *App) msgRecovery(c *ui.Context, p *theme.Palette, m *api.Message) {
	s := a.msgState()
	key := "recovery:" + m.ID
	open := s.compact[key]
	title := i18n.T("chat.recovery.chip", "Picked up where it left off")
	ui.Column(c).Padding(13).AlignItems(ui.Center).Children(func() {
		b := ui.ButtonBase(c).Height(28).Padding(0, 13).Gap(9.75).AlignItems(ui.Center).Radius(999).
			Border(1, p.Border.Alpha(.5)).Label(title)
		bg := p.Muted.Alpha(.5)
		if b.Hovered() {
			bg = p.Muted
		}
		b.Background(bg).Transition(colorFade(hoverDuration))
		if b.Clicked() {
			s.compact[key] = !open
		}
		b.Children(func() {
			ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, msgIcRotateCcw).Size(9.75, 9.75).TextColor(p.Primary)
				ui.Text(c, title).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Unselectable()
			})
			ic := ui.Icon(c, msgIcChevronDown).Size(9.75, 9.75).TextColor(p.MutedForeground)
			ic.Rotate(180 * ic.AnimateWith("rot", boolf(open), hoverDuration, twDefault))
		})
		ui.Column(c).AlignSelf(ui.Stretch).Children(func() {
			a.msgCollapse(c, key, open, func() {
				ui.Row(c).Justify(ui.Center).Children(func() {
					ui.Column(c).Margin(6.5, 0, 0, 0).MaxWidth(546).Radius(8.125).
						Border(1, p.Border.Alpha(.5)).Background(p.Muted.Alpha(.2)).Padding(9.75, 13).Children(func() {
						ui.Text(c, i18n.T("chat.recovery.detail", "Alma restarted while this task was running, so it continued from where it stopped. Nothing you need to do.")).
							FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					})
				})
			})
		})
	})
}
