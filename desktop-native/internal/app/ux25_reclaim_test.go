package app

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Settings → Data shows the database's size; Reclaim space asks the server
// to VACUUM and shows the size after.
func TestUx25Reclaim(t *testing.T) {
	fxWithLang(t, "en") // restored after: a leaked language breaks later tests
	var reclaimed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/data/storage":
			w.Write([]byte(`{"bytes":3145728}`))
		case "/api/data/reclaim":
			if r.Method == http.MethodPost {
				reclaimed.Store(true)
			}
			w.Write([]byte(`{"before":3145728,"after":1048576}`))
		default:
			w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	a := New()
	a.client = api.NewClient(srv.URL)
	a.settingsTree = map[string]any{}
	a.showSettings("data", "")
	tt := ui.NewTester(a.SettingsView, 980, 900)
	frames := func() {
		for i := 0; i < 30; i++ {
			time.Sleep(5 * time.Millisecond)
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	if !tt.HasText("3.0 MB") {
		t.Fatalf("no database size: %q", tt.Texts())
	}
	if err := tt.Click("Reclaim space"); err != nil {
		t.Fatal(err)
	}
	frames()
	if !reclaimed.Load() {
		t.Fatal("Reclaim space did not ask the server")
	}
	if !tt.HasText("1.0 MB") {
		t.Fatalf("the size did not update: %q", tt.Texts())
	}
	if !tt.HasText("Freed 2.0 MB") {
		t.Fatalf("no toast: %q", tt.Texts())
	}
}
