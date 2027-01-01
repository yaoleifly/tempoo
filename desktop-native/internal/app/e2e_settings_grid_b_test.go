//go:build e2e

package app

import (
	"bytes"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestE2ESettingsGridChannels walks every Channels tab (Telegram, Discord,
// 飞书, Lark, WeChat, Email), each with its bot off and on (on only in the
// window's edited copy, nothing is saved), in light and dark at 720, 980
// and 1600 wide, and checks each against the settings grid the way
// TestE2ESettingsGrid checks a section.
func TestE2ESettingsGridChannels(t *testing.T) {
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
	dir := os.Getenv("ALMA_E2E_SHOTS")
	var bad []string
	for _, mode := range list("ALMA_GRID_MODES", "light,dark") {
		for _, ws := range list("ALMA_GRID_WIDTHS", "720,980,1600") {
			w, _ := strconv.Atoi(ws)
			p := &pump{ch: make(chan func(), 4096)}
			a := New()
			a.post = p.post
			a.themeSetting = mode
			tt := ui.NewTester(a.SettingsView, w, 1400)
			tt.SetScale(2)
			tt.SetDark(mode == "dark")
			a.Connect(base)
			p.until(t, "settings", 20*time.Second, tt, func() bool {
				return a.settingsTree != nil && a.sw.providersAsked
			})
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
					tt.Advance(8 * time.Millisecond)
					tt.Frame()
					time.Sleep(2 * time.Millisecond)
				}
			}
			settle(800 * time.Millisecond)
			a.sw.tab = "channels"
			settle(600 * time.Millisecond)
			left, right := float32(-1), float32(-1)
			for _, tab := range chTabs {
				for _, on := range []bool{false, true} {
					if a.sw.local == nil {
						a.sw.local = map[string]any{}
					}
					m, _ := a.sw.local[tab.id].(map[string]any)
					if m == nil {
						m = map[string]any{}
						a.sw.local[tab.id] = m
					}
					m["enabled"] = on
					pageState[chState](&a.sw, "channels").tab = tab.id
					tt.Move(1, 1)
					settle(700 * time.Millisecond)
					l := sgMeasure(tt)
					state := "off"
					if on {
						state = "on"
					}
					name := fmt.Sprintf("grid-%s-%d-channels-%s-%s", mode, w, tab.id, state)
					for _, b := range l.Bad {
						bad = append(bad, name+": "+b)
					}
					if l.Page.W <= 0 {
						bad = append(bad, name+": no page column")
					} else if left < 0 {
						left, right = l.Left, l.Right
					} else if l.Left != left || l.Right != right {
						bad = append(bad, fmt.Sprintf("%s: page column %.1f–%.1f, not %.1f–%.1f", name, l.Left, l.Right, left, right))
					}
					t.Logf("%-5s %4d %-8s %-3s left=%.1f right=%.1f gaps=%v bad=%d", mode, w, tab.id, state, l.Left, l.Right, l.Gaps, len(l.Bad))
					if dir != "" {
						var buf bytes.Buffer
						if err := png.Encode(&buf, tt.Image()); err != nil {
							t.Fatal(err)
						}
						_ = os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644)
					}
				}
			}
			a.Close()
		}
	}
	for _, b := range bad {
		t.Error(b)
	}
}
