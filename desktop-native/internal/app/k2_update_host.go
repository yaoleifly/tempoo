package app

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// /api/update/* for the native app. In Electron the server answers them
// from electron-updater (`alma update`, the web UI); here the server
// forwards them (server-patches/k2-update-host.patch) to a loopback
// endpoint this file serves, which answers from the same state the About
// page and the Software Update dialog use (aboutUpd), with origin's
// bodies (electron/auto-updater.ts):
//
//	GET  /status   -> AppInfo {name, version, autoUpdateSupported, autoUpdateStatus}
//	POST /check    -> ManualUpdateResult {status, version?, message?}
//	POST /download -> {success, error?}, when the download is done
//	POST /install  -> {status: 'installing'}, then restart into the update,
//	                  once the user confirms (confirmAndQuitAndInstall);
//	                  {status: 'declined'} when they choose Later

const k2UpdUnsupported = "Auto-update is only available for distribution builds."

// k2UpdSourceHeader is set by the server (server-go/internal/updatehost) on
// a forwarded install a paired phone asked for: "phone".
const k2UpdSourceHeader = "X-Alma-Update-Source"

// Seams for k2_update_host_test.go.
var (
	k2UpdCheck    = pkgCheck
	k2UpdRelaunch = pkgRelaunch
	k2UpdConfirm  = k2UpdAsk
	k2UpdEvery    = 30 * time.Second // re-registration (a restarted sidecar forgets the host)
)

type k2UpdHost struct {
	once  sync.Once
	url   string
	token string
	err   error

	mu       sync.Mutex
	cancel   context.CancelFunc // the registration loop of the current client
	checking bool
}

// k2UpdHosts holds each App's host (tests make several Apps).
var k2UpdHosts sync.Map // *App -> *k2UpdHost

func (a *App) k2Upd() *k2UpdHost {
	h, _ := k2UpdHosts.LoadOrStore(a, &k2UpdHost{})
	return h.(*k2UpdHost)
}

// k2UpdateHostStart serves the endpoint (once) and keeps it registered
// with client's server. Called on every backend connect.
func (a *App) k2UpdateHostStart(client *api.Client) {
	h := a.k2Upd()
	h.once.Do(func() { h.err = a.k2UpdServe(h) })
	if h.err != nil {
		log.Printf("update host: %v", h.err)
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	h.mu.Lock()
	if h.cancel != nil {
		h.cancel()
	}
	h.cancel = cancel
	h.mu.Unlock()
	go func() {
		warned := false
		for {
			rctx, rcancel := context.WithTimeout(ctx, 10*time.Second)
			err := client.K2RegisterUpdateHost(rctx, h.url, h.token)
			rcancel()
			var ae *api.Error
			switch {
			case err == nil:
				warned = false
			case errors.As(err, &ae) && ae.Status == http.StatusNotFound:
				if !warned {
					log.Printf("update host: the server has no %s (server-patches/k2-update-host.patch); `alma update` answers from Electron's updater", api.K2UpdateHostPath)
					warned = true
				}
			case ctx.Err() == nil:
				log.Printf("update host: register: %v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(k2UpdEvery):
			}
		}
	}()
}

// k2UpdServe listens on a loopback port with a random token.
func (a *App) k2UpdServe(h *k2UpdHost) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		ln.Close()
		return err
	}
	h.url = "http://" + ln.Addr().String()
	h.token = hex.EncodeToString(b)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		k2UpdJSON(w, a.k2UpdStatus())
	})
	mux.HandleFunc("POST /check", func(w http.ResponseWriter, r *http.Request) {
		k2UpdJSON(w, a.k2UpdCheckNow(r.Context()))
	})
	mux.HandleFunc("POST /download", func(w http.ResponseWriter, r *http.Request) {
		k2UpdJSON(w, a.k2UpdDownload(r.Context()))
	})
	mux.HandleFunc("POST /install", func(w http.ResponseWriter, r *http.Request) {
		// The local POST /api/update/install is reachable by agents and
		// scripts: nothing restarts Alma in the background without the
		// user's yes, unless an install is under way already. A tap on a
		// paired phone is that yes: the server says so (k2UpdSourceHeader)
		// only for requests its phone tunnels carried, and the phone asks
		// before it sends one.
		if r.Header.Get(k2UpdSourceHeader) == "phone" {
			ready, _ := k2UpdOnUI(r.Context(), a, func() bool { return aboutUpd.status == "update-downloaded" })
			if !ready {
				k2UpdJSON(w, map[string]any{"status": "not-ready"})
				return
			}
			log.Printf("update host: quitAndInstall from a paired phone")
			lcNoteQuit("update-install:phone", nil)
			k2UpdJSON(w, map[string]any{"status": "installing"})
			time.AfterFunc(time.Second, func() { a.update(a.k2UpdInstall) })
			return
		}
		if !k2UpdConfirm(a, "api") {
			log.Printf("update host: quitAndInstall from api declined by the user")
			k2UpdJSON(w, map[string]any{"status": "declined"})
			return
		}
		k2UpdJSON(w, map[string]any{"status": "installing"})
		time.AfterFunc(time.Second, func() { a.update(a.k2UpdInstall) })
	})
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Alma-Update-Token")), []byte(h.token)) != 1 {
				http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
				return
			}
			mux.ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go srv.Serve(ln)
	go func() {
		<-a.ctx.Done()
		srv.Close()
		k2UpdHosts.Delete(a)
	}()
	return nil
}

func k2UpdJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// k2UpdOnUI runs fn on the UI goroutine and waits for it.
func k2UpdOnUI[T any](ctx context.Context, a *App, fn func() T) (T, error) {
	ch := make(chan T, 1)
	a.update(func() { ch <- fn() })
	select {
	case v := <-ch:
		return v, nil
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

// k2UpdPayload is aboutUpd as an AutoUpdateStatusPayload.
func k2UpdPayload(u *aboutUpdate, supported bool) map[string]any {
	st := u.status
	switch {
	case !supported:
		return map[string]any{"status": "unsupported", "detail": k2UpdUnsupported}
	case st == "" || st == "unsupported":
		st = "idle"
	}
	p := map[string]any{"status": st}
	if u.version != "" {
		p["version"] = u.version
	}
	if u.detail != "" && st != "idle" {
		p["detail"] = u.detail
	}
	if st == "downloading" {
		p["transferred"], p["total"], p["bytesPerSecond"] = u.transferred, u.total, u.bps
		if u.total > 0 {
			p["percent"] = float64(u.transferred) * 100 / float64(u.total)
		}
	}
	if !u.checkedAt.IsZero() {
		p["checkedAt"] = u.checkedAt.UnixMilli()
	}
	return p
}

func (a *App) k2UpdStatus() map[string]any {
	supported := aboutUpdatesEnabled()
	status, err := k2UpdOnUI(context.Background(), a, func() map[string]any { return k2UpdPayload(&aboutUpd, supported) })
	if err != nil {
		status = map[string]any{"status": "error", "detail": err.Error()}
	}
	name := mygo.App.Name()
	if name == "" {
		name = "Alma"
	}
	return map[string]any{"name": name, "version": aboutVersion(), "autoUpdateSupported": supported, "autoUpdateStatus": status}
}

// k2UpdCheckNow is checkForUpdatesManually: the About page's check, whose
// result it answers.
func (a *App) k2UpdCheckNow(ctx context.Context) map[string]any {
	if !aboutUpdatesEnabled() {
		return map[string]any{"status": "unsupported", "message": k2UpdUnsupported}
	}
	h := a.k2Upd()
	h.mu.Lock()
	busy := h.checking
	h.checking = true
	h.mu.Unlock()
	if busy {
		return map[string]any{"status": "error", "message": "Update check is already running."}
	}
	defer func() {
		h.mu.Lock()
		h.checking = false
		h.mu.Unlock()
	}()
	// A downloaded or downloading update is what a check finds again.
	early, err := k2UpdOnUI(ctx, a, func() map[string]any {
		u := &aboutUpd
		switch {
		case u.status == "update-downloaded":
			return map[string]any{"status": "update-downloaded", "version": u.version}
		case u.downloading || u.status == "downloading":
			return map[string]any{"status": "update-available", "version": u.version}
		}
		u.status, u.version, u.detail = "checking", "", ""
		return nil
	})
	if err != nil {
		return map[string]any{"status": "error", "message": err.Error()}
	}
	if early != nil {
		return early
	}
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	up, cerr := k2UpdCheck(cctx)
	cancel()
	res, err := k2UpdOnUI(context.Background(), a, func() map[string]any {
		u := &aboutUpd
		u.checkedAt = time.Now()
		switch {
		case errors.Is(cerr, mygo.ErrUpdatesDisabled):
			u.status, u.detail = "unsupported", cerr.Error()
			return map[string]any{"status": "unsupported", "message": k2UpdUnsupported}
		case cerr != nil:
			u.status, u.detail = "error", cerr.Error()
			return map[string]any{"status": "error", "message": cerr.Error()}
		case up == nil:
			u.status, u.version, u.pending = "update-not-available", "", nil
			return map[string]any{"status": "update-not-available"}
		}
		u.status, u.version, u.pending = "update-available", up.Version, up
		if g, ok := a.settingsTree["general"].(map[string]any); ok && truthy(g["autoDownloadUpdates"]) {
			a.a2AutoDownload() // a2_update.go: announced when done
		}
		return map[string]any{"status": "update-available", "version": up.Version}
	})
	if err != nil {
		return map[string]any{"status": "error", "message": err.Error()}
	}
	return res
}

// k2UpdDownload is downloadUpdate: the About page's download, answered
// when it is done.
func (a *App) k2UpdDownload(ctx context.Context) map[string]any {
	if !aboutUpdatesEnabled() {
		return map[string]any{"success": false, "error": k2UpdUnsupported}
	}
	start, err := k2UpdOnUI(ctx, a, func() map[string]any {
		u := &aboutUpd
		switch {
		case u.status == "update-downloaded":
			return map[string]any{"success": true}
		case u.downloading:
			return map[string]any{"success": false, "error": "Update download is already running."}
		case u.pending == nil:
			return map[string]any{"success": false, "error": "No update available. Check for updates first."}
		}
		a.aboutDownload() // settings_about.go: progress, notification, restart prompt
		return nil
	})
	if err != nil {
		return map[string]any{"success": false, "error": err.Error()}
	}
	if start != nil {
		return start
	}
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return map[string]any{"success": false, "error": ctx.Err().Error()}
		case <-tick.C:
		}
		done, err := k2UpdOnUI(ctx, a, func() map[string]any {
			u := &aboutUpd
			switch {
			case u.downloading:
				return nil
			case u.status == "update-downloaded":
				return map[string]any{"success": true}
			}
			msg := u.downloadErr
			if msg == "" {
				msg = u.detail
			}
			return map[string]any{"success": false, "error": msg}
		})
		if err != nil {
			return map[string]any{"success": false, "error": err.Error()}
		}
		if done != nil {
			return done
		}
	}
}

// k2UpdInstall is quitAndInstall: "Restart now" of the About page's
// dialog, when an update is staged (on the UI goroutine).
func (a *App) k2UpdInstall() {
	u := &aboutUpd
	if u.status != "update-downloaded" {
		log.Printf("update host: install asked with nothing downloaded (%s)", u.status)
		return
	}
	a.updRestartNow(func() { // upd_latest.go: into the staged one, at once
		a.updSaveRestore()
		k2UpdRelaunch()
	})
}

// k2UpdAsk is confirmAndQuitAndInstall's question, over the visible main
// window as origin parents it: true once the user picks Restart Now, or at
// once when an install is already under way.
func k2UpdAsk(a *App, source string) bool {
	type state struct {
		parent     *mygo.Window
		restarting bool
	}
	ch := make(chan state, 1)
	a.onUI(func() {
		var s state
		if a.win != nil && a.win.IsVisible() {
			s.parent = a.win
		}
		s.restarting = aboutUpd.restarting
		ch <- s
	})
	s := <-ch
	if s.restarting {
		return true
	}
	res, err := mygo.Dialog.Message(mygo.MessageOptions{
		Parent:        s.parent,
		Type:          mygo.MessageQuestion,
		Message:       "Restart Alma to install the update?",
		Detail:        "Requested by " + source + ". Running tasks will be interrupted.",
		Buttons:       []string{"Restart now", "Later"},
		DefaultButton: 1,
		CancelButton:  1,
	})
	if err != nil || res.Button != 0 {
		return false
	}
	lcNoteQuit("update-install:"+source+":confirmed", nil)
	return true
}
