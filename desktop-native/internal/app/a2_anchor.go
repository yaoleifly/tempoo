package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// SettingsWindow.tsx's "tab#anchor": the window opens on the tab, then
// scrolls the element with the anchor's id into view and gives it the
// settings-anchor-highlight class for 2s (a primary border, and one 250ms
// ring that grows and fades as it eases out). The Channels tab takes the
// anchor as its sub-tab instead (settingsChannelTab.ts routeChannelAnchor).

// a2Anc is the anchor being shown. One Settings window, so one anchor.
var a2Anc struct {
	id     string
	start  time.Time
	reveal bool
}

const a2AncFor = 2 * time.Second

// a2ChannelAnchors are routeChannelAnchor's sub-tabs.
var a2ChannelAnchors = map[string]bool{"telegram": true, "discord": true, "feishu": true, "lark": true, "weixin": true, "dingtalk": true, "email": true, chPluginTab: true}

// a2TakeAnchor consumes a.settingsAnchor once the tab it belongs to draws.
func (a *App) a2TakeAnchor(c *ui.Context, tab string) {
	id := a.settingsAnchor
	if id == "" {
		return
	}
	a.settingsAnchor = ""
	if tab == "channels" {
		a.w7ChAnchor(id) // w7_reentry.go: the deep-linked tab remounts
		if a2ChannelAnchors[id] {
			pageState[chState](&a.sw, "channels").tab = id
		}
		return
	}
	a2Anc.id, a2Anc.start, a2Anc.reveal = id, c.Now(), true
}

// a2Card is sCard with the element id an anchor can name.
func a2Card(id string, c *ui.Context, p *theme.Palette, fn func()) ui.Element {
	return a2Mark(c, p, id, sCard(c, p, fn))
}

// a2Mark scrolls el into view the frame its anchor arrives and highlights
// it for 2s.
func a2Mark(c *ui.Context, p *theme.Palette, id string, el ui.Element) ui.Element {
	if sCap != nil { // settings_capture.go: the page is read, not drawn
		sCap.mark(id, el)
		return el
	}
	if id == "" || a2Anc.id != id {
		return el
	}
	if a2Anc.reveal {
		a2Anc.reveal = false
		el.ScrollIntoView()
	}
	t := c.Now().Sub(a2Anc.start)
	if t >= a2AncFor || t < 0 {
		a2Anc.id = ""
		return el
	}
	el.Border(1, p.Primary)
	if r, al := a2Pulse(t); r > 0 {
		el.Shadow(0, 0, 0, r, p.Primary.Alpha(al))
	}
	if t < a2PulseFor {
		c.AnimationFrame() // the pulse moves at the display's rate
	} else {
		c.After(a2AncFor - t) // the border holds still until it goes
	}
	return el
}

// a2PulseFor is the highlight pulse's length: one ring, eased out.
const a2PulseFor = 250 * time.Millisecond

var a2PulseEase = ui.CubicBezier(.23, 1, .32, 1)

// a2Pulse is the highlight pulse at t: a primary ring grows from 0 to 4px
// while it fades from α.4 to nothing, once, over a2PulseFor.
func a2Pulse(t time.Duration) (spread, alpha float32) {
	if t < 0 || t >= a2PulseFor {
		return 0, 0
	}
	k := a2PulseEase(float32(t) / float32(a2PulseFor))
	return 4 * k, 0.4 * (1 - k)
}

// a2ChatRadioID names ChatSettings' select rows.
var a2ChatRadioID = map[string]string{
	"chat.defaultToolSelection":  "settings-chat-tool-selection",
	"chat.defaultSkillSelection": "settings-chat-skill-selection",
	"chat.followUpBehavior":      "settings-chat-follow-up",
	"chat.agentFollowUpBehavior": "settings-chat-agent-follow-up",
}
