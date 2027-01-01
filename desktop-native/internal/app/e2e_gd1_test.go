//go:build e2e

package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// gd1E2EHost is a remembered host behind herdr's fake relay whose Alma
// answers /api/health with status (503 until it is set to 200).
type gd1E2EHost struct {
	id     string
	link   string
	status atomic.Int32
	health atomic.Int32 // /api/health requests seen
}

func gd1E2ENewHost(t *testing.T, s *hoStore, code, label string, status int) *gd1E2EHost {
	t.Helper()
	h := &gd1E2EHost{}
	h.status.Store(int32(status))
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			h.health.Add(1)
			w.WriteHeader(int(h.status.Load()))
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(up.Close)
	relay, stop := herdr.RemoteFakeHost(code, up.URL)
	t.Cleanup(stop)
	h.link = hoE2ELink(relay, code)
	saved, err := s.remember(h.link, label)
	if err != nil {
		t.Fatal(err)
	}
	h.id = saved.ID
	return h
}

// gd1E2ERig swaps the launch path's edges for recorders: the window
// openers, the direct settings row, the dialogs, the clipboard, relaunch
// and quit.
type gd1E2ERig struct {
	mu sync.Mutex
	gd1E2ELog
	answers   []func(mygo.MessageOptions) int
	clipboard string
	direct    string // the direct settings row
}

// gd1E2ELog is what the rig recorded.
type gd1E2ELog struct {
	opened   []string // "id|label"
	shown    int
	patches  []map[string]any
	dialogs  []mygo.MessageOptions
	relaunch [][]string
	quits    int
}

func (r *gd1E2ERig) install(t *testing.T, a *App) {
	a.gd1.openFn = func(id string) bool {
		label := gd1LabelOf(gd1HostRefs(), id)
		r.mu.Lock()
		r.opened = append(r.opened, id+"|"+label)
		r.mu.Unlock()
		return true
	}
	a.gd1.showFn = func() {
		r.mu.Lock()
		r.shown++
		r.mu.Unlock()
	}
	a.gd1.relaunchFn = func(args []string) {
		r.mu.Lock()
		r.relaunch = append(r.relaunch, args)
		r.mu.Unlock()
	}
	a.gd1.quitFn = func() {
		r.mu.Lock()
		r.quits++
		r.mu.Unlock()
	}
	prevRead, prevPatch, prevDialog, prevClip, prevLocale := gd1ReadDirect, gd1PatchDirect, gd1DialogFn, gd1ClipboardFn, gd1Locale
	gd1Locale = func() string { return "en-US" }
	gd1ReadDirect = func() string {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.direct
	}
	gd1PatchDirect = func(p map[string]any) bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.patches = append(r.patches, p)
		return true
	}
	gd1DialogFn = func(o mygo.MessageOptions) (mygo.MessageResult, error) {
		r.mu.Lock()
		r.dialogs = append(r.dialogs, o)
		var ans func(mygo.MessageOptions) int
		if len(r.answers) > 0 {
			ans, r.answers = r.answers[0], r.answers[1:]
		}
		r.mu.Unlock()
		if ans == nil {
			return mygo.MessageResult{Button: -1}, nil
		}
		return mygo.MessageResult{Button: ans(o)}, nil
	}
	gd1ClipboardFn = func() string {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.clipboard
	}
	t.Cleanup(func() {
		gd1ReadDirect, gd1PatchDirect, gd1DialogFn, gd1ClipboardFn, gd1Locale = prevRead, prevPatch, prevDialog, prevClip, prevLocale
	})
}

func (r *gd1E2ERig) answer(fns ...func(mygo.MessageOptions) int) {
	r.mu.Lock()
	r.answers = append(r.answers, fns...)
	r.mu.Unlock()
}

// gd1Button answers a dialog with the button labelled label.
func gd1Button(label string) func(mygo.MessageOptions) int {
	return func(o mygo.MessageOptions) int {
		for i, b := range o.Buttons {
			if b == label {
				return i
			}
		}
		return -1
	}
}

func (r *gd1E2ERig) snap() gd1E2ELog {
	r.mu.Lock()
	defer r.mu.Unlock()
	return gd1E2ELog{opened: append([]string(nil), r.opened...), shown: r.shown, patches: append([]map[string]any(nil), r.patches...),
		dialogs: append([]mygo.MessageOptions(nil), r.dialogs...), relaunch: append([][]string(nil), r.relaunch...), quits: r.quits}
}

func gd1E2EStore(t *testing.T) (*hoStore, *time.Time) {
	clock := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	s := &hoStore{path: filepath.Join(t.TempDir(), hoHostsFile), sealer: hoE2ESealer{}, now: func() time.Time { return clock }}
	prev := hoStoreFn
	hoStoreFn = func() *hoStore { return s }
	t.Cleanup(func() { hoStoreFn = prev })
	return s, &clock
}

// gd1E2EPutLaunch seeds remoteLaunch as the app finds it on launch. The
// server owns lastHostId and lastWindow (keepServerOwnedRemoteLaunch: a
// settings PUT keeps the stored ones), so those go through POST
// /api/remote-launch, the route the app saves them with.
func gd1E2EPutLaunch(t *testing.T, base string, rl map[string]any) {
	t.Helper()
	c := api.NewClient(base)
	user, owned := map[string]any{}, map[string]any{}
	for k, v := range rl {
		if k == "lastHostId" || k == "lastWindow" {
			owned[k] = v
		} else {
			user[k] = v
		}
	}
	if err := c.UpdateSettings(context.Background(), map[string]any{"remoteLaunch": user}); err != nil {
		t.Fatal(err)
	}
	if len(owned) > 0 {
		if err := c.Gd1PatchRemoteLaunch(context.Background(), owned); err != nil {
			t.Fatal(err)
		}
	}
}

func gd1E2EServerLaunch(base string) gd1RemoteLaunch {
	m, err := api.NewClient(base).Settings(context.Background())
	if err != nil {
		return gd1RemoteLaunch{}
	}
	var v any
	_ = json.Unmarshal(m["remoteLaunch"], &v)
	return gd1NormalizeRemoteLaunch(v)
}

// TestE2EGd1LaunchSettings: Settings → Remote Access, "On launch, open"
// and "Use this computer only as a client" — disabled with no remembered
// host, saved at once through PUT /api/settings, the select disabled
// client-only, and the restart row whose button relaunches.
func TestE2EGd1LaunchSettings(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	s, _ := gd1E2EStore(t)
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	rig := &gd1E2ERig{}
	rig.install(t, a)
	tt := ui.NewTester(a.SettingsView, 980, 740)
	tt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	p.until(t, "settings", 20*time.Second, tt, func() bool { return a.settingsTree != nil })
	settle := func(d time.Duration) {
		end := time.Now().Add(d)
		for virt := time.Duration(0); time.Now().Before(end) || virt < d; virt += 8 * time.Millisecond {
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
	a.sw.tab = "mobileRelay"
	a.settingsTab = "mobileRelay"
	settle(1500 * time.Millisecond)
	if err := tt.Click("Continue projects on another computer"); err != nil { // folded until a computer is remembered
		t.Fatal(err)
	}
	settle(400 * time.Millisecond)
	if _, ok := tt.Find("On launch, open"); !ok {
		t.Fatal("no On launch, open")
	}
	if _, ok := tt.Find("Add a computer first."); !ok {
		t.Fatal("no needs-host hint with no host")
	}
	switchRect := func() ui.Rect {
		for _, r := range tt.FindAll("Use this computer only as a client") {
			if r.W < 40 && r.H < 25 { // the 35.75×19.5 switch, not its text
				return r
			}
		}
		t.Fatal("no switch")
		return ui.Rect{}
	}
	// Disabled without a host: a click does nothing.
	sw := switchRect()
	tt.ClickAt(sw.X+sw.W/2, sw.Y+sw.H/2)
	settle(500 * time.Millisecond)
	if a.gd1Stored().ClientOnly || gd1E2EServerLaunch(base).ClientOnly {
		t.Fatal("disabled switch saved")
	}
	for _, dark := range []bool{false, true} {
		tt.SetDark(dark)
		settle(300 * time.Millisecond)
		shot(t, tt, map[bool]string{false: "light", true: "dark"}[dark]+"-gd1-needs-host")
	}
	tt.SetDark(false)

	// A remembered host: the switch works.
	gd1E2ENewHost(t, s, hoE2ECode, "Office Mac", 200)
	a.hoRefresh(pageState[hoState](&a.sw, "handoff"))
	settle(800 * time.Millisecond)
	if _, ok := tt.Find("Alma runs no agents here and goes straight to the other computer."); !ok {
		t.Fatal("no client-only hint")
	}

	// On launch, open → Ask every time: saved at once.
	if err := tt.Click("The computer I was last in"); err != nil {
		t.Fatal(err)
	}
	settle(400 * time.Millisecond)
	shot(t, tt, "light-gd1-select-open")
	if err := tt.Click("Ask every time"); err != nil {
		t.Fatal(err)
	}
	p.until(t, "openOnLaunch saved", 5*time.Second, tt, func() bool { return a.gd1Stored().OpenOnLaunch == gd1OpenAsk })
	if got := gd1E2EServerLaunch(base); got.OpenOnLaunch != gd1OpenAsk || got.ClientOnly {
		t.Fatalf("server after select: %+v", got)
	}

	// Client-only on: saved, the select disabled, the restart row.
	sw = switchRect()
	tt.ClickAt(sw.X+sw.W/2, sw.Y+sw.H/2)
	p.until(t, "clientOnly saved", 5*time.Second, tt, func() bool { return a.gd1Stored().ClientOnly })
	if got := gd1E2EServerLaunch(base); got.OpenOnLaunch != gd1OpenAsk || !got.ClientOnly {
		t.Fatalf("server after switch: %+v", got)
	}
	settle(400 * time.Millisecond)
	if _, ok := tt.Find("Restart Alma to apply"); !ok {
		t.Fatal("no restart row")
	}
	_ = tt.Click("Ask every time") // disabled: does not open
	settle(300 * time.Millisecond)
	if a.sw.selState("gd1-open-on-launch").open {
		t.Fatal("disabled select opened")
	}
	for _, dark := range []bool{false, true} {
		tt.SetDark(dark)
		tt.Move(1, 1)
		settle(300 * time.Millisecond)
		shot(t, tt, map[bool]string{false: "light", true: "dark"}[dark]+"-gd1-client-only")
	}
	tt.SetDark(false)
	if err := tt.Click("Restart now"); err != nil {
		t.Fatal(err)
	}
	settle(200 * time.Millisecond)
	if r := rig.snap(); len(r.relaunch) != 1 || !reflect.DeepEqual(r.relaunch[0], os.Args[1:]) {
		t.Fatalf("relaunch: %+v", r.relaunch)
	}
	// Back off: the restart row goes (the mode this process started in).
	sw = switchRect()
	tt.ClickAt(sw.X+sw.W/2, sw.Y+sw.H/2)
	p.until(t, "clientOnly off", 5*time.Second, tt, func() bool { return !a.gd1Stored().ClientOnly })
	settle(300 * time.Millisecond)
	if _, ok := tt.Find("Restart Alma to apply"); ok {
		t.Fatal("restart row stayed")
	}
}

// TestE2EGd1LaunchTarget: the launch with a reachable and an unreachable
// remembered host — the host window only after its probe, the fallback to
// this computer's window with the notice and its retry, "ask", and the
// window the user was in saved for the next launch (through the backend,
// else the settings row).
func TestE2EGd1LaunchTarget(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	s, clock := gd1E2EStore(t)
	pc := gd1E2ENewHost(t, s, strings.Repeat("P", 43), "Home PC", 503)
	*clock = clock.Add(time.Hour)
	mac := gd1E2ENewHost(t, s, hoE2ECode, "Office Mac", 200) // most recent
	// A host whose relay is gone.
	if err := gd1ProbeFn(context.Background(), hoE2ELink("http://127.0.0.1:24998", strings.Repeat("G", 43))); err == nil {
		t.Fatal("probe of a dead relay passed")
	}

	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	rig := &gd1E2ERig{}
	rig.install(t, a)
	tt := ui.NewTester(a.View, 1200, 800)
	tt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	p.until(t, "connect", 20*time.Second, tt, func() bool { return a.connected })
	if a.Gd1Boot(false) {
		t.Fatal("not client-only, but Gd1Boot stopped the backend")
	}
	launch := func(rl map[string]any) {
		gd1E2EPutLaunch(t, base, rl)
		a.gd1.mu.Lock()
		a.gd1.lastNoted = ""
		a.gd1.mu.Unlock()
		a.Gd1Launch()
	}
	idle := func() bool {
		a.gd1.mu.Lock()
		defer a.gd1.mu.Unlock()
		return !a.gd1.launching
	}

	// 1. The host the user was last in, reachable: its window, and no local.
	launch(map[string]any{"openOnLaunch": "lastRemote", "lastWindow": "remote", "lastHostId": mac.id})
	p.until(t, "mac opened", 15*time.Second, tt, func() bool { return idle() && len(rig.snap().opened) == 1 })
	r := rig.snap()
	if r.opened[0] != mac.id+"|Office Mac" || r.shown != 0 || mac.health.Load() == 0 {
		t.Fatalf("lastRemote: %+v health=%d", r, mac.health.Load())
	}
	// Opening the host notes it; saved for the next launch through the
	// backend (POST /api/remote-launch), not the settings row. The seed
	// already holds it, so clear it and note again.
	p.until(t, "opened noted", 5*time.Second, tt, func() bool {
		a.gd1.mu.Lock()
		defer a.gd1.mu.Unlock()
		return a.gd1.lastNoted == "remote:"+mac.id
	})
	// Saves go out in order: once one queued after it lands, so has the
	// opening's, and it can't overwrite the seeds below.
	a.gd1Save(map[string]any{"lastWindow": "local"})
	p.until(t, "saves flushed", 5*time.Second, tt, func() bool { return gd1E2EServerLaunch(base).LastWindow == "local" })
	if err := api.NewClient(base).Gd1PatchRemoteLaunch(context.Background(), map[string]any{"lastHostId": ""}); err != nil {
		t.Fatal(err)
	}
	a.gd1.mu.Lock()
	a.gd1.lastNoted = ""
	a.gd1.mu.Unlock()
	a.gd1NoteFocused("remote", mac.id)
	p.until(t, "noted", 5*time.Second, tt, func() bool {
		rl := gd1E2EServerLaunch(base)
		return rl.LastWindow == "remote" && rl.LastHostID == mac.id
	})
	if ps := rig.snap().patches; len(ps) != 0 {
		t.Fatalf("noted in the settings row: %+v", ps)
	}

	// 2. Unreachable: this computer's window and the notice.
	launch(map[string]any{"openOnLaunch": "lastRemote", "lastWindow": "remote", "lastHostId": pc.id})
	p.until(t, "fallback", 15*time.Second, tt, func() bool { return idle() && rig.snap().shown == 1 })
	notice := func() *toastItem {
		for _, it := range a.toasts {
			if it.c2Key == "remote-launch-"+pc.id && it.removed.IsZero() {
				return it
			}
		}
		return nil
	}
	p.until(t, "notice", 5*time.Second, tt, func() bool { return notice() != nil })
	it := notice()
	if it.kind != szToastWarning || it.title != "Couldn’t reach Home PC, opened this computer’s Alma instead" ||
		it.desc != "The host answered 503" || it.action != "Retry" || it.left > 30*time.Second || it.left < 29*time.Second {
		t.Fatalf("notice: %+v", it)
	}
	if len(rig.snap().opened) != 1 {
		t.Fatal("unreachable host opened")
	}
	for i := 0; i < 40; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	shot(t, tt, "light-gd1-notice")
	// Retry, still down: "Still can’t reach".
	if err := tt.Click("Retry"); err != nil {
		t.Fatal(err)
	}
	p.until(t, "retry failed", 15*time.Second, tt, func() bool {
		it := notice()
		return it != nil && strings.HasPrefix(it.title, "Still can’t reach Home PC")
	})
	for i := 0; i < 40; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	shot(t, tt, "light-gd1-retry-failed")
	// The host comes back: Retry opens it.
	pc.status.Store(200)
	*clock = clock.Add(time.Minute) // Home PC becomes the most recent
	if err := tt.Click("Retry"); err != nil {
		t.Fatal(err)
	}
	p.until(t, "retry opened", 15*time.Second, tt, func() bool { return len(rig.snap().opened) == 2 })
	if r := rig.snap(); r.opened[1] != pc.id+"|Home PC" {
		t.Fatalf("retry: %+v", r.opened)
	}
	pc.status.Store(503)

	// 3. Ask: the hosts (most recent first), This computer, Cancel.
	rig.answer(gd1Button("This computer"))
	launch(map[string]any{"openOnLaunch": "ask"})
	p.until(t, "ask local", 10*time.Second, tt, func() bool { return idle() && rig.snap().shown == 2 })
	d := rig.snap().dialogs[0]
	if d.Type != mygo.MessageQuestion || d.Title != "Open Alma" || d.Message != "Which computer’s Alma do you want to open?" ||
		!reflect.DeepEqual(d.Buttons, []string{"Home PC", "Office Mac", "This computer", "Cancel"}) || d.CancelButton != 3 || d.DefaultButton != 0 {
		t.Fatalf("ask dialog: %+v", d)
	}
	rig.answer(gd1Button("Office Mac"))
	launch(map[string]any{"openOnLaunch": "ask"})
	p.until(t, "ask mac", 15*time.Second, tt, func() bool { return idle() && len(rig.snap().opened) == 3 })
	if r := rig.snap(); r.opened[2] != mac.id+"|Office Mac" {
		t.Fatalf("ask pick: %+v", r.opened)
	}
	// Cancel: this computer's window.
	rig.answer(gd1Button("Cancel"))
	launch(map[string]any{"openOnLaunch": "ask"})
	p.until(t, "ask cancel", 10*time.Second, tt, func() bool { return idle() && rig.snap().shown == 3 })

	// 4. "local": no probe.
	before := mac.health.Load()
	launch(map[string]any{"openOnLaunch": "local", "lastWindow": "remote", "lastHostId": mac.id})
	p.until(t, "local", 10*time.Second, tt, func() bool { return idle() && rig.snap().shown == 4 })
	if mac.health.Load() != before {
		t.Fatal("local launch probed a host")
	}

	// 5. The window the user is in: focusing this computer's window is saved.
	a.gd1NoteFocused("local", "")
	p.until(t, "local noted", 5*time.Second, tt, func() bool { return gd1E2EServerLaunch(base).LastWindow == "local" })
	// The same window again: not saved again (a remote mark put in its
	// place stays).
	if err := api.NewClient(base).Gd1PatchRemoteLaunch(context.Background(), map[string]any{"lastWindow": "remote"}); err != nil {
		t.Fatal(err)
	}
	a.gd1NoteFocused("local", "")
	time.Sleep(300 * time.Millisecond)
	if rl := gd1E2EServerLaunch(base); rl.LastWindow != "remote" {
		t.Fatal("repeat focus saved again")
	}
	if ps := rig.snap().patches; len(ps) != 0 {
		t.Fatalf("saved in the settings row: %+v", ps)
	}
}

// TestE2EGd1ClientOnly: client-only (the setting or --client-only) starts
// no backend; an unreachable host offers retry / another host / the
// clipboard's link / running locally / quit, and never a dead end.
func TestE2EGd1ClientOnly(t *testing.T) {
	s, clock := gd1E2EStore(t)
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	rig := &gd1E2ERig{}
	rig.install(t, a)
	var system int
	var cli atomic.Int32
	prevSys, prevArgv, prevCLI := gd1ClientOnlySystem, gd1Argv, gd1InstallCLI
	gd1ClientOnlySystem = func(*App) { system++ }
	gd1InstallCLI = func() { cli.Add(1) }
	t.Cleanup(func() { gd1ClientOnlySystem, gd1Argv, gd1InstallCLI = prevSys, prevArgv, prevCLI })
	idle := func() bool {
		a.gd1.mu.Lock()
		defer a.gd1.mu.Unlock()
		return !a.gd1.launching
	}

	// The decision, before any window.
	gd1Argv = func() []string { return []string{"alma"} }
	if a.Gd1ClientOnly(`{"remoteLaunch":{"clientOnly":false}}`) {
		t.Fatal("client-only without the setting or flag")
	}
	if !a.Gd1OpensLocal() {
		t.Fatal("no host: should open local")
	}
	if !a.Gd1ClientOnly(`{"remoteLaunch":{"clientOnly":true}}`) {
		t.Fatal("setting ignored")
	}
	gd1Argv = func() []string { return []string{"alma", "--client-only", "--x"} }
	if !a.Gd1ClientOnly("") || a.Gd1OpensLocal() {
		t.Fatal("--client-only ignored")
	}

	// No host yet: the dialog that can always leave. Quit. The CLI wrapper
	// is installed (before the client-only check, as origin), the updater
	// waits for the launch target.
	rig.answer(func(o mygo.MessageOptions) int {
		a.gd1.mu.Lock()
		pending := a.gd1.afterLaunch != nil
		a.gd1.mu.Unlock()
		if !pending {
			t.Error("the updater started before the launch target")
		}
		return gd1Button("Quit")(o)
	})
	if !a.Gd1Boot(false) { // main.go returns here: no sidecar, tray or ports
		t.Fatal("client-only Gd1Boot let the backend start")
	}
	p.until(t, "no host dialog", 10*time.Second, nil, func() bool { return idle() && rig.snap().quits == 1 })
	p.until(t, "updater started", 5*time.Second, nil, func() bool {
		a.gd1.mu.Lock()
		defer a.gd1.mu.Unlock()
		return a.gd1.afterLaunch == nil
	})
	if cli.Load() != 1 {
		t.Fatalf("CLI wrapper installs: %d", cli.Load())
	}
	r := rig.snap()
	if system != 1 || a.client != nil || r.shown != 0 {
		t.Fatalf("boot: system=%d client=%v shown=%d", system, a.client != nil, r.shown)
	}
	d := r.dialogs[0]
	if d.Type != mygo.MessageInfo || d.Title != "Alma" || d.Message != "No remembered host yet" || !strings.HasPrefix(d.Detail, "This computer is set to run only as a client.") ||
		!reflect.DeepEqual(d.Buttons, []string{"Run Alma locally", "Quit"}) || d.CancelButton != 1 {
		t.Fatalf("no-host dialog: %+v", d)
	}

	// Hosts: the last one is down. Another host… → Office Mac.
	pc := gd1E2ENewHost(t, s, strings.Repeat("P", 43), "Home PC", 503)
	*clock = clock.Add(time.Hour)
	mac := gd1E2ENewHost(t, s, hoE2ECode, "Office Mac", 200)
	rig.mu.Lock()
	rig.direct = `{"general":{"autoDownloadUpdates":true},"remoteLaunch":{"clientOnly":true,"lastHostId":"` + pc.id + `","lastWindow":"remote"}}`
	rig.mu.Unlock()
	if !gd1AutoDownload() { // the updater's autoDownloadUpdates, from the settings row
		t.Fatal("autoDownloadUpdates not read from the settings row")
	}
	rig.answer(gd1Button("Another host…"), gd1Button("Office Mac"))
	a.Gd1Launch()
	p.until(t, "other host", 15*time.Second, nil, func() bool { return idle() && len(rig.snap().opened) == 1 })
	r = rig.snap()
	d = r.dialogs[1]
	if d.Type != mygo.MessageWarning || d.Message != "Can’t reach Home PC" ||
		d.Detail != "The host answered 503\n\nThis computer runs only as a client; its own Alma is not running." ||
		!reflect.DeepEqual(d.Buttons, []string{"Retry", "Another host…", "Run Alma locally", "Quit"}) || d.CancelButton != 3 {
		t.Fatalf("unreachable dialog: %+v", d)
	}
	if pick := r.dialogs[2]; pick.Message != "Connect to which host?" || !reflect.DeepEqual(pick.Buttons, []string{"Office Mac", "Home PC", "Cancel"}) {
		t.Fatalf("pick dialog: %+v", pick)
	}
	if r.opened[0] != mac.id+"|Office Mac" {
		t.Fatalf("opened: %+v", r.opened)
	}
	// Saved straight to the settings row (no backend); local focus is not.
	p.until(t, "noted", 5*time.Second, nil, func() bool { return len(rig.snap().patches) == 1 })
	if got := rig.snap().patches[0]; !reflect.DeepEqual(got, map[string]any{"lastWindow": "remote", "lastHostId": mac.id}) {
		t.Fatalf("noted: %+v", got)
	}
	a.gd1NoteFocused("local", "")
	time.Sleep(200 * time.Millisecond)
	if len(rig.snap().patches) != 1 {
		t.Fatal("client-only saved the local window")
	}

	// Retry: the host came back.
	rig.answer(func(o mygo.MessageOptions) int {
		pc.status.Store(200)
		return gd1Button("Retry")(o)
	})
	a.Gd1Launch()
	p.until(t, "retry", 15*time.Second, nil, func() bool { return idle() && len(rig.snap().opened) == 2 })
	if r := rig.snap(); r.opened[1] != pc.id+"|Home PC" {
		t.Fatalf("retry: %+v", r.opened)
	}
	pc.status.Store(503)

	// The pairing link on the clipboard: remembered and opened.
	newCode := strings.Repeat("N", 43)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	t.Cleanup(up.Close)
	relay, stop := herdr.RemoteFakeHost(newCode, up.URL)
	t.Cleanup(stop)
	rig.mu.Lock()
	rig.clipboard = "  " + hoE2ELink(relay, newCode) + "\n"
	rig.mu.Unlock()
	rig.answer(gd1Button("Use the pairing link on the clipboard"))
	a.Gd1Launch()
	p.until(t, "clipboard", 15*time.Second, nil, func() bool { return idle() && len(rig.snap().opened) == 3 })
	if hs, o := s.list(), rig.snap().opened[2]; len(hs) != 3 || strings.HasPrefix(o, mac.id+"|") || strings.HasPrefix(o, pc.id+"|") {
		t.Fatalf("clipboard host: %+v %+v", hs, rig.snap().opened)
	}
	rig.mu.Lock()
	rig.clipboard = ""
	rig.mu.Unlock()

	// Run Alma locally: the setting goes off for good and Alma restarts
	// without --client-only.
	rig.answer(gd1Button("Run Alma locally"))
	a.Gd1Launch()
	p.until(t, "run locally", 15*time.Second, nil, func() bool { return idle() && len(rig.snap().relaunch) == 1 })
	r = rig.snap()
	if !reflect.DeepEqual(r.patches[len(r.patches)-1], map[string]any{"clientOnly": false, "lastWindow": "local"}) || !reflect.DeepEqual(r.relaunch[0], []string{"--x"}) {
		t.Fatalf("run locally: %+v %+v", r.patches, r.relaunch)
	}
	// The restarted Alma opens this computer's window, not the host
	// client-only was last in (the row still says lastWindow "remote").
	rig.mu.Lock()
	row := rig.direct
	for _, p := range r.patches {
		row = gd1PatchRemoteLaunchJSON(row, p)
	}
	rig.mu.Unlock()
	if got := gd1DecideLaunchTarget(gd1RemoteLaunchFromJSON(row), gd1HostRefs(), false); got.Kind != "local" {
		t.Fatalf("after run locally the launch opens %+v (row %s)", got, row)
	}
	// Dismissed (Escape): quit, as the cancel button.
	q := r.quits
	a.Gd1Launch()
	p.until(t, "dismiss", 15*time.Second, nil, func() bool { return idle() && rig.snap().quits == q+1 })
}
