package app

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// Settings → About offers the phone apps: iPhone and Android each open a
// QR with the link to the download under it.
func TestMobileAppRow(t *testing.T) {
	sh := newSettingsHarness(t, "about", 900)
	sh.frames(10)
	for _, app := range []struct{ button, scan, get, url string }{
		{"iPhone", "Scan to install Alma for iPhone", "Open TestFlight", "https://testflight.apple.com/join/rSzrhtBH"},
		{"Android", "Scan to download Alma for Android", "Download APK", "https://alma.now/android"},
	} {
		shows := func(want bool, when string) {
			t.Helper()
			for _, s := range []string{app.scan, app.get} {
				if _, ok := sh.tt.Find(s); ok != want {
					t.Fatalf("%s: %q shown = %v %s, want %v", app.button, s, ok, when, want)
				}
			}
		}
		click := func(s string) {
			t.Helper()
			if err := sh.tt.Click(s); err != nil {
				t.Fatalf("click %q: %v", s, err)
			}
			sh.frames(30)
		}
		shows(false, "before the click")
		click(app.button)
		shows(true, "after the click")
		// It hangs from its button, on the button's right edge.
		b, _ := sh.tt.Find(app.button)
		g, _ := sh.tt.Find(app.get)
		if g.Y <= b.Y+b.H || g.X+g.W > b.X+b.W+1 {
			t.Errorf("%s: popover's button at %+v, its trigger at %+v", app.button, g, b)
		}
		click(app.button)
		shows(false, "after a second click")
		click(app.button)
		click(app.get)
		shows(false, "once the download is opened")
		if o := sh.tt.OpenedURLs(); len(o) == 0 || o[len(o)-1] != app.url {
			t.Errorf("%s opened %v, want %s", app.button, o, app.url)
		}
	}
	st := pageState[aboutPage](&sh.a.sw, "about")
	if st.ios.qr == nil || st.android.qr == nil {
		t.Error("a QR did not encode")
	}
}

// People look for the apps by the phone they have.
func TestMobileAppRowSearchable(t *testing.T) {
	sh := newSettingsHarness(t, "general", 900)
	for _, q := range []string{"iphone", "ipad", "android", "apk", "testflight", "手机", "安卓"} {
		found := false
		for _, h := range sh.a.settingsSearch(q) {
			found = found || h.tab == "about" && h.anchor == mobileAppAnchor
		}
		if !found {
			t.Errorf("settings search %q does not find the Mobile app row", q)
		}
	}
}

// With $ALMA_SETTINGS_SHOTS set: About with each popover open, light and
// dark, as mobile-app-<mode>-<app>.png.
func TestMobileAppShots(t *testing.T) {
	dir := os.Getenv("ALMA_SETTINGS_SHOTS")
	if dir == "" {
		t.Skip("ALMA_SETTINGS_SHOTS not set")
	}
	for _, mode := range []string{"light", "dark"} {
		for _, app := range []string{"iPhone", "Android"} {
			t.Run(mode+"-"+app, func(t *testing.T) {
				sh := newSettingsHarness(t, "about", 760)
				sh.a.settingsTree["general"].(map[string]any)["theme"] = mode
				sh.a.themeSetting = mode
				sh.tt.SetScale(2)
				sh.tt.SetDark(mode == "dark")
				sh.frames(10)
				if err := sh.tt.Click(app); err != nil {
					t.Fatal(err)
				}
				sh.frames(30)
				var buf bytes.Buffer
				if err := png.Encode(&buf, sh.tt.Image()); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "mobile-app-"+mode+"-"+app+".png"), buf.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
