package app

import (
	"strings"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// TestSpeechProviderPick: picking a cloud Read Aloud provider keeps the
// on-device one in tts.deviceProvider, and picking On-device puts it back.
func TestSpeechProviderPick(t *testing.T) {
	s := &settingsWindow{}
	s.begin(map[string]any{"tts": map[string]any{"provider": "openai", "voiceId": "v1"}})
	ttsPickProvider(s, "deepgram")
	if s.str("tts.provider") != "deepgram" || s.str("tts.deviceProvider") != "openai" || s.str("tts.voiceId") != "v1" {
		t.Fatalf("after deepgram: %#v", s.get("tts"))
	}
	if s.ttsCloudProvider() != "deepgram" {
		t.Fatalf("cloud provider = %q", s.ttsCloudProvider())
	}
	// Cloud to cloud keeps the on-device one.
	ttsPickProvider(s, "doubao")
	if s.str("tts.deviceProvider") != "openai" {
		t.Fatalf("after doubao: %#v", s.get("tts"))
	}
	ttsPickProvider(s, "")
	if s.str("tts.provider") != "openai" || s.get("tts.deviceProvider") != nil || s.ttsCloudProvider() != "" {
		t.Fatalf("after on-device: %#v", s.get("tts"))
	}
	// Nothing stashed: the default on-device provider.
	s = &settingsWindow{}
	s.begin(map[string]any{"tts": map[string]any{"provider": "soniox"}})
	ttsPickProvider(s, "")
	if s.str("tts.provider") != "elevenlabs" {
		t.Fatalf("restore without a stash: %#v", s.get("tts"))
	}
}

// TestSpeechProviderKeyed: dictation goes to the server only for a picked
// provider with its key set.
func TestSpeechProviderKeyed(t *testing.T) {
	for _, c := range []struct {
		tree map[string]any
		want bool
	}{
		{map[string]any{}, false},
		{map[string]any{"whisper": map[string]any{"provider": "local"}}, false},
		{map[string]any{"whisper": map[string]any{"provider": "deepgram"}}, false},
		{map[string]any{"whisper": map[string]any{"provider": "deepgram"}, "speechProviders": map[string]any{"deepgram": map[string]any{"apiKey": "  "}}}, false},
		{map[string]any{"whisper": map[string]any{"provider": "nope"}, "speechProviders": map[string]any{"nope": map[string]any{"apiKey": "k"}}}, false},
		{map[string]any{"whisper": map[string]any{"provider": "dashscope"}, "speechProviders": map[string]any{"dashscope": map[string]any{"apiKey": "k"}}}, true},
		// OpenAI Compatible needs its Base URL, not a key (X: @Oxidane1).
		{map[string]any{"whisper": map[string]any{"provider": "openai-compatible"}, "speechProviders": map[string]any{"openai-compatible": map[string]any{"apiKey": "k"}}}, false},
		{map[string]any{"whisper": map[string]any{"provider": "openai-compatible"}, "speechProviders": map[string]any{"openai-compatible": map[string]any{"baseUrl": "http://localhost:8000/v1"}}}, true},
	} {
		a := &App{settingsTree: c.tree}
		if got := a.spCloud(); got != c.want {
			t.Errorf("spCloud(%v) = %v, want %v", c.tree, got, c.want)
		}
		s := &settingsWindow{}
		s.begin(c.tree)
		id := s.str("whisper.provider")
		if got := speechCloudProvider(id) && s.speechKeyReady(id); got != c.want {
			t.Errorf("speechKeyReady(%v) = %v, want %v", c.tree, got, c.want)
		}
	}
}

// Read Aloud's Doubao voice is picked from the 2.0 voices; nothing set is
// the server's default (the first), and a voice set by hand under Advanced
// stays a choice of its own (Discord: Kong).
func TestDoubaoVoiceOpts(t *testing.T) {
	cur, opts := doubaoVoiceOpts("")
	if cur != "zh_female_vv_uranus_bigtts" || len(opts) != len(doubaoVoices) {
		t.Fatalf("unset: %q, %d choices", cur, len(opts))
	}
	if sp, _ := speechProviderByID("doubao"); sp.ttsVoice != doubaoVoices[0].value {
		t.Errorf("the first voice %q is not the server's default %q", doubaoVoices[0].value, sp.ttsVoice)
	}
	cur, opts = doubaoVoiceOpts("zh_male_m191_uranus_bigtts")
	if cur != "zh_male_m191_uranus_bigtts" || len(opts) != len(doubaoVoices) {
		t.Errorf("a listed voice: %q, %d choices", cur, len(opts))
	}
	cur, opts = doubaoVoiceOpts("S_abc123")
	if cur != "S_abc123" || opts[0].value != "S_abc123" || len(opts) != len(doubaoVoices)+1 {
		t.Errorf("a cloned voice: %q, %v", cur, opts[0])
	}
	seen := map[string]bool{}
	for _, o := range doubaoVoices {
		if seen[o.value] || !strings.HasSuffix(o.value, "_uranus_bigtts") {
			t.Errorf("voice %q: repeated or not a 2.0 voice", o.value)
		}
		seen[o.value] = true
	}
}

// In Simplified Chinese the providers served from mainland China come
// first (X: @gpt666666); every other language keeps the list's order.
func TestSpeechProvidersOrder(t *testing.T) {
	ids := func(tag string) string {
		var out []string
		for _, sp := range speechProvidersFor(tag) {
			out = append(out, sp.id)
		}
		return strings.Join(out, ",")
	}
	const intl = "deepgram,soniox,dashscope,doubao,mimo,assemblyai,gladia,murf,openai-compatible"
	const zh = "dashscope,doubao,mimo,deepgram,soniox,assemblyai,gladia,murf,openai-compatible"
	for tag, want := range map[string]string{
		"en": intl, "en-US": intl, "ja": intl, "": intl,
		"zh": zh, "zh-CN": zh, "zh_CN": zh, "zh-Hans": zh, "zh-Hans-CN": zh, "ZH-cn": zh,
		"zh-TW": intl, "zh-HK": intl, "zh-Hant": intl, "zh-Hant-TW": intl, "zh-MO": intl,
	} {
		if got := ids(tag); got != want {
			t.Errorf("order for %q = %s, want %s", tag, got, want)
		}
	}
	prev := i18n.Tag()
	defer i18n.SetLanguage(prev)
	i18n.SetLanguage("zh-CN")
	opts := speechProviderOpts(selOpt{"local", "On-device Whisper"}, false)
	if opts[0].value != "local" || opts[1].value != "dashscope" || opts[3].label != "小米 MiMo" || opts[4].value != "deepgram" {
		t.Errorf("zh picker: %v", opts)
	}
	i18n.SetLanguage("en")
	if opts := speechProviderOpts(selOpt{"", "On-device"}, true); opts[1].value != "deepgram" || opts[5].label != "Xiaomi MiMo" {
		t.Errorf("en picker: %v", opts)
	}
}

// Each page lists only the providers serving its direction: AssemblyAI
// and Gladia transcribe, Murf only reads aloud (X: @gpt666666).
func TestSpeechProviderDirections(t *testing.T) {
	prev := i18n.Tag()
	defer i18n.SetLanguage(prev)
	i18n.SetLanguage("en")
	vals := func(opts []selOpt) string {
		var out []string
		for _, o := range opts[1:] {
			out = append(out, o.value)
		}
		return strings.Join(out, ",")
	}
	if got := vals(speechProviderOpts(selOpt{"local", ""}, false)); got != "deepgram,soniox,dashscope,doubao,mimo,assemblyai,gladia,openai-compatible" {
		t.Errorf("speech input picker: %s", got)
	}
	if got := vals(speechProviderOpts(selOpt{"", ""}, true)); got != "deepgram,soniox,dashscope,doubao,mimo,murf,openai-compatible" {
		t.Errorf("read aloud picker: %s", got)
	}
	keyed := func(id string) map[string]any {
		return map[string]any{"whisper": map[string]any{"provider": id}, "tts": map[string]any{"provider": id},
			"speechProviders": map[string]any{id: map[string]any{"apiKey": "k"}}}
	}
	for id, want := range map[string][2]bool{"assemblyai": {true, false}, "gladia": {true, false}, "murf": {false, true}} {
		a := &App{settingsTree: keyed(id)}
		s := &settingsWindow{}
		s.begin(keyed(id))
		if a.spCloud() != want[0] || (s.ttsCloudProvider() == id) != want[1] {
			t.Errorf("%s: dictates %v, reads aloud %q", id, a.spCloud(), s.ttsCloudProvider())
		}
	}
}

// MiMo's voices: nothing set is the model's own default; a voice typed
// under Advanced stays a choice of its own.
func TestMimoVoiceOpts(t *testing.T) {
	if sp, _ := speechProviderByID("mimo"); sp.ttsVoice != mimoVoices[0].value || sp.ttsModel != "mimo-v2.5-tts" || sp.sttModel != "mimo-v2.5-asr" {
		t.Fatalf("mimo provider: %+v", sp)
	}
	if cur, opts := speechVoiceOpts(mimoVoices, ""); cur != "mimo_default" || len(opts) != len(mimoVoices) {
		t.Errorf("unset: %q, %d", cur, len(opts))
	}
	if cur, opts := speechVoiceOpts(mimoVoices, "custom"); cur != "custom" || opts[0].value != "custom" {
		t.Errorf("custom: %q, %v", cur, opts[0])
	}
	if !speechHasVoiceList("mimo") || !speechHasVoiceList("doubao") || speechHasVoiceList("dashscope") {
		t.Error("voice lists")
	}
}

// The speaking style shows for the read-aloud models that take one.
func TestSpeechTakesInstructions(t *testing.T) {
	mimo, _ := speechProviderByID("mimo")
	ds, _ := speechProviderByID("dashscope")
	dg, _ := speechProviderByID("deepgram")
	s := &settingsWindow{}
	s.begin(map[string]any{})
	if !s.speechTakesInstructions(mimo) || s.speechTakesInstructions(ds) || s.speechTakesInstructions(dg) {
		t.Error("defaults: only MiMo takes a style")
	}
	for model, want := range map[string]bool{
		"qwen-audio-3.1-tts-next": true, "qwen3-tts-instruct-flash": true, "qwen3-tts-instruct-flash-realtime": true,
		"qwen-audio-3.1-tts-plus": true, "qwen-audio-3.0-tts-flash": true,
		"qwen3-tts-flash": false, "qwen3-tts-flash-realtime": false, "qwen-audio-3.1-asr-flash": false, "cosyvoice-v3.5-plus": false,
	} {
		s.begin(map[string]any{"speechProviders": map[string]any{"dashscope": map[string]any{"ttsModel": model}}})
		if got := s.speechTakesInstructions(ds); got != want {
			t.Errorf("%s takes a style = %v, want %v", model, got, want)
		}
	}
	a := &App{settingsTree: map[string]any{"tts": map[string]any{"provider": "mimo"}, "speechProviders": map[string]any{"mimo": map[string]any{"ttsAutoInstructions": true}}}}
	if !a.ttsAutoStyle() {
		t.Error("auto style on for mimo")
	}
	a = &App{settingsTree: map[string]any{"tts": map[string]any{"provider": "openai"}, "speechProviders": map[string]any{"openai": map[string]any{"ttsAutoInstructions": true}}}}
	if a.ttsAutoStyle() {
		t.Error("auto style for an on-device provider")
	}
}
