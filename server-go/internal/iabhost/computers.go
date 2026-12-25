package iabhost

// `alma herdr --computer`: GET /api/herdr/computers and
// /api/herdr/computers/<id>/<rest> (electron/herdr/computers.ts). The
// computers and their tunnels are the native app's, reached over the host
// socket this hub holds with two ops of the app's own
// (desktop-native/internal/app/hc_computers.go): herdr-computers, and
// herdr-remote for one /api/herdr/<rest> call on the other computer.
//
// They are this group's routes because the socket is: with the group off,
// Node holds the host and answers them.

import (
	"net/http"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

func noApp(w http.ResponseWriter, r *http.Request) {
	e := jsonx.NewObject()
	e.Set("code", "computers_unavailable")
	e.Set("message", "other computers are reached through the Alma desktop app, which isn't connected to this server")
	o := jsonx.NewObject()
	o.Set("error", e)
	httpx.JSON(w, r, http.StatusServiceUnavailable, o)
}

// The app.all regex route (case-sensitive, against req.path) and the
// pattern the handler reads req.originalUrl with.
var (
	computerRoute = lazyre.New(`^/api/herdr/computers/([a-f0-9]{16})/(.+)$`)
	computerURL   = lazyre.New(`^/api/herdr/computers/([a-f0-9]{16})/([^?]+)(\?.*)?$`)
)

// RegisterComputers adds the two routes; Express registers them before
// the other /api/herdr routes.
func RegisterComputers(r *router.Registry, h *Hub) {
	r.Handle(http.MethodGet, "/api/herdr/computers", Group, false, h.computers)
	for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		r.Handle(m, "/api/herdr/computers/:id/{*rest}", Group, m != http.MethodGet, h.remoteComputer)
	}
}

// computers is GET /api/herdr/computers.
func (h *Hub) computers(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if !h.Connected() {
		noApp(w, r)
		return nil
	}
	status, out := h.Request(r.Context(), "herdr-computers", jsonx.NewObject())
	httpx.JSON(w, r, status, out)
	return nil
}

// remoteBody is remoteBody: this conversation's thread and message ids
// mean nothing on the other computer.
func remoteBody(o *jsonx.Object) *jsonx.Object {
	out := jsonx.NewObject()
	for _, k := range o.Keys() {
		if k != "thread_id" && k != "message_id" {
			out.Set(k, o.Val(k))
		}
	}
	return out
}

// remoteComputer is app.all(/^\/api\/herdr\/computers\/([a-f0-9]{16})\/(.+)$/).
func (h *Hub) remoteComputer(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if !computerRoute.MatchString(rawPath(r.RequestURI)) {
		return httpx.ErrDefer // another route's, or none: Node's 404
	}
	m := computerURL.FindStringSubmatch(r.RequestURI)
	if m == nil {
		return httpx.ErrDefer
	}
	if !h.Connected() {
		noApp(w, r)
		return nil
	}
	a := jsonx.NewObject()
	a.Set("host", m[1])
	a.Set("method", r.Method)
	a.Set("path", "/api/herdr/"+m[2]+m[3])
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		switch {
		case len(body) == 0 && !over && r.Header.Get("Content-Type") == "":
			// No parser's type: req.body is undefined, so no body key.
		default:
			o, ok := httpx.JSONBody(r, body, over)
			if !ok {
				return httpx.ErrDefer // {} from an empty JSON body, an array, a form: Node's
			}
			a.Set("body", remoteBody(o))
		}
	}
	status, out := h.Request(r.Context(), "herdr-remote", a)
	httpx.JSON(w, r, status, out)
	return nil
}
