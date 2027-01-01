//go:build e2e

package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// sgShot is one settings page in one mode at one window width, as the
// grid report shows it.
type sgShot struct {
	Tab, Name, Mode string
	Width, Height   int
	File            string
	sgLayout
}

// TestE2ESettingsGrid walks every settings section in light and dark, at
// 720, 980 and 1600 wide (ALMA_GRID_WIDTHS, ALMA_GRID_MODES, ALMA_GRID_LANG and
// ALMA_E2E_TABS narrow it), and checks each against the settings grid
// (settings_grid.go): every card, section and page-level block spans the
// page column, the page's children are sgCardGap apart, every row's text
// and controls sit sgCardPadX in, and the page column has the same edges
// on every section at a width. With $ALMA_E2E_SHOTS it saves a shot of
// each page, grid-<mode>-<width>-<tab>.png, and grid.json with what was
// measured.
func TestE2ESettingsGrid(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	list := func(env, def string) []string {
		v := os.Getenv(env)
		if v == "" {
			v = def
		}
		return strings.Split(v, ",")
	}
	only := map[string]bool{}
	for _, id := range strings.Split(os.Getenv("ALMA_E2E_TABS"), ",") {
		if id != "" {
			only[id] = true
		}
	}
	height := 1400
	if v, err := strconv.Atoi(os.Getenv("ALMA_GRID_HEIGHT")); err == nil {
		height = v
	}
	dir := os.Getenv("ALMA_E2E_SHOTS")
	var shots []sgShot
	var bad []string
	for _, mode := range list("ALMA_GRID_MODES", "light,dark") {
		for _, ws := range list("ALMA_GRID_WIDTHS", "720,980,1600") {
			w, _ := strconv.Atoi(ws)
			p := &pump{ch: make(chan func(), 4096)}
			a := New()
			a.post = p.post
			a.themeSetting = mode
			tt := ui.NewTester(a.SettingsView, w, height)
			tt.SetScale(2)
			tt.SetDark(mode == "dark")
			// Frames are drawn for the pictures only: drawing in memory is
			// slow, and the layout is the same without it.
			tt.SetRendering(false)
			a.Connect(base)
			p.until(t, "settings", 20*time.Second, tt, func() bool {
				return a.settingsTree != nil && a.sw.providersAsked
			})
			// Settings the server sends again put its own language back.
			speak := func() {}
			if a.settingsTree != nil {
				g, _ := a.settingsTree["general"].(map[string]any)
				if g == nil {
					g = map[string]any{}
					a.settingsTree["general"] = g
				}
				g["theme"] = mode
				if lang := os.Getenv("ALMA_GRID_LANG"); lang != "" {
					speak = func() {
						if g, ok := a.settingsTree["general"].(map[string]any); ok {
							g["language"] = lang
						}
						if i18n.Tag() != lang {
							i18n.SetLanguage(lang)
						}
					}
				}
			}
			settle := func(d time.Duration) {
				// Both clocks run for d: the server's answers come in real time,
				// the fades play in the tester's, which a busy machine slows.
				end := time.Now().Add(d)
				for shown := time.Duration(0); shown < d || time.Now().Before(end); shown += 8 * time.Millisecond {
					select {
					case fn := <-p.ch:
						fn()
					default:
					}
					speak()
					tt.Advance(8 * time.Millisecond)
					tt.Frame()
					time.Sleep(2 * time.Millisecond)
				}
			}
			settle(800 * time.Millisecond)
			left, right := float32(-1), float32(-1)
			for _, tab := range settingsTabs {
				if len(only) > 0 && !only[tab.id] {
					continue
				}
				if !a.swTabShown(tab.id) {
					continue
				}
				a.sw.tab = tab.id
				tt.Move(1, 1)
				settle(900 * time.Millisecond)
				if tab.id == "mcp" {
					settle(1500 * time.Millisecond)
				}
				// A page still waiting for the server is empty or turns a
				// spinner, which asks for frames without end.
				l := sgMeasure(tt)
				for end := time.Now().Add(8 * time.Second); (l.Page.W == 0 || tt.FramePending()) && time.Now().Before(end); l = sgMeasure(tt) {
					settle(100 * time.Millisecond)
				}
				name := fmt.Sprintf("grid-%s-%d-%s", mode, w, tab.id)
				for _, b := range l.Bad {
					bad = append(bad, fmt.Sprintf("%s: %s", name, b))
				}
				if l.Page.W > 0 {
					if left < 0 {
						left, right = l.Left, l.Right
					} else if math.Abs(float64(l.Left-left)) > 0.5 || math.Abs(float64(l.Right-right)) > 0.5 {
						bad = append(bad, fmt.Sprintf("%s: page column %.1f–%.1f, not %.1f–%.1f as on the first section", name, l.Left, l.Right, left, right))
					}
				} else {
					bad = append(bad, name+": no page column")
				}
				shots = append(shots, sgShot{Tab: tab.id, Name: tab.name(), Mode: mode, Width: w, Height: height, File: name + ".png", sgLayout: l})
				if dir != "" {
					tt.SetRendering(true)
					tt.Frame()
					var buf bytes.Buffer
					err := png.Encode(&buf, tt.Image())
					tt.SetRendering(false)
					if err != nil {
						t.Fatal(err)
					}
					_ = os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644)
				}
			}
			a.Close()
		}
	}
	if dir != "" {
		js, _ := json.MarshalIndent(shots, "", " ")
		_ = os.WriteFile(filepath.Join(dir, "grid.json"), js, 0o644)
	}
	for _, s := range shots {
		t.Logf("%-5s %4d %-14s left=%.1f right=%.1f gaps=%v bad=%d", s.Mode, s.Width, s.Tab, s.Left, s.Right, s.Gaps, len(s.Bad))
	}
	for _, b := range bad {
		t.Error(b)
	}
}
