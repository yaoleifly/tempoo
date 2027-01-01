package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// jym: the Mac driving Alma on Windows could update it only at Windows.
// The remote Settings' About reads that computer's updater and drives
// its check, download and restart.
func TestRcAboutDrivesTheHostsUpdater(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/update/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "0.4.2800", "autoUpdateSupported": true,
				"autoUpdateStatus": map[string]any{"status": "downloading", "version": "0.4.2892", "transferred": 50, "total": 200, "bytesPerSecond": 10}})
		case "/api/update/check":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "update-available", "version": "0.4.2892"})
		case "/api/update/install":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "installing"})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	cl := api.NewClient(srv.URL)
	ctx := context.Background()

	u, err := cl.HostUpdate(ctx)
	if err != nil || u.Version != "0.4.2800" || !u.Supported || u.Status.Status != "downloading" ||
		u.Status.Total != 200 || u.Status.Transferred != 50 || u.Status.BPS != 10 {
		t.Fatalf("status = %+v, %v", u, err)
	}
	if s := rcAboutStatus(&rcAboutPage{upd: u}); !strings.Contains(s, "0.4.2892") {
		t.Fatalf("status line %q leaves out the version found", s)
	}
	if st, _, err := cl.CheckHostUpdate(ctx); err != nil || st != "update-available" {
		t.Fatalf("check = %q %v", st, err)
	}
	if st, err := cl.InstallHostUpdate(ctx); err != nil || st != "installing" {
		t.Fatalf("install = %q %v", st, err)
	}

	u.Supported = false
	if s := rcAboutStatus(&rcAboutPage{upd: u}); strings.Contains(s, "0.4.2892") {
		t.Fatalf("an updater that can't update shows %q", s)
	}
	if s := rcAboutStatus(&rcAboutPage{loadErr: "boom"}); s != "boom" {
		t.Fatalf("a failed read shows %q", s)
	}
	want := []string{"GET /api/update/status", "POST /api/update/check", "POST /api/update/install"}
	if strings.Join(calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v", calls)
	}

	// The About asked for by name is still this computer's.
	k := New()
	k.rc.parent = New()
	k.client = cl
	if _, ok := k.rcSettingsTab("about"); ok || !k.swTabShown("about") {
		t.Fatal("the remote Settings list the host's About; the menu's About stays here")
	}
}

// The page itself: the host's version, and Restart Now once its update
// is downloaded, not this computer's updater.
func TestRcAboutPageShowsTheHost(t *testing.T) {
	sh := newSettingsHarnessWith(t, "about", 900, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/update/status" {
			return false
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"version": "0.4.2800", "autoUpdateSupported": true,
			"autoUpdateStatus": map[string]any{"status": "update-downloaded", "version": "0.4.2892"}})
		return true
	})
	sh.a.rc.parent = New()
	sh.a.rc.settings = map[string]any{}
	sh.frames(30)
	if _, ok := sh.tt.Find("0.4.2800"); !ok {
		t.Fatal("the host's version is not shown")
	}
	if _, ok := sh.tt.Find("Restart now"); !ok {
		t.Fatal("no Restart Now for the host's downloaded update")
	}
	if _, ok := sh.tt.Find("Send feedback"); ok {
		t.Fatal("the remote About shows this computer's page")
	}
}

// jym: in a window showing another computer, the sidebar's update badge
// was this computer's. It is that computer's now, and opens its About.
func TestRcUpdateBadgeIsTheHosts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/update/status" {
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"version": "0.4.2800", "autoUpdateSupported": true,
			"autoUpdateStatus": map[string]any{"status": "update-downloaded", "version": "0.4.2892"}})
	}))
	defer srv.Close()

	saved := aboutUpd
	defer func() { aboutUpd = saved }()
	aboutUpd.status, aboutUpd.version = "update-available", "0.4.2999"

	r := New()
	k := New()
	k.rc.parent, k.rc.host = r, "pc"
	k.client = api.NewClient(srv.URL)
	k.connected, k.threadsReady = true, true
	posted := make(chan func(), 16)
	k.post = func(fn func()) { posted <- fn }
	r.rc.kids = map[string]*App{"pc": k}

	if show, label := r.cvUpdateBadge(); !show || label != "Update" {
		t.Fatalf("this computer's badge = %v %q", show, label)
	}

	r.rc.sel = "pc"
	if show, _ := r.cvUpdateBadge(); show {
		t.Fatal("the badge shows this computer's update before the host's is read")
	}
	select {
	case fn := <-posted:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("the host's update state is not read")
	}
	if show, label := r.cvUpdateBadge(); !show || label != "Restart to update" {
		t.Fatalf("the host's badge = %v %q", show, label)
	}

	r.cvBadgeClicked()
	if !k.settingsOpen || k.settingsTab != "about" || r.settingsOpen || r.cvApp().updOpen {
		t.Fatalf("the click opened kid=%v/%q here=%v updater=%v", k.settingsOpen, k.settingsTab, r.settingsOpen, r.cvApp().updOpen)
	}

	// A host that cannot update itself shows no badge.
	st := pageState[rcAboutPage](&k.sw, "rc-about")
	st.upd.Supported = false
	if show, _ := r.cvUpdateBadge(); show {
		t.Fatal("a host without an updater shows a badge")
	}

	// Its chat gone, the badge is this computer's again.
	k.connected = false
	if show, label := r.cvUpdateBadge(); !show || label != "Update" {
		t.Fatalf("back here: %v %q", show, label)
	}
}

// Regression: clicking Restart Now on a remote computer used to clear st.upd
// without updating st.asked. On the very next frame (before the host's 1s quit
// timer fired), rcAbout immediately polled the host and snapped back to the
// pre-restart version + "Restart Now". It also never reloaded on reconnect and
// left raw "alma api 502: {...}" errors stuck on screen.
func TestRcAboutRestartDoesNotSnapBackAndReloadsOnReconnect(t *testing.T) {
	var (
		version = "0.4.3160"
		status  = "update-downloaded"
		fail502 = false
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if fail502 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"code":"host_unreachable","message":"The computer isn't connected to relay.alma.now."}}`))
			return
		}
		switch r.URL.Path {
		case "/api/update/status":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version":             version,
				"autoUpdateSupported": true,
				"autoUpdateStatus":    map[string]any{"status": status, "version": "0.4.3161"},
			})
		case "/api/update/install":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "installing"})
		case "/api/update/check":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "update-not-available"})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	k := New()
	k.rc.parent = New()
	k.client = api.NewClient(srv.URL)
	posted := make(chan func(), 16)
	k.post = func(fn func()) { posted <- fn }
	drain := func() {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for UI update")
		}
	}

	st := pageState[rcAboutPage](&k.sw, "rc-about")
	st.upd = &api.HostUpdate{Version: "0.4.3160", Supported: true}
	st.upd.Status.Status, st.upd.Status.Version = "update-downloaded", "0.4.3161"
	st.asked = time.Now().Add(-time.Minute)

	// 1. Trigger remote install: st.asked must be bumped so rcAbout doesn't
	// immediately re-poll on the next frame before the host quits.
	k.rcAboutInstall(st)
	drain()
	if !st.restarting || st.upd != nil || time.Since(st.asked) > 2*time.Second {
		t.Fatalf("after install: restarting=%v upd=%v askedAge=%v", st.restarting, st.upd, time.Since(st.asked))
	}
	if s := rcAboutStatus(st); s != "Restarting…" {
		t.Fatalf("status while restarting = %q, want Restarting…", s)
	}

	// 2. Even if an early poll runs before the host's 1s quit timer fires and
	// still returns 0.4.3160 / update-downloaded, do not snap back to stale UI.
	k.rcAboutLoad(st)
	drain()
	if st.upd != nil || !st.restarting {
		t.Fatalf("early poll snapped back to pre-restart state: upd=%+v restarting=%v", st.upd, st.restarting)
	}

	// 3. Host finishes restarting into 0.4.3161 and socket reconnects:
	// rcAboutOnReconnect reloads and clears restarting + msg.
	version, status = "0.4.3161", "idle"
	k.rcAboutOnReconnect()
	drain()
	if st.restarting || st.upd == nil || st.upd.Version != "0.4.3161" || st.msg != "" {
		t.Fatalf("after reconnect: restarting=%v upd=%+v msg=%q", st.restarting, st.upd, st.msg)
	}

	// 4. Transport 502 error displays the clean message (no raw JSON / "alma api 502:"),
	// and a subsequent successful reload clears it.
	fail502 = true
	k.rcAboutCheck(st)
	drain() // check callback (also starts rcAboutLoad)
	drain() // rcAboutLoad callback
	if st.msg != "The computer isn't connected to relay.alma.now." {
		t.Fatalf("expected clean error message, got %q", st.msg)
	}
	fail502 = false
	k.rcAboutOnReconnect()
	drain()
	if st.msg != "" {
		t.Fatalf("expected stale transport error cleared after reconnect reload, got %q", st.msg)
	}
}
