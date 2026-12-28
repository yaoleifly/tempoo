package app

// The remote screen's options (the phone's status-line menus, together):
// the video's quality, which of that computer's displays shows, the keys
// this computer keeps for itself (⌘Tab, ⌘Space, ⌘Q… never reach the
// surface), and the stream's numbers.

import (
	"fmt"
	"log"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdtRemoteQualities are the phone's presets (ScreenQuality.swift); HD and
// Native are held, as there.
var hdtRemoteQualities = []struct {
	id, key, title string
	q              herdr.ScreenQuality
}{
	{"saver", "qSaver", "Data Saver", herdr.ScreenQuality{MaxShort: 720, FPS: 24, Kbps: 1200}},
	{"balanced", "qBalanced", "Balanced", herdr.ScreenQuality{MaxShort: 1080, FPS: 30, Kbps: 4000}},
	{"smooth", "qSmooth", "Smooth", herdr.ScreenQuality{MaxShort: 1080, FPS: 60, Kbps: 8000}},
	{"hd", "qHD", "HD", herdr.ScreenQuality{MaxShort: 1440, FPS: 60, Kbps: 16000, Hold: true}},
	{"native", "qNative", "Native", herdr.ScreenQuality{MaxShort: 0, FPS: 60, Kbps: 30000, Hold: true}},
}

const hdtRemoteQualityPref = "herdr-remote-screen-quality"

// hdtRemoteQualityID is the preset chosen, the phone's default (smooth)
// until one is.
func hdtRemoteQualityID() string {
	var id string
	if artPrefGet(hdtRemoteQualityPref, &id) {
		for _, q := range hdtRemoteQualities {
			if q.id == id {
				return id
			}
		}
	}
	return "smooth"
}

func hdtRemoteQuality(id string) *herdr.ScreenQuality {
	for _, q := range hdtRemoteQualities {
		if q.id == id {
			v := q.q
			return &v
		}
	}
	return nil
}

func hdtQualityDetail(q herdr.ScreenQuality) string {
	if q.MaxShort == 0 {
		return fmt.Sprintf("Full · %d fps", q.FPS)
	}
	return fmt.Sprintf("%dp · %d fps", q.MaxShort, q.FPS)
}

// hdtRemoteSendKeys are the keys this computer keeps, to press there.
var hdtRemoteSendKeys = []struct{ key, title, combo string }{
	{"appSwitcher", "App Switcher (⌘Tab)", "cmd+tab"},
	{"spotlight", "Spotlight (⌘Space)", "cmd+space"},
	{"missionControl", "Mission Control (⌃↑)", "ctrl+up"},
	{"appWindows", "App Windows (⌃↓)", "ctrl+down"},
	{"closeWindow", "Close Window (⌘W)", "cmd+w"},
	{"hideApp", "Hide App (⌘H)", "cmd+h"},
	{"quitApp", "Quit App (⌘Q)", "cmd+q"},
	{"forceQuit", "Force Quit (⌥⌘Esc)", "cmd+opt+escape"},
	{"lockScreen", "Lock Screen (⌃⌘Q)", "cmd+ctrl+q"},
}

// hdtRemoteSubstitutes stand in for the keys this computer keeps, as on
// the iPad: ⌥Tab is ⌘Tab there, ⌃⌘Space is ⌘Space.
var hdtRemoteSubstitutes = map[string]string{
	"opt+tab":        "cmd+tab",
	"opt+shift+tab":  "cmd+shift+tab",
	"cmd+ctrl+space": "cmd+space",
}

func hdtRemoteSubstitute(name string) string {
	if s, ok := hdtRemoteSubstitutes[name]; ok {
		return s
	}
	return name
}

// hdtRemoteStats counts the frames shown in the last second.
type hdtRemoteStats struct {
	on     bool
	seq    uint64
	frames int
	since  time.Time
	fps    int
}

func (s *hdtRemoteStats) frame(seq uint64, now time.Time) {
	if seq != s.seq {
		s.seq = seq
		s.frames++
	}
	if s.since.IsZero() {
		s.since = now
	}
	if d := now.Sub(s.since); d >= time.Second {
		s.fps = int(float64(s.frames)/d.Seconds() + 0.5)
		s.frames, s.since = 0, now
	}
}

// hdtRemoteStatsText is the numbers: what shows, its size and rate, and
// how it travels: the road (the computer's route for stills, the video's
// ICE pair for video) and its round trip, and why video isn't on while
// stills show (Discord: xiaoyumuxi — "截图 · 800×450" alone said nothing
// about a relay, a slow link or a video that never started).
func hdtRemoteStatsText(st *hdtRemoteState, ls herdr.ScreenLiveState, route string) string {
	link := st.live.Link()
	var parts []string
	if !ls.Video {
		parts = append(parts, i18n.T("herdr.remoteScreen.stills", "Snapshots"), fmt.Sprintf("%.0f×%.0f", st.imgW, st.imgH))
		if st.stats.fps > 0 {
			parts = append(parts, fmt.Sprintf("%d fps", st.stats.fps))
		}
		if route != "" {
			parts = append(parts, route)
		}
		if link.SocketRTTMs > 0 {
			parts = append(parts, fmt.Sprintf("%d ms", link.SocketRTTMs))
		}
		if why := hdtNoVideoText(link.VideoWhy); why != "" {
			parts = append(parts, why)
		}
		return strings.Join(parts, " · ")
	}
	parts = append(parts, fmt.Sprintf("%.0f×%.0f", st.imgW, st.imgH), fmt.Sprintf("%d fps", st.stats.fps), hdtQualityDetail(*hdtRemoteQuality(st.quality)))
	if path := hdtVideoPathText(link.VideoPath); path != "" {
		parts = append(parts, path)
	} else if route != "" {
		parts = append(parts, route)
	}
	rtt := link.VideoRTTMs
	if rtt <= 0 {
		rtt = link.SocketRTTMs
	}
	if rtt > 0 {
		parts = append(parts, fmt.Sprintf("%d ms", rtt))
	}
	return strings.Join(parts, " · ")
}

// hdtNoVideoText says why stills show instead of video ("" when nothing
// failed).
func hdtNoVideoText(why string) string {
	switch why {
	case herdr.RTCWhyNoDecoder:
		return i18n.T("herdr.remoteScreen.noVideo_noDecoder", "no video decoder here")
	case herdr.RTCWhyUnavailable:
		return i18n.T("herdr.remoteScreen.noVideo_unavailable", "no video there yet, retrying")
	case herdr.RTCWhyFailed:
		return i18n.T("herdr.remoteScreen.noVideo_failed", "video failed, retrying")
	case herdr.RTCWhyNoFrames:
		return i18n.T("herdr.remoteScreen.noVideo_noFrames", "video sent no picture, retrying")
	}
	return ""
}

// hdtVideoPathText names the video's ICE road (rtc_stats path, e.g.
// "host->host", "srflx->prflx", "relay->host"): relay wins, then the
// internet, else the local network.
func hdtVideoPathText(path string) string {
	switch {
	case path == "" || strings.Contains(path, "?"):
		return ""
	case strings.Contains(path, "relay"):
		return i18n.T("herdr.remoteScreen.pathRelay", "relay")
	case strings.Contains(path, "srflx") || strings.Contains(path, "prflx"):
		return i18n.T("herdr.remoteScreen.pathDirect", "direct")
	}
	return i18n.T("herdr.remoteScreen.pathLocal", "LAN")
}

// hdtRemoteMenuButton is the header's "…": the options above.
func (a *App) hdtRemoteMenuButton(c *ui.Context, p *theme.Palette, pane *hdtPane, st *hdtRemoteState, ls herdr.ScreenLiveState) {
	tip := i18n.T("herdr.remoteScreen.more", "Screen options")
	b := z6Title(c, p, hdtGhost(c, hdtIconEllipsis, 26, 13, radiusMd, p.MutedForeground, p.Foreground, p.Muted, tip, false), tip)
	b.Menu(func(m *ui.Menu) {
		m.Submenu(i18n.T("herdr.remoteScreen.quality", "Quality"), func(m *ui.Menu) {
			for _, q := range hdtRemoteQualities {
				label := i18n.T("herdr.remoteScreen."+q.key, q.title) + "  " + hdtQualityDetail(q.q)
				if m.Item(label).Radio(q.id == st.quality).Chosen() {
					artPrefSet(hdtRemoteQualityPref, q.id)
					st.quality = q.id
					st.live.SetQuality(q.q)
				}
			}
		})
		if len(ls.Displays) > 1 {
			m.Submenu(i18n.T("herdr.remoteScreen.display", "Display"), func(m *ui.Menu) {
				for _, d := range ls.Displays {
					label := fmt.Sprintf("%s  %.0f×%.0f", d.Name, d.Width, d.Height)
					if m.Item(label).Radio(d.ID == ls.DisplayID).Chosen() && d.ID != ls.DisplayID {
						s := a.hdt()
						s.remoteDisplay[pane.HostID] = d.ID
						delete(s.remoteWin, pane.HostID)
						a.hdtRedraw()
					}
				}
			})
		}
		// The shown display's resolution, as System Settings → Displays
		// sets it there: sizes in points ("looks like"), the current one marked.
		if modes := ls.Modes; len(modes) > 1 && ls.ModesDisplay == ls.DisplayID && st.window == 0 {
			m.Submenu(i18n.T("herdr.remoteScreen.resolution", "Resolution"), func(m *ui.Menu) {
				for _, md := range modes {
					label := fmt.Sprintf("%.0f × %.0f", md.Width, md.Height)
					if m.Item(label).Radio(md.Current).Chosen() && !md.Current {
						st.live.SetDisplayMode(md)
					}
				}
			})
		}
		m.Submenu(i18n.T("herdr.remoteScreen.sendKeys", "Send Keys"), func(m *ui.Menu) {
			for _, k := range hdtRemoteSendKeys {
				if m.Item(i18n.T("herdr.remoteScreen."+k.key, k.title)).Chosen() {
					st.live.Key(k.combo)
					st.focusReq = true
				}
			}
			if runtime.GOOS == "darwin" { // Windows keeps Alt+Tab to itself
				m.Separator()
				m.Item(i18n.T("herdr.remoteScreen.substitutes", "⌥Tab sends ⌘Tab, ⌃⌘Space sends ⌘Space")).Disabled(true)
			}
		})
		m.Separator()
		// That computer's own monitors black while this one looks, as on the
		// phones (Discord: rgg). Only where the computer knows how.
		if !st.self && ls.Privacy != "" {
			// Checked while it is asked for, also where it couldn't be put
			// up, or that choice could never be turned off; unchecked once
			// someone there lifted it.
			want := artPrefBool(hdtRemotePrivacyPref+pane.HostID, false)
			shown := want && ls.Privacy != "dismissed"
			if m.Item(i18n.T("herdr.remoteScreen.privacy", "Privacy Screen")).Checked(shown).Chosen() {
				artPrefSet(hdtRemotePrivacyPref+pane.HostID, !shown)
				st.live.SetPrivacy(!shown)
			}
			switch {
			case want && ls.Privacy == "dismissed":
				m.Item(i18n.T("herdr.remoteScreen.privacyLifted", "Turned off at the computer")).Disabled(true)
			case want && ls.Privacy == "unsupported":
				m.Item(i18n.T("herdr.remoteScreen.privacyFailed", "This computer couldn’t turn on the privacy screen")).Disabled(true)
			}
		}
		if !st.self {
			// The same screen in a browser here, for an agent that drives
			// one (Discord: Alex).
			if m.Item(i18n.T("herdr.remoteScreen.openInBrowser", "Open in Browser")).Chosen() {
				if u, err := hdmRemote().ScreenPageURL(pane.HostID, st.display, st.window); err == nil {
					openExternal(u)
				} else {
					log.Printf("remote screen page: %v", err)
				}
			}
		}
		if m.Item(i18n.T("herdr.remoteScreen.stats", "Show Stats")).Checked(st.stats.on).Chosen() {
			st.stats.on = !st.stats.on
			artPrefSet(hdtRemoteStatsPref, st.stats.on)
		}
	})
}

const hdtRemoteStatsPref = "herdr-remote-screen-stats"

// hdtRemotePrivacyPref + a computer's id keeps the last choice for it: black
// monitors asked for at one computer are no wish for another's.
const hdtRemotePrivacyPref = "herdr-remote-screen-privacy:"

// hdtRemoteWorkspaces is the shown monitor's workspaces (Hyprland, Sway) as
// a row of buttons, like the bar on that desk: the one on screen marked, a
// click shows another. Nothing where the desktop has none.
func hdtRemoteWorkspaces(c *ui.Context, p *theme.Palette, st *hdtRemoteState, ls herdr.ScreenLiveState) {
	if len(ls.Workspaces) < 2 || st.live == nil {
		return
	}
	ui.Row(c).AlignItems(ui.Center).Gap(2).Shrink(0).Children(func() {
		for _, w := range ls.Workspaces {
			tip := i18n.T("herdr.remoteScreen.workspace", "Workspace {{name}}", "name", w.Name)
			if len(w.Apps) > 0 {
				tip = i18n.T("herdr.remoteScreen.workspaceApps", "Workspace {{name}}: {{apps}}", "name", w.Name, "apps", strings.Join(w.Apps, ", "))
			}
			b := ui.ButtonBase(c.Key("ws-"+w.ID)).Height(22.75).MinWidth(22.75).MaxWidth(120).Padding(0, 6.5).
				Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Label(tip)
			switch {
			case w.Active:
				b.Background(p.Muted)
			case b.Hovered():
				b.Background(rowHover(p))
			}
			b.Transition(colorFade(hoverDuration))
			z6Title(c, p, b, tip)
			if b.Clicked() && !w.Active {
				st.live.Workspace(w.ID)
			}
			fg := p.MutedForeground
			if w.Active {
				fg = p.Foreground
			} else if len(w.Apps) == 0 {
				fg = p.MutedForeground.Alpha(0.6)
			}
			name := w.Name
			b.Children(func() {
				ui.Text(c, name).FontSize(12).FontWeight(500).TextColor(fg).MaxLines(1).MinWidth(0)
			})
		}
	})
}
