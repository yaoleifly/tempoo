package app

import (
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"
)

// A user-created bot can be deleted from Settings → Bots without first
// finding its editor (X: @AXmake110): its row has a Delete button and a
// context menu with "Delete bot…", both behind a "Delete {{bot}}?" alert
// that sends DELETE /api/bots/:id only on Delete. The default bot offers
// neither.
func TestSettingsBotsDeleteFromRow(t *testing.T) {
	var mu sync.Mutex
	deleted := []string{}
	gone := false
	serve := func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/bots":
			mu.Lock()
			g := gone
			mu.Unlock()
			body := `{"bots":[{"id":"alma","slug":"alma","name":"Alma","color":"#1f1f23","isDefault":true,"enabled":true},` +
				`{"id":"writer","slug":"writer","name":"Writer","color":"#ec4899","enabled":true}],"proposals":[]}`
			if g {
				body = `{"bots":[{"id":"alma","slug":"alma","name":"Alma","color":"#1f1f23","isDefault":true,"enabled":true}],"proposals":[]}`
			}
			w.Write([]byte(body))
			return true
		case r.Method == http.MethodDelete && r.URL.Path == "/api/bots/writer":
			mu.Lock()
			deleted = append(deleted, r.URL.Path)
			gone = true
			mu.Unlock()
			w.Write([]byte(`{"ok":true}`))
			return true
		}
		return false
	}
	sh := newSettingsHarnessWith(t, "bots", 2400, serve)
	settle := func() {
		for i := 0; i < 40; i++ {
			sh.frames(1)
		}
	}
	settle()
	shot := func(name string) {
		if dir := os.Getenv("ALMA_BOTDEL_SHOTS"); dir != "" {
			if f, err := os.Create(filepath.Join(dir, name+".png")); err == nil {
				_ = png.Encode(f, sh.tt.Image())
				f.Close()
			}
		}
	}
	shot("desktop-bots-rows")

	if !sh.tt.HasText("Writer  @writer") {
		t.Fatalf("Writer row not shown: %q", sh.tt.Texts())
	}
	// Only the custom bot's row has Delete.
	if n := len(distinctRects(sh.tt.FindAll("Delete"))); n != 1 {
		t.Fatalf("want 1 row Delete button (custom bot only), got %d: %q", n, sh.tt.Texts())
	}

	// The default bot's context menu has no delete.
	if err := sh.tt.RightClick("Alma  @alma"); err != nil {
		t.Fatal(err)
	}
	if got := sh.tt.Menu(); slices.Contains(got, "Delete bot…") || len(got) == 0 {
		t.Fatalf("default bot menu = %q", got)
	}
	sh.tt.CloseMenu()

	// The custom bot's context menu → Delete Bot… → alert; Cancel sends nothing.
	if err := sh.tt.RightClick("Writer  @writer"); err != nil {
		t.Fatal(err)
	}
	if got, want := sh.tt.Menu(), []string{"Open 1:1 DM", "Edit", "-", "Delete bot…"}; !slices.Equal(got, want) {
		t.Fatalf("custom bot menu = %q, want %q", got, want)
	}
	if err := sh.tt.ChooseMenuItem("Delete bot…"); err != nil {
		t.Fatal(err)
	}
	settle()
	if !sh.tt.HasText("Delete Writer?") {
		t.Fatalf("no confirmation after Delete bot…: %q", sh.tt.Texts())
	}
	shot("desktop-bots-delete-confirm")
	sh.click(t, "Cancel")
	settle()
	if sh.tt.HasText("Delete Writer?") {
		t.Fatalf("alert still open after Cancel")
	}
	mu.Lock()
	if len(deleted) != 0 {
		t.Fatalf("Cancel sent %q", deleted)
	}
	mu.Unlock()

	// The row's Delete button → alert → Delete sends the request, and the
	// row goes once the list reloads.
	rowDel := distinctRects(sh.tt.FindAll("Delete"))
	if len(rowDel) != 1 {
		t.Fatalf("row Delete: %v", rowDel)
	}
	sh.tt.ClickAt(rowDel[0].X+rowDel[0].W/2, rowDel[0].Y+rowDel[0].H/2)
	settle()
	if !sh.tt.HasText("Delete Writer?") {
		t.Fatalf("no confirmation after row Delete: %q", sh.tt.Texts())
	}
	var confirm *struct{ x, y float32 }
	for _, r := range distinctRects(sh.tt.FindAll("Delete")) {
		if r != rowDel[0] {
			confirm = &struct{ x, y float32 }{r.X + r.W/2, r.Y + r.H/2}
		}
	}
	if confirm == nil {
		t.Fatalf("no Delete button in the alert: %q", sh.tt.Texts())
	}
	sh.tt.ClickAt(confirm.x, confirm.y)
	for i := 0; i < 300; i++ {
		sh.frames(1)
		mu.Lock()
		n := len(deleted)
		mu.Unlock()
		if n > 0 && !sh.tt.HasText("Writer  @writer") {
			break
		}
	}
	mu.Lock()
	got := slices.Clone(deleted)
	mu.Unlock()
	if !slices.Equal(got, []string{"/api/bots/writer"}) {
		t.Fatalf("DELETE requests = %q, want one for writer", got)
	}
	if sh.tt.HasText("Writer  @writer") {
		t.Fatalf("deleted bot still listed: %q", sh.tt.Texts())
	}
}

// distinctRects drops repeats: a button is found both by its label and by
// its text, the text's box inside the button's.
func distinctRects(rs []ui.Rect) []ui.Rect {
	in := func(a, b ui.Rect) bool { // a's center lies in b
		x, y := a.X+a.W/2, a.Y+a.H/2
		return x >= b.X && x <= b.X+b.W && y >= b.Y && y <= b.Y+b.H
	}
	var out []ui.Rect
	for _, r := range rs {
		dup := false
		for _, o := range out {
			if in(r, o) || in(o, r) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, r)
		}
	}
	return out
}
