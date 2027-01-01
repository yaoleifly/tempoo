package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// voiceShot saves the Settings window as name.png in ALMA_SETTINGS_SHOTS,
// in English and in Chinese.
func voiceShot(t *testing.T, sh *settingsHarness, name string) {
	t.Helper()
	dir := os.Getenv("ALMA_SETTINGS_SHOTS")
	if dir == "" {
		return
	}
	prev := i18n.Language()
	defer func() { i18n.SetLanguage(prev); sh.frames(5) }()
	for _, lang := range []string{"en", "zh"} {
		i18n.SetLanguage(lang)
		sh.frames(10)
		var b bytes.Buffer
		_ = png.Encode(&b, sh.tt.Image())
		_ = os.WriteFile(filepath.Join(dir, name+"-"+lang+".png"), b.Bytes(), 0o644)
	}
}

// drainFor takes the posted callbacks for d without drawing a frame, as
// the app does while nothing on the page changes.
func (sh *settingsHarness) drainFor(d time.Duration) {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		select {
		case fn := <-sh.ch:
			fn()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// Speech input and Read Aloud are one Voice page (X: @gpt666666): the
// nav has Voice and no Text-to-Speech, and an old link to the tts page
// opens Voice at its Read Aloud group.
func TestVoicePageHoldsReadAloud(t *testing.T) {
	sh := newSettingsHarness(t, "tts", 1400)
	if anc := sh.a.settingsAnchor + a2Anc.id; sh.a.sw.tab != "whisper" || anc != "settings-tts-provider" {
		t.Fatalf("tts opened tab %q anchor %q", sh.a.sw.tab, anc)
	}
	sh.frames(20)
	prev := float32(-1)
	for _, text := range []string{"Speech input", "Enable speech input", "Read aloud", "Auto-read chat replies", "Voices"} {
		y := float32(-1)
		for _, r := range sh.tt.FindAll(text) {
			if r.X >= swSidebarW && r.H > 0 {
				y = r.Y
				break
			}
		}
		if y <= prev {
			t.Fatalf("%q at y=%v, not below the row before (y=%v): %q", text, y, prev, sh.tt.Texts())
		}
		prev = y
	}
	if !sh.navHas("Voice") {
		t.Errorf("no Voice in the nav: %q", sh.tt.Texts())
	}
	sh.clickNav(t, "More")
	sh.frames(3)
	if sh.navHas("Text-to-Speech") {
		t.Error("Text-to-Speech is still a section of its own")
	}
	for _, tab := range settingsTabs {
		if tab.id == "tts" {
			t.Error("tts is still a tab")
		}
	}
}

// A voice test plays to its end: nothing redraws the page while it
// plays, and that is not the page going away (X: @gpt666666: the
// watchdog took a second without frames for the unmount and cut every
// test clip off). Leaving the page stops a test, not a message's Read
// aloud; closing the window stops a test.
func TestVoiceTestPlaysWithoutFrames(t *testing.T) {
	sh := newSettingsHarness(t, "whisper", 1400)
	sh.frames(20)
	pl := sh.a.ttsPlayer()
	set := func(id string) {
		pl.mu.Lock()
		pl.playID, pl.playStat = id, "playing"
		pl.mu.Unlock()
	}
	playing := func() string {
		pl.mu.Lock()
		defer pl.mu.Unlock()
		return pl.playID
	}
	set("tts-test-zh")
	sh.drainFor(1600 * time.Millisecond)
	if got := playing(); got != "tts-test-zh" {
		t.Fatalf("the test stopped after 1.6 s without frames (playing %q)", got)
	}
	sh.clickNav(t, "General")
	sh.frames(5)
	if got := playing(); got != "" {
		t.Fatalf("leaving the page left the test playing (%q)", got)
	}

	sh.clickNav(t, "Voice")
	sh.frames(5)
	set("msg-1")
	sh.clickNav(t, "General")
	sh.frames(5)
	if got := playing(); got != "msg-1" {
		t.Fatalf("leaving the page stopped a message's Read aloud (%q)", got)
	}

	sh.clickNav(t, "Voice")
	sh.frames(5)
	set("tts-test-cloud")
	sh.a.closeSettings()
	if got := playing(); got != "" {
		t.Fatalf("closing the window left the test playing (%q)", got)
	}
}

type voiceFakeTr struct {
	mu   sync.Mutex
	path string
	wav  []byte
	lang string
}

func (f *voiceFakeTr) Init(path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.path = path
	return nil
}

func (f *voiceFakeTr) Transcribe(wav []byte, language string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wav, f.lang = wav, language
	return " 希望你以后能够做的比我还好呦。 ", nil
}

func (f *voiceFakeTr) Close() {}

// Test Recognition with on-device Whisper transcribes the bundled clip
// with the model picked and shows what it heard; the button is Test, not
// Try the Voice (X: @gpt666666).
func TestVoiceTestRecognitionLocal(t *testing.T) {
	fake := &voiceFakeTr{}
	old := spNewTranscriber
	spNewTranscriber = func(context.Context) spTranscriber { return fake }
	t.Cleanup(func() { spNewTranscriber = old })
	sh := newSettingsHarnessWith(t, "whisper", 1400, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/whisper/models" {
			w.Write([]byte(`{"downloadedModels":["base"],"modelsDir":"/models"}`))
			return true
		}
		return false
	})
	s := &sh.a.sw
	s.set("whisper.enabled", true)
	sh.frames(30)
	if sh.tt.HasText("Try the voice") || sh.tt.HasText("Test connection") {
		t.Fatalf("speech input still offers a listening test: %q", sh.tt.Texts())
	}
	if sh.tt.HasText("75 MB · Fastest, least accurate") {
		t.Errorf("the model list is open with a model downloaded")
	}
	sh.click(t, "Test")
	want := "“希望你以后能够做的比我还好呦。”"
	for i := 0; i < 300 && !sh.tt.HasText(want); i++ {
		sh.frames(1)
	}
	if !sh.tt.HasText(want) {
		t.Fatalf("no %s: %q", want, sh.tt.Texts())
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.path != spModelPath("/models", "base") || fake.lang != speechTestLang || !bytes.Equal(fake.wav, speechTestClip()) {
		t.Fatalf("transcribed %d bytes in %q with %q", len(fake.wav), fake.lang, fake.path)
	}
	voiceShot(t, sh, "voice-local-test")
	sh.click(t, "Available models")
	sh.frames(10)
	if !sh.tt.HasText("75 MB · Fastest, least accurate") {
		t.Errorf("Available Models did not open: %q", sh.tt.Texts())
	}
	voiceShot(t, sh, "voice-local-models")
	delete(sAdvOpen, "whisper-models")
}

// Test Recognition with a cloud provider sends the clip and the keys as
// typed, and shows the text, the provider's error, or that it heard
// nothing.
func TestVoiceTestRecognitionCloud(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	answers := []string{`{"ok":true,"text":"希望你以后能够做得比我还好"}`, `{"ok":false,"error":"HTTP 401: bad key"}`, `{"ok":true,"text":""}`}
	sh := newSettingsHarnessWith(t, "whisper", 1400, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/speech/test" {
			return false
		}
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		mu.Lock()
		bodies = append(bodies, b)
		ans := answers[0]
		answers = answers[1:]
		mu.Unlock()
		w.Write([]byte(ans))
		return true
	})
	s := &sh.a.sw
	s.set("whisper.enabled", true)
	s.set("whisper.provider", "deepgram")
	s.set("speechProviders", map[string]any{"deepgram": map[string]any{"apiKey": "test-key"}})
	sh.frames(30)
	run := func(want string) {
		t.Helper()
		sh.click(t, "Test")
		for i := 0; i < 300 && !sh.tt.HasText(want); i++ {
			sh.frames(1)
		}
		if !sh.tt.HasText(want) {
			t.Fatalf("no %q: %q", want, sh.tt.Texts())
		}
	}
	run("“希望你以后能够做得比我还好”")
	voiceShot(t, sh, "voice-cloud-test")
	run("HTTP 401: bad key")
	run("Connected, but nothing was recognized")
	mu.Lock()
	defer mu.Unlock()
	b := bodies[0]
	cfg, _ := b["config"].(map[string]any)
	audio, _ := base64.StdEncoding.DecodeString(b["audio"].(string))
	if b["provider"] != "deepgram" || cfg["apiKey"] != "test-key" || b["language"] != speechTestLang || !bytes.Equal(audio, speechTestClip()) {
		t.Fatalf("sent provider %v config %v language %v and %d bytes", b["provider"], cfg, b["language"], len(audio))
	}
}

// The clip is the 16 kHz mono 16-bit WAV a dictation sends.
func TestVoiceTestClip(t *testing.T) {
	c := speechTestClip()
	if len(c) < 44 || string(c[:4]) != "RIFF" || string(c[8:12]) != "WAVE" {
		t.Fatal("not a WAV")
	}
	ch := int(c[22]) | int(c[23])<<8
	rate := int(c[24]) | int(c[25])<<8 | int(c[26])<<16 | int(c[27])<<24
	bits := int(c[34]) | int(c[35])<<8
	if ch != 1 || rate != spWhisperRate || bits != 16 || string(c[36:40]) != "data" {
		t.Fatalf("%d ch, %d Hz, %d bit, %q at 36", ch, rate, bits, c[36:40])
	}
}

// whisper.node 1.0.x reads language through a pointer the next option
// overwrites: the helper sets it after every other option.
func TestWhisperHelperSetsLanguageLast(t *testing.T) {
	js := spHelperJS
	at := strings.Index(js, "opts.language = r.language")
	if at < 0 || strings.Contains(js, "{ language:") || strings.Index(js, "maxThreads:") > at {
		t.Fatal("the helper does not set language after the other options")
	}
}
