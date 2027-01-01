package app

import (
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func fakeApp(t *testing.T, dir, name, id string) string {
	t.Helper()
	app := filepath.Join(dir, name+".app")
	if err := os.MkdirAll(filepath.Join(app, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
	<key>CFBundleName</key>
	<string>` + name + `</string>
	<key>CFBundleIdentifier</key>
	<string>` + id + `</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	return app
}

// An app dropped from Finder on the sensitive-apps box joins the list as
// its bundle ID; one already there and a file that is not an app add
// nothing.
func TestSettingsActivityDropApp(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("bundle IDs and .app drops are macOS's; elsewhere the list is process names or window titles")
	}
	sh := newSettingsHarness(t, "activity", 2400)
	sh.frames(30)
	sh.a.activityUpdate(map[string]any{"enabled": true})
	sh.frames(5)
	sh.click(t, "Advanced")
	sh.frames(20)
	dir := t.TempDir()
	wechat := fakeApp(t, dir, "WeChat", "com.tencent.xinWeChat")
	keychain := fakeApp(t, dir, "Keychain Access", "com.apple.keychainaccess")
	notes := filepath.Join(dir, "notes.txt")
	_ = os.WriteFile(notes, []byte("x"), 0o644)

	r, ok := sh.tt.Find("One bundle ID per line. Captures are suppressed when any of these is frontmost.")
	if !ok {
		t.Fatalf("no sensitive-apps hint: %q", sh.tt.Texts())
	}
	// The box sits right under the hint.
	if !sh.tt.DropFiles(r.X+20, r.Y+r.H+30, wechat, keychain, notes) {
		t.Fatal("the box did not take the drop")
	}
	sh.frames(5)
	got := activityList(sh.a.activityCfg(), "sensitiveApps")
	if !slices.Contains(got, "com.tencent.xinWeChat") {
		t.Fatalf("dropped app not added: %q", got)
	}
	n := 0
	for _, id := range got {
		if id == "com.apple.keychainaccess" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("keychainaccess listed %d times: %q", n, got)
	}
	if _, ok := sh.tt.Find("Add app…"); !ok {
		t.Fatalf("no Add App button: %q", sh.tt.Texts())
	}
	if _, ok := sh.tt.Find("Redaction rules"); !ok {
		t.Fatalf("no redaction rules field: %q", sh.tt.Texts())
	}
	if dir := os.Getenv("ALMA_E2E_SHOTS"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "activity-sensitive-apps.png"))
		if err == nil {
			_ = png.Encode(f, sh.tt.Image())
			_ = f.Close()
		}
	}
}

func TestActivityAppBundleID(t *testing.T) {
	dir := t.TempDir()
	if got := activityAppBundleID(fakeApp(t, dir, "Foo", "com.example.foo")); got != "com.example.foo" {
		t.Fatalf("got %q", got)
	}
	if got := activityAppBundleID(dir); got != "" {
		t.Fatalf("a plain folder gave %q", got)
	}
}
