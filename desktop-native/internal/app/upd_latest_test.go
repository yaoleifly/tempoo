package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// updFakeFeed makes the feed offer up (nil: nothing newer than the
// running app), or fail with err, for the test.
func updFakeFeed(t *testing.T, up func() *pkgUpdate, err error) *atomic.Int32 {
	t.Helper()
	prev, prevMetered := updFeedCheck, updMetered
	t.Cleanup(func() { updFeedCheck, updMetered = prev, prevMetered })
	updMetered = func() bool { return false }
	var checks atomic.Int32
	updFeedCheck = func(context.Context) (*pkgUpdate, error) {
		checks.Add(1)
		if err != nil || up == nil {
			return nil, err
		}
		return up(), nil
	}
	return &checks
}

// updFakeDownload is an update whose download reports progress, then
// waits for release and ends with its error.
type updFakeDownload struct {
	release  chan error
	installs atomic.Int32
}

func newUpdFakeDownload() *updFakeDownload { return &updFakeDownload{release: make(chan error, 1)} }

func (d *updFakeDownload) update(version string) *pkgUpdate {
	return &pkgUpdate{Version: version, k2Install: func(ctx context.Context, progress func(done, total int64)) error {
		d.installs.Add(1)
		progress(40, 100)
		return <-d.release
	}}
}

// updTestApp is an App whose UI goroutine is the test's: drain runs what
// was posted until nothing comes for a moment.
func updTestApp(t *testing.T) (*App, func()) {
	t.Helper()
	prevUpd := aboutUpd
	t.Cleanup(func() { aboutUpd = prevUpd })
	a := New()
	queue := make(chan func(), 64)
	a.post = func(fn func()) { queue <- fn }
	drain := func() {
		for {
			select {
			case fn := <-queue:
				fn()
			case <-time.After(150 * time.Millisecond):
				return
			}
		}
	}
	return a, drain
}

// A staged update no longer stops the background checks (X: @0xjingwei):
// something newer downloads over it, and while it does the staged one
// stays what is shown and installed; it is replaced only once the newer
// one is staged, and stays when that download fails.
func TestUpdBackgroundCheckSupersedesStaged(t *testing.T) {
	a, drain := updTestApp(t)
	dl := newUpdFakeDownload()
	updFakeFeed(t, func() *pkgUpdate { return dl.update("1.2.0") }, nil)
	staged := &pkgUpdate{Version: "1.1.0"}
	aboutUpd = aboutUpdate{status: "update-downloaded", version: "1.1.0", pending: staged}

	answered := false
	a.cvUpdaterCheck(func(ok bool) { answered = ok })
	drain()
	u := &aboutUpd
	if !answered || u.next == nil || u.next.Version != "1.2.0" || dl.installs.Load() != 1 {
		t.Fatalf("no newer download: answered %v next %v installs %d", answered, u.next, dl.installs.Load())
	}
	if u.status != "update-downloaded" || u.version != "1.1.0" || u.pending != staged || u.transferred != 40 {
		t.Fatalf("while 1.2.0 downloads: %+v", *u)
	}
	if show, label := a.cvUpdateBadge(); !show || label != "Restart to update" {
		t.Fatalf("badge while 1.2.0 downloads: %v %q", show, label)
	}
	// Another check meanwhile starts nothing more.
	a.cvUpdaterCheck(func(bool) {})
	drain()
	if dl.installs.Load() != 1 {
		t.Fatalf("a second download started: %d", dl.installs.Load())
	}
	dl.release <- nil
	drain()
	if u.next != nil || u.status != "update-downloaded" || u.version != "1.2.0" || u.pending == nil || u.pending.Version != "1.2.0" {
		t.Fatalf("after 1.2.0 staged: %+v", *u)
	}

	// The feed offers what is staged: nothing downloads.
	updFakeFeed(t, func() *pkgUpdate { return dl.update("1.2.0") }, nil)
	a.cvUpdaterCheck(func(bool) {})
	drain()
	if dl.installs.Load() != 1 || u.next != nil {
		t.Fatalf("downloaded the staged version again: %d", dl.installs.Load())
	}

	// A newer download that fails leaves the staged one.
	updFakeFeed(t, func() *pkgUpdate { return dl.update("1.3.0") }, nil)
	a.cvUpdaterCheck(func(bool) {})
	drain()
	dl.release <- errors.New("nupdate: sha512 mismatch")
	drain()
	if u.next != nil || u.status != "update-downloaded" || u.version != "1.2.0" || u.downloadErr != "" {
		t.Fatalf("after a failed newer download: %+v", *u)
	}

	// A failed check changes nothing.
	updFakeFeed(t, nil, errors.New("offline"))
	a.cvUpdaterCheck(func(bool) {})
	drain()
	if u.status != "update-downloaded" || u.version != "1.2.0" {
		t.Fatalf("after a failed check: %+v", *u)
	}
}

// The background download over a staged update keeps to the auto-download
// setting and to metered networks, as a2AutoDownload does.
func TestUpdBackgroundSupersedeRespectsSettings(t *testing.T) {
	a, drain := updTestApp(t)
	dl := newUpdFakeDownload()
	updFakeFeed(t, func() *pkgUpdate { return dl.update("1.2.0") }, nil)
	aboutUpd = aboutUpdate{status: "update-downloaded", version: "1.1.0", pending: &pkgUpdate{Version: "1.1.0"}}

	a.settingsTree = map[string]any{"general": map[string]any{"autoDownloadUpdates": false}}
	a.cvUpdaterCheck(func(bool) {})
	drain()
	if dl.installs.Load() != 0 || aboutUpd.next != nil {
		t.Fatal("downloaded with auto-download off")
	}

	a.settingsTree = map[string]any{"general": map[string]any{}}
	updMetered = func() bool { return true }
	a.cvUpdaterCheck(func(bool) {})
	drain()
	if dl.installs.Load() != 0 || aboutUpd.next != nil {
		t.Fatal("downloaded on a metered network")
	}
	if aboutUpd.status != "update-downloaded" || aboutUpd.version != "1.1.0" {
		t.Fatalf("state: %+v", aboutUpd)
	}
}

// The automatic restart looks at the feed first: something newer downloads,
// its progress in the dialog, and the restart goes into it; a download
// that fails restarts into the staged update.
func TestUpdRestartDownloadsNewerFirst(t *testing.T) {
	for _, fail := range []bool{false, true} {
		a, drain := updTestApp(t)
		dl := newUpdFakeDownload()
		updFakeFeed(t, func() *pkgUpdate { return dl.update("1.2.0") }, nil)
		aboutUpd = aboutUpdate{status: "update-downloaded", version: "1.1.0", pending: &pkgUpdate{Version: "1.1.0"}}
		u := &aboutUpd
		relaunched, into := 0, ""
		a.updRestartLatest(func() { relaunched++; into = u.version })
		drain()
		if relaunched != 0 || !u.restarting || u.next == nil || !updRestartWaiting(u) {
			t.Fatalf("restarted before the newer download: %d %+v", relaunched, *u)
		}
		var err error
		want := "1.2.0"
		if fail {
			err, want = errors.New("stalled"), "1.1.0"
		}
		dl.release <- err
		drain()
		if relaunched != 1 || into != want {
			t.Fatalf("fail=%v: relaunched %d into %q, want once into %s", fail, relaunched, into, want)
		}
	}
}

// Restarting with nothing newer, or with a feed that doesn't answer in
// time, restarts into the staged update without waiting long.
func TestUpdRestartWithoutNewer(t *testing.T) {
	a, drain := updTestApp(t)
	updFakeFeed(t, func() *pkgUpdate { return &pkgUpdate{Version: "1.1.0"} }, nil)
	aboutUpd = aboutUpdate{status: "update-downloaded", version: "1.1.0"}
	relaunched := 0
	a.updRestartLatest(func() { relaunched++ })
	drain()
	if relaunched != 1 || aboutUpd.next != nil {
		t.Fatalf("relaunched %d, next %v", relaunched, aboutUpd.next)
	}

	prevWait := updRestartCheck
	updRestartCheck = 300 * time.Millisecond
	defer func() { updRestartCheck = prevWait }()
	updFeedCheck = func(ctx context.Context) (*pkgUpdate, error) {
		<-ctx.Done() // a feed that never answers
		return nil, ctx.Err()
	}
	aboutUpd = aboutUpdate{status: "update-downloaded", version: "1.1.0"}
	relaunched = 0
	start := time.Now()
	a.updRestartLatest(func() { relaunched++ })
	for relaunched == 0 && time.Since(start) < 3*time.Second {
		drain()
	}
	if relaunched != 1 {
		t.Fatal("a slow feed held the restart")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("restart waited %v for the feed", d)
	}
}

// Later while the restart waits for a newer download calls the restart
// off; the download goes on and is staged.
func TestUpdRestartLaterCallsOff(t *testing.T) {
	a, drain := updTestApp(t)
	dl := newUpdFakeDownload()
	updFakeFeed(t, func() *pkgUpdate { return dl.update("1.2.0") }, nil)
	aboutUpd = aboutUpdate{status: "update-downloaded", version: "1.1.0"}
	relaunched := 0
	a.updRestartLatest(func() { relaunched++ })
	drain()
	updCallOffRestart()
	if aboutUpd.restarting {
		t.Fatal("still restarting after Later")
	}
	dl.release <- nil
	drain()
	if relaunched != 0 || aboutUpd.version != "1.2.0" || aboutUpd.status != "update-downloaded" {
		t.Fatalf("relaunched %d, %+v", relaunched, aboutUpd)
	}
}

// An automatic restart while a background download of something newer is under way
// waits for it rather than starting another.
func TestUpdRestartJoinsBackgroundDownload(t *testing.T) {
	a, drain := updTestApp(t)
	dl := newUpdFakeDownload()
	checks := updFakeFeed(t, func() *pkgUpdate { return dl.update("1.2.0") }, nil)
	aboutUpd = aboutUpdate{status: "update-downloaded", version: "1.1.0"}
	a.cvUpdaterCheck(func(bool) {})
	drain()
	if aboutUpd.next == nil {
		t.Fatal("no background download")
	}
	relaunched, into := 0, ""
	a.updRestartLatest(func() { relaunched++; into = aboutUpd.version })
	drain()
	if relaunched != 0 || checks.Load() != 1 || dl.installs.Load() != 1 {
		t.Fatalf("relaunched %d, checks %d, installs %d", relaunched, checks.Load(), dl.installs.Load())
	}
	dl.release <- nil
	drain()
	if relaunched != 1 || into != "1.2.0" {
		t.Fatalf("relaunched %d into %q", relaunched, into)
	}
}

// The automatic restart downloads only as the background check would:
// with auto-download off it restarts into the staged update, and it
// doesn't try again a newer version whose download just failed.
func TestUpdAutoRestartRespectsSettings(t *testing.T) {
	a, drain := updTestApp(t)
	dl := newUpdFakeDownload()
	updFakeFeed(t, func() *pkgUpdate { return dl.update("1.2.0") }, nil)
	a.settingsTree = map[string]any{"general": map[string]any{"autoDownloadUpdates": false}}
	aboutUpd = aboutUpdate{status: "update-downloaded", version: "1.1.0"}
	relaunched := 0
	a.updRestartLatest(func() { relaunched++ })
	drain()
	if relaunched != 1 || dl.installs.Load() != 0 {
		t.Fatalf("auto-download off: relaunched %d, installs %d", relaunched, dl.installs.Load())
	}

	a.settingsTree = map[string]any{"general": map[string]any{}}
	aboutUpd = aboutUpdate{status: "update-downloaded", version: "1.1.0", nextFailed: "1.2.0"}
	relaunched = 0
	a.updRestartLatest(func() { relaunched++ })
	drain()
	if relaunched != 1 || dl.installs.Load() != 0 {
		t.Fatalf("after a failed 1.2.0: relaunched %d, installs %d", relaunched, dl.installs.Load())
	}

}

// Restart Now pressed by the user restarts at once into the staged update
// (Discord: 光明): it doesn't ask the feed, and a newer version, out or
// already downloading, doesn't hold it.
func TestUpdRestartNowGoesAtOnce(t *testing.T) {
	a, drain := updTestApp(t)
	dl := newUpdFakeDownload()
	checks := updFakeFeed(t, func() *pkgUpdate { return dl.update("1.2.0") }, nil)
	aboutUpd = aboutUpdate{status: "update-downloaded", version: "1.1.0"}
	relaunched := 0
	a.updRestartNow(func() { relaunched++ })
	if relaunched != 1 || !aboutUpd.restarting || updRestartWaiting(&aboutUpd) {
		t.Fatalf("relaunched %d, %+v", relaunched, aboutUpd)
	}
	drain()
	if checks.Load() != 0 || dl.installs.Load() != 0 || relaunched != 1 {
		t.Fatalf("checks %d, installs %d, relaunched %d", checks.Load(), dl.installs.Load(), relaunched)
	}

	aboutUpd = aboutUpdate{status: "update-downloaded", version: "1.1.0"}
	a.cvUpdaterCheck(func(bool) {})
	drain()
	if aboutUpd.next == nil {
		t.Fatal("no background download")
	}
	relaunched = 0
	a.updRestartNow(func() { relaunched++ })
	if relaunched != 1 || aboutUpd.version != "1.1.0" {
		t.Fatalf("while 1.2.0 downloads: relaunched %d into %s", relaunched, aboutUpd.version)
	}
	dl.release <- nil
	drain()
	if relaunched != 1 {
		t.Fatalf("restarted again once 1.2.0 was down: %d", relaunched)
	}
}

// The Software Update dialog: a newer version downloading in the
// background leaves the staged one ready to install; once Restart waits
// for it, the dialog shows its download.
func TestUpdDialogWhileNewerDownloads(t *testing.T) {
	a, _ := updTestApp(t)
	a.cvApp().updOpen = true
	view := func(c *ui.Context) { a.cvAppOverlays(c, a.palette(c)) }
	aboutUpd = aboutUpdate{status: "update-downloaded", version: "1.1.0", pending: &pkgUpdate{Version: "1.1.0"},
		next: &pkgUpdate{Version: "1.2.0"}, transferred: 40, total: 100}
	tt := ui.NewTester(view, 1000, 700)
	for range 3 {
		tt.Frame()
	}
	if !tt.HasText("1.1.0") || tt.HasText("1.2.0") || !tt.HasText("Ready to install") || tt.HasText("Downloading") || !tt.HasText("Restart now") {
		t.Fatalf("background download: %v", tt.Texts())
	}
	aboutUpd.restarting = true
	for range 3 {
		tt.Frame()
	}
	if !tt.HasText("1.2.0") || tt.HasText("Ready to install") || !tt.HasText("Downloading") || !tt.HasText("Restarting") {
		t.Fatalf("restart waiting for 1.2.0: %v", tt.Texts())
	}
}
