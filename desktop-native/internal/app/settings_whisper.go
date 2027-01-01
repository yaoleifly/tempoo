package app

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Voice page: Speech Input (WhisperSettings.tsx) and Read Aloud
// (settings_tts.go) as two groups of one page, each with its own fold
// under it (X: @gpt666666: the two were split apart, Text-to-Speech under
// More). Speech Input is the enable switch and, while on, the provider,
// the model and language and a recognition test, then the Available
// Models fold, whose rows download, show progress and delete the local
// Whisper models. GET /api/whisper/models is polled every 1s.

func init() {
	settingsPages["whisper"] = (*App).settingsWhisper
	settingsDefaults["whisper.model"] = "base"
	settingsDefaults["whisper.language"] = "auto"
}

type whisperModel struct {
	id, name, size string
	descKey, desc  string // settings.whisper.models.<descKey>
}

// whisperModels is WHISPER_MODELS. The .en ones hear English only.
var whisperModels = []whisperModel{
	{"large-v3-turbo", "Large V3 Turbo", "1.6 GB", "turbo", "Fast and accurate, the best choice for most"},
	{"tiny", "Tiny", "75 MB", "tiny", "Fastest, least accurate"},
	{"tiny.en", "Tiny", "75 MB", "tiny", "Fastest, least accurate"},
	{"base", "Base", "142 MB", "base", "Quick, good for everyday use"},
	{"base.en", "Base", "142 MB", "base", "Quick, good for everyday use"},
	{"small", "Small", "466 MB", "small", "More accurate"},
	{"small.en", "Small", "466 MB", "small", "More accurate"},
	{"medium", "Medium", "1.5 GB", "medium", "Very accurate"},
	{"medium.en", "Medium", "1.5 GB", "medium", "Very accurate"},
	{"large-v3", "Large V3", "3.1 GB", "large", "Most accurate, slowest"},
}

// whisperLanguages is WHISPER_LANGUAGES, after "auto".
var whisperLanguages = []selOpt{
	{"en", "English"}, {"zh", "中文"}, {"ja", "日本語"}, {"ko", "한국어"},
	{"de", "Deutsch"}, {"fr", "Français"}, {"es", "Español"}, {"pt", "Português"}, {"ru", "Русский"},
	{"it", "Italiano"}, {"nl", "Nederlands"}, {"pl", "Polski"}, {"tr", "Türkçe"}, {"ar", "العربية"},
	{"hi", "हिन्दी"}, {"vi", "Tiếng Việt"}, {"th", "ไทย"},
}

type whisperStatus struct {
	downloaded, downloading bool
	progress, speed, eta    float64
	err                     string
}

type whisperState struct {
	poll     g5Poller
	statuses map[string]whisperStatus
	// pending are the Downloads clicked whose POST has not come back: a
	// poll from before it must not put the row back to Download (or an
	// old failure).
	pending map[string]bool
	// Test Recognition: running, and what was heard, or why not.
	testBusy bool
	testFor  string // the provider tested: another's answer is not shown
	testOK   bool
	testText string
	testMsg  string
}

func (a *App) settingsWhisper(c *ui.Context, p *theme.Palette) {
	sgStack(c, func() {
		a.whisperSections(c, p)
		a.ttsSections(c, p)
	})
}

func (a *App) whisperSections(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[whisperState](s, "whisper")
	T := i18n.T
	client := a.client
	st.poll.poll(a, time.Second, func() func() {
		m, err := client.WhisperModels(a.ctx)
		if err != nil {
			return nil
		}
		return func() {
			next := map[string]whisperStatus{}
			for _, w := range whisperModels {
				d, downloading := m.DownloadingModels[w.id]
				ws := whisperStatus{downloading: downloading, progress: d.Progress, speed: d.Speed, eta: d.ETA}
				for _, id := range m.DownloadedModels {
					ws.downloaded = ws.downloaded || id == w.id
				}
				switch {
				case st.pending[w.id]:
					ws = st.statuses[w.id]
				case !ws.downloading && !ws.downloaded:
					// A download that failed in the background shows why,
					// instead of the row quietly going back to Download.
					ws.err = m.FailedModels[w.id]
				}
				next[w.id] = ws
			}
			st.statuses = next
		}
	})
	var downloaded []whisperModel
	for _, w := range whisperModels {
		if st.statuses[w.id].downloaded {
			downloaded = append(downloaded, w)
		}
	}
	model := s.str("whisper.model")
	if model == "" {
		model = "base"
	}
	sGroup(c.Key("whisper"), p, T("settings.groups.recognition", "Speech input"), func() {
		s.toggleRow(c, p, "settings-whisper-enabled", "whisper.enabled", T("settings.whisper.enableWhisper", "Enable speech input"),
			T("settings.whisper.enableWhisperDesc", ""), false)
		if !s.on("whisper.enabled") {
			return
		}
		// settings_speechprov.go: on-device Whisper or a cloud provider.
		provider := s.str("whisper.provider")
		if !speechSTTProvider(provider) {
			provider = "local"
		}
		a2Mark(c, p, "settings-whisper-provider", sRowOf(c.Key("provider"), p, sRowSpec{
			title: T("settings.speechProviders.provider", "Provider"),
			control: func() {
				if v, ok := s.rowSelect(c, p, "whisper-provider", provider, speechProviderOpts(selOpt{"local", T("settings.speechProviders.whisperLocal", "On-device Whisper")}, false)); ok {
					s.set("whisper.provider", v)
				}
			}}))
		if sp, ok := speechProviderByID(provider); ok {
			s.speechKeyRows(c, p, sp, "settings-whisper-key")
			if s.speechKeyReady(sp.id) {
				a.speechInputTestRow(c, p, st, sp)
			}
		} else {
			s.whisperModelRow(c, p, downloaded, model)
			if len(downloaded) > 0 {
				a.speechInputTestRow(c, p, st, speechProvider{id: "local"})
			}
		}
		lang := s.str("whisper.language")
		if lang == "" {
			lang = "auto"
		}
		a2Mark(c, p, "settings-whisper-language", sRowOf(c.Key("language"), p, sRowSpec{
			title: T("settings.whisper.language", "Recognition language"), reset: s.resetFor("whisper.language"),
			control: func() {
				opts := append([]selOpt{{"auto", T("settings.whisper.autoDetect", "Detect automatically")}}, whisperLanguages...)
				if v, ok := s.rowSelect(c, p, "whisper-language", lang, opts); ok {
					s.set("whisper.language", v)
				}
			}}))
	})
	if !s.on("whisper.enabled") {
		return
	}
	if sp, ok := speechProviderByID(s.str("whisper.provider")); ok && sp.stt() {
		if sp.sttModel != "" && sp.id != speechOpenAICompat || sp.id == "dashscope" {
			s.speechAdvanced(c, p, "whisper", sp, false)
		}
		return
	}
	if sCap != nil { // no settings among the models
		return
	}
	// The model list folds away once there is a model to pick; it
	// opens by itself while there is none, or a download is going.
	open := st.poll.done && len(downloaded) == 0
	for _, ws := range st.statuses {
		open = open || ws.downloading || ws.err != ""
	}
	sFold(c.Key("whisper-models"), p, "whisper-models", T("settings.whisper.availableModels", "Available models"), nil, open, func() {
		if !st.poll.done {
			sLoadingRow(c, p)
			return
		}
		for _, w := range whisperModels {
			a.whisperRow(c, p, st, w, model)
		}
	})
}

// whisperModelRow is the Active Model row: the downloaded models to pick
// from.
func (s *settingsWindow) whisperModelRow(c *ui.Context, p *theme.Palette, downloaded []whisperModel, model string) {
	T := i18n.T
	var opts []selOpt
	cur := ""
	for _, w := range downloaded {
		opts = append(opts, selOpt{w.id, w.label()})
		if w.id == model {
			cur = model
		}
	}
	spec := sRowSpec{title: T("settings.whisper.selectedModel", "Active model"), reset: s.resetFor("whisper.model"), control: func() {
		if v, ok := s.rowSelect(c, p, "whisper-model", cur, opts); ok {
			s.set("whisper.model", v)
		}
	}}
	if len(downloaded) == 0 {
		spec.reset, spec.control = nil, func() { sValue(c, p, T("settings.whisper.noModelsDownloaded", "None downloaded")) }
	}
	a2Mark(c, p, "settings-whisper-model", sRowOf(c.Key("model"), p, spec))
}

// whisperRow is one model that can be kept on this computer.
func (a *App) whisperRow(c *ui.Context, p *theme.Palette, st *whisperState, w whisperModel, selected string) {
	T := i18n.T
	ws := st.statuses[w.id]
	v := voiceItem{name: w.label(), sub: w.size + " · " + T("settings.whisper.models."+w.descKey, w.desc), installed: ws.downloaded,
		loading: ws.downloading, pct: float32(ws.progress), figure: fmt.Sprintf("%d%%", int(math.Round(ws.progress))),
		detail:   T("settings.whisper.calculating", "Calculating…"),
		download: func() { a.whisperDownload(st, w.id) },
		remove: func() {
			a.g5Confirm(T("settings.whisper.deleteConfirm", "Are you sure you want to delete this model?"), func() {
				a.whisperDelete(st, w.id, selected)
			})
		},
		removeLabel: T("common.delete", "Delete")}
	if ws.speed != 0 {
		v.detail = whisperBytes(ws.speed) + "/s · " + whisperETA(ws.eta) + " " + T("settings.whisper.remaining", "remaining")
	}
	if ws.err != "" {
		v.err = T("settings.whisper.downloadFailed", "Download failed") + ": " + ws.err
	}
	voiceItemRow(c, p, w.id, v)
}

func (a *App) whisperDownload(st *whisperState, id string) {
	ws := st.statuses[id]
	ws.downloading, ws.progress, ws.err = true, 0, ""
	whisperPut(st, id, ws)
	if st.pending == nil {
		st.pending = map[string]bool{}
	}
	st.pending[id] = true
	client := a.client
	go func() {
		err := client.WhisperDownloadModel(a.ctx, id)
		a.update(func() {
			delete(st.pending, id)
			if err == nil {
				return
			}
			ws := st.statuses[id]
			ws.downloading, ws.err = false, d6ErrText(err)
			whisperPut(st, id, ws)
		})
	}()
}

func (a *App) whisperDelete(st *whisperState, id, selected string) {
	client := a.client
	go func() {
		if client.WhisperDeleteModel(a.ctx, id) != nil {
			return
		}
		a.update(func() {
			if selected == id {
				next := "base"
				for _, w := range whisperModels {
					if st.statuses[w.id].downloaded && w.id != id {
						next = w.id
						break
					}
				}
				a.sw.set("whisper.model", next)
			}
			whisperPut(st, id, whisperStatus{})
		})
	}()
}

func whisperPut(st *whisperState, id string, ws whisperStatus) {
	if st.statuses == nil {
		st.statuses = map[string]whisperStatus{}
	}
	st.statuses[id] = ws
}

// whisperBytes is formatBytes.
func whisperBytes(b float64) string {
	if b == 0 {
		return "0 B"
	}
	sizes := []string{"B", "KB", "MB", "GB"}
	i := int(math.Floor(math.Log(b) / math.Log(1024)))
	i = max(0, min(i, len(sizes)-1))
	return fmt.Sprintf("%.1f %s", b/math.Pow(1024, float64(i)), sizes[i])
}

// whisperETA is formatEta.
func whisperETA(sec float64) string {
	switch {
	case sec <= 0 || math.IsInf(sec, 0) || math.IsNaN(sec):
		return "--"
	case sec < 60:
		return fmt.Sprintf("%ds", int(math.Round(sec)))
	case sec < 3600:
		return fmt.Sprintf("%dm %ds", int(sec/60), int(math.Round(math.Mod(sec, 60))))
	}
	return fmt.Sprintf("%dh %dm", int(sec/3600), int(math.Round(math.Mod(sec, 3600)/60)))
}

// speechTestLang is what speechTestClip (bigfiles.go) speaks.
const speechTestLang = "zh"

// speechInputTestRow is Test Recognition: a known clip through the
// provider picked, with the keys as typed (POST /api/speech/test), or
// through the on-device Whisper model picked, and what it heard, or why
// it could not (X: @gpt666666: the button said Try the Voice, and sent
// only silence). A key that only fails at the first dictation is found
// here (Discord: Kong).
func (a *App) speechInputTestRow(c *ui.Context, p *theme.Palette, st *whisperState, sp speechProvider) {
	T := i18n.T
	s := &a.sw
	spec := sRowSpec{title: T("settings.speechProviders.testRecognition", "Test recognition"), control: func() {
		var icon *ui.SVG
		if st.testBusy {
			icon = siTtsLoaderCircle
		}
		if sButtonIcon(c.Key("test"), p, btnOutlineSm, icon, st.testBusy, T("settings.speechProviders.test", "Test"), st.testBusy).Clicked() && !st.testBusy {
			a.speechTestRun(s, st, sp)
		}
	}}
	switch {
	case st.testBusy || st.testFor != sp.id:
	case st.testMsg != "":
		spec.alert = st.testMsg
	case st.testOK && st.testText == "":
		spec.desc = T("settings.speechProviders.heardNothing", "Connected, but nothing was recognized")
	case st.testOK:
		spec.desc = "“" + st.testText + "”"
	}
	a2Mark(c, p, "settings-whisper-test", sRowOf(c.Key("speech-test"), p, spec))
}

// speechTestRun starts Test Recognition; the answer lands in st.
func (a *App) speechTestRun(s *settingsWindow, st *whisperState, sp speechProvider) {
	client := a.client
	if client == nil {
		return
	}
	st.testBusy, st.testFor, st.testOK, st.testText, st.testMsg = true, sp.id, false, "", ""
	done := func(text string, err error) {
		a.update(func() {
			st.testBusy, st.testOK, st.testText, st.testMsg = false, err == nil, text, ""
			if err != nil {
				st.testMsg = d6ErrText(err)
			}
		})
	}
	if sp.id == "local" {
		model := s.str("whisper.model")
		if model == "" {
			model = "base"
		}
		// The dictation's helper (speech.go), so the model stays loaded
		// for the next dictation.
		if a.sp.tr == nil {
			a.sp.tr = spNewTranscriber(a.ctx)
		}
		tr := a.sp.tr
		go func() {
			status, err := client.SpeechStatus(a.ctx)
			if err == nil && !slices.Contains(status.DownloadedModels, model) {
				err = errors.New(i18n.T("speech.modelNotDownloaded", "Speech model not downloaded. Go to Settings > Speech to download."))
			}
			if err == nil {
				err = tr.Init(spModelPath(status.ModelsDir, model))
			}
			text := ""
			if err == nil {
				text, err = tr.Transcribe(speechTestClip(), speechTestLang)
			}
			done(strings.TrimSpace(text), err)
		}()
		return
	}
	prefix := "speechProviders." + sp.id + "."
	config := map[string]any{}
	for _, k := range []string{"apiKey", "appId", "region", "sttModel", "baseUrl"} {
		if v := strings.TrimSpace(s.str(prefix + k)); v != "" {
			config[k] = v
		}
	}
	go func() {
		ok, text, msg, err := client.SpeechTest(a.ctx, sp.id, config, speechTestClip(), speechTestLang)
		if err == nil && !ok {
			err = errors.New(msg)
		}
		done(strings.TrimSpace(text), err)
	}()
}

// label is the model's name as the page shows it.
func (w whisperModel) label() string {
	if strings.HasSuffix(w.id, ".en") {
		return w.name + " (" + i18n.T("settings.readAloud.voiceEnglish", "English") + ")"
	}
	return w.name
}
