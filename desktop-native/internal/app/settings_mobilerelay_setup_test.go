package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func TestMobileRelayGuideURLForLocale(t *testing.T) {
	orig := i18n.Language()
	defer i18n.SetLanguage(orig)

	for _, tc := range []struct {
		lang string
		want string
	}{
		{"en", mobileRelayGuideURL},
		{"ja", mobileRelayGuideURL},
		{"ru", mobileRelayGuideURL},
		{"zh", mobileRelayGuideURLZH},
		{"zh-CN", mobileRelayGuideURLZH},
	} {
		i18n.SetLanguage(tc.lang)
		if got := mobileRelayGuideURLForLocale(); got != tc.want {
			t.Errorf("lang=%q: mobileRelayGuideURLForLocale() = %q, want %q", tc.lang, got, tc.want)
		}
	}
}

func TestMobileRelaySetupWithAlmaStagesWhenOffline(t *testing.T) {
	a := New()
	a.current = "t1"
	a.draft["t1"] = "existing"
	a.settingsOpen = true

	a.mobileRelaySetupWithAlma()

	if a.settingsOpen {
		t.Fatal("settingsOpen should be false after mobileRelaySetupWithAlma")
	}
	if a.current != "" {
		t.Fatalf("current = %q, want empty (new chat)", a.current)
	}
	got := a.draft[""]
	if !strings.Contains(got, "relay-setup") {
		t.Fatalf("new chat draft = %q, want mention of relay-setup skill", got)
	}
	if a.draft["t1"] != "existing" {
		t.Fatal("existing thread draft should remain intact")
	}
	if a.cmp.refFocus == nil || *a.cmp.refFocus != "" || a.cmp.caret != len([]rune(got)) {
		t.Fatalf("expected composer focus on new chat with caret at %d, got focus=%v caret=%d", len([]rune(got)), a.cmp.refFocus, a.cmp.caret)
	}
	if a.cmp.submitting {
		t.Fatal("offline fallback should stage prompt rather than submit")
	}
}

func TestMobileRelaySetupWithAlmaAutoSubmitsWhenReady(t *testing.T) {
	var mu sync.Mutex
	var createdBody map[string]any
	var updatedPatch map[string]any
	createdCh := make(chan struct{}, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/threads":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			createdBody = body
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":    "t-relay-setup",
				"title": api.NewThreadTitle,
				"model": "p:m1",
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/threads/t-relay-setup":
			var patch map[string]any
			_ = json.NewDecoder(r.Body).Decode(&patch)
			mu.Lock()
			updatedPatch = patch
			mu.Unlock()
			select {
			case createdCh <- struct{}{}:
			default:
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":    "t-relay-setup",
				"title": api.NewThreadTitle,
				"model": "p:m1",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := New()
	defer a.Close()
	a.client = api.NewClient(srv.URL)
	a.socket = &api.Socket{}
	settledCh := make(chan struct{}, 1)
	a.post = func(fn func()) {
		fn()
		if a.current == "t-relay-setup" {
			select {
			case settledCh <- struct{}{}:
			default:
			}
		}
	}
	a.models = []api.Model{{ProviderID: "p", ID: "m1"}}
	a.cmp.skillList = []api.SKSkill{{ID: "sk-relay", Name: "relay-setup", Enabled: true}}
	a.current = "t1"
	a.draft["t1"] = "existing"
	a.settingsOpen = true

	a.mobileRelaySetupWithAlma()

	if a.settingsOpen {
		t.Fatal("settingsOpen should be false after mobileRelaySetupWithAlma")
	}
	if a.draft["t1"] != "existing" {
		t.Fatal("existing thread draft should remain intact")
	}
	select {
	case <-createdCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for auto-submitted thread creation")
	}
	select {
	case <-settledCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for new thread to become current")
	}
	mu.Lock()
	defer mu.Unlock()
	if createdBody["workspaceId"] != nil {
		t.Fatalf("expected no workspaceId on relay setup chat, got %v", createdBody["workspaceId"])
	}
	rawSkills, _ := updatedPatch["skillIds"].([]any)
	foundSkill := false
	for _, s := range rawSkills {
		if str, _ := s.(string); str == "sk-relay" {
			foundSkill = true
			break
		}
	}
	if !foundSkill {
		t.Fatalf("expected relay-setup skill id in patch skillIds, got %#v", updatedPatch["skillIds"])
	}
}

func TestMobileRelaySelfHostRowRenderedAndClickable(t *testing.T) {
	orig := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(orig)

	var mu sync.Mutex
	status := map[string]any{
		"enabled":        true,
		"serverUrl":      "https://relay.alma.now",
		"hasToken":       true,
		"accountEmail":   "someone@example.com",
		"state":          "connected",
		"e2eEncryption":  true,
		"autoDeviceName": "HQ",
		"pairingLink":    "alma://connect?u=https%3A%2F%2Frelay.alma.now&k=4hkhciVxqZqxvLkhouES9u8abcdefghijklmnopqrstu&e2e=1",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/mobile-relay/status":
			_ = json.NewEncoder(w).Encode(status)
		case "/api/settings":
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := New()
	defer a.Close()
	a.client = api.NewClient(srv.URL)
	a.settingsTree = map[string]any{}
	a.sw.tab, a.settingsTab, a.settingsOpen = "mobileRelay", "mobileRelay", true

	st := pageState[mobileRelayState](&a.sw, "mobileRelay")
	st.status = &api.MobileRelayStatus{
		Enabled:       true,
		ServerURL:     "https://relay.alma.now",
		HasToken:      true,
		State:         "connected",
		E2EEncryption: func() *bool { b := true; return &b }(),
		PairingLink: func() *string {
			s := "alma://connect?u=https%3A%2F%2Frelay.alma.now&k=4hkhciVxqZqxvLkhouES9u8abcdefghijklmnopqrstu&e2e=1"
			return &s
		}(),
	}

	tt := ui.NewTester(a.SettingsView, 980, 820)
	tt.Frame()
	tt.Frame()

	for _, want := range []string{"Self-hosted relay", "Learn more", "Set up with Alma"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("Remote Access (on) missing %q", want)
		}
	}
	if err := tt.Click("Learn more"); err != nil {
		t.Fatalf("click Learn more: %v", err)
	}
	tt.Frame()
	opened := tt.OpenedURLs()
	if len(opened) == 0 || opened[len(opened)-1] != mobileRelayGuideURL {
		t.Fatalf("opened URLs = %v, want last = %q", opened, mobileRelayGuideURL)
	}

	if err := tt.Click("Set up with Alma"); err != nil {
		t.Fatalf("click Set up with Alma: %v", err)
	}
	tt.Frame()
	if a.settingsOpen {
		t.Fatal("clicking Set up with Alma should close Settings")
	}
	if !strings.Contains(a.draft[""], "relay-setup") {
		t.Fatalf("expected relay-setup prompt staged, got %q", a.draft[""])
	}
}
