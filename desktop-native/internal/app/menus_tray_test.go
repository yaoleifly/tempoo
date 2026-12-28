package app

import (
	"bytes"
	"image/png"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The tray menu follows the UI language (Discord: tangcuyu, Linux).
func TestMenusTrayItemsTranslated(t *testing.T) {
	prev := i18n.Language()
	t.Cleanup(func() { i18n.SetLanguage(prev) })
	want := map[string][]string{
		"en": {"Show Alma", "Quick Chat", "", "Activity Recorder", "", "Settings", "", "Quit Alma"},
		"zh": {"显示 Alma", "快速对话", "", "活动记录器", "", "设置", "", "退出 Alma"},
		"ja": {"Alma を表示", "クイックチャット", "", "アクティビティレコーダー", "", "設定", "", "Alma を終了"},
	}
	for lang, labels := range want {
		i18n.SetLanguage(lang)
		a := New()
		items := a.menusTrayItems(i18n.T("tray.activityRecorder", ""), i18n.T("tray.startRecording", ""))
		if len(items) != len(labels) {
			t.Fatalf("%s: %d items, want %d", lang, len(items), len(labels))
		}
		for i, it := range items {
			if it.Label != labels[i] {
				t.Errorf("%s: item %d = %q, want %q", lang, i, it.Label, labels[i])
			}
		}
		for _, sub := range items[3].Submenu {
			if lang != "en" && (sub.Label == "Start recording" || sub.Label == "Show recent activity digest" || sub.Label == "Open recorder settings…") {
				t.Errorf("%s: submenu still English: %q", lang, sub.Label)
			}
		}
	}
}

// Windows defaults to the two-tone portrait (readable on dark and light
// taskbars without inverting the face into a white silhouette, Discord: Smb),
// with an explicit opt-in to the monochrome template.
func TestMenusTrayIconSelection(t *testing.T) {
	cases := []struct {
		goos, style string
		dark        bool
		wantData    []byte
		wantTmpl    bool
	}{
		{"darwin", "", false, menusTrayTemplate, true},
		{"darwin", "", true, menusTrayTemplateDark, true},
		{"darwin", trayIconStyleOriginal, false, menusTrayTemplate, true},
		{"darwin", trayIconStyleOriginal, true, menusTrayTemplateDark, true},
		{"linux", "", false, menusTrayColor, false},
		{"linux", "", true, menusTrayColor, false},
		{"linux", trayIconStyleMonochrome, false, menusTrayColor, false},
		{"linux", trayIconStyleMonochrome, true, menusTrayColor, false},
		{"windows", "", false, menusTrayColor, false},
		{"windows", "", true, menusTrayColor, false},
		{"windows", trayIconStyleOriginal, false, menusTrayColor, false},
		{"windows", trayIconStyleOriginal, true, menusTrayColor, false},
		{"windows", "unknown", false, menusTrayColor, false},
		{"windows", "unknown", true, menusTrayColor, false},
		{"windows", trayIconStyleMonochrome, false, menusTrayTemplate, true},
		{"windows", trayIconStyleMonochrome, true, menusTrayTemplateDark, true},
	}
	for _, tc := range cases {
		got, tmpl := menusTrayIcon(tc.goos, tc.style, tc.dark)
		if tmpl != tc.wantTmpl || !bytes.Equal(got, tc.wantData) {
			t.Errorf("menusTrayIcon(%q, %q, dark %v) = (len=%d, tmpl=%v), want (len=%d, tmpl=%v)",
				tc.goos, tc.style, tc.dark, len(got), tmpl, len(tc.wantData), tc.wantTmpl)
		}
	}
}

// A template is alpha only and its ink is white on a dark bar: the portrait
// for that bar has a lit face with eyes cut out of it, the one for a light bar
// a clear face with eyes of ink (X: @hyou_yhb, whose dark menu bar showed a
// black face in white hair). Both are 36 pixels tall, the 18 points mygo
// shows on a Retina display; 32 came out blurred.
func TestMenusTrayFaceReadsOnBothBars(t *testing.T) {
	for _, tc := range []struct {
		name            string
		data            []byte
		hair, face, eye bool // whether each is ink
	}{
		{"light bar", menusTrayTemplate, true, false, true},
		{"dark bar", menusTrayTemplateDark, true, true, false},
	} {
		img, err := png.Decode(bytes.NewReader(tc.data))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if b := img.Bounds(); b.Dx() != 36 || b.Dy() != 36 {
			t.Errorf("%s: %dx%d pixels, want 36x36", tc.name, b.Dx(), b.Dy())
		}
		for _, p := range []struct {
			what string
			x, y int
			ink  bool
		}{
			{"hair", 18, 6, tc.hair}, {"face", 20, 28, tc.face},
			{"left eye", 11, 20, tc.eye}, {"right eye", 22, 19, tc.eye},
		} {
			_, _, _, a := img.At(p.x, p.y).RGBA()
			if a >>= 8; (a > 160) != p.ink || a > 95 && a <= 160 {
				t.Errorf("%s: %s has alpha %d, want ink %v", tc.name, p.what, a, p.ink)
			}
		}
	}
}
