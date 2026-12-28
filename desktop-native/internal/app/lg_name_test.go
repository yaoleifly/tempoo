package app

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestLgCallsign(t *testing.T) {
	for in, want := range map[string]string{"ada": "Ada", "小明": "小明", "éloïse": "Éloïse", "": ""} {
		if got := lgCallsign(in); got != want {
			t.Errorf("lgCallsign(%q) = %q, want %q", in, got, want)
		}
	}
}

// A member can be renamed on its card, in any language, and New squad is
// in sight beside the squad's name (X: KoKoQwQ46). A name the server
// refuses leaves the old one in the field.
func TestLegionRenameAndNewSquadButton(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	var squad map[string]any
	if err := json.Unmarshal([]byte(lgFakeSquad), &squad); err != nil {
		t.Fatal(err)
	}
	squad["scaffold"] = nil
	unit := func(id string) map[string]any {
		for _, sl := range squad["slots"].([]any) {
			if u := sl.(map[string]any)["unit"].(map[string]any); u["id"] == id {
				return u
			}
		}
		return nil
	}
	fs := &lgFakeServer{bodies: map[string]map[string]any{}, squads: []map[string]any{squad}}
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/legion/unit/update" {
			fs.ServeHTTP(w, r)
			return
		}
		fs.mu.Lock()
		defer fs.mu.Unlock()
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		cs, _ := b["callsign"].(string)
		asked = append(asked, cs)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(cs, " ") {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"a callsign is up to 24 letters, digits and dashes, starting with a letter"}`))
			return
		}
		u := unit(b["unit"].(string))
		u["callsign"] = cs
		_ = json.NewEncoder(w).Encode(u)
	}))
	defer srv.Close()

	a := New()
	defer a.cancel()
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	a.sb.workspaces = []api.Workspace{{ID: "p1", Path: "/x/alma", Name: "alma"}}
	a.lg().place = "p1"
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(1000).Height(1000).Background(p.Background).Children(func() { a.lgPage(c, p) })
	}, 1000, 1000)
	tt.SetScale(2)
	run := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for !cond() {
			select {
			case fn := <-posted:
				fn()
			case <-deadline:
				t.Fatalf("timed out waiting for %s\n%s", what, strings.Join(tt.Texts(), "\n"))
			case <-time.After(5 * time.Millisecond):
			}
			tt.Frame()
		}
		tt.Advance(400 * time.Millisecond)
		tt.Frame()
	}
	shot := func(name string) {
		if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
			var b bytes.Buffer
			_ = png.Encode(&b, tt.Image())
			_ = os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o644)
		}
	}
	tt.Frame()
	run("the squad", func() bool { return tt.HasText("Bolt") })

	if err := tt.Click("Bolt"); err != nil {
		t.Fatal(err)
	}
	run("the card", func() bool { return a.lgx().unit == "u2" && tt.HasText("Callsign") })
	field := func() {
		t.Helper()
		// The box is right under its label.
		r, ok := tt.Find("Callsign")
		if !ok {
			t.Fatal("no callsign field")
		}
		tt.ClickAt(r.X+20, r.Y+r.H+20)
		tt.Frame()
		tt.Key(ui.Cmd, ui.KeyA)
	}
	field()
	tt.Type("小明")
	tt.Frame()
	tt.KeyDown(ui.KeyEnter)
	run("the new name", func() bool { return lgUnitName(a, "u2") == "小明" })
	if a.lgx().nameBuf != "小明" || !tt.HasText("小明") {
		t.Errorf("the field says %q", a.lgx().nameBuf)
	}
	shot("legion-rename.png")

	field()
	tt.Type("小 明")
	tt.Frame()
	tt.KeyDown(ui.KeyEnter)
	run("the refusal", func() bool { return len(asked) == 2 && a.lg().busy == "" })
	if a.lgx().nameBuf != "小明" || lgUnitName(a, "u2") != "小明" {
		t.Errorf("after a refused name: field %q, unit %q", a.lgx().nameBuf, lgUnitName(a, "u2"))
	}

	a.lgx().unit = ""
	run("the card gone", func() bool { return !tt.HasText("Callsign") })
	shot("legion-newsquad.png")
	r := tt.FindAll("alma")
	if len(r) == 0 {
		t.Fatalf("no squad name: %q", tt.Texts())
	}
	if err := tt.Click("New squad"); err != nil {
		// An icon button has no text of its own: it is right of the name.
		hit := false
		for x := r[0].X + r[0].W; x < r[0].X+r[0].W+90 && !hit; x += 6 {
			tt.ClickAt(x, r[0].Y+r[0].H/2)
			tt.Frame()
			if a.lg().switcher {
				a.lg().switcher = false
				tt.Frame()
				tt.Advance(400 * time.Millisecond)
				tt.Frame()
			}
			hit = a.lg().assembling
		}
		if !hit {
			t.Fatal("no New squad button beside the squad's name")
		}
	}
	if !a.lg().assembling {
		t.Fatal("New squad did not open the assembly")
	}
}

func lgUnitName(a *App, id string) string {
	for _, u := range a.lg().roster {
		if u.ID == id {
			return u.Callsign
		}
	}
	return ""
}
