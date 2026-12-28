package app

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// A chat with no workspace shows an empty state with a way to pick a
// folder, not the "Preparing workspace…" spinner forever (yetone/alma#49).
func TestArtDockNoWorkspaceEmptyState(t *testing.T) {
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage("en") })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/threads/t1" {
			_, _ = w.Write([]byte(`{"id":"t1","title":"Hello","messages":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	a, _ := liveApp()
	a.client = api.NewClient(srv.URL)
	s := a.artS()
	s.lastCurrent = "t1"
	s.open, s.contentVisible = true, true
	s.tab = artTabFiles
	s.bindTried = time.Now() // keep the heal from starting the bind before the test does

	// Before the bind has answered, the dock still says it is preparing.
	tt := ui.NewTester(a.View, 1280, 900)
	mdSettle(tt)
	if !tt.HasText(i18n.T("artifactsUi.preparingWorkspace", "")) {
		t.Fatalf("preparing spinner missing before bind: %v", tt.Texts())
	}
	if tt.HasText(i18n.T("artifactsUi.noWorkspaceTitle", "")) {
		t.Fatalf("no-workspace state shown before bind: %v", tt.Texts())
	}

	// The bind resolves to a thread with no workspace: the empty state
	// replaces the spinner and offers the folder picker.
	a.artBind("t1")
	artConvWait(t, "bind to finish with no workspace", func() bool {
		return !s.binding && s.threadID == "t1" && s.wsID == ""
	})
	if !a.artNoWorkspace(s) {
		t.Fatal("no-workspace state not detected after bind")
	}
	mdSettle(tt)
	if tt.HasText(i18n.T("artifactsUi.preparingWorkspace", "")) {
		t.Fatalf("preparing spinner still shown for a chat with no workspace: %v", tt.Texts())
	}
	if !tt.HasText(i18n.T("artifactsUi.noWorkspaceTitle", "")) ||
		!tt.HasText(i18n.T("artifactsUi.noWorkspaceDetail", "")) ||
		!tt.HasText(i18n.T("artifactsUi.noWorkspaceAction", "")) {
		t.Fatalf("no-workspace empty state missing: %v", tt.Texts())
	}
	if err := tt.Click(i18n.T("artifactsUi.noWorkspaceAction", "")); err != nil {
		t.Fatalf("Choose Folder button not clickable: %v", err)
	}

	// A bound workspace and a herdr dock are not the no-workspace state.
	s.wsID = "ws1"
	if a.artNoWorkspace(s) {
		t.Fatal("bound workspace taken for no workspace")
	}
	s.wsID, s.hd = "", true
	if a.artNoWorkspace(s) {
		t.Fatal("herdr dock taken for no workspace")
	}
}
