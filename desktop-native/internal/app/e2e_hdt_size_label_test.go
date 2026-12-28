//go:build e2e

package app

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The size pill above a herdr terminal gives the size as Settings →
// Terminal does, in pixels, on one line. In a wider face "16 pt" broke
// between its number and its unit (GitHub: yetone/alma#80).
func TestE2EHdtSizeLabel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"result":{}}`))
	}))
	defer srv.Close()
	pane := &hdtPane{HostID: herdr.LocalHostID, HostName: "This Mac", ID: "p1", AgentStatus: "idle", Backend: &herdr.Backend{HostID: herdr.LocalHostID, Base: srv.URL, HTTP: srv.Client()}}
	var pal *theme.Palette
	a, p, tt := hdtE2E(t, 1014, 742, func(a *App, c *ui.Context, p *theme.Palette) {
		pal = p
		ui.Column(c).Grow(1).FillHeight().Children(func() { a.hdtScreen(c, pal, pane) })
	})
	for _, size := range []float32{9, 16, 22} {
		a.hdtSetSize(size)
		p.post(func() { tt.Frame() })
		hdtSettle(p, tt, 100*time.Millisecond)
		want := itoa(int(size)) + "px"
		r, ok := tt.Find(want)
		if !ok {
			t.Fatalf("no %q among the texts %q", want, tt.Texts())
		}
		if r.H > 20 { // one line, the label's 16
			t.Errorf("the size label %q is %v tall: it wraps", want, r.H)
		}
	}
}
