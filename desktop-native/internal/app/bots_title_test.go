package app

import (
	"bytes"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// A bot's own chat is titled by the bot's face and name: not by the
// thread's title, which the server may have written over, and without the
// project before it; there is nothing to rename there. A plain chat keeps
// its project, title and Rename. With $ALMA_BOT_SHOTS set the windows are
// written there as PNGs.
func TestBotChatTitledByFaceAndName(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/threads") {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	scene := func(dark, dm, sidebar bool) (*App, *ui.Tester) {
		a, ts := liveApp()
		a.client = api.NewClient(srv.URL)
		ws := "w1"
		a.threads[0].Title, a.threads[0].WorkspaceID = "Trip notes from Tuesday", &ws
		ts.data.Thread = a.threads[0]
		a.sb.workspaces = []api.Workspace{{ID: ws, Name: "sonic_build", Path: "/w/sonic_build"}}
		a.sb.wsAsked = true
		th := "light"
		if dark {
			th = "dark"
		}
		a.settingsTree = map[string]any{"general": map[string]any{"theme": th}, "ui": map[string]any{}}
		a.themeSetting = th
		a.sidebarShown = sidebar
		a.bots.loaded = true
		av, id := "f:shield:calm", a.threads[0].ID
		bot := api.BotProfile{ID: "b1", Name: "Field Editor", Slug: "field-editor", Enabled: true, Avatar: &av, Color: "#52647a"}
		if dm {
			bot.DmThreadID = &id
		}
		a.bots.bots = []api.BotProfile{bot}
		a.sbTouch()
		tt := ui.NewTester(a.View, 1100, 700)
		tt.SetScale(2)
		tt.SetDark(dark)
		for i := 0; i < 8; i++ {
			tt.Advance(300e6)
			tt.Frame()
		}
		return a, tt
	}
	// inBar reports whether text shows in the title row.
	inBar := func(tt *ui.Tester, text string) bool {
		for _, r := range tt.FindAll(text) {
			if r.Y < 44 && r.W > 0 {
				return true
			}
		}
		return false
	}
	for _, sidebar := range []bool{true, false} {
		for _, dark := range []bool{false, true} {
			_, tt := scene(dark, true, sidebar)
			if !inBar(tt, "Field Editor") {
				t.Errorf("sidebar %v: the bot's name is not the title", sidebar)
			}
			for _, gone := range []string{"Trip notes from Tuesday", "sonic_build"} {
				if inBar(tt, gone) {
					t.Errorf("sidebar %v: %q is in the bot chat's title row", sidebar, gone)
				}
			}
			if dir := os.Getenv("ALMA_BOT_SHOTS"); dir != "" {
				name := "bot-title"
				if !sidebar {
					name += "-collapsed"
				}
				if dark {
					name += "-dark"
				}
				var buf bytes.Buffer
				if err := png.Encode(&buf, tt.Image()); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
	}

	for _, dm := range []bool{true, false} {
		a, tt := scene(false, dm, true)
		if !dm && !(inBar(tt, "Trip notes from Tuesday") && inBar(tt, "sonic_build")) {
			t.Error("a plain chat lost its title or its project")
		}
		a.sbOpenMenu(a.current, 300, 60)
		tt.Frame()
		tt.Frame()
		for _, label := range []string{"Rename", "Regenerate title"} {
			if got := len(tt.FindAll(label)) > 0; got == dm {
				t.Errorf("bot chat %v: %q in the menu is %v", dm, label, got)
			}
		}
	}
}
