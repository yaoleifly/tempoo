//go:build e2e

package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// gc1Stub fronts the e2e server with ab7eb658's engine routes, which the
// o7 server lacks: GET engines, install/cancel/remove, reference-voice,
// and engine-* events on /api/tts/speech/events. Everything else passes.
type gc1Stub struct {
	mu      sync.Mutex
	engines api.TTSEngines
	calls   []string
	subs    []chan string
	srv     *httptest.Server
}

func gc1NewStub(t *testing.T, base string) *gc1Stub {
	st := &gc1Stub{engines: api.TTSEngines{Supported: true, Engine: "cosyvoice3", Active: "sherpa", Engines: []api.TTSEngineInfo{
		{ID: "cosyvoice2", Installable: true, ApproxBytes: 1.9 * (1 << 30)},
		{ID: "cosyvoice3", Installable: true, ApproxBytes: 2.4 * (1 << 30)},
		{ID: "qwen3", ApproxBytes: 3.1 * (1 << 30)},
	}}}
	u, _ := url.Parse(base)
	rp := httputil.NewSingleHostReverseProxy(u)
	rp.FlushInterval = -1
	const pre = "/api/tts/speech/"
	st.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case path == pre+"events":
			fl, _ := w.(http.Flusher)
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(200)
			fl.Flush()
			ch := make(chan string, 64)
			st.mu.Lock()
			st.subs = append(st.subs, ch)
			st.mu.Unlock()
			for {
				select {
				case <-r.Context().Done():
					return
				case ev := <-ch:
					fmt.Fprintf(w, "data: %s\n\n", ev)
					fl.Flush()
				}
			}
		case path == pre+"engines":
			st.mu.Lock()
			b, _ := json.Marshal(st.engines)
			st.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.Write(b)
		case path == pre+"reference-voice":
			var body struct{ Name, Data string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			st.mu.Lock()
			st.calls = append(st.calls, "upload "+body.Name)
			st.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]string{"path": "/Users/me/Library/Application Support/alma/tts/reference/" + body.Name})
		case strings.HasPrefix(path, pre+"engines/"):
			parts := strings.Split(strings.TrimPrefix(path, pre+"engines/"), "/")
			st.mu.Lock()
			st.calls = append(st.calls, parts[1]+" "+parts[0])
			st.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"ok":true}`)
		default:
			rp.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(st.srv.Close)
	return st
}

// set changes the engines the stub reports, then sends ev to every stream.
func (st *gc1Stub) set(fn func(e *api.TTSEngines), ev map[string]any) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if fn != nil {
		fn(&st.engines)
	}
	if ev != nil {
		b, _ := json.Marshal(ev)
		for _, ch := range st.subs {
			ch <- string(b)
		}
	}
}

func (st *gc1Stub) engine(e *api.TTSEngines, id string) *api.TTSEngineInfo {
	for i := range e.Engines {
		if e.Engines[i].ID == id {
			return &e.Engines[i]
		}
	}
	return nil
}

func (st *gc1Stub) called() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	return strings.Join(st.calls, "|")
}

// TestE2EGc1TtsEngines: Read Aloud's engine row through not installed,
// downloading, starting and installed, the reference voice (upload,
// transcript, reset), light and dark.
func TestE2EGc1TtsEngines(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	stub := gc1NewStub(t, base)
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.SettingsView, 980, 860)
	tt.SetScale(2)
	a.Connect(stub.srv.URL)
	defer a.Close()
	p.until(t, "settings", 20*time.Second, tt, func() bool { return a.settingsTree != nil })
	settle := func(d time.Duration) {
		for end := time.Now().Add(d); time.Now().Before(end); {
			select {
			case fn := <-p.ch:
				fn()
			default:
			}
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
			time.Sleep(2 * time.Millisecond)
		}
	}
	waitText := func(what string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
			if _, ok := findContaining(tt, what); ok {
				return
			}
			settle(50 * time.Millisecond)
		}
		t.Fatalf("no %q on the page: %v", what, tt.Texts())
	}
	click := func(label string) {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("no %q: %v", label, tt.Texts())
		}
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		settle(300 * time.Millisecond)
	}
	a.sw.tab = "whisper" // Read Aloud is on the Voice page
	settle(time.Second)

	// 1. Not installed: the select, "~2.4 GB" and Download.
	waitText("Voice engine")
	waitText("~2.4 GB")
	if _, ok := tt.Find("Reference voice"); !ok {
		t.Fatalf("no reference voice for cosyvoice3: %v", tt.Texts())
	}
	shot(t, tt, "gc1-tts-not-installed")
	click("Download")
	if got := stub.called(); got != "install cosyvoice3" {
		t.Fatalf("calls %q", got)
	}

	// 2. Downloading: engine-progress patches the row in place.
	stub.set(func(e *api.TTSEngines) {
		stub.engine(e, "cosyvoice3").Installing = &api.TTSEngineInstall{Phase: "download", Downloaded: 0.9 * (1 << 30), Total: 2.4 * (1 << 30)}
	}, map[string]any{"type": "engine-progress", "engine": "cosyvoice3", "phase": "download", "downloaded": 0.9 * (1 << 30), "total": 2.4 * (1 << 30)})
	waitText("37%")
	shot(t, tt, "gc1-tts-downloading")

	// 3. The runtime phase: "Starting…", the bar full and pulsing.
	stub.set(func(e *api.TTSEngines) {
		stub.engine(e, "cosyvoice3").Installing = &api.TTSEngineInstall{Phase: "runtime"}
	}, map[string]any{"type": "engine-progress", "engine": "cosyvoice3", "phase": "runtime"})
	waitText("Starting")
	shot(t, tt, "gc1-tts-starting")
	click("Cancel")
	if got := stub.called(); !strings.HasSuffix(got, "|cancel cosyvoice3") {
		t.Fatalf("calls %q", got)
	}

	// 4. Ready: a refetch shows Test and the remove button.
	stub.set(func(e *api.TTSEngines) {
		en := stub.engine(e, "cosyvoice3")
		en.Installing, en.Installed = nil, true
	}, map[string]any{"type": "engine-ready", "engine": "cosyvoice3"})
	waitText("Test")
	shot(t, tt, "gc1-tts-installed")
	if _, ok := tt.Find("Remove this voice"); !ok {
		t.Fatalf("no remove button: %v", tt.Texts())
	}

	// 5. Reference voice: upload a clip, save its transcript.
	if _, ok := findContaining(tt, "Default"); !ok {
		t.Fatalf("no Default reference: %v", tt.Texts())
	}
	clip := filepath.Join(t.TempDir(), "my voice.wav")
	if err := os.WriteFile(clip, []byte("RIFF\x24\x00\x00\x00WAVEfmt "), 0o644); err != nil {
		t.Fatal(err)
	}
	a.gc1UploadReference(clip)
	waitText("my voice.wav")
	if got := a.sw.get("tts.cosyvoice.refAudioPath"); got == nil || !strings.HasSuffix(got.(string), "/my voice.wav") {
		t.Fatalf("refAudioPath %v", got)
	}
	if !strings.Contains(stub.called(), "upload my voice.wav") {
		t.Fatalf("calls %q", stub.called())
	}
	// The field sits under the row, full width.
	ch, ok := tt.Find("Choose…")
	if !ok {
		t.Fatalf("no Choose…: %v", tt.Texts())
	}
	tt.ClickAt(ch.X-60, ch.Y+ch.H+sgStackY+swControlH/2)
	settle(200 * time.Millisecond)
	tt.Type("  今天天气不错  ")
	tt.Key(0, ui.KeyEnter)
	settle(300 * time.Millisecond)
	if got := a.sw.get("tts.cosyvoice.refText"); got != "今天天气不错" {
		t.Fatalf("refText %q", got)
	}
	shot(t, tt, "gc1-tts-reference")

	// 6. Dark.
	tt.SetDark(true)
	settle(400 * time.Millisecond)
	shot(t, tt, "gc1-tts-reference-dark")
	stub.set(func(e *api.TTSEngines) {
		stub.engine(e, "cosyvoice3").Installing = &api.TTSEngineInstall{Phase: "download", Downloaded: 1.5 * (1 << 30), Total: 2.4 * (1 << 30)}
	}, map[string]any{"type": "engine-progress", "engine": "cosyvoice3", "phase": "download", "downloaded": 1.5 * (1 << 30), "total": 2.4 * (1 << 30)})
	waitText("62%")
	shot(t, tt, "gc1-tts-downloading-dark")
	stub.set(func(e *api.TTSEngines) {
		stub.engine(e, "cosyvoice3").Installing = nil
	}, map[string]any{"type": "engine-cancelled", "engine": "cosyvoice3"})
	waitText("Test")
	tt.SetDark(false)
	settle(300 * time.Millisecond)

	// 7. Reset goes back to the default voice and drops the transcript field.
	click("Reset to default")
	if got := a.sw.get("tts.cosyvoice"); got != nil {
		t.Fatalf("cosyvoice after reset %v", got)
	}
	waitText("Default")
	if a.gc1Tts().text.focus {
		t.Fatal("transcript field still focused after reset")
	}

	// 8. Sherpa: no reference voice; ALMA_TTS_ENGINE locks the select.
	stub.set(func(e *api.TTSEngines) {
		o := "sherpa"
		e.Engine, e.Override = "sherpa", &o
	}, map[string]any{"type": "engine-ready", "engine": "cosyvoice2"})
	waitText("Standard")
	settle(300 * time.Millisecond)
	if _, ok := tt.Find("Reference voice"); ok {
		t.Fatal("reference voice shown for sherpa")
	}
	shot(t, tt, "gc1-tts-sherpa-locked")
}

// TestE2EGc1TtsEngineToast: the engine download toast (TtsDownloadNotifications'
// handleEngine) through progress, starting, ready and error.
func TestE2EGc1TtsEngineToast(t *testing.T) {
	base, _, _ := spE2ESetup(t, false, nil)
	a, tt, _ := spE2EApp(t, base)
	for _, dark := range []bool{false, true} {
		sfx := ""
		if dark {
			sfx = "-dark"
		}
		tt.SetDark(dark)
		a.w4TtsHandle(api.TTSEvent{Type: "engine-progress", Engine: "cosyvoice3", Phase: "download", Downloaded: 0.9 * (1 << 30), Total: 2.4 * (1 << 30)})
		tt.Advance(time.Second)
		shot(t, tt, "gc1-engine-toast-progress"+sfx)
		if _, ok := findContaining(tt, "CosyVoice 3"); !ok {
			t.Fatalf("no engine toast: %v", tt.Texts())
		}
		if _, ok := findContaining(tt, "37%"); !ok {
			t.Fatalf("no percent: %v", tt.Texts())
		}
		a.w4TtsHandle(api.TTSEvent{Type: "engine-progress", Engine: "cosyvoice3", Phase: "runtime"})
		tt.Advance(500 * time.Millisecond)
		shot(t, tt, "gc1-engine-toast-starting"+sfx)
		if _, ok := findContaining(tt, "Starting"); !ok {
			t.Fatalf("no starting: %v", tt.Texts())
		}
		a.w4TtsHandle(api.TTSEvent{Type: "engine-ready", Engine: "cosyvoice3"})
		a.w4TtsHandle(api.TTSEvent{Type: "engine-error", Engine: "cosyvoice2", Message: "Not enough disk space"})
		tt.Advance(500 * time.Millisecond)
		shot(t, tt, "gc1-engine-toast-done"+sfx)
		if _, ok := findContaining(tt, "Not enough disk space"); !ok {
			t.Fatalf("no error toast: %v", tt.Texts())
		}
		tt.Advance(7 * time.Second) // both gone (3s / 6s)
		for _, it := range a.toasts {
			it.removed = time.Now()
		}
		tt.Advance(time.Second)
	}
}
