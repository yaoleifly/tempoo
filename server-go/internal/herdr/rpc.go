package herdr

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// RPC is POST /api/herdr/rpc's hub call, made by Node's herdr service
// (nodebridge.Client.HerdrRPC): the hub socket, the kick and the screen
// nudge that follow a write stay with the one process that owns the hub.
type RPC func(ctx context.Context, method string, params any, hasParams bool) (*nodebridge.Answer, bool, error)

// allowedMethods is ALLOWED_METHODS in electron/herdr/index.ts.
var allowedMethods = map[string]bool{
	"ping":             true,
	"agent.prompt":     true,
	"agent.start":      true,
	"pane.read":        true,
	"pane.layout":      true,
	"pane.send_keys":   true,
	"pane.send_text":   true,
	"tab.create":       true,
	"tab.close":        true,
	"tab.move":         true,
	"tab.rename":       true,
	"workspace.create": true,
	"workspace.close":  true,
	"workspace.move":   true,
	"workspace.rename": true,
}

var readMethod = lazyre.New(`^[a-z_]+\.(list|get)$`)

// phoneMayCall is phoneMayCall in electron/herdr/index.ts.
func phoneMayCall(method string) bool {
	return allowedMethods[method] || readMethod.MatchString(method)
}

func hasSurrogateEscape(body []byte) bool {
	s := strings.ToLower(string(body))
	for _, p := range []string{`\ud8`, `\ud9`, `\uda`, `\udb`, `\udc`, `\udd`, `\ude`, `\udf`} {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func rpcError(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	e := jsonx.NewObject()
	e.Set("code", code)
	e.Set("message", msg)
	o := jsonx.NewObject()
	o.Set("error", e)
	httpx.JSON(w, r, status, o)
}

// rpc is POST /api/herdr/rpc: the method checks here, the call in Node.
// A body express would read differently (not JSON, malformed, an array,
// a \uD8xx–\uDFxx escape, invalid UTF-8) defers, and so does a bridge that
// could not be reached (nothing was called yet). A bridge that fails after
// the request went out answers 502 herdr_unavailable rather than defer:
// a send_text must not run twice.
func (s *Service) rpc(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	var method string
	var params any
	hasParams := false
	if len(body) > 0 || over {
		if hasSurrogateEscape(body) || !utf8.Valid(body) {
			return httpx.ErrDefer
		}
		o, ok := httpx.JSONBody(r, body, over)
		if !ok {
			return httpx.ErrDefer
		}
		method, _ = o.Val("method").(string)
		params, hasParams = o.Get("params")
		if po, ok := jsonx.AsObject(params); ok {
			if pid, ok := po.Val("pane_id").(string); ok && strings.HasPrefix(pid, "herdr:") {
				po.Set("pane_id", normalizePaneRef(pid))
			}
		}
	}
	if method == "" {
		rpcError(w, r, 400, "bad_request", "expected {method, params}")
		return nil
	}
	if !phoneMayCall(method) {
		rpcError(w, r, 403, "forbidden", method+" is not available from the phone")
		return nil
	}
	a, found, err := s.RPC(r.Context(), method, params, hasParams)
	if err != nil {
		var op *net.OpError
		if (errors.As(err, &op) && op.Op == "dial") || strings.Contains(err.Error(), "Node server is not running") {
			return httpx.ErrDefer
		}
		if r.Context().Err() != nil {
			return nil // the client is gone
		}
		rpcError(w, r, 502, "herdr_unavailable", "Alma's server could not reach herdr")
		return nil
	}
	if !found {
		return httpx.ErrDefer
	}
	httpx.Send(w, r, a.Status, "application/json; charset=utf-8", []byte(a.Body))
	return nil
}
