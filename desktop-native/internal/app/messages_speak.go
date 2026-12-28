package app

// Read aloud: the toolbar's Volume2 button (ChatMessageCard), on
// lib/ttsPlayer.ts's toggleSpeak, which Settings → Read Aloud's test
// player already ports (ttsToggleSpeak): split, synthesize one sentence
// ahead, play in order; a second click stops.

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type msgSpinKey struct{}

// msgReadAloud is the button: Loader2 animate-spin while the first
// sentence synthesizes, text-primary while it plays, the tooltip Read
// aloud or Stop reading.
func (a *App) msgReadAloud(c *ui.Context, p *theme.Palette, btn ghostIcon, m *api.Message) {
	if !n3aHasText(m) {
		return // w4: canReadAloud needs text (canCopy)
	}
	st := a.ttsPlayer()
	st.mu.Lock()
	stat := ""
	if st.playID == m.ID {
		stat = st.playStat
	}
	st.mu.Unlock()
	label := i18n.T("chat.messageMenu.readAloud", "Read aloud")
	if stat != "" {
		label = i18n.T("chat.messageMenu.stopReading", "Stop reading")
	}
	b := btn
	b.dur = 200 * time.Millisecond
	if stat == "playing" {
		b.fg, b.hoverFg = p.Primary, p.Primary
	}
	var e ui.Element
	if stat == "loading" {
		e = ui.ButtonBase(c).Size(b.w, b.w).Radius(b.radius).Label(label).Tooltip(label).Justify(ui.Center).AlignItems(ui.Center)
		if e.Hovered() {
			e.Background(b.hoverBg)
		}
		e.Children(func() {
			ic := ui.Icon(c, luLoaderCircle).Size(b.icon, b.icon).TextColor(b.fg)
			ic.Spinning(msgSpinKey{}, time.Second)
		})
	} else {
		e = b.build(c, p, luVolume2, label)
	}
	// No prewarm on hover: /api/tts/speech/prewarm starts the Python TTS
	// worker and loads the voice models (hundreds of MB) — far too much for
	// a pointer passing over the icon. The click loads them when asked to.
	if e.Clicked() && a.client != nil {
		a.ttsToggleSpeak(st, m.ID, strings.TrimSpace(n3aPlainText(m))) // w4: + AttemptCompletion text
	}
}
