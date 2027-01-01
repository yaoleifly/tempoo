package iabhost

import (
	"context"
	"io"
	"net/http"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// HostOps is HOST_OPS: the routes the host answers.
var HostOps = []string{
	"status", "info", "navigate", "reload", "rebuild", "back", "forward", "screenshot", "click", "type", "eval",
	"scroll", "read-dom", "read", "viewport", "locator", "cdp", "upload", "download", "download-media",
	"dialog", "export", "export-gsuite", "cua", "get-visible-dom", "dom-click", "dom-type",
}

// Register adds GET /api/iab/host and the forwarded /api/iab/<op> routes
// (app.all; GET routes answer HEAD too).
func Register(r *router.Registry, h *Hub) {
	r.Handle(http.MethodGet, "/api/iab/host", Group, false, h.hostState)
	for _, op := range HostOps {
		for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
			r.Handle(m, "/api/iab/"+op, Group, m != http.MethodGet, h.forward(op))
		}
	}
}

// hostState is GET /api/iab/host.
func (h *Hub) hostState(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	o := jsonx.NewObject()
	o.Set("connected", h.Connected())
	o.Set("targets", h.Targets())
	o.Set("live", true)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// rawPath is req.path: the request target's path, undecoded.
func rawPath(requestURI string) string {
	if i := strings.IndexAny(requestURI, "?#"); i >= 0 {
		return requestURI[:i]
	}
	return requestURI
}

// forward is the app.all('/api/iab/{*path}') branch for one op, after the
// app.post middleware that picks the thread's workspace for navigate. A
// request the branch would pass on (no host, another op once the path is
// read as Express reads it) or whose body Go does not read as
// express.json does goes to Node.
func (h *Hub) forward(op string) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
		request, has := h.Request, h.hasTarget
		if !h.Connected() {
			own := h.cfg.Local
			if own == nil || op == "rebuild" { // the artifact preview is the app's
				return h.noHost(op, w, r, body, over)
			}
			request, has = own.Request, func(ws string) bool { return targetIn(own.Targets(), ws) }
		}
		p := rawPath(r.RequestURI)
		const prefix = "/api/iab/"
		if len(p) < len(prefix) || !strings.EqualFold(p[:len(prefix)], prefix) || p[len(prefix):] != op {
			return httpx.ErrDefer
		}
		if r.Method == http.MethodGet {
			// GET sends {}; a body express.json might reject stays Node's.
			n, _ := io.ReadFull(r.Body, make([]byte, 1))
			if n > 0 || r.ContentLength > 0 {
				return httpx.ErrDefer
			}
			status, out := request(r.Context(), op, jsonx.NewObject())
			httpx.JSON(w, r, status, out)
			return nil
		}
		var req *jsonx.Object
		if len(body) == 0 && !over {
			req = jsonx.NewObject()
		} else {
			o, ok := httpx.JSONBody(r, body, over)
			if !ok {
				return httpx.ErrDefer
			}
			req = o
			h.mapThread(r.Context(), o, r.Method == http.MethodPost && p == "/api/iab/navigate", has)
		}
		if op == "navigate" && !h.Connected() {
			if msg, ok := h.envError(r.Context(), req); !ok {
				return httpx.ErrDefer
			} else if msg != "" {
				httpx.JSON(w, r, 400, errBody(msg))
				return nil
			}
		}
		status, out := request(r.Context(), op, req)
		httpx.JSON(w, r, status, out)
		return nil
	}
}

// MapThreadWorkspace resolves req.thread to req.workspace when req.workspace
// is unset, matching app.all('/api/iab/{*path}') in electron/server.ts.
func (h *Hub) MapThreadWorkspace(ctx context.Context, req *jsonx.Object, always bool) {
	h.mapThread(ctx, req, always, h.hasTarget)
}

func (h *Hub) mapThread(ctx context.Context, req *jsonx.Object, always bool, has func(ws string) bool) {
	if req == nil {
		return
	}
	if thread, ok := req.Val("thread").(string); ok && !jsonx.Truthy(req.Val("workspace")) {
		if ws, err := threadWorkspace(ctx, h.cfg.DB, thread); err == nil && ws != "" {
			if always || has(ws) {
				req.Set("workspace", ws)
			}
		}
	}
}
