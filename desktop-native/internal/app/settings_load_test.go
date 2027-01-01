package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func withFastSettingsBackoffs(t *testing.T, backoffs []time.Duration) {
	t.Helper()
	prev := settingsLoadBackoffs
	settingsLoadBackoffs = backoffs
	t.Cleanup(func() { settingsLoadBackoffs = prev })
}

func newUnloadedSettingsApp(t *testing.T, tab string, handler http.HandlerFunc) (*App, chan func()) {
	t.Helper()
	prev := i18n.Language()
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage(prev) })
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	ch := make(chan func(), 256)
	a := New()
	t.Cleanup(a.Close)
	a.client = api.NewClient(srv.URL)
	a.post = func(fn func()) { ch <- fn }
	a.settingsTab = tab
	a.sw.tab = tab
	return a, ch
}

func drainSettingsUpdates(ch chan func()) {
	for drained := false; !drained; {
		select {
		case fn := <-ch:
			fn()
		default:
			drained = true
		}
	}
}

func pumpSettingsFrames(t *testing.T, tt *ui.Tester, ch chan func(), timeout time.Duration, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for drained := false; !drained; {
			select {
			case fn := <-ch:
				fn()
			default:
				drained = true
			}
		}
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		if done() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for Settings condition; texts=%v", tt.Texts())
}

// Regression test (Discord: kenton): transient 503 ("Alma server is starting")
// during startup automatically retries with bounded backoff and renders
// Settings once the server is ready, instead of getting stuck on
// "Loading settings…" forever.
func TestSettingsLoadRetriesTransient503AndRenders(t *testing.T) {
	withFastSettingsBackoffs(t, []time.Duration{
		10 * time.Millisecond,
		15 * time.Millisecond,
		20 * time.Millisecond,
	})

	var calls atomic.Int32
	a, ch := newUnloadedSettingsApp(t, "general", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/settings" {
			n := calls.Add(1)
			if n <= 2 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":"Alma server is starting"}`))
				return
			}
			_, _ = w.Write([]byte(`{"general":{"theme":"light"}}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})

	tt := ui.NewTester(a.SettingsView, 980, 740)
	pumpSettingsFrames(t, tt, ch, 3*time.Second, func() bool {
		return a.settingsTree != nil && !tt.HasText("Loading settings…") && tt.HasText("Tool model")
	})

	if got := calls.Load(); got < 3 {
		t.Fatalf("GET /api/settings calls = %d, want >= 3", got)
	}
	if a.settingsLoading || a.settingsLoadErr != "" {
		t.Fatalf("post-recovery state: loading=%v err=%q", a.settingsLoading, a.settingsLoadErr)
	}
}

// Persistent 503 exhausts bounded retries, clears settingsLoading, and shows a
// recoverable error UI with a Retry button (never an infinite spinner).
func TestSettingsLoadPersistent503ShowsRetryAndRecovers(t *testing.T) {
	withFastSettingsBackoffs(t, []time.Duration{
		10 * time.Millisecond,
		10 * time.Millisecond,
	})

	var healthy atomic.Bool
	var calls atomic.Int32
	a, ch := newUnloadedSettingsApp(t, "general", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/settings" {
			calls.Add(1)
			if !healthy.Load() {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":"Alma server is starting"}`))
				return
			}
			_, _ = w.Write([]byte(`{"general":{"theme":"light"}}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})

	// Simulate startup loadSettings exhausting bounded retries against persistent 503
	// before the user opens the Settings window.
	a.loadSettings(a.client)
	drainSettingsUpdates(ch)
	tt := ui.NewTester(a.SettingsView, 980, 740)
	pumpSettingsFrames(t, tt, ch, 3*time.Second, func() bool {
		return !a.settingsLoading && tt.HasText("Failed to load settings") && tt.HasText("Retry")
	})
	if tt.HasText("Loading settings…") {
		t.Fatal("still showing loading spinner after retries exhausted")
	}
	if !tt.HasText("alma api 503: Alma server is starting") {
		t.Fatalf("missing 503 error detail; texts=%v", tt.Texts())
	}
	if got := calls.Load(); got != 3 { // 1 initial + 2 retries
		t.Fatalf("initial attempts = %d, want 3", got)
	}

	// Backend becomes healthy; clicking Retry immediately recovers Settings.
	healthy.Store(true)
	if err := tt.Click("Retry"); err != nil {
		t.Fatalf("Retry button click failed: %v", err)
	}
	pumpSettingsFrames(t, tt, ch, 3*time.Second, func() bool {
		return a.settingsTree != nil && tt.HasText("Tool model") && !tt.HasText("Failed to load settings")
	})
}

type cancelOnceTransport struct {
	base     http.RoundTripper
	canceled atomic.Bool
}

func (tr *cancelOnceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path == "/api/settings" && !tr.canceled.Swap(true) {
		return nil, context.Canceled
	}
	return tr.base.RoundTrip(req)
}

// Regression test (Discord: kenton): a context.Canceled error must clear
// settingsLoading so closing & reopening Settings (or switching sections)
// immediately recovers rather than remaining wedged on "Loading settings…".
func TestSettingsLoadRecoversAfterCanceledOnReopenAndTabSwitch(t *testing.T) {
	withFastSettingsBackoffs(t, []time.Duration{10 * time.Millisecond})

	// Part 1: context.Canceled on initial load -> close & reopen recovers.
	t.Run("reopen_after_canceled", func(t *testing.T) {
		a, ch := newUnloadedSettingsApp(t, "general", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/settings" {
				_, _ = w.Write([]byte(`{"general":{"theme":"light"}}`))
				return
			}
			_, _ = w.Write([]byte(`{}`))
		})
		a.client.HTTP = &http.Client{
			Timeout:   5 * time.Second,
			Transport: &cancelOnceTransport{base: http.DefaultTransport},
		}

		// Startup loadSettings hits context.Canceled -> clears settingsLoading and records error.
		a.loadSettings(a.client)
		drainSettingsUpdates(ch)
		tt := ui.NewTester(a.SettingsView, 980, 740)
		pumpSettingsFrames(t, tt, ch, 3*time.Second, func() bool {
			return !a.settingsLoading && a.settingsLoadErr != "" && tt.HasText("Failed to load settings")
		})

		// Close and reopen Settings: must start a fresh load and recover.
		a.closeSettings()
		a.showSettings("general", "")
		pumpSettingsFrames(t, tt, ch, 3*time.Second, func() bool {
			return a.settingsTree != nil && tt.HasText("Tool model")
		})
	})

	// Part 2: switching sections in sidebar after a failed load retries immediately.
	t.Run("tab_switch_after_failure", func(t *testing.T) {
		var healthy atomic.Bool
		a, ch := newUnloadedSettingsApp(t, "general", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/settings" {
				if !healthy.Load() {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte(`{"error":"Alma server is starting"}`))
					return
				}
				_, _ = w.Write([]byte(`{"general":{"theme":"light"}}`))
				return
			}
			_, _ = w.Write([]byte(`{}`))
		})

		a.loadSettings(a.client)
		drainSettingsUpdates(ch)
		tt := ui.NewTester(a.SettingsView, 980, 740)
		pumpSettingsFrames(t, tt, ch, 3*time.Second, func() bool {
			return !a.settingsLoading && tt.HasText("Failed to load settings")
		})

		healthy.Store(true)
		if err := tt.Click("Chat"); err != nil {
			t.Fatalf("Chat sidebar tab click failed: %v", err)
		}
		pumpSettingsFrames(t, tt, ch, 3*time.Second, func() bool {
			return a.settingsTree != nil && a.sw.tab == "chat" && !tt.HasText("Failed to load settings") && !tt.HasText("Loading settings…")
		})
	})
}

// Companion /api/tool-model failing with 503 or stalling must NEVER block
// Settings from rendering once GET /api/settings succeeds.
func TestSettingsLoadRendersWhenCompanionToolModelFails503(t *testing.T) {
	withFastSettingsBackoffs(t, []time.Duration{10 * time.Millisecond})

	releaseToolModel := make(chan struct{})
	a, ch := newUnloadedSettingsApp(t, "general", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/settings":
			_, _ = w.Write([]byte(`{"general":{"theme":"light"}}`))
		case "/api/tool-model":
			select {
			case <-releaseToolModel:
			case <-r.Context().Done():
				return
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"Alma server is starting"}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	})
	// Registered after newUnloadedSettingsApp so LIFO cleanup releases
	// /api/tool-model before httptest.Server.Close waits for active handlers.
	t.Cleanup(func() { close(releaseToolModel) })

	tt := ui.NewTester(a.SettingsView, 980, 740)
	pumpSettingsFrames(t, tt, ch, 2*time.Second, func() bool {
		return a.settingsTree != nil && tt.HasText("Tool model") && !tt.HasText("Loading settings…")
	})
}

// Switching sections or reopening Settings while loadSettings is sleeping in
// retry backoff wakes the backoff timer immediately instead of waiting it out.
func TestSettingsLoadWakesBackoffImmediately(t *testing.T) {
	withFastSettingsBackoffs(t, []time.Duration{10 * time.Second})

	var calls atomic.Int32
	firstDone := make(chan struct{})
	secondDone := make(chan struct{})
	a, ch := newUnloadedSettingsApp(t, "general", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/settings" {
			if calls.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":"Alma server is starting"}`))
				close(firstDone)
				return
			}
			_, _ = w.Write([]byte(`{"general":{"theme":"light"}}`))
			select {
			case <-secondDone:
			default:
				close(secondDone)
			}
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})

	tt := ui.NewTester(a.SettingsView, 980, 740)
	select {
	case <-firstDone:
	case <-time.After(5 * time.Second):
		t.Fatal("first attempt did not run")
	}
	// Let loadSettings enter the 10s backoff select.
	time.Sleep(30 * time.Millisecond)

	start := time.Now()
	a.ensureSettingsLoaded(false)
	select {
	case <-secondDone:
	case <-time.After(3 * time.Second):
		t.Fatal("woken retry did not run promptly")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("wake took %v, expected immediate retry (backoff was 10s)", elapsed)
	}
	pumpSettingsFrames(t, tt, ch, 10*time.Second, func() bool {
		return a.settingsTree != nil && tt.HasText("Tool model")
	})
}

// Remote host Settings (rcLoadSettings) also retries transient 503s and clears
// settingsLoading on persistent error so it never gets wedged.
func TestRcSettingsLoadRetries503AndRecovers(t *testing.T) {
	withFastSettingsBackoffs(t, []time.Duration{10 * time.Millisecond})

	var calls atomic.Int32
	a, ch := newUnloadedSettingsApp(t, "general", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/settings" {
			if calls.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":"Alma server is starting"}`))
				return
			}
			_, _ = w.Write([]byte(`{"chat":{"defaultModel":"p:m"}}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	root := New()
	t.Cleanup(root.Close)
	a.rc.parent = root

	a.startRcSettingsLoad()
	tt := ui.NewTester(a.SettingsView, 980, 740)
	pumpSettingsFrames(t, tt, ch, 3*time.Second, func() bool {
		return a.swTree() != nil && a.defaultModel == "p:m" && !a.settingsLoading && a.settingsLoadErr == ""
	})
}

func TestSettingsShouldRetry(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{context.Canceled, false},
		{context.DeadlineExceeded, true},
		{errors.New("connection refused"), true},
		{&api.Error{Status: http.StatusServiceUnavailable, Message: "Alma server is starting"}, true},
		{&api.Error{Status: http.StatusBadGateway, Message: "bad gateway"}, true},
		{&api.Error{Status: http.StatusTooManyRequests, Message: "slow down"}, true},
		{&api.Error{Status: http.StatusBadRequest, Message: "bad request"}, false},
		{&api.Error{Status: http.StatusUnauthorized, Message: "unauthorized"}, false},
		{&api.Error{Status: http.StatusNotFound, Message: "not found"}, false},
	} {
		if got := settingsShouldRetry(tc.err); got != tc.want {
			t.Errorf("settingsShouldRetry(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}
