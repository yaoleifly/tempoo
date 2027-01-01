package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// wsIconRig is a computer whose /api/herdr/workspace-icons answers as told,
// and an app that polls it.
type wsIconRig struct {
	t     *testing.T
	a     *App
	sel   hdsSel
	posts chan func()
	asks  atomic.Int32
	reply atomic.Value // func(http.ResponseWriter)
}

const wsIconsGood = `{"icons":{"w1":"data:image/png;base64,AA=="},"custom":[]}`

func newWsIconRig(t *testing.T) *wsIconRig {
	t.Helper()
	r := &wsIconRig{t: t, posts: make(chan func(), 64)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.asks.Add(1)
		r.reply.Load().(func(http.ResponseWriter))(w)
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r.a = &App{ctx: ctx, post: func(fn func()) { r.posts <- fn }}
	r.sel = hdsSel{Host: &herdr.Host{ID: "h1"}, Store: herdr.NewStore(herdr.BackendFor("h1", srv.URL, ""))}
	r.sel.State.Connected, r.sel.State.HerdrOnline = true, true
	r.folders("/p/magpie")
	r.says(200, "application/json", wsIconsGood)
	return r
}

// folders is a new snapshot, its workspaces in these.
func (r *wsIconRig) folders(l ...string) {
	r.sel.State.Seq++
	r.sel.State.Snapshot = herdr.Snapshot{}
	for _, f := range l {
		r.sel.State.Snapshot.Workspaces = append(r.sel.State.Snapshot.Workspaces, herdr.Workspace{ID: "w1", Folder: f})
	}
}

func (r *wsIconRig) says(status int, ctype, body string) {
	r.reply.Store(func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", ctype)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
}

func (r *wsIconRig) host() *hdsIconHost { return r.a.hdsIconHostOf("h1") }

// frame draws one, and takes the answer when that asked; whether it did.
func (r *wsIconRig) frame() bool {
	r.t.Helper()
	was := r.asks.Load()
	r.a.hdsPollWsIcons(r.sel)
	if !r.host().busy {
		return false
	}
	for r.host().busy {
		select {
		case fn := <-r.posts:
			fn()
		case <-time.After(10 * time.Second):
			r.t.Fatal("no answer")
		}
	}
	return r.asks.Load() > was
}

// later is d passing.
func (r *wsIconRig) later(d time.Duration) { r.host().at = r.host().at.Add(-d) }

func (r *wsIconRig) shown() bool { return r.host().byWs["w1"] != "" }

// A computer whose Alma was restarting when it was asked for its logos
// showed letters for five minutes: a failed ask counted as an answer.
func TestHdsWsIconsAskAgainSoonAfterAFailure(t *testing.T) {
	for name, fail := range map[string]func(r *wsIconRig){
		"away": func(r *wsIconRig) {
			r.says(502, "application/json", `{"error":{"code":"host_unreachable","message":"x"}}`)
		},
		"starting": func(r *wsIconRig) { r.says(503, "application/json", `{"error":"starting"}`) },
		"no tunnel": func(r *wsIconRig) {
			r.says(404, "application/json", `{"error":{"code":"unknown_host","message":"x"}}`)
		},
		"cut off": func(r *wsIconRig) { r.says(200, "application/json", wsIconsGood[:30]) },
		"empty":   func(r *wsIconRig) { r.says(200, "application/json", "") },
		"dropped": func(r *wsIconRig) {
			r.reply.Store(func(w http.ResponseWriter) { panic(http.ErrAbortHandler) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newWsIconRig(t)
			fail(r)
			if !r.frame() {
				t.Fatal("never asked")
			}
			if r.frame() {
				t.Fatal("asked again on the very next frame")
			}
			r.says(200, "application/json", wsIconsGood)
			r.later(3 * time.Second)
			if !r.frame() || !r.shown() {
				t.Fatalf("three seconds after a failed ask: off=%v, logos %v", r.host().off, r.host().byWs)
			}
			// Answered: five minutes again.
			r.later(4 * time.Minute)
			if r.frame() {
				t.Fatal("asked again four minutes after an answer")
			}
			r.later(2 * time.Minute)
			if !r.frame() {
				t.Fatal("not asked again after five minutes")
			}
		})
	}
}

// One that stays away is asked less and less often, a minute apart at most.
func TestHdsWsIconsRetrySlowsDown(t *testing.T) {
	r := newWsIconRig(t)
	r.says(502, "application/json", `{}`)
	r.frame()
	var last time.Duration
	for range 12 {
		w := r.host().every()
		if w < last || w < 2*time.Second || w > time.Minute {
			t.Fatalf("waits %v after %v", w, last)
		}
		last = w
		r.later(w - time.Second)
		if r.frame() {
			t.Fatalf("asked before %v were up", w)
		}
		r.later(2 * time.Second)
		if !r.frame() {
			t.Fatalf("not asked after %v", w)
		}
	}
	if last != time.Minute {
		t.Fatalf("ends at %v", last)
	}
}

// The logos shown stay through a failure, and through herdr's restart: the
// list is empty then, and an answer to it named no logo at all.
func TestHdsWsIconsKeepWhatIsShown(t *testing.T) {
	r := newWsIconRig(t)
	r.frame()
	if !r.shown() {
		t.Fatal("no logo to begin with")
	}
	r.says(502, "application/json", `{}`)
	r.later(6 * time.Minute)
	if !r.frame() || !r.shown() {
		t.Fatal("a failure took the logos away")
	}
	// Online, its first snapshot not here yet.
	r.says(200, "application/json", `{"icons":{},"custom":[]}`)
	r.folders()
	r.later(6 * time.Minute)
	if r.frame() || !r.shown() {
		t.Fatal("asked for the logos of an empty list")
	}
	r.says(200, "application/json", wsIconsGood)
	r.folders("/p/magpie")
	if !r.frame() || !r.shown() {
		t.Fatal("not asked once the list was back")
	}
}

// An Alma from before the route isn't asked again.
func TestHdsWsIconsOlderAlma(t *testing.T) {
	for name, say := range map[string]func(r *wsIconRig){
		"404":         func(r *wsIconRig) { r.says(404, "application/json", `{"error":"Route not found","path":"/x"}`) },
		"its web app": func(r *wsIconRig) { r.says(200, "text/html", "\n<!doctype html><html></html>") },
	} {
		t.Run(name, func(t *testing.T) {
			r := newWsIconRig(t)
			say(r)
			r.frame()
			r.later(time.Hour)
			if r.frame() {
				t.Fatal("asked an older Alma again")
			}
		})
	}
}
