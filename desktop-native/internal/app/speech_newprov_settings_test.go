package app

import (
	"testing"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// AssemblyAI and Gladia on Speech Input, Murf on Read Aloud (X: @gpt666666):
// the page shows the key; the model, voice and AssemblyAI's region fold
// under Advanced, with the server's defaults as placeholders.
func TestVoiceNewProviderSettings(t *testing.T) {
	for _, c := range []struct {
		page, id string
		want     []string
	}{
		{"whisper", "assemblyai", []string{"assemblyai-stt-3-7", "United States"}},
		{"whisper", "gladia", []string{"solaria-1"}},
		{"tts", "murf", []string{"en-US-natalie"}},
	} {
		t.Run(c.id, func(t *testing.T) {
			sAdvOpen = map[string]bool{c.page + "-" + c.id: true}
			t.Cleanup(func() { sAdvOpen = map[string]bool{} })
			sh := newSettingsHarness(t, c.page, 900)
			i18n.SetLanguage("en")
			s := &sh.a.sw
			if c.page == "whisper" {
				s.set("whisper.enabled", true)
				s.set("whisper.provider", c.id)
			} else {
				ttsPickProvider(s, c.id)
			}
			s.set("speechProviders."+c.id+".apiKey", "e2e-not-a-key")
			sh.frames(30)
			for _, w := range append([]string{"API key", "Advanced"}, c.want...) {
				if !sh.tt.HasText(w) {
					t.Errorf("no %q: %q", w, sh.tt.Texts())
				}
			}
			speechShot(sh, "provider-"+c.id)
		})
	}
}
