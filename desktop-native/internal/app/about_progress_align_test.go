package app

import (
	"bytes"
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// About's download progress, in Chinese with a monospaced UI font: the
// status line sits whole above the bar, and the numbers under it share one
// line, the percentage spaced from the sizes (Discord: tangcuyu, Linux).
func TestAboutProgressAligned(t *testing.T) {
	prev := aboutUpd
	t.Cleanup(func() { aboutUpd = prev })
	for _, font := range []string{"", theme.FontMono} {
		aboutUpd = aboutUpdate{status: "downloading", version: "0.4.1464", downloading: true, transferred: 34_900_000 * 1024 / 1000, total: 39_300_000 * 1024 / 1000, bps: 687.2 * 1024}
		sh := newSettingsHarness(t, "about", 900)
		i18n.SetLanguage("zh")
		sh.a.settingsTree = map[string]any{"general": map[string]any{"theme": "dark"}, "ui": map[string]any{"fontFamily": font}}
		sh.tt.SetDark(true)
		sh.frames(30)
		status, ok := sh.tt.Find(aboutStatusMessage(&aboutUpd))
		if !ok {
			t.Fatalf("font %q: no status line in %q", font, sh.tt.Texts())
		}
		// The numbers are one text: one line, one baseline, single spaces.
		var line string
		for _, s := range sh.tt.Texts() {
			if strings.Contains(s, "88.8%") {
				if line != "" {
					t.Fatalf("font %q: the numbers are split over texts %q and %q", font, line, s)
				}
				line = s
			}
		}
		if !strings.HasPrefix(line, "88.8% (") || !strings.Contains(line, ") · ") || !strings.Contains(line, " · ETA ") {
			t.Fatalf("font %q: numbers line %q", font, line)
		}
		nums, _ := sh.tt.Find(line)
		if nums.H > lhXs*textXs*1.5 {
			t.Errorf("font %q: numbers line wraps at this width: %+v", font, nums)
		}
		// The status line, then the bar (6.5) under it, then the numbers.
		if gap := nums.Y - (status.Y + status.H); gap < 6.5+sgTextY {
			t.Errorf("font %q: status %+v and numbers %+v leave %.1f for the bar", font, status, nums, gap)
		}
		if dir := os.Getenv("ALMA_SETTINGS_SHOTS"); dir != "" {
			var b bytes.Buffer
			_ = png.Encode(&b, sh.tt.Image())
			name := "about-progress-default.png"
			if font != "" {
				name = "about-progress-mono.png"
			}
			_ = os.WriteFile(dir+"/"+name, b.Bytes(), 0o644)
		}
	}
}
