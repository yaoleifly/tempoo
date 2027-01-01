package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Cloud speech providers (electron/speech): Deepgram, Soniox, Qwen
// (DashScope), Doubao (Volcengine) and Xiaomi MiMo, for Speech Input
// (whisper.provider) and Read Aloud (tts.provider), and any service answering
// OpenAI's /audio/transcriptions and /audio/speech; AssemblyAI and Gladia
// for Speech Input only, Murf for Read Aloud only. Their keys and options
// live once in speechProviders.<id>, shared by both pages:
//
//	{ apiKey, appId (doubao), region (dashscope: cn | intl; mimo: cn | sgp | ams;
//	  assemblyai: us | eu), baseUrl (openai-compatible; ttsBaseUrl and
//	  ttsApiKey where another service reads aloud),
//	  sttModel, ttsModel, ttsVoice, ttsResource (doubao),
//	  ttsInstructions, ttsAutoInstructions (a speaking style) }
//
// A page shows the key; the model, voice, region and speaking style fold
// under Advanced, with the server's default as each placeholder. OpenAI
// Compatible shows its Base URL, Model and (optional) API Key at once:
// there is no default endpoint to fold them behind (X: @Oxidane1).

type speechProvider struct {
	id, labelKey, label string
	// The Advanced fields each direction uses, with the server's defaults.
	sttModel, ttsModel, ttsVoice string
	// only is the one direction a provider serves ("stt" or "tts"), or ""
	// for both.
	only string
}

// stt reports whether the provider transcribes (Speech Input).
func (sp speechProvider) stt() bool { return sp.only != "tts" }

// tts reports whether the provider speaks (Read Aloud).
func (sp speechProvider) tts() bool { return sp.only != "stt" }

var speechProviders = []speechProvider{
	{id: "deepgram", label: "Deepgram", sttModel: "nova-3", ttsVoice: "aura-2-thalia-en"},
	{id: "soniox", label: "Soniox", sttModel: "stt-async-v6", ttsModel: "tts-rt-v2", ttsVoice: "Adrian"},
	{id: "dashscope", labelKey: "settings.speechProviders.dashscope", label: "Qwen (DashScope)",
		sttModel: "qwen3-asr-flash", ttsModel: "qwen3-tts-flash", ttsVoice: "Cherry"},
	{id: "doubao", labelKey: "settings.speechProviders.doubao", label: "Doubao (Volcengine)", ttsVoice: "zh_female_vv_uranus_bigtts"},
	{id: "mimo", labelKey: "settings.speechProviders.mimo", label: "Xiaomi MiMo",
		sttModel: "mimo-v2.5-asr", ttsModel: "mimo-v2.5-tts", ttsVoice: "mimo_default"},
	{id: "assemblyai", label: "AssemblyAI", sttModel: "assemblyai-stt-3-7", only: "stt"},
	{id: "gladia", label: "Gladia", sttModel: "solaria-1", only: "stt"},
	{id: "murf", label: "Murf", ttsModel: "falcon-2.1", ttsVoice: "en-US-natalie", only: "tts"}, // or GEN3
	{id: speechOpenAICompat, labelKey: "settings.speechProviders.openaiCompatible", label: "OpenAI compatible",
		sttModel: "whisper-1", ttsModel: "tts-1", ttsVoice: "alloy"},
}

// speechDomestic are the providers served from mainland China: listed first
// when Alma speaks Simplified Chinese (X: @gpt666666).
var speechDomestic = map[string]bool{"dashscope": true, "doubao": true, "mimo": true}

// speechSimplifiedChinese reports whether the UI language is Simplified
// Chinese: zh, zh-CN, zh-Hans…, not zh-TW, zh-HK, zh-MO or zh-Hant.
func speechSimplifiedChinese(tag string) bool {
	t := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(tag), "_", "-"))
	if t != "zh" && !strings.HasPrefix(t, "zh-") {
		return false
	}
	for _, trad := range []string{"-tw", "-hk", "-mo", "-hant"} {
		if strings.Contains(t, trad) {
			return false
		}
	}
	return true
}

// speechProvidersFor is the pickers' order: the domestic providers first
// for Simplified Chinese, the list as it is otherwise.
func speechProvidersFor(tag string) []speechProvider {
	if !speechSimplifiedChinese(tag) {
		return speechProviders
	}
	out := make([]speechProvider, 0, len(speechProviders))
	for _, sp := range speechProviders {
		if speechDomestic[sp.id] {
			out = append(out, sp)
		}
	}
	for _, sp := range speechProviders {
		if !speechDomestic[sp.id] {
			out = append(out, sp)
		}
	}
	return out
}

// speechCloudProvider reports whether id names a cloud speech provider.
func speechCloudProvider(id string) bool {
	_, ok := speechProviderByID(id)
	return ok
}

// speechSTTProvider reports whether id names a cloud provider that
// transcribes (whisper.provider).
func speechSTTProvider(id string) bool {
	sp, ok := speechProviderByID(id)
	return ok && sp.stt()
}

// speechTTSProvider reports whether id names a cloud provider that speaks
// (tts.provider).
func speechTTSProvider(id string) bool {
	sp, ok := speechProviderByID(id)
	return ok && sp.tts()
}

func speechProviderByID(id string) (speechProvider, bool) {
	for _, sp := range speechProviders {
		if sp.id == id {
			return sp, true
		}
	}
	return speechProvider{}, false
}

func (sp speechProvider) name() string {
	if sp.labelKey == "" {
		return sp.label
	}
	return i18n.T(sp.labelKey, sp.label)
}

// speechProviderOpts are a page's picker choices: first the on-device
// one, then the providers serving its direction (Read Aloud when tts) in
// the UI language's order.
func speechProviderOpts(first selOpt, tts bool) []selOpt {
	opts := []selOpt{first}
	for _, sp := range speechProvidersFor(i18n.Tag()) {
		if tts && sp.tts() || !tts && sp.stt() {
			opts = append(opts, selOpt{sp.id, sp.name()})
		}
	}
	return opts
}

// speechOpenAICompat is the provider of any OpenAI-compatible
// /audio/transcriptions endpoint (electron/speech/openai-compatible.ts).
const speechOpenAICompat = "openai-compatible"

// speechReadyField is the field a provider needs set before it is used:
// its key, or OpenAI Compatible's Base URL (its key is optional).
func speechReadyField(id string) string {
	if id == speechOpenAICompat {
		return "baseUrl"
	}
	return "apiKey"
}

// speechKeyReady reports whether provider id has its key (or Base URL) set.
func (s *settingsWindow) speechKeyReady(id string) bool {
	return strings.TrimSpace(s.str("speechProviders."+id+"."+speechReadyField(id))) != ""
}

// ttsKeyReady is speechKeyReady for Read Aloud: OpenAI Compatible may have
// a service of its own there, and asks the speech-input one without it.
func (s *settingsWindow) ttsKeyReady(id string) bool {
	return s.speechKeyReady(id) || id == speechOpenAICompat && strings.TrimSpace(s.str("speechProviders."+id+".ttsBaseUrl")) != ""
}

// ttsOpenAICompatRows are the fields of a service answering OpenAI's
// /audio/speech (Discord: fan). An empty Base URL is the speech-input
// service's, so that one shows as the placeholder.
func (s *settingsWindow) ttsOpenAICompatRows(c *ui.Context, p *theme.Palette, sp speechProvider, anchor string) {
	T := i18n.T
	prefix := "speechProviders." + sp.id
	base := strings.TrimSpace(s.str(prefix + ".baseUrl"))
	if base == "" {
		base = "http://localhost:8880/v1"
	}
	a2Mark(c, p, anchor, s.speechField(c, p, T("settings.speechProviders.baseUrl", "Base URL"), prefix+".ttsBaseUrl", base, false))
	s.speechField(c, p, T("settings.speechProviders.model", "Model"), prefix+".ttsModel", sp.ttsModel, false)
	s.speechField(c, p, T("settings.speechProviders.voice", "Voice"), prefix+".ttsVoice", sp.ttsVoice, false)
	s.speechField(c, p, T("settings.speechProviders.apiKey", "API key"), prefix+".ttsApiKey", T("settings.speechProviders.optional", "Optional"), true)
}

// speechField is a row whose control is an input bound to path.
func (s *settingsWindow) speechField(c *ui.Context, p *theme.Palette, title, path, placeholder string, password bool) ui.Element {
	return s.speechFieldOf(c, p, title, "", path, placeholder, password)
}

// speechKeyRows is the provider's key. Doubao's App ID, from the old
// console (App ID + Access Token), folds under Advanced: the new console
// gives one API key (Discord: Kong).
func (s *settingsWindow) speechKeyRows(c *ui.Context, p *theme.Palette, sp speechProvider, anchor string) {
	T := i18n.T
	prefix := "speechProviders." + sp.id
	key := T("settings.speechProviders.apiKey", "API key")
	if sp.id == speechOpenAICompat {
		a2Mark(c, p, anchor, s.speechField(c, p, T("settings.speechProviders.baseUrl", "Base URL"), prefix+".baseUrl", "http://localhost:8000/v1", false))
		s.speechField(c, p, T("settings.speechProviders.model", "Model"), prefix+".sttModel", sp.sttModel, false)
		s.speechField(c, p, key, prefix+".apiKey", T("settings.speechProviders.optional", "Optional"), true)
		return
	}
	a2Mark(c, p, anchor, s.speechField(c, p, key, prefix+".apiKey", key, true))
}

// doubaoVoices are Doubao's 2.0 voices (Volcengine's voice list, docs
// 6561/1257544), the first the server's default.
var doubaoVoices = []selOpt{
	{"zh_female_vv_uranus_bigtts", "Vivi 2.0"},
	{"zh_female_xiaohe_uranus_bigtts", "小何 2.0"},
	{"zh_female_tuanzi_uranus_bigtts", "团子 2.0"},
	{"zh_female_sophie_uranus_bigtts", "魅力苏菲 2.0"},
	{"zh_female_qingxinnvsheng_uranus_bigtts", "清新女声 2.0"},
	{"zh_female_wenroushunv_uranus_bigtts", "温柔淑女 2.0"},
	{"zh_female_zhixingnv_uranus_bigtts", "知性女声 2.0"},
	{"zh_female_shuangkuaisisi_uranus_bigtts", "爽快思思 2.0"},
	{"zh_male_m191_uranus_bigtts", "云舟 2.0"},
	{"zh_male_taocheng_uranus_bigtts", "小天 2.0"},
	{"zh_male_liufei_uranus_bigtts", "刘飞 2.0"},
	{"zh_male_yangguangqingnian_uranus_bigtts", "阳光青年 2.0"},
	{"en_male_tim_uranus_bigtts", "Tim"},
	{"en_female_dacey_uranus_bigtts", "Dacey"},
	{"en_female_stokie_uranus_bigtts", "Stokie"},
}

// doubaoVoiceOpts are the picker's choices: the 2.0 voices, and one set
// by hand under Advanced (a cloned S_ voice) as itself.
func doubaoVoiceOpts(cur string) (string, []selOpt) {
	return speechVoiceOpts(doubaoVoices, cur)
}

// mimoVoices are MiMo-V2.5-TTS's voices (mimo.mi.com docs, speech
// synthesis v2.5), the first the server's default: the model's own, 冰糖
// on the China cluster and Mia elsewhere.
var mimoVoices = []selOpt{
	{"mimo_default", ""}, // labelled at draw time (settings.speechProviders.voiceDefault)
	{"冰糖", "冰糖"},
	{"茉莉", "茉莉"},
	{"苏打", "苏打"},
	{"白桦", "白桦"},
	{"Mia", "Mia"},
	{"Chloe", "Chloe"},
	{"Milo", "Milo"},
	{"Dean", "Dean"},
}

// speechVoiceOpts are a voice picker's choices: the provider's voices, and
// one set by hand under Advanced as itself.
func speechVoiceOpts(voices []selOpt, cur string) (string, []selOpt) {
	if cur == "" {
		cur = voices[0].value
	}
	for _, o := range voices {
		if o.value == cur {
			return cur, voices
		}
	}
	return cur, append([]selOpt{{cur, cur}}, voices...)
}

// speechVoiceRow picks Read Aloud's voice for a provider with a voice list
// (Doubao, MiMo); Try the Voice under it speaks with the one picked.
func (s *settingsWindow) speechVoiceRow(c *ui.Context, p *theme.Palette, id string) {
	voices := doubaoVoices
	if id == "mimo" {
		voices = append([]selOpt{{mimoVoices[0].value, i18n.T("settings.speechProviders.voiceDefault", "Default")}}, mimoVoices[1:]...)
	}
	path := "speechProviders." + id + ".ttsVoice"
	cur, opts := speechVoiceOpts(voices, s.str(path))
	sRowOf(c.Key(id+"-voice"), p, sRowSpec{title: i18n.T("settings.speechProviders.voice", "Voice"), control: func() {
		if v, ok := s.rowSelect(c, p, "tts-"+id+"-voice", cur, opts); ok {
			s.set(path, v)
		}
	}})
}

// speechHasVoiceList reports whether Read Aloud picks the provider's voice
// from a list (the rest take one typed under Advanced).
func speechHasVoiceList(id string) bool { return id == "doubao" || id == "mimo" }

// dashscopeTakesInstructions mirrors electron/speech/dashscope.ts
// dashscopeTtsTakesInstructions: the Qwen read-aloud models that take a
// speaking style.
func dashscopeTakesInstructions(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if strings.HasPrefix(m, "qwen3-tts-instruct") {
		return true
	}
	rest, ok := strings.CutPrefix(m, "qwen-audio-")
	return ok && rest != "" && rest[0] >= '0' && rest[0] <= '9' && strings.Contains(rest, "-tts")
}

// speechTakesInstructions reports whether the provider's read-aloud model
// (as set, or the default) takes a speaking style.
func (s *settingsWindow) speechTakesInstructions(sp speechProvider) bool {
	switch sp.id {
	case "mimo":
		return true
	case "dashscope":
		model := strings.TrimSpace(s.str("speechProviders.dashscope.ttsModel"))
		if model == "" {
			model = sp.ttsModel
		}
		return dashscopeTakesInstructions(model)
	}
	return false
}

// ttsAutoStyle reports whether read aloud goes to a cloud provider set to
// derive its speaking style from the text (the server decides whether the
// model takes one).
func (a *App) ttsAutoStyle() bool {
	id, _ := a.settingAt("tts.provider").(string)
	if !speechTTSProvider(id) {
		return false
	}
	on, _ := a.settingAt("speechProviders." + id + ".ttsAutoInstructions").(bool)
	return on
}

// speechAdvanced is the page's Advanced fold for the provider: the model
// (and voice) of this direction, and DashScope's region.
func (s *settingsWindow) speechAdvanced(c *ui.Context, p *theme.Palette, page string, sp speechProvider, tts bool) {
	T := i18n.T
	prefix := "speechProviders." + sp.id
	sAdvanced(c, p, page+"-"+sp.id, nil, func() {
		if sp.id == "doubao" {
			s.speechFieldOf(c, p, T("settings.speechProviders.appId", "App ID"),
				T("settings.speechProviders.legacyAppIdDesc", "For the old console: the API key is then its Access Token"),
				prefix+".appId", T("settings.speechProviders.optional", "Optional"), false)
		}
		model, modelPath := sp.sttModel, prefix+".sttModel"
		if tts {
			model, modelPath = sp.ttsModel, prefix+".ttsModel"
		}
		if model != "" {
			s.speechField(c, p, T("settings.speechProviders.model", "Model"), modelPath, model, false)
		}
		if tts && sp.ttsVoice != "" {
			s.speechField(c, p, T("settings.speechProviders.voice", "Voice"), prefix+".ttsVoice", sp.ttsVoice, false)
		}
		if tts && s.speechTakesInstructions(sp) {
			s.speechField(c, p, T("settings.speechProviders.style", "Speaking style"), prefix+".ttsInstructions", T("settings.speechProviders.stylePlaceholder", "e.g. Warm and calm, unhurried"), false)
			title := T("settings.speechProviders.autoStyle", "Match the style to the text")
			sRowOf(c.Key("auto-style"), p, sRowSpec{title: title, control: func() {
				on := s.on(prefix + ".ttsAutoInstructions")
				if sSwitch(c, p, title, on) {
					s.set(prefix+".ttsAutoInstructions", !on)
				}
			}})
		}
		if tts && sp.id == "doubao" {
			s.speechField(c, p, T("settings.speechProviders.resource", "Resource ID"), prefix+".ttsResource", T("settings.speechProviders.auto", "Auto"), false)
		}
		if sp.id == "mimo" {
			region := s.str(prefix + ".region")
			if region != "sgp" && region != "ams" {
				region = "cn"
			}
			sRowOf(c.Key("region"), p, sRowSpec{title: T("settings.speechProviders.region", "Region"),
				desc: T("settings.speechProviders.tokenPlanRegion", "Token Plan keys only"),
				control: func() {
					if v, ok := s.rowSelect(c, p, page+"-mimo-region", region, []selOpt{
						{"cn", T("settings.speechProviders.regionChina", "China")},
						{"sgp", T("settings.speechProviders.regionSingapore", "Singapore")},
						{"ams", T("settings.speechProviders.regionEurope", "Europe")},
					}); ok {
						s.set(prefix+".region", v)
					}
				}})
		}
		if sp.id == "assemblyai" {
			region := s.str(prefix + ".region")
			if region != "eu" {
				region = "us"
			}
			sRowOf(c.Key("region"), p, sRowSpec{title: T("settings.speechProviders.region", "Region"), control: func() {
				if v, ok := s.rowSelect(c, p, page+"-assemblyai-region", region, []selOpt{
					{"us", T("settings.speechProviders.regionUnitedStates", "United States")},
					{"eu", T("settings.speechProviders.regionEurope", "Europe")},
				}); ok {
					s.set(prefix+".region", v)
				}
			}})
		}
		if sp.id == "dashscope" {
			region := s.str(prefix + ".region")
			if region != "intl" {
				region = "cn"
			}
			sRowOf(c.Key("region"), p, sRowSpec{title: T("settings.speechProviders.region", "Region"), control: func() {
				if v, ok := s.rowSelect(c, p, page+"-dashscope-region", region, []selOpt{
					{"cn", T("settings.speechProviders.regionCn", "China (Beijing)")},
					{"intl", T("settings.speechProviders.regionIntl", "International (Singapore)")},
				}); ok {
					s.set(prefix+".region", v)
				}
			}})
		}
	})
}

// ttsCloudProvider is the Read Aloud provider when tts.provider names a
// cloud one ("" for the on-device voice).
func (s *settingsWindow) ttsCloudProvider() string {
	if id := s.str("tts.provider"); speechTTSProvider(id) {
		return id
	}
	return ""
}

// ttsPickProvider writes tts.provider. The on-device choice puts back the
// provider that was there before a cloud one (tts.deviceProvider), so the
// on-device and legacy settings read as they did.
func ttsPickProvider(s *settingsWindow, id string) {
	cur := s.str("tts.provider")
	if id == "" {
		prev := s.str("tts.deviceProvider")
		if prev == "" {
			prev = "elevenlabs"
		}
		gc1TtsSet(s, map[string]any{"provider": prev, "deviceProvider": nil})
		return
	}
	up := map[string]any{"provider": id}
	if !speechCloudProvider(cur) && cur != "" {
		up["deviceProvider"] = cur
	}
	gc1TtsSet(s, up)
}

func (s *settingsWindow) speechFieldOf(c *ui.Context, p *theme.Palette, title, desc, path, placeholder string, password bool) ui.Element {
	return sRowOf(c.Key(path), p, sRowSpec{title: title, desc: desc, control: func() {
		ui.Column(c).Width(sTextW).AlignItems(ui.Stretch).Children(func() {
			s.netSInput(c, p, path, placeholder, password, true)
		})
	}})
}
