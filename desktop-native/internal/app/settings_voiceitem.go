package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// voiceItem is a model or voice kept on this computer, on the Voice page:
// a Download at the end of its row, then how far that is, then what can
// be done with it.
type voiceItem struct {
	name, sub string
	installed bool
	// A download under way: figure stands where Download was, detail
	// takes the place of sub, and pct fills the line under them (unknown
	// while pulse).
	loading        bool
	figure, detail string
	pct            float32
	pulse          bool
	err            string // why the last download failed
	off            bool   // nothing can be downloaded here
	download       func()
	tail           func() // once it is installed
	remove         func()
	removing       bool
	removeLabel    string
}

func voiceItemRow(c *ui.Context, p *theme.Palette, key string, v voiceItem) {
	it := sItem{name: v.name, sub: v.sub, keep: v.removing}
	switch {
	case v.loading:
		it.sub = v.detail
		it.tail = func() { sValue(c, p, v.figure) }
		it.below = func() { voiceProgress(c, p, v.pct, v.pulse) }
	case v.installed:
		it.tail = v.tail
		if v.remove != nil {
			it.acts = func(op float32) {
				if v.removing {
					g5Spinner(c, 12, p.MutedForeground)
				} else if sItemDel(c.Key("remove"), p, siTtsTrash2, v.removeLabel, op) {
					v.remove()
				}
			}
		}
	default:
		if v.err != "" {
			it.sub, it.alert, it.subLines = v.err, true, 3
		}
		it.tail = func() {
			if sButton(c.Key("download"), p, btnOutlineSm, i18n.T("settings.readAloud.download", "Download"), v.off).Clicked() {
				v.download()
			}
		}
	}
	sItemRow(c, p, key, it)
}

// voiceProgress is the line a download fills.
func voiceProgress(c *ui.Context, p *theme.Palette, pct float32, pulse bool) {
	if pulse {
		pct = 100
	}
	g5Progress(c.Key("progress"), p, 3, pct, pulse)
}

// voiceTestButton plays sample as id, and stops it.
func (a *App) voiceTestButton(c *ui.Context, p *theme.Palette, id, sample string, off bool) {
	pl := a.ttsPlayer()
	pl.mu.Lock()
	status := ""
	if pl.playID == id {
		status = pl.playStat
	}
	pl.mu.Unlock()
	icon, spin, label := siTtsPlay, false, i18n.T("settings.readAloud.test", "Test")
	switch status {
	case "loading":
		icon, spin = siTtsLoaderCircle, true
	case "playing":
		icon = siTtsSquare
	}
	if status != "" {
		label = i18n.T("common.stop", "Stop")
	}
	if sButtonIcon(c.Key("test"), p, btnOutlineSm, icon, spin, label, off).Clicked() {
		a.ttsToggleSpeak(pl, id, sample)
	}
}
