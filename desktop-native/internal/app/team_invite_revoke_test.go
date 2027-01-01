package app

import (
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
)

// An invite handed out by mistake can be taken back: the open ones are
// listed under the new-invite field, each with Revoke (Discord: Lifesign).
func TestTeamOpenInviteRevoke(t *testing.T) {
	var mu sync.Mutex
	deleted := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "DELETE" && r.URL.Path == "/api/team/host/invites/h1":
			deleted = "h1"
			_, _ = w.Write([]byte(`{"ok":true}`))
		case r.Method == "GET" && r.URL.Path == "/api/team/host/invites":
			_, _ = w.Write([]byte(`{"invites":[{"id":"h2","name":null,"createdAt":"2026-12-01T00:00:00Z","expiresAt":"2099-12-08T00:00:00Z","usedBy":null}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a := New()
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	who := "Ada"
	used := "m1"
	st := &teamState{
		invite: &api.TeamInvite{ID: "h1", Code: "abc"},
		invites: []api.TeamInviteRow{
			{ID: "h1", Name: &who, ExpiresAt: "2099-12-08T00:00:00Z"},
			{ID: "h2", ExpiresAt: "2099-12-08T00:00:00Z"},
			{ID: "h3", ExpiresAt: "2099-12-08T00:00:00Z", UsedBy: &used},
			{ID: "h4", ExpiresAt: "2020-01-01T00:00:00Z"},
		},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Padding(16, 16).Children(func() { a.teamOpenInvites(c, a.palette(c), st) })
	}, 520, 200)
	tt.Frame()
	shot := func(name string) {
		if dir := os.Getenv("DESIGN_SHOTS_DIR"); dir != "" {
			_ = os.MkdirAll(dir, 0o755)
			f, _ := os.Create(filepath.Join(dir, name+".png"))
			_ = png.Encode(f, tt.Image())
			f.Close()
		}
	}
	shot("open-invites")
	if !tt.HasText("Ada") || !tt.HasText("Unnamed") {
		t.Fatalf("open invites not listed: %q", tt.Texts())
	}
	if n := len(tt.FindAll("Revoke")); n != 2 {
		t.Fatalf("%d Revoke buttons, want 2 (used and expired ones are not open): %q", n, tt.Texts())
	}
	r, _ := tt.Find("Ada")
	all := tt.FindAll("Revoke")
	var first ui.Rect
	for _, b := range all {
		if b.Y <= r.Y+r.H && b.Y+b.H >= r.Y {
			first = b
		}
	}
	tt.ClickAt(first.X+first.W/2, first.Y+first.H/2)
	tt.Frame()
	for end := time.Now().Add(5 * time.Second); st.invite != nil || len(st.invites) != 1; {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(50 * time.Millisecond):
		}
		tt.Frame()
		if time.Now().After(end) {
			t.Fatalf("revoke did not land: invite=%v invites=%d", st.invite, len(st.invites))
		}
	}
	tt.Frame()
	mu.Lock()
	defer mu.Unlock()
	if deleted != "h1" {
		t.Fatalf("DELETE went to %q", deleted)
	}
	if tt.HasText("Ada") || len(tt.FindAll("Revoke")) != 2 {
		t.Fatalf("Ada's invite still listed: %q", tt.Texts())
	}
	shot("open-invites-after")
}
