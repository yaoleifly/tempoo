package app

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// TTSSettings.tsx + ReadAloudSettings.tsx: the Read Aloud group of the
// Voice page (settings_whisper.go), as grouped rows. The provider, the
// engine, two auto-speak switches, and a Voices group with a row per
// on-device voice (sherpa-onnx) that downloads (progress from the
// /api/tts/speech/events SSE stream), tests (split + synthesize + play,
// like lib/ttsPlayer.ts) and removes it.

type ttsVoice struct{ lang, labelKey, label, sample string }

var ttsVoices = []ttsVoice{
	{"zh", "settings.readAloud.voiceChinese", "Chinese", "你好，这是一个语音测试。"},
	{"en", "settings.readAloud.voiceEnglish", "English", "Hello, this is a voice test."},
}

type ttsDownload struct {
	downloaded, total, bytesPerSec float64
	loading                        bool
}

type ttsState struct {
	poll      g5Poller
	status    *api.TTSModelStatus
	progress  map[string]ttsDownload
	requested map[string]bool
	removing  map[string]bool

	// The SSE subscription lives while the page is shown (ttsPageLeft).
	sseCancel context.CancelFunc

	mu       sync.Mutex
	playID   string
	playStat string // "", "loading", "playing"
	playGen  int
	player   *audio.Player
	z2dec    *z2TtsDec // the pipeline's queue (z2_tts.go)
}

// ttsPlayers holds each App's one lib/ttsPlayer.ts: the message Read
// aloud buttons and the voice Test buttons share it, so starting one stops
// the other, as do the page's unmount and a voice removal.
var ttsPlayers sync.Map // *App → *ttsState

func (a *App) ttsPlayer() *ttsState {
	v, _ := ttsPlayers.LoadOrStore(a, &ttsState{})
	return v.(*ttsState)
}

func (a *App) ttsSections(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[ttsState](s, "tts")
	T := i18n.T
	if st.sseCancel == nil {
		a.ttsSubscribe(st)
	}
	// refreshStatus on mount; afterwards only on events and actions.
	if !st.poll.done {
		a.ttsRefresh(st)
	}
	lang := "en"
	if i18n.Language() == "zh" {
		lang = "zh"
	}
	// settings_speechprov.go: a cloud provider (with its key) reads aloud
	// on the server instead of the on-device voice.
	cloud := s.ttsCloudProvider()
	sp, _ := speechProviderByID(cloud)
	available := cloud != "" || st.status == nil || st.status.Available
	title := T("settings.speechProviders.readAloud", "Read Aloud")

	{
		sGroup(c.Key("tts-card"), p, title, func() {
			a2Mark(c, p, "settings-tts-provider", sRowOf(c.Key("provider"), p, sRowSpec{
				title: T("settings.speechProviders.provider", "Provider"),
				control: func() {
					if v, ok := s.rowSelect(c, p, "tts-provider", cloud, speechProviderOpts(selOpt{"", T("settings.speechProviders.onDevice", "On-device")}, true)); ok {
						ttsPickProvider(s, v)
					}
				}}))
			if cloud != "" {
				if cloud == speechOpenAICompat {
					s.ttsOpenAICompatRows(c, p, sp, "settings-tts-key")
				} else {
					s.speechKeyRows(c, p, sp, "settings-tts-key")
				}
				if speechHasVoiceList(cloud) {
					s.speechVoiceRow(c, p, cloud)
				}
				if s.ttsKeyReady(cloud) {
					a.ttsCloudTestRow(c, p, lang)
				}
			} else {
				if !available {
					sBlock(c.Key("na"), p, func() {
						ui.Text(c, T("settings.readAloud.notAvailable", "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
					})
				}
				// gc1_tts_engines.go: the voice engine and reference voice, in
				// a block of their own once the server says it has engines.
				if e := a.gc1Tts().engines; e != nil && e.Supported {
					a2Mark(c, p, "settings-tts-engine", sBlock(c.Key("engine"), p, func() { a.gc1TtsEngines(c, p) }))
				} else {
					a.gc1TtsEngines(c, p) // loads the engines; draws nothing yet
				}
			}
			for _, k := range []string{"autoReadReplies", "readNotifications"} {
				title := T("settings.readAloud."+k, "")
				anchor := map[string]string{"autoReadReplies": "settings-tts-auto-read", "readNotifications": "settings-tts-read-notifications"}[k]
				var reset func()
				if available {
					reset = s.resetFor("tts." + k)
				}
				a2Mark(c, p, anchor, sRowOf(c.Key(k), p, sRowSpec{
					title: title, desc: T("settings.readAloud."+k+"Desc", ""), reset: reset,
					control: func() {
						box := ui.Box(c)
						if !available {
							box.Opacity(0.5).IgnoreInput(true)
						}
						box.Children(func() {
							on := s.on("tts." + k)
							if sSwitch(c, p, title, on) {
								a2TTSSet(s, k, !on) // a2_settings.go: the whole tts object
								if !on && cloud == "" {
									a.ttsEnsure(st, lang, false)
								}
							}
						})
					}}))
			}
		})
		if cloud != "" {
			if cloud != speechOpenAICompat {
				s.speechAdvanced(c, p, "tts", sp, true)
			}
			return
		}
		a2Mark(c, p, "settings-tts-voices", sGroup(c.Key("voices"), p, T("settings.readAloud.voices", "Voices"), func() {
			for _, v := range ttsVoices {
				installed := st.status != nil && ((v.lang == "zh" && st.status.Zh) || (v.lang == "en" && st.status.En))
				a.ttsVoiceRow(c.Key(v.lang), p, st, v, installed, available)
			}
		}))
	}
}

// ttsCloudTestRow speaks a sample with the cloud provider, through the
// same split + synthesize as a message's Read aloud.
func (a *App) ttsCloudTestRow(c *ui.Context, p *theme.Palette, lang string) {
	T := i18n.T
	sample := ttsVoices[1].sample
	if lang == "zh" {
		sample = ttsVoices[0].sample
	}
	pl := a.ttsPlayer()
	pl.mu.Lock()
	status := ""
	if pl.playID == "tts-test-cloud" {
		status = pl.playStat
	}
	pl.mu.Unlock()
	sRowOf(c.Key("cloud-test"), p, sRowSpec{title: T("settings.speechProviders.tryVoice", "Try the Voice"), control: func() {
		icon, spin := siTtsPlay, false
		label := T("settings.readAloud.test", "Test")
		switch status {
		case "loading":
			icon, spin = siTtsLoaderCircle, true
		case "playing":
			icon = siTtsSquare
		}
		if status != "" {
			label = T("common.stop", "Stop")
		}
		if g5Button(c.Key("test"), p, g5Btn{v: g5Outline, sm: true, icon: icon, spin: spin, iconSize: 9.75, iconGap: 3.25}, label).Clicked() {
			a.ttsToggleSpeak(pl, "tts-test-cloud", sample)
		}
	}})
}

func (a *App) ttsVoiceRow(c *ui.Context, p *theme.Palette, st *ttsState, v ttsVoice, installed, available bool) {
	T := i18n.T
	dl, hasDL := st.progress[v.lang]
	downloading := hasDL || st.requested[v.lang]
	testID := "tts-test-" + v.lang
	pl := a.ttsPlayer()
	pl.mu.Lock()
	testStatus := ""
	if pl.playID == testID {
		testStatus = pl.playStat
	}
	pl.mu.Unlock()
	percent := float32(0)
	if hasDL && dl.total > 0 {
		percent = float32(math.Min(100, math.Floor(dl.downloaded/dl.total*100)))
	}

	sRowOf(c, p, sRowSpec{title: T(v.labelKey, v.label),
		badge: func() {
			pill := ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Padding(sgChipPadY, sgChipPadX).Radius(9.5)
			if installed {
				fg := g5Green600
				if p.Dark {
					fg = g5Green400
				}
				pill.Background(g5Green500.Alpha(0.15)).Children(func() {
					ui.Icon(c, siTtsCheck).Size(9.75, 9.75).TextColor(fg)
					ui.Text(c, T("settings.readAloud.installed", "Installed")).FontSize(11).LineHeight(15.7143 / 11).TextColor(fg)
				})
			} else {
				pill.Background(p.Muted).Children(func() {
					ui.Text(c, T("settings.readAloud.notInstalled", "Not installed")).FontSize(11).LineHeight(15.7143 / 11).TextColor(p.MutedForeground)
				})
			}
		},
		control: func() {
			switch {
			case downloading:
				label := T("settings.readAloud.starting", "Starting…")
				if hasDL {
					if dl.loading {
						label = T("settings.readAloud.loading", "Loading…")
					} else {
						label = fmt.Sprintf("%d%%", int(percent))
					}
				}
				ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
					g5Spinner(c, 9.75, p.MutedForeground)
					ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				})
			case installed:
				icon, spin := siTtsPlay, false
				switch testStatus {
				case "loading":
					icon, spin = siTtsLoaderCircle, true
				case "playing":
					icon = siTtsSquare
				}
				label := T("settings.readAloud.test", "Test")
				if testStatus != "" {
					label = T("common.stop", "Stop")
				}
				if g5Button(c.Key("test"), p, g5Btn{v: g5Outline, sm: true, icon: icon, spin: spin, iconSize: 9.75, iconGap: 3.25, disabled: !available}, label).Clicked() {
					a.ttsToggleSpeak(a.ttsPlayer(), testID, v.sample)
				}
				icon, spin = siTtsTrash2, false
				if st.removing[v.lang] {
					icon, spin = siTtsLoaderCircle, true
				}
				if g5Button(c.Key("remove"), p, g5Btn{v: g5DestructiveOutline, sm: true, icon: icon, spin: spin, iconSize: 9.75,
					disabled: st.removing[v.lang], title: T("settings.readAloud.removeVoice", "Remove this voice")}, "").Clicked() {
					a.ttsRemove(st, v.lang)
				}
			default:
				if g5Button(c.Key("download"), p, g5Btn{v: g5Outline, sm: true, icon: siTtsDownload, iconSize: 9.75, iconGap: 3.25, disabled: !available},
					T("settings.readAloud.download", "Download")).Clicked() {
					a.ttsEnsure(st, v.lang, true)
				}
			}
		},
		below: func() {
			if downloading {
				detail := T("settings.readAloud.starting", "Starting…")
				switch {
				case hasDL && dl.loading:
					detail = T("settings.readAloud.preparingVoice", "")
				case hasDL && dl.total > 0:
					detail = T("settings.readAloud.downloadOf", "{{downloaded}} of {{total}}", "downloaded", ttsMB(dl.downloaded), "total", ttsMB(dl.total))
					if sp := ttsSpeed(dl.bytesPerSec); sp != "" {
						detail += " · " + sp
					}
				}
				ui.Column(c).Gap(sgTextY).Children(func() {
					pct := percent
					if hasDL && dl.loading {
						pct = 100
					}
					g5Progress(c, p, 4.875, pct, hasDL && dl.loading)
					ui.Text(c, detail).FontSize(11).LineHeight(15.7143 / 11).TextColor(p.MutedForeground)
				})
			}
		}})
}

func (a *App) ttsRefresh(st *ttsState) {
	st.poll.kick()
	st.poll.poll(a, time.Hour, func() func() {
		s, err := a.client.TTSModelStatus(a.ctx)
		if err != nil {
			return nil
		}
		return func() { st.status = &s }
	})
}

// ttsEnsure downloads a voice. From a row it shows "Starting…" until the
// first progress event (requested); from a switch it is a silent prefetch.
func (a *App) ttsEnsure(st *ttsState, lang string, fromRow bool) {
	if fromRow {
		if st.requested == nil {
			st.requested = map[string]bool{}
		}
		st.requested[lang] = true
	}
	go func() {
		_ = a.client.TTSEnsureModel(a.ctx, lang)
		a.update(func() {
			if fromRow {
				delete(st.requested, lang)
			}
			a.ttsRefresh(st)
		})
	}()
}

func (a *App) ttsRemove(st *ttsState, lang string) {
	if st.removing == nil {
		st.removing = map[string]bool{}
	}
	st.removing[lang] = true
	a.ttsStop(a.ttsPlayer())
	go func() {
		_ = a.client.TTSDeleteModel(a.ctx, lang)
		a.update(func() {
			delete(st.removing, lang)
			a.ttsRefresh(st)
		})
	}()
}

// ttsSubscribe opens the events stream, until ttsPageLeft.
func (a *App) ttsSubscribe(st *ttsState) {
	ctx, cancel := context.WithCancel(a.ctx)
	st.sseCancel = cancel
	go a2Reconnect(ctx, func() { // EventSource reconnects on a drop
		_ = a.client.TTSEvents(ctx, func(ev api.TTSEvent) {
			a.update(func() {
				if ev.Engine != "" { // gc1_tts_engines.go: an engine-* event
					a.gc1TtsSettingsEvent(ev)
					if ev.Type != "engine-progress" {
						// An engine installed/removed/failed changes which voices can read.
						a.ttsRefresh(st)
					}
					return
				}
				switch ev.Type {
				case "download-progress":
					if st.progress == nil {
						st.progress = map[string]ttsDownload{}
					}
					st.progress[ev.Lang] = ttsDownload{ev.Downloaded, ev.Total, ev.BytesPerSec, ev.Total > 0 && ev.Downloaded >= ev.Total}
				case "model-ready", "model-error", "model-cancelled":
					delete(st.progress, ev.Lang)
					a.ttsRefresh(st)
				}
			})
		})
	})
}

func init() { a2Leave["whisper"] = (*App).ttsPageLeft }

// ttsPageLeft is the Read Aloud group's unmount, when the Settings window
// leaves the Voice page or closes: the events stream ends and a voice
// test still playing stops (a message's Read aloud plays on). It used to
// be a watchdog that took a second without a frame drawn for the
// unmount, but nothing redraws the page while a test plays, so it cut
// every test clip off after about a second (X: @gpt666666).
func (a *App) ttsPageLeft() {
	st, ok := a.sw.pages["tts"].(*ttsState)
	if !ok {
		return
	}
	if st.sseCancel != nil {
		st.sseCancel()
		st.sseCancel = nil
	}
	st.poll = g5Poller{}
	pl := a.ttsPlayer()
	pl.mu.Lock()
	test := strings.HasPrefix(pl.playID, "tts-test-")
	pl.mu.Unlock()
	if test {
		a.ttsStop(pl)
	}
}

func (a *App) ttsStop(st *ttsState) {
	st.mu.Lock()
	st.playGen++
	z2TtsFadeOut(st.player, st.z2dec)
	st.playID, st.playStat, st.player, st.z2dec = "", "", nil, nil
	st.mu.Unlock()
}

func ttsMB(b float64) string { return fmt.Sprintf("%.1f MB", b/(1024*1024)) }

func ttsSpeed(bps float64) string {
	switch {
	case bps <= 0:
		return ""
	case bps < 1024*1024:
		return fmt.Sprintf("%.0f KB/s", bps/1024)
	}
	return fmt.Sprintf("%.1f MB/s", bps/(1024*1024))
}
