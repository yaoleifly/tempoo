package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// sgGridTabs are the sections TestSettingsPagesShareOneGrid draws: the
// ones a server answering {} to everything still fills with cards.
var sgGridTabs = []string{"general", "chat", "ui", "whisper", "workspace", "network", "data", "about"}

// Every settings page is laid out on the one grid of settings_grid.go
// (user report 2026-11-30: cards stood at different left and right
// edges, and different distances apart, from page to page): at 720 and
// 1600 wide, light and dark, each section's cards, sections and blocks
// span one page column, with the same left and right edges on every
// section, sgCardGap apart, and their rows' text and controls sgCardPadX
// in from the card.
func TestSettingsPagesShareOneGrid(t *testing.T) {
	prevLang := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prevLang)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) }))
	defer srv.Close()
	for _, mode := range []string{"light", "dark"} {
		for _, w := range []int{720, 1600} {
			a := New()
			a.client = api.NewClient(srv.URL)
			a.settingsTree = map[string]any{"general": map[string]any{"theme": mode}}
			a.themeSetting = mode
			a.showSettings("general", "")
			tt := ui.NewTester(a.SettingsView, w, 1400)
			tt.SetScale(2)
			tt.SetDark(mode == "dark")
			// Only the layout is measured, and drawing in memory is slow.
			tt.SetRendering(false)
			var left, right float32 = -1, -1
			var pages []string
			for _, tab := range sgGridTabs {
				a.sw.tab = tab
				for i := 0; i < 60; i++ {
					time.Sleep(time.Millisecond)
					tt.Advance(8 * time.Millisecond)
					tt.Frame()
				}
				l := sgMeasure(tt)
				name := fmt.Sprintf("%s %d %s", mode, w, tab)
				if l.Page.W <= 0 {
					t.Errorf("%s: no page column", name)
					continue
				}
				for _, b := range l.Bad {
					t.Errorf("%s: %s", name, b)
				}
				var tops int
				for _, b := range l.Boxes {
					if b.Top {
						tops++
					}
				}
				if tops < 2 {
					t.Errorf("%s: %d cards or sections on the page column, want at least 2", name, tops)
				}
				if left < 0 {
					left, right = l.Left, l.Right
				} else if d1, d2 := l.Left-left, l.Right-right; d1 > 0.5 || d1 < -0.5 || d2 > 0.5 || d2 < -0.5 {
					t.Errorf("%s: page column %.1f–%.1f, not %.1f–%.1f as on %s", name, l.Left, l.Right, left, right, sgGridTabs[0])
				}
				pages = append(pages, fmt.Sprintf("%s gaps=%v", tab, l.Gaps))
			}
			t.Logf("%s %d: column %.1f–%.1f; %s", mode, w, left, right, strings.Join(pages, "; "))
			a.Close()
		}
	}
}
