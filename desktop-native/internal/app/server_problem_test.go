package app

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/sidecar"
)

// A server that doesn't know bots (Node on its own, after an update that lost
// the Go server) left the page looking as if the bots were gone. It says why,
// keeps what was known, and Try again reads them (Discord: Elon#24).
func TestBotsPageSaysWhyItIsEmpty(t *testing.T) {
	var status atomic.Int32
	status.Store(http.StatusNotFound)
	bots := []map[string]any{
		{"id": "alma", "slug": "alma", "name": "Alma", "color": "#1f1f23", "isDefault": true, "enabled": true},
		{"id": "writer", "slug": "writer", "name": "Writer", "color": "#ec4899", "enabled": true},
	}
	sh := newSettingsHarnessWith(t, "bots", 2400, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/bots" && r.URL.Path != "/api/rooms" {
			return false
		}
		if s := int(status.Load()); s != http.StatusOK {
			w.WriteHeader(s)
			text := "Route not found"
			if s == http.StatusInternalServerError {
				text = "database is locked"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"error": text})
			return true
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"bots": bots, "proposals": []any{}, "rooms": []any{}})
		return true
	})
	const why = "Alma's server doesn't answer for bots and rooms right now. Restart Alma; if that doesn't help, install the latest version again."
	read := func() {
		t.Helper()
		sh.until(t, "the answer", func() bool { return sh.a.bots.loaded && !sh.a.bots.loading })
		sh.frames(3)
	}
	read()
	if !sh.tt.HasText(why) {
		t.Fatalf("no reason on the page: %q", sh.tt.Texts())
	}
	artThumbShot(t, sh.tt, "server-problem-bots")
	status.Store(http.StatusOK)
	sh.click(t, "Try again")
	read()
	if sh.tt.HasText(why) || !sh.tt.HasText("Writer") {
		t.Fatalf("after Try again: %q", sh.tt.Texts())
	}
	// Any other failure in the server's words, with the bots known so far.
	status.Store(http.StatusInternalServerError)
	sh.a.botsRefresh()
	read()
	if !sh.tt.HasText("database is locked") || !sh.tt.HasText("Writer") {
		t.Fatalf("after a failed read: %q", sh.tt.Texts())
	}
}

func TestServerProblemToast(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)
	for _, tc := range []struct {
		p           sidecar.Problem
		title, desc string
	}{
		{p: sidecar.Problem{}},
		{sidecar.Problem{Stale: "0.4.3062"}, "The update didn't finish", "Alma's server is still 0.4.3062. Quit Alma and install the latest version over it."},
		{sidecar.Problem{Missing: true}, "Alma's server is missing", "An antivirus may have removed it. Quit Alma and install the latest version over it."},
	} {
		a, _ := liveApp()
		tt := ui.NewTester(a.View, 1200, 800)
		a.ServerProblem(tc.p)
		for i := 0; i < 3; i++ {
			tt.Frame()
		}
		if tc.title == "" {
			if len(a.toasts) != 0 {
				t.Fatalf("a whole install was called broken: %+v", a.toasts[0])
			}
			continue
		}
		if !tt.HasText(tc.title) || !tt.HasText(tc.desc) || !tt.HasText("Download") {
			t.Fatalf("%+v shows %q", tc.p, tt.Texts())
		}
		tt.Advance(time.Second)
		tt.Frame()
		artThumbShot(t, tt, "server-problem-"+map[bool]string{true: "missing", false: "stale"}[tc.p.Missing])
	}
}
