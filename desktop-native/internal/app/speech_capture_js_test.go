package app

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The browser cannot settle getUserMedia until the frame handling the
// Stop click returns. Hold the plain input open until after that frame.
func TestSpStopWhileBrowserInputSwitches(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)
	o := newSpFakeOpener()
	opening, gate := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(gate) })
	defer resume()
	old := spOpenInput
	defer func() { spOpenInput = old }()
	spOpenInput = func(voice bool, frames func([]float32)) (spSource, error) {
		if !voice {
			close(opening)
			<-gate
			frames(spTone(512, 0.5)) // must not reach the next recording
		}
		return o.open(voice, frames)
	}
	a := New()
	a.client = api.NewClient("https://example.invalid")
	a.settingsTree = map[string]any{
		"whisper":         map[string]any{"enabled": true, "provider": "openai-compatible"},
		"speechProviders": map[string]any{"openai-compatible": map[string]any{"baseUrl": "https://example.invalid"}},
	}
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	until := func(phase int) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for a.sp.phase != phase {
			select {
			case fn := <-posted:
				fn()
			case <-deadline:
				t.Fatalf("phase %d, want %d: %s", a.sp.phase, phase, a.sp.err)
			}
		}
	}
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) { a.spAction(c, p, "k", false) }, 220, 80)
	a.spStart("k")
	until(spRecording)
	voice := o.next(t)
	voice.feed(make([]float32, spSilentProbe))
	select {
	case <-opening:
	case <-time.After(3 * time.Second):
		t.Fatal("plain input did not start opening")
	}
	tt.Frame()
	clicked := make(chan error, 1)
	go func() { clicked <- tt.Click("Voice Input") }()
	select {
	case err := <-clicked:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Stop blocked the browser frame on the pending input")
	}
	until(spIdle)
	if !strings.HasPrefix(a.sp.err, "The microphone sent only silence") {
		t.Fatalf("Stop lost the original recording: %q", a.sp.err)
	}
	spWaitFor(t, "voice input closed", voice.isClosed)
	a.spStart("k")
	until(spRecording)
	defer a.spCancel()
	next := o.next(t)
	resume()
	plain := o.next(t)
	spWaitFor(t, "late plain input closed", plain.isClosed)
	next.feed(spTone(512, 0.2))
	if got := len(a.sp.pcm); got != 512 {
		t.Fatalf("new recording has %d samples, want only its own 512", got)
	}
}
