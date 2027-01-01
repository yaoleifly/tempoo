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

	sGroup(c.Key("tts-card"), p, T("settings.speechProviders.readAloud", "Read aloud"), func() {
		na := ""
		if !available {
			na = T("settings.readAloud.notAvailable", "")
		}
		a2Mark(c, p, "settings-tts-provider", sRowOf(c.Key("provider"), p, sRowSpec{
			title: T("settings.speechProviders.provider", "Provider"), alert: na,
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
				sample := ttsVoices[1].sample
				if lang == "zh" {
					sample = ttsVoices[0].sample
				}
				sRowOf(c.Key("cloud-test"), p, sRowSpec{title: T("settings.speechProviders.tryVoice", "Try the voice"), control: func() {
					a.voiceTestButton(c, p, "tts-test-cloud", sample, false)
				}})
			}
		} else {
			a.gc1TtsEngines(c, p) // gc1_tts_engines.go
		}
		for _, k := range []string{"autoReadReplies", "readNotifications"} {
			title := T("settings.readAloud."+k, "")
			anchor := map[string]string{"autoReadReplies": "settings-tts-auto-read", "readNotifications": "settings-tts-read-notifications"}[k]
			var reset func()
			if available {
				reset = s.resetFor("tts." + k)
			}
			a2Mark(c, p, anchor, sRowOf(c.Key(k), p, sRowSpec{title: title, reset: reset, control: func() {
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
			a.ttsVoiceRow(c, p, st, v, installed, available)
		}
	}))
}

// ttsVoiceRow is one on-device voice.
func (a *App) ttsVoiceRow(c *ui.Context, p *theme.Palette, st *ttsState, v ttsVoice, installed, available bool) {
	T := i18n.T
	dl, hasDL := st.progress[v.lang]
	it := voiceItem{name: T(v.labelKey, v.label), installed: installed, off: !available,
		loading: hasDL || st.requested[v.lang], figure: T("settings.readAloud.starting", "Starting…"),
		download:    func() { a.ttsEnsure(st, v.lang, true) },
		tail:        func() { a.voiceTestButton(c.Key(v.lang), p, "tts-test-"+v.lang, v.sample, !available) },
		remove:      func() { a.ttsRemove(st, v.lang) },
		removing:    st.removing[v.lang],
		removeLabel: T("settings.readAloud.removeVoice", "Remove this voice")}
	switch {
	case hasDL && dl.loading:
		it.figure, it.detail, it.pulse = T("settings.readAloud.loading", "Loading…"), T("settings.readAloud.preparingVoice", ""), true
	case hasDL:
		if dl.total > 0 {
			it.pct = float32(math.Min(100, math.Floor(dl.downloaded/dl.total*100)))
			it.detail = T("settings.readAloud.downloadOf", "{{downloaded}} of {{total}}", "downloaded", ttsMB(dl.downloaded), "total", ttsMB(dl.total))
			if sp := ttsSpeed(dl.bytesPerSec); sp != "" {
				it.detail += " · " + sp
			}
		}
		it.figure = fmt.Sprintf("%d%%", int(it.pct))
	}
	voiceItemRow(c, p, "voice-"+v.lang, it)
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
