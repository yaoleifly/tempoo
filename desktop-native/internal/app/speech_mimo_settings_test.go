package app

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// speechShot saves the Settings window as name.png in ALMA_SETTINGS_SHOTS.
func speechShot(sh *settingsHarness, name string) {
	dir := os.Getenv("ALMA_SETTINGS_SHOTS")
	if dir == "" {
		return
	}
	var b bytes.Buffer
	_ = png.Encode(&b, sh.tt.Image())
	_ = os.WriteFile(filepath.Join(dir, name+".png"), b.Bytes(), 0o644)
}

// In Simplified Chinese the speech provider picker lists Qwen, Doubao and
// Xiaomi MiMo before Deepgram and Soniox (X: @gpt666666).
func TestVoiceProviderPickerOrderZh(t *testing.T) {
	sh := newSettingsHarness(t, "whisper", 1400)
	i18n.SetLanguage("zh-CN")
	s := &sh.a.sw
	s.seed("general.language", "zh-CN") // unset, a save would follow the system's language
	s.set("whisper.enabled", true)
	sh.frames(20)
	sh.click(t, i18n.T("settings.speechProviders.whisperLocal", ""))
	sh.frames(15)
	y := func(text string) float32 {
		t.Helper()
		for _, r := range sh.tt.FindAll(text) {
			if r.X >= swSidebarW && r.H > 0 {
				return r.Y
			}
		}
		t.Fatalf("no %q in the open picker: %q", text, sh.tt.Texts())
		return 0
	}
	order := []string{
		i18n.T("settings.speechProviders.dashscope", ""),
		i18n.T("settings.speechProviders.doubao", ""),
		i18n.T("settings.speechProviders.mimo", ""),
		"Deepgram",
		"Soniox",
	}
	for i := 1; i < len(order); i++ {
		if y(order[i]) <= y(order[i-1]) {
			t.Errorf("%q is not below %q", order[i], order[i-1])
		}
	}
	speechShot(sh, "provider-order-zh")
}

// Xiaomi MiMo for speech input and read aloud; its Advanced holds the
// speaking style, Match Style to the Text and the Token Plan region.
func TestVoiceMimoSettings(t *testing.T) {
	for _, lang := range []string{"en", "zh-CN"} {
		t.Run(lang, func(t *testing.T) {
			sh := newSettingsHarness(t, "whisper", 1100)
			i18n.SetLanguage(lang)
			s := &sh.a.sw
			s.set("whisper.enabled", true)
			s.set("whisper.provider", "mimo")
			s.set("tts.provider", "mimo")
			s.set("speechProviders.mimo.apiKey", "tp-e2e-not-a-key")
			s.set("speechProviders.mimo.ttsInstructions", map[string]string{"en": "Warm and calm, unhurried", "zh-CN": "温柔平静，语速舒缓"}[lang])
			s.set("speechProviders.mimo.ttsAutoInstructions", true)
			sh.frames(30)
			adv := i18n.T("settings.advanced.title", "Advanced")
			folds := sh.tt.FindAll(adv)
			if len(folds) < 2 {
				t.Fatalf("want an Advanced for input and one for read aloud: %q", sh.tt.Texts())
			}
			// A fold stays as it was left (the run before may have opened it).
			if !sh.tt.HasText(i18n.T("settings.speechProviders.style", "")) {
				r := folds[len(folds)-1]
				sh.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
				sh.frames(30)
			}
			for _, want := range []string{
				i18n.T("settings.speechProviders.style", ""),
				i18n.T("settings.speechProviders.autoStyle", ""),
				i18n.T("settings.speechProviders.tokenPlanRegion", ""),
				"mimo-v2.5-tts",
			} {
				if !sh.tt.HasText(want) {
					t.Errorf("no %q: %q", want, sh.tt.Texts())
				}
			}
			speechShot(sh, "mimo-settings-"+lang)
		})
	}
}
